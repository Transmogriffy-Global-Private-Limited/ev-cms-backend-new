package roaming

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowpricing"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/maps"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ArrivalReadingAge is the oldest van reading an arrival or no-show tap may
// rely on when the tap carries no position (rule 12).
const ArrivalReadingAge = 2 * time.Minute

// StuckAfterWait: the office is told when the Driver does nothing this long
// after the no-show wait ended (decision Q3). Nothing closes by itself.
const StuckAfterWait = 30 * time.Minute

// Cannot-charge reasons (rule 13, decision Q14).
const (
	CannotWrongVehicle   = "WRONG_VEHICLE"
	CannotWrongConnector = "WRONG_CONNECTOR"
	CannotCarFull        = "CAR_FULL"
	CannotChargerFault   = "CHARGER_FAULT"
	CannotWrongVan       = "WRONG_VAN"
)

// customerSide reports whether a cannot-charge reason is the customer's
// (bill the door fee) rather than the CPO's (bill nothing).
func customerSide(reason string) (bool, bool) {
	switch reason {
	case CannotWrongVehicle, CannotWrongConnector, CannotCarFull:
		return true, true
	case CannotChargerFault, CannotWrongVan:
		return false, true
	}
	return false, false
}

// Driver actions a job allows now.
const (
	DriverSetOff       = "set_off"
	DriverArrived      = "arrived"
	DriverNoShow       = "no_show"
	DriverCannotCharge = "cannot_charge"
	DriverRelease      = "release"
)

// TripRequest is the body of set-off, arrived and no-show: the phone's
// position at the tap (optional; saved as a van reading).
type TripRequest struct {
	Position *cowfleet.TapPosition `json:"position,omitempty"`
}

// CannotChargeRequest is POST .../bookings/{id}/cannot-charge.
type CannotChargeRequest struct {
	Reason string `json:"reason"`
}

var (
	errPosition = apiError(http.StatusBadRequest, "invalid_position",
		"The position must have a valid latitude and longitude (and accuracy above 0, at most 100000 m).")
	errLocationNeeded = apiError(http.StatusConflict, "van_location_needed",
		"The van's location is not known. Turn on location and try again.")
	errNotAtPlace = apiError(http.StatusConflict, "not_at_place",
		"You are not at the customer's place yet.")
	errWaitNotOver = apiError(http.StatusConflict, "wait_not_over",
		"Wait for the customer until the waiting time is over.")
	errCannotChargeReason = apiError(http.StatusBadRequest, "invalid_reason",
		"Pick a reason: WRONG_VEHICLE, WRONG_CONNECTOR, CAR_FULL, CHARGER_FAULT or WRONG_VAN.")
)

func validPosition(position *cowfleet.TapPosition) error {
	if position == nil {
		return nil
	}
	lat, lng := position.Latitude, position.Longitude
	if math.IsNaN(lat) || math.IsNaN(lng) || math.IsInf(lat, 0) || math.IsInf(lng, 0) ||
		lat < -90 || lat > 90 || lng < -180 || lng > 180 || (lat == 0 && lng == 0) {
		return errPosition
	}
	if a := position.AccuracyMeters; a != nil && (math.IsNaN(*a) || math.IsInf(*a, 0) || *a <= 0 || *a > 100000) {
		return errPosition
	}
	return nil
}

// driverJob loads the booking (locked) and the Driver's accepted van on it.
func driverJob(tx *gorm.DB, principal driverauth.Principal, bookingID uuid.UUID) (bookingRow, vanRow, error) {
	booking, ok, err := loadBooking(tx, principal.CPOID, bookingID, true)
	if err != nil {
		return bookingRow{}, vanRow{}, err
	}
	if !ok {
		return bookingRow{}, vanRow{}, errJobNotFound
	}
	var vans []vanRow
	if err := tx.Clauses(lockClause(true)...).Where("cpo_id = ? AND booking_id = ? AND driver_id = ? AND state IN ?",
		principal.CPOID, bookingID, principal.DriverID, []string{VanAccepted, VanEnded}).Order("offered_at DESC, id DESC").Find(&vans).Error; err != nil {
		return bookingRow{}, vanRow{}, fmt.Errorf("load driver booking van: %w", err)
	}
	if len(vans) == 0 {
		return bookingRow{}, vanRow{}, errJobNotFound
	}
	return booking, vans[0], nil
}

// tapPlace is where the van is at a tap: the tap's own position (saved as a
// reading) or the latest reading no older than maxAge.
func tapPlace(tx *gorm.DB, van vanRow, position *cowfleet.TapPosition, maxAge time.Duration, now time.Time) (maps.Point, bool, error) {
	if position != nil {
		lat, lng, _, err := cowfleet.RecordTapPosition(tx, van.CPOID, van.UnitID, van.DriverID, *position, now)
		if err != nil {
			return maps.Point{}, false, err
		}
		return maps.Point{Latitude: lat, Longitude: lng}, true, nil
	}
	latest, err := vanPosition(tx, van.CPOID, van.UnitID)
	if err != nil || latest == nil || now.Sub(latest.ObservedAt) > maxAge {
		return maps.Point{}, false, err
	}
	return maps.Point{Latitude: latest.Latitude, Longitude: latest.Longitude}, true, nil
}

func (service *Service) driverTap(ctx context.Context, principal driverauth.Principal, bookingID uuid.UUID, step func(tx *gorm.DB, booking *bookingRow, van vanRow, now time.Time) error) (DriverCurrentView, error) {
	ctx = requireContext(ctx)
	now := service.now()
	var view DriverCurrentView
	err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockCPO(tx, principal.CPOID); err != nil {
			return err
		}
		booking, van, err := driverJob(tx, principal, bookingID)
		if err != nil {
			return err
		}
		if err := step(tx, &booking, van, now); err != nil {
			return err
		}
		view, err = service.driverCurrent(tx, principal)
		return err
	})
	return view, err
}

// SetOff is the Driver leaving for the customer (rule 11): the van's place
// now is frozen as the start of the road the en-route fee measures.
func (service *Service) SetOff(ctx context.Context, principal driverauth.Principal, bookingID uuid.UUID, request TripRequest) (DriverCurrentView, error) {
	if err := validPosition(request.Position); err != nil {
		return DriverCurrentView{}, err
	}
	return service.driverTap(ctx, principal, bookingID, func(tx *gorm.DB, booking *bookingRow, van vanRow, now time.Time) error {
		if van.State == VanAccepted && van.DispatchedAt != nil && booking.Status != StatusAccepted {
			return nil // a repeat
		}
		if van.State != VanAccepted || !booking.open() || booking.Status != StatusAccepted {
			return errActionNotAllowed
		}
		onShift, err := cowfleet.DriverOnShift(tx, principal.CPOID, principal.DriverID, now, true)
		if err != nil {
			return err
		}
		if !onShift {
			return errNotOnShift
		}
		settings, err := cowpricing.LoadRoamingSettings(tx, booking.CPOID, booking.ZoneID)
		if err != nil {
			return err
		}
		place, ok, err := tapPlace(tx, van, request.Position, time.Duration(settings.GPSStaleSeconds)*time.Second, now)
		if err != nil {
			return err
		}
		if !ok {
			return errLocationNeeded
		}
		if err := tx.Model(&vanRow{}).Where("id = ? AND state = ?", van.ID, VanAccepted).Updates(map[string]any{
			"dispatched_at": now, "dispatch_latitude": place.Latitude, "dispatch_longitude": place.Longitude, "updated_at": now,
		}).Error; err != nil {
			return fmt.Errorf("set off: %w", err)
		}
		setStatus(booking, StatusEnRoute, now)
		if err := saveBooking(tx, booking, now); err != nil {
			return err
		}
		if err := service.tellCustomer(tx, *booking, notify.CustomerBookingChanged); err != nil {
			return err
		}
		return service.tellOffice(tx, *booking, notify.OfficeBookingOfferChanged)
	})
}

// atPlace checks the van is inside the arrival geofence of the pin.
func atPlace(booking bookingRow, place maps.Point, geofence int) error {
	pin := maps.Point{Latitude: booking.ServiceLatitude, Longitude: booking.ServiceLongitude}
	if maps.StraightLineMeters(pin, place) > float64(geofence) {
		return errNotAtPlace
	}
	return nil
}

// Arrived is the Driver at the customer's place (rule 12): the tap and a
// reading at most 2 minutes old inside the geofence. The no-show wait starts.
func (service *Service) Arrived(ctx context.Context, principal driverauth.Principal, bookingID uuid.UUID, request TripRequest) (DriverCurrentView, error) {
	if err := validPosition(request.Position); err != nil {
		return DriverCurrentView{}, err
	}
	return service.driverTap(ctx, principal, bookingID, func(tx *gorm.DB, booking *bookingRow, van vanRow, now time.Time) error {
		if van.State == VanAccepted && van.ArrivedAt != nil && booking.Status == StatusArrived {
			return nil // a repeat
		}
		if van.State != VanAccepted || !booking.open() || booking.Status != StatusEnRoute {
			return errActionNotAllowed
		}
		t, err := vanTerms(tx, *booking, van)
		if err != nil {
			return err
		}
		place, ok, err := tapPlace(tx, van, request.Position, ArrivalReadingAge, now)
		if err != nil {
			return err
		}
		if !ok {
			return errLocationNeeded
		}
		if err := atPlace(*booking, place, t.geofence); err != nil {
			return err
		}
		if err := tx.Model(&vanRow{}).Where("id = ? AND state = ?", van.ID, VanAccepted).Updates(map[string]any{"arrived_at": now, "updated_at": now}).Error; err != nil {
			return fmt.Errorf("mark arrived: %w", err)
		}
		due := now.Add(time.Duration(t.waitMinutes) * time.Minute)
		setStatus(booking, StatusArrived, now)
		booking.DueAt, booking.WaitingToldAt, booking.StuckToldAt = &due, nil, nil
		if err := saveBooking(tx, booking, now); err != nil {
			return err
		}
		if err := service.tellCustomer(tx, *booking, notify.CustomerBookingArrived); err != nil {
			return err
		}
		return service.tellOffice(tx, *booking, notify.OfficeBookingOfferChanged)
	})
}

// NoShow is the Driver saying the customer did not come (rule 13, decision
// Q3): only after the CPO's wait, with a fresh reading inside the geofence.
// It bills the door fee and closes the booking. Never automatic.
func (service *Service) NoShow(ctx context.Context, principal driverauth.Principal, bookingID uuid.UUID, request TripRequest) (DriverCurrentView, error) {
	if err := validPosition(request.Position); err != nil {
		return DriverCurrentView{}, err
	}
	return service.driverTap(ctx, principal, bookingID, func(tx *gorm.DB, booking *bookingRow, van vanRow, now time.Time) error {
		if booking.Status == StatusNoShow && van.State == VanEnded && van.EndReason != nil && *van.EndReason == CloseNoShow {
			return nil // a repeat
		}
		if van.State != VanAccepted || !booking.open() || booking.Status != StatusArrived || van.ArrivedAt == nil {
			return errActionNotAllowed
		}
		t, err := vanTerms(tx, *booking, van)
		if err != nil {
			return err
		}
		if now.Before(van.ArrivedAt.Add(time.Duration(t.waitMinutes) * time.Minute)) {
			return errWaitNotOver
		}
		place, ok, err := tapPlace(tx, van, request.Position, ArrivalReadingAge, now)
		if err != nil {
			return err
		}
		if !ok {
			return errLocationNeeded
		}
		if err := atPlace(*booking, place, t.geofence); err != nil {
			return err
		}
		bill := billing{reason: BillNoShow, base: t.doorBase(), gstPercent: t.gstPercent}
		if err := service.closeBooking(tx, booking, StatusNoShow, CloseNoShow, bill, now); err != nil {
			return err
		}
		return service.tellClosed(tx, *booking, nil)
	})
}

// CannotCharge is the Driver at the door unable to charge the car (rule 13,
// decision Q14). A customer reason bills the door fee; a CPO reason bills
// nothing and tells the office.
func (service *Service) CannotCharge(ctx context.Context, principal driverauth.Principal, bookingID uuid.UUID, request CannotChargeRequest) (DriverCurrentView, error) {
	customer, ok := customerSide(request.Reason)
	if !ok {
		return DriverCurrentView{}, errCannotChargeReason
	}
	return service.driverTap(ctx, principal, bookingID, func(tx *gorm.DB, booking *bookingRow, van vanRow, now time.Time) error {
		if booking.Status == StatusFailed && booking.CannotChargeReason != nil && van.State == VanEnded {
			return nil // a repeat
		}
		if van.State != VanAccepted || !booking.open() || booking.Status != StatusArrived {
			return errActionNotAllowed
		}
		t, err := vanTerms(tx, *booking, van)
		if err != nil {
			return err
		}
		bill := freeBill(t)
		if customer {
			bill = billing{reason: BillCannotCharge, base: t.doorBase(), gstPercent: t.gstPercent}
		}
		reason := request.Reason
		booking.CannotChargeReason = &reason
		if err := service.closeBooking(tx, booking, StatusFailed, CloseCannotCharge, bill, now); err != nil {
			return err
		}
		if !customer {
			if err := service.tellOffice(tx, *booking, notify.OfficeBookingProblem); err != nil {
				return err
			}
		}
		return service.tellClosed(tx, *booking, nil)
	})
}

// tellClosed sends the close messages: the customer (bill and invoice when
// paid, else the booking changed), the office and the Driver of the van that
// served it (skip when that Driver made the close).
func (service *Service) tellClosed(tx *gorm.DB, booking bookingRow, driverID *uuid.UUID) error {
	eventType := notify.CustomerBookingChanged
	if booking.BillStatus != nil && *booking.BillStatus == BillBilled {
		eventType = notify.CustomerBookingClosed
	}
	if err := service.tellCustomer(tx, booking, eventType); err != nil {
		return err
	}
	if driverID != nil {
		if err := service.tellDriver(tx, booking, *driverID, notify.DriverBookingCancelled, uuid.Nil); err != nil {
			return err
		}
	}
	return service.tellOffice(tx, booking, notify.OfficeBookingOfferChanged)
}
