package customerauth

import (
	"errors"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/walletsite"
	"net/http"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/halops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/invoice"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Booking money paths (ADR 0018 rules 18 and 24, ROAMING step R4). Nothing
// places bookings yet, so these tests write booking rows directly. The
// existing settlement, close, admission and chargeability suites stay
// untouched and pin that charges without a booking answer as before.

// bookingZones keeps one test Zone per harness (one Zone per circle).
var bookingZones = map[*settlementHarness]uuid.UUID{}

// bookingZone makes (once per harness) the Zone a test booking needs.
func (h *settlementHarness) bookingZone() uuid.UUID {
	h.t.Helper()
	if zoneID, ok := bookingZones[h]; ok {
		return zoneID
	}
	now := time.Now().UTC()
	user := models.User{ID: uuid.New(), Email: uuid.NewString() + "@example.com", PasswordHash: "not-used", FullName: "Booking test staff",
		IsActive: true, IsVerified: true, PasswordChangedAt: now, CreatedAt: now, UpdatedAt: now}
	if err := h.db.Create(&user).Error; err != nil {
		h.t.Fatalf("create staff user: %v", err)
	}
	gstID, zoneID := uuid.New(), uuid.New()
	if err := h.db.Exec(`INSERT INTO gsts (id, cpo_id, name, state, sgst_rate, cgst_rate, igst_rate, is_active) VALUES (?, ?, ?, ?, 9, 9, 0, true)`,
		gstID, h.fixture.cpo.ID, "Booking zone GST "+gstID.String()[:8], constants.WestBengal).Error; err != nil {
		h.t.Fatalf("insert GST: %v", err)
	}
	if err := h.db.Exec(`INSERT INTO cow_zones (id, cpo_id, name, center_latitude, center_longitude, radius_meters, state, gst_id, status, version, created_by_user_id, updated_by_user_id, created_at, updated_at)
		VALUES (?, ?, 'Booking test zone '||?, 22.58, 88.41, 5000, ?, ?, 'ACTIVE', 1, ?, ?, ?, ?)`,
		zoneID, h.fixture.cpo.ID, zoneID.String()[:8], constants.WestBengal, gstID, user.ID, user.ID, now, now).Error; err != nil {
		h.t.Fatalf("insert zone: %v", err)
	}
	bookingZones[h] = zoneID
	return zoneID
}

// openBooking writes an open booking in `status` for the customer, with a
// booking hold of `held` (no hold row when held is empty).
func (h *settlementHarness) openBooking(principal Principal, status, held string) uuid.UUID {
	h.t.Helper()
	now := time.Now().UTC()
	bookingID := uuid.New()
	if err := h.db.Exec(`INSERT INTO cow_roaming_bookings (id, cpo_id, customer_id, wallet_id, zone_id, kind, status, status_changed_at,
		vehicle_snapshot, address_snapshot, service_latitude, service_longitude, version, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 'NOW', ?, ?, '{}', '{}', 22.58, 88.41, 1, ?, ?)`,
		bookingID, principal.CPOID, principal.CustomerID, principal.Wallet.ID, h.bookingZone(), status, now, now, now).Error; err != nil {
		h.t.Fatalf("insert booking: %v", err)
	}
	if held != "" {
		if err := h.db.Exec(`INSERT INTO cow_roaming_booking_holds (id, cpo_id, customer_id, booking_id, wallet_id, amount, currency, status, version, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, 'INR', 'HELD', 1, ?, ?)`,
			uuid.New(), principal.CPOID, principal.CustomerID, bookingID, principal.Wallet.ID, decimal.RequireFromString(held), now, now).Error; err != nil {
			h.t.Fatalf("insert booking hold: %v", err)
		}
	}
	return bookingID
}

// closeBooking closes the booking the way a cancel will (hold released).
func (h *settlementHarness) closeBooking(bookingID uuid.UUID) {
	h.t.Helper()
	now := time.Now().UTC()
	if err := h.db.Exec(`UPDATE cow_roaming_bookings SET status = 'CANCELLED', closed_at = ?, close_reason = 'test', due_at = NULL, updated_at = ? WHERE id = ?`, now, now, bookingID).Error; err != nil {
		h.t.Fatalf("close booking: %v", err)
	}
	if err := h.db.Exec(`UPDATE cow_roaming_booking_holds SET status = 'RELEASED', amount = 0, updated_at = ? WHERE booking_id = ?`, now, bookingID).Error; err != nil {
		h.t.Fatalf("release booking hold: %v", err)
	}
}

// startBooked starts a charge the way a start under a booking will look:
// the start intent carries the booking and its own wallet hold is zero.
// Until the booking start exists (step R9) the start is admitted first and
// the booking is attached before the charger confirms it.
func (h *settlementHarness) startBooked(duration time.Duration) (settlementRun, uuid.UUID) {
	h.t.Helper()
	principal := createChargingAdmissionCustomer(h.t, h.db, h.fixture.cpo.ID, time.Now().UTC())
	if err := h.db.Model(&models.Wallet{}).Where("id = ?", principal.Wallet.ID).Update("balance", decimal.RequireFromString("1000.00")).Error; err != nil {
		h.t.Fatalf("set opening balance: %v", err)
	}
	connector := h.fixture.newConnector(h.t)
	setChargingAdmissionProjection(h.t, h.db, h.fixture, connector.ID, "ONLINE", "Available", time.Now().UTC())
	response, err := h.service.StartCharging(h.ctx, principal, ChargingStartRequest{ChargerID: h.fixture.charger.ChargerID, ConnectorID: connector.ID}, uuid.NewString())
	if err != nil || response.Status != constants.StartIntentStatusProtocolAcknowledged {
		h.t.Fatalf("start response=%+v err=%v", response, err)
	}
	intent, command, hold := loadStartAttempt(h.t, h.db, response.StartIntentID)
	bookingID := h.openBooking(principal, "CHARGING", "500.00")
	if err := h.db.Model(&models.ChargingStartIntent{}).Where("id = ?", intent.ID).Update("roaming_booking_id", bookingID).Error; err != nil {
		h.t.Fatalf("link start to booking: %v", err)
	}
	if err := h.db.Model(&models.WalletHold{}).Where("id = ?", hold.ID).Update("amount", decimal.Zero).Error; err != nil {
		h.t.Fatalf("zero the start hold: %v", err)
	}
	h.ocppID++
	startedAt := time.Now().UTC().Add(-duration).Truncate(time.Second)
	halTransactionID := uuid.New()
	if err := h.service.MaterializeAuthoritativeStart(h.ctx, halops.StartEvidence{HALTransactionID: halTransactionID, HALCommandID: *command.HALCommandID, CMSCommandID: command.CMSCommandID, CMSStartIntentID: intent.ID, CPOID: h.fixture.cpo.ID, CMSChargerID: h.fixture.charger.ID, CMSConnectorID: connector.ID, ChargerOCPPIdentity: h.fixture.charger.OCPPIdentity, OCPPConnectorNumber: connector.ConnectorNumber, OCPPTransactionID: h.ocppID, MeterStartWh: 100, ActualStartedAt: startedAt}); err != nil {
		h.t.Fatalf("materialize start: %v", err)
	}
	var session models.ChargingSession
	if err := h.db.First(&session, "hal_transaction_id = ?", halTransactionID).Error; err != nil {
		h.t.Fatalf("load materialized session: %v", err)
	}
	if session.RoamingBookingID == nil || *session.RoamingBookingID != bookingID {
		h.t.Fatalf("session booking=%v, want %s copied from the start", session.RoamingBookingID, bookingID)
	}
	if err := h.db.First(&hold, "id = ?", hold.ID).Error; err != nil {
		h.t.Fatalf("reload hold: %v", err)
	}
	evidence := halops.CompletionEvidence{HALTransactionID: halTransactionID, CMSStartIntentID: intent.ID, CMSCommandID: command.CMSCommandID, CPOID: h.fixture.cpo.ID, CMSChargerID: h.fixture.charger.ID, CMSConnectorID: connector.ID, ChargerOCPPIdentity: h.fixture.charger.OCPPIdentity, OCPPConnectorNumber: connector.ConnectorNumber, OCPPTransactionID: h.ocppID, ActualStartedAt: startedAt, MeterStartWh: 100, ActualCompletedAt: startedAt.Add(duration), OCPPStopReason: "Local"}
	return settlementRun{principal: principal, session: session, hold: hold, evidence: evidence}, bookingID
}

// requirePaidByBooking: the charge ended, nothing was debited or paid, its
// own hold is captured and the wallet is untouched.
func requirePaidByBooking(t *testing.T, h *settlementHarness, run settlementRun, label string) {
	t.Helper()
	if run.session.Status != constants.SessionStatusCompleted || run.session.SettlementStatus != settlementStatusBooking || run.session.SettledAt != nil {
		t.Fatalf("%s: status=%s settlement=%s settled_at=%v, want COMPLETED/BOOKING, not settled", label, run.session.Status, run.session.SettlementStatus, run.session.SettledAt)
	}
	if run.hold.Status != constants.WalletHoldStatusCaptured || !run.hold.Amount.IsZero() {
		t.Fatalf("%s: start hold status=%s amount=%s, want CAPTURED 0", label, run.hold.Status, run.hold.Amount)
	}
	var rows int64
	if err := h.db.Model(&models.WalletTransaction{}).Where("session_id = ?", run.session.ID).Count(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if _, payments := h.money(run); rows != 0 || payments != 0 {
		t.Fatalf("%s: ledger rows=%d payments=%d, want none (the booking pays once)", label, rows, payments)
	}
	if balance := h.wallet(run).Balance; !balance.Equal(decimal.RequireFromString("1000.00")) {
		t.Fatalf("%s: wallet=%s, want 1000.00 untouched", label, balance)
	}
}

func TestBookingHoldCountsInUsableBalanceWithPostgreSQL(t *testing.T) {
	h := newSettlementHarness(t)
	principal := createChargingAdmissionCustomer(t, h.db, h.fixture.cpo.ID, time.Now().UTC())
	legacy := func() decimal.Decimal {
		var reserved decimal.Decimal
		if err := h.db.Model(&models.WalletHold{}).Where("wallet_id = ? AND status IN ?", principal.Wallet.ID, []constants.WalletHoldStatus{constants.WalletHoldStatusHeld, constants.WalletHoldStatusReconciling}).Select("COALESCE(SUM(amount), 0)").Scan(&reserved).Error; err != nil {
			t.Fatal(err)
		}
		return reserved
	}
	sum := func() decimal.Decimal {
		got, err := outstandingWalletHolds(h.db, principal.Wallet.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got, want := sum(), legacy(); !got.Equal(want) || !got.IsZero() {
		t.Fatalf("no holds: sum=%s legacy=%s, want both 0", got, want)
	}
	bookingID := h.openBooking(principal, "OFFERED", "826.00")
	if got := sum(); !got.Equal(decimal.RequireFromString("826.00")) {
		t.Fatalf("held booking hold: sum=%s, want 826.00", got)
	}
	h.closeBooking(bookingID)
	if got, want := sum(), legacy(); !got.Equal(want) || !got.IsZero() {
		t.Fatalf("released booking hold: sum=%s legacy=%s, want both 0", got, want)
	}
	// An ordinary charge hold and a booking hold add up.
	run := h.start(time.Hour)
	h.openBooking(run.principal, "CHARGING", "100.00")
	got, err := outstandingWalletHolds(h.db, run.principal.Wallet.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := run.hold.Amount.Add(decimal.RequireFromString("100.00")); !got.Equal(want) {
		t.Fatalf("charge hold + booking hold: sum=%s, want %s", got, want)
	}
}

func TestStartRefusedWhileBookingOpenWithPostgreSQL(t *testing.T) {
	h := newSettlementHarness(t)
	principal := createChargingAdmissionCustomer(t, h.db, h.fixture.cpo.ID, time.Now().UTC())
	if err := h.db.Model(&models.Wallet{}).Where("id = ?", principal.Wallet.ID).Update("balance", decimal.RequireFromString("1000.00")).Error; err != nil {
		t.Fatal(err)
	}
	countIntents := func() int64 {
		var n int64
		if err := h.db.Model(&models.ChargingStartIntent{}).Where("customer_id = ?", principal.CustomerID).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}
	offline := h.fixture.newConnector(t)
	setChargingAdmissionProjection(t, h.db, h.fixture, offline.ID, "OFFLINE", "Unavailable", time.Now().UTC())
	online := h.fixture.newConnector(t)
	setChargingAdmissionProjection(t, h.db, h.fixture, online.ID, "ONLINE", "Available", time.Now().UTC())
	start := func(connectorID uuid.UUID) error {
		_, err := h.service.StartCharging(h.ctx, principal, ChargingStartRequest{ChargerID: h.fixture.charger.ChargerID, ConnectorID: connectorID}, uuid.NewString())
		return err
	}
	wantCode := func(label string, err error, status int, code string) {
		t.Helper()
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Status != status || apiErr.Code != code {
			t.Fatalf("%s: err=%v, want %d %s", label, err, status, code)
		}
	}

	// Without a booking: today's answer on an offline connector.
	wantCode("no booking, offline", start(offline.ID), http.StatusConflict, "connector_not_available")

	for _, status := range []string{"PICKING", "OFFERED", "ACCEPTED", "EN_ROUTE", "ARRIVED", "CHARGING"} {
		bookingID := h.openBooking(principal, status, "")
		wantCode(status+" offline", start(offline.ID), http.StatusConflict, "roaming_booking_open")
		wantCode(status+" online", start(online.ID), http.StatusConflict, "roaming_booking_open")
		if n := countIntents(); n != 0 {
			t.Fatalf("%s: refused start created %d intents", status, n)
		}
		h.closeBooking(bookingID)
	}

	// Booking closed: the offline answer is back and an online start works.
	wantCode("closed booking, offline", start(offline.ID), http.StatusConflict, "connector_not_available")
	if err := start(online.ID); err != nil {
		t.Fatalf("start after the booking closed: %v", err)
	}
	if n := countIntents(); n != 1 {
		t.Fatalf("intents=%d, want 1", n)
	}
}

func TestChargeabilityShowsOpenBookingWithPostgreSQL(t *testing.T) {
	h := newSettlementHarness(t)
	principal := createChargingAdmissionCustomer(t, h.db, h.fixture.cpo.ID, time.Now().UTC())
	if err := h.db.Model(&models.Wallet{}).Where("id = ?", principal.Wallet.ID).Update("balance", decimal.RequireFromString("1000.00")).Error; err != nil {
		t.Fatal(err)
	}
	connector := h.fixture.newConnector(t)
	setChargingAdmissionProjection(t, h.db, h.fixture, connector.ID, "ONLINE", "Available", time.Now().UTC())
	if err := h.db.Create(&models.HALChargerMapping{CMSChargerID: h.fixture.charger.ID, CPOID: h.fixture.cpo.ID, ChargerOCPPIdentity: h.fixture.charger.OCPPIdentity, SyncState: "SYNCHRONIZED", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}).Error; err != nil {
		t.Fatalf("create HAL mapping: %v", err)
	}
	reason := func() (string, string) {
		t.Helper()
		response, err := h.service.ListCustomerChargerChargeability(h.ctx, principal, []string{h.fixture.charger.ChargerID})
		if err != nil || len(response.Chargers) != 1 {
			t.Fatalf("chargeability=%+v err=%v", response, err)
		}
		for _, c := range response.Chargers[0].Connectors {
			if c.ConnectorID == connector.ID {
				return response.Chargers[0].ChargeabilityReason, c.ChargeabilityReason
			}
		}
		t.Fatalf("connector missing from %+v", response.Chargers[0])
		return "", ""
	}
	if charger, conn := reason(); charger != chargeabilityAvailable || conn != chargeabilityAvailable {
		t.Fatalf("no booking: charger=%s connector=%s, want AVAILABLE", charger, conn)
	}
	bookingID := h.openBooking(principal, "OFFERED", "999.00")
	if charger, conn := reason(); charger != chargeabilityCustomerBookingOpen || conn != chargeabilityCustomerBookingOpen {
		t.Fatalf("open booking: charger=%s connector=%s, want CUSTOMER_BOOKING_OPEN", charger, conn)
	}
	h.closeBooking(bookingID)
	if charger, conn := reason(); charger != chargeabilityAvailable || conn != chargeabilityAvailable {
		t.Fatalf("closed booking: charger=%s connector=%s, want AVAILABLE again", charger, conn)
	}
}

func TestBookingChargeIsNotBilledOnItsOwnWithPostgreSQL(t *testing.T) {
	t.Run("normal end", func(t *testing.T) {
		h := newSettlementHarness(t)
		run, bookingID := h.startBooked(time.Hour)
		h.complete(&run, 1000)
		// Wallet site tag: the charge and the booking's own debit are both
		// COW_ROAMING in the booking's Zone, naming the booking.
		chargeRow, bookingRow := uuid.New(), uuid.New()
		tags, err := walletsite.Tags(h.db, h.fixture.cpo.ID, []walletsite.Ref{{ID: chargeRow, SessionID: &run.session.ID}, {ID: bookingRow, RoamingBookingID: &bookingID}})
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range []uuid.UUID{chargeRow, bookingRow} {
			if site, ok := tags[row]; !ok || site.Kind != walletsite.KindCowRoaming || site.BookingID == nil || *site.BookingID != bookingID ||
				site.ZoneID == nil || *site.ZoneID != h.bookingZone() || site.ZoneName == nil || site.HubID != nil {
				t.Fatalf("booking site = %+v", tags)
			}
		}
		if !run.session.TotalAmount.Equal(decimal.RequireFromString("11.80")) {
			t.Fatalf("metered amount=%s, want 11.80 recorded for the booking close", run.session.TotalAmount)
		}
		requirePaidByBooking(t, h, run, "completed")
		found := false
		for _, summary := range h.traceSummaries(run) {
			found = found || summary == "Charge belongs to a van booking; the booking is billed once when it closes"
		}
		if !found {
			t.Fatalf("booking trace missing: %v", h.traceSummaries(run))
		}
		// Replays and the settlement reconciler change nothing.
		if err := h.service.MaterializeAuthoritativeCompletion(h.ctx, run.evidence); err != nil {
			t.Fatalf("duplicate completion: %v", err)
		}
		if err := h.service.ReconcileCompletedSettlements(h.ctx, 50); err != nil {
			t.Fatalf("settlement reconciler: %v", err)
		}
		h.reload(&run)
		requirePaidByBooking(t, h, run, "after replay")
		// No invoice for the charge on its own.
		invoices, err := invoice.NewService(h.db, config.Invoice{StorageRoot: t.TempDir(), WorkerPoll: time.Minute, BatchSize: 20}, time.UTC)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := invoices.EnsureInvoice(h.ctx, run.session.ID); err != nil {
			t.Fatalf("ensure invoice: %v", err)
		}
		var issued int64
		if err := h.db.Model(&models.ChargingSessionInvoice{}).Where("session_id = ?", run.session.ID).Count(&issued).Error; err != nil {
			t.Fatal(err)
		}
		if issued != 0 {
			t.Fatalf("booking charge got %d invoices of its own", issued)
		}
	})

	t.Run("above its zero hold is not an overshoot", func(t *testing.T) {
		h := newSettlementHarness(t)
		h.setChargerMaxPowerKW(1) // 1 kW for an hour: 50 kWh is implausible
		run, _ := h.startBooked(time.Hour)
		h.complete(&run, 50000)
		requirePaidByBooking(t, h, run, "implausible meter")
	})

	t.Run("customer close then late extra is recorded, not debited", func(t *testing.T) {
		h := newSettlementHarness(t)
		run, _ := h.startBooked(time.Hour)
		h.closeAt(&run, 500)
		requirePaidByBooking(t, h, run, "closed")
		h.complete(&run, 1000)
		requireLate(t, run, lateStatusReconciliationRequired, 1100, "5.90")
		if len(h.lateDebits(run)) != 0 {
			t.Fatal("late extra on a booking charge was debited")
		}
		requirePaidByBooking(t, h, run, "after late reading")
	})

	t.Run("office settle at the hold leaves a booking charge alone", func(t *testing.T) {
		h := newSettlementHarness(t)
		run, _ := h.startBooked(time.Hour)
		h.complete(&run, 1000)
		// Force the state the office action acts on.
		if err := h.db.Model(&models.ChargingSession{}).Where("id = ?", run.session.ID).Updates(map[string]any{"status": constants.SessionStatusReconciliationRequired, "settlement_status": "RECONCILIATION_REQUIRED"}).Error; err != nil {
			t.Fatal(err)
		}
		staff := uuid.New()
		if err := h.service.resolveEndedReconciliationByCPO(h.ctx, run.session.ID, staff, "test"); err != nil {
			t.Fatalf("office settle: %v", err)
		}
		h.reload(&run)
		if !run.session.TotalAmount.Equal(decimal.RequireFromString("11.80")) || run.session.ClosedBy != nil {
			t.Fatalf("office settle changed a booking charge: total=%s closed_by=%v", run.session.TotalAmount, run.session.ClosedBy)
		}
	})
}

// A hub charge for a customer whose earlier booking has closed settles
// exactly as today (the booking link is empty on the new charge).
func TestHubChargeAfterClosedBookingSettlesAsTodayWithPostgreSQL(t *testing.T) {
	h := newSettlementHarness(t)
	run := h.start(time.Hour)
	if run.session.RoamingBookingID != nil {
		t.Fatalf("hub session has booking %v", run.session.RoamingBookingID)
	}
	closed := h.openBooking(run.principal, "CHARGING", "")
	h.closeBooking(closed)
	h.complete(&run, 1000)
	requireSettled(t, h, run, decimal.RequireFromString("11.80"), decimal.RequireFromString("988.20"))
}
