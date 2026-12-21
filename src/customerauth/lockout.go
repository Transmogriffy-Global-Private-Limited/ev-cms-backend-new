package customerauth

// The lock-out core shared by blocking a customer (CPO staff) and a customer
// deleting their own account: one place decides when an account may be shut,
// so the two can never drift apart.
//
// Lock order: the customer's wallet row, then the customer row, both FOR
// UPDATE. A charging start and a van booking placement take the same wallet
// lock and then re-read the customer's status (requireActiveCustomerUnderLock),
// so a start that raced a block either finishes first (and the block sees it
// open) or waits and is refused.

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Reasons a block or delete is refused (error.reasons, every one that applies).
const (
	ReasonChargingOpen      = "CHARGING_OPEN"
	ReasonBookingOpen       = "BOOKING_OPEN"
	ReasonBookingBillUnpaid = "BOOKING_BILL_UNPAID"
	ReasonMoneyHeld         = "MONEY_HELD"
	// Delete only.
	ReasonWalletHasMoney  = "WALLET_HAS_MONEY"
	ReasonWalletOwesMoney = "WALLET_OWES_MONEY"
	ReasonTopUpInProgress = "TOP_UP_IN_PROGRESS"
	ReasonDisputeOpen     = "DISPUTE_OPEN"
)

// Audit actions written by the lock-out core and its callers.
const (
	AuditCustomerBlocked   = "CUSTOMER_BLOCKED"
	AuditCustomerUnblocked = "CUSTOMER_UNBLOCKED"
	AuditCustomerDeleted   = "CUSTOMER_ACCOUNT_DELETED"
	auditEntityCustomer    = "CUSTOMER"
)

// LockOutRefusedError is the 409 of a block or delete while something of
// the customer is still open. Write it with Body().
type LockOutRefusedError struct {
	Code    string
	Message string
	Reasons []string
}

func (err *LockOutRefusedError) Error() string { return err.Code }

// Status is the HTTP status of the refusal (409).
func (err *LockOutRefusedError) Status() int { return http.StatusConflict }

// Body is the JSON error body: the usual code and message plus every reason.
func (err *LockOutRefusedError) Body() map[string]any {
	return map[string]any{"error": map[string]any{
		"code": err.Code, "message": err.Message, "reasons": err.Reasons,
	}}
}

// Errors of the lock-out core when the customer is not ACTIVE.
var (
	ErrCustomerAlreadyBlocked = &APIError{http.StatusConflict, "customer_already_blocked", "This customer is already blocked."}
	ErrCustomerDeleted        = &APIError{http.StatusConflict, "customer_deleted", "This customer deleted their account."}
	ErrCustomerNotFound       = &APIError{http.StatusNotFound, "customer_not_found", "The customer was not found for this CPO."}
)

// LockOut asks the core to shut one customer account.
type LockOut struct {
	CPOID      uuid.UUID
	CustomerID uuid.UUID
	// To is BLOCKED or DELETED.
	To constants.CustomerStatus
	// StaffUserID is the staff member for a block; nil for the customer's own
	// delete.
	StaffUserID *uuid.UUID
	// Reason is the block reason (internal, already validated).
	Reason string
	// RefusedCode and RefusedMessage name the 409 when something is open.
	RefusedCode    string
	RefusedMessage string
	// Extra runs more checks under the same locks (delete only) and returns
	// more reasons.
	Extra func(tx *gorm.DB, customer models.Customer, wallet *models.Wallet) ([]string, error)
	Now   time.Time
}

// LockedOut is what the core saw and did.
type LockedOut struct {
	// Before is the customer row as it was before the change (the delete
	// needs the old name and email for its mail).
	Before models.Customer
	Wallet *models.Wallet
}

// LockOutCustomer shuts one ACTIVE customer account inside tx: it locks the
// wallet and the customer, checks that nothing is open, sets the status, ends
// every login, voids pending sign-in codes and writes the audit row. A refusal
// is *LockOutRefusedError; a customer that is not ACTIVE gets
// ErrCustomerAlreadyBlocked, ErrCustomerDeleted or ErrCustomerNotFound.
func LockOutCustomer(tx *gorm.DB, request LockOut) (LockedOut, error) {
	if request.To != constants.CustomerStatusBlocked && request.To != constants.CustomerStatusDeleted {
		return LockedOut{}, fmt.Errorf("lock out customer: unsupported status %q", request.To)
	}
	var wallet *models.Wallet
	var row models.Wallet
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		First(&row, "cpo_id = ? AND customer_id = ?", request.CPOID, request.CustomerID).Error
	switch {
	case err == nil:
		wallet = &row
	case !errors.Is(err, gorm.ErrRecordNotFound):
		return LockedOut{}, fmt.Errorf("lock customer wallet: %w", err)
	}
	var customer models.Customer
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		First(&customer, "cpo_id = ? AND id = ?", request.CPOID, request.CustomerID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return LockedOut{}, ErrCustomerNotFound
		}
		return LockedOut{}, fmt.Errorf("lock customer: %w", err)
	}
	switch customer.Status {
	case constants.CustomerStatusActive:
	case constants.CustomerStatusBlocked:
		return LockedOut{}, ErrCustomerAlreadyBlocked
	case constants.CustomerStatusDeleted:
		return LockedOut{}, ErrCustomerDeleted
	default:
		return LockedOut{}, fmt.Errorf("lock out customer: unknown status %q", customer.Status)
	}
	reasons, err := openItemReasons(tx, request.CPOID, request.CustomerID, wallet)
	if err != nil {
		return LockedOut{}, err
	}
	if request.Extra != nil {
		more, err := request.Extra(tx, customer, wallet)
		if err != nil {
			return LockedOut{}, err
		}
		reasons = append(reasons, more...)
	}
	if len(reasons) > 0 {
		return LockedOut{}, &LockOutRefusedError{Code: request.RefusedCode, Message: request.RefusedMessage, Reasons: reasons}
	}
	now := request.Now
	updates := map[string]any{"status": request.To, "updated_at": now}
	if request.To == constants.CustomerStatusBlocked {
		reason := request.Reason
		updates["blocked_reason"], updates["blocked_at"], updates["blocked_by_user_id"] = &reason, now, request.StaffUserID
	} else {
		updates["deleted_at"] = now
	}
	if err := tx.Model(&models.Customer{}).Where("cpo_id = ? AND id = ?", request.CPOID, request.CustomerID).
		Updates(updates).Error; err != nil {
		return LockedOut{}, fmt.Errorf("set customer status: %w", err)
	}
	revokeReason := "CUSTOMER_BLOCKED"
	if request.To == constants.CustomerStatusDeleted {
		revokeReason = "ACCOUNT_DELETED"
	}
	if err := revokeCustomerSessionsTx(tx, request.CPOID, request.CustomerID, revokeReason, now); err != nil {
		return LockedOut{}, err
	}
	if err := tx.Model(&models.CustomerAuthChallenge{}).
		Where("cpo_id = ? AND customer_id = ? AND consumed_at IS NULL AND invalidated_at IS NULL", request.CPOID, request.CustomerID).
		Update("invalidated_at", now).Error; err != nil {
		return LockedOut{}, fmt.Errorf("void pending customer sign-in codes: %w", err)
	}
	action, details := AuditCustomerBlocked, models.JSONB{"reason": request.Reason}
	if request.To == constants.CustomerStatusDeleted {
		action, details = AuditCustomerDeleted, models.JSONB{}
	}
	if err := writeCustomerAccountAudit(tx, request.CPOID, request.CustomerID, request.StaffUserID, action, details, now); err != nil {
		return LockedOut{}, err
	}
	return LockedOut{Before: customer, Wallet: wallet}, nil
}

// openItemReasons lists what keeps an account from being shut: an open
// charge or start, an open van booking, a closed booking whose bill is not
// paid yet, and money held on the wallet.
func openItemReasons(tx *gorm.DB, cpoID, customerID uuid.UUID, wallet *models.Wallet) ([]string, error) {
	reasons := make([]string, 0, 4)
	charging, err := customerHasOpenCharging(tx, cpoID, customerID)
	if err != nil {
		return nil, fmt.Errorf("check open charging: %w", err)
	}
	if charging {
		reasons = append(reasons, ReasonChargingOpen)
	}
	booking, err := customerHasOpenBooking(tx, cpoID, customerID)
	if err != nil {
		return nil, fmt.Errorf("check open booking: %w", err)
	}
	if booking {
		reasons = append(reasons, ReasonBookingOpen)
	}
	var unpaid int64
	if err := tx.Table("cow_roaming_bookings").
		Where("cpo_id = ? AND customer_id = ? AND bill_status = ?", cpoID, customerID, "PENDING").
		Limit(1).Count(&unpaid).Error; err != nil {
		return nil, fmt.Errorf("check unpaid booking bills: %w", err)
	}
	if unpaid > 0 {
		reasons = append(reasons, ReasonBookingBillUnpaid)
	}
	if wallet != nil {
		held, err := outstandingWalletHolds(tx, wallet.ID)
		if err != nil {
			return nil, fmt.Errorf("sum money held: %w", err)
		}
		if held.GreaterThan(decimal.Zero) {
			reasons = append(reasons, ReasonMoneyHeld)
		}
	}
	return reasons, nil
}

// writeCustomerAccountAudit writes one audit row about a customer account,
// by a staff member (user_id) or by the customer (details.actor_customer_id).
func writeCustomerAccountAudit(tx *gorm.DB, cpoID, customerID uuid.UUID, staffUserID *uuid.UUID, action string, details models.JSONB, now time.Time) error {
	if staffUserID == nil {
		return createCustomerAudit(tx, customerID, cpoID, action, auditEntityCustomer, customerID, details, now)
	}
	record := models.AuditLog{ID: uuid.New(), CPOID: &cpoID, UserID: staffUserID, Action: action, Entity: auditEntityCustomer,
		EntityID: &customerID, Details: details, CreatedAt: now}
	if err := tx.Create(&record).Error; err != nil {
		return fmt.Errorf("record customer account audit: %w", err)
	}
	return nil
}

// errCustomerNotActive refuses a charging start or a van booking of a
// customer who was blocked or deleted after signing in.
var errCustomerNotActive = &APIError{http.StatusForbidden, "customer_not_active", "This account can no longer start charging or book a van."}

// requireActiveCustomerUnderLock re-reads the customer's status after the
// caller took the wallet lock (race fix: a block or delete holds that lock
// while it changes the status).
func requireActiveCustomerUnderLock(tx *gorm.DB, cpoID, customerID uuid.UUID) error {
	var status string
	if err := tx.Model(&models.Customer{}).Select("status").
		Where("cpo_id = ? AND id = ?", cpoID, customerID).Scan(&status).Error; err != nil {
		return fmt.Errorf("re-read customer status: %w", err)
	}
	if status != string(constants.CustomerStatusActive) {
		return errCustomerNotActive
	}
	return nil
}
