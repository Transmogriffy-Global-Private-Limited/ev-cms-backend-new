package roaming

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/maps"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Charging under a booking (ADR 0018 rules 14 to 17, 3b Stop B).
const (
	// RestartWindow: after an unplug or a charger fault the booking waits
	// this long for a restart (no code needed), then bills (decision Q8).
	RestartWindow = 10 * time.Minute
	// StowWait: a van whose Driver did not tap "cable stowed" is freed this
	// long after the booking closed and the office is told (decision Q9,
	// owner 2026-12-17: 15 minutes).
	StowWait = 15 * time.Minute
	// FailedStartsLimit: this many starts that ended without a charge close
	// the booking (rule 15).
	FailedStartsLimit = 3
	// CodeTries wrong codes lock the code for CodeLock (decision Q11).
	CodeTries = 5
	CodeLock  = 10 * time.Minute
	// VanChargeReadingAge: older than this, the Driver is asked to enter the
	// van charge before a start (decision Q12; not a blocker).
	VanChargeReadingAge = 30 * time.Minute
)

// Driver stop reasons (owner 2026-12-17). CUSTOMER_ASKED bills like a
// customer stop; every other reason bills as the operator's side (M waived).
const (
	StopCustomerAsked = "CUSTOMER_ASKED"
	StopChargerFault  = "CHARGER_FAULT"
	StopVanBatteryLow = "VAN_BATTERY_LOW"
	StopSafety        = "SAFETY"
	StopOther         = "OTHER"
)

// Driver finish reasons (between charges, decision Q8).
const (
	FinishDone            = "DONE"
	FinishVanBatteryEmpty = "VAN_BATTERY_EMPTY"
	FinishChargerFault    = "CHARGER_FAULT"
)

// Who ended the charging (cow_roaming_bookings.stopped_by).
const (
	StoppedByCustomer = "CUSTOMER"
	StoppedByDriver   = "DRIVER"
	StoppedByOffice   = "OFFICE"
)

// Bill reasons after charging.
const (
	BillCharged      = "CHARGED"
	BillChargedFault = "CHARGED_FAULT"
)

// Close reasons after charging, and van row end reasons.
const (
	CloseCharged      = "CHARGED"
	CloseChargedFault = "CHARGED_FAULT"
	CloseFailedStarts = "FAILED_STARTS"
	EndCableStowed    = "CABLE_STOWED"
	EndStowTimeout    = "STOW_TIMEOUT"
)

// Driver actions for charging.
const (
	DriverStart       = "start"
	DriverStop        = "stop"
	DriverFinish      = "finish"
	DriverCableStowed = "cable_stowed"
)

// Session closed_by values (customerauth stuck and manual closes).
const (
	sessionClosedByCustomer = "CUSTOMER"
	sessionClosedByStaff    = "CPO_STAFF"
)

// StartRequest is POST /api/v1/driver/roaming/bookings/{id}/start.
type StartRequest struct {
	// Code is the customer's 6-digit code: needed until a charge has really
	// started under the booking; a restart needs none.
	Code        *string   `json:"code,omitempty"`
	ConnectorID uuid.UUID `json:"connector_id"`
}

// StopRequest is POST /api/v1/driver/roaming/bookings/{id}/stop.
type StopRequest struct {
	Reason string  `json:"reason"`
	Note   *string `json:"note,omitempty"`
}

// FinishRequest is POST /api/v1/driver/roaming/bookings/{id}/finish.
type FinishRequest struct {
	Reason string `json:"reason"`
}

var (
	codePattern        = regexp.MustCompile(`^[0-9]{6}$`)
	errCodeFormat      = apiError(http.StatusBadRequest, "invalid_code", "The code must be the customer's 6 digits.")
	errCodeRequired    = apiError(http.StatusBadRequest, "code_required", "Ask the customer for their 6-digit code.")
	errCodeWrong       = apiError(http.StatusConflict, "code_wrong", "That code is not right. Ask the customer to read it again.")
	errCodeLocked      = apiError(http.StatusConflict, "code_locked", "Too many wrong codes. Try again after the time shown.")
	errConnectorNeeded = apiError(http.StatusBadRequest, "invalid_request", "connector_id is required.")
	errNotVanConnector = apiError(http.StatusConflict, "connector_not_on_van", "That connector is not on this van's charger.")
	errBudgetUsed      = apiError(http.StatusConflict, "booking_energy_used", "This booking has no energy left to deliver.")
	errChargeRunning   = apiError(http.StatusConflict, "charge_running", "A charge is running. Stop it first.")
	errNoChargeRunning = apiError(http.StatusConflict, "no_charge_running", "No charge is running on this booking.")
	errChargeStarting  = apiError(http.StatusConflict, "charge_starting", "The charge is still starting. Try again in a few seconds.")
	errNothingCharged  = apiError(http.StatusConflict, "nothing_charged",
		"No charge has started on this booking. Use \"cannot charge\" instead.")
	errStopReason = apiError(http.StatusBadRequest, "invalid_reason",
		"Pick a reason: CUSTOMER_ASKED, CHARGER_FAULT, VAN_BATTERY_LOW, SAFETY or OTHER (OTHER needs a note of 1 to 500 characters).")
	errFinishReason = apiError(http.StatusBadRequest, "invalid_reason", "Pick a reason: DONE, VAN_BATTERY_EMPTY or CHARGER_FAULT.")
	errNotClosedYet = apiError(http.StatusConflict, "booking_not_finished", "Finish the booking before stowing the cable.")
)

// stopCustomerSide reports whether a Driver stop reason bills like a
// customer stop (ok false: not a reason).
func stopCustomerSide(reason string) (bool, bool) {
	switch reason {
	case StopCustomerAsked:
		return true, true
	case StopChargerFault, StopVanBatteryLow, StopSafety, StopOther:
		return false, true
	}
	return false, false
}

// bookingSession is a charge under the booking.
type bookingSession struct {
	ID                     uuid.UUID  `gorm:"column:id"`
	ChargerID              uuid.UUID  `gorm:"column:charger_id"`
	Status                 string     `gorm:"column:status"`
	StartTime              time.Time  `gorm:"column:start_time"`
	EndTime                *time.Time `gorm:"column:end_time"`
	MeterStartWh           int64      `gorm:"column:meter_start_wh"`
	MeterStopWh            *int64     `gorm:"column:meter_stop_wh"`
	LatestMeterWh          *int64     `gorm:"column:latest_meter_wh"`
	LateMeterStopWh        *int64     `gorm:"column:late_meter_stop_wh"`
	LateStatus             *string    `gorm:"column:late_status"`
	ClosedBy               *string    `gorm:"column:closed_by"`
	RequestedStopInitiator *string    `gorm:"column:requested_stop_initiator"`
	OCPPStopReason         *string    `gorm:"column:ocpp_stop_reason"`
	MaxPowerKW             float64    `gorm:"column:max_power_kw"`
}

// deliveredWh is the energy of one charge: the stop reading (a later charger
// reading after a CMS close counts when higher) or, while running, the
// latest reading.
func (session bookingSession) deliveredWh() int64 {
	meter := session.MeterStartWh
	switch {
	case session.MeterStopWh != nil:
		meter = *session.MeterStopWh
		if session.LateMeterStopWh != nil && *session.LateMeterStopWh > meter {
			meter = *session.LateMeterStopWh
		}
	case session.LatestMeterWh != nil:
		meter = *session.LatestMeterWh
	}
	if meter < session.MeterStartWh {
		return 0
	}
	return meter - session.MeterStartWh
}

// plausibleWh caps a charge at what its charger could deliver: max power x
// hours x 1.10 (rule 19's meter check). The connector's rating stands in for a
// charger with none on record; no cap when neither is known.
func (session bookingSession) plausibleWh() int64 {
	wh := session.deliveredWh()
	if session.MaxPowerKW <= 0 || session.EndTime == nil {
		return wh
	}
	hours := session.EndTime.Sub(session.StartTime).Hours()
	if hours < 0 {
		hours = 0
	}
	limit := int64(session.MaxPowerKW * hours * 1000 * 1.10)
	return min(wh, limit)
}

func (session bookingSession) ended() bool { return session.EndTime != nil }

// chargeFacts is what the booking's starts and charges say now.
type chargeFacts struct {
	sessions      []bookingSession
	startInFlight bool
	running       *bookingSession
	last          *bookingSession
	deliveredWh   int64
	failedStarts  int
}

func (facts chargeFacts) started() bool { return len(facts.sessions) > 0 }
func (facts chargeFacts) busy() bool    { return facts.startInFlight || facts.running != nil }

func loadChargeFacts(tx *gorm.DB, booking bookingRow) (chargeFacts, error) {
	facts := chargeFacts{}
	if err := tx.Raw(`SELECT s.id, s.charger_id, s.status, s.start_time, s.end_time, s.meter_start_wh, s.meter_stop_wh, s.latest_meter_wh,
            s.late_meter_stop_wh, s.late_status, s.closed_by, s.requested_stop_initiator, s.ocpp_stop_reason, COALESCE(NULLIF(c.max_power_kw, 0), n.connector_total_capacity, 0) AS max_power_kw
        FROM charging_sessions s LEFT JOIN chargers c ON c.id = s.charger_id AND c.cpo_id = s.cpo_id
        LEFT JOIN connectors n ON n.id = s.connector_id AND n.cpo_id = s.cpo_id
        WHERE s.cpo_id = ? AND s.roaming_booking_id = ? ORDER BY s.start_time, s.id`, booking.CPOID, booking.ID).Scan(&facts.sessions).Error; err != nil {
		return facts, fmt.Errorf("load booking charges: %w", err)
	}
	for index := range facts.sessions {
		session := &facts.sessions[index]
		facts.deliveredWh += session.deliveredWh()
		if !session.ended() {
			facts.running = session
		} else {
			facts.last = session
		}
	}
	var intents []struct {
		Status       string     `gorm:"column:status"`
		Materialized *uuid.UUID `gorm:"column:materialized_session_id"`
	}
	if err := tx.Raw(`SELECT status, materialized_session_id FROM charging_start_intents WHERE cpo_id = ? AND roaming_booking_id = ?`,
		booking.CPOID, booking.ID).Scan(&intents).Error; err != nil {
		return facts, fmt.Errorf("load booking starts: %w", err)
	}
	for _, intent := range intents {
		if intent.Materialized != nil {
			continue
		}
		switch intent.Status {
		case string(constants.StartIntentStatusRejected), string(constants.StartIntentStatusExpired):
			facts.failedStarts++
		case string(constants.StartIntentStatusActuallyStarted):
		default:
			facts.startInFlight = true
		}
	}
	return facts, nil
}

// energyCapWh is the most the booking may deliver in all (rule 14): the
// energy the booking hold covers without B, never above the van's frozen
// energy (the smaller of its Spare and the car's battery).
func energyCapWh(t terms, van vanRow, hold holdRow, held bool) int64 {
	most := van.SpareWh
	if energy, ok := snapshotInt(van.QuoteSnapshot, "energy_wh"); ok && int64(energy) < most {
		most = int64(energy)
	}
	if !t.pricePerKWh.IsPositive() {
		return most
	}
	if !held {
		return 0
	}
	buffer, _ := snapshotDecimal(van.QuoteSnapshot, "safety_buffer")
	money := hold.Amount.Sub(buffer)
	money = money.Mul(hundred).Div(hundred.Add(t.gstPercent)).Sub(t.visitFees)
	if !money.IsPositive() {
		return 0
	}
	wh := money.Div(t.pricePerKWh).Mul(thousand).Floor().IntPart()
	return min(most, wh)
}

// energyLeftWh is what a new start may still deliver.
func energyLeftWh(tx *gorm.DB, booking bookingRow, van vanRow, t terms, facts chargeFacts) (int64, error) {
	hold, ok, err := loadHold(tx, booking.CPOID, booking.ID, false)
	if err != nil {
		return 0, err
	}
	left := energyCapWh(t, van, hold, ok && hold.Status == HoldHeld) - facts.deliveredWh
	if left < 0 {
		return 0, nil
	}
	return left, nil
}

// chargedBill is the bill after charging (rules 15 and 17): the customer's
// side pays F + the larger of M and the energy; the operator's side pays F
// + the energy (M waived) and nothing when no energy was delivered.
func chargedBill(t terms, wh int64, customerSide bool) billing {
	energy := money(t.pricePerKWh.Mul(decimal.NewFromInt(wh)).Div(thousand))
	billed := wh
	if customerSide {
		return billing{reason: BillCharged, base: money(t.visitFees.Add(decimal.Max(t.minimum, energy))), gstPercent: t.gstPercent, wh: &billed}
	}
	if wh <= 0 {
		bill := freeBill(t)
		bill.wh = &billed
		return bill
	}
	return billing{reason: BillChargedFault, base: money(t.visitFees.Add(energy)), gstPercent: t.gstPercent, wh: &billed}
}

// billableWh is the energy the bill uses. Above the hold, a charge is capped
// at what its charger could deliver (rule 19); capped reports that.
func billableWh(t terms, facts chargeFacts, hold holdRow, customerSide bool) (int64, bool) {
	full := facts.deliveredWh
	bill := chargedBill(t, full, customerSide)
	if !t.total(bill.base).GreaterThan(hold.Amount) {
		return full, false
	}
	var plausible int64
	for _, session := range facts.sessions {
		plausible += session.plausibleWh()
	}
	return plausible, plausible < full
}

// closeAfterCharging bills and closes a booking after charging. The van row
// stays ACCEPTED until the Driver taps "cable stowed" (rule 16), so the van
// stays busy; the worker frees it StowWait after the close.
func (service *Service) closeAfterCharging(tx *gorm.DB, booking *bookingRow, van vanRow, customerSide bool, closeReason string, now time.Time) error {
	facts, err := loadChargeFacts(tx, *booking)
	if err != nil {
		return err
	}
	t, err := vanTerms(tx, *booking, van)
	if err != nil {
		return err
	}
	hold, _, err := loadHold(tx, booking.CPOID, booking.ID, true)
	if err != nil {
		return err
	}
	wh, capped := billableWh(t, facts, hold, customerSide)
	bill := chargedBill(t, wh, customerSide)
	status := StatusCompleted
	if bill.reason == BillFree {
		status = StatusFailed
	}
	if err := service.closeKeepingVan(tx, booking, status, closeReason, bill, now); err != nil {
		return err
	}
	if capped {
		if err := service.tellOffice(tx, *booking, notify.OfficeBookingProblem); err != nil {
			return err
		}
	}
	if !customerSide && (booking.StoppedBy == nil || *booking.StoppedBy != StoppedByOffice) {
		if err := service.tellOffice(tx, *booking, notify.OfficeBookingFaultClosed); err != nil {
			return err
		}
	}
	if err := service.tellDriver(tx, *booking, van.DriverID, notify.DriverBookingClosed, van.ID); err != nil {
		return err
	}
	if facts.started() {
		if err := service.tellDriver(tx, *booking, van.DriverID, notify.DriverChargeAfterSession, van.ID); err != nil {
			return err
		}
	}
	return service.tellClosed(tx, *booking, nil)
}

// closeKeepingVan is closeBooking without ending the accepted van row.
func (service *Service) closeKeepingVan(tx *gorm.DB, booking *bookingRow, status, reason string, bill billing, now time.Time) error {
	offered, err := loadVans(tx, booking.CPOID, booking.ID, []string{VanOffered}, true)
	if err != nil {
		return err
	}
	for _, van := range offered {
		if err := endVan(tx, van, VanEnded, reason, now); err != nil {
			return err
		}
	}
	booking.BillReason = &bill.reason
	if err := service.settleBill(tx, booking, bill, now); err != nil {
		return err
	}
	setStatus(booking, status, now)
	booking.ClosedAt, booking.CloseReason, booking.DueAt, booking.RestartUntil = &now, &reason, nil, nil
	booking.CodeCiphertext, booking.CodeKeyID = nil, nil
	return saveBooking(tx, booking, now)
}

// vanConnector checks the connector is on the van's charger and returns the
// charger.
func vanConnector(tx *gorm.DB, van vanRow, connectorID uuid.UUID) (uuid.UUID, error) {
	var rows []struct {
		ChargerID uuid.UUID `gorm:"column:charger_id"`
	}
	if err := tx.Raw(`SELECT c.charger_id FROM connectors c JOIN cow_units u ON u.cpo_id = c.cpo_id AND u.charger_id = c.charger_id
        WHERE c.cpo_id = ? AND c.id = ? AND u.id = ?`, van.CPOID, connectorID, van.UnitID).Scan(&rows).Error; err != nil {
		return uuid.Nil, fmt.Errorf("load van connector: %w", err)
	}
	if len(rows) != 1 {
		return uuid.Nil, errNotVanConnector
	}
	return rows[0].ChargerID, nil
}

// checkCode compares the customer's code with the sealed one. A wrong code
// counts; CodeTries wrong codes lock it for CodeLock. It reports whether the
// booking changed (the caller saves it) and the answer for the Driver.
func (service *Service) checkCode(booking *bookingRow, code *string, now time.Time) (bool, error) {
	if booking.CodeLockedUntil != nil && now.Before(*booking.CodeLockedUntil) {
		return false, errCodeLocked
	}
	if code == nil {
		return false, errCodeRequired
	}
	sealed, err := service.openCode(*booking)
	if err != nil {
		return false, err
	}
	if sealed == nil {
		return false, errActionNotAllowed
	}
	if subtle.ConstantTimeCompare([]byte(*sealed), []byte(*code)) == 1 {
		changed := booking.CodeFailedAttempts != 0 || booking.CodeLockedUntil != nil
		booking.CodeFailedAttempts, booking.CodeLockedUntil = 0, nil
		return changed, nil
	}
	booking.CodeFailedAttempts++
	if booking.CodeFailedAttempts >= CodeTries {
		until := now.Add(CodeLock)
		booking.CodeFailedAttempts, booking.CodeLockedUntil = 0, &until
	}
	return true, errCodeWrong
}

// zoneGSTProfile is the Zone's GST profile id, name and state; the rates
// come from the van's frozen quote.
func zoneGSTProfile(tx *gorm.DB, booking bookingRow) (customerauth.BookingGST, string, error) {
	var rows []struct {
		ID    uuid.UUID `gorm:"column:id"`
		Name  string    `gorm:"column:name"`
		State string    `gorm:"column:state"`
		Zone  string    `gorm:"column:zone_name"`
	}
	if err := tx.Raw(`SELECT g.id, g.name, g.state, z.name AS zone_name FROM cow_zones z JOIN gsts g ON g.cpo_id = z.cpo_id AND g.id = z.gst_id
        WHERE z.cpo_id = ? AND z.id = ?`, booking.CPOID, booking.ZoneID).Scan(&rows).Error; err != nil {
		return customerauth.BookingGST{}, "", fmt.Errorf("load zone GST: %w", err)
	}
	if len(rows) != 1 {
		return customerauth.BookingGST{}, "", fmt.Errorf("roaming: zone GST not found")
	}
	return customerauth.BookingGST{ID: rows[0].ID, Name: rows[0].Name, State: rows[0].State}, rows[0].Zone, nil
}

// StartCharge is the Driver starting (or restarting) the charge under the
// booking (rules 14, 15 and 24): the customer's code until a charge has
// really started, a connector on the van's charger, energy left in the
// booking. The start itself is the shared charging start.
func (service *Service) StartCharge(ctx context.Context, principal driverauth.Principal, bookingID uuid.UUID, request StartRequest, correlationID string) (DriverCurrentView, error) {
	ctx = requireContext(ctx)
	if request.ConnectorID == uuid.Nil {
		return DriverCurrentView{}, errConnectorNeeded
	}
	if request.Code != nil && !codePattern.MatchString(*request.Code) {
		return DriverCurrentView{}, errCodeFormat
	}
	database := service.database.WithContext(ctx)
	now := service.now()
	var start customerauth.BookingStart
	var codeErr error
	repeat := false
	err := database.Transaction(func(tx *gorm.DB) error {
		if err := lockCPO(tx, principal.CPOID); err != nil {
			return err
		}
		booking, van, err := driverJob(tx, principal, bookingID)
		if err != nil {
			return err
		}
		if van.State != VanAccepted || !booking.open() || (booking.Status != StatusArrived && booking.Status != StatusCharging) {
			return errActionNotAllowed
		}
		if booking.StoppedBy != nil {
			return errActionNotAllowed
		}
		facts, err := loadChargeFacts(tx, booking)
		if err != nil {
			return err
		}
		if facts.busy() {
			repeat = true
			return nil
		}
		onShift, err := cowfleet.DriverOnShift(tx, principal.CPOID, principal.DriverID, now, true)
		if err != nil {
			return err
		}
		if !onShift {
			return errNotOnShift
		}
		chargerID, err := vanConnector(tx, van, request.ConnectorID)
		if err != nil {
			return err
		}
		// The code is needed until a charge has really started; a restart
		// under the booking needs none (decision Q11).
		if booking.Status == StatusArrived {
			changed, err := service.checkCode(&booking, request.Code, now)
			if changed {
				if saveErr := saveBooking(tx, &booking, now); saveErr != nil {
					return saveErr
				}
			}
			if err != nil {
				codeErr = err
				return nil
			}
		}
		t, err := vanTerms(tx, booking, van)
		if err != nil {
			return err
		}
		left, err := energyLeftWh(tx, booking, van, t, facts)
		if err != nil {
			return err
		}
		if left <= 0 {
			return errBudgetUsed
		}
		gst, zoneName, err := zoneGSTProfile(tx, booking)
		if err != nil {
			return err
		}
		if t.cgst != nil {
			gst.CGSTRate = *t.cgst
		}
		if t.sgst != nil {
			gst.SGSTRate = *t.sgst
		}
		if t.igst != nil {
			gst.IGSTRate = *t.igst
		}
		zoneVersion, _ := snapshotInt(van.QuoteSnapshot, "zone_version")
		codes, err := unitCodes(tx, booking.CPOID, []vanRow{van})
		if err != nil {
			return err
		}
		location := models.JSONB{
			"site_kind": "COW_ROAMING", "unit_id": van.UnitID.String(), "unit_code": codes[van.UnitID],
			"zone_id": booking.ZoneID.String(), "zone_name": zoneName, "zone_version": zoneVersion,
			"latitude": booking.ServiceLatitude, "longitude": booking.ServiceLongitude, "roaming_booking_id": booking.ID.String(),
		}
		start = customerauth.BookingStart{CPOID: booking.CPOID, CustomerID: booking.CustomerID, WalletID: booking.WalletID, BookingID: booking.ID,
			ChargerID: chargerID, ConnectorID: request.ConnectorID, UnitID: van.UnitID, ZoneID: booking.ZoneID, ZoneVersion: int64(zoneVersion),
			PriceSheetID: van.CowPriceSheetID, PriceVersion: van.CowPriceVersion, PricePerKWh: van.PricePerKWh, Currency: van.Currency,
			GST: gst, EnergyLimitWh: left, ServiceLocation: location}
		return nil
	})
	if err != nil {
		return DriverCurrentView{}, err
	}
	if codeErr != nil {
		return DriverCurrentView{}, codeErr
	}
	if !repeat {
		start.Admit = func(tx *gorm.DB) error { return service.admitBookingStart(tx, principal, bookingID, start.ConnectorID) }
		if _, err := service.customers.StartForBooking(ctx, start, correlationID); err != nil {
			return DriverCurrentView{}, err
		}
	}
	return service.GetDriverCurrent(ctx, principal)
}

// admitBookingStart runs inside the shared start transaction (the CPO row is
// already locked there): it re-proves the booking may start a charge now and
// moves it to CHARGING. One active charge per booking (booking row lock).
func (service *Service) admitBookingStart(tx *gorm.DB, principal driverauth.Principal, bookingID, connectorID uuid.UUID) error {
	booking, van, err := driverJob(tx, principal, bookingID)
	if err != nil {
		return err
	}
	if van.State != VanAccepted || !booking.open() || booking.StoppedBy != nil ||
		(booking.Status != StatusArrived && booking.Status != StatusCharging) {
		return errActionNotAllowed
	}
	facts, err := loadChargeFacts(tx, booking)
	if err != nil {
		return err
	}
	if facts.busy() {
		return errChargeStarting
	}
	now := service.now()
	wasArrived := booking.Status == StatusArrived
	setStatus(&booking, StatusCharging, now)
	booking.DueAt, booking.RestartUntil, booking.FailedStarts = nil, nil, facts.failedStarts
	if err := saveBooking(tx, &booking, now); err != nil {
		return err
	}
	if wasArrived {
		stale, err := vanChargeStale(tx, van, now)
		if err != nil {
			return err
		}
		if stale {
			if err := service.tellDriver(tx, booking, van.DriverID, notify.DriverChargeBeforeSession, van.ID); err != nil {
				return err
			}
		}
	}
	if err := service.tellCustomer(tx, booking, notify.CustomerBookingCharging); err != nil {
		return err
	}
	return service.tellOffice(tx, booking, notify.OfficeBookingOfferChanged)
}

// vanChargeStale: the van's newest battery reading is older than
// VanChargeReadingAge (or there is none).
func vanChargeStale(tx *gorm.DB, van vanRow, now time.Time) (bool, error) {
	var seen []time.Time
	if err := tx.Raw(`SELECT observed_at FROM cow_unit_telemetry WHERE cpo_id = ? AND unit_id = ? AND (battery_percent IS NOT NULL OR battery_kwh IS NOT NULL)
        ORDER BY observed_at DESC LIMIT 1`, van.CPOID, van.UnitID).Scan(&seen).Error; err != nil {
		return false, fmt.Errorf("load van charge reading: %w", err)
	}
	return len(seen) == 0 || now.Sub(seen[0]) > VanChargeReadingAge, nil
}

// StopCharge is the Driver stopping the running charge (decision Q7): the
// booking records the Driver and the reason (the first stop counts), then the
// stop goes to HAL as the operator's. The booking closes when the charge has
// ended (worker): CUSTOMER_ASKED bills like a customer stop, any other
// reason with M waived. No restart after a stop.
func (service *Service) StopCharge(ctx context.Context, principal driverauth.Principal, bookingID uuid.UUID, request StopRequest, correlationID string) (DriverCurrentView, error) {
	ctx = requireContext(ctx)
	reason := strings.TrimSpace(request.Reason)
	if _, ok := stopCustomerSide(reason); !ok {
		return DriverCurrentView{}, errStopReason
	}
	var note *string
	if request.Note != nil {
		text := strings.TrimSpace(*request.Note)
		if text == "" || len([]rune(text)) > 500 {
			return DriverCurrentView{}, errStopReason
		}
		note = &text
	}
	if (reason == StopOther) != (note != nil) {
		return DriverCurrentView{}, errStopReason
	}
	database := service.database.WithContext(ctx)
	now := service.now()
	var sessionID uuid.UUID
	var halReason string
	err := database.Transaction(func(tx *gorm.DB) error {
		if err := lockCPO(tx, principal.CPOID); err != nil {
			return err
		}
		booking, van, err := driverJob(tx, principal, bookingID)
		if err != nil {
			return err
		}
		if van.State != VanAccepted || !booking.open() || booking.Status != StatusCharging {
			return errNoChargeRunning
		}
		facts, err := loadChargeFacts(tx, booking)
		if err != nil {
			return err
		}
		if facts.running == nil {
			if facts.startInFlight {
				return errChargeStarting
			}
			return errNoChargeRunning
		}
		sessionID = facts.running.ID
		halReason = "driver_stop:" + reason
		if booking.StoppedBy != nil {
			if *booking.StoppedBy == StoppedByDriver && booking.StopReason != nil {
				halReason = "driver_stop:" + *booking.StopReason
			}
			return nil // the first stop counts; the stop is sent again below
		}
		driver := StoppedByDriver
		booking.StoppedBy, booking.StopReason, booking.StopNote = &driver, &reason, note
		if err := saveBooking(tx, &booking, now); err != nil {
			return err
		}
		if err := service.tellCustomer(tx, booking, notify.CustomerBookingCharging); err != nil {
			return err
		}
		return service.tellOffice(tx, booking, notify.OfficeBookingOfferChanged)
	})
	if err != nil {
		return DriverCurrentView{}, err
	}
	if err := service.customers.StopForBooking(ctx, principal.CPOID, bookingID, sessionID, halReason, correlationID); err != nil {
		return DriverCurrentView{}, err
	}
	return service.GetDriverCurrent(ctx, principal)
}

// FinishCharging is the Driver ending the booking between charges (in the
// restart window): DONE bills like a normal close; VAN_BATTERY_EMPTY and
// CHARGER_FAULT bill F + energy with M waived (rule 15). Refused while a
// charge runs, and when no charge ever started (use cannot-charge).
func (service *Service) FinishCharging(ctx context.Context, principal driverauth.Principal, bookingID uuid.UUID, request FinishRequest) (DriverCurrentView, error) {
	reason := strings.TrimSpace(request.Reason)
	if reason != FinishDone && reason != FinishVanBatteryEmpty && reason != FinishChargerFault {
		return DriverCurrentView{}, errFinishReason
	}
	return service.driverTap(ctx, principal, bookingID, func(tx *gorm.DB, booking *bookingRow, van vanRow, now time.Time) error {
		if !booking.open() && van.State == VanAccepted && (booking.Status == StatusCompleted || booking.Status == StatusFailed) {
			return nil // a repeat (or the worker closed it first)
		}
		if van.State != VanAccepted || !booking.open() {
			return errActionNotAllowed
		}
		if booking.Status == StatusArrived {
			return errNothingCharged
		}
		if booking.Status != StatusCharging {
			return errActionNotAllowed
		}
		facts, err := loadChargeFacts(tx, *booking)
		if err != nil {
			return err
		}
		if facts.running != nil {
			return errChargeRunning
		}
		if facts.startInFlight {
			return errChargeStarting
		}
		if !facts.started() {
			return errNothingCharged
		}
		customerSide, closeReason := reason == FinishDone, CloseCharged
		if booking.StoppedBy != nil && facts.last != nil {
			// A stop already decided the side (the first stop counts).
			customerSide = classifyEnd(*booking, *facts.last) == endCustomerSide
		}
		if !customerSide {
			closeReason = CloseChargedFault
		}
		return service.closeAfterCharging(tx, booking, van, customerSide, closeReason, now)
	})
}

// CableStowed is the Driver's "cable stowed" tap after the booking closed
// (rule 16): the van row ends and the van is free for new bookings.
func (service *Service) CableStowed(ctx context.Context, principal driverauth.Principal, bookingID uuid.UUID, request TripRequest) (DriverCurrentView, error) {
	if err := validPosition(request.Position); err != nil {
		return DriverCurrentView{}, err
	}
	return service.driverTap(ctx, principal, bookingID, func(tx *gorm.DB, booking *bookingRow, van vanRow, now time.Time) error {
		if van.State == VanEnded && van.EndReason != nil && (*van.EndReason == EndCableStowed || *van.EndReason == EndStowTimeout) {
			return nil // a repeat, or already freed by the worker
		}
		if van.State != VanAccepted {
			return errActionNotAllowed
		}
		if booking.open() {
			return errNotClosedYet
		}
		if request.Position != nil {
			if _, _, err := tapPlace(tx, van, request.Position, 0, now); err != nil {
				return err
			}
		}
		if err := tx.Model(&vanRow{}).Where("id = ? AND state = ?", van.ID, VanAccepted).Updates(map[string]any{
			"state": VanEnded, "ended_at": now, "end_reason": EndCableStowed, "cable_stowed_at": now, "updated_at": now,
		}).Error; err != nil {
			return fmt.Errorf("stow cable: %w", err)
		}
		return service.tellOffice(tx, *booking, notify.OfficeBookingOfferChanged)
	})
}

// sweepCharging moves open CHARGING bookings on once their charge ended
// (decisions Q7, Q8, rule 15): a stop by anyone or the energy cap closes at
// once; an unplug or a fault opens the restart window, then bills; 3 failed
// starts close; a failed first start goes back to ARRIVED.
func (service *Service) sweepCharging(database *gorm.DB, now time.Time) (int, error) {
	var due []dueBooking
	if err := database.Raw(`SELECT id, cpo_id FROM cow_roaming_bookings WHERE status = ? AND closed_at IS NULL ORDER BY status_changed_at LIMIT ?`,
		StatusCharging, sweepBatch).Scan(&due).Error; err != nil {
		return 0, fmt.Errorf("load charging bookings: %w", err)
	}
	changed := 0
	var failures []error
	for _, row := range due {
		done := false
		err := database.Transaction(func(tx *gorm.DB) error {
			if err := lockCPO(tx, row.CPOID); err != nil {
				return err
			}
			booking, ok, err := loadBooking(tx, row.CPOID, row.ID, true)
			if err != nil || !ok || !booking.open() || booking.Status != StatusCharging {
				return err
			}
			van, ok, err := acceptedVan(tx, booking, true)
			if err != nil || !ok {
				return err
			}
			done, err = service.chargingStep(tx, &booking, van, now)
			return err
		})
		if err != nil {
			failures = append(failures, fmt.Errorf("charging booking %s: %w", row.ID, err))
			continue
		}
		if done {
			changed++
		}
	}
	return changed, errors.Join(failures...)
}

// endKind is how the last charge ended.
type endKind int

const (
	endNone endKind = iota
	endCustomerSide
	endOperatorSide
	endUnplug
	endFault
)

// classifyEnd decides how the booking's charging ended. The booking's own
// stop record wins (the first stop tap); then a CMS close of the charge; then
// the energy cap; then the charger's reason: an unplug or a local stop is the
// customer's normal end, anything else a fault.
func classifyEnd(booking bookingRow, last bookingSession) endKind {
	if booking.StoppedBy != nil {
		switch *booking.StoppedBy {
		case StoppedByCustomer:
			return endCustomerSide
		case StoppedByDriver:
			if booking.StopReason != nil {
				if customer, _ := stopCustomerSide(*booking.StopReason); customer {
					return endCustomerSide
				}
			}
			return endOperatorSide
		default:
			return endOperatorSide
		}
	}
	if last.ClosedBy != nil {
		switch *last.ClosedBy {
		case sessionClosedByCustomer:
			return endCustomerSide
		case sessionClosedByStaff:
			return endOperatorSide
		default:
			return endFault // the charger went silent (decision 5)
		}
	}
	if last.RequestedStopInitiator != nil && *last.RequestedStopInitiator == "ENERGY_LIMIT" {
		return endCustomerSide
	}
	if last.OCPPStopReason != nil {
		switch *last.OCPPStopReason {
		case "EVDisconnected", "Local":
			return endUnplug
		}
	}
	return endFault
}

func (service *Service) chargingStep(tx *gorm.DB, booking *bookingRow, van vanRow, now time.Time) (bool, error) {
	facts, err := loadChargeFacts(tx, *booking)
	if err != nil {
		return false, err
	}
	if facts.busy() {
		return false, nil
	}
	if facts.failedStarts != booking.FailedStarts {
		booking.FailedStarts = facts.failedStarts
		if facts.failedStarts >= FailedStartsLimit {
			return true, service.closeAfterCharging(tx, booking, van, false, CloseFailedStarts, now)
		}
		if !facts.started() {
			// The start never became a charge: back at the door, code
			// needed again.
			// The no-show wait is over in practice (the customer was at the
			// van for the start): only the office "stuck" alert stays timed.
			setStatus(booking, StatusArrived, now)
			booking.RestartUntil = nil
			if booking.WaitingToldAt == nil {
				booking.WaitingToldAt = &now
			}
			if booking.StuckToldAt == nil {
				due := now.Add(StuckAfterWait)
				booking.DueAt = &due
			}
			if err := saveBooking(tx, booking, now); err != nil {
				return false, err
			}
			return true, service.tellCustomer(tx, *booking, notify.CustomerBookingCharging)
		}
		if booking.RestartUntil == nil {
			until := now.Add(RestartWindow)
			booking.RestartUntil = &until
		}
		if err := saveBooking(tx, booking, now); err != nil {
			return false, err
		}
		return true, service.tellCustomer(tx, *booking, notify.CustomerBookingCharging)
	}
	if facts.last == nil {
		return false, nil
	}
	kind := classifyEnd(*booking, *facts.last)
	if booking.StoppedBy == nil && facts.last.ClosedBy != nil {
		switch kind {
		case endCustomerSide:
			by := StoppedByCustomer
			booking.StoppedBy = &by
		case endOperatorSide:
			by := StoppedByOffice
			booking.StoppedBy = &by
		}
	}
	t, err := vanTerms(tx, *booking, van)
	if err != nil {
		return false, err
	}
	left, err := energyLeftWh(tx, *booking, van, t, facts)
	if err != nil {
		return false, err
	}
	switch kind {
	case endCustomerSide:
		return true, service.closeAfterCharging(tx, booking, van, true, CloseCharged, now)
	case endOperatorSide:
		return true, service.closeAfterCharging(tx, booking, van, false, CloseChargedFault, now)
	}
	if left <= 0 {
		// No restart once the budget is used up (rule 15).
		return true, service.closeAfterCharging(tx, booking, van, kind == endUnplug, CloseCharged, now)
	}
	if booking.RestartUntil == nil {
		until := now.Add(RestartWindow)
		booking.RestartUntil = &until
		if err := saveBooking(tx, booking, now); err != nil {
			return false, err
		}
		return true, service.tellCustomer(tx, *booking, notify.CustomerBookingCharging)
	}
	if now.Before(*booking.RestartUntil) {
		return false, nil
	}
	if kind == endUnplug {
		return true, service.closeAfterCharging(tx, booking, van, true, CloseCharged, now)
	}
	return true, service.closeAfterCharging(tx, booking, van, false, CloseChargedFault, now)
}

// sweepStowed frees vans whose Driver did not tap "cable stowed" StowWait
// after the booking closed, and tells the office (decision Q9).
func (service *Service) sweepStowed(database *gorm.DB, now time.Time) (int, error) {
	var rows []struct {
		VanID     uuid.UUID `gorm:"column:van_id"`
		BookingID uuid.UUID `gorm:"column:booking_id"`
		CPOID     uuid.UUID `gorm:"column:cpo_id"`
	}
	if err := database.Raw(`SELECT v.id AS van_id, v.booking_id, v.cpo_id FROM cow_roaming_booking_vans v
        JOIN cow_roaming_bookings b ON b.cpo_id = v.cpo_id AND b.id = v.booking_id
        WHERE v.state = ? AND b.closed_at IS NOT NULL AND b.closed_at <= ? ORDER BY b.closed_at LIMIT ?`,
		VanAccepted, now.Add(-StowWait), sweepBatch).Scan(&rows).Error; err != nil {
		return 0, fmt.Errorf("load vans not stowed: %w", err)
	}
	freed := 0
	var failures []error
	for _, row := range rows {
		err := database.Transaction(func(tx *gorm.DB) error {
			if err := lockCPO(tx, row.CPOID); err != nil {
				return err
			}
			booking, ok, err := loadBooking(tx, row.CPOID, row.BookingID, true)
			if err != nil || !ok || booking.open() {
				return err
			}
			van, ok, err := acceptedVan(tx, booking, true)
			if err != nil || !ok || van.ID != row.VanID {
				return err
			}
			if err := endVan(tx, van, VanEnded, EndStowTimeout, now); err != nil {
				return err
			}
			freed++
			if err := service.tellDriver(tx, booking, van.DriverID, notify.DriverBookingClosed, van.ID); err != nil {
				return err
			}
			return service.tellOffice(tx, booking, notify.OfficeBookingProblem)
		})
		if err != nil {
			failures = append(failures, fmt.Errorf("stow booking %s: %w", row.BookingID, err))
		}
	}
	return freed, errors.Join(failures...)
}

// sweepMovedEarly flags, once, a van seen farther than the arrival geofence
// from the pin after it arrived and before "cable stowed" (rule 16, decision
// Q22). Nothing is blocked.
func (service *Service) sweepMovedEarly(database *gorm.DB, now time.Time) (int, error) {
	var rows []struct {
		VanID     uuid.UUID `gorm:"column:van_id"`
		BookingID uuid.UUID `gorm:"column:booking_id"`
		CPOID     uuid.UUID `gorm:"column:cpo_id"`
	}
	if err := database.Raw(`SELECT v.id AS van_id, v.booking_id, v.cpo_id FROM cow_roaming_booking_vans v
        JOIN cow_roaming_bookings b ON b.cpo_id = v.cpo_id AND b.id = v.booking_id
        WHERE v.state = ? AND v.arrived_at IS NOT NULL AND v.moved_early_at IS NULL
          AND (b.status = ? OR b.closed_at IS NOT NULL) ORDER BY v.arrived_at LIMIT ?`,
		VanAccepted, StatusCharging, sweepBatch).Scan(&rows).Error; err != nil {
		return 0, fmt.Errorf("load vans at the door: %w", err)
	}
	flagged := 0
	var failures []error
	for _, row := range rows {
		err := database.Transaction(func(tx *gorm.DB) error {
			if err := lockCPO(tx, row.CPOID); err != nil {
				return err
			}
			booking, ok, err := loadBooking(tx, row.CPOID, row.BookingID, true)
			if err != nil || !ok {
				return err
			}
			van, ok, err := acceptedVan(tx, booking, true)
			if err != nil || !ok || van.ID != row.VanID || van.MovedEarlyAt != nil || van.ArrivedAt == nil {
				return err
			}
			var readings []struct {
				Latitude  float64 `gorm:"column:latitude"`
				Longitude float64 `gorm:"column:longitude"`
			}
			if err := tx.Raw(`SELECT latitude, longitude FROM cow_unit_telemetry WHERE cpo_id = ? AND unit_id = ? AND latitude IS NOT NULL AND observed_at > ?
                ORDER BY observed_at DESC, id DESC LIMIT 1`, van.CPOID, van.UnitID, *van.ArrivedAt).Scan(&readings).Error; err != nil {
				return fmt.Errorf("load van reading: %w", err)
			}
			if len(readings) == 0 {
				return nil
			}
			t, err := vanTerms(tx, booking, van)
			if err != nil {
				return err
			}
			if err := atPlace(booking, maps.Point{Latitude: readings[0].Latitude, Longitude: readings[0].Longitude}, t.geofence); err == nil {
				return nil
			}
			if err := tx.Model(&vanRow{}).Where("id = ? AND moved_early_at IS NULL", van.ID).Updates(map[string]any{"moved_early_at": now, "updated_at": now}).Error; err != nil {
				return fmt.Errorf("flag van moved early: %w", err)
			}
			flagged++
			return service.tellOffice(tx, booking, notify.OfficeVanMovedEarly)
		})
		if err != nil {
			failures = append(failures, fmt.Errorf("moved-early check of booking %s: %w", row.BookingID, err))
		}
	}
	return flagged, errors.Join(failures...)
}

// sweepLateExtras bills a charger reading that arrived after the booking
// was billed (decision Q18): the extra is its own wallet debit linked to the
// booking, worked out by the booking's own price; the invoice stays as
// issued and a lower reading is not refunded. While the booking is open the
// close itself uses the later reading.
func (service *Service) sweepLateExtras(database *gorm.DB, now time.Time) (int, error) {
	var rows []struct {
		SessionID uuid.UUID `gorm:"column:session_id"`
		BookingID uuid.UUID `gorm:"column:booking_id"`
		CPOID     uuid.UUID `gorm:"column:cpo_id"`
	}
	if err := database.Raw(`SELECT s.id AS session_id, s.roaming_booking_id AS booking_id, s.cpo_id FROM charging_sessions s
        JOIN cow_roaming_bookings b ON b.cpo_id = s.cpo_id AND b.id = s.roaming_booking_id
        WHERE s.roaming_booking_id IS NOT NULL AND s.late_status = 'RECONCILIATION_REQUIRED'
          AND b.bill_status = ? AND b.bill_reason IN ? ORDER BY s.late_completed_at LIMIT ?`,
		BillBilled, []string{BillCharged, BillChargedFault}, sweepBatch).Scan(&rows).Error; err != nil {
		return 0, fmt.Errorf("load late readings: %w", err)
	}
	billed := 0
	var failures []error
	for _, row := range rows {
		err := database.Transaction(func(tx *gorm.DB) error {
			if err := lockCPO(tx, row.CPOID); err != nil {
				return err
			}
			booking, ok, err := loadBooking(tx, row.CPOID, row.BookingID, true)
			if err != nil || !ok || booking.BillStatus == nil || *booking.BillStatus != BillBilled || booking.BillTotal == nil || booking.BillReason == nil {
				return err
			}
			var vans []vanRow
			if err := tx.Where("cpo_id = ? AND booking_id = ? AND state IN ? AND responded_at IS NOT NULL", booking.CPOID, booking.ID,
				[]string{VanAccepted, VanEnded}).Order("responded_at DESC, id DESC").Limit(1).Find(&vans).Error; err != nil {
				return fmt.Errorf("load booking van: %w", err)
			}
			if len(vans) != 1 {
				return nil
			}
			facts, err := loadChargeFacts(tx, booking)
			if err != nil {
				return err
			}
			t, err := vanTerms(tx, booking, vans[0])
			if err != nil {
				return err
			}
			// Earlier late debits of this booking count as already paid.
			var paid decimal.NullDecimal
			if err := tx.Raw(`SELECT SUM(amount) FROM wallet_transactions WHERE cpo_id = ? AND roaming_booking_id = ? AND idempotency_key LIKE 'roaming-booking-late-%'`,
				booking.CPOID, booking.ID).Scan(&paid).Error; err != nil {
				return fmt.Errorf("load late debits: %w", err)
			}
			already := *booking.BillTotal
			if paid.Valid {
				already = already.Add(paid.Decimal)
			}
			// A late reading is billed only up to what the charger could
			// deliver (rule 19's meter check).
			var plausible int64
			for _, session := range facts.sessions {
				plausible += session.plausibleWh()
			}
			bill := chargedBill(t, plausible, *booking.BillReason == BillCharged)
			extra := money(t.total(bill.base).Sub(already))
			status := "CONFIRMED_NO_EXTRA"
			if extra.IsPositive() {
				var wallet models.Wallet
				if err := tx.Clauses(lockClause(true)...).First(&wallet, "cpo_id = ? AND id = ?", booking.CPOID, booking.WalletID).Error; err != nil {
					return fmt.Errorf("lock booking wallet: %w", err)
				}
				key := "roaming-booking-late-" + row.SessionID.String()
				bookingID := booking.ID
				ledger := models.WalletTransaction{ID: uuid.New(), CPOID: booking.CPOID, WalletID: wallet.ID, RoamingBookingID: &bookingID, Amount: extra,
					TransactionType: constants.WalletTransactionTypeDebit, Description: "Van booking late charger reading",
					IdempotencyKey: &key, Status: constants.FinancialStatusCompleted, CreatedAt: now, UpdatedAt: now}
				if err := tx.Create(&ledger).Error; err != nil {
					return fmt.Errorf("debit late reading: %w", err)
				}
				if err := tx.Model(&models.Wallet{}).Where("id = ?", wallet.ID).Updates(map[string]any{"balance": wallet.Balance.Sub(extra), "updated_at": now}).Error; err != nil {
					return fmt.Errorf("lower wallet balance: %w", err)
				}
				status = "BILLED"
				if err := service.tellCustomer(tx, booking, notify.CustomerBookingExtraCharged); err != nil {
					return err
				}
				if err := service.notifier.TellLowBalance(tx, wallet, wallet.Balance.Sub(extra)); err != nil {
					return err
				}
			} else {
				extra = decimal.Zero
			}
			if err := tx.Exec(`UPDATE charging_sessions SET late_status = ?, late_amount = ?, updated_at = ? WHERE id = ? AND late_status = 'RECONCILIATION_REQUIRED'`,
				status, extra, now, row.SessionID).Error; err != nil {
				return fmt.Errorf("record late reading: %w", err)
			}
			billed++
			return service.tellCustomer(tx, booking, notify.CustomerBookingChanged)
		})
		if err != nil {
			failures = append(failures, fmt.Errorf("late reading of booking %s: %w", row.BookingID, err))
		}
	}
	return billed, errors.Join(failures...)
}
