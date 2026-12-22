package roaming

import (
	"context"
	"crypto/rand"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Van row end reasons written here.
const (
	EndOtherVanAccepted = "OTHER_VAN_ACCEPTED"
	EndDeclined         = "DECLINED"
	EndOfferExpired     = "OFFER_EXPIRED"
)

// DeclineRequest is POST /api/v1/driver/roaming/offers/{offer_id}/decline.
type DeclineRequest struct {
	Reason *string `json:"reason,omitempty"`
}

var (
	errOfferNotFound = apiError(http.StatusNotFound, "offer_not_found", "The request was not found.")
	errOfferGone     = apiError(http.StatusConflict, "offer_expired", "This request is no longer open.")
	errNotOnShift    = apiError(http.StatusConflict, "duty_not_active", "Start duty before answering requests.")
	errDeclineReason = apiError(http.StatusBadRequest, "invalid_reason", "The reason must be 1 to 500 characters.")
	errJobNotFound   = apiError(http.StatusNotFound, "booking_not_found", "The booking was not found.")
	errNoCodeKey     = fmt.Errorf("roaming: no code key configured")
)

// DriverQuote is the price a Driver sees (no wallet hold).
type DriverQuote struct {
	SlabOrdinal   int    `json:"slab_ordinal"`
	VisitFees     string `json:"visit_fees"`
	MinimumCharge string `json:"minimum_charge"`
	PricePerKWh   string `json:"price_per_kwh"`
}

// DriverCar is the customer's car as the Driver sees it.
type DriverCar struct {
	BatteryCapacityWh *int64   `json:"battery_capacity_wh"`
	ConnectorTypes    []string `json:"connector_types"`
}

// DriverOffer is an open request to the Driver's van (A10: area only).
type DriverOffer struct {
	OfferID     uuid.UUID   `json:"offer_id"`
	BookingID   uuid.UUID   `json:"booking_id"`
	OfferedAt   time.Time   `json:"offered_at"`
	ExpiresAt   time.Time   `json:"expires_at"`
	Area        string      `json:"area"`
	RoadKM      *string     `json:"road_km"`
	MinutesAway *int        `json:"minutes_away"`
	Car         DriverCar   `json:"car"`
	Quote       DriverQuote `json:"quote"`
}

// DriverJob is the booking the Driver accepted (A10: full place and
// customer first name and phone; never the customer's code).
type DriverJob struct {
	BookingID   uuid.UUID   `json:"booking_id"`
	OfferID     uuid.UUID   `json:"offer_id"`
	Status      string      `json:"status"`
	AcceptedAt  time.Time   `json:"accepted_at"`
	Customer    PersonRef   `json:"customer"`
	Place       PlaceRef    `json:"place"`
	Car         DriverCar   `json:"car"`
	RoadKM      *string     `json:"road_km"`
	MinutesAway *int        `json:"minutes_away"`
	Quote       DriverQuote `json:"quote"`
	// Trip (3b): set off and arrival times, when a no-show may be marked,
	// and what the Driver may do now.
	DispatchedAt   *time.Time `json:"dispatched_at"`
	ArrivedAt      *time.Time `json:"arrived_at"`
	WaitEndsAt     *time.Time `json:"wait_ends_at"`
	AllowedActions []string   `json:"allowed_actions"`
	// Charging (3b Stop B): at the door and after; after the close the job
	// stays until "cable stowed" (ClosedAt set).
	Charging    *DriverCharging `json:"charging"`
	ClosedAt    *time.Time      `json:"closed_at"`
	CloseReason *string         `json:"close_reason"`
}

// DriverCurrentView is GET /api/v1/driver/roaming/current.
type DriverCurrentView struct {
	Offer *DriverOffer `json:"offer"`
	Job   *DriverJob   `json:"job"`
}

func driverQuote(van vanRow) DriverQuote {
	return DriverQuote{SlabOrdinal: van.SlabOrdinal, VisitFees: fixed(van.VisitFees, 2), MinimumCharge: fixed(van.MinimumCharge, 2), PricePerKWh: fixed(van.PricePerKWh, 2)}
}

func area(locality, city string) string {
	parts := []string{}
	for _, part := range []string{strings.TrimSpace(locality), strings.TrimSpace(city)} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, ", ")
}

// GetDriverCurrent is the Driver's open request and accepted booking.
func (service *Service) GetDriverCurrent(ctx context.Context, principal driverauth.Principal) (DriverCurrentView, error) {
	ctx = requireContext(ctx)
	return service.driverCurrent(service.database.WithContext(ctx), principal)
}

func (service *Service) driverCurrent(tx *gorm.DB, principal driverauth.Principal) (DriverCurrentView, error) {
	view := DriverCurrentView{}
	var vans []vanRow
	if err := tx.Where("cpo_id = ? AND driver_id = ? AND state IN ?", principal.CPOID, principal.DriverID, cowfleet.LiveBookingVanStates).
		Order("offered_at, id").Find(&vans).Error; err != nil {
		return view, fmt.Errorf("load driver vans: %w", err)
	}
	now := service.now()
	for _, van := range vans {
		booking, ok, err := loadBooking(tx, principal.CPOID, van.BookingID, false)
		if err != nil {
			return view, err
		}
		if !ok {
			continue
		}
		// After the close the job stays until "cable stowed" (rule 16).
		if !booking.open() && van.State != VanAccepted {
			continue
		}
		snapshot, err := booking.serviceContext()
		if err != nil {
			return view, err
		}
		car := DriverCar{BatteryCapacityWh: snapshot.Vehicle.BatteryCapacityWh, ConnectorTypes: []string{}}
		if snapshot.Vehicle.ConnectorTypes != nil {
			car.ConnectorTypes = *snapshot.Vehicle.ConnectorTypes
		}
		km, mins := roadOf(van)
		if van.State == VanOffered {
			if !now.Before(van.OfferExpiresAt) {
				continue
			}
			view.Offer = &DriverOffer{OfferID: van.ID, BookingID: booking.ID, OfferedAt: van.OfferedAt.UTC(), ExpiresAt: van.OfferExpiresAt.UTC(),
				Area: area(snapshot.Address.Locality, snapshot.Address.City), RoadKM: km, MinutesAway: mins, Car: car, Quote: driverQuote(van)}
			continue
		}
		address := snapshot.Address
		job := DriverJob{BookingID: booking.ID, OfferID: van.ID, Status: booking.Status, Car: car, RoadKM: km, MinutesAway: mins, Quote: driverQuote(van),
			Place: PlaceRef{Label: address.Label, Line1: address.Line1, Line2: address.Line2, Locality: address.Locality, Landmark: address.Landmark,
				City: address.City, PostalCode: address.PostalCode, Latitude: booking.ServiceLatitude, Longitude: booking.ServiceLongitude}}
		if van.RespondedAt != nil {
			job.AcceptedAt = van.RespondedAt.UTC()
		}
		job.DispatchedAt, job.ArrivedAt = utcPointer(van.DispatchedAt), utcPointer(van.ArrivedAt)
		if job.Charging, err = driverCharging(tx, booking, van, car.ConnectorTypes, now); err != nil {
			return view, err
		}
		job.AllowedActions = driverJobActions(booking, job.Charging)
		job.ClosedAt, job.CloseReason = utcPointer(booking.ClosedAt), booking.CloseReason
		if booking.Status == StatusArrived && van.ArrivedAt != nil {
			t, err := vanTerms(tx, booking, van)
			if err != nil {
				return view, err
			}
			ends := van.ArrivedAt.Add(time.Duration(t.waitMinutes) * time.Minute).UTC()
			job.WaitEndsAt = &ends
		}
		var customers []struct {
			FullName string  `gorm:"column:full_name"`
			Phone    *string `gorm:"column:phone"`
		}
		if err := tx.Raw(`SELECT full_name, phone FROM customers WHERE cpo_id = ? AND id = ?`, booking.CPOID, booking.CustomerID).Scan(&customers).Error; err != nil {
			return view, fmt.Errorf("load customer: %w", err)
		}
		if len(customers) == 1 {
			job.Customer = PersonRef{FirstName: firstName(customers[0].FullName), Phone: customers[0].Phone}
		}
		view.Job = &job
	}
	return view, nil
}

// loadDriverVan returns the Driver's own van row by id (404 otherwise).
func loadDriverVan(tx *gorm.DB, principal driverauth.Principal, offerID uuid.UUID) (vanRow, error) {
	var rows []vanRow
	if err := tx.Clauses(lockClause(true)...).Where("cpo_id = ? AND id = ? AND driver_id = ?", principal.CPOID, offerID, principal.DriverID).Find(&rows).Error; err != nil {
		return vanRow{}, fmt.Errorf("load offer: %w", err)
	}
	if len(rows) != 1 {
		return vanRow{}, errOfferNotFound
	}
	return rows[0], nil
}

// newCode is a random 6-digit code.
func newCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// AcceptOffer is the Driver's yes. The first Driver to accept wins; every
// other van still offered for the booking is withdrawn (not a miss for its
// Driver).
func (service *Service) AcceptOffer(ctx context.Context, principal driverauth.Principal, offerID uuid.UUID) (DriverCurrentView, error) {
	ctx = requireContext(ctx)
	if service.codes == nil {
		return DriverCurrentView{}, errNoCodeKey
	}
	now := service.now()
	var view DriverCurrentView
	err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockCPO(tx, principal.CPOID); err != nil {
			return err
		}
		van, err := loadDriverVan(tx, principal, offerID)
		if err != nil {
			return err
		}
		if van.State == VanAccepted {
			view, err = service.driverCurrent(tx, principal)
			return err
		}
		if van.State != VanOffered || !now.Before(van.OfferExpiresAt) {
			return errOfferGone
		}
		onShift, err := cowfleet.DriverOnShift(tx, principal.CPOID, principal.DriverID, now, true)
		if err != nil {
			return err
		}
		if !onShift {
			return errNotOnShift
		}
		var drivers []uuid.UUID
		if err := tx.Raw(`SELECT driver_id FROM cow_unit_driver_assignments WHERE cpo_id = ? AND unit_id = ? AND ended_at IS NULL`,
			principal.CPOID, van.UnitID).Scan(&drivers).Error; err != nil {
			return fmt.Errorf("load van driver: %w", err)
		}
		if len(drivers) != 1 || drivers[0] != principal.DriverID {
			return errOfferGone
		}
		booking, ok, err := loadBooking(tx, principal.CPOID, van.BookingID, true)
		if err != nil {
			return err
		}
		if !ok || !booking.open() || booking.Status != StatusOffered {
			return errOfferGone
		}
		if err := tx.Model(&vanRow{}).Where("id = ? AND state = ?", van.ID, VanOffered).
			Updates(map[string]any{"state": VanAccepted, "responded_at": now, "updated_at": now}).Error; err != nil {
			return fmt.Errorf("accept offer: %w", err)
		}
		others, err := loadVans(tx, booking.CPOID, booking.ID, []string{VanOffered}, true)
		if err != nil {
			return err
		}
		for _, other := range others {
			if other.ID == van.ID {
				continue
			}
			if err := endVan(tx, other, VanCancelled, EndOtherVanAccepted, now); err != nil {
				return err
			}
			if err := service.tellDriver(tx, booking, other.DriverID, notify.DriverRoamingOfferWithdrawn, other.ID); err != nil {
				return err
			}
		}
		code, err := newCode()
		if err != nil {
			return err
		}
		sealed, err := service.codes.Seal([]byte(code), codeAAD(booking))
		if err != nil {
			return fmt.Errorf("seal booking code: %w", err)
		}
		keyID := service.codes.KeyID()
		setStatus(&booking, StatusAccepted, now)
		booking.DueAt, booking.LastOutcome = nil, nil
		booking.CodeCiphertext, booking.CodeKeyID = sealed, &keyID
		if err := saveBooking(tx, &booking, now); err != nil {
			return err
		}
		hold, ok, err := loadHold(tx, booking.CPOID, booking.ID, true)
		if err != nil {
			return err
		}
		if ok && hold.Status == HoldHeld && van.HoldAmount.LessThan(hold.Amount) {
			vanID := van.ID
			if _, err := changeHold(tx, hold, van.HoldAmount, HoldHeld, "RESIZED", "Van accepted", &vanID, now); err != nil {
				return err
			}
		}
		if err := service.tellCustomer(tx, booking, notify.CustomerBookingAccepted); err != nil {
			return err
		}
		if err := service.tellOffice(tx, booking, notify.OfficeBookingOfferChanged); err != nil {
			return err
		}
		view, err = service.driverCurrent(tx, principal)
		return err
	})
	return view, err
}

// DeclineOffer is the Driver's no (reason optional).
func (service *Service) DeclineOffer(ctx context.Context, principal driverauth.Principal, offerID uuid.UUID, request DeclineRequest) (DriverCurrentView, error) {
	ctx = requireContext(ctx)
	var reason *string
	if request.Reason != nil {
		text := strings.TrimSpace(*request.Reason)
		if text == "" || len([]rune(text)) > 500 {
			return DriverCurrentView{}, errDeclineReason
		}
		reason = &text
	}
	now := service.now()
	var view DriverCurrentView
	err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockCPO(tx, principal.CPOID); err != nil {
			return err
		}
		van, err := loadDriverVan(tx, principal, offerID)
		if err != nil {
			return err
		}
		if van.State == VanDeclined {
			view, err = service.driverCurrent(tx, principal)
			return err
		}
		if van.State != VanOffered {
			return errOfferGone
		}
		booking, ok, err := loadBooking(tx, principal.CPOID, van.BookingID, true)
		if err != nil {
			return err
		}
		if !ok || !booking.open() || booking.Status != StatusOffered {
			return errOfferGone
		}
		if err := tx.Model(&vanRow{}).Where("id = ? AND state = ?", van.ID, VanOffered).Updates(map[string]any{
			"state": VanDeclined, "responded_at": now, "decline_reason": reason, "ended_at": now, "end_reason": EndDeclined, "updated_at": now,
		}).Error; err != nil {
			return fmt.Errorf("decline offer: %w", err)
		}
		if err := service.afterOfferEnded(tx, &booking, OutcomeDeclined, now); err != nil {
			return err
		}
		view, err = service.driverCurrent(tx, principal)
		return err
	})
	return view, err
}

// afterOfferEnded settles a booking after one of its offers ended (declined
// or expired): back to the van list when none is left, else a smaller hold.
func (service *Service) afterOfferEnded(tx *gorm.DB, booking *bookingRow, outcome string, now time.Time) error {
	remaining, err := loadVans(tx, booking.CPOID, booking.ID, []string{VanOffered}, true)
	if err != nil {
		return err
	}
	if len(remaining) == 0 {
		if err := service.backToList(tx, booking, outcome, now); err != nil {
			return err
		}
		if err := service.tellCustomer(tx, *booking, notify.CustomerBookingDeclined); err != nil {
			return err
		}
		return service.tellOffice(tx, *booking, notify.OfficeBookingOfferChanged)
	}
	if err := shrinkToOffered(tx, *booking, remaining, now); err != nil {
		return err
	}
	due := remaining[0].OfferExpiresAt
	for _, van := range remaining[1:] {
		if van.OfferExpiresAt.Before(due) {
			due = van.OfferExpiresAt
		}
	}
	booking.DueAt = &due
	if err := saveBooking(tx, booking, now); err != nil {
		return err
	}
	if err := service.tellCustomer(tx, *booking, notify.CustomerBookingChanged); err != nil {
		return err
	}
	return service.tellOffice(tx, *booking, notify.OfficeBookingOfferChanged)
}

// ReleaseBooking is the Driver giving an accepted booking back, any time
// before charging starts: on the way and at the door too (decision Q5). Free
// for the customer, no Driver penalty; the customer is back at the van list.
func (service *Service) ReleaseBooking(ctx context.Context, principal driverauth.Principal, bookingID uuid.UUID) (DriverCurrentView, error) {
	ctx = requireContext(ctx)
	now := service.now()
	var view DriverCurrentView
	err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockCPO(tx, principal.CPOID); err != nil {
			return err
		}
		booking, ok, err := loadBooking(tx, principal.CPOID, bookingID, true)
		if err != nil {
			return err
		}
		if !ok {
			return errJobNotFound
		}
		var vans []vanRow
		if err := tx.Clauses(lockClause(true)...).Where("cpo_id = ? AND booking_id = ? AND driver_id = ? AND state IN ?",
			principal.CPOID, bookingID, principal.DriverID, []string{VanAccepted, VanEnded}).Order("offered_at DESC").Find(&vans).Error; err != nil {
			return fmt.Errorf("load driver booking van: %w", err)
		}
		if len(vans) == 0 {
			return errJobNotFound
		}
		van := vans[0]
		if van.State == VanEnded {
			if van.EndReason != nil && *van.EndReason == OutcomeDriverReleased {
				view, err = service.driverCurrent(tx, principal)
				return err
			}
			return errActionNotAllowed
		}
		if !booking.open() || !releasable(booking.Status) {
			return errActionNotAllowed
		}
		if err := service.releaseAccepted(tx, &booking, van, OutcomeDriverReleased, now); err != nil {
			return err
		}
		view, err = service.driverCurrent(tx, principal)
		return err
	})
	return view, err
}

// releaseAccepted ends the accepted van and puts the booking back at the
// van list (Driver release, Driver off shift).
func (service *Service) releaseAccepted(tx *gorm.DB, booking *bookingRow, van vanRow, outcome string, now time.Time) error {
	if err := endVan(tx, van, VanEnded, outcome, now); err != nil {
		return err
	}
	if err := service.backToList(tx, booking, outcome, now); err != nil {
		return err
	}
	if err := service.tellCustomer(tx, *booking, notify.CustomerBookingDriverCancel); err != nil {
		return err
	}
	return service.tellOffice(tx, *booking, notify.OfficeBookingOfferChanged)
}

// releasable: the Driver may give the booking back until charging starts.
func releasable(status string) bool {
	return status == StatusAccepted || status == StatusEnRoute || status == StatusArrived
}

// driverActions is what the Driver may do in a booking status.
func driverActions(status string) []string {
	switch status {
	case StatusAccepted:
		return []string{DriverSetOff, DriverRelease}
	case StatusEnRoute:
		return []string{DriverArrived, DriverRelease}
	case StatusArrived:
		return []string{DriverNoShow, DriverCannotCharge, DriverRelease}
	}
	return []string{}
}
