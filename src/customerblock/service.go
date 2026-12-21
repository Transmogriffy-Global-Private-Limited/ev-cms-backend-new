// Package customerblock is the machinery CPO staff routes call to block and
// unblock a customer (wallet + accounts, migration 000110). Blocking ends
// every login of the customer at once and refuses new ones; unblocking lets
// them sign in again.
//
// Block and the customer's own account delete share one lock-out core
// (customerauth.LockOutCustomer), so they can never drift apart.
//
// Every method takes the staff login (auth.Principal); the CPO always comes
// from the login, never from input. Errors are *auth.APIError, except the
// 409 of a block while something is open, which is
// *customerauth.LockOutRefusedError (write it with Status() and Body()).
package customerblock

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
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// BlockRequest blocks a customer. Reason (5 to 500 characters) is required
// and stays internal to the CPO staff.
type BlockRequest struct {
	Reason string `json:"reason"`
}

// View is the customer's account state after a block or unblock.
type View struct {
	CustomerID      uuid.UUID  `json:"customer_id"`
	Status          string     `json:"status"`
	BlockedReason   *string    `json:"blocked_reason,omitempty"`
	BlockedAt       *time.Time `json:"blocked_at,omitempty"`
	BlockedByUserID *uuid.UUID `json:"blocked_by_user_id,omitempty"`
}

// Service blocks and unblocks customers. A nil notifier sends no message.
type Service struct {
	database *gorm.DB
	notifier *notify.Publisher
	now      func() time.Time
}

func NewService(database *gorm.DB) *Service {
	return &Service{database: database, now: func() time.Time { return time.Now().UTC() }}
}

// WithNotifier makes unblock tell the customer (live feed + inbox).
func (service *Service) WithNotifier(notifier *notify.Publisher) *Service {
	service.notifier = notifier
	return service
}

func apiError(status int, code, message string) *auth.APIError {
	return &auth.APIError{Status: status, Code: code, Message: message}
}

var (
	errForbidden  = apiError(http.StatusForbidden, "forbidden", "You do not have access to this operation.")
	errReason     = apiError(http.StatusBadRequest, "invalid_reason", "Type a reason of 5 to 500 characters.")
	errNotBlocked = apiError(http.StatusConflict, "customer_not_blocked", "This customer is not blocked.")
)

// Block blocks one customer (permission customers.block). Refused with
// *customerauth.LockOutRefusedError (409 customer_has_open_items, reasons
// CHARGING_OPEN, BOOKING_OPEN, BOOKING_BILL_UNPAID, MONEY_HELD) while
// anything is open; 409 customer_already_blocked or customer_deleted; 404
// customer_not_found. No message is sent to the customer.
func (service *Service) Block(ctx context.Context, principal auth.Principal, customerID uuid.UUID, request BlockRequest) (View, error) {
	if err := service.authorize(ctx, service.database.WithContext(ctx), principal); err != nil {
		return View{}, err
	}
	reason := strings.TrimSpace(request.Reason)
	if length := utf8.RuneCountInString(reason); length < 5 || length > 500 {
		return View{}, errReason
	}
	staff := principal.UserID
	err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := service.authorize(ctx, tx, principal); err != nil {
			return err
		}
		_, err := customerauth.LockOutCustomer(tx, customerauth.LockOut{
			CPOID: *principal.CPOID, CustomerID: customerID, To: constants.CustomerStatusBlocked,
			StaffUserID: &staff, Reason: reason, Now: service.now(),
			RefusedCode:    "customer_has_open_items",
			RefusedMessage: "The customer has something open. Wait for it to finish, then block.",
		})
		return err
	})
	if err != nil {
		return View{}, staffError(err)
	}
	return service.view(ctx, *principal.CPOID, customerID)
}

// Unblock lets a blocked customer sign in again (permission
// customers.block) and tells them through the inbox ("Account active
// again"). 409 customer_not_blocked or customer_deleted; 404
// customer_not_found.
func (service *Service) Unblock(ctx context.Context, principal auth.Principal, customerID uuid.UUID) (View, error) {
	if err := service.authorize(ctx, service.database.WithContext(ctx), principal); err != nil {
		return View{}, err
	}
	cpoID := *principal.CPOID
	err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := service.authorize(ctx, tx, principal); err != nil {
			return err
		}
		var customer models.Customer
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&customer, "cpo_id = ? AND id = ?", cpoID, customerID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return customerauth.ErrCustomerNotFound
			}
			return fmt.Errorf("lock customer: %w", err)
		}
		switch customer.Status {
		case constants.CustomerStatusBlocked:
		case constants.CustomerStatusDeleted:
			return customerauth.ErrCustomerDeleted
		default:
			return errNotBlocked
		}
		now := service.now()
		if err := tx.Model(&models.Customer{}).Where("cpo_id = ? AND id = ?", cpoID, customerID).Updates(map[string]any{
			"status": constants.CustomerStatusActive, "blocked_reason": nil, "blocked_at": nil, "blocked_by_user_id": nil, "updated_at": now,
		}).Error; err != nil {
			return fmt.Errorf("unblock customer: %w", err)
		}
		details := models.JSONB{}
		if customer.BlockedReason != nil {
			details["previous_reason"] = *customer.BlockedReason
		}
		userID := principal.UserID
		audit := models.AuditLog{ID: uuid.New(), CPOID: &cpoID, UserID: &userID, Action: customerauth.AuditCustomerUnblocked,
			Entity: "CUSTOMER", EntityID: &customerID, Details: details, CreatedAt: now}
		if err := tx.Create(&audit).Error; err != nil {
			return fmt.Errorf("audit unblock: %w", err)
		}
		return service.notifier.Publish(tx, notify.Notice{Type: notify.CustomerAccountUnblocked, CPOID: cpoID,
			CustomerID: &customerID, ResourceID: customerID.String(), Data: models.JSONB{"status": string(constants.CustomerStatusActive)}})
	})
	if err != nil {
		return View{}, staffError(err)
	}
	return service.view(ctx, cpoID, customerID)
}

func (service *Service) view(ctx context.Context, cpoID, customerID uuid.UUID) (View, error) {
	var customer models.Customer
	if err := service.database.WithContext(ctx).First(&customer, "cpo_id = ? AND id = ?", cpoID, customerID).Error; err != nil {
		return View{}, fmt.Errorf("reload customer: %w", err)
	}
	return View{CustomerID: customer.ID, Status: string(customer.Status), BlockedReason: customer.BlockedReason,
		BlockedAt: customer.BlockedAt, BlockedByUserID: customer.BlockedByUserID}, nil
}

func (service *Service) authorize(ctx context.Context, database *gorm.DB, principal auth.Principal) error {
	if principal.Scope != constants.AuthScopeCPO || principal.CPOID == nil || *principal.CPOID == uuid.Nil {
		return errForbidden
	}
	_, allowed, err := auth.EvaluateCPOPermission(ctx, database, principal, cpopermissions.CustomersBlock)
	if err != nil {
		return auth.CPOAuthorizationError(err)
	}
	if !allowed {
		return errForbidden
	}
	return nil
}

// staffError turns the lock-out core's customer errors into staff errors;
// the 409 refusal with reasons stays *customerauth.LockOutRefusedError.
func staffError(err error) error {
	var shared *customerauth.APIError
	if errors.As(err, &shared) {
		return apiError(shared.Status, shared.Code, shared.Message)
	}
	return err
}
