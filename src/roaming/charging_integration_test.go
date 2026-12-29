package roaming

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/halops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/invoice"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/liveops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Charging under a booking (3b Stop B). The test Zone: F 100, slab 1 M 100,
// 20 per kWh, GST 18%, restart window 10 minutes, van freed 15 minutes after
// the close without "cable stowed".

// fakeHAL accepts every start and stop and records the stops.
type fakeHAL struct {
	mu    sync.Mutex
	stops []map[string]any
}

func (h *fakeHAL) stopCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.stops)
}

func (h *fakeHAL) lastStop() map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.stops[len(h.stops)-1]
}

// chargingService wires a fake HAL into the customer service (the shared
// start and stop) and makes the van charger ready to charge.
func (f *fixture) chargingService(van testVan) (*Service, *clock, *fakeHAL) {
	f.t.Helper()
	hal := &fakeHAL{}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch {
		case request.Method == http.MethodPut && strings.HasPrefix(request.URL.Path, "/v1/mappings/chargers/"):
			writer.WriteHeader(http.StatusNoContent)
		case request.Method == http.MethodPost && (request.URL.Path == "/v1/remote-commands/start" || request.URL.Path == "/v1/remote-commands/stop"):
			var body map[string]any
			_ = json.NewDecoder(request.Body).Decode(&body)
			kind := "START"
			if strings.HasSuffix(request.URL.Path, "/stop") {
				kind = "STOP"
				if reason, _ := body["requested_stop_reason"].(string); strings.TrimSpace(reason) == "" {
					writer.WriteHeader(http.StatusUnprocessableEntity) // the real HAL refuses a stop without a reason
					return
				}
				hal.mu.Lock()
				hal.stops = append(hal.stops, body)
				hal.mu.Unlock()
			}
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"command": map[string]any{"hal_command_id": uuid.New(), "cms_command_id": body["cms_command_id"], "kind": kind, "state": "OCPP_ACCEPTED", "updated_at": time.Now().UTC()},
			})
		default:
			http.NotFound(writer, request)
		}
	}))
	f.t.Cleanup(server.Close)
	cfg := config.HAL{BaseURL: server.URL, CMSBearerToken: "test", MeterStaleAfter: time.Minute, ConnectionStaleAfter: 15 * time.Minute}
	f.customers.WithHALOperations(halops.New(f.database, cfg), liveops.New(f.database, cfg), cfg)
	f.exec(`UPDATE chargers SET status = 'ACTIVE' WHERE id = ?`, van.charger)
	f.exec(`UPDATE connectors SET status = 'ACTIVE' WHERE charger_id = ?`, van.charger)
	now := time.Now().UTC()
	f.must(f.database.Save(&models.HALChargerRuntime{CMSChargerID: van.charger, CPOID: f.cpo.ID, ConnectionState: "ONLINE", ConnectionGeneration: 1,
		ConnectionSequence: now.UnixNano(), ObservedAt: now, UpdatedAt: now}).Error)
	f.must(f.database.Save(&models.HALConnectorRuntime{CMSConnectorID: f.connectorOf(van), CMSChargerID: van.charger, CPOID: f.cpo.ID,
		OCPPConnectorStatus: "Available", ConnectorStatusSequence: now.UnixNano(), ObservedAt: now, UpdatedAt: now}).Error)
	service, c := f.tripService()
	return service, c, hal
}

func (f *fixture) connectorOf(van testVan) uuid.UUID {
	f.t.Helper()
	var ids []uuid.UUID
	f.must(f.database.Raw(`SELECT id FROM connectors WHERE charger_id = ?`, van.charger).Scan(&ids).Error)
	return ids[0]
}

// atDoor books the van, sets off and arrives at the customer's pin.
func atDoor(t *testing.T, service *Service, f *fixture, c testCustomer, van testVan) BookingView {
	t.Helper()
	booking := acceptedBooking(t, service, f, c, van)
	driver := driverOf(f, van)
	if _, err := service.SetOff(bg, driver, booking.ID, TripRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Arrived(bg, driver, booking.ID, TripRequest{Position: pos(c.pin.Latitude, c.pin.Longitude)}); err != nil {
		t.Fatal(err)
	}
	view, err := service.GetBooking(bg, c.principal, booking.ID)
	if err != nil || view.Status != StatusArrived || view.Code == nil {
		t.Fatalf("at door = %+v %v", view, err)
	}
	return view
}

// materialize turns the booking's open start into a running charge, as the
// charger's StartTransaction would.
func (f *fixture) materialize(bookingID uuid.UUID, startedAt time.Time) uuid.UUID {
	f.t.Helper()
	sessionID := uuid.New()
	f.exec(`INSERT INTO charging_sessions (id, cpo_id, start_intent_id, transaction_id, hal_transaction_id, customer_id, charger_id, connector_id,
            start_time, meter_start_wh, status, tariff_snapshot, tax_snapshot, roaming_booking_id, trace_id, created_at, updated_at)
        SELECT ?, cpo_id, id, ?, ?, customer_id, charger_id, connector_id, ?, 1000, 'ACTIVE', tariff_snapshot, tax_snapshot, roaming_booking_id, trace_id, ?, ?
          FROM charging_start_intents WHERE roaming_booking_id = ? AND materialized_session_id IS NULL ORDER BY created_at DESC LIMIT 1`,
		sessionID, time.Now().UnixNano(), uuid.New(), startedAt, startedAt, startedAt, bookingID)
	f.exec(`UPDATE charging_start_intents SET status = 'ACTUALLY_STARTED', materialized_session_id = ? WHERE roaming_booking_id = ? AND materialized_session_id IS NULL`,
		sessionID, bookingID)
	return sessionID
}

// endCharge ends a charge with wh delivered and the charger's stop reason.
func (f *fixture) endCharge(sessionID uuid.UUID, wh int64, ocppReason string, endedAt time.Time) {
	f.t.Helper()
	f.exec(`UPDATE charging_sessions SET status = 'COMPLETED', settlement_status = 'BOOKING', end_time = ?, meter_stop_wh = 1000 + ?, ocpp_stop_reason = ? WHERE id = ?`,
		endedAt, wh, ocppReason, sessionID)
}

// rejectStart marks the booking's open start as refused by the charger.
func (f *fixture) rejectStart(bookingID uuid.UUID) {
	f.t.Helper()
	f.exec(`UPDATE charging_start_intents SET status = 'REJECTED' WHERE roaming_booking_id = ? AND materialized_session_id IS NULL AND status NOT IN ('REJECTED', 'EXPIRED')`, bookingID)
	f.exec(`UPDATE wallet_holds SET status = 'RELEASED', released_at = now() WHERE start_intent_id IN (SELECT id FROM charging_start_intents WHERE roaming_booking_id = ? AND status = 'REJECTED')`, bookingID)
}

func (f *fixture) vanState(bookingID uuid.UUID) (string, string) {
	f.t.Helper()
	var rows []struct {
		State     string  `gorm:"column:state"`
		EndReason *string `gorm:"column:end_reason"`
	}
	f.must(f.database.Raw(`SELECT state, end_reason FROM cow_roaming_booking_vans WHERE booking_id = ? AND responded_at IS NOT NULL ORDER BY responded_at DESC LIMIT 1`, bookingID).Scan(&rows).Error)
	if rows[0].EndReason == nil {
		return rows[0].State, ""
	}
	return rows[0].State, *rows[0].EndReason
}

func sweep(t *testing.T, service *Service) {
	t.Helper()
	if _, err := service.Sweep(bg); err != nil {
		t.Fatal(err)
	}
}

func ptr(s string) *string { return &s }

func TestBookingChargeCodeRestartCloseAndStowPostgres(t *testing.T) {
	f := newFixture(t)
	van := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)
	customer := f.customer("3000")
	service, c, _ := f.chargingService(van)
	driver := driverOf(f, van)
	connector := f.connectorOf(van)
	booking := atDoor(t, service, f, customer, van)

	// At the door: the Driver sees the van's connector (fits the car), a
	// code is needed, and may start.
	current, err := service.GetDriverCurrent(bg, driver)
	if err != nil || current.Job == nil || current.Job.Charging == nil || !current.Job.Charging.CodeNeeded ||
		len(current.Job.Charging.Connectors) != 1 || !current.Job.Charging.Connectors[0].FitsCar || current.Job.AllowedActions[0] != DriverStart {
		t.Fatalf("driver at door = %+v %v", current.Job, err)
	}

	_, err = service.StartCharge(bg, driver, booking.ID, StartRequest{ConnectorID: connector}, uuid.NewString())
	wantAPIError(t, err, http.StatusBadRequest, "code_required")
	_, err = service.StartCharge(bg, driver, booking.ID, StartRequest{ConnectorID: uuid.New(), Code: booking.Code}, uuid.NewString())
	wantAPIError(t, err, http.StatusConflict, "connector_not_on_van")
	_, err = service.StartCharge(bg, driver, booking.ID, StartRequest{ConnectorID: connector, Code: ptr("12")}, uuid.NewString())
	wantAPIError(t, err, http.StatusBadRequest, "invalid_code")
	wrong := "000000"
	if *booking.Code == wrong {
		wrong = "111111"
	}
	for try := 1; try <= CodeTries; try++ {
		_, err = service.StartCharge(bg, driver, booking.ID, StartRequest{ConnectorID: connector, Code: &wrong}, uuid.NewString())
		wantAPIError(t, err, http.StatusConflict, "code_wrong")
	}
	_, err = service.StartCharge(bg, driver, booking.ID, StartRequest{ConnectorID: connector, Code: booking.Code}, uuid.NewString())
	wantAPIError(t, err, http.StatusConflict, "code_locked")
	if current, _ := service.GetDriverCurrent(bg, driver); current.Job.Charging.CodeLockedUntil == nil {
		t.Fatal("lock time not shown to the Driver")
	}
	c.add(CodeLock + time.Second)

	current, err = service.StartCharge(bg, driver, booking.ID, StartRequest{ConnectorID: connector, Code: booking.Code}, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	if current.Job.Status != StatusCharging || !current.Job.Charging.Starting || len(current.Job.AllowedActions) != 0 {
		t.Fatalf("after start = %+v", current.Job)
	}
	var intents []struct {
		SiteKind  string `gorm:"column:charging_site_kind"`
		Limit     *int64 `gorm:"column:energy_limit_wh"`
		Hold      string `gorm:"column:hold"`
		BookingID string `gorm:"column:roaming_booking_id"`
	}
	f.must(f.database.Raw(`SELECT i.charging_site_kind, i.energy_limit_wh, h.amount::text AS hold, i.roaming_booking_id::text FROM charging_start_intents i
        JOIN wallet_holds h ON h.start_intent_id = i.id WHERE i.roaming_booking_id = ?`, booking.ID).Scan(&intents).Error)
	if len(intents) != 1 || intents[0].SiteKind != "COW_ZONE" || intents[0].Limit == nil || *intents[0].Limit <= 0 || decimal.RequireFromString(intents[0].Hold).Sign() != 0 {
		t.Fatalf("booking start intent = %+v", intents)
	}
	// A second tap while the start is on its way is a repeat.
	if _, err := service.StartCharge(bg, driver, booking.ID, StartRequest{ConnectorID: connector}, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	// The customer cannot cancel while a charge is starting or running.
	view, _ := service.GetBooking(bg, customer.principal, booking.ID)
	for _, action := range view.AllowedActions {
		if action == ActionCancel {
			t.Fatal("cancel offered while the charge starts")
		}
	}
	_, err = service.CancelBooking(bg, customer.principal, booking.ID, CancelRequest{Version: view.Version})
	wantAPIError(t, err, http.StatusConflict, "charge_running")

	started := time.Now().UTC().Add(-time.Hour)
	sessionID := f.materialize(booking.ID, started)
	current, _ = service.GetDriverCurrent(bg, driver)
	if current.Job.Charging.Running == nil || current.Job.Charging.Running.SessionID != sessionID || len(current.Job.AllowedActions) != 1 || current.Job.AllowedActions[0] != DriverStop {
		t.Fatalf("running = %+v", current.Job.Charging)
	}
	view, _ = service.GetBooking(bg, customer.principal, booking.ID)
	if view.Charging == nil || view.Charging.Running == nil || view.AllowedActions[0] != ActionStopCharge {
		t.Fatalf("customer running view = %+v %v", view.Charging, view.AllowedActions)
	}

	// Unplugged at 10 kWh: the restart window opens.
	f.endCharge(sessionID, 10000, "EVDisconnected", started.Add(30*time.Minute))
	sweep(t, service)
	view, _ = service.GetBooking(bg, customer.principal, booking.ID)
	wantUTC(t, view)
	if view.Status != StatusCharging || view.Charging == nil || view.Charging.RestartUntil == nil || view.Charging.DeliveredWh != 10000 {
		t.Fatalf("restart window = %+v", view.Charging)
	}
	// Between charges a cancel is the normal close: F 100 + max(M 100, 200).
	if view.CancelFee != "354.00" {
		t.Fatalf("cancel fee between charges = %s", view.CancelFee)
	}
	current, _ = service.GetDriverCurrent(bg, driver)
	wantUTC(t, current)
	if strings.Join(current.Job.AllowedActions, ",") != DriverStart+","+DriverFinish || current.Job.Charging.CodeNeeded {
		t.Fatalf("between charges actions = %v code %v", current.Job.AllowedActions, current.Job.Charging.CodeNeeded)
	}

	// A restart needs no code.
	if _, err := service.StartCharge(bg, driver, booking.ID, StartRequest{ConnectorID: connector}, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	second := f.materialize(booking.ID, time.Now().UTC().Add(-20*time.Minute))
	f.endCharge(second, 2000, "EVDisconnected", time.Now().UTC())
	sweep(t, service)
	// The window ends: billed like a normal close on 12 kWh.
	c.add(RestartWindow + time.Second)
	sweep(t, service)
	view, _ = service.GetBooking(bg, customer.principal, booking.ID)
	if view.Status != StatusCompleted || view.Bill == nil || view.Bill.Reason != BillCharged || view.Bill.Amount.Total != "401.20" || view.Code != nil {
		t.Fatalf("closed = %s %+v", view.Status, view.Bill)
	}
	if debits := f.debits(booking.ID); len(debits) != 1 || debits[0].Amount.StringFixed(2) != "401.20" {
		t.Fatalf("debits = %+v", debits)
	}
	if f.walletBalance(customer) != "2598.80" {
		t.Fatalf("wallet = %s", f.walletBalance(customer))
	}
	// The van stays busy until "cable stowed".
	if state, _ := f.vanState(booking.ID); state != VanAccepted {
		t.Fatalf("van after close = %s", state)
	}
	current, _ = service.GetDriverCurrent(bg, driver)
	wantUTC(t, current)
	if current.Job == nil || current.Job.ClosedAt == nil || strings.Join(current.Job.AllowedActions, ",") != DriverCableStowed || current.Job.Charging.FreedAt == nil {
		t.Fatalf("after close job = %+v", current.Job)
	}
	_, err = service.FinishCharging(bg, driver, booking.ID, FinishRequest{Reason: FinishDone})
	if err != nil {
		t.Fatalf("finish after the close is a repeat: %v", err)
	}
	current, err = service.CableStowed(bg, driver, booking.ID, TripRequest{})
	if err != nil || current.Job != nil {
		t.Fatalf("stowed = %+v %v", current.Job, err)
	}
	if state, reason := f.vanState(booking.ID); state != VanEnded || reason != EndCableStowed {
		t.Fatalf("van after stow = %s %s", state, reason)
	}
	if _, err := service.CableStowed(bg, driver, booking.ID, TripRequest{}); err != nil {
		t.Fatalf("stow repeat: %v", err)
	}
	view, _ = service.GetBooking(bg, customer.principal, booking.ID)
	wantUTC(t, view)
	detail, err := service.OfficeBooking(bg, f.owner, booking.ID)
	f.must(err)
	if len(detail.Vans) != 1 || detail.Vans[0].CableStowedAt == nil || detail.Vans[0].EndedAt == nil || len(detail.Charges) != 2 || detail.Charges[0].EndedAt == nil || detail.Bill.BilledAt == nil {
		t.Fatalf("office detail = %+v", detail)
	}
	wantUTC(t, detail)
	events := f.events(booking.ID)
	if countType(events, notify.DriverBookingClosed) != 1 || countType(events, notify.OfficeBookingFaultClosed) != 0 || countType(events, notify.CustomerBookingCharging) == 0 {
		t.Fatal("close messages wrong")
	}

	// One invoice: visit fees then the energy.
	zone, _ := time.LoadLocation("Asia/Kolkata")
	invoices, err := invoice.NewService(f.database, config.Invoice{StorageRoot: t.TempDir(), WorkerPoll: time.Second, BatchSize: 10}, zone)
	f.must(err)
	f.must(invoices.ReconcileBookings(bg, 10))
	var snapshots []string
	f.must(f.database.Raw(`SELECT snapshot::text FROM cow_roaming_booking_invoices WHERE booking_id = ? AND generation_status = 'READY'`, booking.ID).Scan(&snapshots).Error)
	if len(snapshots) != 1 || !strings.Contains(snapshots[0], `"Visit fees"`) || !strings.Contains(snapshots[0], `12.000 kWh at 20.00 per kWh`) || !strings.Contains(snapshots[0], `"240.00"`) {
		t.Fatalf("invoice snapshot = %v", snapshots)
	}
}

func TestBookingDriverStopCustomerStopAndStowTimeoutPostgres(t *testing.T) {
	f := newFixture(t)
	van := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)
	customer := f.customer("3000")
	service, c, hal := f.chargingService(van)
	driver := driverOf(f, van)
	connector := f.connectorOf(van)

	// Driver stop for the van's battery: the operator's side, M waived.
	booking := atDoor(t, service, f, customer, van)
	if _, err := service.StartCharge(bg, driver, booking.ID, StartRequest{ConnectorID: connector, Code: booking.Code}, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	sessionID := f.materialize(booking.ID, time.Now().UTC().Add(-time.Hour))
	_, err := service.StopCharge(bg, driver, booking.ID, StopRequest{Reason: "TIRED"}, uuid.NewString())
	wantAPIError(t, err, http.StatusBadRequest, "invalid_reason")
	_, err = service.StopCharge(bg, driver, booking.ID, StopRequest{Reason: StopOther}, uuid.NewString())
	wantAPIError(t, err, http.StatusBadRequest, "invalid_reason")
	if _, err := service.StopCharge(bg, driver, booking.ID, StopRequest{Reason: StopVanBatteryLow}, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	if hal.stopCount() != 1 || hal.lastStop()["requested_stop_initiator"] != "CPO" || hal.lastStop()["requested_stop_reason"] != "driver_stop:VAN_BATTERY_LOW" {
		t.Fatalf("HAL stop = %v", hal.lastStop())
	}
	var stamp []struct {
		StoppedBy  *string `gorm:"column:stopped_by"`
		StopReason *string `gorm:"column:stop_reason"`
	}
	f.must(f.database.Raw(`SELECT stopped_by, stop_reason FROM cow_roaming_bookings WHERE id = ?`, booking.ID).Scan(&stamp).Error)
	if *stamp[0].StoppedBy != StoppedByDriver || *stamp[0].StopReason != StopVanBatteryLow {
		t.Fatalf("stamp = %+v", stamp[0])
	}
	f.endCharge(sessionID, 2000, "Remote", time.Now().UTC())
	sweep(t, service)
	view, _ := service.GetBooking(bg, customer.principal, booking.ID)
	// F 100 + 2 kWh x 20 = 140, +18% = 165.20.
	if view.Status != StatusCompleted || view.Bill == nil || view.Bill.Reason != BillChargedFault || view.Bill.Amount.Total != "165.20" ||
		view.Charging == nil || view.Charging.StopReason == nil || *view.Charging.StopReason != StopVanBatteryLow {
		t.Fatalf("driver stop close = %s %+v %+v", view.Status, view.Bill, view.Charging)
	}
	if countType(f.events(booking.ID), notify.OfficeBookingFaultClosed) != 1 {
		t.Fatal("office not told about the operator-side close")
	}
	// No "cable stowed": the van is freed 15 minutes after the close.
	// (The close is moved back in time: the van's readings cannot be in the
	// future for the next booking.)
	f.exec(`UPDATE cow_roaming_bookings SET closed_at = closed_at - interval '14 minutes' WHERE id = ?`, booking.ID)
	sweep(t, service)
	if state, _ := f.vanState(booking.ID); state != VanAccepted {
		t.Fatal("van freed too early")
	}
	f.exec(`UPDATE cow_roaming_bookings SET closed_at = closed_at - interval '2 minutes' WHERE id = ?`, booking.ID)
	sweep(t, service)
	if state, reason := f.vanState(booking.ID); state != VanEnded || reason != EndStowTimeout {
		t.Fatalf("van after wait = %s %s", state, reason)
	}
	if countType(f.events(booking.ID), notify.OfficeBookingProblem) != 1 {
		t.Fatal("office not told about the van freed without the tap")
	}

	// Customer stop from the app: billed like a normal close.
	c.add(time.Second)
	second := atDoor(t, service, f, customer, van)
	if _, err := service.StartCharge(bg, driver, second.ID, StartRequest{ConnectorID: connector, Code: second.Code}, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	session2 := f.materialize(second.ID, time.Now().UTC().Add(-time.Hour))
	if err := f.customers.StopCharging(bg, customer.principal, session2, customerauth.ChargingStopRequest{}, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	if stop := hal.lastStop(); stop["requested_stop_initiator"] != "CUSTOMER" || stop["requested_stop_reason"] != "stopped_by_customer" {
		t.Fatalf("customer stop = %v", hal.lastStop())
	}
	// A Driver stop after the customer's keeps the customer's (first stop counts).
	if _, err := service.StopCharge(bg, driver, second.ID, StopRequest{Reason: StopSafety}, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	f.endCharge(session2, 1000, "Remote", time.Now().UTC())
	sweep(t, service)
	view, _ = service.GetBooking(bg, customer.principal, second.ID)
	// F 100 + max(M 100, 20) = 200, +18% = 236.00.
	if view.Bill == nil || view.Bill.Reason != BillCharged || view.Bill.Amount.Total != "236.00" || view.Charging.StoppedBy == nil || *view.Charging.StoppedBy != StoppedByCustomer {
		t.Fatalf("customer stop close = %+v %+v", view.Bill, view.Charging)
	}
}

func TestBookingFailedStartsAndFinishRulesPostgres(t *testing.T) {
	f := newFixture(t)
	van := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)
	customer := f.customer("3000")
	service, _, _ := f.chargingService(van)
	driver := driverOf(f, van)
	connector := f.connectorOf(van)
	booking := atDoor(t, service, f, customer, van)

	_, err := service.FinishCharging(bg, driver, booking.ID, FinishRequest{Reason: FinishDone})
	wantAPIError(t, err, http.StatusConflict, "nothing_charged")
	for try := 1; try <= FailedStartsLimit; try++ {
		if _, err := service.StartCharge(bg, driver, booking.ID, StartRequest{ConnectorID: connector, Code: booking.Code}, uuid.NewString()); err != nil {
			t.Fatalf("start %d: %v", try, err)
		}
		f.rejectStart(booking.ID)
		sweep(t, service)
		view, _ := service.GetBooking(bg, customer.principal, booking.ID)
		if try < FailedStartsLimit && (view.Status != StatusArrived || view.Charging == nil || view.Charging.FailedStarts != try) {
			t.Fatalf("after failed start %d = %s %+v", try, view.Status, view.Charging)
		}
		if try == FailedStartsLimit && (view.Status != StatusFailed || view.CloseReason == nil || *view.CloseReason != CloseFailedStarts || view.Bill == nil || view.Bill.Status != BillNone) {
			t.Fatalf("after 3 failed starts = %s %v %+v", view.Status, view.CloseReason, view.Bill)
		}
	}
	if len(f.debits(booking.ID)) != 0 || f.walletBalance(customer) != "3000.00" {
		t.Fatal("failed starts were billed")
	}
	if _, err := service.CableStowed(bg, driver, booking.ID, TripRequest{}); err != nil {
		t.Fatal(err)
	}

	// Finish with a charger fault between charges: F + energy, M waived.
	second := atDoor(t, service, f, customer, van)
	if _, err := service.StartCharge(bg, driver, second.ID, StartRequest{ConnectorID: connector, Code: second.Code}, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	sessionID := f.materialize(second.ID, time.Now().UTC().Add(-time.Hour))
	_, err = service.FinishCharging(bg, driver, second.ID, FinishRequest{Reason: FinishChargerFault})
	wantAPIError(t, err, http.StatusConflict, "charge_running")
	f.endCharge(sessionID, 1000, "PowerLoss", time.Now().UTC())
	sweep(t, service)
	_, err = service.FinishCharging(bg, driver, second.ID, FinishRequest{Reason: "NOPE"})
	wantAPIError(t, err, http.StatusBadRequest, "invalid_reason")
	if _, err := service.FinishCharging(bg, driver, second.ID, FinishRequest{Reason: FinishChargerFault}); err != nil {
		t.Fatal(err)
	}
	view, _ := service.GetBooking(bg, customer.principal, second.ID)
	// F 100 + 20 = 120, +18% = 141.60.
	if view.Bill == nil || view.Bill.Reason != BillChargedFault || view.Bill.Amount.Total != "141.60" {
		t.Fatalf("finish fault = %+v", view.Bill)
	}
}

func TestBookingOfficeCloseSilentCloseAndLateExtraPostgres(t *testing.T) {
	f := newFixture(t)
	van := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)
	customer := f.customer("3000")
	service, c, _ := f.chargingService(van)
	driver := driverOf(f, van)
	connector := f.connectorOf(van)

	// The office closes the charge: operator side, no restart.
	booking := atDoor(t, service, f, customer, van)
	if _, err := service.StartCharge(bg, driver, booking.ID, StartRequest{ConnectorID: connector, Code: booking.Code}, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	sessionID := f.materialize(booking.ID, time.Now().UTC().Add(-time.Hour))
	f.endCharge(sessionID, 3000, "", time.Now().UTC())
	f.exec(`UPDATE charging_sessions SET closed_by = 'CPO_STAFF', closed_at = now(), close_reason = 'office', closed_by_actor_id = ? WHERE id = ?`, f.owner.UserID, sessionID)
	sweep(t, service)
	view, _ := service.GetBooking(bg, customer.principal, booking.ID)
	// F 100 + 60 = 160, +18% = 188.80.
	if view.Bill == nil || view.Bill.Reason != BillChargedFault || view.Bill.Amount.Total != "188.80" || *view.Charging.StoppedBy != StoppedByOffice {
		t.Fatalf("office close = %+v %+v", view.Bill, view.Charging)
	}
	// The charger's real stop reading comes later: the extra is its own debit.
	f.exec(`UPDATE charging_sessions SET late_status = 'RECONCILIATION_REQUIRED', late_meter_stop_wh = 1000 + 5000, late_completed_at = now() WHERE id = ?`, sessionID)
	sweep(t, service)
	debits := f.debits(booking.ID)
	// 2 kWh more = 40, +18% = 47.20.
	if len(debits) != 2 || debits[1].Amount.StringFixed(2) != "47.20" {
		t.Fatalf("late debits = %+v", debits)
	}
	var late []string
	f.must(f.database.Raw(`SELECT late_status FROM charging_sessions WHERE id = ?`, sessionID).Scan(&late).Error)
	if late[0] != "BILLED" {
		t.Fatalf("late status = %s", late[0])
	}
	sweep(t, service)
	if len(f.debits(booking.ID)) != 2 {
		t.Fatal("late extra billed twice")
	}
	// The extra has its own GST debit note, naming the booking's invoice.
	zone, err := time.LoadLocation("Asia/Kolkata")
	f.must(err)
	invoices, err := invoice.NewService(f.database, config.Invoice{StorageRoot: t.TempDir(), WorkerPoll: time.Second, BatchSize: 50}, zone)
	f.must(err)
	for range 2 {
		f.must(invoices.ReconcileBookings(bg, 100))
		// Late debits left in the shared test database by other tests may
		// fail; this booking's own note is checked below.
		if err := invoices.ReconcileDebitNotes(bg, 1000); err != nil {
			t.Logf("rows of other tests in the shared database: %v", err)
		}
	}
	notes, err := invoice.ListDebitNotes(f.database, f.cpo.ID, []uuid.UUID{booking.ID})
	f.must(err)
	if got := notes[booking.ID]; len(got) != 1 || got[0].Taxable != "40.00" || got[0].GST != "7.20" || got[0].Total != "47.20" ||
		got[0].Status != invoice.NoteReady || !strings.HasPrefix(got[0].Number, "DN/") || !strings.HasPrefix(got[0].InvoiceNumber, "INV/") {
		t.Fatalf("booking debit notes = %+v", notes)
	}
	view, err = service.WithInvoices(invoices).GetBooking(bg, customer.principal, booking.ID)
	if err != nil || len(view.Bill.DebitNotes) != 1 || view.Bill.Amount.Total != "188.80" {
		t.Fatalf("bill with debit note = %+v %v", view.Bill, err)
	}
	file, err := service.OpenDebitNote(bg, customer.principal, booking.ID, view.Bill.DebitNotes[0].ID)
	f.must(err)
	file.Content.Close()
	if !strings.HasPrefix(file.Name, "DN-") {
		t.Fatalf("debit note file = %s", file.Name)
	}
	_, err = service.OpenDebitNote(bg, customer.principal, booking.ID, uuid.New())
	wantAPIError(t, err, http.StatusNotFound, "debit_note_not_found")
	_, err = service.OpenDebitNote(bg, f.customer("3000").principal, booking.ID, view.Bill.DebitNotes[0].ID)
	if err == nil {
		t.Fatal("another customer opened the debit note")
	}
	f.refundsGetCreditNotes(service, invoices, customer, booking.ID)
	if got := countType(f.events(booking.ID), notify.CustomerBookingExtraCharged); got != 1 {
		t.Fatalf("extra charged messages = %d, want 1", got)
	}
	if _, err := service.CableStowed(bg, driver, booking.ID, TripRequest{}); err != nil {
		t.Fatal(err)
	}

	// A silent auto-close is a fault: the restart window, then M waived.
	c.add(time.Second)
	second := atDoor(t, service, f, customer, van)
	if _, err := service.StartCharge(bg, driver, second.ID, StartRequest{ConnectorID: connector, Code: second.Code}, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	session2 := f.materialize(second.ID, time.Now().UTC().Add(-time.Hour))
	f.endCharge(session2, 1000, "", time.Now().UTC())
	f.exec(`UPDATE charging_sessions SET closed_by = 'AUTO_STUCK', closed_at = now(), close_reason = 'silent', close_timeout_minutes = 30 WHERE id = ?`, session2)
	sweep(t, service)
	if view, _ := service.GetBooking(bg, customer.principal, second.ID); view.Status != StatusCharging || view.Charging.RestartUntil == nil {
		t.Fatalf("silent close = %s %+v", view.Status, view.Charging)
	}
	c.add(RestartWindow + time.Second)
	sweep(t, service)
	if view, _ := service.GetBooking(bg, customer.principal, second.ID); view.Bill == nil || view.Bill.Reason != BillChargedFault || view.Bill.Amount.Total != "141.60" {
		t.Fatalf("silent close bill = %+v", view.Bill)
	}
}
