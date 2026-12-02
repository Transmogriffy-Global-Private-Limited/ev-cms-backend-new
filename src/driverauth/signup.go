package driverauth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Signup stores a pending Driver account and mails a verification OTP. The
// account exists only after Verify proves control of the email.
func (service *Service) Signup(ctx context.Context, appID string, request SignupRequest, metadata RequestMetadata) (ChallengeResponse, error) {
	appID = strings.TrimSpace(appID)
	if appID == "" {
		return ChallengeResponse{}, missingAppIDError()
	}
	email := normalizeEmail(request.Email)
	if !validEmail(email) {
		return ChallengeResponse{}, &APIError{http.StatusBadRequest, "invalid_email", "A valid email address is required."}
	}
	fullName := strings.TrimSpace(request.FullName)
	if fullName == "" || len(fullName) > 255 {
		return ChallengeResponse{}, &APIError{http.StatusBadRequest, "invalid_full_name", "Full name must contain 1 to 255 characters."}
	}
	var phone *string
	if request.Phone != nil {
		value := strings.TrimSpace(*request.Phone)
		if !phonePattern.MatchString(value) {
			return ChallengeResponse{}, &APIError{http.StatusBadRequest, "invalid_phone", "Phone must contain 7 to 15 digits with an optional leading +."}
		}
		phone = &value
	}
	if err := security.ValidatePassword(request.Password); err != nil {
		return ChallengeResponse{}, &APIError{http.StatusBadRequest, "invalid_password", err.Error()}
	}
	if !service.mailEnabled {
		return ChallengeResponse{}, errMailUnavailable
	}
	if err := service.checkRateLimit(ctx, "DRIVER_SIGNUP_IP", rateLimitAddress(metadata)); err != nil {
		return ChallengeResponse{}, err
	}
	if err := service.checkRateLimit(ctx, "DRIVER_SIGNUP_EMAIL", appID+"\x00"+email); err != nil {
		return ChallengeResponse{}, err
	}
	passwordHash, err := security.HashPassword(request.Password)
	if err != nil {
		return ChallengeResponse{}, fmt.Errorf("hash driver signup password: %w", err)
	}
	var response ChallengeResponse
	err = service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		cpo, err := cowTenant(tx, appID, uuid.Nil, true)
		if err != nil {
			return err
		}
		response, err = service.createSignupChallenge(tx, cpo.ID, email, passwordHash, fullName, phone, metadata, service.now())
		return err
	})
	return response, err
}

func (service *Service) VerifySignup(ctx context.Context, appID string, request ChallengeRequest, metadata RequestMetadata) (SignupResponse, error) {
	appID = strings.TrimSpace(appID)
	if appID == "" {
		return SignupResponse{}, missingAppIDError()
	}
	if request.ChallengeID == uuid.Nil || !validOTP(request.Code) {
		return SignupResponse{}, errInvalidChallenge
	}
	if err := service.checkRateLimit(ctx, "VERIFY_DRIVER_SIGNUP", rateLimitAddress(metadata)); err != nil {
		return SignupResponse{}, err
	}
	var response SignupResponse
	var outcome error
	err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Lock order everywhere in this package: CPO row (SHARE), then the
		// signup advisory lock / account row, then the challenge row.
		cpo, err := cowTenant(tx, appID, uuid.Nil, true)
		if err != nil {
			if _, ok := asAPIError(err); !ok {
				return err
			}
			outcome = err
			return nil
		}
		challenge, err := service.lockSignupChallenge(tx, request.ChallengeID)
		if err != nil {
			outcome = err
			return nil
		}
		if cpo.ID != challenge.CPOID {
			outcome = errInvalidChallenge
			return nil
		}
		now := service.now()
		if !signupUsable(challenge, now) {
			outcome = errInvalidChallenge
			return nil
		}
		if !service.otpMatches(challenge.ID, "DRIVER_SIGNUP", request.Code, challenge.CodeHash) {
			updates := map[string]any{"attempts": challenge.Attempts + 1}
			if challenge.Attempts+1 >= challenge.MaxAttempts {
				updates["invalidated_at"] = now
				updates["password_hash"] = "INVALIDATED"
			}
			if err := tx.Model(&driverSignupChallenge{}).Where("id = ?", challenge.ID).Updates(updates).Error; err != nil {
				return fmt.Errorf("record driver signup failure: %w", err)
			}
			outcome = errInvalidChallenge
			return nil
		}
		if err := tx.Model(&driverSignupChallenge{}).Where("id = ? AND consumed_at IS NULL", challenge.ID).
			Updates(map[string]any{"consumed_at": now, "password_hash": "CONSUMED"}).Error; err != nil {
			return fmt.Errorf("consume driver signup challenge: %w", err)
		}
		var existing int64
		if err := tx.Model(&driverAccount{}).Where("cpo_id = ? AND email = ?", challenge.CPOID, challenge.Email).Count(&existing).Error; err != nil {
			return fmt.Errorf("check existing driver account: %w", err)
		}
		if existing != 0 {
			outcome = errAlreadyRegistered
			return nil
		}
		account := driverAccount{
			ID: uuid.New(), CPOID: challenge.CPOID, Email: challenge.Email, PasswordHash: challenge.PasswordHash,
			FullName: challenge.FullName, Phone: challenge.Phone, Status: statusActive,
			PasswordChangedAt: now, CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(&account).Error; err != nil {
			return fmt.Errorf("create driver account: %w", err)
		}
		if err := createAudit(tx, account.ID, account.CPOID, "COW_DRIVER_SIGNED_UP", "COW_DRIVER_ACCOUNT", account.ID, now); err != nil {
			return err
		}
		response = SignupResponse{DriverID: account.ID, CPOID: account.CPOID}
		return nil
	})
	if err != nil {
		return SignupResponse{}, err
	}
	if outcome != nil {
		return SignupResponse{}, outcome
	}
	return response, nil
}

func (service *Service) ResendSignup(ctx context.Context, appID string, request ResendRequest, metadata RequestMetadata) (ChallengeResponse, error) {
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
	if err := service.checkRateLimit(ctx, "RESEND_DRIVER_SIGNUP", rateLimitAddress(metadata)); err != nil {
		return ChallengeResponse{}, err
	}
	var response ChallengeResponse
	var outcome error
	err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Lock order everywhere in this package: CPO row (SHARE), then the
		// signup advisory lock / account row, then the challenge row.
		cpo, err := cowTenant(tx, appID, uuid.Nil, true)
		if err != nil {
			if _, ok := asAPIError(err); !ok {
				return err
			}
			outcome = err
			return nil
		}
		challenge, err := service.lockSignupChallenge(tx, request.ChallengeID)
		if err != nil {
			outcome = err
			return nil
		}
		now := service.now()
		if cpo.ID != challenge.CPOID || challenge.ConsumedAt != nil || challenge.InvalidatedAt != nil ||
			!now.Before(challenge.ExpiresAt) || now.Before(challenge.ResendAvailableAt) {
			outcome = errInvalidChallenge
			return nil
		}
		response, err = service.createSignupChallenge(tx, challenge.CPOID, challenge.Email, challenge.PasswordHash,
			challenge.FullName, challenge.Phone, metadata, now)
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

// createSignupChallenge replaces any open challenge for the CPO/email so an
// older OTP or password hash can never complete the newer request.
func (service *Service) createSignupChallenge(tx *gorm.DB, cpoID uuid.UUID, email, passwordHash, fullName string, phone *string, metadata RequestMetadata, now time.Time) (ChallengeResponse, error) {
	if err := lockSignupIdentity(tx, cpoID, email); err != nil {
		return ChallengeResponse{}, err
	}
	if err := tx.Model(&driverSignupChallenge{}).
		Where("cpo_id = ? AND email = ? AND consumed_at IS NULL AND invalidated_at IS NULL", cpoID, email).
		Updates(map[string]any{"invalidated_at": now, "password_hash": "INVALIDATED"}).Error; err != nil {
		return ChallengeResponse{}, fmt.Errorf("replace driver signup challenge: %w", err)
	}
	code, err := service.newCode()
	if err != nil {
		return ChallengeResponse{}, err
	}
	challenge := driverSignupChallenge{
		ID: uuid.New(), CPOID: cpoID, Email: email, PasswordHash: passwordHash, FullName: fullName, Phone: phone,
		ExpiresAt: now.Add(service.config.OTPExpiry), MaxAttempts: maxChallengeAttempts,
		ResendAvailableAt: now.Add(service.config.OTPResendCooldown), RequestIP: metadata.IPAddress,
		UserAgent: boundedUserAgent(metadata.UserAgent), CreatedAt: now,
	}
	challenge.CodeHash = service.otpHash(challenge.ID, "DRIVER_SIGNUP", code)
	if err := tx.Create(&challenge).Error; err != nil {
		return ChallengeResponse{}, fmt.Errorf("create driver signup challenge: %w", err)
	}
	if err := service.outbox.EnqueueMessageWithContext(tx, email, signupMailTemplate,
		cmsmail.MessagePayload{RecipientName: fullName, Code: code, ExpiresAt: challenge.ExpiresAt},
		cmsmail.MessageContext{CPOID: &cpoID}); err != nil {
		return ChallengeResponse{}, err
	}
	return ChallengeResponse{ChallengeID: challenge.ID, ExpiresAt: challenge.ExpiresAt, ResendAvailableAt: challenge.ResendAvailableAt}, nil
}

// lockSignupChallenge takes the CPO/email advisory lock first, then the row
// lock, the same order createSignupChallenge uses.
func (service *Service) lockSignupChallenge(tx *gorm.DB, id uuid.UUID) (driverSignupChallenge, error) {
	var identity struct {
		CPOID uuid.UUID
		Email string
	}
	if err := tx.Model(&driverSignupChallenge{}).Select("cpo_id, email").Where("id = ?", id).Take(&identity).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return driverSignupChallenge{}, errInvalidChallenge
		}
		return driverSignupChallenge{}, fmt.Errorf("find driver signup challenge: %w", err)
	}
	if err := lockSignupIdentity(tx, identity.CPOID, identity.Email); err != nil {
		return driverSignupChallenge{}, err
	}
	var challenge driverSignupChallenge
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&challenge, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return challenge, errInvalidChallenge
		}
		return challenge, fmt.Errorf("lock driver signup challenge: %w", err)
	}
	return challenge, nil
}

func lockSignupIdentity(tx *gorm.DB, cpoID uuid.UUID, email string) error {
	if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))",
		"cow-driver-signup:"+cpoID.String()+":"+normalizeEmail(email)).Error; err != nil {
		return fmt.Errorf("lock driver signup identity: %w", err)
	}
	return nil
}

func signupUsable(challenge driverSignupChallenge, now time.Time) bool {
	return challenge.ConsumedAt == nil && challenge.InvalidatedAt == nil &&
		challenge.Attempts < challenge.MaxAttempts && now.Before(challenge.ExpiresAt)
}
