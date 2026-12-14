// Package cowfleet is the CoW fleet and Zone plane (CoW slice 5).
//
//   - Zone: a CPO-drawn circle (center + radius) with its own GST profile.
//     Every change is kept as a version in cow_zone_versions. Zones may
//     overlap; a point inside several ACTIVE Zones belongs to the smallest.
//   - Service vehicle: a van (registration, make, model, validity dates).
//   - Unit: one van + one mobile charger + battery capacity. Putting a charger
//     into a live Unit makes it MOBILE (chargers.deployment_mode), which keeps
//     it off hubs and away from customers. Every Unit change is kept in
//     cow_unit_history. A Unit may be assigned to one ACTIVE Zone in FIXED or
//     ROAMING mode.
//
// Every method here is CPO-staff machinery: it takes an auth.Principal and
// checks the cow.* permission and the CoW grant itself (cow.Authorize), then
// again inside the write transaction after the CPO row lock. The HTTP routes
// are written by the CPO API team from docs/contracts/api/cow-fleet-zones.md.
//
// Lock order in every write: CPO row (SHARE), then Zone (zone writes) or
// Unit, Zone (SHARE), vehicle, charger (Unit writes). Zone deactivation counts
// live Units after its Zone lock, so it cannot race a Zone assignment.
package cowfleet

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cow"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/liveops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

const (
	StatusActive      = "ACTIVE"
	StatusInactive    = "INACTIVE"
	StatusMaintenance = "MAINTENANCE"
	StatusRetired     = "RETIRED"

	ModeFixed   = "FIXED"
	ModeRoaming = "ROAMING"

	DeploymentFixed  = "FIXED"
	DeploymentMobile = "MOBILE"

	MinRadiusMeters = 100
	MaxRadiusMeters = 200000

	minReasonBytes  = 3
	maxReasonBytes  = 1000
	defaultPageSize = 25
	maxPageSize     = 100
	maxQueryBytes   = 200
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
	errQuery          = apiError(http.StatusBadRequest, "invalid_query", "q must be at most 200 bytes.")
	errVersionExhaust = apiError(http.StatusConflict, "version_exhausted", "The record version cannot be advanced.")
)

type Service struct {
	database *gorm.DB
	now      func() time.Time
	// live is the HAL live charger state for the FIXED-duty view's connector
	// status (SetLiveStatus); nil shows UNKNOWN.
	live *liveops.Service
	// notifier publishes Driver and office messages; nil publishes nothing.
	notifier *notify.Publisher
}

// WithNotifier makes the service publish Driver and office messages.
func (service *Service) WithNotifier(notifier *notify.Publisher) *Service {
	service.notifier = notifier
	return service
}

// publish writes one catalogue message about a Driver and a Unit inside tx.
// data always carries driver_id and unit_id, because the office stream does
// not show the event's Driver scope.
func (service *Service) publish(tx *gorm.DB, eventType string, cpoID, driverID, unitID uuid.UUID, data models.JSONB) error {
	if data == nil {
		data = models.JSONB{}
	}
	data["driver_id"], data["unit_id"] = driverID.String(), unitID.String()
	return service.notifier.Publish(tx, notify.Notice{Type: eventType, CPOID: cpoID, DriverID: &driverID, ResourceID: unitID.String(), Data: data})
}

// liveDriverID returns the Driver currently assigned to a Unit, if any.
func liveDriverID(tx *gorm.DB, cpoID, unitID uuid.UUID) (*uuid.UUID, error) {
	var rows []assignmentRow
	if err := tx.Select("driver_id").Where("cpo_id = ? AND unit_id = ? AND ended_at IS NULL", cpoID, unitID).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load unit driver: %w", err)
	}
	if len(rows) != 1 {
		return nil, nil
	}
	return &rows[0].DriverID, nil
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
// the CoW grant enabled (same statement as driverduty).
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

func normalizeQuery(value string) (string, error) {
	value = strings.TrimSpace(value)
	if len(value) > maxQueryBytes || !utf8.ValidString(value) {
		return "", errQuery
	}
	return value, nil
}

func likePattern(search string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.ToLower(search)) + "%"
}

func validFloat(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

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

// pgConstraint returns the violated constraint name and SQLSTATE, if any.
func pgConstraint(err error) (string, string) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code, pgErr.ConstraintName
	}
	return "", ""
}

// Cursors are opaque: base64url("<unix nanos>|<uuid>").
func encodeCursor(at time.Time, id uuid.UUID) *string {
	value := base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(at.UnixNano(), 10) + "|" + id.String()))
	return &value
}

func decodeCursor(value string) (time.Time, uuid.UUID, bool, error) {
	if value == "" {
		return time.Time{}, uuid.Nil, false, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return time.Time{}, uuid.Nil, false, errCursor
	}
	parts := strings.SplitN(string(raw), "|", 2)
	if len(parts) != 2 {
		return time.Time{}, uuid.Nil, false, errCursor
	}
	nanos, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return time.Time{}, uuid.Nil, false, errCursor
	}
	id, err := uuid.Parse(parts[1])
	if err != nil {
		return time.Time{}, uuid.Nil, false, errCursor
	}
	return time.Unix(0, nanos).UTC(), id, true, nil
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
