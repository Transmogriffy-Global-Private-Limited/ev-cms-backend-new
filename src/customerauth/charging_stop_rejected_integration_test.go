package customerauth

import (
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
)

// Follow-up 1.3b (owner decision 2026-12-09): when the charger rejects a stop,
// HAL re-arms the stop for the next stop request. CMS makes that next request
// reachable: the rejection reopens the session, a tap on a session still
// STOP_PENDING re-sends in the same tap, and a close sends a new stop instead
// of closing with nothing pending in HAL.

func (h *settlementHarness) stopTap(run settlementRun) {
	h.t.Helper()
	if err := h.service.StopCharging(h.ctx, run.principal, run.session.ID, ChargingStopRequest{Reason: "user_requested"}, uuid.NewString()); err != nil {
		h.t.Fatalf("stop tap: %v", err)
	}
}

func (h *settlementHarness) latestStop(run settlementRun) models.HALCommandRecord {
	h.t.Helper()
	var command models.HALCommandRecord
	if err := h.db.Where("charging_session_id = ? AND kind = ?", run.session.ID, "STOP").Order("created_at DESC").First(&command).Error; err != nil {
		h.t.Fatalf("load latest stop: %v", err)
	}
	return command
}

// halRejects makes the fake HAL's exact command lookup answer OCPP_REJECTED.
func (h *settlementHarness) halRejects(commandID uuid.UUID) {
	h.hal.set(func(f *fakeHALStops) {
		command := f.commands[commandID]
		command.state = "OCPP_REJECTED"
		f.commands[commandID] = command
	})
}

func (h *settlementHarness) rejectedFact(commandID uuid.UUID) {
	h.t.Helper()
	h.applyFact("command.updated", models.JSONB{"cms_command_id": commandID.String(), "state": "OCPP_REJECTED"})
}

func requireSessionStatus(t *testing.T, h *settlementHarness, run *settlementRun, want constants.SessionStatus, label string) {
	t.Helper()
	h.reload(run)
	if run.session.Status != want {
		t.Fatalf("%s: session status=%s, want %s", label, run.session.Status, want)
	}
}

func TestRejectedStopWithPostgreSQL(t *testing.T) {
	// C1 + C4: the rejection fact for the latest stop reopens the session; a
	// fact for an older stop, or after completion, changes nothing.
	t.Run("rejection fact reopens only for the latest stop", func(t *testing.T) {
		h := newSettlementHarness(t)
		h.hal.set(func(f *fakeHALStops) { f.stopState = "PERSISTED" })
		run := h.start(time.Hour)
		h.stopTap(run)
		first := h.latestStop(run)
		requireSessionStatus(t, h, &run, constants.SessionStatusStopPending, "after first tap")

		h.rejectedFact(first.CMSCommandID)
		requireSessionStatus(t, h, &run, constants.SessionStatusActive, "after rejection fact")

		h.stopTap(run)
		if stops := h.hal.stopsFor(run.session.ID); len(stops) != 2 {
			t.Fatalf("HAL stops=%d, want 2", len(stops))
		}
		requireSessionStatus(t, h, &run, constants.SessionStatusStopPending, "after second tap")

		h.rejectedFact(first.CMSCommandID)
		requireSessionStatus(t, h, &run, constants.SessionStatusStopPending, "after a late fact for the older stop")

		second := h.latestStop(run)
		run.evidence.RequestedStopInitiator, run.evidence.RequestedStopReason, run.evidence.OCPPStopReason = "CUSTOMER", "user_requested", "Remote"
		h.complete(&run, 1000)
		h.rejectedFact(second.CMSCommandID)
		requireSessionStatus(t, h, &run, constants.SessionStatusCompleted, "after a rejection fact on a completed session")
	})

	// C2: a tap on a session still STOP_PENDING whose stop HAL reports as
	// rejected sends one new stop in that same tap.
	t.Run("tap re-sends when HAL reports the stop rejected", func(t *testing.T) {
		h := newSettlementHarness(t)
		h.hal.set(func(f *fakeHALStops) { f.stopState = "PERSISTED" })
		run := h.start(time.Hour)
		h.stopTap(run)
		first := h.latestStop(run)

		// Still waiting on HAL: a tap only looks the stop up.
		h.stopTap(run)
		if stops := h.hal.stopsFor(run.session.ID); len(stops) != 1 {
			t.Fatalf("HAL stops=%d while the stop is pending, want 1", len(stops))
		}

		h.halRejects(first.CMSCommandID)
		h.stopTap(run)
		if stops := h.hal.stopsFor(run.session.ID); len(stops) != 2 {
			t.Fatalf("HAL stops=%d after a tap on a rejected stop, want 2", len(stops))
		}
		requireSessionStatus(t, h, &run, constants.SessionStatusStopPending, "after re-send tap")
		if second := h.latestStop(run); second.CMSCommandID == first.CMSCommandID || second.State != "PERSISTED" {
			t.Fatalf("latest stop=%+v, want a new PERSISTED command", second)
		}
		var old models.HALCommandRecord
		if err := h.db.First(&old, "cms_command_id = ?", first.CMSCommandID).Error; err != nil || old.State != "OCPP_REJECTED" {
			t.Fatalf("first stop state=%q err=%v, want OCPP_REJECTED", old.State, err)
		}
	})

	// C3: closing a session whose stop the charger rejected sends a new stop
	// before the close.
	t.Run("close sends a new stop after a rejection", func(t *testing.T) {
		h := newSettlementHarness(t)
		h.hal.set(func(f *fakeHALStops) { f.stopState = "PERSISTED" })
		run := h.start(time.Hour)
		h.setChargerConnection("ONLINE")
		h.stopTap(run)
		first := h.latestStop(run)
		h.halRejects(first.CMSCommandID)

		if _, err := h.service.CloseChargingSessionByCPO(h.ctx, h.fixture.cpo.ID, h.staff(uuid.New()), run.session.ID, "charger refused the stop"); err != nil {
			t.Fatalf("staff close: %v", err)
		}
		stops := h.hal.stopsFor(run.session.ID)
		if len(stops) != 2 || stops[1].RequestedStopInitiator != "CPO" {
			t.Fatalf("HAL stops=%+v, want a second CPO stop", stops)
		}
		h.reload(&run)
		if run.session.EndTime == nil || run.session.ClosedBy == nil || *run.session.ClosedBy != SessionClosedByCPOStaff {
			t.Fatalf("session end=%v closed_by=%v, want closed by staff", run.session.EndTime, run.session.ClosedBy)
		}
	})

	// C5 control: a close whose stop HAL still holds sends nothing new.
	t.Run("close with a pending stop sends nothing new", func(t *testing.T) {
		h := newSettlementHarness(t)
		h.hal.set(func(f *fakeHALStops) { f.stopState = "PERSISTED" })
		run := h.start(time.Hour)
		h.setChargerConnection("ONLINE")
		h.stopTap(run)
		if _, err := h.service.CloseChargingSessionByCPO(h.ctx, h.fixture.cpo.ID, h.staff(uuid.New()), run.session.ID, "manual"); err != nil {
			t.Fatalf("staff close: %v", err)
		}
		if stops := h.hal.stopsFor(run.session.ID); len(stops) != 1 {
			t.Fatalf("HAL stops=%d, want 1", len(stops))
		}
	})
}
