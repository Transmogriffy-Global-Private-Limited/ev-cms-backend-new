package driverauth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Login validates the Driver password and mails a login OTP. Unknown account,
// wrong password, lockout and non-ACTIVE status all return invalid_credentials.
func (service *Service) Login(ctx context.Context, appID string, request LoginRequest, metadata RequestMetadata) (ChallengeResponse, error) {
	appID = strings.TrimSpace(appID)
	if appID == "" {
		return ChallengeResponse{}, missingAppIDError()
	}
	email := normalizeEmail(request.Email)
	if !validEmail(email) || request.Password == "" || len(request.Password) > 128 {
		return ChallengeResponse{}, errInvalidCredentials
	}
	if !service.mailEnabled {
		return ChallengeResponse{}, errMailUnavailable
	}
	if err := service.checkRateLimit(ctx, "DRIVER_LOGIN", rateLimitAddress(metadata)); err != nil {
		return ChallengeResponse{}, err
	}
	cpo, err := cowTenant(service.database.WithContext(ctx), appID, uuid.Nil, false)
	if err != nil {
		return ChallengeResponse{}, err
	}
	var account driverAccount
	find := service.database.WithContext(ctx).Where("cpo_id = ? AND email = ?", cpo.ID, email).First(&account)
	hash := service.dummyHash
	if find.Error == nil {
		hash = account.PasswordHash
	} else if !errors.Is(find.Error, gorm.ErrRecordNotFound) {
		return ChallengeResponse{}, fmt.Errorf("find driver account: %w", find.Error)
	}
	matches, err := security.VerifyPassword(request.Password, hash)
	if err != nil {
		return ChallengeResponse{}, fmt.Errorf("verify driver password: %w", err)
	}
	now := service.now()
	if find.Error != nil || !matches || !accountUsable(account, now) {
		if find.Error == nil && !matches {
			if err := service.recordFailedLogin(ctx, account.ID, now); err != nil {
				return ChallengeResponse{}, err
			}
		}
		return ChallengeResponse{}, errInvalidCredentials
	}
	var response ChallengeResponse
	var outcome error
	err = service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := cowTenant(tx, "", cpo.ID, true); err != nil {
			if _, ok := asAPIError(err); !ok {
				return err
			}
			outcome = err
			return nil
		}
		// Recheck after the account lock so a concurrent password change or
		// suspension cannot leave an accepted login with a fresh challenge.
		locked, err := lockAccount(tx, account.ID, cpo.ID)
		if err != nil {
			return err
		}
		lockedMatches, err := security.VerifyPassword(request.Password, locked.PasswordHash)
		if err != nil {
			return fmt.Errorf("verify locked driver password: %w", err)
		}
		now := service.now()
		if !lockedMatches || !accountUsable(locked, now) {
			outcome = errInvalidCredentials
			return nil
		}
		if err := tx.Model(&driverAccount{}).Where("id = ? AND cpo_id = ?", locked.ID, cpo.ID).
			Updates(map[string]any{"failed_login_attempts": 0, "locked_until": nil, "updated_at": now}).Error; err != nil {
			return fmt.Errorf("reset driver failed-login state: %w", err)
		}
		response, err = service.createAuthChallengeTx(tx, locked, purposeLogin, metadata, now)
		return err
	})
	if err != nil {
		return ChallengeResponse{}, err
	}
	if outcome != nil {
		return ChallengeResponse{}, outcome
	}
	return response, nil
}

// VerifyLogin completes a login with the mailed code. A Driver is logged in on
// one device at a time: when another device is still logged in, the request
// decides whether to ask first or to log the other devices out. The code is
// checked before anything about other devices is revealed, and asking leaves
// it usable for the answer.
func (service *Service) VerifyLogin(ctx context.Context, appID string, request VerifyLoginRequest, metadata RequestMetadata) (TokenResponse, error) {
	appID = strings.TrimSpace(appID)
	if appID == "" {
		return TokenResponse{}, missingAppIDError()
	}
	if request.ChallengeID == uuid.Nil || !validOTP(request.Code) {
		return TokenResponse{}, errInvalidChallenge
	}
	if err := service.checkRateLimit(ctx, "VERIFY_DRIVER_LOGIN", rateLimitAddress(metadata)); err != nil {
		return TokenResponse{}, err
	}
	var response TokenResponse
	var outcome error
	err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		cpo, challenge, account, err := service.lockChallengeForApp(tx, appID, request.ChallengeID, purposeLogin)
		if err != nil {
			if _, ok := asAPIError(err); !ok {
				return err
			}
			outcome = err
			return nil
		}
		now := service.now()
		if !accountUsable(account, now) || !authChallengeUsable(challenge, now) {
			outcome = errInvalidChallenge
			return nil
		}
		if !service.otpMatches(challenge.ID, challenge.Purpose, request.Code, challenge.CodeHash) {
			if err := recordChallengeFailure(tx, challenge, now); err != nil {
				return err
			}
			outcome = errInvalidChallenge
			return nil
		}
		// The account lock makes two devices that log in together take turns.
		lastActive, err := otherDeviceLastActiveTx(tx, account, now)
		if err != nil {
			return err
		}
		if lastActive != nil && request.LogOutOtherDevices != nil && !*request.LogOutOtherDevices {
			outcome = &OtherDeviceActiveError{LastActiveAt: lastActive.UTC()}
			return nil
		}
		if err := tx.Model(&driverAuthChallenge{}).Where("id = ? AND consumed_at IS NULL", challenge.ID).
			Update("consumed_at", now).Error; err != nil {
			return fmt.Errorf("consume driver login challenge: %w", err)
		}
		if lastActive != nil {
			if err := revokeDriverSessionsTx(tx, account.CPOID, account.ID, revokeReasonOtherDevice, now); err != nil {
				return err
			}
			if err := createAudit(tx, account.ID, account.CPOID, "COW_DRIVER_OTHER_DEVICES_LOGGED_OUT", "COW_DRIVER_ACCOUNT", account.ID, now); err != nil {
				return err
			}
		}
		response, err = service.createSession(tx, cpo, account, metadata, now)
		return err
	})
	if err != nil {
		return TokenResponse{}, err
	}
	if outcome != nil {
		return TokenResponse{}, outcome
	}
	return response, nil
}

func (service *Service) ResendLogin(ctx context.Context, appID string, request ResendRequest, metadata RequestMetadata) (ChallengeResponse, error) {
	return service.resendAuthChallenge(ctx, appID, request, metadata, purposeLogin)
}

func (service *Service) ResendPasswordReset(ctx context.Context, appID string, request ResendRequest, metadata RequestMetadata) (ChallengeResponse, error) {
	return service.resendAuthChallenge(ctx, appID, request, metadata, purposeReset)
}

func (service *Service) resendAuthChallenge(ctx context.Context, appID string, request ResendRequest, metadata RequestMetadata, purpose string) (ChallengeResponse, error) {
	appID = strings.TrimSpace(appID)
	if appID == "" {
		return ChallengeResponse{}, missingAppIDError()
	}
	if request.ChallengeID == uuid.Nil {
		return ChallengeResponse{}, errInvalidChallenge
	}
	if !service.mailEnabled {
		return ChallengeResponse{}, errMailUnavailable
	}
	if err := service.checkRateLimit(ctx, "RESEND_"+purpose, rateLimitAddress(metadata)); err != nil {
		return ChallengeResponse{}, err
	}
	var response ChallengeResponse
	var outcome error
	err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		_, challenge, account, err := service.lockChallengeForApp(tx, appID, request.ChallengeID, purpose)
		if err != nil {
			if _, ok := asAPIError(err); !ok {
				return err
			}
			outcome = err
			return nil
		}
		now := service.now()
		usable := account.Status == statusActive && (purpose == purposeReset || accountUsable(account, now))
		if !usable || challenge.ConsumedAt != nil || challenge.InvalidatedAt != nil ||
			!now.Before(challenge.ExpiresAt) || now.Before(challenge.ResendAvailableAt) {
			outcome = errInvalidChallenge
			return nil
		}
		response, err = service.createAuthChallengeTx(tx, account, purpose, metadata, now)
		return err
	})
	if err != nil {
		return ChallengeResponse{}, err
	}
	if outcome != nil {
		return ChallengeResponse{}, outcome
	}
	return response, nil
}

// ForgotPassword always answers the same way for an eligible app so it does
// not reveal whether a Driver account exists.
func (service *Service) ForgotPassword(ctx context.Context, appID string, request ForgotPasswordRequest, metadata RequestMetadata) error {
	appID = strings.TrimSpace(appID)
	if appID == "" {
		return missingAppIDError()
	}
	cpo, err := cowTenant(service.database.WithContext(ctx), appID, uuid.Nil, false)
	if err != nil {
		return err
	}
	email := normalizeEmail(request.Email)
	if !validEmail(email) {
		return nil
	}
	if !service.mailEnabled {
		return errMailUnavailable
	}
	if err := service.checkRateLimit(ctx, "DRIVER_PASSWORD_FORGOT", rateLimitAddress(metadata)); err != nil {
		return err
	}
	var account driverAccount
	if err := service.database.WithContext(ctx).Where("cpo_id = ? AND email = ? AND status = ?", cpo.ID, email, statusActive).
		First(&account).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return fmt.Errorf("find driver recovery account: %w", err)
	}
	return service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := cowTenant(tx, "", cpo.ID, true); err != nil {
			if _, ok := asAPIError(err); ok {
				return nil
			}
			return err
		}
		locked, err := lockAccount(tx, account.ID, cpo.ID)
		if err != nil {
			return err
		}
		if locked.Status != statusActive {
			return nil
		}
		_, err = service.createAuthChallengeTx(tx, locked, purposeReset, metadata, service.now())
		return err
	})
}

func (service *Service) ResetPassword(ctx context.Context, appID string, request ResetPasswordRequest, metadata RequestMetadata) error {
	appID = strings.TrimSpace(appID)
	if appID == "" {
		return missingAppIDError()
	}
	if request.ChallengeID == uuid.Nil || !validOTP(request.Code) {
		return errInvalidChallenge
	}
	if err := security.ValidatePassword(request.NewPassword); err != nil {
		return &APIError{http.StatusBadRequest, "invalid_password", err.Error()}
	}
	if err := service.checkRateLimit(ctx, "DRIVER_PASSWORD_RESET", rateLimitAddress(metadata)); err != nil {
		return err
	}
	passwordHash, err := security.HashPassword(request.NewPassword)
	if err != nil {
		return err
	}
	var outcome error
	err = service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		_, challenge, account, err := service.lockChallengeForApp(tx, appID, request.ChallengeID, purposeReset)
		if err != nil {
			if _, ok := asAPIError(err); !ok {
				return err
			}
			outcome = err
			return nil
		}
		now := service.now()
		// A lockout from failed logins does not block recovery; suspension does.
		if account.Status != statusActive || !authChallengeUsable(challenge, now) {
			outcome = errInvalidChallenge
			return nil
		}
		if !service.otpMatches(challenge.ID, challenge.Purpose, request.Code, challenge.CodeHash) {
			if err := recordChallengeFailure(tx, challenge, now); err != nil {
				return err
			}
			outcome = errInvalidChallenge
			return nil
		}
		if err := tx.Model(&driverAuthChallenge{}).Where("id = ? AND consumed_at IS NULL", challenge.ID).
			Update("consumed_at", now).Error; err != nil {
			return fmt.Errorf("consume driver password-reset challenge: %w", err)
		}
		return service.replacePasswordTx(tx, account, passwordHash, "PASSWORD_RESET", "COW_DRIVER_PASSWORD_RESET", now)
	})
	if err != nil {
		return err
	}
	return outcome
}

func (service *Service) ChangePassword(ctx context.Context, principal Principal, request ChangePasswordRequest) error {
	if err := security.ValidatePassword(request.NewPassword); err != nil {
		return &APIError{http.StatusBadRequest, "invalid_password", err.Error()}
	}
	if request.CurrentPassword == request.NewPassword {
		return &APIError{http.StatusBadRequest, "password_reused", "The new password must differ from the current password."}
	}
	return service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := cowTenant(tx, "", principal.CPOID, true); err != nil {
			return err
		}
		account, err := lockAccount(tx, principal.DriverID, principal.CPOID)
		if err != nil {
			return err
		}
		matches, err := security.VerifyPassword(request.CurrentPassword, account.PasswordHash)
		if err != nil {
			return fmt.Errorf("verify driver current password: %w", err)
		}
		if !matches {
			return &APIError{http.StatusUnauthorized, "invalid_current_password", "The current password is incorrect."}
		}
		passwordHash, err := security.HashPassword(request.NewPassword)
		if err != nil {
			return err
		}
		return service.replacePasswordTx(tx, account, passwordHash, "PASSWORD_CHANGED", "COW_DRIVER_PASSWORD_CHANGED", service.now())
	})
}

func (service *Service) replacePasswordTx(tx *gorm.DB, account driverAccount, passwordHash, revokeReason, auditAction string, now time.Time) error {
	if err := tx.Model(&driverAccount{}).Where("id = ? AND cpo_id = ?", account.ID, account.CPOID).Updates(map[string]any{
		"password_hash": passwordHash, "password_changed_at": now, "failed_login_attempts": 0, "locked_until": nil, "updated_at": now,
	}).Error; err != nil {
		return fmt.Errorf("replace driver password: %w", err)
	}
	if err := revokeDriverSessionsTx(tx, account.CPOID, account.ID, revokeReason, now); err != nil {
		return err
	}
	if err := tx.Model(&driverAuthChallenge{}).
		Where("cpo_id = ? AND driver_id = ? AND consumed_at IS NULL AND invalidated_at IS NULL", account.CPOID, account.ID).
		Update("invalidated_at", now).Error; err != nil {
		return fmt.Errorf("invalidate driver challenges: %w", err)
	}
	return createAudit(tx, account.ID, account.CPOID, auditAction, "COW_DRIVER_ACCOUNT", account.ID, now)
}

// Refresh rotates a refresh token. Reuse of a spent token revokes the whole
// session. A CPO that is no longer ACTIVE, a disabled CoW grant or a Driver
// account that is no longer usable revokes the session instead of reissuing.
func (service *Service) Refresh(ctx context.Context, appID string, request RefreshRequest, metadata RequestMetadata) (TokenResponse, error) {
	appID = strings.TrimSpace(appID)
	if appID == "" {
		return TokenResponse{}, missingAppIDError()
	}
	if request.RefreshToken == "" || len(request.RefreshToken) > 256 {
		return TokenResponse{}, errInvalidRefresh
	}
	tokenHash := hashRefreshToken(request.RefreshToken)
	var owner struct {
		SessionID uuid.UUID
		CPOID     uuid.UUID
		DriverID  uuid.UUID
	}
	if err := service.database.WithContext(ctx).Table("cow_driver_auth_refresh_tokens t").
		Select("t.session_id, s.cpo_id, s.driver_id").
		Joins("JOIN cow_driver_auth_sessions s ON s.id = t.session_id").
		Where("t.token_hash = ?", tokenHash).Take(&owner).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// A token that matches no session is counted per client address.
			if err := service.checkRateLimit(ctx, "DRIVER_REFRESH", rateLimitAddress(metadata)); err != nil {
				return TokenResponse{}, err
			}
			return TokenResponse{}, errInvalidRefresh
		}
		return TokenResponse{}, fmt.Errorf("find driver refresh token: %w", err)
	}
	// Renewals are counted per signed-in session, so Drivers who share one
	// network address never use up each other's renewals.
	if err := service.checkRateLimit(ctx, "DRIVER_REFRESH", "session:"+owner.SessionID.String()); err != nil {
		return TokenResponse{}, err
	}
	var response TokenResponse
	var outcome error
	err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := service.now()
		cpo, tenantErr := cowTenant(tx, "", owner.CPOID, true)
		if tenantErr != nil {
			if _, ok := asAPIError(tenantErr); !ok {
				return tenantErr
			}
		}
		account, err := lockAccount(tx, owner.DriverID, owner.CPOID)
		if err != nil {
			return err
		}
		var session driverAuthSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&session, "id = ?", owner.SessionID).Error; err != nil {
			return fmt.Errorf("lock driver refresh session: %w", err)
		}
		var current driverRefreshToken
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("token_hash = ?", tokenHash).First(&current).Error; err != nil {
			return fmt.Errorf("lock driver refresh token: %w", err)
		}
		if loggedInElsewhere(session) {
			outcome = errLoggedInElsewhere
			return nil
		}
		if current.UsedAt != nil {
			if err := revokeSessionTx(tx, session.ID, "REFRESH_TOKEN_REUSE", now); err != nil {
				return err
			}
			outcome = errInvalidRefresh
			return nil
		}
		if current.RevokedAt != nil || !now.Before(current.ExpiresAt) || session.RevokedAt != nil || !now.Before(session.ExpiresAt) {
			outcome = errInvalidRefresh
			return nil
		}
		if tenantErr != nil || !accountUsable(account, now) {
			if err := revokeSessionTx(tx, session.ID, "DRIVER_AUTHORITY_CHANGED", now); err != nil {
				return err
			}
			outcome = errInvalidRefresh
			return nil
		}
		if cpo.AppID != appID {
			outcome = errInvalidRefresh
			return nil
		}
		replacementToken, err := security.RandomToken(32)
		if err != nil {
			return err
		}
		replacement := driverRefreshToken{ID: uuid.New(), SessionID: session.ID, TokenHash: hashRefreshToken(replacementToken), ExpiresAt: session.ExpiresAt, CreatedAt: now}
		if err := tx.Create(&replacement).Error; err != nil {
			return fmt.Errorf("create driver replacement refresh token: %w", err)
		}
		if err := tx.Model(&driverRefreshToken{}).Where("id = ? AND used_at IS NULL", current.ID).
			Updates(map[string]any{"used_at": now, "replacement_id": replacement.ID}).Error; err != nil {
			return fmt.Errorf("rotate driver refresh token: %w", err)
		}
		if err := tx.Model(&driverAuthSession{}).Where("id = ?", session.ID).
			Updates(map[string]any{"last_seen_at": now, "ip_address": metadata.IPAddress, "user_agent": boundedUserAgent(metadata.UserAgent)}).Error; err != nil {
			return fmt.Errorf("update driver refreshed session: %w", err)
		}
		cpoID := session.CPOID
		accessToken, accessExpiry, err := service.tokens.Issue(now, account.ID, session.ID, constants.AuthScopeDriver, &cpoID, nil, session.TokenVersion)
		if err != nil {
			return err
		}
		response = TokenResponse{AccessToken: accessToken, AccessTokenExpiresAt: accessExpiry, RefreshToken: replacementToken,
			SessionExpiresAt: session.ExpiresAt, TokenType: "Bearer", DriverID: account.ID, CPOID: cpo.ID, CPOAppID: cpo.AppID}
		return nil
	})
	if err != nil {
		return TokenResponse{}, err
	}
	if outcome != nil {
		return TokenResponse{}, outcome
	}
	return response, nil
}

func (service *Service) createSession(tx *gorm.DB, cpo tenant, account driverAccount, metadata RequestMetadata, now time.Time) (TokenResponse, error) {
	session := driverAuthSession{
		ID: uuid.New(), CPOID: cpo.ID, DriverID: account.ID, TokenVersion: 1,
		IPAddress: metadata.IPAddress, UserAgent: boundedUserAgent(metadata.UserAgent),
		CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(service.config.SessionTTL),
	}
	if err := tx.Create(&session).Error; err != nil {
		return TokenResponse{}, fmt.Errorf("create driver session: %w", err)
	}
	refreshToken, err := security.RandomToken(32)
	if err != nil {
		return TokenResponse{}, err
	}
	refresh := driverRefreshToken{ID: uuid.New(), SessionID: session.ID, TokenHash: hashRefreshToken(refreshToken), ExpiresAt: session.ExpiresAt, CreatedAt: now}
	if err := tx.Create(&refresh).Error; err != nil {
		return TokenResponse{}, fmt.Errorf("store driver refresh token: %w", err)
	}
	cpoID := cpo.ID
	accessToken, accessExpiry, err := service.tokens.Issue(now, account.ID, session.ID, constants.AuthScopeDriver, &cpoID, nil, session.TokenVersion)
	if err != nil {
		return TokenResponse{}, err
	}
	if err := tx.Model(&driverAccount{}).Where("id = ? AND cpo_id = ?", account.ID, cpo.ID).
		Updates(map[string]any{"last_login_at": now, "failed_login_attempts": 0, "locked_until": nil, "updated_at": now}).Error; err != nil {
		return TokenResponse{}, fmt.Errorf("record driver login: %w", err)
	}
	if err := createAudit(tx, account.ID, cpo.ID, "COW_DRIVER_LOGIN_SUCCEEDED", "COW_DRIVER_AUTH_SESSION", session.ID, now); err != nil {
		return TokenResponse{}, err
	}
	return TokenResponse{AccessToken: accessToken, AccessTokenExpiresAt: accessExpiry, RefreshToken: refreshToken,
		SessionExpiresAt: session.ExpiresAt, TokenType: "Bearer", DriverID: account.ID, CPOID: cpo.ID, CPOAppID: cpo.AppID}, nil
}

func (service *Service) createAuthChallengeTx(tx *gorm.DB, account driverAccount, purpose string, metadata RequestMetadata, now time.Time) (ChallengeResponse, error) {
	code, err := service.newCode()
	if err != nil {
		return ChallengeResponse{}, err
	}
	if err := tx.Model(&driverAuthChallenge{}).
		Where("cpo_id = ? AND driver_id = ? AND purpose = ? AND consumed_at IS NULL AND invalidated_at IS NULL", account.CPOID, account.ID, purpose).
		Update("invalidated_at", now).Error; err != nil {
		return ChallengeResponse{}, fmt.Errorf("invalidate prior driver challenges: %w", err)
	}
	challenge := driverAuthChallenge{
		ID: uuid.New(), CPOID: account.CPOID, DriverID: account.ID, Purpose: purpose,
		ExpiresAt: now.Add(service.config.OTPExpiry), MaxAttempts: maxChallengeAttempts,
		ResendAvailableAt: now.Add(service.config.OTPResendCooldown), RequestIP: metadata.IPAddress,
		UserAgent: boundedUserAgent(metadata.UserAgent), CreatedAt: now,
	}
	challenge.CodeHash = service.otpHash(challenge.ID, purpose, code)
	if err := tx.Create(&challenge).Error; err != nil {
		return ChallengeResponse{}, fmt.Errorf("create driver authentication challenge: %w", err)
	}
	template := loginMailTemplate
	payload := cmsmail.MessagePayload{RecipientName: account.FullName, Code: code, ExpiresAt: challenge.ExpiresAt}
	if purpose == purposeReset {
		template = resetMailTemplate
		payload.ChallengeID = challenge.ID.String()
	}
	cpoID := account.CPOID
	if err := service.outbox.EnqueueMessageWithContext(tx, account.Email, template, payload, cmsmail.MessageContext{CPOID: &cpoID}); err != nil {
		return ChallengeResponse{}, err
	}
	return ChallengeResponse{ChallengeID: challenge.ID, ExpiresAt: challenge.ExpiresAt, ResendAvailableAt: challenge.ResendAvailableAt}, nil
}

// lockChallengeForApp locks, in package lock order, the CoW tenant resolved
// from the app ID, the owning Driver account and the challenge row, and
// rejects a challenge that belongs to another CPO.
func (service *Service) lockChallengeForApp(tx *gorm.DB, appID string, id uuid.UUID, purpose string) (tenant, driverAuthChallenge, driverAccount, error) {
	cpo, err := cowTenant(tx, appID, uuid.Nil, true)
	if err != nil {
		return tenant{}, driverAuthChallenge{}, driverAccount{}, err
	}
	var owner struct {
		CPOID    uuid.UUID
		DriverID uuid.UUID
	}
	if err := tx.Model(&driverAuthChallenge{}).Select("cpo_id, driver_id").Where("id = ? AND purpose = ?", id, purpose).Take(&owner).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return tenant{}, driverAuthChallenge{}, driverAccount{}, errInvalidChallenge
		}
		return tenant{}, driverAuthChallenge{}, driverAccount{}, fmt.Errorf("find driver challenge owner: %w", err)
	}
	if owner.CPOID != cpo.ID {
		return tenant{}, driverAuthChallenge{}, driverAccount{}, errInvalidChallenge
	}
	account, err := lockAccount(tx, owner.DriverID, owner.CPOID)
	if err != nil {
		return tenant{}, driverAuthChallenge{}, driverAccount{}, err
	}
	var challenge driverAuthChallenge
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND purpose = ?", id, purpose).First(&challenge).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return tenant{}, driverAuthChallenge{}, driverAccount{}, errInvalidChallenge
		}
		return tenant{}, driverAuthChallenge{}, driverAccount{}, fmt.Errorf("lock driver challenge: %w", err)
	}
	return cpo, challenge, account, nil
}

func lockAccount(tx *gorm.DB, driverID, cpoID uuid.UUID) (driverAccount, error) {
	var account driverAccount
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND cpo_id = ?", driverID, cpoID).First(&account).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return account, errUnauthorized
		}
		return account, fmt.Errorf("lock driver account: %w", err)
	}
	return account, nil
}

func accountUsable(account driverAccount, now time.Time) bool {
	return account.Status == statusActive && (account.LockedUntil == nil || !account.LockedUntil.After(now))
}

func authChallengeUsable(challenge driverAuthChallenge, now time.Time) bool {
	return challenge.ConsumedAt == nil && challenge.InvalidatedAt == nil &&
		challenge.Attempts < challenge.MaxAttempts && now.Before(challenge.ExpiresAt)
}

func recordChallengeFailure(tx *gorm.DB, challenge driverAuthChallenge, now time.Time) error {
	updates := map[string]any{"attempts": challenge.Attempts + 1}
	if challenge.Attempts+1 >= challenge.MaxAttempts {
		updates["invalidated_at"] = now
	}
	if err := tx.Model(&driverAuthChallenge{}).Where("id = ?", challenge.ID).Updates(updates).Error; err != nil {
		return fmt.Errorf("record driver challenge failure: %w", err)
	}
	return nil
}

func (service *Service) recordFailedLogin(ctx context.Context, driverID uuid.UUID, now time.Time) error {
	if err := service.database.WithContext(ctx).Exec(`
		UPDATE cow_driver_accounts
		SET failed_login_attempts = failed_login_attempts + 1,
		    locked_until = CASE WHEN failed_login_attempts + 1 >= ? THEN ? ELSE locked_until END,
		    updated_at = ?
		WHERE id = ?`, service.config.LoginMaxAttempts, now.Add(service.config.LoginLockDuration), now, driverID).Error; err != nil {
		return fmt.Errorf("record failed driver login: %w", err)
	}
	return nil
}
