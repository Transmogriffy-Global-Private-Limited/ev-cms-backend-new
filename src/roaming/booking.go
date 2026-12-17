package roaming

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// BookingRequest is the first tap: POST /api/v1/app/cow/roaming/bookings.
// One van (send to one) or several (send to all at once, first to accept
// wins), all from the customer's latest search.
type BookingRequest struct {
	SearchID uuid.UUID   `json:"search_id"`
	UnitIDs  []uuid.UUID `json:"unit_ids"`
}

// PickRequest picks again after a decline, an expired offer or a Driver
// release: POST /api/v1/app/cow/roaming/bookings/{id}/picks.
type PickRequest struct {
	SearchID uuid.UUID   `json:"search_id"`
	UnitIDs  []uuid.UUID `json:"unit_ids"`
	Version  int64       `json:"version"`
}

// CancelRequest is POST /api/v1/app/cow/roaming/bookings/{id}/cancel.
// AcceptFee is the cancel fee the app showed (total with GST); it must be
// sent, and equal the fee now, whenever cancelling costs money (decision Q13).
type CancelRequest struct {
	Version   int64   `json:"version"`
	AcceptFee *string `json:"accept_fee,omitempty"`
}

const (
	actionCreate = "CREATE"
	actionPick   = "PICK"
	// maxIdempotencyKey matches cow_roaming_booking_requests.idempotency_key.
	maxIdempotencyKey = 120
)

var (
	errIdempotencyKey = apiError(http.StatusBadRequest, "idempotency_key_required",
		"Send an Idempotency-Key header (1 to 120 characters) with this request.")
	errIdempotencyReused = apiError(http.StatusConflict, "idempotency_key_reused",
		"This Idempotency-Key was already used for another request.")
	errNoVans = apiError(http.StatusBadRequest, "invalid_unit_ids",
		"Send one or more different vans from the list in unit_ids.")
	errSearchForOtherBooking = apiError(http.StatusConflict, "search_expired",
		"This van list was made for another booking. Search again.")
	errVanNotInSearch = apiError(http.StatusBadRequest, "van_not_in_search",
		"A picked van is not in this van list.")
	errVanJustTaken = apiError(http.StatusConflict, "van_just_taken",
		"A van you picked is no longer available. Search again.")
	errQuoteChanged = apiError(http.StatusConflict, "quote_changed",
		"The price of a van you picked has gone up. Search again to see the new price.")
	errTopUpNeeded = apiError(http.StatusConflict, "wallet_top_up_needed",
		"Your wallet does not cover the minimum price of every van you picked. Top up or pick fewer vans.")
	errBookingOpen = apiError(http.StatusConflict, "roaming_booking_open",
		"You already have an open van booking. Open it to continue.")
	errBookingChanged = apiError(http.StatusConflict, "booking_changed",
		"The booking has changed. Read it again and retry.")
	errActionNotAllowed = apiError(http.StatusConflict, "booking_action_not_allowed",
		"This action is not possible in the booking's current state.")
	errVersionRequired = apiError(http.StatusBadRequest, "version_required",
		"Send the booking's current version.")
)

func tooManyVans(limit int) error {
	return apiError(http.StatusBadRequest, "too_many_vans", fmt.Sprintf("Pick at most %d vans in one request.", limit))
}

func idempotencyKey(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if key == "" || len(key) > maxIdempotencyKey {
		return "", errIdempotencyKey
	}
	return key, nil
}

func uniqueUnits(ids []uuid.UUID) ([]uuid.UUID, error) {
	if len(ids) == 0 {
		return nil, errNoVans
	}
	seen := map[uuid.UUID]bool{}
	for _, id := range ids {
		if id == uuid.Nil || seen[id] {
			return nil, errNoVans
		}
		seen[id] = true
	}
	return ids, nil
}

// replayed returns the booking an earlier request with this key made, if any.
func replayed(tx *gorm.DB, principal customerauth.Principal, key, action string, bookingID *uuid.UUID) (uuid.UUID, bool, error) {
	var rows []struct {
		Action    string    `gorm:"column:action"`
		BookingID uuid.UUID `gorm:"column:booking_id"`
	}
	if err := tx.Raw(`SELECT action, booking_id FROM cow_roaming_booking_requests WHERE cpo_id = ? AND customer_id = ? AND idempotency_key = ?`,
		principal.CPOID, principal.CustomerID, key).Scan(&rows).Error; err != nil {
		return uuid.Nil, false, fmt.Errorf("load booking request key: %w", err)
	}
	if len(rows) == 0 {
		return uuid.Nil, false, nil
	}
	if rows[0].Action != action || (bookingID != nil && rows[0].BookingID != *bookingID) {
		return uuid.Nil, false, errIdempotencyReused
	}
	return rows[0].BookingID, true, nil
}

// tapCheck is the fresh re-check of the picked vans before the write.
type tapCheck struct {
	zone        ServiceZone
	vans        []PricedVan
	priceAnswer PriceResult
}

// recheck prices the picked vans again with one fresh maps lookup (rule 28)
// at the current Zone price. A van gone or dearer refuses the tap (A4).
func (service *Service) recheck(ctx context.Context, principal customerauth.Principal, search *searchResult, unitIDs []uuid.UUID, exclude map[uuid.UUID]bool, now time.Time) (tapCheck, error) {
	if search.zone == nil {
		return tapCheck{}, errVanNotInSearch
	}
	if limit := search.zone.Settings.MultiOfferMaxVans; len(unitIDs) > limit {
		return tapCheck{}, tooManyVans(limit)
	}
	only := map[uuid.UUID]bool{}
	seen := map[uuid.UUID]PricedVan{}
	for _, id := range unitIDs {
		van, ok := search.find(id)
		if !ok {
			return tapCheck{}, errVanNotInSearch
		}
		if exclude[id] {
			return tapCheck{}, errVanJustTaken
		}
		only[id] = true
		seen[id] = van
	}
	database := service.database.WithContext(ctx)
	zone, ok, err := LoadServiceZone(database, principal.CPOID, search.zone.ID, principal.Customer.UserGroupID, now)
	if err != nil {
		return tapCheck{}, err
	}
	if !ok {
		return tapCheck{}, errVanJustTaken
	}
	priced, err := PriceVans(ctx, database, service.maps, PriceRequest{CPOID: principal.CPOID, CustomerID: principal.CustomerID, Zone: zone,
		Pin: search.pin, Car: search.car, Exclude: exclude, Only: only, Fresh: true, Now: now})
	if err != nil {
		return tapCheck{}, mapsError(err)
	}
	fresh := map[uuid.UUID]PricedVan{}
	for _, van := range priced.Vans {
		fresh[van.Van.UnitID] = van
	}
	check := tapCheck{zone: zone}
	for _, id := range unitIDs {
		van, ok := fresh[id]
		if !ok {
			return tapCheck{}, errVanJustTaken
		}
		before := seen[id]
		if van.Quote.MinimumTotal.GreaterThan(before.Quote.MinimumTotal) || van.Quote.SlabOrdinal != before.Quote.SlabOrdinal {
			return tapCheck{}, errQuoteChanged
		}
		check.vans = append(check.vans, van)
	}
	check.priceAnswer = priced
	return check, nil
}

// lockCPO takes the CPO row FOR UPDATE: every writer of booking van rows
// holds it (unit_busy relies on it), like a charging start.
func lockCPO(tx *gorm.DB, cpoID uuid.UUID) error {
	var cpo models.CPO
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&cpo, "id = ?", cpoID).Error; err != nil {
		return fmt.Errorf("lock CPO: %w", err)
	}
	return nil
}

// confirmUnderLock repeats rule 6 for the picked vans under the CPO lock and
// returns each van's Driver.
func confirmUnderLock(tx *gorm.DB, cpoID uuid.UUID, check tapCheck, car Car, now time.Time) (map[uuid.UUID]uuid.UUID, error) {
	vans, err := cowfleet.RoamingVans(tx, cowfleet.RoamingEligibilityInput{CPOID: cpoID, ZoneID: check.zone.ID,
		CarConnectorTypes: car.ConnectorTypes, Settings: check.zone.Settings, Now: now})
	if err != nil {
		return nil, err
	}
	byID := map[uuid.UUID]cowfleet.RoamingVan{}
	for _, van := range vans {
		byID[van.UnitID] = van
	}
	drivers := map[uuid.UUID]uuid.UUID{}
	for _, priced := range check.vans {
		van, ok := byID[priced.Van.UnitID]
		if !ok || !van.Eligible || van.DriverID == nil {
			return nil, errVanJustTaken
		}
		drivers[van.UnitID] = *van.DriverID
	}
	return drivers, nil
}

// admit applies the customer rules a new purchase needs (rules 18, 24).
func (service *Service) admit(ctx context.Context, tx *gorm.DB, principal customerauth.Principal, now time.Time) error {
	if err := lockCPO(tx, principal.CPOID); err != nil {
		return err
	}
	if err := service.customers.RequireCowCustomer(ctx, tx, principal, true); err != nil {
		return err
	}
	if err := customerauth.RequireCommercialAdmission(tx, principal.CPOID, now); err != nil {
		return err
	}
	open, err := customerauth.CustomerHasOpenCharging(tx, principal.CPOID, principal.CustomerID)
	if err != nil {
		return err
	}
	if open {
		return customerauth.ChargingSessionAlreadyOpen()
	}
	return nil
}

// holdFor is the hold of a request: the largest of the picked vans' holds,
// capped at the booking money. Every van's minimum must be covered.
func holdFor(check tapCheck, money decimal.Decimal) (decimal.Decimal, error) {
	hold := decimal.Zero
	for _, van := range check.vans {
		if money.LessThan(van.Quote.MinimumTotal) {
			return decimal.Zero, errTopUpNeeded
		}
		if van.Quote.HoldAmount.GreaterThan(hold) {
			hold = van.Quote.HoldAmount
		}
	}
	if hold.GreaterThan(money) {
		hold = money
	}
	return hold.Round(2), nil
}

// How a van was given (cow_roaming_booking_vans.given_by, rule 9).
const (
	GivenByCustomer = "CUSTOMER"
	GivenByOffice   = "OFFICE"
)

// giver is who gave the vans of one request: the customer's pick, or CPO
// staff (office assign) with the staff user.
type giver struct {
	by     string
	userID *uuid.UUID
}

var byCustomer = giver{by: GivenByCustomer}

// offerVans writes one OFFERED row per picked van and tells each Driver.
func (service *Service) offerVans(tx *gorm.DB, booking bookingRow, check tapCheck, drivers map[uuid.UUID]uuid.UUID, given giver, now time.Time) (time.Time, error) {
	expires := now.Add(time.Duration(check.zone.Settings.OfferSeconds) * time.Second)
	answer := check.priceAnswer.Answer
	for _, van := range check.vans {
		row := vanRow{
			ID: uuid.New(), CPOID: booking.CPOID, BookingID: booking.ID, UnitID: van.Van.UnitID, DriverID: drivers[van.Van.UnitID],
			GivenBy: given.by, GivenByUserID: given.userID, State: VanOffered, OfferedAt: now, OfferExpiresAt: expires,
			MapsProvider: answer.Provider, MapsSettingVersion: answer.SettingVersion, MapsMayStoreDistance: answer.MayStoreDistance,
			CowPriceSheetID: check.zone.Price.PriceSheetID, CowPriceVersion: check.zone.Price.PriceVersion,
			SlabOrdinal: van.Quote.SlabOrdinal, MinimumCharge: van.Quote.MinimumCharge, VisitFees: van.Quote.VisitFees,
			PricePerKWh: van.Quote.PricePerKWh, Currency: "INR", SpareWh: van.Van.SpareWh, HoldAmount: van.Quote.HoldAmount,
			QuoteSnapshot: quoteSnapshot(check.zone, van), CreatedAt: now, UpdatedAt: now,
		}
		if answer.MayStoreDistance {
			meters, seconds := van.Leg.DistanceMeters, van.Leg.DurationSeconds
			row.RoadDistanceMeters, row.RoadDurationSeconds = &meters, &seconds
		}
		if err := tx.Create(&row).Error; err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return expires, errVanJustTaken
			}
			return expires, fmt.Errorf("offer van: %w", err)
		}
		driverID := row.DriverID
		if err := service.notifier.Publish(tx, notify.Notice{Type: notify.DriverRoamingOffer, CPOID: booking.CPOID, DriverID: &driverID,
			ResourceID: booking.ID.String(), Data: models.JSONB{"booking_id": booking.ID.String(), "offer_id": row.ID.String(),
				"driver_id": driverID.String(), "unit_id": row.UnitID.String(), "expires_at": expires.UTC().Format(time.RFC3339)}}); err != nil {
			return expires, err
		}
	}
	return expires, nil
}

func quoteSnapshot(zone ServiceZone, van PricedVan) models.JSONB {
	quote := van.Quote
	snapshot := models.JSONB{
		"zone_id": zone.ID.String(), "zone_version": zone.Price.ZoneVersion, "price_sheet_id": zone.Price.PriceSheetID.String(),
		"price_version": zone.Price.PriceVersion, "group_price": quote.GroupPrice, "gst_percent": quote.GSTPercent.String(),
		"slab_ordinal": quote.SlabOrdinal, "slab_from_meters": quote.SlabFromMeters, "visit_fees": quote.VisitFees.String(),
		"minimum_charge": quote.MinimumCharge.String(), "price_per_kwh": quote.PricePerKWh.String(),
		"minimum_base": quote.MinimumBase.String(), "minimum_gst": quote.MinimumGST.String(), "minimum_total": quote.MinimumTotal.String(),
		"energy_wh": quote.EnergyWh, "hold_base": quote.HoldBase.String(), "hold_gst": quote.HoldGST.String(),
		"safety_buffer": quote.SafetyBuffer.String(), "hold_amount": quote.HoldAmount.String(),
		"minimum_buys_wh": quote.MinimumBuysWh, "loss_percent": zone.Settings.LossPercent.String(),
	}
	if quote.SlabToMeters != nil {
		snapshot["slab_to_meters"] = *quote.SlabToMeters
	}
	// Frozen for the trip and the close (3b): every slab of the sheet (the
	// en-route fee prices the km really driven), the GST split for the
	// invoice and the Roaming policy values the fees and no-show use.
	slabs := make([]any, 0, len(zone.Price.Slabs))
	for _, slab := range zone.Price.Slabs {
		entry := map[string]any{"from_meters": slab.FromMeters, "minimum_charge": slab.MinimumCharge.String()}
		if slab.ToMeters != nil {
			entry["to_meters"] = *slab.ToMeters
		}
		slabs = append(slabs, entry)
	}
	snapshot["slabs"] = slabs
	snapshot["cgst_rate"] = zone.Price.GST.CGSTRate.String()
	snapshot["sgst_rate"] = zone.Price.GST.SGSTRate.String()
	snapshot["igst_rate"] = zone.Price.GST.IGSTRate.String()
	snapshot["policy_version"] = zone.Policy.Version
	snapshot["no_show_wait_minutes"] = zone.Policy.NoShowWaitMinutes
	snapshot["arrival_geofence_meters"] = zone.Policy.ArrivalGeofenceMeters
	snapshot["en_route_cancel_charges_visit_fees"] = zone.Policy.EnRouteCancelChargesVisitFees
	snapshot["no_show_charges_visit_fees"] = zone.Policy.NoShowChargesVisitFees
	if zone.Settings.CPOSettingsVersion != nil {
		snapshot["cpo_settings_version"] = *zone.Settings.CPOSettingsVersion
	}
	if zone.Settings.ZoneSettingsVersion != nil {
		snapshot["zone_settings_version"] = *zone.Settings.ZoneSettingsVersion
	}
	return snapshot
}

func (service *Service) tellCustomer(tx *gorm.DB, booking bookingRow, eventType string) error {
	customerID := booking.CustomerID
	return service.notifier.Publish(tx, notify.Notice{Type: eventType, CPOID: booking.CPOID, CustomerID: &customerID,
		ResourceID: booking.ID.String(), Data: models.JSONB{"booking_id": booking.ID.String(), "status": booking.Status, "version": booking.Version}})
}

func (service *Service) tellOffice(tx *gorm.DB, booking bookingRow, eventType string) error {
	return service.notifier.Publish(tx, notify.Notice{Type: eventType, CPOID: booking.CPOID, ResourceID: booking.ID.String(),
		Data: models.JSONB{"booking_id": booking.ID.String(), "status": booking.Status}})
}

func (service *Service) tellDriver(tx *gorm.DB, booking bookingRow, driverID uuid.UUID, eventType string, offerID uuid.UUID) error {
	return service.notifier.Publish(tx, notify.Notice{Type: eventType, CPOID: booking.CPOID, DriverID: &driverID, ResourceID: booking.ID.String(),
		Data: models.JSONB{"booking_id": booking.ID.String(), "offer_id": offerID.String(), "driver_id": driverID.String()}})
}

// saveBooking writes the booking's changing columns and bumps its version.
func saveBooking(tx *gorm.DB, booking *bookingRow, now time.Time) error {
	booking.Version++
	booking.UpdatedAt = now
	result := tx.Model(&bookingRow{}).Where("id = ? AND version = ?", booking.ID, booking.Version-1).Updates(map[string]any{
		"status": booking.Status, "status_changed_at": booking.StatusChangedAt, "due_at": booking.DueAt, "closed_at": booking.ClosedAt,
		"close_reason": booking.CloseReason, "last_outcome": booking.LastOutcome, "code_ciphertext": booking.CodeCiphertext,
		"code_key_id": booking.CodeKeyID, "waiting_told_at": booking.WaitingToldAt, "stuck_told_at": booking.StuckToldAt,
		"cannot_charge_reason": booking.CannotChargeReason, "bill_status": booking.BillStatus, "bill_reason": booking.BillReason,
		"bill_base": booking.BillBase, "bill_gst_percent": booking.BillGSTPercent, "bill_gst": booking.BillGST, "bill_total": booking.BillTotal,
		"billed_wh": booking.BilledWh, "billed_at": booking.BilledAt, "fee_slab_ordinal": booking.FeeSlabOrdinal, "fee_road_meters": booking.FeeRoadMeters,
		"fee_without_maps": booking.FeeWithoutMaps, "bill_next_try_at": booking.BillNextTryAt, "bill_retry_until": booking.BillRetryUntil,
		"wallet_transaction_id": booking.WalletTransactionID, "code_failed_attempts": booking.CodeFailedAttempts,
		"code_locked_until": booking.CodeLockedUntil, "restart_until": booking.RestartUntil, "failed_starts": booking.FailedStarts,
		"stopped_by": booking.StoppedBy, "stop_reason": booking.StopReason, "stop_note": booking.StopNote,
		"version": booking.Version, "updated_at": now,
	})
	if result.Error != nil {
		return fmt.Errorf("save booking: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return errBookingChanged
	}
	return nil
}

func setStatus(booking *bookingRow, status string, now time.Time) {
	if booking.Status != status {
		booking.Status, booking.StatusChangedAt = status, now
	}
}

func recordKey(tx *gorm.DB, principal customerauth.Principal, key, action string, bookingID uuid.UUID, now time.Time) error {
	return tx.Exec(`INSERT INTO cow_roaming_booking_requests (cpo_id, customer_id, idempotency_key, action, booking_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		principal.CPOID, principal.CustomerID, key, action, bookingID, now).Error
}

// CreateBooking is the first tap. It answers the booking and whether it was
// made now (false: a repeat of the same request).
func (service *Service) CreateBooking(ctx context.Context, principal customerauth.Principal, rawKey string, request BookingRequest) (BookingView, bool, error) {
	ctx = requireContext(ctx)
	key, err := idempotencyKey(rawKey)
	if err != nil {
		return BookingView{}, false, err
	}
	database := service.database.WithContext(ctx)
	if id, ok, err := replayed(database, principal, key, actionCreate, nil); err != nil || ok {
		if err != nil {
			return BookingView{}, false, err
		}
		view, err := service.GetBooking(ctx, principal, id)
		return view, false, err
	}
	unitIDs, err := uniqueUnits(request.UnitIDs)
	if err != nil {
		return BookingView{}, false, err
	}
	now := service.now()
	search, err := service.tappableSearch(principal, request.SearchID, now)
	if err != nil {
		return BookingView{}, false, err
	}
	if search.bookingID != nil {
		return BookingView{}, false, errSearchForOtherBooking
	}
	// Refuse a second booking before spending a maps lookup (checked again
	// under the lock).
	var open int64
	if err := database.Raw(`SELECT count(*) FROM cow_roaming_bookings WHERE cpo_id = ? AND customer_id = ? AND closed_at IS NULL`,
		principal.CPOID, principal.CustomerID).Scan(&open).Error; err != nil {
		return BookingView{}, false, err
	}
	if open > 0 {
		return BookingView{}, false, errBookingOpen
	}
	check, err := service.recheck(ctx, principal, search, unitIDs, nil, now)
	if err != nil {
		return BookingView{}, false, err
	}
	var bookingID uuid.UUID
	replay := false
	err = database.Transaction(func(tx *gorm.DB) error {
		if err := service.admit(ctx, tx, principal, now); err != nil {
			return err
		}
		if id, ok, err := replayed(tx, principal, key, actionCreate, nil); err != nil || ok {
			bookingID, replay = id, ok
			return err
		}
		var open int64
		if err := tx.Raw(`SELECT count(*) FROM cow_roaming_bookings WHERE cpo_id = ? AND customer_id = ? AND closed_at IS NULL`,
			principal.CPOID, principal.CustomerID).Scan(&open).Error; err != nil {
			return err
		}
		if open > 0 {
			return errBookingOpen
		}
		drivers, err := confirmUnderLock(tx, principal.CPOID, check, search.car, now)
		if err != nil {
			return err
		}
		money, err := customerauth.BookingMoney(tx, principal.CPOID, principal.CustomerID, principal.Wallet.ID, true)
		if err != nil {
			return err
		}
		amount, err := holdFor(check, money)
		if err != nil {
			return err
		}
		booking := bookingRow{ID: uuid.New(), CPOID: principal.CPOID, CustomerID: principal.CustomerID, WalletID: principal.Wallet.ID,
			ZoneID: check.zone.ID, Kind: "NOW", Status: StatusOffered, StatusChangedAt: now,
			VehicleID: search.context.Vehicle.SavedVehicleID, VehicleSnapshot: snapshotJSON(search.context.Vehicle),
			AddressID: search.context.Address.SavedAddressID, AddressSnapshot: snapshotJSON(search.context.Address),
			ServiceLatitude: search.pin.Latitude, ServiceLongitude: search.pin.Longitude, Version: 1, CreatedAt: now, UpdatedAt: now}
		expires := now.Add(time.Duration(check.zone.Settings.OfferSeconds) * time.Second)
		booking.DueAt = &expires
		if err := tx.Create(&booking).Error; err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return errBookingOpen
			}
			return fmt.Errorf("create booking: %w", err)
		}
		if _, err := service.offerVans(tx, booking, check, drivers, byCustomer, now); err != nil {
			return err
		}
		hold := holdRow{ID: uuid.New(), CPOID: booking.CPOID, CustomerID: booking.CustomerID, BookingID: booking.ID, WalletID: booking.WalletID,
			Amount: decimal.Zero, Currency: "INR", Status: HoldReleased, Version: 1, CreatedAt: now, UpdatedAt: now}
		if err := tx.Create(&hold).Error; err != nil {
			return fmt.Errorf("create booking hold: %w", err)
		}
		if _, err := changeHold(tx, hold, amount, HoldHeld, "PLACED", "First request to vans", nil, now); err != nil {
			return err
		}
		if err := recordKey(tx, principal, key, actionCreate, booking.ID, now); err != nil {
			return err
		}
		bookingID = booking.ID
		if err := service.tellCustomer(tx, booking, notify.CustomerBookingChanged); err != nil {
			return err
		}
		return service.tellOffice(tx, booking, notify.OfficeBookingOfferChanged)
	})
	if err != nil {
		return BookingView{}, false, err
	}
	view, err := service.GetBooking(ctx, principal, bookingID)
	return view, !replay, err
}

func snapshotJSON(value any) models.JSONB {
	raw, err := json.Marshal(value)
	snapshot := models.JSONB{}
	if err == nil {
		_ = json.Unmarshal(raw, &snapshot)
	}
	return snapshot
}

// PickAgain sends a booking back at the van list to one or more new vans.
func (service *Service) PickAgain(ctx context.Context, principal customerauth.Principal, bookingID uuid.UUID, rawKey string, request PickRequest) (BookingView, error) {
	ctx = requireContext(ctx)
	key, err := idempotencyKey(rawKey)
	if err != nil {
		return BookingView{}, err
	}
	database := service.database.WithContext(ctx)
	if _, ok, err := replayed(database, principal, key, actionPick, &bookingID); err != nil || ok {
		if err != nil {
			return BookingView{}, err
		}
		return service.GetBooking(ctx, principal, bookingID)
	}
	if request.Version <= 0 {
		return BookingView{}, errVersionRequired
	}
	unitIDs, err := uniqueUnits(request.UnitIDs)
	if err != nil {
		return BookingView{}, err
	}
	booking, err := service.loadCustomerBooking(database, principal, bookingID, false)
	if err != nil {
		return BookingView{}, err
	}
	if booking.Version != request.Version {
		return BookingView{}, errBookingChanged
	}
	if booking.Status != StatusPicking {
		return BookingView{}, errActionNotAllowed
	}
	now := service.now()
	search, err := service.tappableSearch(principal, request.SearchID, now)
	if err != nil {
		return BookingView{}, err
	}
	if search.bookingID == nil || *search.bookingID != bookingID {
		return BookingView{}, errSearchForOtherBooking
	}
	tried, err := triedVans(database, booking)
	if err != nil {
		return BookingView{}, err
	}
	check, err := service.recheck(ctx, principal, search, unitIDs, tried, now)
	if err != nil {
		return BookingView{}, err
	}
	err = database.Transaction(func(tx *gorm.DB) error {
		if err := service.admit(ctx, tx, principal, now); err != nil {
			return err
		}
		if _, ok, err := replayed(tx, principal, key, actionPick, &bookingID); err != nil || ok {
			return err
		}
		booking, err := service.loadCustomerBooking(tx, principal, bookingID, true)
		if err != nil {
			return err
		}
		if booking.Version != request.Version {
			return errBookingChanged
		}
		if booking.Status != StatusPicking {
			return errActionNotAllowed
		}
		if check.zone.ID != booking.ZoneID {
			return errSearchForOtherBooking
		}
		drivers, err := confirmUnderLock(tx, principal.CPOID, check, search.car, now)
		if err != nil {
			return err
		}
		money, err := customerauth.BookingMoney(tx, principal.CPOID, principal.CustomerID, principal.Wallet.ID, true)
		if err != nil {
			return err
		}
		hold, ok, err := loadHold(tx, booking.CPOID, booking.ID, true)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("booking %s has no hold row", booking.ID)
		}
		if hold.Status == HoldHeld {
			// A held amount is already counted in the money: add it back.
			money = money.Add(hold.Amount)
		}
		amount, err := holdFor(check, money)
		if err != nil {
			return err
		}
		expires, err := service.offerVans(tx, booking, check, drivers, byCustomer, now)
		if err != nil {
			return err
		}
		change := "PLACED"
		if hold.Status == HoldHeld {
			change = "RESIZED"
		}
		if _, err := changeHold(tx, hold, amount, HoldHeld, change, "New request to vans", nil, now); err != nil {
			return err
		}
		setStatus(&booking, StatusOffered, now)
		booking.DueAt, booking.LastOutcome = &expires, nil
		if err := saveBooking(tx, &booking, now); err != nil {
			return err
		}
		if err := recordKey(tx, principal, key, actionPick, booking.ID, now); err != nil {
			return err
		}
		if err := service.tellCustomer(tx, booking, notify.CustomerBookingChanged); err != nil {
			return err
		}
		return service.tellOffice(tx, booking, notify.OfficeBookingOfferChanged)
	})
	if err != nil {
		return BookingView{}, err
	}
	return service.GetBooking(ctx, principal, bookingID)
}

func triedVans(tx *gorm.DB, booking bookingRow) (map[uuid.UUID]bool, error) {
	var tried []uuid.UUID
	if err := tx.Raw(`SELECT DISTINCT unit_id FROM cow_roaming_booking_vans WHERE cpo_id = ? AND booking_id = ?`, booking.CPOID, booking.ID).Scan(&tried).Error; err != nil {
		return nil, fmt.Errorf("load tried vans: %w", err)
	}
	result := map[uuid.UUID]bool{}
	for _, id := range tried {
		result[id] = true
	}
	return result, nil
}

// cancellable: the customer may cancel before set off (free), on the way
// and at the door (a fee, rules 10 to 13) and between charges (the normal
// close after charging; refused while a charge runs).
func cancellable(status string) bool {
	switch status {
	case StatusPicking, StatusOffered, StatusAccepted, StatusEnRoute, StatusArrived, StatusCharging:
		return true
	}
	return false
}

// endVan closes a live van row.
func endVan(tx *gorm.DB, van vanRow, state, reason string, now time.Time) error {
	updates := map[string]any{"state": state, "ended_at": now, "end_reason": reason, "updated_at": now}
	if state == VanDeclined {
		updates["responded_at"] = now
	}
	result := tx.Model(&vanRow{}).Where("id = ? AND state = ?", van.ID, van.State).Updates(updates)
	if result.Error != nil {
		return fmt.Errorf("end booking van: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return errBookingChanged
	}
	return nil
}

// backToList puts a booking whose last offer ended back at the van list:
// hold released, code gone, abandon clock started (A18).
func (service *Service) backToList(tx *gorm.DB, booking *bookingRow, outcome string, now time.Time) error {
	if err := releaseHold(tx, booking.CPOID, booking.ID, "Back at the van list: "+strings.ToLower(outcome), now); err != nil {
		return err
	}
	due := now.Add(AbandonAfter)
	setStatus(booking, StatusPicking, now)
	booking.DueAt, booking.LastOutcome = &due, &outcome
	booking.CodeCiphertext, booking.CodeKeyID = nil, nil
	booking.WaitingToldAt, booking.StuckToldAt = nil, nil
	return saveBooking(tx, booking, now)
}

// shrinkToOffered lowers the hold to the largest hold of the vans still
// offered (several vans at once, one declined or expired).
func shrinkToOffered(tx *gorm.DB, booking bookingRow, remaining []vanRow, now time.Time) error {
	hold, ok, err := loadHold(tx, booking.CPOID, booking.ID, true)
	if err != nil || !ok || hold.Status != HoldHeld {
		return err
	}
	largest := decimal.Zero
	for _, van := range remaining {
		if van.HoldAmount.GreaterThan(largest) {
			largest = van.HoldAmount
		}
	}
	if !largest.LessThan(hold.Amount) {
		return nil
	}
	_, err = changeHold(tx, hold, largest, HoldHeld, "RESIZED", "Fewer vans still offered", nil, now)
	return err
}
