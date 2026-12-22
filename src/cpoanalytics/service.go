// Package cpoanalytics answers a CPO's own numbers: money, energy, charges,
// chargers, uptime, customers and vans, and makes the CSV files of the same
// facts (downloads.go). It only reads, except that a download is logged. Every
// view checks the analytics.read permission, a download reports.download, and
// reads one CPO.
//
// Two definitions are shared by all of it (facts.go): money earned is what
// customers' wallets paid for charges and van bookings, on the day it was
// taken; a charge counts on the day its bill was taken. Days are Indian
// days (period.go).
package cpoanalytics

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

var errForbidden = apiError(http.StatusForbidden, "cpo_permission_denied", "You do not have permission to view analytics.")

// Service answers the analytics views.
type Service struct {
	database *gorm.DB
	now      func() time.Time
	// downloads holds one token per file being made.
	downloads chan struct{}
	// maxRows is the most rows a file may have.
	maxRows int
}

func NewService(database *gorm.DB) *Service {
	return &Service{database: database, now: func() time.Time { return time.Now().UTC() },
		downloads: make(chan struct{}, maxDownloadsAtOnce), maxRows: maxDownloadRows}
}

// viewer is a signed-in staff member who may see analytics.
type viewer struct {
	cpoID uuid.UUID
	// names: also holds customers.read, so customer names may be shown.
	names bool
	// drivers: also holds cow.drivers.read, so Driver names may be shown.
	drivers bool
}

func (service *Service) authorize(ctx context.Context, principal auth.Principal) (viewer, error) {
	return service.authorizeFor(ctx, principal, cpopermissions.AnalyticsRead, errForbidden)
}

func (service *Service) authorizeFor(ctx context.Context, principal auth.Principal, permission string, errForbidden error) (viewer, error) {
	if principal.Scope != constants.AuthScopeCPO || principal.CPOID == nil || *principal.CPOID == uuid.Nil {
		return viewer{}, errForbidden
	}
	access, allowed, err := auth.EvaluateCPOPermission(ctx, service.database.WithContext(ctx), principal, permission)
	if err != nil {
		return viewer{}, auth.CPOAuthorizationError(err)
	}
	if !allowed {
		return viewer{}, errForbidden
	}
	return viewer{cpoID: *principal.CPOID, names: slices.Contains(access.Effective, cpopermissions.CustomersRead),
		drivers: slices.Contains(access.Effective, cpopermissions.CowDriversRead)}, nil
}

func money(value decimal.Decimal) string { return value.StringFixed(2) }
func kwh(value decimal.Decimal) string   { return value.StringFixed(3) }

// utc shows a moment in UTC, like every other time these views answer.
func utc(at *time.Time) *time.Time {
	if at == nil {
		return nil
	}
	value := at.UTC()
	return &value
}

func cowEnabled(database *gorm.DB, cpoID uuid.UUID) (bool, error) {
	var enabled bool
	if err := database.Raw(`SELECT EXISTS (SELECT 1 FROM cpo_module_entitlements WHERE cpo_id = ? AND module_key = 'cow' AND enabled)`, cpoID).Row().Scan(&enabled); err != nil {
		return false, fmt.Errorf("read cow module: %w", err)
	}
	return enabled, nil
}
