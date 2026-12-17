package maps

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/platformops"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// RefreshEvery is how often the running server re-reads the provider
// setting, so a change made with cmd/maps-provider needs no restart.
const RefreshEvery = 30 * time.Second

// AlertShare is the share of the monthly free quota at which one SuperAdmin
// platform event (UsageAlertEvent) is raised per provider and month. Quoting
// continues past it (rule 28).
const (
	AlertSharePercent = 80
	UsageAlertEvent   = "maps.usage_alert"
)

// MaxMatrixVans is the most vans one Matrix request may name. The plug
// splits them into as many provider calls as the provider's MaxOrigins
// needs; the request still counts as one customer lookup.
const MaxMatrixVans = 200

// cacheMaxEntries bounds the in-memory reuse cache (one entry per van).
const cacheMaxEntries = 10000

// Setting is the maps_provider_setting row.
type Setting struct {
	Provider         string    `gorm:"column:provider"`
	MonthlyFreeQuota *int      `gorm:"column:monthly_free_quota"`
	Version          int64     `gorm:"column:version"`
	ChangedBy        string    `gorm:"column:changed_by"`
	ChangedAt        time.Time `gorm:"column:changed_at"`
}

// EventEmitter is the SuperAdmin platform event writer (platformops).
type EventEmitter interface {
	Emit(tx *gorm.DB, input platformops.EventInput) (models.PlatformEvent, error)
}

// Limits are the rule 28 economy settings, passed in by the caller (they are
// CPO settings with code defaults in the ROAMING settings).
type Limits struct {
	// ReuseFor: a van's answer is reused this long unless the van moved more
	// than MovedMeters or the pin moved (default 5 minutes).
	ReuseFor time.Duration
	// MovedMeters: how far a van may move before its answer is stale
	// (default 200 m).
	MovedMeters float64
	// SameResultFor: even a fresh re-check (a tap) reuses an answer for the
	// same van and pin younger than this (default 60 seconds).
	SameResultFor time.Duration
	// CustomerLookups fresh lookups are allowed per customer per
	// CustomerWindow (defaults 10 per 10 minutes).
	CustomerLookups int
	CustomerWindow  time.Duration
}

func (limits Limits) valid() bool {
	return limits.ReuseFor > 0 && limits.MovedMeters >= 0 && limits.SameResultFor > 0 &&
		limits.SameResultFor <= limits.ReuseFor && limits.CustomerLookups > 0 && limits.CustomerWindow > 0
}

// Van is one origin of a matrix request.
type Van struct {
	UnitID uuid.UUID
	Point  Point
}

// MatrixRequest asks road legs from each van to the customer's pin.
type MatrixRequest struct {
	CPOID       uuid.UUID
	CustomerID  uuid.UUID
	Destination Point
	Vans        []Van
	// Fresh is the one fresh re-check at a tap (rule 28): only answers
	// younger than Limits.SameResultFor are reused.
	Fresh bool
	// Office marks a lookup made by CPO staff (office assign): it does not
	// count toward the customer's lookup limit. Cache reuse and the
	// provider's own limits still apply.
	Office bool
	Limits Limits
}

// VanLeg is one van's answer.
type VanLeg struct {
	UnitID uuid.UUID
	Leg
	FromCache  bool
	LookedUpAt time.Time
}

// Answer identifies the provider that produced a result. Every quote and
// booking records it, so a dummy or older provider's distance is never
// mistaken for another's.
type Answer struct {
	Provider         string
	SettingVersion   int64
	MayStoreDistance bool
}

// MatrixResult holds one VanLeg per requested van, in request order.
type MatrixResult struct {
	Answer
	Legs []VanLeg
}

// RouteResult is a single road leg.
type RouteResult struct {
	Answer
	Leg
	LookedUpAt time.Time
}

type active struct {
	provider Provider
	setting  Setting
}

type cacheKey struct {
	provider string
	cpoID    uuid.UUID
	unitID   uuid.UUID
}

type cacheEntry struct {
	van         Point
	destination Point
	leg         Leg
	at          time.Time
}

type customerKey struct {
	cpoID      uuid.UUID
	customerID uuid.UUID
}

// Service is the maps plug the rest of the backend calls.
type Service struct {
	database *gorm.DB
	registry *Registry
	keys     map[string]string
	client   *HTTPClient
	events   EventEmitter
	now      func() time.Time
	logf     func(format string, args ...any)

	mu        sync.Mutex
	current   *active
	version   int64 // version of the last setting read, usable or not
	setupErr  error
	cache     map[cacheKey]cacheEntry
	lookups   map[customerKey][]time.Time
	refreshMu sync.Mutex
}

// NewService builds the plug with the adapters of registry (normally
// DefaultRegistry) and the key slots and timeout of cfg. events may be nil
// (no usage alert event, only the log line).
func NewService(database *gorm.DB, registry *Registry, cfg config.Maps, events EventEmitter) *Service {
	return &Service{
		database: database, registry: registry, keys: cfg.APIKeys, client: NewHTTPClient(cfg.RequestTimeout),
		events: events, now: time.Now, logf: log.Printf,
		cache: map[cacheKey]cacheEntry{}, lookups: map[customerKey][]time.Time{},
	}
}

// Refresh re-reads the setting and switches provider when its version
// changed. An unknown provider or a missing key leaves the plug unusable
// (every call answers ErrNotConfigured) and is logged; a new setting version
// or a restart with the key fixes it. It returns an error only when the
// database read fails (the provider in use is then kept).
func (service *Service) Refresh(ctx context.Context) error {
	service.refreshMu.Lock()
	defer service.refreshMu.Unlock()
	setting, err := ReadSetting(service.database.WithContext(ctx))
	if err != nil {
		return err
	}
	service.mu.Lock()
	unchanged := service.version == setting.Version && (service.current != nil || service.setupErr != nil)
	service.mu.Unlock()
	if unchanged {
		return nil
	}
	provider, buildErr := service.registry.New(setting.Provider, service.keys, service.client)
	service.mu.Lock()
	defer service.mu.Unlock()
	service.version = setting.Version
	if buildErr != nil {
		service.current, service.setupErr = nil, buildErr
		service.logf("maps: provider %q (setting version %d) is unusable: %v; ROAMING quotes are unavailable until it is fixed", setting.Provider, setting.Version, buildErr)
		return nil
	}
	service.current, service.setupErr = &active{provider: provider, setting: setting}, nil
	service.logf("maps: provider is now %q (setting version %d)", setting.Provider, setting.Version)
	if setting.Provider == DummyProviderName {
		service.logf("maps: WARNING the dummy provider is live: ROAMING distances are straight line x %.1f at %.0f km/h, not real road distances", DummyRoadFactor, DummySpeedKMH)
	}
	return nil
}

// RunRefresh calls Refresh every interval until ctx ends. It is a light
// background read, not a supervised worker (no heartbeat row).
func (service *Service) RunRefresh(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := service.Refresh(ctx); err != nil && ctx.Err() == nil {
				service.logf("maps: read provider setting: %v", err)
			}
		}
	}
}

// Current returns the provider in use, or ErrNotConfigured.
func (service *Service) Current() (Answer, error) {
	current, err := service.active()
	if err != nil {
		return Answer{}, err
	}
	return answerOf(current), nil
}

func (service *Service) active() (*active, error) {
	service.mu.Lock()
	defer service.mu.Unlock()
	if service.current == nil {
		if service.setupErr != nil {
			return nil, service.setupErr
		}
		return nil, fmt.Errorf("%w: provider setting not loaded", ErrNotConfigured)
	}
	return service.current, nil
}

func answerOf(current *active) Answer {
	return Answer{Provider: current.provider.Name(), SettingVersion: current.setting.Version, MayStoreDistance: current.provider.MayStoreDistance()}
}

// Matrix returns road legs from each van to the destination (rule 28):
// answers are reused per van while young enough and neither the van (more
// than Limits.MovedMeters) nor the pin moved; the rest go to the provider in
// one call, which counts as one of the customer's fresh lookups.
func (service *Service) Matrix(ctx context.Context, request MatrixRequest) (MatrixResult, error) {
	if !request.Limits.valid() {
		return MatrixResult{}, invalidRequest("limits are not set")
	}
	if !request.Destination.Valid() {
		return MatrixResult{}, invalidRequest("destination is not a valid position")
	}
	if len(request.Vans) == 0 {
		return MatrixResult{}, invalidRequest("no vans")
	}
	for _, van := range request.Vans {
		if !van.Point.Valid() {
			return MatrixResult{}, invalidRequest("a van position is not valid")
		}
	}
	current, err := service.active()
	if err != nil {
		return MatrixResult{}, err
	}
	if len(request.Vans) > MaxMatrixVans {
		return MatrixResult{}, invalidRequest("too many vans for one lookup (%d, at most %d)", len(request.Vans), MaxMatrixVans)
	}
	name := current.provider.Name()
	now := service.now()
	maxAge := request.Limits.ReuseFor
	if request.Fresh {
		maxAge = request.Limits.SameResultFor
	}

	result := MatrixResult{Answer: answerOf(current), Legs: make([]VanLeg, len(request.Vans))}
	var missing []int
	service.mu.Lock()
	for i, van := range request.Vans {
		entry, ok := service.cache[cacheKey{provider: name, cpoID: request.CPOID, unitID: van.UnitID}]
		if ok && now.Sub(entry.at) < maxAge && samePin(entry.destination, request.Destination) &&
			StraightLineMeters(entry.van, van.Point) <= request.Limits.MovedMeters {
			result.Legs[i] = VanLeg{UnitID: van.UnitID, Leg: entry.leg, FromCache: true, LookedUpAt: entry.at}
			continue
		}
		missing = append(missing, i)
	}
	if len(missing) == 0 {
		service.mu.Unlock()
		return result, nil
	}
	if !request.Office && !service.takeLookupLocked(customerKey{cpoID: request.CPOID, customerID: request.CustomerID}, now, request.Limits) {
		service.mu.Unlock()
		return MatrixResult{}, ErrLookupLimit
	}
	service.mu.Unlock()

	// One customer lookup may need several provider calls when there are
	// more vans than one call may carry; it still counts as one lookup.
	legs := make([]Leg, 0, len(missing))
	for start := 0; start < len(missing); start += current.provider.MaxOrigins() {
		end := min(start+current.provider.MaxOrigins(), len(missing))
		origins := make([]Point, 0, end-start)
		for _, i := range missing[start:end] {
			origins = append(origins, request.Vans[i].Point)
		}
		batch, callErr := current.provider.Matrix(ctx, origins, request.Destination)
		if callErr == nil && len(batch) != len(origins) {
			callErr = fmt.Errorf("%w: %d answers for %d vans", ErrUnavailable, len(batch), len(origins))
		}
		if err := service.recordUsage(ctx, current, len(origins), callErr); err != nil {
			return MatrixResult{}, err
		}
		if callErr != nil {
			return MatrixResult{}, callErr
		}
		legs = append(legs, batch...)
	}
	service.mu.Lock()
	defer service.mu.Unlock()
	service.pruneCacheLocked(now, request.Limits.ReuseFor)
	for j, i := range missing {
		van := request.Vans[i]
		result.Legs[i] = VanLeg{UnitID: van.UnitID, Leg: legs[j], LookedUpAt: now}
		if legs[j].Found {
			service.cache[cacheKey{provider: name, cpoID: request.CPOID, unitID: van.UnitID}] = cacheEntry{
				van: van.Point, destination: request.Destination, leg: legs[j], at: now,
			}
		}
	}
	return result, nil
}

// Route returns one road leg (en-route cancel, rule 11). It is never cached
// and is not a customer lookup; it counts toward provider usage.
func (service *Service) Route(ctx context.Context, from, to Point) (RouteResult, error) {
	if !from.Valid() || !to.Valid() {
		return RouteResult{}, invalidRequest("a route point is not a valid position")
	}
	current, err := service.active()
	if err != nil {
		return RouteResult{}, err
	}
	now := service.now()
	leg, callErr := current.provider.Route(ctx, from, to)
	if err := service.recordUsage(ctx, current, 1, callErr); err != nil {
		return RouteResult{}, err
	}
	if callErr != nil {
		return RouteResult{}, callErr
	}
	return RouteResult{Answer: answerOf(current), Leg: leg, LookedUpAt: now}, nil
}

// samePin: a pin that moved at all is a new pin (1 m absorbs float noise).
func samePin(a, b Point) bool { return StraightLineMeters(a, b) < 1 }

// takeLookupLocked counts one fresh lookup for the customer, or refuses when
// the window is full. Callers hold service.mu.
func (service *Service) takeLookupLocked(key customerKey, now time.Time, limits Limits) bool {
	recent := service.lookups[key][:0]
	for _, at := range service.lookups[key] {
		if now.Sub(at) < limits.CustomerWindow {
			recent = append(recent, at)
		}
	}
	if len(recent) >= limits.CustomerLookups {
		service.lookups[key] = recent
		return false
	}
	service.lookups[key] = append(recent, now)
	if len(service.lookups) > cacheMaxEntries {
		for other, times := range service.lookups {
			if len(times) == 0 || now.Sub(times[len(times)-1]) >= limits.CustomerWindow {
				delete(service.lookups, other)
			}
		}
	}
	return true
}

// pruneCacheLocked drops expired answers once the cache is full, and the
// oldest ones if it is still full. Callers hold service.mu.
func (service *Service) pruneCacheLocked(now time.Time, reuseFor time.Duration) {
	if len(service.cache) < cacheMaxEntries {
		return
	}
	for key, entry := range service.cache {
		if now.Sub(entry.at) >= reuseFor {
			delete(service.cache, key)
		}
	}
	for key := range service.cache {
		if len(service.cache) < cacheMaxEntries {
			break
		}
		delete(service.cache, key)
	}
}

// recordUsage adds one call to this month's counters and raises the 80%
// alert once. A failed call counts as a failed call and no elements.
func (service *Service) recordUsage(ctx context.Context, current *active, elements int, callErr error) error {
	now := service.now().UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	name := current.provider.Name()
	failed := 0
	if callErr != nil {
		elements, failed = 0, 1
	}
	var alert *usageAlert
	err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var used int64
		if err := tx.Raw(`INSERT INTO maps_usage_months (provider, month, elements, calls, failed_calls, updated_at)
            VALUES (?, ?, ?, 1, ?, ?)
            ON CONFLICT (provider, month) DO UPDATE SET
                elements = maps_usage_months.elements + EXCLUDED.elements,
                calls = maps_usage_months.calls + 1,
                failed_calls = maps_usage_months.failed_calls + EXCLUDED.failed_calls,
                updated_at = EXCLUDED.updated_at
            RETURNING elements`, name, month, elements, failed, now).Scan(&used).Error; err != nil {
			return fmt.Errorf("count maps usage: %w", err)
		}
		quota := current.setting.MonthlyFreeQuota
		if quota == nil || used*100 < int64(*quota)*AlertSharePercent {
			return nil
		}
		result := tx.Exec(`UPDATE maps_usage_months SET alert_sent_at = ? WHERE provider = ? AND month = ? AND alert_sent_at IS NULL`, now, name, month)
		if result.Error != nil {
			return fmt.Errorf("mark maps usage alert: %w", result.Error)
		}
		if result.RowsAffected == 0 {
			return nil
		}
		alert = &usageAlert{provider: name, month: month, used: used, quota: *quota}
		if service.events == nil {
			return nil
		}
		resource := name
		_, err := service.events.Emit(tx, platformops.EventInput{
			Type: UsageAlertEvent, ResourceType: "MAPS_PROVIDER", ResourceID: &resource,
			Data: models.JSONB{
				"provider": name, "month": month.Format("2006-01"), "elements_used": used,
				"monthly_free_quota": *quota, "alert_percent": AlertSharePercent,
			},
		})
		return err
	})
	if err != nil {
		return err
	}
	if alert != nil {
		service.logf("maps: ALERT provider %q used %d of %d free lookups in %s (%d%% alert); quoting continues",
			alert.provider, alert.used, alert.quota, alert.month.Format("2006-01"), AlertSharePercent)
	}
	return nil
}

type usageAlert struct {
	provider string
	month    time.Time
	used     int64
	quota    int
}

// ReadSetting loads the maps_provider_setting row.
func ReadSetting(database *gorm.DB) (Setting, error) {
	var rows []Setting
	if err := database.Raw(`SELECT provider, monthly_free_quota, version, changed_by, changed_at FROM maps_provider_setting WHERE id = 1`).
		Scan(&rows).Error; err != nil {
		return Setting{}, fmt.Errorf("read maps provider setting: %w", err)
	}
	if len(rows) != 1 {
		return Setting{}, errors.New("read maps provider setting: row missing")
	}
	return rows[0], nil
}
