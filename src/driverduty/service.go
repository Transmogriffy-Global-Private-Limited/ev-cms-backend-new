// Package driverduty is the CoW Driver roster and duty plane (Run 3A slice 4).
//
// CPO staff create a Driver together with the roster row
// (cow_driver_workforce, ACTIVE or SUSPENDED); see CreateDriver. Drivers
// approved through the retired application flow keep their rows. An
// ACTIVE Driver starts and ends duty from the Driver app. Each shift is one
// cow_driver_duty_sessions row whose latest possible end (max_end_at) is fixed
// at start from the CPO's max continuous duty policy (default 8 hours). A
// shift past max_end_at is ended as MAX_DURATION by the duty-limit worker and,
// lazily, by every read or write that touches it, so the API never shows an
// expired shift as open.
//
// Two callers, two planes:
//   - Driver methods (*Own) take a driverauth.Principal (Driver app routes).
//   - CPO staff methods take an auth.Principal and check cow.* permissions and
//     the CoW grant themselves. Their HTTP routes are owned by the CPO API
//     team; see docs/contracts/api/cow-driver-duty.md.
//
// Lock order in every transaction: CPO row (SHARE), Driver account (Driver
// plane, and staff details updates), roster row (UPDATE), profile row, open
// duty session.
package driverduty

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
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverdocs"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	StatusActive    = "ACTIVE"
	StatusSuspended = "SUSPENDED"
	// WorkStatusNotApproved is shown to a Driver with no roster row yet.
	WorkStatusNotApproved = "NOT_APPROVED"

	EndDriver          = "DRIVER"
	EndStaff           = "STAFF"
	EndMaxDuration     = "MAX_DURATION"
	EndSuspended       = "SUSPENDED"
	EndAccountInactive = "ACCOUNT_INACTIVE"
	EndCowUnavailable  = "COW_UNAVAILABLE"

	ActionStartDuty = "START_DUTY"
	ActionEndDuty   = "END_DUTY"
	ActionSuspend   = "SUSPEND"
	ActionReinstate = "REINSTATE"

	DefaultMaxContinuousDutyMinutes = 480
	MinMaxContinuousDutyMinutes     = 60
	MaxMaxContinuousDutyMinutes     = 1440

	minReasonBytes  = 3
	maxReasonBytes  = 1000
	defaultPageSize = 25
	maxPageSize     = 100
	maxQueryBytes   = 200
	accountActive   = "ACTIVE"
	auditRoster     = "cow_driver_workforce"
	auditPolicy     = "cow_duty_policy"
)

func apiError(status int, code, message string) *auth.APIError {
	return &auth.APIError{Status: status, Code: code, Message: message}
}

var (
	errForbidden           = apiError(http.StatusForbidden, "forbidden", "You do not have access to this operation.")
	errDriverUnavail       = apiError(http.StatusForbidden, "cow_driver_unavailable", "CoW driver access is not available.")
	errInternal            = apiError(http.StatusInternalServerError, "internal_error", "The request could not be completed.")
	errDriverNotFound      = apiError(http.StatusNotFound, "driver_not_found", "The driver is not on this CPO's roster.")
	errNotApproved         = apiError(http.StatusConflict, "driver_not_approved", "Duty can start only after the CPO adds the driver to its roster.")
	errSuspended           = apiError(http.StatusConflict, "driver_suspended", "The driver is suspended and cannot start duty.")
	errDutyActive          = apiError(http.StatusConflict, "duty_already_active", "The driver is already on duty.")
	errDutyNotActive       = apiError(http.StatusConflict, "duty_not_active", "The driver is not on duty.")
	errVersionConflict     = apiError(http.StatusConflict, "driver_version_conflict", "The driver changed; read it again before retrying.")
	errModeSwitchUnchanged = apiError(http.StatusConflict, "mode_switch_unchanged", "The driver's mode switch is already set to this value.")
	errPolicyConflict      = apiError(http.StatusConflict, "duty_policy_version_conflict", "The duty policy changed; read it again before retrying.")
	errMissingVersion      = apiError(http.StatusBadRequest, "invalid_expected_version", "A nonnegative expected_version is required.")
	errCursor              = apiError(http.StatusBadRequest, "invalid_cursor", "The cursor is invalid.")
	errLimit               = apiError(http.StatusBadRequest, "invalid_limit", "limit must be between 1 and 100.")
)

type Service struct {
	database  *gorm.DB
	now       func() time.Time
	documents *driverdocs.DocumentStore
	// notifier publishes Driver and office messages; nil publishes nothing.
	notifier *notify.Publisher
}

// WithNotifier makes the service publish Driver and office messages.
func (service *Service) WithNotifier(notifier *notify.Publisher) *Service {
	service.notifier = notifier
	return service
}

// publish writes one catalogue message about a Driver inside tx. data always
// carries driver_id, because the office stream does not show the event's
// Driver scope.
func (service *Service) publish(tx *gorm.DB, eventType string, cpoID, driverID uuid.UUID, resourceID string, data models.JSONB) error {
	if data == nil {
		data = models.JSONB{}
	}
	data["driver_id"] = driverID.String()
	return service.notifier.Publish(tx, notify.Notice{Type: eventType, CPOID: cpoID, DriverID: &driverID, ResourceID: resourceID, Data: data})
}

func NewService(database *gorm.DB) *Service {
	return &Service{database: database, now: func() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }}
}

type rosterRow struct {
	CPOID             uuid.UUID  `gorm:"column:cpo_id;type:uuid;primaryKey"`
	DriverID          uuid.UUID  `gorm:"column:driver_id;type:uuid;primaryKey"`
	ApplicationID     *uuid.UUID `gorm:"column:application_id;type:uuid"`
	Status            string     `gorm:"column:status"`
	Version           int64      `gorm:"column:version"`
	ActivatedAt       time.Time  `gorm:"column:activated_at"`
	ActivatedByUserID *uuid.UUID `gorm:"column:activated_by_user_id;type:uuid"`
	SuspendedAt       *time.Time `gorm:"column:suspended_at"`
	SuspendedByUserID *uuid.UUID `gorm:"column:suspended_by_user_id;type:uuid"`
	SuspensionReason  *string    `gorm:"column:suspension_reason"`
	// ModeSwitchAllowed is the per-Driver toggle (ADR 0018 rule 3), ON by
	// default; the changed-at/by pair is null until staff first change it.
	ModeSwitchAllowed         bool       `gorm:"column:mode_switch_allowed"`
	ModeSwitchChangedAt       *time.Time `gorm:"column:mode_switch_changed_at"`
	ModeSwitchChangedByUserID *uuid.UUID `gorm:"column:mode_switch_changed_by_user_id;type:uuid"`
	CreatedAt                 time.Time  `gorm:"column:created_at"`
	UpdatedAt                 time.Time  `gorm:"column:updated_at"`
}

func (rosterRow) TableName() string { return "cow_driver_workforce" }

type sessionRow struct {
	ID            uuid.UUID  `gorm:"column:id;type:uuid;primaryKey"`
	CPOID         uuid.UUID  `gorm:"column:cpo_id;type:uuid"`
	DriverID      uuid.UUID  `gorm:"column:driver_id;type:uuid"`
	StartedAt     time.Time  `gorm:"column:started_at"`
	MaxEndAt      time.Time  `gorm:"column:max_end_at"`
	EndedAt       *time.Time `gorm:"column:ended_at"`
	EndReason     *string    `gorm:"column:end_reason"`
	EndedByUserID *uuid.UUID `gorm:"column:ended_by_user_id;type:uuid"`
	EndNote       *string    `gorm:"column:end_note"`
	CreatedAt     time.Time  `gorm:"column:created_at"`
	UpdatedAt     time.Time  `gorm:"column:updated_at"`
}

func (sessionRow) TableName() string { return "cow_driver_duty_sessions" }

type policyRow struct {
	CPOID                    uuid.UUID  `gorm:"column:cpo_id;type:uuid;primaryKey"`
	MaxContinuousDutyMinutes int        `gorm:"column:max_continuous_duty_minutes"`
	Version                  int64      `gorm:"column:version"`
	UpdatedByUserID          *uuid.UUID `gorm:"column:updated_by_user_id;type:uuid"`
	CreatedAt                time.Time  `gorm:"column:created_at"`
	UpdatedAt                time.Time  `gorm:"column:updated_at"`
}

func (policyRow) TableName() string { return "cow_duty_policies" }

// lockCowCPO takes the CPO row SHARE lock and proves the CPO is ACTIVE with
// the CoW grant enabled.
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

func lockRoster(tx *gorm.DB, cpoID, driverID uuid.UUID) (rosterRow, bool, error) {
	var rows []rosterRow
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("cpo_id = ? AND driver_id = ?", cpoID, driverID).Find(&rows).Error
	if err != nil {
		return rosterRow{}, false, fmt.Errorf("lock driver roster: %w", err)
	}
	if len(rows) == 0 {
		return rosterRow{}, false, nil
	}
	return rows[0], true, nil
}

func openSession(tx *gorm.DB, cpoID, driverID uuid.UUID) (sessionRow, bool, error) {
	var rows []sessionRow
	if err := tx.Where("cpo_id = ? AND driver_id = ? AND ended_at IS NULL", cpoID, driverID).Find(&rows).Error; err != nil {
		return sessionRow{}, false, fmt.Errorf("load open duty: %w", err)
	}
	if len(rows) == 0 {
		return sessionRow{}, false, nil
	}
	return rows[0], true, nil
}

// endSession closes an open shift. A shift already past its deadline always
// ends as MAX_DURATION at max_end_at, whatever closed it.
func endSession(tx *gorm.DB, session *sessionRow, reason string, actor *uuid.UUID, note *string, now time.Time) error {
	endAt := now
	if !now.Before(session.MaxEndAt) {
		endAt, reason, actor, note = session.MaxEndAt, EndMaxDuration, nil, nil
	}
	if endAt.Before(session.StartedAt) {
		endAt = session.StartedAt
	}
	session.EndedAt, session.EndReason, session.EndedByUserID, session.EndNote, session.UpdatedAt = &endAt, &reason, actor, note, now
	result := tx.Model(&sessionRow{}).Where("id = ? AND ended_at IS NULL", session.ID).
		Select("ended_at", "end_reason", "ended_by_user_id", "end_note", "updated_at").Updates(session)
	if result.Error != nil {
		return fmt.Errorf("end duty: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return errVersionConflict
	}
	return nil
}

// closeExpired ends the Driver's open shift if its deadline passed. It must run
// with the roster row locked. It returns the still-open shift, if any.
func closeExpired(tx *gorm.DB, roster *rosterRow, now time.Time) (sessionRow, bool, error) {
	session, open, err := openSession(tx, roster.CPOID, roster.DriverID)
	if err != nil || !open {
		return sessionRow{}, false, err
	}
	if now.Before(session.MaxEndAt) {
		return session, true, nil
	}
	if err := endSession(tx, &session, EndMaxDuration, nil, nil, now); err != nil {
		return sessionRow{}, false, err
	}
	if err := bumpRoster(tx, roster, now); err != nil {
		return sessionRow{}, false, err
	}
	if err := writeAudit(tx, *roster, "COW_DRIVER_DUTY_ENDED", nil, models.JSONB{"session_id": session.ID.String(), "end_reason": EndMaxDuration}, now); err != nil {
		return sessionRow{}, false, err
	}
	return sessionRow{}, false, nil
}

// bumpRoster advances the roster version with a compare-and-swap.
func bumpRoster(tx *gorm.DB, roster *rosterRow, now time.Time) error {
	previous := roster.Version
	if previous == int64(^uint64(0)>>1) {
		return apiError(http.StatusConflict, "driver_version_exhausted", "The driver version cannot be advanced.")
	}
	roster.Version, roster.UpdatedAt = previous+1, now
	result := tx.Model(&rosterRow{}).Where("cpo_id = ? AND driver_id = ? AND version = ?", roster.CPOID, roster.DriverID, previous).
		Select("status", "version", "suspended_at", "suspended_by_user_id", "suspension_reason",
			"mode_switch_allowed", "mode_switch_changed_at", "mode_switch_changed_by_user_id", "updated_at").Updates(roster)
	if result.Error != nil {
		return fmt.Errorf("update driver roster: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return errVersionConflict
	}
	return nil
}

func policyMinutes(tx *gorm.DB, cpoID uuid.UUID) (int, error) {
	var rows []policyRow
	if err := tx.Where("cpo_id = ?", cpoID).Find(&rows).Error; err != nil {
		return 0, fmt.Errorf("load duty policy: %w", err)
	}
	if len(rows) == 0 {
		return DefaultMaxContinuousDutyMinutes, nil
	}
	return rows[0].MaxContinuousDutyMinutes, nil
}

func writeAudit(tx *gorm.DB, roster rosterRow, action string, userID *uuid.UUID, details models.JSONB, now time.Time) error {
	cpoID, entityID := roster.CPOID, roster.DriverID
	details["roster_version"] = roster.Version
	details["status"] = roster.Status
	record := models.AuditLog{
		ID: uuid.New(), CPOID: &cpoID, UserID: userID, Action: action, Entity: auditRoster,
		EntityID: &entityID, Details: details, CreatedAt: now,
	}
	if err := tx.Create(&record).Error; err != nil {
		return fmt.Errorf("audit driver roster: %w", err)
	}
	return nil
}

func expectedVersion(value *int64) (int64, error) {
	if value == nil || *value < 0 {
		return 0, errMissingVersion
	}
	return *value, nil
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

func durationMinutes(session sessionRow, now time.Time) int {
	end := now
	if session.EndedAt != nil {
		end = *session.EndedAt
	} else if !now.Before(session.MaxEndAt) {
		end = session.MaxEndAt
	}
	return int(end.Sub(session.StartedAt) / time.Minute)
}

func ptr[T any](value T) *T { return &value }
