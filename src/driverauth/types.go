package driverauth

import (
	"time"

	"github.com/google/uuid"
)

// Persisted Driver-plane rows. They are package-private so no other package
// can mistake a Driver account for a customer or staff identity.

type driverAccount struct {
	ID                  uuid.UUID `gorm:"type:uuid;primaryKey"`
	CPOID               uuid.UUID `gorm:"type:uuid;not null"`
	Email               string    `gorm:"type:varchar(320);not null"`
	PasswordHash        string    `gorm:"type:varchar(255);not null"`
	FullName            string    `gorm:"type:varchar(255);not null"`
	Phone               *string   `gorm:"type:varchar(16)"`
	Status              string    `gorm:"type:varchar(20);not null"`
	FailedLoginAttempts int       `gorm:"not null;default:0"`
	LockedUntil         *time.Time
	PasswordChangedAt   time.Time `gorm:"not null"`
	LastLoginAt         *time.Time
	CreatedAt           time.Time `gorm:"not null"`
	UpdatedAt           time.Time `gorm:"not null"`
}

func (driverAccount) TableName() string { return "cow_driver_accounts" }

type driverAuthChallenge struct {
	ID                uuid.UUID `gorm:"type:uuid;primaryKey"`
	CPOID             uuid.UUID `gorm:"type:uuid;not null"`
	DriverID          uuid.UUID `gorm:"type:uuid;not null"`
	Purpose           string    `gorm:"type:varchar(30);not null"`
	CodeHash          []byte    `gorm:"type:bytea;not null"`
	ExpiresAt         time.Time `gorm:"not null"`
	ConsumedAt        *time.Time
	InvalidatedAt     *time.Time
	Attempts          int       `gorm:"not null;default:0"`
	MaxAttempts       int       `gorm:"not null"`
	ResendAvailableAt time.Time `gorm:"not null"`
	RequestIP         *string   `gorm:"type:inet"`
	UserAgent         string    `gorm:"type:varchar(512);not null;default:''"`
	CreatedAt         time.Time `gorm:"not null"`
}

func (driverAuthChallenge) TableName() string { return "cow_driver_auth_challenges" }

type driverAuthSession struct {
	ID           uuid.UUID `gorm:"type:uuid;primaryKey"`
	CPOID        uuid.UUID `gorm:"type:uuid;not null"`
	DriverID     uuid.UUID `gorm:"type:uuid;not null"`
	TokenVersion int       `gorm:"not null;default:1"`
	IPAddress    *string   `gorm:"type:inet"`
	UserAgent    string    `gorm:"type:varchar(512);not null;default:''"`
	CreatedAt    time.Time `gorm:"not null"`
	LastSeenAt   time.Time `gorm:"not null"`
	ExpiresAt    time.Time `gorm:"not null"`
	RevokedAt    *time.Time
	RevokeReason *string `gorm:"type:varchar(100)"`
}

func (driverAuthSession) TableName() string { return "cow_driver_auth_sessions" }

type driverRefreshToken struct {
	ID            uuid.UUID `gorm:"type:uuid;primaryKey"`
	SessionID     uuid.UUID `gorm:"type:uuid;not null"`
	TokenHash     string    `gorm:"type:char(64);not null"`
	ExpiresAt     time.Time `gorm:"not null"`
	UsedAt        *time.Time
	RevokedAt     *time.Time
	ReplacementID *uuid.UUID `gorm:"type:uuid"`
	CreatedAt     time.Time  `gorm:"not null"`
}

func (driverRefreshToken) TableName() string { return "cow_driver_auth_refresh_tokens" }

// HTTP payloads.

type LoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// VerifyLoginRequest is the login code plus the Driver's answer about other
// devices: false asks first (409 other_device_active while another device is
// logged in), true logs the others out. An app that does not send the field
// also logs them out, so a Driver with a lost phone is never locked out.
type VerifyLoginRequest struct {
	ChallengeID        uuid.UUID `json:"challenge_id"`
	Code               string    `json:"code"`
	LogOutOtherDevices *bool     `json:"log_out_other_devices"`
}

type ResendRequest struct {
	ChallengeID uuid.UUID `json:"challenge_id"`
}

type RefreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

type ForgotPasswordRequest struct {
	Email string `json:"email"`
}

type ResetPasswordRequest struct {
	ChallengeID uuid.UUID `json:"challenge_id"`
	Code        string    `json:"code"`
	NewPassword string    `json:"new_password"`
}

type ChangePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

type ChallengeResponse struct {
	ChallengeID       uuid.UUID `json:"challenge_id"`
	ExpiresAt         time.Time `json:"expires_at"`
	ResendAvailableAt time.Time `json:"resend_available_at"`
}

type TokenResponse struct {
	AccessToken          string    `json:"access_token"`
	AccessTokenExpiresAt time.Time `json:"access_token_expires_at"`
	RefreshToken         string    `json:"refresh_token"`
	SessionExpiresAt     time.Time `json:"session_expires_at"`
	TokenType            string    `json:"token_type"`
	DriverID             uuid.UUID `json:"driver_id"`
	CPOID                uuid.UUID `json:"cpo_id"`
	CPOAppID             string    `json:"cpo_app_id"`
}

type DriverView struct {
	ID          uuid.UUID  `json:"id"`
	Email       string     `json:"email"`
	FullName    string     `json:"full_name"`
	Phone       *string    `json:"phone,omitempty"`
	Status      string     `json:"status"`
	CreatedAt   time.Time  `json:"created_at"`
	LastLoginAt *time.Time `json:"last_login_at,omitempty"`
}

type CPOView struct {
	ID           uuid.UUID `json:"id"`
	BusinessName string    `json:"business_name"`
	AppID        string    `json:"app_id"`
}

type MeResponse struct {
	Driver DriverView `json:"driver"`
	CPO    CPOView    `json:"cpo"`
}

type SessionView struct {
	ID         uuid.UUID `json:"id"`
	IPAddress  *string   `json:"ip_address,omitempty"`
	UserAgent  string    `json:"user_agent"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	IsCurrent  bool      `json:"is_current"`
}

// Principal is an authenticated Driver session. It carries no customer, staff,
// wallet or operational (duty/dispatch) authority.
type Principal struct {
	DriverID     uuid.UUID
	CPOID        uuid.UUID
	SessionID    uuid.UUID
	CPOAppID     string
	TokenVersion int
	Driver       DriverView
	CPO          CPOView
}

type RequestMetadata struct {
	IPAddress *string
	UserAgent string
}

type APIError struct {
	Status  int
	Code    string
	Message string
}

func (err *APIError) Error() string { return err.Code }

// OtherDeviceActiveError asks the Driver whether to log out the device that is
// still logged in.
type OtherDeviceActiveError struct{ LastActiveAt time.Time }

func (err *OtherDeviceActiveError) Error() string { return errOtherDeviceActive.Code }
func (err *OtherDeviceActiveError) Unwrap() error { return errOtherDeviceActive }
