package customerauth

import (
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/halops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// TestStopRearmedByHALKeepsSessionStopPendingWithPostgreSQL pins how CMS reads
// HAL's stop re-arm (HAL ocpp-hal-go-new 6fc0f4c, ADR 0018 rule 23): a customer
// stop sent while the charger is offline comes back AMBIGUOUS; after the
// charger reconnects HAL re-arms it (command.updated PERSISTED) and re-sends it
// (command.updated OCPP_ACCEPTED). The session stays STOP_PENDING throughout and
// settles exactly once when the completion arrives.
func TestStopRearmedByHALKeepsSessionStopPendingWithPostgreSQL(t *testing.T) {
	h := newSettlementHarness(t)
	run := h.start(time.Hour)
	if err := h.service.StopCharging(h.ctx, run.principal, run.session.ID, ChargingStopRequest{Reason: "user_requested"}, uuid.NewString()); err != nil {
		t.Fatalf("stop while offline: %v", err)
	}
	var command models.HALCommandRecord
	if err := h.db.Where("charging_session_id = ? AND kind = ?", run.session.ID, "STOP").First(&command).Error; err != nil {
		t.Fatalf("load stop command: %v", err)
	}
	requireStopPending := func(wantCommandState string) {
		t.Helper()
		h.reload(&run)
		if run.session.Status != constants.SessionStatusStopPending || run.session.EndTime != nil {
			t.Fatalf("session status=%s end=%v, want STOP_PENDING", run.session.Status, run.session.EndTime)
		}
		var current models.HALCommandRecord
		if err := h.db.First(&current, "cms_command_id = ?", command.CMSCommandID).Error; err != nil || current.State != wantCommandState {
			t.Fatalf("command state=%q err=%v, want %s", current.State, err, wantCommandState)
		}
	}
	requireStopPending("AMBIGUOUS")

	for _, state := range []string{"PERSISTED", "OCPP_ACCEPTED"} {
		payload := models.JSONB{"cms_command_id": command.CMSCommandID.String(), "state": state}
		envelope := halops.FactEnvelope{FactID: uuid.New(), FactType: "command.updated", SchemaVersion: 1, OccurredAt: time.Now().UTC(), Producer: "ocpp-hal-go-new"}
		if err := h.db.Transaction(func(tx *gorm.DB) error { return h.service.ApplyHALFactProjection(tx, envelope, payload) }); err != nil {
			t.Fatalf("apply command.updated %s: %v", state, err)
		}
		requireStopPending(state)
	}

	run.evidence.RequestedStopInitiator, run.evidence.RequestedStopReason, run.evidence.OCPPStopReason = "CUSTOMER", "user_requested", "Remote"
	h.complete(&run, 1000)
	amount := decimal.RequireFromString("11.80")
	requireSettled(t, h, run, amount, decimal.RequireFromString("1000.00").Sub(amount))
}
