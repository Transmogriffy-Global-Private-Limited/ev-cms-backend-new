// Package cowpricing is CoW Zone pricing and the Roaming policy (CoW slice 8).
//
//   - Price sheet: prices one Zone for one channel, FIXED (walk-up at a
//     parked Unit) or ROAMING (a booked visit). The Zone default sheet is the
//     base; a customer-group override sheet replaces only the price per unit
//     for customers in that group. Prices are immutable versions with an
//     effective_from, so a change can start now or be scheduled, and a later
//     booking can pin the exact version it was sold under. ROAMING is per kWh
//     only, and its Zone default sheet also carries the visit fees (transport
//   - visit) and the straight-line distance slabs (km band -> minimum
//     charge).
//   - Roaming policy: CPO-wide default plus an optional per-Zone override:
//     no-show wait, arrival geofence, safety buffer and whether visit fees are
//     charged on an en-route cancel or a no-show.
//
// Every amount is typed in by the CPO; this package never invents one.
// The existing tariffs table, its resolver and the hub/charger/user-group
// tariff routes are untouched: CoW pricing lives only in cow_* tables.
//
// Every staff method takes an auth.Principal and checks the cow.* permission
// and the CoW grant itself (cow.Authorize), then again inside the write
// transaction after the CPO row lock. The HTTP routes are written by the CPO
// API team from docs/contracts/api/cow-zone-pricing.md. ResolveZonePrice,
// ResolveRoamingPolicy and ZoneReadiness are the internal entry points for
// the later CoW Fixed, quote and booking slices.
//
// Lock order in every write: CPO row (SHARE), Zone (SHARE), then the price
// sheet or policy row (UPDATE).
package cowpricing

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cow"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	StatusActive   = "ACTIVE"
	StatusInactive = "INACTIVE"

	ChannelFixed   = "FIXED"
	ChannelRoaming = "ROAMING"

	minReasonBytes  = 3
	maxReasonBytes  = 1000
	defaultPageSize = 25
	maxPageSize     = 100
	maxVersion      = int64(^uint64(0) >> 1)
)

func apiError(status int, code, message string) *auth.APIError {
	return &auth.APIError{Status: status, Code: code, Message: message}
}

var (
	errForbidden      = apiError(http.StatusForbidden, "forbidden", "You do not have access to this operation.")
	errInternal       = apiError(http.StatusInternalServerError, "internal_error", "The request could not be completed.")
	errMissingVersion = apiError(http.StatusBadRequest, "invalid_expected_version", "A positive expected_version is required.")
	errCursor         = apiError(http.StatusBadRequest, "invalid_cursor", "The cursor is invalid.")
	errLimit          = apiError(http.StatusBadRequest, "invalid_limit", "limit must be between 1 and 100.")
	errVersionExhaust = apiError(http.StatusConflict, "version_exhausted", "The record version cannot be advanced.")
	errZoneNotFound   = apiError(http.StatusNotFound, "zone_not_found", "The zone was not found.")
	errInvalidStatus  = apiError(http.StatusBadRequest, "invalid_status", "status must be ACTIVE or INACTIVE.")
)

type Service struct {
	database *gorm.DB
	now      func() time.Time
}

func NewService(database *gorm.DB) *Service {
	return &Service{database: database, now: func() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }}
}

// authorize is the read-path gate: permission plus CoW grant.
func (service *Service) authorize(ctx context.Context, principal auth.Principal, permission string) (uuid.UUID, error) {
	if service == nil || service.database == nil {
		return uuid.Nil, errInternal
	}
	if err := cow.Authorize(ctx, service.database, principal, permission); err != nil {
		return uuid.Nil, err
	}
	return *principal.CPOID, nil
}

// write runs one staff change: permission check, transaction, CPO row SHARE
// lock with the CoW grant proven inside it, permission recheck, then apply.
func (service *Service) write(ctx context.Context, principal auth.Principal, permission string, apply func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error) error {
	cpoID, err := service.authorize(ctx, principal, permission)
	if err != nil {
		return err
	}
	now := service.now()
	err = service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		ok, err := lockCowCPO(tx, cpoID)
		if err != nil {
			return err
		}
		if !ok {
			return errForbidden
		}
		if err := cow.Authorize(ctx, tx, principal, permission); err != nil {
			return err
		}
		return apply(tx, cpoID, now)
	})
	return asAPIError(err)
}

// lockCowCPO takes the CPO row SHARE lock and proves the CPO is ACTIVE with
// the CoW grant enabled (same statement as cowfleet and driverduty).
func lockCowCPO(tx *gorm.DB, cpoID uuid.UUID) (bool, error) {
	var ids []uuid.UUID
	err := tx.Raw(`SELECT c.id FROM cpos c
        JOIN cpo_module_entitlements e ON e.cpo_id = c.id AND e.module_key = 'cow' AND e.enabled
        WHERE c.id = ? AND c.status = ? FOR SHARE OF c`, cpoID, string(constants.CPOStatusActive)).Scan(&ids).Error
	if err != nil {
		return false, fmt.Errorf("lock CoW CPO: %w", err)
	}
	return len(ids) == 1, nil
}

// zoneRef is the part of cow_zones this package reads.
type zoneRef struct {
	ID      uuid.UUID `gorm:"column:id;type:uuid;primaryKey"`
	CPOID   uuid.UUID `gorm:"column:cpo_id;type:uuid"`
	Name    string    `gorm:"column:name"`
	State   string    `gorm:"column:state"`
	GSTID   uuid.UUID `gorm:"column:gst_id;type:uuid"`
	Status  string    `gorm:"column:status"`
	Version int64     `gorm:"column:version"`
}

func (zoneRef) TableName() string { return "cow_zones" }

// lockZoneShare proves the Zone belongs to the CPO and keeps it from being
// changed under the write. Any Zone status may be priced.
func lockZoneShare(tx *gorm.DB, cpoID, zoneID uuid.UUID) (zoneRef, error) {
	var rows []zoneRef
	if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("cpo_id = ? AND id = ?", cpoID, zoneID).Find(&rows).Error; err != nil {
		return zoneRef{}, fmt.Errorf("lock zone: %w", err)
	}
	if len(rows) != 1 {
		return zoneRef{}, errZoneNotFound
	}
	return rows[0], nil
}

func loadZone(database *gorm.DB, cpoID, zoneID uuid.UUID) (zoneRef, error) {
	var rows []zoneRef
	if err := database.Where("cpo_id = ? AND id = ?", cpoID, zoneID).Find(&rows).Error; err != nil {
		return zoneRef{}, fmt.Errorf("load zone: %w", err)
	}
	if len(rows) != 1 {
		return zoneRef{}, errZoneNotFound
	}
	return rows[0], nil
}

func writeAudit(tx *gorm.DB, cpoID uuid.UUID, userID uuid.UUID, action, entity string, entityID uuid.UUID, details models.JSONB, now time.Time) error {
	actor := userID
	record := models.AuditLog{ID: uuid.New(), CPOID: &cpoID, UserID: &actor, Action: action, Entity: entity, EntityID: &entityID, Details: details, CreatedAt: now}
	if err := tx.Create(&record).Error; err != nil {
		return fmt.Errorf("audit %s: %w", entity, err)
	}
	return nil
}

func expectedVersion(value *int64) (int64, error) {
	if value == nil || *value < 1 {
		return 0, errMissingVersion
	}
	return *value, nil
}

func nextVersion(current int64) (int64, error) {
	if current >= maxVersion {
		return 0, errVersionExhaust
	}
	return current + 1, nil
}

func normalizeReason(value string, required bool) (*string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		if required {
			return nil, apiError(http.StatusBadRequest, "invalid_reason", "A reason of 3 to 1000 bytes is required.")
		}
		return nil, nil
	}
	if len(value) < minReasonBytes || len(value) > maxReasonBytes || !utf8.ValidString(value) {
		return nil, apiError(http.StatusBadRequest, "invalid_reason", "A reason must contain 3 to 1000 UTF-8 bytes.")
	}
	return &value, nil
}

func asAPIError(err error) error {
	var apiErr *auth.APIError
	if errors.As(err, &apiErr) {
		return apiErr
	}
	return err
}

func requireContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func pageLimit(limit int) (int, error) {
	if limit == 0 {
		return defaultPageSize, nil
	}
	if limit < 1 || limit > maxPageSize {
		return 0, errLimit
	}
	return limit, nil
}

// pgConstraint returns the SQLSTATE and violated constraint name, if any.
func pgConstraint(err error) (string, string) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code, pgErr.ConstraintName
	}
	return "", ""
}

// Version cursors page history newest first: base64url("v<version>").
func encodeVersionCursor(version int64) *string {
	value := base64.RawURLEncoding.EncodeToString([]byte("v" + strconv.FormatInt(version, 10)))
	return &value
}

func decodeVersionCursor(value string) (int64, bool, error) {
	if value == "" {
		return 0, false, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || len(raw) < 2 || raw[0] != 'v' {
		return 0, false, errCursor
	}
	version, err := strconv.ParseInt(string(raw[1:]), 10, 64)
	if err != nil || version < 1 {
		return 0, false, errCursor
	}
	return version, true, nil
}

func ptr[T any](value T) *T { return &value }
