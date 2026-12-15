package cpo

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/liveops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func TestChargingSessionViewsIncludeStopIgnoredWhenFlagged(t *testing.T) {
	t.Parallel()

	acceptedAt := time.Date(2026, 12, 15, 6, 0, 0, 0, time.UTC)
	ignoredAt := acceptedAt.Add(2 * time.Minute)
	meterWh := int64(1100)

	unflagged := models.ChargingSession{
		ID:                  uuid.New(),
		Status:              constants.SessionStatusStopPending,
		Currency:            "INR",
		StartTime:           acceptedAt.Add(-10 * time.Minute),
		CreatedAt:           acceptedAt.Add(-10 * time.Minute),
		StopAcceptedAt:      &acceptedAt,
		StopAcceptedMeterWh: &meterWh,
	}
	if view := toChargingSessionView(unflagged); view.StopIgnored != nil {
		t.Fatalf("expected nil StopIgnored before StopIgnoredAt is set, got %+v", view.StopIgnored)
	}
	if live := toLiveChargingSessionView(unflagged, liveops.SessionState{MeterFreshness: liveops.FreshnessFresh, SoCFreshness: liveops.FreshnessUnknown}, ignoredAt); live.StopIgnored != nil {
		t.Fatalf("expected nil live StopIgnored before StopIgnoredAt is set, got %+v", live.StopIgnored)
	}

	flagged := unflagged
	flagged.StopIgnoredAt = &ignoredAt

	detail := toChargingSessionView(flagged)
	if detail.StopIgnored == nil ||
		!detail.StopIgnored.IgnoredAt.Equal(ignoredAt) ||
		!detail.StopIgnored.BilledUntil.Equal(acceptedAt) ||
		detail.StopIgnored.BilledUntilMeterWh != meterWh {
		t.Fatalf("unexpected detail StopIgnored: %+v", detail.StopIgnored)
	}

	live := toLiveChargingSessionView(flagged, liveops.SessionState{MeterFreshness: liveops.FreshnessFresh, SoCFreshness: liveops.FreshnessUnknown}, ignoredAt)
	if live.StopIgnored == nil ||
		!live.StopIgnored.IgnoredAt.Equal(ignoredAt) ||
		!live.StopIgnored.BilledUntil.Equal(acceptedAt) ||
		live.StopIgnored.BilledUntilMeterWh != meterWh {
		t.Fatalf("unexpected live StopIgnored: %+v", live.StopIgnored)
	}
}

func TestParseLiveChargingSessionListQueryStopIgnoredFilter(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	parse := func(rawQuery string) (LiveChargingSessionListQuery, bool, int) {
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/operations/live-sessions/snapshot"+rawQuery, nil)
		q, ok := parseLiveChargingSessionListQuery(ctx)
		return q, ok, rec.Code
	}

	if q, ok, _ := parse(""); !ok || q.StopIgnored != nil {
		t.Fatalf("empty query got (%+v, %v), want nil StopIgnored", q, ok)
	}
	if q, ok, _ := parse("?stop_ignored=true"); !ok || q.StopIgnored == nil || !*q.StopIgnored {
		t.Fatalf("stop_ignored=true got (%+v, %v)", q, ok)
	}
	if q, ok, _ := parse("?stop_ignored=false"); !ok || q.StopIgnored == nil || *q.StopIgnored {
		t.Fatalf("stop_ignored=false got (%+v, %v)", q, ok)
	}
	if _, ok, code := parse("?stop_ignored=maybe"); ok || code != http.StatusBadRequest {
		t.Fatalf("stop_ignored=maybe got ok=%v code=%d, want 400", ok, code)
	}
}
