package roaming

// Office tools for van bookings (3b Stop C): the machinery CPO staff routes
// call. Every method takes the staff login (auth.Principal); the CPO always
// comes from the login, never from input. Reads check the permission named
// on the method; writes take the CPO row lock first (the order every booking
// writer uses), check the permission again inside the transaction, write an
// audit row and tell the customer, the Drivers and the office stream.
// Errors are *auth.APIError (status, code, message); anything else is 500.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cow"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowpricing"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/maps"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

// Office close and end reasons.
const (
	CloseOfficeCancelled = "OFFICE_CANCELLED"
	EndOfficeReassigned  = "OFFICE_REASSIGNED"
	auditBooking         = "cow_roaming_booking"
	maxOfficeReason      = 500
)

// OfficeAssignRequest gives a booking at the van list one van.
type OfficeAssignRequest struct {
	Version int64     `json:"version"`
	UnitID  uuid.UUID `json:"unit_id"`
}

// OfficeReassignRequest moves a booking to another van before the first
// van arrives. Reason is optional (kept in the audit row).
type OfficeReassignRequest struct {
	Version int64     `json:"version"`
	UnitID  uuid.UUID `json:"unit_id"`
	Reason  *string   `json:"reason,omitempty"`
}

// OfficeCancelRequest cancels a booking at no cost to the customer.
type OfficeCancelRequest struct {
	Version int64  `json:"version"`
	Reason  string `json:"reason"`
}

func officeAPIError(status int, code, message string) *auth.APIError {
	return &auth.APIError{Status: status, Code: code, Message: message}
}

var (
	errOfficeVersion = officeAPIError(http.StatusBadRequest, "version_required", "Send the booking's current version.")
	errOfficeUnit    = officeAPIError(http.StatusBadRequest, "invalid_unit_id", "Send the van (unit_id) to offer.")
	errOfficeReason  = officeAPIError(http.StatusBadRequest, "invalid_reason",
		"Send a reason of 1 to 500 characters.")
	errOfficeVanNotAvailable = officeAPIError(http.StatusConflict, "van_not_available",
		"This van cannot take the booking now. Open the van list again.")
	errOfficeSameVan = officeAPIError(http.StatusConflict, "same_van",
		"The booking is already with this van. Pick another van.")
	errOfficeChargeStarted = officeAPIError(http.StatusConflict, "booking_charge_started",
		"Charging has started on this booking. Stop the charge instead; the booking then closes with its normal bill.")
	errOfficeCustomer = officeAPIError(http.StatusConflict, "customer_unavailable",
		"The customer can no longer book a van (account or CoW access is off).")
	errOfficeCustomerCharging = officeAPIError(http.StatusConflict, "customer_charging_open",
		"The customer has another charge open. Wait for it to end.")
)

// officeErr turns the shared van booking errors (customer API errors) into
// the staff error type, so a staff route writes every error the same way.
func officeErr(err error) error {
	if err == nil {
		return nil
	}
	var staff *auth.APIError
	if errors.As(err, &staff) {
		return staff
	}
	var shared *customerauth.APIError
	if errors.As(err, &shared) {
		return officeAPIError(shared.Status, shared.Code, shared.Message)
	}
	return err
}

// officeCPO checks a read permission and returns the staff member's CPO.
func (service *Service) officeCPO(ctx context.Context, principal auth.Principal, permission string) (uuid.UUID, error) {
	if err := cow.Authorize(ctx, service.database.WithContext(ctx), principal, permission); err != nil {
		return uuid.Nil, err
	}
	return *principal.CPOID, nil
}

// officeWrite runs one staff change under the CPO row lock with the
// permission checked again inside the transaction.
func (service *Service) officeWrite(ctx context.Context, principal auth.Principal, permission string, apply func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error) error {
	cpoID, err := service.officeCPO(ctx, principal, permission)
	if err != nil {
		return err
	}
	now := service.now()
	err = service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockCPO(tx, cpoID); err != nil {
			return err
		}
		if err := cow.Authorize(ctx, tx, principal, permission); err != nil {
			return err
		}
		return apply(tx, cpoID, now)
	})
	return officeErr(err)
}

func writeBookingAudit(tx *gorm.DB, cpoID, userID uuid.UUID, action string, bookingID uuid.UUID, details models.JSONB, now time.Time) error {
	actor := userID
	record := models.AuditLog{ID: uuid.New(), CPOID: &cpoID, UserID: &actor, Action: action, Entity: auditBooking, EntityID: &bookingID, Details: details, CreatedAt: now}
	if err := tx.Create(&record).Error; err != nil {
		return fmt.Errorf("audit booking: %w", err)
	}
	return nil
}

func officeReason(raw string, required bool) (*string, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		if required {
			return nil, errOfficeReason
		}
		return nil, nil
	}
	if len([]rune(text)) > maxOfficeReason {
		return nil, errOfficeReason
	}
	return &text, nil
}

func loadOfficeBooking(tx *gorm.DB, cpoID, bookingID uuid.UUID, lock bool) (bookingRow, error) {
	booking, ok, err := loadBooking(tx, cpoID, bookingID, lock)
	if err != nil {
		return bookingRow{}, err
	}
	if !ok {
		return bookingRow{}, officeErr(errBookingNotFound)
	}
	return booking, nil
}

func customerGroup(tx *gorm.DB, cpoID, customerID uuid.UUID) (*uuid.UUID, error) {
	var rows []struct {
		UserGroupID *uuid.UUID `gorm:"column:user_group_id"`
	}
	if err := tx.Raw(`SELECT user_group_id FROM customers WHERE cpo_id = ? AND id = ?`, cpoID, customerID).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load customer group: %w", err)
	}
	if len(rows) != 1 {
		return nil, errOfficeCustomer
	}
	return rows[0].UserGroupID, nil
}

// OfficeAssign gives a booking that is back at the van list one van chosen
// by the office (cow.dispatch.override; decision Q16 and Stop C points 3, 5):
// one fresh maps lookup that does not count toward the customer's limit, the
// customer's wallet must cover the van's minimum, and the van gets the same
// 2-minute offer, marked "given by office". A van that already declined or
// missed this booking may be given again. A repeat of the same assign while
// the offer runs answers the booking as it is.
func (service *Service) OfficeAssign(ctx context.Context, principal auth.Principal, bookingID uuid.UUID, request OfficeAssignRequest) (OfficeBookingDetail, error) {
	ctx = requireContext(ctx)
	if request.Version <= 0 {
		return OfficeBookingDetail{}, errOfficeVersion
	}
	if request.UnitID == uuid.Nil {
		return OfficeBookingDetail{}, errOfficeUnit
	}
	cpoID, err := service.officeCPO(ctx, principal, cpopermissions.CowDispatchOverride)
	if err != nil {
		return OfficeBookingDetail{}, err
	}
	database := service.database.WithContext(ctx)
	before, err := loadOfficeBooking(database, cpoID, bookingID, false)
	if err != nil {
		return OfficeBookingDetail{}, err
	}
	repeat, err := officeOfferRunning(database, before, request.UnitID)
	if err != nil {
		return OfficeBookingDetail{}, err
	}
	if repeat {
		return service.OfficeBooking(ctx, principal, bookingID)
	}
	if before.Version != request.Version {
		return OfficeBookingDetail{}, officeErr(errBookingChanged)
	}
	if !before.open() || before.Status != StatusPicking {
		return OfficeBookingDetail{}, officeErr(errActionNotAllowed)
	}
	// The maps lookup runs before the transaction: never under the CPO lock.
	now := service.now()
	check, car, err := service.officeQuote(ctx, database, before, request.UnitID, now)
	if err != nil {
		return OfficeBookingDetail{}, officeErr(err)
	}
	userID := principal.UserID
	err = service.officeWrite(ctx, principal, cpopermissions.CowDispatchOverride, func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error {
		booking, err := loadOfficeBooking(tx, cpoID, bookingID, true)
		if err != nil {
			return err
		}
		if repeat, err := officeOfferRunning(tx, booking, request.UnitID); err != nil || repeat {
			return err
		}
		if booking.Version != request.Version {
			return errBookingChanged
		}
		if !booking.open() || booking.Status != StatusPicking {
			return errActionNotAllowed
		}
		customer := customerauth.Principal{CPOID: cpoID, CustomerID: booking.CustomerID}
		if err := service.customers.RequireCowCustomer(ctx, tx, customer, true); err != nil {
			var refused *customerauth.APIError
			if errors.As(err, &refused) {
				return errOfficeCustomer
			}
			return err
		}
		if err := customerauth.RequireCommercialAdmission(tx, cpoID, now); err != nil {
			return err
		}
		open, err := customerauth.CustomerHasOpenCharging(tx, cpoID, booking.CustomerID)
		if err != nil {
			return err
		}
		if open {
			return errOfficeCustomerCharging
		}
		drivers, err := confirmUnderLock(tx, cpoID, check, car, now)
		if errors.Is(err, errVanJustTaken) {
			return errOfficeVanNotAvailable
		}
		if err != nil {
			return err
		}
		money, err := customerauth.BookingMoney(tx, cpoID, booking.CustomerID, booking.WalletID, true)
		if err != nil {
			return err
		}
		hold, ok, err := loadHold(tx, cpoID, booking.ID, true)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("booking %s has no hold row", booking.ID)
		}
		if hold.Status == HoldHeld {
			money = money.Add(hold.Amount)
		}
		amount, err := holdFor(check, money)
		if err != nil {
			return officeAPIError(http.StatusConflict, "wallet_top_up_needed",
				"The customer's wallet does not cover this van's minimum price.")
		}
		expires, err := service.offerVans(tx, booking, check, drivers, giver{by: GivenByOffice, userID: &userID}, now)
		if err != nil {
			if errors.Is(err, errVanJustTaken) {
				return errOfficeVanNotAvailable
			}
			return err
		}
		change := "PLACED"
		if hold.Status == HoldHeld {
			change = "RESIZED"
		}
		if _, err := changeHold(tx, hold, amount, HoldHeld, change, "Office gave a van", nil, now); err != nil {
			return err
		}
		setStatus(&booking, StatusOffered, now)
		booking.DueAt, booking.LastOutcome = &expires, nil
		if err := saveBooking(tx, &booking, now); err != nil {
			return err
		}
		van := check.vans[0]
		if err := writeBookingAudit(tx, cpoID, userID, "COW_ROAMING_BOOKING_OFFICE_ASSIGNED", booking.ID, models.JSONB{
			"unit_id": request.UnitID.String(), "slab_ordinal": van.Quote.SlabOrdinal, "minimum_total": fixed(van.Quote.MinimumTotal, 2),
			"hold_amount": fixed(amount, 2)}, now); err != nil {
			return err
		}
		if err := service.tellCustomer(tx, booking, notify.CustomerBookingChanged); err != nil {
			return err
		}
		return service.tellOffice(tx, booking, notify.OfficeBookingOfferChanged)
	})
	if err != nil {
		return OfficeBookingDetail{}, err
	}
	return service.OfficeBooking(ctx, principal, bookingID)
}

// officeOfferRunning reports a live office offer of this van on the booking
// (the assign or reassign already happened: a repeat).
func officeOfferRunning(tx *gorm.DB, booking bookingRow, unitID uuid.UUID) (bool, error) {
	if !booking.open() || booking.Status != StatusOffered {
		return false, nil
	}
	var count int64
	if err := tx.Model(&vanRow{}).Where("cpo_id = ? AND booking_id = ? AND unit_id = ? AND state = ? AND given_by = ?",
		booking.CPOID, booking.ID, unitID, VanOffered, GivenByOffice).Count(&count).Error; err != nil {
		return false, fmt.Errorf("load office offer: %w", err)
	}
	return count > 0, nil
}

// officeQuote prices one van for the booking's car and pin with one fresh
// office lookup (not in the customer's limit).
func (service *Service) officeQuote(ctx context.Context, database *gorm.DB, booking bookingRow, unitID uuid.UUID, now time.Time) (tapCheck, Car, error) {
	snapshot, err := booking.serviceContext()
	if err != nil {
		return tapCheck{}, Car{}, err
	}
	car, err := carFromSnapshot(snapshot.Vehicle)
	if err != nil {
		return tapCheck{}, Car{}, err
	}
	group, err := customerGroup(database, booking.CPOID, booking.CustomerID)
	if err != nil {
		return tapCheck{}, Car{}, err
	}
	zone, ok, err := LoadServiceZone(database, booking.CPOID, booking.ZoneID, group, now)
	if err != nil {
		return tapCheck{}, Car{}, err
	}
	if !ok {
		return tapCheck{}, Car{}, officeAPIError(http.StatusConflict, "zone_not_selling",
			"The booking's Zone has no ROAMING price or policy now.")
	}
	pin := maps.Point{Latitude: booking.ServiceLatitude, Longitude: booking.ServiceLongitude}
	priced, err := PriceVans(ctx, database, service.maps, PriceRequest{CPOID: booking.CPOID, CustomerID: booking.CustomerID, Zone: zone,
		Pin: pin, Car: car, Only: map[uuid.UUID]bool{unitID: true}, Fresh: true, Office: true, Now: now})
	if err != nil {
		return tapCheck{}, Car{}, mapsError(err)
	}
	if len(priced.Vans) != 1 {
		return tapCheck{}, Car{}, errOfficeVanNotAvailable
	}
	return tapCheck{zone: zone, vans: priced.Vans, priceAnswer: priced}, car, nil
}

// OfficeReassign moves a booking to another van until the first van arrives
// (cow.jobs.reassign; decision Q15 and Stop C point 4). The first van's row
// ends with no penalty for its Driver; the new van gets a 2-minute office
// offer at the customer's frozen price (the first van's quote is copied; only
// the van, its Driver and its Spare change), so the energy cap becomes the
// smaller of the old budget and the new van's Spare. The 6-digit code is
// dropped: the new Driver's accept makes a new one. If the new Driver
// declines or misses the offer, the booking goes back to the van list, the
// hold is released and the customer is told, like any lost offer.
func (service *Service) OfficeReassign(ctx context.Context, principal auth.Principal, bookingID uuid.UUID, request OfficeReassignRequest) (OfficeBookingDetail, error) {
	ctx = requireContext(ctx)
	if request.Version <= 0 {
		return OfficeBookingDetail{}, errOfficeVersion
	}
	if request.UnitID == uuid.Nil {
		return OfficeBookingDetail{}, errOfficeUnit
	}
	var reason *string
	if request.Reason != nil {
		var err error
		if reason, err = officeReason(*request.Reason, true); err != nil {
			return OfficeBookingDetail{}, err
		}
	}
	userID := principal.UserID
	err := service.officeWrite(ctx, principal, cpopermissions.CowJobsReassign, func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error {
		booking, err := loadOfficeBooking(tx, cpoID, bookingID, true)
		if err != nil {
			return err
		}
		if repeat, err := officeOfferRunning(tx, booking, request.UnitID); err != nil || repeat {
			return err
		}
		if booking.Version != request.Version {
			return errBookingChanged
		}
		if !booking.open() || (booking.Status != StatusAccepted && booking.Status != StatusEnRoute) {
			return errActionNotAllowed
		}
		old, ok, err := acceptedVan(tx, booking, true)
		if err != nil {
			return err
		}
		if !ok || old.ArrivedAt != nil {
			return errActionNotAllowed
		}
		if old.UnitID == request.UnitID {
			return errOfficeSameVan
		}
		snapshot, err := booking.serviceContext()
		if err != nil {
			return err
		}
		car, err := carFromSnapshot(snapshot.Vehicle)
		if err != nil {
			return err
		}
		settings, err := cowpricing.LoadRoamingSettings(tx, cpoID, booking.ZoneID)
		if err != nil {
			return err
		}
		vans, err := cowfleet.RoamingVans(tx, cowfleet.RoamingEligibilityInput{CPOID: cpoID, ZoneID: booking.ZoneID,
			CarConnectorTypes: car.ConnectorTypes, Settings: settings, Now: now})
		if err != nil {
			return err
		}
		var chosen *cowfleet.RoamingVan
		for i := range vans {
			if vans[i].UnitID == request.UnitID {
				chosen = &vans[i]
			}
		}
		if chosen == nil || !chosen.Eligible || chosen.DriverID == nil {
			return errOfficeVanNotAvailable
		}
		if err := endVan(tx, old, VanEnded, EndOfficeReassigned, now); err != nil {
			return err
		}
		expires := now.Add(time.Duration(settings.OfferSeconds) * time.Second)
		quote := models.JSONB{}
		for key, value := range old.QuoteSnapshot {
			quote[key] = value
		}
		quote["reassigned_from_offer_id"] = old.ID.String()
		row := old
		row.ID, row.UnitID, row.DriverID = uuid.New(), chosen.UnitID, *chosen.DriverID
		row.GivenBy, row.GivenByUserID, row.State = GivenByOffice, &userID, VanOffered
		row.OfferedAt, row.OfferExpiresAt, row.RespondedAt, row.DeclineReason = now, expires, nil, nil
		row.DispatchedAt, row.DispatchLatitude, row.DispatchLongitude, row.ArrivedAt = nil, nil, nil, nil
		row.CableStowedAt, row.MovedEarlyAt, row.EndedAt, row.EndReason, row.ChargerOfflineToldSince = nil, nil, nil, nil, nil
		row.SpareWh, row.QuoteSnapshot, row.CreatedAt, row.UpdatedAt = chosen.SpareWh, quote, now, now
		if err := tx.Create(&row).Error; err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return errOfficeVanNotAvailable
			}
			return fmt.Errorf("offer reassigned van: %w", err)
		}
		setStatus(&booking, StatusOffered, now)
		booking.DueAt, booking.LastOutcome = &expires, nil
		booking.CodeCiphertext, booking.CodeKeyID = nil, nil
		booking.WaitingToldAt, booking.StuckToldAt = nil, nil
		if err := saveBooking(tx, &booking, now); err != nil {
			return err
		}
		details := models.JSONB{"from_unit_id": old.UnitID.String(), "to_unit_id": row.UnitID.String(), "from_offer_id": old.ID.String()}
		if reason != nil {
			details["reason"] = *reason
		}
		if err := writeBookingAudit(tx, cpoID, userID, "COW_ROAMING_BOOKING_OFFICE_REASSIGNED", booking.ID, details, now); err != nil {
			return err
		}
		if err := service.tellDriver(tx, booking, old.DriverID, notify.DriverBookingAssignment, old.ID); err != nil {
			return err
		}
		driverID := row.DriverID
		if err := service.notifier.Publish(tx, notify.Notice{Type: notify.DriverRoamingOffer, CPOID: cpoID, DriverID: &driverID,
			ResourceID: booking.ID.String(), Data: models.JSONB{"booking_id": booking.ID.String(), "offer_id": row.ID.String(),
				"driver_id": driverID.String(), "unit_id": row.UnitID.String(), "expires_at": expires.UTC().Format(time.RFC3339)}}); err != nil {
			return err
		}
		if err := service.tellCustomer(tx, booking, notify.CustomerBookingChanged); err != nil {
			return err
		}
		return service.tellOffice(tx, booking, notify.OfficeBookingOfferChanged)
	})
	if err != nil {
		return OfficeBookingDetail{}, err
	}
	return service.OfficeBooking(ctx, principal, bookingID)
}

// OfficeCancel cancels a booking at no cost to the customer (cow.jobs.cancel;
// decision Q17 and Stop C point 2): from the van list up to the door, before
// the first charge starts. Once charging has started the office stops the
// charge instead (the existing CPO close of the charge); the booking then
// closes with F + energy and M waived. The reason is kept in the audit row.
// A repeat after the cancel answers the booking as it is.
func (service *Service) OfficeCancel(ctx context.Context, principal auth.Principal, bookingID uuid.UUID, request OfficeCancelRequest) (OfficeBookingDetail, error) {
	ctx = requireContext(ctx)
	if request.Version <= 0 {
		return OfficeBookingDetail{}, errOfficeVersion
	}
	reason, err := officeReason(request.Reason, true)
	if err != nil {
		return OfficeBookingDetail{}, err
	}
	userID := principal.UserID
	err = service.officeWrite(ctx, principal, cpopermissions.CowJobsCancel, func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error {
		booking, err := loadOfficeBooking(tx, cpoID, bookingID, true)
		if err != nil {
			return err
		}
		if booking.Status == StatusCancelled && booking.CloseReason != nil && *booking.CloseReason == CloseOfficeCancelled {
			return nil // a repeat
		}
		if booking.Version != request.Version {
			return errBookingChanged
		}
		if !booking.open() {
			return errActionNotAllowed
		}
		statusBefore := booking.Status
		switch booking.Status {
		case StatusPicking, StatusOffered, StatusAccepted, StatusEnRoute, StatusArrived:
		case StatusCharging:
			return errOfficeChargeStarted
		default:
			return errActionNotAllowed
		}
		facts, err := loadChargeFacts(tx, booking)
		if err != nil {
			return err
		}
		if facts.started() || facts.busy() {
			return errOfficeChargeStarted
		}
		vans, err := loadVans(tx, cpoID, booking.ID, cowfleet.LiveBookingVanStates, true)
		if err != nil {
			return err
		}
		accepted, hasAccepted := vanRow{}, false
		for _, van := range vans {
			if van.State == VanAccepted {
				accepted, hasAccepted = van, true
			}
		}
		if hasAccepted {
			// A van was on its way or at the door: close with a ₹0 bill so
			// the booking shows "nothing to pay".
			t, err := vanTerms(tx, booking, accepted)
			if err != nil {
				return err
			}
			if err := service.closeBooking(tx, &booking, StatusCancelled, CloseOfficeCancelled, freeBill(t), now); err != nil {
				return err
			}
		} else {
			for _, van := range vans {
				if err := endVan(tx, van, VanCancelled, CloseOfficeCancelled, now); err != nil {
					return err
				}
			}
			if err := releaseHold(tx, cpoID, booking.ID, "Office cancelled", now); err != nil {
				return err
			}
			close := CloseOfficeCancelled
			setStatus(&booking, StatusCancelled, now)
			booking.ClosedAt, booking.CloseReason, booking.DueAt = &now, &close, nil
			booking.CodeCiphertext, booking.CodeKeyID = nil, nil
			if err := saveBooking(tx, &booking, now); err != nil {
				return err
			}
		}
		if err := writeBookingAudit(tx, cpoID, userID, "COW_ROAMING_BOOKING_OFFICE_CANCELLED", booking.ID,
			models.JSONB{"reason": *reason, "status_before": statusBefore}, now); err != nil {
			return err
		}
		for _, van := range vans {
			eventType := notify.DriverRoamingOfferWithdrawn
			if van.State == VanAccepted {
				eventType = notify.DriverBookingAssignment
			}
			if err := service.tellDriver(tx, booking, van.DriverID, eventType, van.ID); err != nil {
				return err
			}
		}
		if err := service.tellCustomer(tx, booking, notify.CustomerBookingOfficeCancelled); err != nil {
			return err
		}
		return service.tellOffice(tx, booking, notify.OfficeBookingOfferChanged)
	})
	if err != nil {
		return OfficeBookingDetail{}, err
	}
	return service.OfficeBooking(ctx, principal, bookingID)
}
