package cpo

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
)

func TestLiveChargingSessionFinancialProjectionUsesImmutableSnapshots(
	t *testing.T,
) {
	started := time.Date(2026, 8, 28, 5, 30, 0, 0, time.UTC)
	consumed := int64(4500)

	view := LiveChargingSessionView{
		SessionID:  uuid.New(),
		StartedAt:  started,
		ConsumedWh: &consumed,
	}

	source := models.ChargingSession{
		ID:           view.SessionID,
		StartTime:    started,
		MeterStartWh: 100000,
		Currency:     "INR",
		TariffSnapshot: models.JSONB{
			"price_per_unit": "10",
			"tariff_type":    "fixed",
			"price_type":     "energy",
			"units":          "kwh",
		},
		TaxSnapshot: models.JSONB{
			"sgst_rate": "9",
			"cgst_rate": "9",
			"igst_rate": "0",
		},
	}

	got, err := projectLiveChargingSessionFinancial(
		view,
		source,
		started.Add(10*time.Minute),
	)
	if err != nil {
		t.Fatalf("projection error = %v", err)
	}

	if got.ProjectedAmount.StringFixed(2) != "53.10" {
		t.Fatalf(
			"projected amount = %s, want 53.10",
			got.ProjectedAmount,
		)
	}

	if got.Currency != "INR" {
		t.Fatalf("currency = %s, want INR", got.Currency)
	}

	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}

	var payload map[string]any
	if err := json.Unmarshal(encoded, &payload); err != nil {
		t.Fatal(err)
	}

	if payload["projected_amount"] != "53.1" {
		t.Fatalf("unexpected financial JSON: %s", encoded)
	}

	if payload["currency"] != "INR" {
		t.Fatalf("unexpected currency JSON: %s", encoded)
	}
}

func TestLiveChargingSessionFinancialProjectionCapsStopIgnoredAtAcceptedMeterAndTime(t *testing.T) {
	t.Parallel()

	started := time.Date(2026, 8, 28, 5, 30, 0, 0, time.UTC)
	acceptedAt := started.Add(10 * time.Minute)
	ignoredAt := acceptedAt.Add(2 * time.Minute)
	asOf := started.Add(20 * time.Minute)

	acceptedMeter := int64(104500)
	realLatestMeter := int64(109000)
	realConsumed := int64(9000)

	view := LiveChargingSessionView{
		SessionID:     uuid.New(),
		StartedAt:     started,
		LatestMeterWh: &realLatestMeter,
		ConsumedWh:    &realConsumed,
	}

	unflagged := models.ChargingSession{
		ID:                  view.SessionID,
		StartTime:           started,
		MeterStartWh:        100000,
		LatestMeterWh:       &realLatestMeter,
		StopAcceptedAt:      &acceptedAt,
		StopAcceptedMeterWh: &acceptedMeter,
		Currency:            "INR",
		TariffSnapshot: models.JSONB{
			"price_per_unit": "10",
			"tariff_type":    "fixed",
			"price_type":     "energy",
			"units":          "kwh",
		},
		TaxSnapshot: models.JSONB{
			"sgst_rate": "9",
			"cgst_rate": "9",
			"igst_rate": "0",
		},
	}

	gotUnflagged, err := projectLiveChargingSessionFinancial(view, unflagged, asOf)
	if err != nil {
		t.Fatalf("unflagged projection error = %v", err)
	}
	if gotUnflagged.ProjectedAmount.StringFixed(2) != "106.20" {
		t.Fatalf("unflagged projected amount = %s, want 106.20", gotUnflagged.ProjectedAmount)
	}

	flagged := unflagged
	flagged.StopIgnoredAt = &ignoredAt

	gotFlagged, err := projectLiveChargingSessionFinancial(view, flagged, asOf)
	if err != nil {
		t.Fatalf("flagged projection error = %v", err)
	}
	if gotFlagged.ProjectedAmount.StringFixed(2) != "53.10" {
		t.Fatalf("flagged projected amount = %s, want 53.10", gotFlagged.ProjectedAmount)
	}
	if gotFlagged.ConsumedWh == nil || *gotFlagged.ConsumedWh != realConsumed ||
		gotFlagged.LatestMeterWh == nil || *gotFlagged.LatestMeterWh != realLatestMeter {
		t.Fatalf("real meter fields should not be capped: consumed=%v latest=%v", gotFlagged.ConsumedWh, gotFlagged.LatestMeterWh)
	}

	// Time-based tariff also stops at StopAcceptedAt instead of asOf.
	flaggedTime := flagged
	flaggedTime.TariffSnapshot = models.JSONB{
		"price_per_unit": "6",
		"tariff_type":    "fixed",
		"price_type":     "time",
		"units":          "minutes",
	}
	gotTimeFlagged, err := projectLiveChargingSessionFinancial(view, flaggedTime, asOf)
	if err != nil {
		t.Fatalf("time flagged projection error = %v", err)
	}
	if gotTimeFlagged.ProjectedAmount.StringFixed(2) != "70.80" {
		t.Fatalf("time flagged projected amount = %s, want 70.80 (10m * 6 + 18%% GST)", gotTimeFlagged.ProjectedAmount)
	}
}
