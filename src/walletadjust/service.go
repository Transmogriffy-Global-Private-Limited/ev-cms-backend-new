// Package walletadjust is the office wallet credit and correction engine
// (migration 000110): CPO staff with wallets.adjust add money to a customer
// wallet, or fix a wrong amount in either direction, always with a reason.
//
// Every action, in one transaction under the customer's wallet lock: one
// COMPLETED wallet row (no charge, booking or top-up link, so charge and
// booking lists never show it), one wallet_adjustments row (naming the bill for
// a refund or billing mistake, see bill.go), the new balance,
// an audit row and a customer message (live feed + inbox). The staff note is
// internal; the customer sees the reason category's label.
//
// The CPO always comes from the staff login, never from input. Errors are
// *auth.APIError (status, code, message); anything else is a 500.
package walletadjust

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	// IdempotencyKeyHeader names the header the route must pass through.
	IdempotencyKeyHeader = "Idempotency-Key"
	// AuditWalletAdjusted is the audit action of every office wallet action.
	AuditWalletAdjusted = "CUSTOMER_WALLET_ADJUSTED"

	idempotencyPrefix = "office-adjust:"
	maxKeyLength      = 64
	minNote           = 5
	maxNote           = 500
)

// maxBalance is the first amount the wallet column (numeric(14,2)) cannot hold.
var maxBalance = decimal.New(1, 12)

// Request is one office wallet action. Direction may be left out for a
// credit (CREDIT_OFFICE always adds money); a correction must name it.
type Request struct {
	Action          string     `json:"action"`
	Direction       string     `json:"direction,omitempty"`
	Amount          string     `json:"amount"`
	ReasonCategory  string     `json:"reason_category"`
	Note            string     `json:"note"`
	SupportTicketID *uuid.UUID `json:"support_ticket_id,omitempty"`
	// The bill the money is about: one of the two for CHARGE_REFUND and
	// BILLING_MISTAKE (left out when the linked dispute names it), none for the
	// other reasons.
	ChargingSessionID *uuid.UUID `json:"charging_session_id,omitempty"`
	RoamingBookingID  *uuid.UUID `json:"roaming_booking_id,omitempty"`
}

// View is one office wallet action as staff see it.
type View struct {
	ID                  uuid.UUID  `json:"id"`
	CustomerID          uuid.UUID  `json:"customer_id"`
	WalletID            uuid.UUID  `json:"wallet_id"`
	WalletTransactionID uuid.UUID  `json:"wallet_transaction_id"`
	Action              string     `json:"action"`
	Direction           string     `json:"direction"`
	Amount              string     `json:"amount"`
	ReasonCategory      string     `json:"reason_category"`
	ReasonLabel         string     `json:"reason_label"`
	Note                string     `json:"note"`
	SupportTicketID     *uuid.UUID `json:"support_ticket_id,omitempty"`
	ChargingSessionID   *uuid.UUID `json:"charging_session_id,omitempty"`
	RoamingBookingID    *uuid.UUID `json:"roaming_booking_id,omitempty"`
	// GSTPaper is CREDIT_NOTE, DEBIT_NOTE or TOO_LATE (left out when no bill is
	// changed); GSTMessage says it in words for staff.
	GSTPaper        *string   `json:"gst_paper,omitempty"`
	GSTMessage      string    `json:"gst_message,omitempty"`
	CreatedByUserID uuid.UUID `json:"created_by_user_id"`
	CreatedAt       time.Time `json:"created_at"`
}

// Result is the answer of Adjust. Replayed is true when the same
// Idempotency-Key was used before with the same request: nothing changed and
// the first result is returned (the route answers 200 instead of 201).
type Result struct {
	Adjustment     View   `json:"adjustment"`
	WalletBalance  string `json:"wallet_balance"`
	WalletCurrency string `json:"wallet_currency"`
	Replayed       bool   `json:"replayed"`
}

// Service is the engine. A nil notifier sends no customer message.
type Service struct {
	database *gorm.DB
	notifier *notify.Publisher
	now      func() time.Time
}

func NewService(database *gorm.DB) *Service {
	return &Service{database: database, now: func() time.Time { return time.Now().UTC() }}
}

// WithNotifier makes every action tell the customer (live feed + inbox).
func (service *Service) WithNotifier(notifier *notify.Publisher) *Service {
	service.notifier = notifier
	return service
}

func apiError(status int, code, message string) *auth.APIError {
	return &auth.APIError{Status: status, Code: code, Message: message}
}

var (
	errForbidden      = apiError(http.StatusForbidden, "forbidden", "You do not have access to this operation.")
	errKey            = apiError(http.StatusBadRequest, "invalid_idempotency_key", "Send an Idempotency-Key header of 1 to 64 safe characters.")
	errAction         = apiError(http.StatusBadRequest, "invalid_action", "Action must be CREDIT_OFFICE or CORRECTION.")
	errDirection      = apiError(http.StatusBadRequest, "invalid_direction", "A correction needs direction CREDIT or DEBIT; a credit can only be CREDIT.")
	errAmount         = apiError(http.StatusBadRequest, "invalid_amount", "Amount must be a positive INR value with at most two decimal places.")
	errReason         = apiError(http.StatusBadRequest, "invalid_reason_category", "Pick one of the listed reason categories.")
	errNote           = apiError(http.StatusBadRequest, "invalid_note", "Type a note of 5 to 500 characters.")
	errTicket         = apiError(http.StatusBadRequest, "invalid_support_ticket", "The linked ticket must be a dispute of the same customer.")
	errNotFound       = apiError(http.StatusNotFound, "customer_not_found", "The customer was not found for this CPO.")
	errDeleted        = apiError(http.StatusConflict, "customer_deleted", "This customer deleted their account; their wallet cannot change.")
	errTooLarge       = apiError(http.StatusBadRequest, "amount_too_large", "The wallet cannot hold this much money.")
	errBelowAvailable = apiError(http.StatusConflict, "correction_exceeds_available",
		"A correction cannot take the wallet below zero or take money held for a charge or booking in progress.")
	errConflict = apiError(http.StatusConflict, "idempotency_conflict", "This Idempotency-Key was already used for a different wallet action.")
)

// Adjust makes one office wallet action. The caller needs wallets.adjust
// (Owner and Admin by default). Allowed while the customer is blocked (to
// settle up) and while the CPO subscription has expired; refused once the
// customer deleted their account.
func (service *Service) Adjust(ctx context.Context, principal auth.Principal, customerID uuid.UUID, request Request, idempotencyKey string) (Result, error) {
	if err := service.authorize(ctx, service.database.WithContext(ctx), principal); err != nil {
		return Result{}, err
	}
	key, err := validKey(idempotencyKey)
	if err != nil {
		return Result{}, err
	}
	clean, amount, err := validRequest(request)
	if err != nil {
		return Result{}, err
	}
	cpoID := *principal.CPOID
	now := service.now()
	var result Result
	err = service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := service.authorize(ctx, tx, principal); err != nil {
			return err
		}
		var wallet models.Wallet
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			First(&wallet, "cpo_id = ? AND customer_id = ?", cpoID, customerID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errNotFound
			}
			return fmt.Errorf("lock customer wallet: %w", err)
		}
		var customer models.Customer
		if err := tx.Select("id", "status").First(&customer, "cpo_id = ? AND id = ?", cpoID, customerID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errNotFound
			}
			return fmt.Errorf("load customer: %w", err)
		}
		if customer.Status == constants.CustomerStatusDeleted {
			return errDeleted
		}
		if clean.SupportTicketID != nil {
			if err := requireDispute(tx, cpoID, customerID, *clean.SupportTicketID); err != nil {
				return err
			}
		}
		about, err := resolveBill(tx, cpoID, customerID, clean)
		if err != nil {
			return err
		}
		clean.ChargingSessionID, clean.RoamingBookingID = about.sessionID, about.bookingID
		replay, found, err := replayed(tx, cpoID, wallet, key, customerID, clean, amount)
		if err != nil || found {
			result = replay
			return err
		}
		var paper *string
		if !about.none() {
			kind, err := checkBill(tx, cpoID, about, clean.Direction, amount, now)
			if err != nil {
				return err
			}
			paper = &kind
		}
		balance := wallet.Balance.Add(amount)
		if clean.Direction == "DEBIT" {
			held, err := customerauth.OutstandingWalletHolds(tx, wallet.ID)
			if err != nil {
				return fmt.Errorf("sum money held: %w", err)
			}
			balance = wallet.Balance.Sub(amount)
			if balance.Sub(held).IsNegative() {
				return errBelowAvailable
			}
		} else if balance.Abs().GreaterThanOrEqual(maxBalance) {
			return errTooLarge
		}
		row, err := service.write(tx, principal, wallet, clean, paper, amount, key, balance, now)
		if err != nil {
			return err
		}
		result = Result{Adjustment: row, WalletBalance: balance.StringFixed(2), WalletCurrency: wallet.Currency}
		return nil
	})
	if err != nil {
		return Result{}, err
	}
	return result, nil
}

// write stores one action and its side effects (caller holds the wallet lock).
func (service *Service) write(tx *gorm.DB, principal auth.Principal, wallet models.Wallet, request Request, paper *string, amount decimal.Decimal, key string, balance decimal.Decimal, now time.Time) (View, error) {
	cpoID := *principal.CPOID
	label := constants.WalletAdjustmentReasonLabel(request.ReasonCategory)
	description := "Office credit: " + label
	if request.Action == constants.WalletAdjustmentCorrection {
		description = "Office correction: " + label
	}
	transactionType := constants.WalletTransactionTypeCredit
	if request.Direction == "DEBIT" {
		transactionType = constants.WalletTransactionTypeDebit
	}
	storedKey := idempotencyPrefix + key
	transaction := models.WalletTransaction{ID: uuid.New(), CPOID: cpoID, WalletID: wallet.ID, Amount: amount, TransactionType: transactionType,
		Description: description, IdempotencyKey: &storedKey, Status: constants.FinancialStatusCompleted, CreatedAt: now, UpdatedAt: now}
	if err := tx.Create(&transaction).Error; err != nil {
		return View{}, fmt.Errorf("create office wallet row: %w", err)
	}
	adjustment := models.WalletAdjustment{ID: uuid.New(), CPOID: cpoID, CustomerID: wallet.CustomerID, WalletID: wallet.ID, WalletTransactionID: transaction.ID,
		Action: request.Action, Direction: request.Direction, Amount: amount, ReasonCategory: request.ReasonCategory, Note: request.Note,
		SupportTicketID: request.SupportTicketID, ChargingSessionID: request.ChargingSessionID, RoamingBookingID: request.RoamingBookingID, GSTPaper: paper,
		CreatedByUserID: principal.UserID, CreatedAt: now}
	if err := tx.Create(&adjustment).Error; err != nil {
		return View{}, fmt.Errorf("create wallet adjustment: %w", err)
	}
	if err := tx.Model(&models.WalletTransaction{}).Where("cpo_id = ? AND id = ?", cpoID, transaction.ID).
		Update("wallet_adjustment_id", adjustment.ID).Error; err != nil {
		return View{}, fmt.Errorf("link office wallet row: %w", err)
	}
	if err := tx.Model(&models.Wallet{}).Where("cpo_id = ? AND id = ?", cpoID, wallet.ID).
		Updates(map[string]any{"balance": balance, "updated_at": now}).Error; err != nil {
		return View{}, fmt.Errorf("update wallet balance: %w", err)
	}
	details := models.JSONB{"customer_id": wallet.CustomerID.String(), "wallet_adjustment_id": adjustment.ID.String(),
		"wallet_transaction_id": transaction.ID.String(), "action": request.Action, "direction": request.Direction,
		"amount": amount.StringFixed(2), "reason_category": request.ReasonCategory, "note": request.Note}
	if request.SupportTicketID != nil {
		details["support_ticket_id"] = request.SupportTicketID.String()
	}
	if request.ChargingSessionID != nil {
		details["charging_session_id"] = request.ChargingSessionID.String()
	}
	if request.RoamingBookingID != nil {
		details["roaming_booking_id"] = request.RoamingBookingID.String()
	}
	if paper != nil {
		details["gst_paper"] = *paper
	}
	userID := principal.UserID
	audit := models.AuditLog{ID: uuid.New(), CPOID: &cpoID, UserID: &userID, Action: AuditWalletAdjusted, Entity: "CUSTOMER",
		EntityID: &adjustment.CustomerID, Details: details, CreatedAt: now}
	if err := tx.Create(&audit).Error; err != nil {
		return View{}, fmt.Errorf("audit wallet adjustment: %w", err)
	}
	customerID := wallet.CustomerID
	// Feed records carry no money: the app reads the amount from the wallet.
	if err := service.notifier.Publish(tx, notify.Notice{Type: notify.CustomerWalletAdjusted, CPOID: cpoID, CustomerID: &customerID,
		ResourceID: adjustment.ID.String(), Data: models.JSONB{"wallet_adjustment_id": adjustment.ID.String(),
			"wallet_transaction_id": transaction.ID.String(), "kind": constants.WalletRowKind(request.Action),
			"direction": request.Direction, "reason_label": label}}); err != nil {
		return View{}, fmt.Errorf("tell the customer: %w", err)
	}
	return view(adjustment), nil
}

func view(row models.WalletAdjustment) View {
	return View{ID: row.ID, CustomerID: row.CustomerID, WalletID: row.WalletID, WalletTransactionID: row.WalletTransactionID,
		Action: row.Action, Direction: row.Direction, Amount: row.Amount.StringFixed(2), ReasonCategory: row.ReasonCategory,
		ReasonLabel: constants.WalletAdjustmentReasonLabel(row.ReasonCategory), Note: row.Note, SupportTicketID: row.SupportTicketID,
		ChargingSessionID: row.ChargingSessionID, RoamingBookingID: row.RoamingBookingID, GSTPaper: row.GSTPaper, GSTMessage: paperMessage(row.GSTPaper),
		CreatedByUserID: row.CreatedByUserID, CreatedAt: row.CreatedAt}
}

// replayed answers a repeated Idempotency-Key: the first result when the
// request is the same, 409 idempotency_conflict when it is not.
func replayed(tx *gorm.DB, cpoID uuid.UUID, wallet models.Wallet, key string, customerID uuid.UUID, request Request, amount decimal.Decimal) (Result, bool, error) {
	var transaction models.WalletTransaction
	err := tx.First(&transaction, "cpo_id = ? AND wallet_id = ? AND idempotency_key = ?", cpoID, wallet.ID, idempotencyPrefix+key).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Result{}, false, nil
	}
	if err != nil {
		return Result{}, false, fmt.Errorf("find earlier office wallet action: %w", err)
	}
	if transaction.WalletAdjustmentID == nil {
		return Result{}, false, errConflict
	}
	var row models.WalletAdjustment
	if err := tx.First(&row, "cpo_id = ? AND id = ?", cpoID, *transaction.WalletAdjustmentID).Error; err != nil {
		return Result{}, false, fmt.Errorf("load earlier office wallet action: %w", err)
	}
	sameBill := bill{row.ChargingSessionID, row.RoamingBookingID}.same(bill{request.ChargingSessionID, request.RoamingBookingID})
	if row.CustomerID != customerID || row.Action != request.Action || row.Direction != request.Direction || !row.Amount.Equal(amount) ||
		row.ReasonCategory != request.ReasonCategory || row.Note != request.Note || !sameID(row.SupportTicketID, request.SupportTicketID) || !sameBill {
		return Result{}, false, errConflict
	}
	return Result{Adjustment: view(row), WalletBalance: wallet.Balance.StringFixed(2), WalletCurrency: wallet.Currency, Replayed: true}, true, nil
}

// requireDispute accepts only a dispute ticket of the same customer, open or
// closed. Linking does not change the ticket.
func requireDispute(tx *gorm.DB, cpoID, customerID, ticketID uuid.UUID) error {
	var count int64
	if err := tx.Table("support_tickets").
		Where("id = ? AND cpo_id = ? AND customer_id = ? AND channel = 'CUSTOMER_CPO' AND dispute_reason IS NOT NULL", ticketID, cpoID, customerID).
		Count(&count).Error; err != nil {
		return fmt.Errorf("check linked dispute: %w", err)
	}
	if count != 1 {
		return errTicket
	}
	return nil
}

func (service *Service) authorize(ctx context.Context, database *gorm.DB, principal auth.Principal) error {
	if principal.Scope != constants.AuthScopeCPO || principal.CPOID == nil || *principal.CPOID == uuid.Nil {
		return errForbidden
	}
	_, allowed, err := auth.EvaluateCPOPermission(ctx, database, principal, cpopermissions.WalletsAdjust)
	if err != nil {
		return auth.CPOAuthorizationError(err)
	}
	if !allowed {
		return errForbidden
	}
	return nil
}

func validKey(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > maxKeyLength || strings.ContainsAny(value, "\r\n\x00") || !utf8.ValidString(value) {
		return "", errKey
	}
	return value, nil
}

// validRequest checks and normalises a request; the amount comes back parsed.
func validRequest(request Request) (Request, decimal.Decimal, error) {
	request.Action = strings.ToUpper(strings.TrimSpace(request.Action))
	request.Direction = strings.ToUpper(strings.TrimSpace(request.Direction))
	request.ReasonCategory = strings.ToUpper(strings.TrimSpace(request.ReasonCategory))
	request.Note = strings.TrimSpace(request.Note)
	switch request.Action {
	case constants.WalletAdjustmentCreditOffice:
		if request.Direction == "" {
			request.Direction = "CREDIT"
		}
		if request.Direction != "CREDIT" {
			return Request{}, decimal.Zero, errDirection
		}
	case constants.WalletAdjustmentCorrection:
		if request.Direction != "CREDIT" && request.Direction != "DEBIT" {
			return Request{}, decimal.Zero, errDirection
		}
	default:
		return Request{}, decimal.Zero, errAction
	}
	amount, err := decimal.NewFromString(strings.TrimSpace(request.Amount))
	if err != nil || !amount.IsPositive() || !amount.Shift(2).IsInteger() {
		return Request{}, decimal.Zero, errAmount
	}
	if amount.GreaterThanOrEqual(maxBalance) {
		return Request{}, decimal.Zero, errTooLarge
	}
	if constants.WalletAdjustmentReasonLabel(request.ReasonCategory) == "" {
		return Request{}, decimal.Zero, errReason
	}
	if length := utf8.RuneCountInString(request.Note); length < minNote || length > maxNote {
		return Request{}, decimal.Zero, errNote
	}
	if request.SupportTicketID != nil && *request.SupportTicketID == uuid.Nil {
		return Request{}, decimal.Zero, errTicket
	}
	return request, amount, nil
}
