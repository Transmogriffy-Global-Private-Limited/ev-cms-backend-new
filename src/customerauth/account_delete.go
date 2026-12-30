package customerauth

// A customer deletes their own account (wallet + accounts, 000110). It is
// immediate and final. It runs the shared lock-out core (nothing open) plus
// the delete-only checks (wallet exactly zero, no top-up started in the last
// 30 minutes and not finished, no open dispute), then erases the personal
// details. Invoices, charge, booking and wallet history, support ticket
// text and the audit log are kept; they now show "Deleted customer".

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	// DeletedCustomerName replaces the name of a deleted customer.
	DeletedCustomerName = "Deleted customer"
	// accountDeletedMailTemplate is the one confirmation mail, sent to the
	// old address just before it is erased.
	accountDeletedMailTemplate = "CUSTOMER_ACCOUNT_DELETED"
	// recentTopUpWindow: a top-up started this recently and not finished
	// may still be paid, so delete waits.
	recentTopUpWindow = 30 * time.Minute
)

// DeleteAccountRequest confirms the delete with the account password.
type DeleteAccountRequest struct {
	Password string `json:"password"`
}

var errDeletePassword = &APIError{http.StatusForbidden, "invalid_password", "The password is not correct."}

// DeletedCustomerEmail is the placeholder address a deleted customer keeps:
// unique, never deliverable, and it frees the real address for a new signup.
func DeletedCustomerEmail(customerID uuid.UUID) string {
	return "deleted-" + customerID.String() + "@deleted.invalid"
}

// DeleteAccount deletes the signed-in customer's account. Refused with
// *LockOutRefusedError (409 account_not_deletable, error.reasons lists every
// reason) while anything is open or the wallet is not exactly zero.
func (service *Service) DeleteAccount(ctx context.Context, principal Principal, request DeleteAccountRequest, metadata RequestMetadata) error {
	if principal.CPOID == uuid.Nil || principal.CustomerID == uuid.Nil {
		return errUnauthorized
	}
	if request.Password == "" || len(request.Password) > 1024 {
		return errDeletePassword
	}
	if err := service.checkRateLimit(ctx, "CUSTOMER_ACCOUNT_DELETE", principal.CustomerID.String()); err != nil {
		return err
	}
	var customer models.Customer
	if err := service.database.WithContext(ctx).Select("id", "password_hash").
		First(&customer, "cpo_id = ? AND id = ? AND status = ?", principal.CPOID, principal.CustomerID, constants.CustomerStatusActive).Error; err != nil {
		return errUnauthorized
	}
	matches, err := security.VerifyPassword(request.Password, customer.PasswordHash)
	if err != nil {
		return fmt.Errorf("verify customer password: %w", err)
	}
	if !matches {
		return errDeletePassword
	}
	verifiedHash := customer.PasswordHash
	erased, err := unusablePasswordHash()
	if err != nil {
		return err
	}
	now := service.now()
	return service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		locked, err := LockOutCustomer(tx, LockOut{
			CPOID: principal.CPOID, CustomerID: principal.CustomerID, To: constants.CustomerStatusDeleted, Now: now,
			RefusedCode:    "account_not_deletable",
			RefusedMessage: "The account cannot be deleted yet. Finish or settle every item listed.",
			Extra: func(tx *gorm.DB, current models.Customer, wallet *models.Wallet) ([]string, error) {
				if current.PasswordHash != verifiedHash {
					// The password changed after it was checked.
					return nil, errDeletePassword
				}
				return deleteOnlyReasons(tx, principal.CPOID, principal.CustomerID, wallet, now.Add(-recentTopUpWindow))
			},
		})
		if err != nil {
			return err
		}
		if err := service.queueAccountDeletedMail(tx, locked.Before, now); err != nil {
			return err
		}
		return eraseCustomer(tx, principal.CPOID, principal.CustomerID, erased, now)
	})
}

// deleteOnlyReasons: the wallet must be exactly zero, no top-up started
// since `since` may still be open, and no dispute may be open.
func deleteOnlyReasons(tx *gorm.DB, cpoID, customerID uuid.UUID, wallet *models.Wallet, since time.Time) ([]string, error) {
	reasons := make([]string, 0, 3)
	if wallet != nil {
		switch wallet.Balance.Sign() {
		case 1:
			reasons = append(reasons, ReasonWalletHasMoney)
		case -1:
			reasons = append(reasons, ReasonWalletOwesMoney)
		}
	}
	var topUps int64
	if err := tx.Model(&models.WalletRechargeOrder{}).
		Where("cpo_id = ? AND customer_id = ? AND status IN ? AND created_at > ?", cpoID, customerID,
			[]constants.WalletRechargeOrderStatus{constants.WalletRechargeOrderStatusProviderPending, constants.WalletRechargeOrderStatusPaymentPending}, since).
		Count(&topUps).Error; err != nil {
		return nil, fmt.Errorf("check recent top-ups: %w", err)
	}
	if topUps > 0 {
		reasons = append(reasons, ReasonTopUpInProgress)
	}
	var disputes int64
	if err := tx.Table("support_tickets").
		Where("cpo_id = ? AND customer_id = ? AND dispute_reason IS NOT NULL AND status IN ?", cpoID, customerID, []string{"OPEN", "IN_PROGRESS"}).
		Count(&disputes).Error; err != nil {
		return nil, fmt.Errorf("check open disputes: %w", err)
	}
	if disputes > 0 {
		reasons = append(reasons, ReasonDisputeOpen)
	}
	return reasons, nil
}

// queueAccountDeletedMail sends one "your account was deleted" mail to the
// old address (only when mail is on). The outbox keeps that address until
// the mail is sent.
func (service *Service) queueAccountDeletedMail(tx *gorm.DB, customer models.Customer, now time.Time) error {
	if !service.mailEnabled || service.outbox == nil {
		return nil
	}
	var cpo models.CPO
	if err := tx.Select("id", "business_name").First(&cpo, "id = ?", customer.CPOID).Error; err != nil {
		return fmt.Errorf("load CPO name: %w", err)
	}
	return service.outbox.EnqueueMessageWithContext(tx, customer.Email, accountDeletedMailTemplate,
		cmsmail.MessagePayload{RecipientName: customer.FullName, CPOName: cpo.BusinessName, OccurredAt: now},
		cmsmail.MessageContext{CPOID: &customer.CPOID})
}

// eraseCustomer removes the personal details of a customer already set to
// DELETED in tx. Star scores of ratings stay (charger averages do not move);
// their comments are blanked.
func eraseCustomer(tx *gorm.DB, cpoID, customerID uuid.UUID, passwordHash string, now time.Time) error {
	if err := tx.Model(&models.Customer{}).Where("cpo_id = ? AND id = ?", cpoID, customerID).Updates(map[string]any{
		"email": DeletedCustomerEmail(customerID), "full_name": DeletedCustomerName, "phone": nil, "password_hash": passwordHash,
		"user_group_id": nil, "last_login_at": nil, "failed_login_attempts": 0, "locked_until": nil, "is_verified": false,
		"password_changed_at": now, "updated_at": now,
	}).Error; err != nil {
		return fmt.Errorf("erase customer details: %w", err)
	}
	statements := []struct {
		what string
		sql  string
	}{
		{"refresh tokens", `DELETE FROM customer_auth_refresh_tokens WHERE session_id IN (SELECT id FROM customer_auth_sessions WHERE cpo_id = ? AND customer_id = ?)`},
		{"logins", `DELETE FROM customer_auth_sessions WHERE cpo_id = ? AND customer_id = ?`},
		{"sign-in codes", `DELETE FROM customer_auth_challenges WHERE cpo_id = ? AND customer_id = ?`},
		{"favourite hubs", `DELETE FROM customer_favorite_hubs WHERE cpo_id = ? AND customer_id = ?`},
		{"favourite chargers", `DELETE FROM customer_favorite_chargers WHERE cpo_id = ? AND customer_id = ?`},
		{"inbox", `DELETE FROM customer_inbox_messages WHERE cpo_id = ? AND customer_id = ?`},
		{"notification choices", `DELETE FROM customer_notification_choices WHERE cpo_id = ? AND customer_id = ?`},
		{"saved vehicles", `DELETE FROM vehicles WHERE cpo_id = ? AND customer_id = ?`},
		{"saved addresses", `DELETE FROM cow_customer_addresses WHERE cpo_id = ? AND customer_id = ?`},
		{"rating comments", `UPDATE customer_ratings SET reason = NULL WHERE cpo_id = ? AND customer_id = ? AND reason IS NOT NULL`},
	}
	for _, statement := range statements {
		if err := tx.Exec(statement.sql, cpoID, customerID).Error; err != nil {
			return fmt.Errorf("erase %s: %w", statement.what, err)
		}
	}
	return nil
}

// unusablePasswordHash hashes a random secret nobody knows, so the password
// column keeps a valid hash that no password matches.
func unusablePasswordHash() (string, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return "", fmt.Errorf("generate erased password: %w", err)
	}
	hash, err := security.HashPassword("Erased-" + strings.ToUpper(hex.EncodeToString(secret)) + "!x")
	if err != nil {
		return "", fmt.Errorf("hash erased password: %w", err)
	}
	return hash, nil
}
