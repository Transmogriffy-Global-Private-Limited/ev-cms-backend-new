package driverauth

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Driver accounts are created by CPO staff (owner decision 2026-12-11), not
// by Driver self-signup. The staff plane (driverduty) owns authorization, the
// CPO lock and the roster row; this file only owns the account row, so that
// no other package writes cow_driver_accounts.

// NewAccount is a staff-entered Driver identity. Email is the login ID.
type NewAccount struct {
	Email    string
	FullName string
	Phone    *string
}

// AccountContact is the staff-editable part of an account. Email is not
// editable: it is the login ID.
type AccountContact struct {
	FullName string
	Phone    *string
}

// NormalizeNewAccount validates and normalizes a staff-entered identity. It
// needs no database and is safe to call before a transaction starts.
func NormalizeNewAccount(input NewAccount) (NewAccount, error) {
	email := normalizeEmail(input.Email)
	if !validEmail(email) {
		return NewAccount{}, &APIError{http.StatusBadRequest, "invalid_email", "A valid email address is required."}
	}
	contact, err := NormalizeAccountContact(AccountContact{FullName: input.FullName, Phone: input.Phone})
	if err != nil {
		return NewAccount{}, err
	}
	return NewAccount{Email: email, FullName: contact.FullName, Phone: contact.Phone}, nil
}

// NormalizeAccountContact validates a full name (1 to 255 characters) and an
// optional phone; a blank phone means none.
func NormalizeAccountContact(input AccountContact) (AccountContact, error) {
	fullName := strings.TrimSpace(input.FullName)
	if fullName == "" || len(fullName) > 255 {
		return AccountContact{}, &APIError{http.StatusBadRequest, "invalid_full_name", "Full name must contain 1 to 255 characters."}
	}
	var phone *string
	if input.Phone != nil {
		value := strings.TrimSpace(*input.Phone)
		if value != "" {
			if !phonePattern.MatchString(value) {
				return AccountContact{}, &APIError{http.StatusBadRequest, "invalid_phone", "Phone must contain 7 to 15 digits with an optional leading +."}
			}
			phone = &value
		}
	}
	return AccountContact{FullName: fullName, Phone: phone}, nil
}

// CreateAccountTx creates an ACTIVE Driver account for staff user actorUserID
// inside the caller's transaction. The caller has already locked and checked
// the CPO. input must come from NormalizeNewAccount. The account gets an
// unusable random password: the Driver sets a real one through the existing
// forgot-password OTP flow before the first login. An email already used by
// a Driver of this CPO returns 409 driver_already_registered.
func CreateAccountTx(tx *gorm.DB, cpoID, actorUserID uuid.UUID, input NewAccount, now time.Time) (uuid.UUID, error) {
	if err := lockAccountIdentity(tx, cpoID, input.Email); err != nil {
		return uuid.Nil, err
	}
	var existing int64
	if err := tx.Model(&driverAccount{}).Where("cpo_id = ? AND email = ?", cpoID, input.Email).Count(&existing).Error; err != nil {
		return uuid.Nil, fmt.Errorf("check existing driver account: %w", err)
	}
	if existing != 0 {
		return uuid.Nil, errAlreadyRegistered
	}
	secret, err := security.RandomToken(32)
	if err != nil {
		return uuid.Nil, err
	}
	passwordHash, err := security.HashPassword(secret)
	if err != nil {
		return uuid.Nil, fmt.Errorf("hash unusable driver password: %w", err)
	}
	account := driverAccount{
		ID: uuid.New(), CPOID: cpoID, Email: input.Email, PasswordHash: passwordHash,
		FullName: input.FullName, Phone: input.Phone, Status: statusActive,
		PasswordChangedAt: now, CreatedAt: now, UpdatedAt: now,
	}
	if err := tx.Create(&account).Error; err != nil {
		return uuid.Nil, fmt.Errorf("create driver account: %w", err)
	}
	if err := staffAudit(tx, actorUserID, cpoID, "COW_DRIVER_ACCOUNT_CREATED", account.ID, now); err != nil {
		return uuid.Nil, err
	}
	return account.ID, nil
}

// UpdateAccountContactTx replaces the Driver's full name and phone for staff
// user actorUserID. input must come from NormalizeAccountContact. It reports
// whether anything changed; an unknown Driver returns ok=false.
func UpdateAccountContactTx(tx *gorm.DB, cpoID, driverID, actorUserID uuid.UUID, input AccountContact, now time.Time) (changed bool, ok bool, err error) {
	var accounts []driverAccount
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND cpo_id = ?", driverID, cpoID).Limit(1).Find(&accounts).Error; err != nil {
		return false, false, fmt.Errorf("load driver account: %w", err)
	}
	if len(accounts) == 0 {
		return false, false, nil
	}
	account := accounts[0]
	if account.FullName == input.FullName && samePhone(account.Phone, input.Phone) {
		return false, true, nil
	}
	if err := tx.Model(&driverAccount{}).Where("id = ? AND cpo_id = ?", driverID, cpoID).
		Updates(map[string]any{"full_name": input.FullName, "phone": input.Phone, "updated_at": now}).Error; err != nil {
		return false, true, fmt.Errorf("update driver account contact: %w", err)
	}
	if err := staffAudit(tx, actorUserID, cpoID, "COW_DRIVER_ACCOUNT_UPDATED", driverID, now); err != nil {
		return false, true, err
	}
	return true, true, nil
}

// lockAccountIdentity serializes account creation per CPO and email. The key
// text is unchanged from the retired signup flow.
func lockAccountIdentity(tx *gorm.DB, cpoID uuid.UUID, email string) error {
	if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))",
		"cow-driver-signup:"+cpoID.String()+":"+normalizeEmail(email)).Error; err != nil {
		return fmt.Errorf("lock driver account identity: %w", err)
	}
	return nil
}

func samePhone(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// staffAudit records a staff action on a Driver account. No email, phone or
// password material is audited.
func staffAudit(tx *gorm.DB, actorUserID, cpoID uuid.UUID, action string, driverID uuid.UUID, now time.Time) error {
	actor := actorUserID
	record := models.AuditLog{
		ID: uuid.New(), CPOID: &cpoID, UserID: &actor, Action: action, Entity: "COW_DRIVER_ACCOUNT", EntityID: &driverID,
		Details: models.JSONB{"actor": "CPO_STAFF"}, CreatedAt: now,
	}
	if err := tx.Create(&record).Error; err != nil {
		return fmt.Errorf("record driver account audit: %w", err)
	}
	return nil
}
