package customerauth

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/halops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// applyFact runs one HAL fact through the real projection socket.
func (h *settlementHarness) applyFact(factType string, payload models.JSONB) {
	h.t.Helper()
	envelope := halops.FactEnvelope{FactID: uuid.New(), FactType: factType, SchemaVersion: 1, OccurredAt: time.Now().UTC(), Producer: "ocpp-hal-go-new"}
	if err := h.db.Transaction(func(tx *gorm.DB) error { return h.service.ApplyHALFactProjection(tx, envelope, payload) }); err != nil {
		h.t.Fatalf("apply %s: %v", factType, err)
	}
}

func (h *settlementHarness) meterFact(run settlementRun, sequence, meterWh int64, observed time.Time) {
	h.t.Helper()
	h.applyFact("transaction.meter", models.JSONB{"hal_transaction_id": run.session.HALTransactionID.String(), "meter_sequence": float64(sequence), "meter_value_wh": float64(meterWh), "meter_observed_at": observed.Format(time.RFC3339Nano)})
}

func (h *settlementHarness) socFact(run settlementRun, sequence int64, soc string, observed time.Time) {
	h.t.Helper()
	h.applyFact("transaction.soc", models.JSONB{"hal_transaction_id": run.session.HALTransactionID.String(), "soc_sequence": float64(sequence), "soc_percent": soc, "soc_observed_at": observed.Format(time.RFC3339Nano)})
}

// setLastFact moves the session's stuck-session clock for a test.
func (h *settlementHarness) setLastFact(run *settlementRun, at time.Time) {
	h.t.Helper()
	if err := h.db.Model(&models.ChargingSession{}).Where("id = ?", run.session.ID).Update("last_hal_fact_at", at).Error; err != nil {
		h.t.Fatalf("set last_hal_fact_at: %v", err)
	}
	h.reload(run)
}

// TestLastHALFactAtStampedWithPostgreSQL pins the stuck-session clock (ADR
// 0018 rule 21): an accepted start, meter or SoC fact stamps last_hal_fact_at
// on the CMS clock; a stale or replayed fact does not, and neither does a fact
// for a session that has already ended.
func TestLastHALFactAtStampedWithPostgreSQL(t *testing.T) {
	h := newSettlementHarness(t)
	before := time.Now().UTC().Add(-time.Second)
	run := h.start(time.Hour)
	if run.session.LastHALFactAt == nil || run.session.LastHALFactAt.Before(before) {
		t.Fatalf("last_hal_fact_at after start = %v, want stamped at materialization", run.session.LastHALFactAt)
	}
	old := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Microsecond)
	requireLast := func(want *time.Time, label string) {
		t.Helper()
		h.reload(&run)
		switch {
		case want == nil && (run.session.LastHALFactAt == nil || !run.session.LastHALFactAt.After(old)):
			t.Fatalf("%s: last_hal_fact_at=%v, want fresh stamp", label, run.session.LastHALFactAt)
		case want != nil && (run.session.LastHALFactAt == nil || !run.session.LastHALFactAt.Equal(*want)):
			t.Fatalf("%s: last_hal_fact_at=%v, want unchanged %v", label, run.session.LastHALFactAt, *want)
		}
	}

	h.setLastFact(&run, old)
	h.meterFact(run, 5, 600, time.Now().UTC())
	requireLast(nil, "accepted meter")

	h.setLastFact(&run, old)
	h.meterFact(run, 4, 700, time.Now().UTC()) // older sequence: ignored
	requireLast(&old, "stale meter sequence")
	h.meterFact(run, 5, 600, time.Now().UTC()) // replay: ignored
	requireLast(&old, "replayed meter")

	h.socFact(run, 1, "40", time.Now().UTC())
	requireLast(nil, "accepted SoC")
	h.setLastFact(&run, old)
	h.socFact(run, 1, "40", time.Now().UTC()) // replay: ignored
	requireLast(&old, "replayed SoC")

	h.complete(&run, 1000)
	ended := *run.session.LastHALFactAt
	h.socFact(run, 2, "80", time.Now().UTC()) // late SoC history after the end
	requireLast(&ended, "SoC after completion")
	h.meterFact(run, 9, 5000, time.Now().UTC()) // meter after the end: ignored
	requireLast(&ended, "meter after completion")
}

// setChargerConnection records HAL's connection fact for the harness charger.
func (h *settlementHarness) setChargerConnection(state string) {
	h.t.Helper()
	runtime := models.HALChargerRuntime{CMSChargerID: h.fixture.charger.ID, CPOID: h.fixture.cpo.ID, ConnectionState: state, ConnectionGeneration: 1, ConnectionSequence: time.Now().UnixNano(), ObservedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	if err := h.db.Save(&runtime).Error; err != nil {
		h.t.Fatalf("store charger connection: %v", err)
	}
}

// stuckPass runs one automatic-close pass. The limit is high because the
// test database is shared with other tests' sessions.
func (h *settlementHarness) stuckPass() {
	h.t.Helper()
	if err := h.service.CloseStuckSessions(h.ctx, 1000); err != nil {
		h.t.Fatalf("stuck-session pass: %v", err)
	}
}

func (h *settlementHarness) customerOpen(run settlementRun) bool {
	h.t.Helper()
	open, err := customerHasOpenCharging(h.db, run.principal.CPOID, run.principal.CustomerID)
	if err != nil {
		h.t.Fatalf("customer open charging: %v", err)
	}
	return open
}

func requireStillOpen(t *testing.T, h *settlementHarness, run *settlementRun, label string) {
	t.Helper()
	h.reload(run)
	if run.session.EndTime != nil || run.session.ClosedBy != nil || run.session.Status == constants.SessionStatusCompleted {
		t.Fatalf("%s: session closed (status=%s closed_by=%v end=%v), want still open", label, run.session.Status, run.session.ClosedBy, run.session.EndTime)
	}
	if debits, payments := h.money(*run); len(debits) != 0 || payments != 0 {
		t.Fatalf("%s: ledger=%d payments=%d, want none", label, len(debits), payments)
	}
}

func requireClosed(t *testing.T, h *settlementHarness, run *settlementRun, closedBy string, wantMeterStop int64, wantAmount decimal.Decimal) {
	t.Helper()
	h.reload(run)
	s := run.session
	if s.ClosedBy == nil || *s.ClosedBy != closedBy || s.ClosedAt == nil || s.CloseReason == nil {
		t.Fatalf("close record closed_by=%v closed_at=%v reason=%v, want %s", s.ClosedBy, s.ClosedAt, s.CloseReason, closedBy)
	}
	if s.MeterStopWh == nil || *s.MeterStopWh != wantMeterStop || s.EndTime == nil {
		t.Fatalf("meter_stop=%v end=%v, want %d", s.MeterStopWh, s.EndTime, wantMeterStop)
	}
	requireSettled(t, h, *run, wantAmount, decimal.RequireFromString("1000.00").Sub(wantAmount))
	if h.customerOpen(*run) {
		t.Fatalf("customer still has open charging after close")
	}
}

// TestStuckSessionAutoCloseWithPostgreSQL pins the automatic close (ADR 0018
// rule 21): only a session whose charger is OFFLINE by HAL's own fact and
// silent past the CPO timeout is closed, a stop is held by HAL first, and the
// session is billed on the last accepted meter value at that reading's time.
func TestStuckSessionAutoCloseWithPostgreSQL(t *testing.T) {
	t.Run("offline and silent past the timeout is closed and billed on the last meter", func(t *testing.T) {
		h := newSettlementHarness(t)
		run := h.start(time.Hour)
		observed := time.Now().UTC().Add(-40 * time.Minute).Truncate(time.Second)
		h.meterFact(run, 1, 1100, observed)
		h.setChargerConnection("OFFLINE")
		h.setLastFact(&run, time.Now().UTC().Add(-31*time.Minute))
		if !h.customerOpen(run) {
			t.Fatal("stuck session should hold the account before close")
		}
		h.stuckPass()
		requireClosed(t, h, &run, SessionClosedByAutoStuck, 1100, decimal.RequireFromString("11.80"))
		if !run.session.EndTime.Equal(observed) {
			t.Fatalf("end_time=%v, want the last meter time %v", run.session.EndTime, observed)
		}
		if run.session.CloseTimeoutMinutes == nil || *run.session.CloseTimeoutMinutes != 30 || *run.session.CloseReason != stuckSessionAutoCloseReason || run.session.ClosedByActorID != nil {
			t.Fatalf("close audit timeout=%v reason=%v actor=%v", run.session.CloseTimeoutMinutes, run.session.CloseReason, run.session.ClosedByActorID)
		}
		stops := h.hal.stopsFor(run.session.ID)
		if len(stops) != 1 || stops[0].RequestedStopInitiator != "CPO" || stops[0].RequestedStopReason != stuckSessionAutoCloseReason {
			t.Fatalf("HAL stops=%+v, want one CPO stop with the auto-close reason", stops)
		}
		var command models.HALCommandRecord
		if err := h.db.Where("charging_session_id = ? AND kind = ?", run.session.ID, "STOP").First(&command).Error; err != nil || command.State != "AMBIGUOUS" {
			t.Fatalf("stop command=%+v err=%v, want AMBIGUOUS record", command, err)
		}
		found := false
		for _, summary := range h.traceSummaries(run) {
			found = found || summary == "Session closed in CMS before the charger confirmed the end"
		}
		if !found {
			t.Fatalf("close trace missing: %v", h.traceSummaries(run))
		}
		// A second pass changes nothing and never debits twice.
		h.stuckPass()
		requireClosed(t, h, &run, SessionClosedByAutoStuck, 1100, decimal.RequireFromString("11.80"))
		if len(h.hal.stopsFor(run.session.ID)) != 1 {
			t.Fatal("second pass sent another stop")
		}
	})

	t.Run("no meter reading closes at the start with no energy", func(t *testing.T) {
		h := newSettlementHarness(t)
		run := h.start(time.Hour)
		h.setChargerConnection("OFFLINE")
		h.setLastFact(&run, time.Now().UTC().Add(-time.Hour))
		h.stuckPass()
		requireClosed(t, h, &run, SessionClosedByAutoStuck, 100, decimal.Zero)
		if !run.session.EndTime.Equal(run.session.StartTime) {
			t.Fatalf("end_time=%v, want start %v", run.session.EndTime, run.session.StartTime)
		}
	})

	t.Run("not closed while online, unknown, or within the timeout", func(t *testing.T) {
		h := newSettlementHarness(t)
		run := h.start(3 * time.Hour)
		for _, state := range []string{"ONLINE", "UNKNOWN"} {
			h.setChargerConnection(state)
			h.setLastFact(&run, time.Now().UTC().Add(-2*time.Hour))
			h.stuckPass()
			requireStillOpen(t, h, &run, state+" charger")
		}
		h.setChargerConnection("OFFLINE")
		h.setLastFact(&run, time.Now().UTC().Add(-29*time.Minute))
		h.stuckPass()
		requireStillOpen(t, h, &run, "silent 29 minutes")
		if len(h.hal.stopsFor(run.session.ID)) != 0 {
			t.Fatal("a stop was sent for a session that must stay open")
		}
		// No HAL connection fact at all is not "offline" either.
		if err := h.db.Delete(&models.HALChargerRuntime{}, "cms_charger_id = ?", h.fixture.charger.ID).Error; err != nil {
			t.Fatalf("delete charger runtime: %v", err)
		}
		h.setLastFact(&run, time.Now().UTC().Add(-2*time.Hour))
		h.stuckPass()
		requireStillOpen(t, h, &run, "no connection fact")
	})

	t.Run("the CPO timeout applies live to a running session", func(t *testing.T) {
		h := newSettlementHarness(t)
		run := h.start(2 * time.Hour)
		if err := h.db.Exec("INSERT INTO settings (cpo_id, stuck_session_timeout_minutes) VALUES (?, 60) ON CONFLICT (cpo_id) DO UPDATE SET stuck_session_timeout_minutes = 60", h.fixture.cpo.ID).Error; err != nil {
			t.Fatalf("set timeout 60: %v", err)
		}
		h.setChargerConnection("OFFLINE")
		h.setLastFact(&run, time.Now().UTC().Add(-45*time.Minute))
		h.stuckPass()
		requireStillOpen(t, h, &run, "45 minutes silent with a 60-minute timeout")
		if err := h.db.Exec("UPDATE settings SET stuck_session_timeout_minutes = 40 WHERE cpo_id = ?", h.fixture.cpo.ID).Error; err != nil {
			t.Fatalf("set timeout 40: %v", err)
		}
		h.stuckPass()
		requireClosed(t, h, &run, SessionClosedByAutoStuck, 100, decimal.Zero)
		if *run.session.CloseTimeoutMinutes != 40 {
			t.Fatalf("close_timeout_minutes=%d, want 40 (the value in force)", *run.session.CloseTimeoutMinutes)
		}
	})

	t.Run("HAL not answering keeps the session open until it answers", func(t *testing.T) {
		h := newSettlementHarness(t)
		run := h.start(time.Hour)
		h.setChargerConnection("OFFLINE")
		h.setLastFact(&run, time.Now().UTC().Add(-time.Hour))
		h.hal.set(func(f *fakeHALStops) { f.stopStatus = http.StatusServiceUnavailable })
		h.stuckPass()
		requireStillOpen(t, h, &run, "HAL refused the stop")
		if run.session.Status != constants.SessionStatusStopPending {
			t.Fatalf("status=%s, want STOP_PENDING after an unanswered stop", run.session.Status)
		}
		// HAL is back but cannot answer the exact lookup either.
		h.hal.set(func(f *fakeHALStops) { f.stopStatus, f.lookupStatus = 0, http.StatusServiceUnavailable })
		h.stuckPass()
		requireStillOpen(t, h, &run, "HAL lookup failing")
		// HAL answers: the lost stop is confirmed absent, a new one is sent,
		// and the session closes.
		h.hal.set(func(f *fakeHALStops) { f.lookupStatus = 0 })
		h.stuckPass()
		requireClosed(t, h, &run, SessionClosedByAutoStuck, 100, decimal.Zero)
		if stops := h.hal.stopsFor(run.session.ID); len(stops) != 1 {
			t.Fatalf("HAL stored stops=%d, want 1 after recovery", len(stops))
		}
	})

	t.Run("an existing customer stop is looked up, not sent again", func(t *testing.T) {
		h := newSettlementHarness(t)
		run := h.start(time.Hour)
		if err := h.service.StopCharging(h.ctx, run.principal, run.session.ID, ChargingStopRequest{Reason: "user_requested"}, uuid.NewString()); err != nil {
			t.Fatalf("customer stop: %v", err)
		}
		h.setChargerConnection("OFFLINE")
		h.setLastFact(&run, time.Now().UTC().Add(-time.Hour))
		h.stuckPass()
		requireClosed(t, h, &run, SessionClosedByAutoStuck, 100, decimal.Zero)
		stops := h.hal.stopsFor(run.session.ID)
		if len(stops) != 1 || stops[0].RequestedStopInitiator != "CUSTOMER" {
			t.Fatalf("HAL stops=%+v, want only the customer's stop", stops)
		}
	})

	t.Run("a fact arriving before the lock keeps the session open", func(t *testing.T) {
		h := newSettlementHarness(t)
		run := h.start(time.Hour)
		h.setChargerConnection("OFFLINE")
		h.setLastFact(&run, time.Now().UTC().Add(-time.Hour))
		var session models.ChargingSession
		if err := h.db.First(&session, "id = ?", run.session.ID).Error; err != nil {
			t.Fatalf("load session: %v", err)
		}
		// The charger's meter fact lands between candidate selection and the
		// close: the re-check under the row lock must refuse.
		h.meterFact(run, 1, 900, time.Now().UTC())
		err := h.service.closeChargingSession(h.ctx, session.ID, sessionCloseRequest{closedBy: SessionClosedByAutoStuck, reason: stuckSessionAutoCloseReason, stopInitiator: "CPO", eligible: stuckSessionStillSilentAndOffline})
		if !errors.Is(err, errSessionCloseNotEligible) {
			t.Fatalf("close after fresh fact err=%v, want not eligible", err)
		}
		requireStillOpen(t, h, &run, "fresh fact")
	})

	t.Run("a timeout raised before the lock keeps the session open", func(t *testing.T) {
		h := newSettlementHarness(t)
		run := h.start(time.Hour)
		h.setChargerConnection("OFFLINE")
		h.setLastFact(&run, time.Now().UTC().Add(-45*time.Minute))
		if err := h.db.Exec("INSERT INTO settings (cpo_id, stuck_session_timeout_minutes) VALUES (?, 60) ON CONFLICT (cpo_id) DO UPDATE SET stuck_session_timeout_minutes = 60", h.fixture.cpo.ID).Error; err != nil {
			t.Fatalf("set timeout 60: %v", err)
		}
		err := h.service.closeChargingSession(h.ctx, run.session.ID, sessionCloseRequest{closedBy: SessionClosedByAutoStuck, reason: stuckSessionAutoCloseReason, stopInitiator: "CPO", eligible: stuckSessionStillSilentAndOffline})
		if !errors.Is(err, errSessionCloseNotEligible) {
			t.Fatalf("close after timeout raised err=%v, want not eligible", err)
		}
		requireStillOpen(t, h, &run, "timeout raised")
	})

	t.Run("an impossible last reading closes on the last believable one", func(t *testing.T) {
		h := newSettlementHarness(t)
		h.setChargerMaxPowerKW(60)
		run := h.start(time.Hour)
		start := run.evidence.ActualStartedAt
		h.meterFact(run, 1, 100+7000, start.Add(9*time.Minute))
		h.meterFact(run, 2, 100+5_000_000, start.Add(10*time.Minute))
		h.setChargerConnection("OFFLINE")
		h.setLastFact(&run, time.Now().UTC().Add(-40*time.Minute))
		h.stuckPass()
		h.reload(&run)
		if run.session.ClosedBy == nil || *run.session.ClosedBy != SessionClosedByAutoStuck {
			t.Fatalf("closed_by=%v, want AUTO_STUCK", run.session.ClosedBy)
		}
		requireLimited(t, h, run, 7000, 5_000_000, "82.60")
		// The same impossible reading as the charger's late end takes nothing.
		h.complete(&run, 5_000_000)
		if run.session.LateStatus == nil || *run.session.LateStatus != lateStatusReconciliationRequired || len(h.lateDebits(run)) != 0 {
			t.Fatalf("late status=%v debits=%d, want nothing taken", run.session.LateStatus, len(h.lateDebits(run)))
		}
		requireLimited(t, h, run, 7000, 5_000_000, "82.60")
	})

	t.Run("after a safe bill an impossible late reading is refused even within the hold", func(t *testing.T) {
		h := newSettlementHarness(t)
		h.setChargerMaxPowerKW(7)
		run := h.start(time.Hour)
		start := run.evidence.ActualStartedAt
		h.meterFact(run, 1, 100+1000, start.Add(10*time.Minute))
		h.meterFact(run, 2, 100+5_000_000, start.Add(11*time.Minute))
		h.setChargerConnection("OFFLINE")
		h.setLastFact(&run, time.Now().UTC().Add(-40*time.Minute))
		h.stuckPass()
		h.complete(&run, 40_000) // 472.00, within the hold, but 7 kW gives 7.7 kWh in the hour
		if run.session.LateStatus == nil || *run.session.LateStatus != lateStatusReconciliationRequired || len(h.lateDebits(run)) != 0 {
			t.Fatalf("late status=%v debits=%d, want nothing taken", run.session.LateStatus, len(h.lateDebits(run)))
		}
	})

	t.Run("the HAL reconciliation pass runs the close", func(t *testing.T) {
		h := newSettlementHarness(t)
		run := h.start(time.Hour)
		h.setChargerConnection("OFFLINE")
		h.setLastFact(&run, time.Now().UTC().Add(-time.Hour))
		if err := h.service.hal.ReconcilePending(h.ctx, 1000); err != nil {
			t.Fatalf("reconcile pending: %v", err)
		}
		requireClosed(t, h, &run, SessionClosedByAutoStuck, 100, decimal.Zero)
	})

}

// closeAt drives a session to an automatic close with `closedWh` energy and
// returns the closed bill.
func (h *settlementHarness) closeAt(run *settlementRun, closedWh int64) decimal.Decimal {
	h.t.Helper()
	if closedWh > 0 {
		h.meterFact(*run, 1, run.session.MeterStartWh+closedWh, time.Now().UTC().Add(-50*time.Minute))
	}
	h.setChargerConnection("OFFLINE")
	h.setLastFact(run, time.Now().UTC().Add(-time.Hour))
	h.stuckPass()
	h.reload(run)
	if run.session.ClosedBy == nil {
		h.t.Fatalf("session was not closed")
	}
	return run.session.TotalAmount
}

// halHoldsCompletion makes the test HAL answer the exact transaction read
// with a completion of `consumedWh` energy.
func (h *settlementHarness) halHoldsCompletion(run settlementRun, consumedWh int64) {
	h.t.Helper()
	completed := time.Now().UTC().Truncate(time.Second)
	h.hal.set(func(f *fakeHALStops) {
		f.transactions[*run.session.HALTransactionID] = map[string]any{
			"hal_transaction_id": run.evidence.HALTransactionID, "cms_start_intent_id": run.evidence.CMSStartIntentID, "cms_command_id": run.evidence.CMSCommandID,
			"cpo_id": run.evidence.CPOID, "cms_charger_id": run.evidence.CMSChargerID, "cms_connector_id": run.evidence.CMSConnectorID,
			"charger_ocpp_identity": run.evidence.ChargerOCPPIdentity, "ocpp_connector_number": run.evidence.OCPPConnectorNumber, "ocpp_transaction_id": run.evidence.OCPPTransactionID,
			"actual_started_at": run.evidence.ActualStartedAt, "meter_start_wh": run.evidence.MeterStartWh, "stop_state": "COMPLETED",
			"completed_at": completed, "meter_stop_wh": run.evidence.MeterStartWh + consumedWh, "requested_stop_initiator": "CPO", "requested_stop_reason": stuckSessionAutoCloseReason, "ocpp_stop_reason": "Remote",
		}
	})
}

func (h *settlementHarness) lateDebits(run settlementRun) []models.WalletTransaction {
	h.t.Helper()
	var rows []models.WalletTransaction
	if err := h.db.Where("session_id = ? AND idempotency_key = ?", run.session.ID, "charging-late-completion-"+run.session.ID.String()).Find(&rows).Error; err != nil {
		h.t.Fatalf("load late debits: %v", err)
	}
	return rows
}

func requireLate(t *testing.T, run settlementRun, status string, meterStop int64, amount string) {
	t.Helper()
	s := run.session
	if s.LateStatus == nil || *s.LateStatus != status || s.LateMeterStopWh == nil || *s.LateMeterStopWh != meterStop || s.LateAmount == nil || !s.LateAmount.Equal(decimal.RequireFromString(amount)) || s.LateCompletedAt == nil {
		t.Fatalf("late status=%v meter=%v amount=%v completed=%v, want %s %d %s", s.LateStatus, s.LateMeterStopWh, s.LateAmount, s.LateCompletedAt, status, meterStop, amount)
	}
}

// TestLateCompletionAfterCMSCloseWithPostgreSQL pins rule 22: the closed bill
// stays; extra energy reported by the returning charger is debited once in
// its own ledger row (wallet may go negative); same or lower meter debits
// nothing; implausible extra waits for reconciliation; the poll finds a
// completion HAL holds for up to 7 days after the close.
func TestLateCompletionAfterCMSCloseWithPostgreSQL(t *testing.T) {
	t.Run("extra energy is debited once and the closed bill stays", func(t *testing.T) {
		h := newSettlementHarness(t)
		run := h.start(time.Hour)
		closed := h.closeAt(&run, 500)
		if !closed.Equal(decimal.RequireFromString("5.90")) {
			t.Fatalf("closed bill=%s, want 5.90", closed)
		}
		run.evidence.OCPPStopReason = "Remote"
		h.complete(&run, 1000)
		requireLate(t, run, lateStatusBilled, 1100, "5.90")
		if !run.session.TotalAmount.Equal(closed) || *run.session.MeterStopWh != 600 || run.session.Status != constants.SessionStatusCompleted {
			t.Fatalf("closed bill changed: total=%s meter_stop=%d status=%s", run.session.TotalAmount, *run.session.MeterStopWh, run.session.Status)
		}
		if run.session.OCPPStopReason == nil || *run.session.OCPPStopReason != "Remote" {
			t.Fatalf("ocpp_stop_reason=%v, want the charger's provenance", run.session.OCPPStopReason)
		}
		late := h.lateDebits(run)
		if len(late) != 1 || !late[0].Amount.Equal(decimal.RequireFromString("5.90")) || late[0].TransactionType != constants.WalletTransactionTypeDebit || late[0].Status != constants.FinancialStatusCompleted {
			t.Fatalf("late debits=%+v, want one 5.90 DEBIT", late)
		}
		if balance := h.wallet(run).Balance; !balance.Equal(decimal.RequireFromString("988.20")) {
			t.Fatalf("wallet=%s, want 988.20 (1000 - 5.90 - 5.90)", balance)
		}
		if _, payments := h.money(run); payments != 1 {
			t.Fatalf("payments=%d, want the single settlement payment", payments)
		}
		// The same completion again (fact replay or reconciliation) changes nothing.
		h.complete(&run, 1000)
		h.complete(&run, 2000)
		requireLate(t, run, lateStatusBilled, 1100, "5.90")
		if len(h.lateDebits(run)) != 1 || !h.wallet(run).Balance.Equal(decimal.RequireFromString("988.20")) {
			t.Fatal("a repeated completion debited again")
		}
		found := false
		for _, summary := range h.traceSummaries(run) {
			found = found || summary == "Extra energy after a CMS close was debited"
		}
		if !found {
			t.Fatalf("late trace missing: %v", h.traceSummaries(run))
		}
	})

	t.Run("same meter confirms with nothing billed", func(t *testing.T) {
		h := newSettlementHarness(t)
		run := h.start(time.Hour)
		h.closeAt(&run, 500)
		h.complete(&run, 500)
		requireLate(t, run, lateStatusConfirmedNoExtra, 600, "0")
		if len(h.lateDebits(run)) != 0 {
			t.Fatal("no-extra completion debited")
		}
	})

	t.Run("lower meter is recorded and never refunded", func(t *testing.T) {
		h := newSettlementHarness(t)
		run := h.start(time.Hour)
		h.closeAt(&run, 500)
		h.complete(&run, 300)
		requireLate(t, run, lateStatusLowerMeter, 400, "0")
		if len(h.lateDebits(run)) != 0 || !h.wallet(run).Balance.Equal(decimal.RequireFromString("994.10")) {
			t.Fatalf("lower meter changed money: late=%d wallet=%s", len(h.lateDebits(run)), h.wallet(run).Balance)
		}
	})

	t.Run("extra past the hold may take the wallet negative", func(t *testing.T) {
		h := newSettlementHarness(t)
		h.setChargerMaxPowerKW(60)
		run := h.startWithBalance(time.Hour, "100.00")
		h.closeAt(&run, 0)
		consumed := whForAmount(decimal.RequireFromString("150.00"))
		h.complete(&run, consumed)
		h.reload(&run)
		if run.session.LateStatus == nil || *run.session.LateStatus != lateStatusBilled {
			t.Fatalf("late status=%v, want BILLED", run.session.LateStatus)
		}
		if balance := h.wallet(run).Balance; !balance.IsNegative() || !balance.Equal(decimal.RequireFromString("100.00").Sub(*run.session.LateAmount)) {
			t.Fatalf("wallet=%s late=%s, want 100 minus the late amount, below zero", balance, run.session.LateAmount)
		}
	})

	t.Run("implausible extra past the hold is not debited", func(t *testing.T) {
		h := newSettlementHarness(t)
		run := h.start(time.Hour)
		h.closeAt(&run, 500)
		h.setChargerMaxPowerKW(1)
		h.complete(&run, whForAmount(run.hold.Amount))
		h.reload(&run)
		if run.session.LateStatus == nil || *run.session.LateStatus != lateStatusReconciliationRequired || run.session.LateAmount == nil || !run.session.LateAmount.IsPositive() {
			t.Fatalf("late status=%v amount=%v, want RECONCILIATION_REQUIRED with the extra recorded", run.session.LateStatus, run.session.LateAmount)
		}
		if len(h.lateDebits(run)) != 0 {
			t.Fatal("implausible extra was debited")
		}
	})

	t.Run("the reconciliation poll finds a completion HAL holds", func(t *testing.T) {
		h := newSettlementHarness(t)
		run := h.start(time.Hour)
		h.closeAt(&run, 500)
		h.halHoldsCompletion(run, 1000)
		// The cursor visits every eligible session within a few passes.
		for pass := 0; pass < 50 && run.session.LateStatus == nil; pass++ {
			if err := h.service.hal.ReconcilePending(h.ctx, 1000); err != nil {
				t.Fatalf("reconcile pending: %v", err)
			}
			h.reload(&run)
		}
		requireLate(t, run, lateStatusBilled, 1100, "5.90")
	})

	t.Run("a close older than 7 days is no longer polled", func(t *testing.T) {
		h := newSettlementHarness(t)
		run := h.start(time.Hour)
		h.closeAt(&run, 500)
		if err := h.db.Model(&models.ChargingSession{}).Where("id = ?", run.session.ID).Update("closed_at", time.Now().UTC().Add(-8*24*time.Hour)).Error; err != nil {
			t.Fatalf("age close: %v", err)
		}
		h.halHoldsCompletion(run, 1000)
		for pass := 0; pass < 5; pass++ {
			if err := h.service.hal.ReconcilePending(h.ctx, 1000); err != nil {
				t.Fatalf("reconcile pending: %v", err)
			}
		}
		h.reload(&run)
		if run.session.LateStatus != nil {
			t.Fatalf("old close was polled: late_status=%v", run.session.LateStatus)
		}
	})
}

// TestManualSessionCloseWithPostgreSQL pins the customer and CPO staff closes
// (ADR 0018 rule 21, plan Q6 to Q8).
func TestManualSessionCloseWithPostgreSQL(t *testing.T) {
	t.Run("customer close needs 10 minutes of charger silence", func(t *testing.T) {
		h := newSettlementHarness(t)
		run := h.start(time.Hour)
		h.setChargerConnection("ONLINE")
		h.setLastFact(&run, time.Now().UTC().Add(-9*time.Minute))
		_, err := h.service.CloseChargingSession(h.ctx, run.principal, run.session.ID)
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusConflict || apiErr.Code != "session_not_closable" {
			t.Fatalf("early customer close err=%v, want 409 session_not_closable", err)
		}
		requireStillOpen(t, h, &run, "early customer close")
		if len(h.hal.stopsFor(run.session.ID)) != 0 {
			t.Fatal("early customer close sent a stop")
		}

		h.setLastFact(&run, time.Now().UTC().Add(-11*time.Minute))
		view, err := h.service.CloseChargingSession(h.ctx, run.principal, run.session.ID)
		if err != nil {
			t.Fatalf("customer close: %v", err)
		}
		requireClosed(t, h, &run, SessionClosedByCustomer, 100, decimal.Zero)
		if run.session.ClosedByActorID == nil || *run.session.ClosedByActorID != run.principal.CustomerID || *run.session.CloseReason != customerCloseReason || run.session.CloseTimeoutMinutes != nil {
			t.Fatalf("customer close audit actor=%v reason=%v timeout=%v", run.session.ClosedByActorID, run.session.CloseReason, run.session.CloseTimeoutMinutes)
		}
		if view.Close == nil || view.Close.ClosedBy != SessionClosedByCustomer || view.SettlementStatus != "SETTLED" {
			t.Fatalf("returned view close=%+v settlement=%s", view.Close, view.SettlementStatus)
		}
		stops := h.hal.stopsFor(run.session.ID)
		if len(stops) != 1 || stops[0].RequestedStopInitiator != "CUSTOMER" || stops[0].RequestedStopReason != customerCloseReason {
			t.Fatalf("HAL stops=%+v, want one CUSTOMER customer_close stop", stops)
		}
		// Closing again returns the ended session unchanged.
		again, err := h.service.CloseChargingSession(h.ctx, run.principal, run.session.ID)
		if err != nil || again.Close == nil || len(h.hal.stopsFor(run.session.ID)) != 1 {
			t.Fatalf("repeat customer close view=%+v err=%v", again.Close, err)
		}
		// The history list shows the close too.
		history, err := h.service.ListCustomerChargingSessions(h.ctx, run.principal, ChargingSessionHistoryQuery{Limit: 10})
		if err != nil || len(history.Sessions) == 0 || history.Sessions[0].Close == nil || history.Sessions[0].Close.ClosedBy != SessionClosedByCustomer {
			t.Fatalf("history=%+v err=%v, want the close on the session", history.Sessions, err)
		}
	})

	t.Run("customer close of another customer's session is not found", func(t *testing.T) {
		h := newSettlementHarness(t)
		run := h.start(time.Hour)
		other := h.start(time.Hour)
		h.setLastFact(&run, time.Now().UTC().Add(-time.Hour))
		_, err := h.service.CloseChargingSession(h.ctx, other.principal, run.session.ID)
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusNotFound {
			t.Fatalf("foreign close err=%v, want 404", err)
		}
		requireStillOpen(t, h, &run, "foreign close")
	})

	t.Run("customer close while HAL does not answer is unavailable", func(t *testing.T) {
		h := newSettlementHarness(t)
		run := h.start(time.Hour)
		h.setLastFact(&run, time.Now().UTC().Add(-time.Hour))
		h.hal.set(func(f *fakeHALStops) { f.stopStatus = http.StatusServiceUnavailable })
		_, err := h.service.CloseChargingSession(h.ctx, run.principal, run.session.ID)
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusServiceUnavailable || apiErr.Code != "hal_unavailable" {
			t.Fatalf("close with HAL down err=%v, want 503 hal_unavailable", err)
		}
		requireStillOpen(t, h, &run, "HAL down")
	})

	t.Run("CPO staff close needs a reason and the CPO's own session", func(t *testing.T) {
		h := newSettlementHarness(t)
		run := h.start(time.Hour)
		staff := h.staff(uuid.New())
		var reasonErr *CPOSessionCloseReasonError
		for _, bad := range []string{"", "   ", strings.Repeat("x", 201)} {
			if _, err := h.service.CloseChargingSessionByCPO(h.ctx, h.fixture.cpo.ID, staff, run.session.ID, bad); !errors.As(err, &reasonErr) {
				t.Fatalf("reason %q err=%v, want reason error", bad, err)
			}
		}
		if _, err := h.service.CloseChargingSessionByCPO(h.ctx, uuid.New(), staff, run.session.ID, "charger burnt"); !errors.Is(err, ErrCPOSessionCloseNotFound) {
			t.Fatalf("other CPO err=%v, want not found", err)
		}
		requireStillOpen(t, h, &run, "refused staff closes")
	})

	t.Run("CPO staff close works on a live session and records the staff member", func(t *testing.T) {
		h := newSettlementHarness(t)
		run := h.start(time.Hour)
		h.setChargerConnection("ONLINE")
		h.meterFact(run, 1, 600, time.Now().UTC().Add(-time.Minute))
		staff := h.staff(uuid.New())
		result, err := h.service.CloseChargingSessionByCPO(h.ctx, h.fixture.cpo.ID, staff, run.session.ID, "  Customer drove off; charger cable cut  ")
		if err != nil {
			t.Fatalf("staff close: %v", err)
		}
		requireClosed(t, h, &run, SessionClosedByCPOStaff, 600, decimal.RequireFromString("5.90"))
		if *run.session.ClosedByActorID != staff || *run.session.CloseReason != "Customer drove off; charger cable cut" {
			t.Fatalf("staff audit actor=%v reason=%q", run.session.ClosedByActorID, *run.session.CloseReason)
		}
		h.wantStaffAudit(run.session.ID, staff, AuditSessionClosedByStaff)
		if result.ClosedBy != SessionClosedByCPOStaff || result.SettlementStatus != "SETTLED" || result.TotalAmount != "5.90" || result.MeterStopWh != 600 {
			t.Fatalf("staff close result=%+v", result)
		}
		stops := h.hal.stopsFor(run.session.ID)
		if len(stops) != 1 || stops[0].RequestedStopInitiator != "CPO" || stops[0].RequestedStopReason != cpoStaffCloseHALReason {
			t.Fatalf("HAL stops=%+v, want one CPO cpo_staff_close stop (staff text stays in CMS)", stops)
		}
		// A settled session is returned as it is.
		again, err := h.service.CloseChargingSessionByCPO(h.ctx, h.fixture.cpo.ID, h.staff(uuid.New()), run.session.ID, "again")
		if err != nil || again.ClosedAt != result.ClosedAt || len(h.hal.stopsFor(run.session.ID)) != 1 {
			t.Fatalf("repeat staff close=%+v err=%v", again, err)
		}
	})

	t.Run("CPO staff close with HAL not answering is remembered", func(t *testing.T) {
		h := newSettlementHarness(t)
		run := h.start(time.Hour)
		h.hal.set(func(f *fakeHALStops) { f.stopStatus = http.StatusServiceUnavailable })
		if _, err := h.service.CloseChargingSessionByCPO(h.ctx, h.fixture.cpo.ID, h.staff(uuid.New()), run.session.ID, "stuck"); !errors.Is(err, ErrCPOSessionCloseHALUnavailable) {
			t.Fatalf("staff close with HAL down err=%v, want HAL unavailable", err)
		}
		requireStillOpen(t, h, &run, "staff close with HAL down")
		if run.session.CloseRequestedAt == nil || *run.session.CloseRequestReason != "stuck" || run.session.CloseRequestDroppedAt != nil {
			t.Fatalf("remembered close at=%v reason=%v", run.session.CloseRequestedAt, run.session.CloseRequestReason)
		}
	})

	t.Run("CPO staff bills an ended session that was waiting for its bill", func(t *testing.T) {
		h := newSettlementHarness(t)
		h.setChargerMaxPowerKW(60)
		run := h.start(10 * time.Minute)
		if err := h.db.Exec(`UPDATE charging_sessions SET status = 'RECONCILIATION_REQUIRED', settlement_status = 'RECONCILIATION_REQUIRED', meter_stop_wh = 5000100, total_kwh = 5000, total_amount = 59000, end_time = ? WHERE id = ?`,
			run.evidence.ActualCompletedAt, run.session.ID).Error; err != nil {
			t.Fatal(err)
		}
		staff := h.staff(uuid.New())
		result, err := h.service.CloseChargingSessionByCPO(h.ctx, h.fixture.cpo.ID, staff, run.session.ID, "meter glitch")
		if err != nil {
			t.Fatalf("staff resolve: %v", err)
		}
		h.reload(&run)
		// Not the whole hold and not 5,000 kWh: what the charger could give.
		requireLimited(t, h, run, 11000, 5_000_000, "129.80")
		if run.session.ClosedBy == nil || *run.session.ClosedBy != SessionClosedByCPOStaff || *run.session.ClosedByActorID != staff || result.TotalAmount != "129.80" || result.TotalKWh != "11.000" || result.SettlementStatus != "SETTLED" {
			t.Fatalf("resolve record closed_by=%v actor=%v result=%+v", run.session.ClosedBy, run.session.ClosedByActorID, result)
		}
		if len(h.hal.stopsFor(run.session.ID)) != 0 {
			t.Fatal("resolving an ended session sent a stop")
		}
		// The charger's own end is already in hand: confirmed, so the 7-day
		// completion poll leaves it alone.
		requireLate(t, run, lateStatusConfirmedNoExtra, *run.session.MeterStopWh, "0")
	})

	t.Run("CPO staff billing a CMS-closed session keeps its close record and late completion", func(t *testing.T) {
		h := newSettlementHarness(t)
		run := h.start(time.Hour)
		closedAt := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
		if err := h.db.Exec(`UPDATE charging_sessions SET status = 'RECONCILIATION_REQUIRED', settlement_status = 'RECONCILIATION_REQUIRED', meter_stop_wh = 1100, total_kwh = 1, total_amount = 11.80,
                end_time = ?, closed_by = 'AUTO_STUCK', closed_at = ?, close_reason = 'stuck_session_auto_close' WHERE id = ?`, run.evidence.ActualCompletedAt, closedAt, run.session.ID).Error; err != nil {
			t.Fatal(err)
		}
		if _, err := h.service.CloseChargingSessionByCPO(h.ctx, h.fixture.cpo.ID, h.staff(uuid.New()), run.session.ID, "bill it"); err != nil {
			t.Fatalf("staff resolve: %v", err)
		}
		h.reload(&run)
		requireSettled(t, h, run, decimal.RequireFromString("11.80"), decimal.RequireFromString("988.20"))
		if *run.session.ClosedBy != SessionClosedByAutoStuck || !run.session.ClosedAt.Equal(closedAt) || run.session.LateStatus != nil {
			t.Fatalf("close record closed_by=%s at=%s late=%v, want the original close and no late status", *run.session.ClosedBy, run.session.ClosedAt, run.session.LateStatus)
		}
		h.complete(&run, 2000)
		if run.session.LateStatus == nil || *run.session.LateStatus != lateStatusBilled || len(h.lateDebits(run)) != 1 {
			t.Fatalf("late status=%v debits=%d, want BILLED once", run.session.LateStatus, len(h.lateDebits(run)))
		}
	})
}
