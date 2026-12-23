package customerauth

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// ADR 0018 rule 23 (owner decision 2026-12-15): a charger that accepted the
// stop but kept charging, or later no longer knew the charge, is flagged and
// billed only up to the accepted meter; a charger that accepted the stop and
// finished without saying so can be closed although it is online.

// acceptedFact applies HAL's STOP command.updated for an accepted stop with
// HAL's own record of the first acceptance.
func (h *settlementHarness) acceptedFact(commandID uuid.UUID, at time.Time, meterWh int64) {
	h.t.Helper()
	h.applyFact("command.updated", models.JSONB{"cms_command_id": commandID.String(), "state": "OCPP_ACCEPTED", "stop_accepted_at": at.Format(time.RFC3339Nano), "stop_accepted_meter_wh": float64(meterWh)})
}

func (h *settlementHarness) ignoredFact(commandID uuid.UUID, at time.Time, meterWh int64) {
	h.t.Helper()
	h.applyFact("command.updated", models.JSONB{"cms_command_id": commandID.String(), "state": "OCPP_ACCEPTED", "last_error_category": "stop_ignored", "stop_accepted_at": at.Format(time.RFC3339Nano), "stop_accepted_meter_wh": float64(meterWh)})
}

// setConnectorStatus records HAL's latest connector status for the session.
func (h *settlementHarness) setConnectorStatus(run settlementRun, status string) {
	h.t.Helper()
	setChargingAdmissionProjection(h.t, h.db, h.fixture, run.session.ConnectorID, "ONLINE", status, time.Now().UTC())
}

// setSessionTimes moves the acceptance and the last rising meter back.
func (h *settlementHarness) setSessionTimes(run *settlementRun, acceptedAt, meterChangedAt time.Time) {
	h.t.Helper()
	if err := h.db.Model(&models.ChargingSession{}).Where("id = ?", run.session.ID).Updates(map[string]any{"stop_accepted_at": acceptedAt, "meter_changed_at": meterChangedAt, "last_hal_fact_at": time.Now().UTC()}).Error; err != nil {
		h.t.Fatalf("set session times: %v", err)
	}
	h.reload(run)
}

func TestStopIgnoredWithPostgreSQL(t *testing.T) {
	t.Run("ignored stop bills only up to the accepted meter", func(t *testing.T) {
		h := newSettlementHarness(t)
		h.hal.set(func(f *fakeHALStops) { f.stopState = "PERSISTED" })
		run := h.start(time.Hour)
		h.meterFact(run, 1, 1100, time.Now().UTC().Add(-3*time.Minute))
		h.stopTap(run)
		stop := h.latestStop(run)
		acceptedAt := time.Now().UTC().Add(-2 * time.Minute).Truncate(time.Second)
		h.acceptedFact(stop.CMSCommandID, acceptedAt, 1100)
		h.reload(&run)
		if run.session.StopAcceptedAt == nil || !run.session.StopAcceptedAt.Equal(acceptedAt) || *run.session.StopAcceptedMeterWh != 1100 || run.session.StopIgnoredAt != nil {
			t.Fatalf("after accept: at=%v meter=%v ignored=%v", run.session.StopAcceptedAt, run.session.StopAcceptedMeterWh, run.session.StopIgnoredAt)
		}
		// The charger keeps charging.
		h.meterFact(run, 2, 1600, time.Now().UTC().Add(-time.Minute))
		h.ignoredFact(stop.CMSCommandID, acceptedAt, 1100)
		requireSessionStatus(t, h, &run, constants.SessionStatusStopPending, "after ignored fact")
		if run.session.StopIgnoredAt == nil {
			t.Fatal("ignored stop not flagged")
		}
		view, err := h.service.GetChargingSessionWithFinancialProjection(h.ctx, run.principal, run.session.ID)
		if err != nil {
			t.Fatal(err)
		}
		if view.StopIgnored == nil || view.StopIgnored.BilledUntilMeterWh != 1100 || !view.StopIgnored.BilledUntil.Equal(acceptedAt) {
			t.Fatalf("stop_ignored view=%+v", view.StopIgnored)
		}
		if view.ProjectedAmount == nil || *view.ProjectedAmount != "11.80" {
			t.Fatalf("projected amount=%v, want 11.80 (capped at 1000 Wh)", *view.ProjectedAmount)
		}
		var flagged int64
		if err := h.db.Model(&models.ChargingTraceEvent{}).Where("trace_id = ? AND phase = ? AND summary = ?", *run.session.TraceID, "STOPPING", "Charger did not stop after accepting the stop; billing stops at the accepted meter").Count(&flagged).Error; err != nil || flagged != 1 {
			t.Fatalf("ignored trace count=%d err=%v, want 1", flagged, err)
		}

		// The charger finally ends at 2600 Wh: billed 1000 Wh at the accepted time.
		h.complete(&run, 2500)
		requireSettled(t, h, run, decimal.RequireFromString("11.80"), decimal.RequireFromString("988.20"))
		if *run.session.MeterStopWh != 1100 || *run.session.LatestMeterWh != 2600 || !run.session.EndTime.Equal(acceptedAt) {
			t.Fatalf("meter_stop=%d latest=%d end=%v, want 1100/2600/%v", *run.session.MeterStopWh, *run.session.LatestMeterWh, run.session.EndTime, acceptedAt)
		}
		history, err := h.service.ListCustomerChargingSessions(h.ctx, run.principal, ChargingSessionHistoryQuery{Limit: 10})
		if err != nil || len(history.Sessions) == 0 || history.Sessions[0].StopIgnored == nil {
			t.Fatalf("history=%+v err=%v, want stop_ignored on the session", history.Sessions, err)
		}
	})

	t.Run("accepted stop that ends normally bills the real end", func(t *testing.T) {
		h := newSettlementHarness(t)
		h.hal.set(func(f *fakeHALStops) { f.stopState = "PERSISTED" })
		run := h.start(time.Hour)
		h.meterFact(run, 1, 1100, time.Now().UTC().Add(-3*time.Minute))
		h.stopTap(run)
		h.acceptedFact(h.latestStop(run).CMSCommandID, time.Now().UTC().Add(-2*time.Minute), 1100)
		h.complete(&run, 1020)
		requireSettled(t, h, run, decimal.RequireFromString("12.04"), decimal.RequireFromString("987.96"))
		if run.session.StopIgnoredAt != nil || *run.session.MeterStopWh != 1120 {
			t.Fatalf("normal end flagged=%v meter_stop=%d", run.session.StopIgnoredAt, *run.session.MeterStopWh)
		}
	})

	t.Run("rejection after acceptance keeps stopping and flags", func(t *testing.T) {
		h := newSettlementHarness(t)
		h.hal.set(func(f *fakeHALStops) { f.stopState = "PERSISTED" })
		run := h.start(time.Hour)
		h.meterFact(run, 1, 1300, time.Now().UTC().Add(-3*time.Minute))
		h.stopTap(run)
		stop := h.latestStop(run)
		// An older HAL sends no acceptance record: the Accepted fact itself counts.
		h.applyFact("command.updated", models.JSONB{"cms_command_id": stop.CMSCommandID.String(), "state": "OCPP_ACCEPTED"})
		h.reload(&run)
		if run.session.StopAcceptedMeterWh == nil || *run.session.StopAcceptedMeterWh != 1300 {
			t.Fatalf("fallback acceptance meter=%v, want 1300", run.session.StopAcceptedMeterWh)
		}
		h.rejectedFact(stop.CMSCommandID)
		requireSessionStatus(t, h, &run, constants.SessionStatusStopPending, "rejection after acceptance")
		if run.session.StopIgnoredAt == nil {
			t.Fatal("rejection after acceptance not flagged")
		}
		// A tap only looks the stop up; the HAL lookup's rejection does not reopen either.
		h.halRejects(stop.CMSCommandID)
		h.stopTap(run)
		requireSessionStatus(t, h, &run, constants.SessionStatusStopPending, "tap after rejection")
		if stops := h.hal.stopsFor(run.session.ID); len(stops) != 1 {
			t.Fatalf("HAL stops=%d, want 1", len(stops))
		}
	})

	t.Run("late completion after a close counts extra energy only to the accepted meter", func(t *testing.T) {
		h := newSettlementHarness(t)
		h.hal.set(func(f *fakeHALStops) { f.stopState = "PERSISTED" })
		run := h.start(time.Hour)
		h.meterFact(run, 1, 1100, time.Now().UTC().Add(-3*time.Minute))
		h.stopTap(run)
		stop := h.latestStop(run)
		acceptedAt := time.Now().UTC().Add(-2 * time.Minute).Truncate(time.Second)
		h.ignoredFact(stop.CMSCommandID, acceptedAt, 1100)
		h.meterFact(run, 2, 1900, time.Now().UTC().Add(-time.Minute))
		h.setChargerConnection("ONLINE")
		if _, err := h.service.CloseChargingSessionByCPO(h.ctx, h.fixture.cpo.ID, h.staff(uuid.New()), run.session.ID, "charger ignores stop"); err != nil {
			t.Fatalf("staff close: %v", err)
		}
		requireClosed(t, h, &run, SessionClosedByCPOStaff, 1100, decimal.RequireFromString("11.80"))
		h.complete(&run, 3000)
		if run.session.LateStatus == nil || *run.session.LateStatus != lateStatusConfirmedNoExtra || *run.session.LateMeterStopWh != 3100 {
			t.Fatalf("late status=%v meter=%v, want CONFIRMED_NO_EXTRA at 3100", run.session.LateStatus, run.session.LateMeterStopWh)
		}
		if debits, _ := h.money(run); len(debits) != 1 {
			t.Fatalf("ledger rows=%d, want only the closed bill", len(debits))
		}
	})
}

func TestStopAcceptedChargerFinishedCloseWithPostgreSQL(t *testing.T) {
	// prepare: accepted stop, connector status, flat meter since flatFor.
	prepare := func(t *testing.T, status string, flatFor time.Duration) (*settlementHarness, settlementRun) {
		h := newSettlementHarness(t)
		h.hal.set(func(f *fakeHALStops) { f.stopState = "PERSISTED" })
		run := h.start(2 * time.Hour)
		h.meterFact(run, 1, 1100, time.Now().UTC().Add(-flatFor))
		h.stopTap(run)
		h.acceptedFact(h.latestStop(run).CMSCommandID, time.Now().UTC().Add(-flatFor), 1100)
		h.setChargerConnection("ONLINE")
		h.setConnectorStatus(run, status)
		h.setSessionTimes(&run, time.Now().UTC().Add(-flatFor), time.Now().UTC().Add(-flatFor))
		return h, run
	}

	t.Run("customer closes after 10 flat minutes with the connector finished", func(t *testing.T) {
		h, run := prepare(t, "Finishing", 11*time.Minute)
		if _, err := h.service.CloseChargingSession(h.ctx, run.principal, run.session.ID); err != nil {
			t.Fatalf("customer close: %v", err)
		}
		requireClosed(t, h, &run, SessionClosedByCustomer, 1100, decimal.RequireFromString("11.80"))
	})

	t.Run("customer close refused while charging, too soon, or without acceptance", func(t *testing.T) {
		for _, c := range []struct {
			name    string
			status  string
			flatFor time.Duration
		}{{"connector charging", "Charging", 20 * time.Minute}, {"connector suspended", "SuspendedEV", 20 * time.Minute}, {"flat 9 minutes", "Available", 9 * time.Minute}} {
			h, run := prepare(t, c.status, c.flatFor)
			_, err := h.service.CloseChargingSession(h.ctx, run.principal, run.session.ID)
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.Status != http.StatusConflict {
				t.Fatalf("%s: close err=%v, want 409", c.name, err)
			}
			requireStillOpen(t, h, &run, c.name)
		}
		h := newSettlementHarness(t)
		h.hal.set(func(f *fakeHALStops) { f.stopState = "PERSISTED" })
		run := h.start(time.Hour)
		h.stopTap(run)
		h.setConnectorStatus(run, "Available")
		if err := h.db.Model(&models.ChargingSession{}).Where("id = ?", run.session.ID).Updates(map[string]any{"meter_changed_at": time.Now().UTC().Add(-time.Hour), "last_hal_fact_at": time.Now().UTC()}).Error; err != nil {
			t.Fatal(err)
		}
		if _, err := h.service.CloseChargingSession(h.ctx, run.principal, run.session.ID); err == nil {
			t.Fatal("close without an accepted stop succeeded")
		}
	})

	t.Run("automatic close after the CPO timeout", func(t *testing.T) {
		h, run := prepare(t, "Available", 25*time.Minute)
		h.stuckPass()
		requireStillOpen(t, h, &run, "inside the 30 minute timeout")
		h.setSessionTimes(&run, time.Now().UTC().Add(-31*time.Minute), time.Now().UTC().Add(-31*time.Minute))
		h.setConnectorStatus(run, "Charging")
		h.stuckPass()
		requireStillOpen(t, h, &run, "connector charging")
		h.setConnectorStatus(run, "Available")
		h.stuckPass()
		requireClosed(t, h, &run, SessionClosedByAutoStuck, 1100, decimal.RequireFromString("11.80"))
		if *run.session.CloseReason != stopAcceptedFinishedCloseReason || run.session.CloseTimeoutMinutes == nil || *run.session.CloseTimeoutMinutes != 30 {
			t.Fatalf("close reason=%v timeout=%v", run.session.CloseReason, run.session.CloseTimeoutMinutes)
		}
	})

	t.Run("only a rising meter moves the flat clock", func(t *testing.T) {
		h := newSettlementHarness(t)
		run := h.start(time.Hour)
		old := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
		h.meterFact(run, 1, 1100, time.Now().UTC())
		if err := h.db.Model(&models.ChargingSession{}).Where("id = ?", run.session.ID).Update("meter_changed_at", old).Error; err != nil {
			t.Fatal(err)
		}
		h.meterFact(run, 2, 1100, time.Now().UTC())
		h.reload(&run)
		if !run.session.MeterChangedAt.Equal(old) {
			t.Fatalf("equal reading moved meter_changed_at to %v", run.session.MeterChangedAt)
		}
		h.meterFact(run, 3, 1101, time.Now().UTC())
		h.reload(&run)
		if !run.session.MeterChangedAt.After(old) {
			t.Fatal("rising reading did not move meter_changed_at")
		}
	})
}
