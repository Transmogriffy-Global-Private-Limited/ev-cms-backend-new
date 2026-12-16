package maps

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

// Test-call points for a provider change: two fixed points in Kolkata
// (Esplanade to Salt Lake Sector V, about 8.5 km in a straight line).
var (
	TestCallFrom = Point{Latitude: 22.5646, Longitude: 88.3517}
	TestCallTo   = Point{Latitude: 22.5726, Longitude: 88.4339}
)

// ChangeInput is one provider change made with cmd/maps-provider.
type ChangeInput struct {
	Provider         string
	MonthlyFreeQuota *int
	ChangedBy        string
	Reason           string
}

// ChangeResult reports the saved change.
type ChangeResult struct {
	Old            Setting
	New            Setting
	TestCallMeters int
}

// ChangeProvider test-calls the new provider with one route and, only if it
// answers with a road distance, saves it as the provider (version + 1) with a
// change row in one transaction. Running servers switch on their next
// refresh (at most RefreshEvery later). Quotes already made keep the
// provider recorded on them. The test call counts toward the new provider's
// usage; if that call alone reaches the 80% mark, the alert shows only as a
// log line of this command (no platform event).
func ChangeProvider(ctx context.Context, database *gorm.DB, registry *Registry, keys map[string]string, client *HTTPClient, input ChangeInput, now time.Time) (ChangeResult, error) {
	input.Provider = strings.ToLower(strings.TrimSpace(input.Provider))
	input.ChangedBy = strings.TrimSpace(input.ChangedBy)
	input.Reason = strings.TrimSpace(input.Reason)
	switch {
	case !validProviderName(input.Provider):
		return ChangeResult{}, fmt.Errorf("%w: provider name must be 2-40 lower-case letters, digits or _", ErrInvalidRequest)
	case input.MonthlyFreeQuota != nil && *input.MonthlyFreeQuota < 1:
		return ChangeResult{}, fmt.Errorf("%w: monthly free quota must be at least 1 (leave it out for none)", ErrInvalidRequest)
	case input.ChangedBy == "" || len(input.ChangedBy) > 100:
		return ChangeResult{}, fmt.Errorf("%w: who made the change is required (at most 100 characters)", ErrInvalidRequest)
	case input.Reason == "" || len(input.Reason) > 500:
		return ChangeResult{}, fmt.Errorf("%w: a reason is required (at most 500 characters)", ErrInvalidRequest)
	}
	if current, err := ReadSetting(database.WithContext(ctx)); err != nil {
		return ChangeResult{}, err
	} else if current.Provider == input.Provider && sameQuota(current.MonthlyFreeQuota, input.MonthlyFreeQuota) {
		return ChangeResult{}, fmt.Errorf("%w: provider %q with this quota is already selected", ErrInvalidRequest, input.Provider)
	}
	provider, err := registry.New(input.Provider, keys, client)
	if err != nil {
		return ChangeResult{}, err
	}
	leg, callErr := provider.Route(ctx, TestCallFrom, TestCallTo)
	if callErr == nil && (!leg.Found || leg.DistanceMeters <= 0) {
		callErr = fmt.Errorf("%w: the test route found no road distance", ErrUnavailable)
	}
	usage := &Service{database: database, now: func() time.Time { return now }, logf: func(string, ...any) {}}
	if err := usage.recordUsage(ctx, &active{provider: provider, setting: Setting{Provider: input.Provider, MonthlyFreeQuota: input.MonthlyFreeQuota}}, 1, callErr); err != nil {
		return ChangeResult{}, err
	}
	if callErr != nil {
		return ChangeResult{}, fmt.Errorf("test call to %q failed, nothing changed: %w", input.Provider, callErr)
	}

	var result ChangeResult
	err = database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var rows []Setting
		if err := tx.Raw(`SELECT provider, monthly_free_quota, version, changed_by, changed_at FROM maps_provider_setting WHERE id = 1 FOR UPDATE`).
			Scan(&rows).Error; err != nil {
			return fmt.Errorf("lock maps provider setting: %w", err)
		}
		if len(rows) != 1 {
			return errors.New("lock maps provider setting: row missing")
		}
		old := rows[0]
		if old.Provider == input.Provider && sameQuota(old.MonthlyFreeQuota, input.MonthlyFreeQuota) {
			return fmt.Errorf("%w: provider %q with this quota is already selected", ErrInvalidRequest, input.Provider)
		}
		next := Setting{Provider: input.Provider, MonthlyFreeQuota: input.MonthlyFreeQuota, Version: old.Version + 1, ChangedBy: input.ChangedBy, ChangedAt: now}
		if err := tx.Exec(`INSERT INTO maps_provider_changes (version, old_provider, new_provider, old_monthly_free_quota, new_monthly_free_quota, changed_by, reason, test_call_meters, changed_at)
            VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			next.Version, old.Provider, next.Provider, old.MonthlyFreeQuota, next.MonthlyFreeQuota, next.ChangedBy, input.Reason, leg.DistanceMeters, now).Error; err != nil {
			return fmt.Errorf("record maps provider change: %w", err)
		}
		if err := tx.Exec(`UPDATE maps_provider_setting SET provider = ?, monthly_free_quota = ?, version = ?, changed_by = ?, changed_at = ? WHERE id = 1`,
			next.Provider, next.MonthlyFreeQuota, next.Version, next.ChangedBy, now).Error; err != nil {
			return fmt.Errorf("save maps provider setting: %w", err)
		}
		result = ChangeResult{Old: old, New: next, TestCallMeters: leg.DistanceMeters}
		return nil
	})
	return result, err
}

func sameQuota(a, b *int) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// Usage is one maps_usage_months row.
type Usage struct {
	Provider    string     `gorm:"column:provider"`
	Month       time.Time  `gorm:"column:month"`
	Elements    int64      `gorm:"column:elements"`
	Calls       int64      `gorm:"column:calls"`
	FailedCalls int64      `gorm:"column:failed_calls"`
	AlertSentAt *time.Time `gorm:"column:alert_sent_at"`
}

// RecentUsage returns the usage rows of the given number of UTC calendar
// months up to now's month, newest first.
func RecentUsage(ctx context.Context, database *gorm.DB, now time.Time, months int) ([]Usage, error) {
	now = now.UTC()
	since := time.Date(now.Year(), now.Month()-time.Month(months-1), 1, 0, 0, 0, 0, time.UTC)
	var rows []Usage
	if err := database.WithContext(ctx).Raw(`SELECT provider, month, elements, calls, failed_calls, alert_sent_at FROM maps_usage_months
        WHERE month >= ? ORDER BY month DESC, provider`, since).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("read maps usage: %w", err)
	}
	return rows, nil
}
