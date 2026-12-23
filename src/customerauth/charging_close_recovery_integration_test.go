package customerauth

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// connection records HAL's connection fact for the harness charger as seen
// at a given time.
func (h *settlementHarness) connection(state string, at time.Time) {
	h.t.Helper()
	h.setChargerConnection(state)
	if err := h.db.Model(&models.HALChargerRuntime{}).Where("cms_charger_id = ?", h.fixture.charger.ID).Update("observed_at", at).Error; err != nil {
		h.t.Fatal(err)
	}
}

// connectorStatuses replays a connector's status changes, oldest first.
func (h *settlementHarness) connectorStatuses(run settlementRun, changes ...connectorChange) {
	h.t.Helper()
	for index, change := range changes {
		var row models.HALConnectorRuntime
		if err := h.db.First(&row, "cms_connector_id = ?", run.session.ConnectorID).Error; err != nil {
			h.t.Fatal(err)
		}
		sequence := row.ConnectorStatusSequence + 1
		if err := h.db.Model(&row).Updates(map[string]any{"ocpp_connector_status": change.status, "connector_status_sequence": sequence, "observed_at": change.at}).Error; err != nil {
			h.t.Fatal(err)
		}
		if err := h.db.Create(&models.ConnectorStatusHistory{CPOID: row.CPOID, ChargerID: row.CMSChargerID, ConnectorID: row.CMSConnectorID, OCPPConnectorStatus: change.status, StatusSequence: sequence, ObservedAt: change.at, RecordedAt: change.at}).Error; err != nil {
			h.t.Fatalf("status %d: %v", index, err)
		}
	}
}

type connectorChange struct {
	status string
	at     time.Time
}

// startAlone is start for a session HAL may be asked about later: afterwards it is
// hidden from the recovery passes of other tests on the shared database.
func (h *settlementHarness) startAlone(duration time.Duration) settlementRun {
	h.t.Helper()
	run := h.start(duration)
	database := h.db
	h.t.Cleanup(func() {
		_ = database.Exec(`UPDATE charging_sessions SET hal_transaction_id = NULL WHERE id = ? AND late_status IS NULL`, run.session.ID).Error
	})
	return run
}

func minutesAgo(minutes int) time.Time {
	return time.Now().UTC().Add(-time.Duration(minutes) * time.Minute).Truncate(time.Microsecond)
}

// A charger that never comes back after our link restarted stays UNKNOWN; its
// session closes once that has lasted the CPO's stuck-session timeout.
func TestChargerLostInRestartIsClosedWithPostgreSQL(t *testing.T) {
	h := newSettlementHarness(t)
	run := h.startAlone(3 * time.Hour)
	h.meterFact(run, 1, 1100, minutesAgo(125))
	h.setLastFact(&run, minutesAgo(120))
	h.connection("UNKNOWN", minutesAgo(29))
	h.stuckPass()
	requireStillOpen(t, h, &run, "charger may still come back")
	h.connection("UNKNOWN", minutesAgo(31))
	h.stuckPass()
	requireClosed(t, h, &run, SessionClosedByAutoStuck, 1100, decimal.RequireFromString("11.80"))

	// A charger that did come back is left alone.
	back := h.startAlone(3 * time.Hour)
	h.connectorStatuses(back, connectorChange{"Charging", minutesAgo(170)})
	h.setLastFact(&back, minutesAgo(120))
	h.connection("ONLINE", minutesAgo(31))
	h.stuckPass()
	requireStillOpen(t, h, &back, "charger came back")
}

// An online charger whose end message never counted: the session closes when
// its connector has shown no charge for the stuck-session timeout.
func TestSessionWithFreeConnectorIsClosedWithPostgreSQL(t *testing.T) {
	setup := func(t *testing.T, silent int, changes ...connectorChange) (*settlementHarness, settlementRun) {
		h := newSettlementHarness(t)
		run := h.startAlone(3 * time.Hour)
		h.connection("ONLINE", minutesAgo(200))
		h.meterFact(run, 1, 1100, minutesAgo(silent))
		h.setLastFact(&run, minutesAgo(silent))
		h.connectorStatuses(run, changes...)
		return h, run
	}
	charging := connectorChange{"Charging", minutesAgo(175)}

	t.Run("closed on the last meter, later free changes don't restart the clock", func(t *testing.T) {
		h, run := setup(t, 45, charging, connectorChange{"Finishing", minutesAgo(44)}, connectorChange{"Available", minutesAgo(20)}, connectorChange{"Preparing", minutesAgo(2)})
		h.stuckPass()
		requireClosed(t, h, &run, SessionClosedByAutoStuck, 1100, decimal.RequireFromString("11.80"))
		if *run.session.CloseReason != connectorFreeCloseReason || run.session.CloseTimeoutMinutes == nil || *run.session.CloseTimeoutMinutes != 30 || len(h.hal.stopsFor(run.session.ID)) != 1 {
			t.Fatalf("reason=%s timeout=%v stops=%d", *run.session.CloseReason, run.session.CloseTimeoutMinutes, len(h.hal.stopsFor(run.session.ID)))
		}
	})
	for name, c := range map[string]struct {
		silent  int
		changes []connectorChange
	}{
		"still charging":                {120, []connectorChange{charging}},
		"paused by the car":             {120, []connectorChange{charging, {"SuspendedEV", minutesAgo(110)}}},
		"paused by the charger":         {120, []connectorChange{charging, {"SuspendedEVSE", minutesAgo(110)}}},
		"free for less than 30 min":     {120, []connectorChange{charging, {"Finishing", minutesAgo(28)}}},
		"heard from in the last 30 min": {28, []connectorChange{charging, {"Finishing", minutesAgo(44)}}},
	} {
		t.Run(name+" stays open", func(t *testing.T) {
			h, run := setup(t, c.silent, c.changes...)
			h.stuckPass()
			requireStillOpen(t, h, &run, name)
		})
	}
	t.Run("unknown connector status stays open", func(t *testing.T) {
		h, run := setup(t, 120, charging)
		if err := h.db.Exec(`DELETE FROM hal_connector_runtime WHERE cms_connector_id = ?`, run.session.ConnectorID).Error; err != nil {
			t.Fatal(err)
		}
		h.stuckPass()
		requireStillOpen(t, h, &run, "unknown status")
	})
	t.Run("HAL not answering stays open", func(t *testing.T) {
		h, run := setup(t, 45, charging, connectorChange{"Finishing", minutesAgo(44)})
		h.hal.set(func(f *fakeHALStops) { f.stopStatus = http.StatusServiceUnavailable })
		h.stuckPass()
		requireStillOpen(t, h, &run, "HAL down")
	})
}

// A staff close our link could not answer is finished later without anyone
// coming back to it, unless the car turns out to be charging still.
func TestRememberedStaffCloseWithPostgreSQL(t *testing.T) {
	staff := uuid.New()
	// setup asks for a close at minute -20 while HAL is down; HAL answers
	// again afterwards.
	setup := func(t *testing.T) (*settlementHarness, settlementRun) {
		h := newSettlementHarness(t)
		run := h.startAlone(3 * time.Hour)
		h.meterFact(run, 1, 1100, minutesAgo(25))
		h.setLastFact(&run, minutesAgo(25))
		h.connection("ONLINE", minutesAgo(100))
		h.connectorStatuses(run, connectorChange{"Charging", minutesAgo(90)})
		h.hal.set(func(f *fakeHALStops) { f.stopStatus = http.StatusServiceUnavailable })
		h.staff(staff)
		// Pressing Close twice is one request.
		_, _ = h.service.CloseChargingSessionByCPO(h.ctx, h.fixture.cpo.ID, staff, run.session.ID, "cable cut")
		if _, err := h.service.CloseChargingSessionByCPO(h.ctx, h.fixture.cpo.ID, staff, run.session.ID, "cable cut"); !errors.Is(err, ErrCPOSessionCloseHALUnavailable) {
			t.Fatalf("staff close with HAL down: %v", err)
		}
		if err := h.db.Exec(`UPDATE charging_sessions SET close_requested_at = ? WHERE id = ?`, minutesAgo(20), run.session.ID).Error; err != nil {
			t.Fatal(err)
		}
		h.stuckPass()
		requireStillOpen(t, h, &run, "HAL still down")
		h.hal.set(func(f *fakeHALStops) { f.stopStatus = 0 })
		return h, run
	}
	requireFinished := func(t *testing.T, h *settlementHarness, run *settlementRun) {
		t.Helper()
		requireClosed(t, h, run, SessionClosedByCPOStaff, 1100, decimal.RequireFromString("11.80"))
		if *run.session.ClosedByActorID != staff || *run.session.CloseReason != "cable cut" {
			t.Fatalf("close lost its author: %v %v", run.session.ClosedByActorID, run.session.CloseReason)
		}
		h.wantStaffAudit(run.session.ID, staff, AuditSessionCloseRequested, AuditSessionClosedByStaff)
	}

	t.Run("charger back, charge over", func(t *testing.T) {
		h, run := setup(t)
		h.connection("ONLINE", minutesAgo(1))
		h.connectorStatuses(run, connectorChange{"Available", minutesAgo(1)})
		h.stuckPass()
		requireFinished(t, h, &run)
	})
	t.Run("charger never back after a restart", func(t *testing.T) {
		h, run := setup(t)
		h.connection("UNKNOWN", minutesAgo(9))
		h.stuckPass()
		requireStillOpen(t, h, &run, "time to reconnect")
		h.connection("UNKNOWN", minutesAgo(11))
		h.stuckPass()
		requireFinished(t, h, &run)
	})
	for name, report := range map[string]func(*settlementHarness, settlementRun){
		"new meter reading": func(h *settlementHarness, run settlementRun) { h.meterFact(run, 2, 1600, minutesAgo(1)) },
		"charging status": func(h *settlementHarness, run settlementRun) {
			h.connectorStatuses(run, connectorChange{"Charging", minutesAgo(1)})
		},
		"paused status": func(h *settlementHarness, run settlementRun) {
			h.connectorStatuses(run, connectorChange{"SuspendedEV", minutesAgo(1)})
		},
	} {
		t.Run("still charging: "+name, func(t *testing.T) {
			h, run := setup(t)
			h.connection("ONLINE", minutesAgo(2))
			report(h, run)
			h.stuckPass()
			requireStillOpen(t, h, &run, name)
			if run.session.CloseRequestDroppedAt == nil {
				t.Fatal("request not dropped")
			}
			// It can be closed again, now at once.
			if _, err := h.service.CloseChargingSessionByCPO(h.ctx, h.fixture.cpo.ID, staff, run.session.ID, "again"); err != nil {
				t.Fatalf("close again: %v", err)
			}
			h.reload(&run)
			if run.session.ClosedBy == nil || *run.session.ClosedBy != SessionClosedByCPOStaff {
				t.Fatalf("closed_by=%v", run.session.ClosedBy)
			}
		})
	}
	t.Run("charger back but silent: waits for the timeout, then finishes", func(t *testing.T) {
		h, run := setup(t)
		h.connection("ONLINE", minutesAgo(5))
		h.stuckPass()
		requireStillOpen(t, h, &run, "no word yet")
		if run.session.CloseRequestDroppedAt != nil {
			t.Fatal("dropped without a word from the charger")
		}
		if err := h.db.Exec(`UPDATE charging_sessions SET close_requested_at = ?, last_hal_fact_at = ?, meter_observed_at = ? WHERE id = ?`, minutesAgo(40), minutesAgo(45), minutesAgo(45), run.session.ID).Error; err != nil {
			t.Fatal(err)
		}
		h.connection("ONLINE", minutesAgo(31))
		h.stuckPass()
		requireFinished(t, h, &run)
	})
	t.Run("the charger's own end wins", func(t *testing.T) {
		h, run := setup(t)
		h.complete(&run, 1500)
		h.connection("ONLINE", minutesAgo(1))
		h.stuckPass()
		h.reload(&run)
		if run.session.ClosedBy != nil || run.session.SettlementStatus != "SETTLED" || *run.session.MeterStopWh != 1600 {
			t.Fatalf("closed_by=%v settlement=%s meter=%d", run.session.ClosedBy, run.session.SettlementStatus, *run.session.MeterStopWh)
		}
	})
}
