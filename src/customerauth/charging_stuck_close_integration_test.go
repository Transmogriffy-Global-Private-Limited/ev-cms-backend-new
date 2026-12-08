package customerauth

import (
	"errors"
	"net/http"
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

	t.Run("a closed session awaiting reconciliation is not re-settled by a late completion", func(t *testing.T) {
		h := newSettlementHarness(t)
		run := h.start(time.Hour)
		// Energy above the hold that a 1 kW charger cannot deliver in an hour.
		consumed := whForAmount(run.hold.Amount)
		h.setChargerMaxPowerKW(1)
		h.meterFact(run, 1, 100+consumed, time.Now().UTC().Add(-50*time.Minute))
		h.setChargerConnection("OFFLINE")
		h.setLastFact(&run, time.Now().UTC().Add(-time.Hour))
		h.stuckPass()
		h.reload(&run)
		if run.session.ClosedBy == nil || run.session.EndTime == nil || run.session.Status != constants.SessionStatusReconciliationRequired {
			t.Fatalf("implausible close status=%s closed_by=%v end=%v, want closed RECONCILIATION_REQUIRED", run.session.Status, run.session.ClosedBy, run.session.EndTime)
		}
		h.setChargerMaxPowerKW(0)
		h.complete(&run, consumed+1000)
		if run.session.Status != constants.SessionStatusReconciliationRequired || *run.session.MeterStopWh != 100+consumed {
			t.Fatalf("after late completion status=%s meter_stop=%d, want unchanged reconciliation", run.session.Status, *run.session.MeterStopWh)
		}
		if debits, payments := h.money(run); len(debits) != 0 || payments != 0 {
			t.Fatalf("late completion debited a closed reconciliation session: ledger=%d payments=%d", len(debits), payments)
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

	t.Run("a late completion after the close does not settle again", func(t *testing.T) {
		h := newSettlementHarness(t)
		run := h.start(time.Hour)
		h.meterFact(run, 1, 600, time.Now().UTC().Add(-50*time.Minute))
		h.setChargerConnection("OFFLINE")
		h.setLastFact(&run, time.Now().UTC().Add(-time.Hour))
		h.stuckPass()
		amount := decimal.RequireFromString("5.90")
		requireClosed(t, h, &run, SessionClosedByAutoStuck, 600, amount)
		run.evidence.OCPPStopReason = "Remote"
		h.complete(&run, 500)
		requireClosed(t, h, &run, SessionClosedByAutoStuck, 600, amount)
		if run.session.OCPPStopReason == nil || *run.session.OCPPStopReason != "Remote" {
			t.Fatalf("ocpp_stop_reason=%v, want the charger's provenance merged", run.session.OCPPStopReason)
		}
	})
}
