package customerauth

import (
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/google/uuid"
)

// The customer's stop reason is optional and only a note about the stop. HAL
// refuses a stop without one, and charging_sessions keeps at most 100
// characters of it, so neither a missing nor a long reason may keep a charge
// running or its bill open.
func TestCustomerStopReasonNeverBlocksTheStopWithPostgreSQL(t *testing.T) {
	long := strings.Repeat("क", 200)
	for _, test := range []struct{ name, reason, want string }{
		{"missing", "", "stopped_by_customer"},
		{"only spaces", " \t\n ", "stopped_by_customer"},
		{"given", "  User requested stop ", "User requested stop"},
		{"exactly 100 characters", long[:100*len("क")], long[:100*len("क")]},
		{"200 characters", long, long[:100*len("क")]},
		{"cut at a space", strings.Repeat("a", 99) + " " + strings.Repeat("b", 50), strings.Repeat("a", 99)},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newSettlementHarness(t)
			h.hal.set(func(f *fakeHALStops) { f.stopState = "PERSISTED" })
			run := h.start(time.Hour)
			if err := h.service.StopCharging(h.ctx, run.principal, run.session.ID, ChargingStopRequest{Reason: test.reason}, uuid.NewString()); err != nil {
				t.Fatalf("stop: %v", err)
			}
			stops := h.hal.stopsFor(run.session.ID)
			if len(stops) != 1 || stops[0].RequestedStopInitiator != "CUSTOMER" || stops[0].RequestedStopReason != test.want {
				t.Fatalf("HAL accepted stops=%+v, want one CUSTOMER stop with reason %q", stops, test.want)
			}
			if command := h.latestStop(run); command.State != "PERSISTED" {
				t.Fatalf("stop command state=%s, want PERSISTED", command.State)
			}
			requireSessionStatus(t, h, &run, constants.SessionStatusStopPending, "after the stop")

			// HAL repeats the reason in its completion.
			run.evidence.RequestedStopInitiator, run.evidence.RequestedStopReason, run.evidence.OCPPStopReason = "CUSTOMER", stops[0].RequestedStopReason, "Remote"
			h.complete(&run, 1000)
			if run.session.Status != constants.SessionStatusCompleted || run.session.SettlementStatus != "SETTLED" || run.session.RequestedStopReason == nil || *run.session.RequestedStopReason != test.want {
				t.Fatalf("session status=%s settlement=%s reason=%v, want completed and settled with %q", run.session.Status, run.session.SettlementStatus, run.session.RequestedStopReason, test.want)
			}
		})
	}
}
