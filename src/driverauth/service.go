// Package driverauth is the CoW Driver login plane: CPO-scoped Driver
// accounts (created by CPO staff, see staff_accounts.go), password + email
// OTP login, rotating refresh tokens, sessions and password recovery. There
// is no Driver self-signup; the first password is set through recovery.
//
// Every credential issuance, refresh and authenticated read requires the
// tenant CPO to be ACTIVE and its `cow` module grant to be enabled. Logout and
// session revocation remain available after the grant is disabled so residual
// sessions can always be terminated. The plane shares the CMS token format,
// OTP HMAC key, mail outbox and rate-limit table, but never reads or writes
// customer or staff credential/session rows.
package driverauth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	netmail "net/mail"
	"regexp"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	// CPOAppIDHeader selects the public Driver app context. It is routing
	// metadata, never authentication.
	CPOAppIDHeader = "X-CPO-App-ID"

	// AudienceSuffix separates Driver access tokens from staff and customer
	// tokens even though all planes share the same signing keys.
	AudienceSuffix = ":cow-driver"

	statusActive = "ACTIVE"

	purposeLogin = "DRIVER_LOGIN_2FA"
	purposeReset = "DRIVER_PASSWORD_RESET"

	loginMailTemplate = "DRIVER_LOGIN_OTP"
	resetMailTemplate = "DRIVER_PASSWORD_RESET_OTP"

	maxChallengeAttempts = 5

	// revokeReasonOtherDevice marks a session that a newer login replaced.
	revokeReasonOtherDevice = "LOGGED_IN_ELSEWHERE"
)

var phonePattern = regexp.MustCompile(`^\+?[0-9]{7,15}$`)

var (
	errDriverUnavailable  = &APIError{http.StatusForbidden, "cow_driver_unavailable", "CoW driver access is not available for this application."}
	errInvalidChallenge   = &APIError{http.StatusUnauthorized, "invalid_challenge", "The verification challenge or code is invalid."}
	errInvalidCredentials = &APIError{http.StatusUnauthorized, "invalid_credentials", "The supplied credentials are invalid."}
	errInvalidRefresh     = &APIError{http.StatusUnauthorized, "invalid_refresh_token", "The refresh token is invalid."}
	errUnauthorized       = &APIError{http.StatusUnauthorized, "unauthorized", "Driver authentication is required."}
	errLoggedInElsewhere  = &APIError{http.StatusUnauthorized, "logged_in_elsewhere", "You are logged in on another device."}
	errOtherDeviceActive  = &APIError{http.StatusConflict, "other_device_active", "You are logged in on another device. Log it out to continue here."}
	errForbidden          = &APIError{http.StatusForbidden, "forbidden", "This driver session cannot access the operation."}
	errMailUnavailable    = &APIError{http.StatusServiceUnavailable, "mail_unavailable", "Email verification is temporarily unavailable."}
	errRateLimited        = &APIError{http.StatusTooManyRequests, "rate_limited", "Too many attempts. Try again later."}
	errAlreadyRegistered  = &APIError{http.StatusConflict, "driver_already_registered", "This email already has a driver account with this charging provider."}
	errSessionNotFound    = &APIError{http.StatusNotFound, "session_not_found", "The session was not found."}
)

type Service struct {
	database    *gorm.DB
	config      config.Auth
	mailEnabled bool
	outbox      *cmsmail.Outbox
	tokens      *security.TokenManager
	dummyHash   string
	now         func() time.Time
	newCode     func() (string, error)
}

// NewService builds the Driver plane. tokens must be a TokenManager whose
// audience is the CMS audience plus AudienceSuffix.
func NewService(database *gorm.DB, cfg config.Auth, mailEnabled bool, outbox *cmsmail.Outbox, tokens *security.TokenManager) (*Service, error) {
	dummyHash, err := security.HashPassword("invalid-cow-driver-login-password")
	if err != nil {
		return nil, fmt.Errorf("initialize driver password verifier: %w", err)
	}
	return &Service{
		database: database, config: cfg, mailEnabled: mailEnabled, outbox: outbox, tokens: tokens,
		dummyHash: dummyHash,
		now:       func() time.Time { return time.Now().UTC() },
		newCode:   func() (string, error) { return security.RandomDigits(6) },
	}, nil
}

type tenant struct {
	ID           uuid.UUID `gorm:"column:id"`
	AppID        string    `gorm:"column:app_id"`
	BusinessName string    `gorm:"column:business_name"`
}

// cowTenant resolves an ACTIVE CPO with an enabled CoW grant, by app ID or by
// ID. lock takes a CPO-row SHARE lock, which orders credential issuance
// against the Run 1 entitlement change (it takes the CPO row FOR UPDATE).
// Unknown app, inactive CPO and disabled grant are indistinguishable.
func cowTenant(tx *gorm.DB, appID string, cpoID uuid.UUID, lock bool) (tenant, error) {
	query := `SELECT c.id, c.app_id, c.business_name FROM cpos c
        JOIN cpo_module_entitlements e ON e.cpo_id = c.id AND e.module_key = 'cow' AND e.enabled
        WHERE c.status = ? AND `
	args := []any{string(constants.CPOStatusActive)}
	if cpoID != uuid.Nil {
		query += `c.id = ?`
		args = append(args, cpoID)
	} else {
		appID = strings.TrimSpace(appID)
		if appID == "" {
			return tenant{}, errDriverUnavailable
		}
		query += `c.app_id = ?`
		args = append(args, appID)
	}
	if lock {
		query += ` FOR SHARE OF c`
	}
	var rows []tenant
	if err := tx.Raw(query, args...).Scan(&rows).Error; err != nil {
		return tenant{}, fmt.Errorf("resolve CoW driver tenant: %w", err)
	}
	if len(rows) != 1 {
		return tenant{}, errDriverUnavailable
	}
	return rows[0], nil
}

func missingAppIDError() *APIError {
	return &APIError{http.StatusBadRequest, "missing_cpo_app_id", "X-CPO-App-ID is required."}
}

func (service *Service) otpHash(id uuid.UUID, purpose, code string) []byte {
	mac := hmac.New(sha256.New, service.config.OTPHMACKey)
	_, _ = mac.Write([]byte(id.String()))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(purpose))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(code))
	return mac.Sum(nil)
}

func (service *Service) otpMatches(id uuid.UUID, purpose, code string, stored []byte) bool {
	return hmac.Equal(service.otpHash(id, purpose, code), stored)
}

func (service *Service) checkRateLimit(ctx context.Context, action, material string) error {
	sum := sha256.Sum256([]byte(material))
	scopeKey := hex.EncodeToString(sum[:])
	now := service.now()
	windowStart := now.Add(-service.config.RateLimitWindow)
	var blockedUntil sql.NullTime
	result := service.database.WithContext(ctx).Raw(`
		INSERT INTO auth_rate_limits (
		    scope_key, action, window_started_at, attempt_count, blocked_until, updated_at
		) VALUES (?, ?, ?, 1, NULL, ?)
		ON CONFLICT (scope_key, action) DO UPDATE
		SET window_started_at = CASE WHEN auth_rate_limits.window_started_at <= ? THEN excluded.window_started_at ELSE auth_rate_limits.window_started_at END,
		    attempt_count = CASE WHEN auth_rate_limits.window_started_at <= ? THEN 1 ELSE auth_rate_limits.attempt_count + 1 END,
		    blocked_until = CASE
		        WHEN auth_rate_limits.blocked_until > ? THEN auth_rate_limits.blocked_until
		        WHEN auth_rate_limits.window_started_at > ? AND auth_rate_limits.attempt_count + 1 > ? THEN ?
		        ELSE NULL
		    END,
		    updated_at = excluded.updated_at
		RETURNING blocked_until
	`, scopeKey, action, now, now, windowStart, windowStart, now, windowStart,
		service.config.RateLimitMax, now.Add(service.config.RateLimitWindow)).Scan(&blockedUntil)
	if result.Error != nil {
		return fmt.Errorf("apply driver rate limit: %w", result.Error)
	}
	if blockedUntil.Valid && blockedUntil.Time.After(now) {
		return errRateLimited
	}
	return nil
}

func validEmail(value string) bool {
	if value == "" || len(value) > 320 {
		return false
	}
	address, err := netmail.ParseAddress(value)
	return err == nil && strings.EqualFold(address.Address, value)
}

func normalizeEmail(value string) string { return strings.ToLower(strings.TrimSpace(value)) }

func validOTP(code string) bool {
	if len(code) != 6 {
		return false
	}
	for _, character := range code {
		if character < '0' || character > '9' {
			return false
		}
	}
	return true
}

func rateLimitAddress(metadata RequestMetadata) string {
	return security.ClientAddressKey(metadata.IPAddress)
}

func boundedUserAgent(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 512 {
		return value[:512]
	}
	return value
}

func hashRefreshToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func createAudit(tx *gorm.DB, driverID, cpoID uuid.UUID, action, entity string, entityID uuid.UUID, now time.Time) error {
	record := models.AuditLog{
		ID: uuid.New(), CPOID: &cpoID, Action: action, Entity: entity, EntityID: &entityID,
		Details: models.JSONB{"actor_driver_id": driverID.String()}, CreatedAt: now,
	}
	if err := tx.Create(&record).Error; err != nil {
		return fmt.Errorf("record driver authentication audit: %w", err)
	}
	return nil
}

func asAPIError(err error) (*APIError, bool) {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr, true
	}
	return nil, false
}
