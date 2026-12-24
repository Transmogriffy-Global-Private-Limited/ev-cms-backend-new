package driverauth

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	cmsmiddleware "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/middleware"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const principalContextKey = "ev_cms_cow_driver_principal"

// Authenticate admits a Driver session only while the CPO is ACTIVE, its CoW
// grant is enabled and the Driver account is usable.
func (service *Service) Authenticate() gin.HandlerFunc { return service.authenticate(true) }

// AuthenticateTermination is for logout and session revocation ONLY. It
// accepts any unrevoked, unexpired Driver session so residual sessions can be
// ended after CoW is disabled, the CPO is suspended or the account is held.
func (service *Service) AuthenticateTermination() gin.HandlerFunc { return service.authenticate(false) }

func (service *Service) authenticate(strict bool) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		parts := strings.Fields(strings.TrimSpace(ctx.GetHeader("Authorization")))
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
			writeError(ctx, errUnauthorized)
			ctx.Abort()
			return
		}
		principal, err := service.validateAccess(ctx.Request.Context(), parts[1], strict)
		if err != nil {
			writeError(ctx, err)
			ctx.Abort()
			return
		}
		ctx.Set(principalContextKey, principal)
		cmsmiddleware.SetRequestActor(ctx, cmsmiddleware.RequestActor{
			AuthScope: string(constants.AuthScopeDriver), CPOID: principal.CPOID.String(), UserID: principal.DriverID.String(),
		})
		ctx.Next()
	}
}

// RequireAppID binds the public app header to the authenticated Driver CPO.
func RequireAppID() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		principal, ok := CurrentPrincipal(ctx)
		if !ok {
			writeError(ctx, errForbidden)
			ctx.Abort()
			return
		}
		supplied := strings.TrimSpace(ctx.GetHeader(CPOAppIDHeader))
		if supplied == "" {
			writeError(ctx, missingAppIDError())
			ctx.Abort()
			return
		}
		if len(supplied) != len(principal.CPOAppID) || subtle.ConstantTimeCompare([]byte(supplied), []byte(principal.CPOAppID)) != 1 {
			writeError(ctx, &APIError{403, "cpo_app_id_mismatch", "The CPO app ID does not match the authenticated driver."})
			ctx.Abort()
			return
		}
		ctx.Next()
	}
}

func CurrentPrincipal(ctx *gin.Context) (Principal, bool) {
	value, exists := ctx.Get(principalContextKey)
	if !exists {
		return Principal{}, false
	}
	principal, ok := value.(Principal)
	return principal, ok
}

func (service *Service) ValidateAccess(ctx context.Context, rawToken string) (Principal, error) {
	return service.validateAccess(ctx, rawToken, true)
}

func (service *Service) validateAccess(ctx context.Context, rawToken string, strict bool) (Principal, error) {
	claims, err := service.tokens.Parse(rawToken, service.now())
	if err != nil || claims.Scope != constants.AuthScopeDriver || claims.CPOID == nil || claims.Role != nil {
		return Principal{}, errUnauthorized
	}
	driverID, err := uuid.Parse(claims.Subject)
	if err != nil {
		return Principal{}, errUnauthorized
	}
	var principal Principal
	err = service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var session driverAuthSession
		if err := tx.First(&session, "id = ? AND driver_id = ?", claims.SessionID, driverID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errUnauthorized
			}
			return fmt.Errorf("load driver session: %w", err)
		}
		if session.CPOID == *claims.CPOID && loggedInElsewhere(session) {
			return errLoggedInElsewhere
		}
		now := service.now()
		if session.RevokedAt != nil || !now.Before(session.ExpiresAt) || session.CPOID != *claims.CPOID || session.TokenVersion != claims.TokenVersion {
			return errUnauthorized
		}
		var account driverAccount
		if err := tx.Where("id = ? AND cpo_id = ?", driverID, session.CPOID).First(&account).Error; err != nil {
			return errUnauthorized
		}
		var cpo tenant
		if strict {
			if !accountUsable(account, now) {
				return errUnauthorized
			}
			cpo, err = cowTenant(tx, "", session.CPOID, false)
			if err != nil {
				if apiErr, ok := asAPIError(err); ok {
					return apiErr
				}
				return err
			}
		} else {
			if err := tx.Table("cpos").Select("id, app_id, business_name").Where("id = ?", session.CPOID).Take(&cpo).Error; err != nil {
				return errUnauthorized
			}
		}
		if now.Sub(session.LastSeenAt) >= 5*time.Minute {
			if err := tx.Model(&driverAuthSession{}).Where("id = ?", session.ID).Update("last_seen_at", now).Error; err != nil {
				return fmt.Errorf("touch driver session: %w", err)
			}
		}
		principal = Principal{
			DriverID: account.ID, CPOID: cpo.ID, SessionID: session.ID, CPOAppID: cpo.AppID, TokenVersion: session.TokenVersion,
			Driver: driverView(account), CPO: CPOView{ID: cpo.ID, BusinessName: cpo.BusinessName, AppID: cpo.AppID},
		}
		return nil
	})
	if err != nil {
		if apiErr, ok := asAPIError(err); ok {
			return Principal{}, apiErr
		}
		return Principal{}, err
	}
	return principal, nil
}

func driverView(account driverAccount) DriverView {
	return DriverView{ID: account.ID, Email: account.Email, FullName: account.FullName, Phone: account.Phone,
		Status: account.Status, CreatedAt: account.CreatedAt, LastLoginAt: account.LastLoginAt}
}

func (service *Service) Me(principal Principal) MeResponse {
	return MeResponse{Driver: principal.Driver, CPO: principal.CPO}
}

func (service *Service) ListSessions(ctx context.Context, principal Principal) ([]SessionView, error) {
	var sessions []driverAuthSession
	if err := service.database.WithContext(ctx).Where(
		"cpo_id = ? AND driver_id = ? AND revoked_at IS NULL AND expires_at > ?", principal.CPOID, principal.DriverID, service.now(),
	).Order("created_at DESC").Find(&sessions).Error; err != nil {
		return nil, fmt.Errorf("list driver sessions: %w", err)
	}
	result := make([]SessionView, 0, len(sessions))
	for _, session := range sessions {
		result = append(result, SessionView{ID: session.ID, IPAddress: session.IPAddress, UserAgent: session.UserAgent,
			CreatedAt: session.CreatedAt, LastSeenAt: session.LastSeenAt, ExpiresAt: session.ExpiresAt, IsCurrent: session.ID == principal.SessionID})
	}
	return result, nil
}

func (service *Service) Logout(ctx context.Context, principal Principal) error {
	return service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := service.now()
		if err := revokeSessionTx(tx, principal.SessionID, "DRIVER_LOGOUT", now); err != nil {
			return err
		}
		return createAudit(tx, principal.DriverID, principal.CPOID, "COW_DRIVER_LOGOUT", "COW_DRIVER_AUTH_SESSION", principal.SessionID, now)
	})
}

func (service *Service) LogoutAll(ctx context.Context, principal Principal) error {
	return service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := service.now()
		if err := revokeDriverSessionsTx(tx, principal.CPOID, principal.DriverID, "DRIVER_LOGOUT_ALL", now); err != nil {
			return err
		}
		return createAudit(tx, principal.DriverID, principal.CPOID, "COW_DRIVER_LOGOUT_ALL", "COW_DRIVER_ACCOUNT", principal.DriverID, now)
	})
}

func (service *Service) RevokeSession(ctx context.Context, principal Principal, sessionID uuid.UUID) error {
	return service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&driverAuthSession{}).Where("id = ? AND cpo_id = ? AND driver_id = ?", sessionID, principal.CPOID, principal.DriverID).
			Count(&count).Error; err != nil {
			return fmt.Errorf("find driver session: %w", err)
		}
		if count != 1 {
			return errSessionNotFound
		}
		now := service.now()
		if err := revokeSessionTx(tx, sessionID, "DRIVER_REVOKED", now); err != nil {
			return err
		}
		return createAudit(tx, principal.DriverID, principal.CPOID, "COW_DRIVER_SESSION_REVOKED", "COW_DRIVER_AUTH_SESSION", sessionID, now)
	})
}

// loggedInElsewhere reports that a newer login on another device ended session.
func loggedInElsewhere(session driverAuthSession) bool {
	return session.RevokedAt != nil && session.RevokeReason != nil && *session.RevokeReason == revokeReasonOtherDevice
}

// otherDeviceLastActiveTx returns when the Driver's live sessions were last
// used, or nil when the Driver is not logged in anywhere.
func otherDeviceLastActiveTx(tx *gorm.DB, account driverAccount, now time.Time) (*time.Time, error) {
	var sessions []driverAuthSession
	if err := tx.Where("cpo_id = ? AND driver_id = ? AND revoked_at IS NULL AND expires_at > ?", account.CPOID, account.ID, now).
		Order("last_seen_at DESC").Limit(1).Find(&sessions).Error; err != nil {
		return nil, fmt.Errorf("find other driver sessions: %w", err)
	}
	if len(sessions) == 0 {
		return nil, nil
	}
	return &sessions[0].LastSeenAt, nil
}

func revokeSessionTx(tx *gorm.DB, sessionID uuid.UUID, reason string, now time.Time) error {
	if err := tx.Model(&driverAuthSession{}).Where("id = ? AND revoked_at IS NULL", sessionID).
		Updates(map[string]any{"revoked_at": now, "revoke_reason": reason}).Error; err != nil {
		return fmt.Errorf("revoke driver session: %w", err)
	}
	if err := tx.Model(&driverRefreshToken{}).Where("session_id = ? AND used_at IS NULL AND revoked_at IS NULL", sessionID).
		Update("revoked_at", now).Error; err != nil {
		return fmt.Errorf("revoke driver refresh tokens: %w", err)
	}
	return nil
}

func revokeDriverSessionsTx(tx *gorm.DB, cpoID, driverID uuid.UUID, reason string, now time.Time) error {
	sessionIDs := tx.Model(&driverAuthSession{}).Select("id").Where("cpo_id = ? AND driver_id = ?", cpoID, driverID)
	if err := tx.Model(&driverRefreshToken{}).Where("used_at IS NULL AND revoked_at IS NULL").Where("session_id IN (?)", sessionIDs).
		Update("revoked_at", now).Error; err != nil {
		return fmt.Errorf("revoke all driver refresh tokens: %w", err)
	}
	if err := tx.Model(&driverAuthSession{}).Where("cpo_id = ? AND driver_id = ? AND revoked_at IS NULL", cpoID, driverID).
		Updates(map[string]any{"revoked_at": now, "revoke_reason": reason}).Error; err != nil {
		return fmt.Errorf("revoke all driver sessions: %w", err)
	}
	return nil
}
