package customerauth

import (
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/halops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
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
