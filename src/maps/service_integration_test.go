package maps

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/platformops"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// fakeProvider counts calls and can be told to fail.
type fakeProvider struct {
	name   string
	mu     sync.Mutex
	calls  int
	origin int
	fail   error
	lost   bool // answers no route
}

func (p *fakeProvider) Name() string           { return p.name }
func (p *fakeProvider) MayStoreDistance() bool { return false }
func (p *fakeProvider) MaxOrigins() int        { return 5 }
func (p *fakeProvider) Matrix(_ context.Context, origins []Point, destination Point) ([]Leg, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	p.origin += len(origins)
	if p.fail != nil {
		return nil, p.fail
	}
	legs := make([]Leg, len(origins))
	for i, origin := range origins {
		legs[i] = dummyLeg(origin, destination)
		legs[i].DistanceMeters += 7 // tells fake answers from the dummy's
		legs[i].Found = !p.lost
	}
	return legs, nil
}
func (p *fakeProvider) Route(_ context.Context, from, to Point) (Leg, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if p.fail != nil {
		return Leg{}, p.fail
	}
	return dummyLeg(from, to), nil
}
func (p *fakeProvider) Calls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

type harness struct {
	t        *testing.T
	database *gorm.DB
	provider *fakeProvider
	registry *Registry
	service  *Service
	clock    time.Time
	logs     []string
	mu       sync.Mutex
}

var limits = Limits{ReuseFor: 5 * time.Minute, MovedMeters: 200, SameResultFor: time.Minute, CustomerLookups: 10, CustomerWindow: 10 * time.Minute}

// newHarness selects a fresh fake provider in maps_provider_setting (the row
// is restored to the dummy when the test ends). Tests in this file do not run
// in parallel: they share the one setting row.
func newHarness(t *testing.T, quota *int) *harness {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	database, sqlDB, err := db.Open(ctx, url)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.ApplyMigrations(ctx, sqlDB); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	name := "fake_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	h := &harness{t: t, database: database, provider: &fakeProvider{name: name}, registry: DefaultRegistry(),
		clock: time.Date(2026, 12, 16, 6, 0, 0, 0, time.UTC)}
	h.registry.Register(name, func(Options) (Provider, error) { return h.provider, nil })
	h.select_(name, quota)
	t.Cleanup(func() {
		if err := database.Exec(`UPDATE maps_provider_setting SET provider = 'dummy', monthly_free_quota = NULL, version = version + 1, changed_by = 'test cleanup', changed_at = now() WHERE id = 1`).Error; err != nil {
			t.Errorf("restore maps provider setting: %v", err)
		}
	})
	events := platformops.NewService(database, config.Platform{EventRetention: time.Hour})
	h.service = NewService(database, h.registry, config.Maps{RequestTimeout: time.Second}, events)
	h.service.now = func() time.Time {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.clock
	}
	h.service.logf = func(format string, args ...any) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.logs = append(h.logs, format)
	}
	if err := h.service.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	return h
}

func (h *harness) select_(name string, quota *int) {
	h.t.Helper()
	if err := h.database.Exec(`UPDATE maps_provider_setting SET provider = ?, monthly_free_quota = ?, version = version + 1, changed_by = 'test', changed_at = now() WHERE id = 1`,
		name, quota).Error; err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) advance(d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.clock = h.clock.Add(d)
}

func (h *harness) usage() (elements, calls, failed int64, alerted bool) {
	h.t.Helper()
	var rows []Usage
	if err := h.database.Raw(`SELECT provider, month, elements, calls, failed_calls, alert_sent_at FROM maps_usage_months WHERE provider = ?`, h.provider.name).Scan(&rows).Error; err != nil {
		h.t.Fatal(err)
	}
	for _, row := range rows {
		elements, calls, failed = elements+row.Elements, calls+row.Calls, failed+row.FailedCalls
		alerted = alerted || row.AlertSentAt != nil
	}
	return
}

var (
	pin   = Point{Latitude: 22.5726, Longitude: 88.4339}
	vanA  = Point{Latitude: 22.5646, Longitude: 88.3517}
	vanB  = Point{Latitude: 22.6000, Longitude: 88.4000}
	cpoID = uuid.New()
)

func request(customer uuid.UUID, fresh bool, vans ...Van) MatrixRequest {
	return MatrixRequest{CPOID: cpoID, CustomerID: customer, Destination: pin, Vans: vans, Fresh: fresh, Limits: limits}
}

func TestProviderSettingConstraints(t *testing.T) {
	h := newHarness(t, nil)
	for _, statement := range []string{
		`INSERT INTO maps_provider_setting (id, provider, version, changed_by, changed_at) VALUES (2, 'dummy', 1, 'x', now())`,
		`UPDATE maps_provider_setting SET provider = 'Bad Name' WHERE id = 1`,
		`UPDATE maps_provider_setting SET monthly_free_quota = 0 WHERE id = 1`,
		`UPDATE maps_provider_setting SET changed_by = ' ' WHERE id = 1`,
	} {
		if err := h.database.Exec(statement).Error; err == nil {
			t.Fatalf("accepted: %s", statement)
		}
	}
}

func TestMatrixReuseRules(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()
	customer := uuid.New()
	a, b := Van{UnitID: uuid.New(), Point: vanA}, Van{UnitID: uuid.New(), Point: vanB}

	first, err := h.service.Matrix(ctx, request(customer, false, a, b))
	if err != nil {
		t.Fatal(err)
	}
	if first.Provider != h.provider.name || first.MayStoreDistance || len(first.Legs) != 2 ||
		first.Legs[0].FromCache || first.Legs[0].UnitID != a.UnitID || first.Legs[1].UnitID != b.UnitID ||
		first.Legs[0].DistanceMeters != dummyLeg(vanA, pin).DistanceMeters+7 {
		t.Fatalf("first answer = %+v", first)
	}
	if h.provider.Calls() != 1 {
		t.Fatalf("calls = %d, want 1 (one matrix call for all vans)", h.provider.Calls())
	}

	// A refresh within 5 minutes reuses both answers: no call.
	h.advance(4 * time.Minute)
	again, err := h.service.Matrix(ctx, request(customer, false, a, b))
	if err != nil || !again.Legs[0].FromCache || !again.Legs[1].FromCache || h.provider.Calls() != 1 {
		t.Fatalf("reuse within 5 min: %+v %v calls %d", again, err, h.provider.Calls())
	}
	// A tap (fresh) after 60 s does not reuse: one call for the tapped van.
	tap, err := h.service.Matrix(ctx, request(customer, true, a))
	if err != nil || tap.Legs[0].FromCache || h.provider.Calls() != 2 {
		t.Fatalf("fresh tap: %+v %v calls %d", tap, err, h.provider.Calls())
	}
	// A second tap within 60 s reuses that fresh answer.
	h.advance(30 * time.Second)
	tap2, err := h.service.Matrix(ctx, request(customer, true, a))
	if err != nil || !tap2.Legs[0].FromCache || h.provider.Calls() != 2 {
		t.Fatalf("tap within 60 s: %+v %v calls %d", tap2, err, h.provider.Calls())
	}
	// Van B moved 150 m: still reused. Van A moved 250 m: looked up again.
	movedA := Van{UnitID: a.UnitID, Point: Point{Latitude: vanA.Latitude + 0.00225, Longitude: vanA.Longitude}}
	movedB := Van{UnitID: b.UnitID, Point: Point{Latitude: vanB.Latitude + 0.00135, Longitude: vanB.Longitude}}
	moved, err := h.service.Matrix(ctx, request(customer, false, movedA, movedB))
	if err != nil || moved.Legs[0].FromCache || !moved.Legs[1].FromCache || h.provider.Calls() != 3 || h.provider.origin != 4 {
		t.Fatalf("moved vans: %+v %v calls %d origins %d", moved, err, h.provider.Calls(), h.provider.origin)
	}
	// After 5 minutes every answer is looked up again.
	h.advance(5 * time.Minute)
	if expired, err := h.service.Matrix(ctx, request(customer, false, movedA, movedB)); err != nil || expired.Legs[0].FromCache || expired.Legs[1].FromCache {
		t.Fatalf("after 5 min: %+v %v", expired, err)
	}
	// A moved pin is a new question for every van.
	other := request(customer, false, movedA, movedB)
	other.Destination = Point{Latitude: pin.Latitude, Longitude: pin.Longitude + 0.0001}
	if moved, err := h.service.Matrix(ctx, other); err != nil || moved.Legs[0].FromCache || moved.Legs[1].FromCache {
		t.Fatalf("moved pin: %+v %v", moved, err)
	}
	// Another CPO never sees this CPO's answers.
	foreign := request(customer, false, movedA)
	foreign.CPOID = uuid.New()
	foreign.Destination = other.Destination
	if answer, err := h.service.Matrix(ctx, foreign); err != nil || answer.Legs[0].FromCache {
		t.Fatalf("other CPO: %+v %v", answer, err)
	}
	elements, calls, failed, alerted := h.usage()
	if calls != int64(h.provider.Calls()) || elements != int64(h.provider.origin) || failed != 0 || alerted {
		t.Fatalf("usage = %d elements %d calls %d failed %v alerted; provider saw %d origins %d calls", elements, calls, failed, alerted, h.provider.origin, h.provider.Calls())
	}

	// No route found: answered, but never cached.
	h.provider.lost = true
	lost := Van{UnitID: uuid.New(), Point: vanB}
	for i := 0; i < 2; i++ {
		answer, err := h.service.Matrix(ctx, request(uuid.New(), false, lost))
		if err != nil || answer.Legs[0].Found || answer.Legs[0].FromCache {
			t.Fatalf("no route %d: %+v %v", i, answer, err)
		}
	}
}

func TestMatrixCustomerLookupCap(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()
	customer := uuid.New()
	var last Van
	for i := 0; i < 10; i++ { // 10 fresh lookups, 30 s apart, each for a new van
		last = Van{UnitID: uuid.New(), Point: vanA}
		if _, err := h.service.Matrix(ctx, request(customer, false, last)); err != nil {
			t.Fatalf("lookup %d: %v", i+1, err)
		}
		h.advance(30 * time.Second)
	}
	// t = 5 min: the 11th fresh lookup within 10 minutes is refused.
	if _, err := h.service.Matrix(ctx, request(customer, false, Van{UnitID: uuid.New(), Point: vanA})); !errors.Is(err, ErrLookupLimit) {
		t.Fatalf("11th fresh lookup in 10 min: %v, want ErrLookupLimit", err)
	}
	// Reused answers never count and still work past the cap.
	if answer, err := h.service.Matrix(ctx, request(customer, false, last)); err != nil || !answer.Legs[0].FromCache {
		t.Fatalf("cached answer past the cap: %+v %v", answer, err)
	}
	// Another customer is not affected.
	if _, err := h.service.Matrix(ctx, request(uuid.New(), false, Van{UnitID: uuid.New(), Point: vanA})); err != nil {
		t.Fatalf("other customer: %v", err)
	}
	// t = 10 min: the first lookup has left the window, one more is allowed,
	// the next is refused again.
	h.advance(5 * time.Minute)
	if _, err := h.service.Matrix(ctx, request(customer, false, Van{UnitID: uuid.New(), Point: vanA})); err != nil {
		t.Fatalf("after the window: %v", err)
	}
	if _, err := h.service.Matrix(ctx, request(customer, false, Van{UnitID: uuid.New(), Point: vanA})); !errors.Is(err, ErrLookupLimit) {
		t.Fatalf("window full again: %v", err)
	}
	if h.provider.Calls() != 12 {
		t.Fatalf("provider calls = %d, want 12", h.provider.Calls())
	}
}

func TestMatrixFailuresAndValidation(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()
	van := Van{UnitID: uuid.New(), Point: vanA}
	h.provider.fail = ErrQuota
	if _, err := h.service.Matrix(ctx, request(uuid.New(), false, van)); !errors.Is(err, ErrQuota) {
		t.Fatalf("provider failure: %v", err)
	}
	if _, err := h.service.Route(ctx, vanA, pin); !errors.Is(err, ErrQuota) {
		t.Fatalf("route failure: %v", err)
	}
	elements, calls, failed, _ := h.usage()
	if elements != 0 || calls != 2 || failed != 2 {
		t.Fatalf("failed usage = %d %d %d", elements, calls, failed)
	}
	h.provider.fail = nil
	route, err := h.service.Route(ctx, vanA, pin)
	if err != nil || route.Provider != h.provider.name || route.DistanceMeters != dummyLeg(vanA, pin).DistanceMeters {
		t.Fatalf("route: %+v %v", route, err)
	}
	if elements, _, _, _ := h.usage(); elements != 1 {
		t.Fatalf("route elements = %d, want 1", elements)
	}

	bad := []MatrixRequest{
		{CPOID: cpoID, CustomerID: uuid.New(), Destination: pin, Vans: []Van{van}},                                            // no limits
		{CPOID: cpoID, CustomerID: uuid.New(), Destination: Point{Latitude: 100}, Vans: []Van{van}, Limits: limits},           // bad pin
		{CPOID: cpoID, CustomerID: uuid.New(), Destination: pin, Limits: limits},                                              // no vans
		{CPOID: cpoID, CustomerID: uuid.New(), Destination: pin, Vans: []Van{{Point: Point{Longitude: 200}}}, Limits: limits}, // bad van
		{CPOID: cpoID, CustomerID: uuid.New(), Destination: pin, Vans: make([]Van, MaxMatrixVans+1), Limits: limits},          // > MaxMatrixVans
	}
	for i, req := range bad {
		if _, err := h.service.Matrix(ctx, req); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("bad request %d: %v", i, err)
		}
	}
	if _, err := h.service.Route(ctx, Point{Latitude: 95}, pin); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("bad route: %v", err)
	}
}

func TestUsageAlertOncePerMonthAt80Percent(t *testing.T) {
	quota := 10
	h := newHarness(t, &quota)
	ctx := context.Background()
	var before int64
	h.database.Raw(`SELECT count(*) FROM platform_events WHERE event_type = ? AND resource_id = ?`, UsageAlertEvent, h.provider.name).Scan(&before)
	vans := []Van{{UnitID: uuid.New(), Point: vanA}, {UnitID: uuid.New(), Point: vanB}}
	alerts := func() int64 {
		var count int64
		h.database.Raw(`SELECT count(*) FROM platform_events WHERE event_type = ? AND resource_id = ?`, UsageAlertEvent, h.provider.name).Scan(&count)
		return count - before
	}
	for i := 0; i < 3; i++ { // 6 elements: below 80%
		if _, err := h.service.Matrix(ctx, request(uuid.New(), true, vans...)); err != nil {
			t.Fatal(err)
		}
		h.advance(2 * time.Minute)
	}
	if alerts() != 0 {
		t.Fatal("alert before 80%")
	}
	if _, err := h.service.Matrix(ctx, request(uuid.New(), true, vans...)); err != nil { // 8 of 10
		t.Fatal(err)
	}
	if alerts() != 1 {
		t.Fatalf("alerts at 80%% = %d, want 1", alerts())
	}
	var data struct {
		Provider string
		Quota    int
		Used     int
		Month    string
	}
	h.database.Raw(`SELECT data->>'provider' AS provider, (data->>'monthly_free_quota')::int AS quota, (data->>'elements_used')::int AS used, data->>'month' AS month
        FROM platform_events WHERE event_type = ? AND resource_id = ? ORDER BY id DESC LIMIT 1`, UsageAlertEvent, h.provider.name).Scan(&data)
	if data.Provider != h.provider.name || data.Quota != 10 || data.Used != 8 || data.Month != "2026-12" {
		t.Fatalf("alert event data = %+v", data)
	}
	h.advance(2 * time.Minute)
	if _, err := h.service.Matrix(ctx, request(uuid.New(), true, vans...)); err != nil { // 12 of 10: quoting continues
		t.Fatalf("quoting must continue past the quota: %v", err)
	}
	if alerts() != 1 {
		t.Fatal("second alert in the same month")
	}
	// A new month starts a new count and a new alert.
	h.advance(16 * 24 * time.Hour)
	for i := 0; i < 4; i++ {
		if _, err := h.service.Matrix(ctx, request(uuid.New(), true, vans...)); err != nil {
			t.Fatal(err)
		}
		h.advance(2 * time.Minute)
	}
	if alerts() != 2 {
		t.Fatalf("alerts after a new month = %d, want 2", alerts())
	}
}

func TestRefreshSwitchesProviderAndSurvivesBadSetting(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()
	if answer, err := h.service.Current(); err != nil || answer.Provider != h.provider.name {
		t.Fatalf("current: %+v %v", answer, err)
	}
	// A provider this build does not have: quotes stop, the server keeps going.
	h.select_("nonexistent_company", nil)
	if err := h.service.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := h.service.Matrix(ctx, request(uuid.New(), false, Van{UnitID: uuid.New(), Point: vanA})); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("unknown provider: %v", err)
	}
	if _, err := h.service.Current(); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("current with unknown provider: %v", err)
	}
	// Back to the dummy: works again, and the dummy warning is logged.
	h.select_(DummyProviderName, nil)
	if err := h.service.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	answer, err := h.service.Matrix(ctx, request(uuid.New(), false, Van{UnitID: uuid.New(), Point: vanA}))
	if err != nil || answer.Provider != DummyProviderName || !answer.MayStoreDistance || answer.Legs[0].DistanceMeters != dummyLeg(vanA, pin).DistanceMeters {
		t.Fatalf("dummy answer: %+v %v", answer, err)
	}
	warned := false
	for _, line := range h.logs {
		warned = warned || strings.Contains(line, "WARNING the dummy provider is live")
	}
	if !warned {
		t.Fatalf("no dummy warning in logs: %v", h.logs)
	}
	// The cache is per provider: the fake's answers are not reused for the dummy.
	if answer.Legs[0].FromCache {
		t.Fatal("dummy reused another provider's answer")
	}
	// Refresh with an unchanged version does nothing.
	logs := len(h.logs)
	if err := h.service.Refresh(ctx); err != nil || len(h.logs) != logs {
		t.Fatalf("unchanged refresh logged again: %v", err)
	}
}

func TestChangeProvider(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()
	now := time.Date(2026, 12, 16, 7, 0, 0, 0, time.UTC)
	// Refused before any call: bad input, unknown provider.
	for i, input := range []ChangeInput{
		{Provider: "dummy", Reason: "x"},
		{Provider: "dummy", ChangedBy: "me"},
		{Provider: "Bad-Name", ChangedBy: "me", Reason: "x"},
		{Provider: "dummy", ChangedBy: "me", Reason: "x", MonthlyFreeQuota: new(int)},
	} {
		if _, err := ChangeProvider(ctx, h.database, h.registry, nil, nil, input, now); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("input %d: %v", i, err)
		}
	}
	if _, err := ChangeProvider(ctx, h.database, h.registry, nil, nil, ChangeInput{Provider: "nonexistent_company", ChangedBy: "me", Reason: "x"}, now); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("unknown provider: %v", err)
	}
	// A failing test call changes nothing (but counts as a failed call).
	h.provider.fail = ErrKey
	h.select_(DummyProviderName, nil)
	if _, err := ChangeProvider(ctx, h.database, h.registry, nil, nil, ChangeInput{Provider: h.provider.name, ChangedBy: "me", Reason: "try"}, now); !errors.Is(err, ErrKey) {
		t.Fatalf("failing test call: %v", err)
	}
	if setting, _ := ReadSetting(h.database); setting.Provider != DummyProviderName {
		t.Fatalf("setting changed after a failed test call: %+v", setting)
	}
	if _, calls, failed, _ := h.usage(); calls != 1 || failed != 1 {
		t.Fatalf("test call usage = %d calls %d failed", calls, failed)
	}
	// A working provider is saved with a change row, version + 1.
	h.provider.fail = nil
	quota := 70000
	before, _ := ReadSetting(h.database)
	result, err := ChangeProvider(ctx, h.database, h.registry, nil, nil, ChangeInput{Provider: " " + strings.ToUpper(h.provider.name) + " ", MonthlyFreeQuota: &quota, ChangedBy: " Anubhab ", Reason: "picked by seniors"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if result.Old.Provider != DummyProviderName || result.New.Provider != h.provider.name || result.New.Version != before.Version+1 ||
		result.TestCallMeters != dummyLeg(TestCallFrom, TestCallTo).DistanceMeters {
		t.Fatalf("change result = %+v", result)
	}
	after, _ := ReadSetting(h.database)
	if after.Provider != h.provider.name || after.MonthlyFreeQuota == nil || *after.MonthlyFreeQuota != 70000 || after.ChangedBy != "Anubhab" || after.Version != before.Version+1 {
		t.Fatalf("saved setting = %+v", after)
	}
	var change struct {
		OldProvider string
		NewProvider string
		Reason      string
		ChangedBy   string
		Meters      int
	}
	h.database.Raw(`SELECT old_provider, new_provider, reason, changed_by, test_call_meters AS meters FROM maps_provider_changes WHERE version = ?`, after.Version).Scan(&change)
	if change.OldProvider != "dummy" || change.NewProvider != h.provider.name || change.Reason != "picked by seniors" || change.ChangedBy != "Anubhab" || change.Meters != result.TestCallMeters {
		t.Fatalf("change row = %+v", change)
	}
	// The running service switches on its next refresh.
	if err := h.service.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if answer, _ := h.service.Current(); answer.Provider != h.provider.name || answer.SettingVersion != after.Version {
		t.Fatalf("service after change: %+v", answer)
	}
	// The same provider and quota again is refused.
	if _, err := ChangeProvider(ctx, h.database, h.registry, nil, nil, ChangeInput{Provider: h.provider.name, MonthlyFreeQuota: &quota, ChangedBy: "me", Reason: "again"}, now); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("no-op change: %v", err)
	}
}

// TestMatrixSplitsCallsButCountsOneLookup: more vans than one provider call
// may carry go out in several calls, but the customer spends one lookup.
func TestMatrixSplitsCallsButCountsOneLookup(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()
	cpoID, customerID := uuid.New(), uuid.New()
	pin := Point{Latitude: 22.5726, Longitude: 88.3639}
	vans := make([]Van, 12)
	for i := range vans {
		vans[i] = Van{UnitID: uuid.New(), Point: Point{Latitude: 22.55 + float64(i)*0.001, Longitude: 88.35}}
	}
	limits := Limits{ReuseFor: 5 * time.Minute, MovedMeters: 200, SameResultFor: time.Minute, CustomerLookups: 1, CustomerWindow: 10 * time.Minute}
	result, err := h.service.Matrix(ctx, MatrixRequest{CPOID: cpoID, CustomerID: customerID, Destination: pin, Vans: vans, Limits: limits})
	if err != nil {
		t.Fatal(err)
	}
	if h.provider.Calls() != 3 || len(result.Legs) != 12 {
		t.Fatalf("calls %d legs %d, want 3 and 12", h.provider.Calls(), len(result.Legs))
	}
	for i, leg := range result.Legs {
		if leg.UnitID != vans[i].UnitID || !leg.Found || leg.DistanceMeters != dummyLeg(vans[i].Point, pin).DistanceMeters+7 {
			t.Fatalf("leg %d out of order or wrong: %+v", i, leg)
		}
	}
	if elements, _, _, _ := h.usage(); elements != 12 {
		t.Fatalf("elements = %d, want 12", elements)
	}
	// The one lookup allowed is spent; a fresh pin is refused, cached vans
	// still answer.
	if _, err := h.service.Matrix(ctx, MatrixRequest{CPOID: cpoID, CustomerID: customerID, Destination: Point{Latitude: 22.6, Longitude: 88.4}, Vans: vans[:1], Limits: limits}); !errors.Is(err, ErrLookupLimit) {
		t.Fatalf("second lookup: %v, want ErrLookupLimit", err)
	}
	if _, err := h.service.Matrix(ctx, MatrixRequest{CPOID: cpoID, CustomerID: customerID, Destination: pin, Vans: vans, Limits: limits}); err != nil {
		t.Fatalf("cached answer: %v", err)
	}
}
