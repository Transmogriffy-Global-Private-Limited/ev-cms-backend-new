package cowfleet

import (
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func TestValidateTelemetryRequest(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	cases := []struct {
		name    string
		request TelemetryRequest
		want    string
	}{
		{"empty", TelemetryRequest{}, "empty_reading"},
		{"note only", TelemetryRequest{Note: "hello"}, "empty_reading"},
		{"latitude only", TelemetryRequest{Latitude: f(22.5)}, "invalid_position"},
		{"longitude only", TelemetryRequest{Longitude: f(88.3)}, "invalid_position"},
		{"latitude range", TelemetryRequest{Latitude: f(90.1), Longitude: f(88.3)}, "invalid_position"},
		{"longitude range", TelemetryRequest{Latitude: f(22.5), Longitude: f(-180.5)}, "invalid_position"},
		{"null island", TelemetryRequest{Latitude: f(0), Longitude: f(0)}, "invalid_position"},
		{"nan", TelemetryRequest{Latitude: f(math.NaN()), Longitude: f(88)}, "invalid_position"},
		{"accuracy without position", TelemetryRequest{AccuracyMeters: f(10), BatteryPercent: f(50)}, "invalid_accuracy"},
		{"accuracy zero", TelemetryRequest{Latitude: f(22.5), Longitude: f(88.3), AccuracyMeters: f(0)}, "invalid_accuracy"},
		{"accuracy huge", TelemetryRequest{Latitude: f(22.5), Longitude: f(88.3), AccuracyMeters: f(100001)}, "invalid_accuracy"},
		{"both battery", TelemetryRequest{BatteryPercent: f(50), BatteryKWH: f(30)}, "invalid_battery"},
		{"percent high", TelemetryRequest{BatteryPercent: f(100.01)}, "invalid_battery"},
		{"percent negative", TelemetryRequest{BatteryPercent: f(-1)}, "invalid_battery"},
		{"kwh negative", TelemetryRequest{BatteryKWH: f(-0.5)}, "invalid_battery"},
		{"blank note", TelemetryRequest{BatteryPercent: f(50), Note: "   "}, "invalid_note"},
		{"long note", TelemetryRequest{BatteryPercent: f(50), Note: strings.Repeat("x", 501)}, "invalid_note"},
		{"position ok", TelemetryRequest{Latitude: f(22.5), Longitude: f(88.3), AccuracyMeters: f(12.34)}, ""},
		{"zero latitude ok", TelemetryRequest{Latitude: f(0), Longitude: f(88.3)}, ""},
		{"percent ok", TelemetryRequest{BatteryPercent: f(0)}, ""},
		{"kwh ok", TelemetryRequest{BatteryKWH: f(12.5), Note: " charged at depot "}, ""},
	}
	for _, tc := range cases {
		input, err := validateTelemetryRequest(tc.request)
		if got := code(err); got != tc.want {
			t.Fatalf("%s: code = %q, want %q", tc.name, got, tc.want)
		}
		if tc.name == "position ok" && (*input.accuracy != 12.3 || !input.hasPosition || input.hasBattery) {
			t.Fatalf("position input = %+v", input)
		}
		if tc.name == "kwh ok" && (*input.note != "charged at depot" || *input.kwh != 12.5) {
			t.Fatalf("kwh input = %+v", input)
		}
	}
}

func TestObservedAtWindow(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time { v := now.Add(d); return &v }
	if got, err := observedAt(nil, now); err != nil || !got.Equal(now) {
		t.Fatalf("default = %v %v", got, err)
	}
	for _, ok := range []time.Duration{-MaxBackdate, -time.Hour, 0, MaxFutureSkew} {
		if _, err := observedAt(at(ok), now); err != nil {
			t.Fatalf("%v refused: %v", ok, err)
		}
	}
	for _, bad := range []time.Duration{-MaxBackdate - time.Second, MaxFutureSkew + time.Second} {
		if _, err := observedAt(at(bad), now); code(err) != "invalid_observed_at" {
			t.Fatalf("%v accepted", bad)
		}
	}
	ist := time.FixedZone("IST", 5*3600+1800)
	local := now.In(ist).Add(-time.Minute)
	if got, _ := observedAt(&local, now); got.Location() != time.UTC || !got.Equal(now.Add(-time.Minute)) {
		t.Fatalf("IST input = %v", got)
	}
}

func TestBatteryLevels(t *testing.T) {
	p := func(v float64) *float64 { return &v }
	percent, kwh, err := batteryLevels(telemetryInput{percent: p(50)}, 60)
	if err != nil || percent != 50 || kwh != 30 {
		t.Fatalf("50%% of 60 = %v %v %v", percent, kwh, err)
	}
	percent, kwh, _ = batteryLevels(telemetryInput{percent: p(33.33)}, 75.5)
	if kwh != 25.16 || percent != 33.33 {
		t.Fatalf("33.33%% of 75.5 = %v", kwh)
	}
	percent, kwh, _ = batteryLevels(telemetryInput{kwh: p(20)}, 60)
	if percent != 33.33 || kwh != 20 {
		t.Fatalf("20 of 60 = %v", percent)
	}
	if percent, _, _ = batteryLevels(telemetryInput{kwh: p(60)}, 60); percent != 100 {
		t.Fatalf("full = %v", percent)
	}
	if _, kwh, _ = batteryLevels(telemetryInput{percent: p(100)}, 60.01); kwh != 60.01 {
		t.Fatalf("100%% = %v", kwh)
	}
	if _, _, err = batteryLevels(telemetryInput{kwh: p(60.01)}, 60); code(err) != "battery_above_capacity" {
		t.Fatalf("over capacity = %v", err)
	}
}

func TestStalenessAndAge(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	if isStale(now.Add(-StaleAfter), now) || !isStale(now.Add(-StaleAfter-time.Second), now) {
		t.Fatal("stale boundary")
	}
	if ageSeconds(now.Add(time.Minute), now) != 0 || ageSeconds(now.Add(-90*time.Second), now) != 90 {
		t.Fatal("age")
	}
}

func TestCodeCursor(t *testing.T) {
	id := uuid.New()
	code, got, ok, err := decodeCodeCursor(*encodeCodeCursor("COW-01", id))
	if err != nil || !ok || code != "COW-01" || got != id {
		t.Fatalf("round trip = %q %v %v %v", code, got, ok, err)
	}
	if _, _, ok, err := decodeCodeCursor(""); ok || err != nil {
		t.Fatal("empty cursor")
	}
	for _, bad := range []string{"%%", *encodeCursor(time.Now(), id), *encodeVersionCursor(3)} {
		if _, _, _, err := decodeCodeCursor(bad); err != errCursor {
			t.Fatalf("bad cursor %q accepted", bad)
		}
	}
}

func TestTelemetryHTTPHelpers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	run := func(target string, handler func(*gin.Context)) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodGet, target, nil)
		handler(ctx)
		return recorder
	}
	var history TelemetryHistoryFilter
	run("/?kind=BATTERY&from=2026-12-03T10:00:00%2B05:30&to=2026-12-03T06:00:00Z&limit=7&cursor=abc", func(c *gin.Context) {
		history, _ = ParseTelemetryHistoryFilter(c)
	})
	if history.Kind != KindBattery || history.Limit != 7 || history.Cursor != "abc" || !history.From.Equal(time.Date(2026, 12, 3, 4, 30, 0, 0, time.UTC)) || history.To == nil {
		t.Fatalf("history filter = %+v", history)
	}
	if rec := run("/?from=yesterday", func(c *gin.Context) { ParseTelemetryHistoryFilter(c) }); rec.Code != 400 || !strings.Contains(rec.Body.String(), "invalid_from") {
		t.Fatalf("bad from: %d %s", rec.Code, rec.Body.String())
	}
	zone := uuid.New()
	var board FleetTelemetryFilter
	run("/?status=ACTIVE&zone_id="+zone.String()+"&needs_update=true&low_battery=false&q=cow&limit=3", func(c *gin.Context) {
		board, _ = ParseFleetTelemetryFilter(c)
	})
	if len(board.Statuses) != 1 || *board.ZoneID != zone || !*board.NeedsUpdate || *board.LowBattery || board.Query != "cow" || board.Limit != 3 {
		t.Fatalf("board filter = %+v", board)
	}
	if rec := run("/?needs_update=yes", func(c *gin.Context) { ParseFleetTelemetryFilter(c) }); !strings.Contains(rec.Body.String(), "invalid_needs_update") {
		t.Fatal("bad needs_update")
	}
	if rec := run("/?zone_id=x", func(c *gin.Context) { ParseFleetTelemetryFilter(c) }); !strings.Contains(rec.Body.String(), "invalid_zone_id") {
		t.Fatal("bad zone_id")
	}
	var duty FixedDutyFilter
	run("/?zone_id="+zone.String()+"&ready=false&reason=DRIVER_NOT_ON_DUTY&on_duty=true&limit=4&cursor=abc", func(c *gin.Context) {
		duty, _ = ParseFixedDutyFilter(c)
	})
	if *duty.ZoneID != zone || *duty.Ready || duty.Reason != "DRIVER_NOT_ON_DUTY" || !*duty.OnDuty || duty.Limit != 4 || duty.Cursor != "abc" {
		t.Fatalf("duty filter = %+v", duty)
	}
	run("/", func(c *gin.Context) { duty, _ = ParseFixedDutyFilter(c) })
	if duty.ZoneID != nil || duty.Ready != nil || duty.OnDuty != nil || duty.Reason != "" || duty.Limit != 0 {
		t.Fatalf("empty duty filter = %+v", duty)
	}
	for query, code := range map[string]string{"/?zone_id=x": "invalid_zone_id", "/?ready=yes": "invalid_ready", "/?on_duty=1": "invalid_on_duty", "/?limit=ten": "invalid_limit"} {
		if rec := run(query, func(c *gin.Context) { ParseFixedDutyFilter(c) }); rec.Code != 400 || !strings.Contains(rec.Body.String(), code) {
			t.Fatalf("%s: %d %s", query, rec.Code, rec.Body.String())
		}
	}
}
