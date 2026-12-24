package customerauth

// Re-check of top-ups (migration 000116). The app confirms a payment only
// while it is open, so a customer who closes it right after paying would not
// get the money. This worker asks Razorpay about every top-up that was never
// confirmed: 2 minutes after it was asked for, then at growing gaps for 7 days.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	razorpayerrors "github.com/razorpay/razorpay-go/errors"
	"gorm.io/gorm"
)

const (
	// RechargeCheckWorkerName is the top-up re-check worker (platform worker
	// list).
	RechargeCheckWorkerName = "topup-recheck"
	// RechargeCheckEvery is how often the worker looks for due top-ups.
	RechargeCheckEvery = 30 * time.Second

	rechargeCheckFor = 7 * 24 * time.Hour
	// One company's many or slow top-ups must not hold up the others.
	rechargeChecksPerCPO = 20
	rechargeRetryAfter   = 5 * time.Minute
	// An order that is already past the 7 days when it is first looked at
	// gets this many tries, an hour apart, while Razorpay cannot be asked.
	rechargeLastTries = 5
)

// RechargeCheckObserver records worker heartbeats.
type RechargeCheckObserver interface {
	Heartbeat(ctx context.Context, workerName, instanceKey string) error
}

// nextRechargeCheck is the first planned check after now for a top-up asked
// for at created: after 2, 5, 10 and 30 minutes, every hour for the first day,
// then every 6 hours, the last one exactly 7 days after. Nil when none is left.
func nextRechargeCheck(created, now time.Time) *time.Time {
	age := now.Sub(created)
	var next time.Duration
	switch {
	case age < 2*time.Minute:
		next = 2 * time.Minute
	case age < 5*time.Minute:
		next = 5 * time.Minute
	case age < 10*time.Minute:
		next = 10 * time.Minute
	case age < 30*time.Minute:
		next = 30 * time.Minute
	case age < 24*time.Hour:
		next = age.Truncate(time.Hour) + time.Hour
	case age < rechargeCheckFor:
		next = age.Truncate(6*time.Hour) + 6*time.Hour
	default:
		return nil
	}
	at := created.Add(next)
	return &at
}

// RunRechargeCheck runs the re-check until ctx ends.
func (service *Service) RunRechargeCheck(ctx context.Context, interval time.Duration, observer RechargeCheckObserver, instanceKey string) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if observer != nil {
			_ = observer.Heartbeat(ctx, RechargeCheckWorkerName, instanceKey)
		}
		if _, err := service.CheckDueRecharges(ctx); err != nil && ctx.Err() == nil {
			log.Printf("top-up re-check failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// CheckDueRecharges asks Razorpay about every due top-up once and returns how
// many were added to a wallet. No database transaction is open during a call
// to Razorpay. Failures are collected, so one top-up never stops the others.
func (service *Service) CheckDueRecharges(ctx context.Context) (int, error) {
	if service.razorpayResolver == nil || service.razorpayFactory == nil {
		return 0, nil
	}
	var due []models.WalletRechargeOrder
	if err := service.database.WithContext(ctx).Raw(`
		SELECT * FROM (
		    SELECT o.*, row_number() OVER (PARTITION BY o.cpo_id ORDER BY o.next_check_at, o.id) AS place
		      FROM wallet_recharge_orders o WHERE o.next_check_at <= ? AND o.status = ?
		) d WHERE d.place <= ? ORDER BY d.cpo_id, d.place`, service.now(), constants.WalletRechargeOrderStatusPaymentPending, rechargeChecksPerCPO).Scan(&due).Error; err != nil {
		return 0, fmt.Errorf("load due top-ups: %w", err)
	}
	credited := 0
	var failures []error
	clients := map[uuid.UUID]RazorpayClient{}
	unreachable := map[uuid.UUID]bool{}
	for _, order := range due {
		if ctx.Err() != nil {
			break
		}
		if unreachable[order.CPOID] {
			failures = append(failures, service.postponeRechargeCheck(ctx, order))
			continue
		}
		client, known := clients[order.CPOID]
		if !known {
			credentials, err := service.razorpayResolver(ctx, order.CPOID)
			if err != nil {
				failures = append(failures, fmt.Errorf("top-up %s: Razorpay keys: %w", order.ID, err), service.rechargeCheckFailed(ctx, order))
				continue
			}
			client = service.razorpayFactory(credentials)
			clients[order.CPOID] = client
		}
		payments, err := client.FetchOrderPayments(rechargeProviderOrderID(order))
		if err != nil {
			// A refused request is about this order or the keys and answers at
			// once. Anything else means Razorpay is slow or down: leave the
			// company's other top-ups for a later pass.
			var refused *razorpayerrors.BadRequestError
			unreachable[order.CPOID] = !errors.As(err, &refused)
			failures = append(failures, fmt.Errorf("top-up %s: ask Razorpay: %w", order.ID, err), service.rechargeCheckFailed(ctx, order))
			continue
		}
		added, err := service.applyRechargeCheck(ctx, order, payments)
		if err != nil {
			failures = append(failures, fmt.Errorf("top-up %s: %w", order.ID, err), service.rechargeCheckFailed(ctx, order))
			continue
		}
		if added {
			credited++
		}
	}
	return credited, errors.Join(failures...)
}

// applyRechargeCheck acts on what Razorpay said about one order: adds a
// payment that is safe to add, marks received money that is not for the
// office, and otherwise plans the next check.
func (service *Service) applyRechargeCheck(ctx context.Context, order models.WalletRechargeOrder, payments []map[string]interface{}) (bool, error) {
	var unsafe map[string]interface{}
	unsafeReason := ""
	for _, data := range payments {
		reason := rechargeRefundReason(data)
		if reason == "" {
			if rechargePaymentStatus(data) != constants.WalletRechargePaymentStatusCaptured {
				continue
			}
			reason = rechargeMismatchReason(order, data)
		}
		if reason != "" {
			if unsafe == nil {
				unsafe, unsafeReason = data, reason
			}
			continue
		}
		payment := buildRechargePayment(order, data, providerString(data, "id"), "", constants.WalletRechargePaymentStatusCaptured, false, service.now())
		officeReason, err := service.creditCapturedRecharge(ctx, order, payment, true)
		return err == nil && officeReason == "", err
	}
	if unsafe != nil {
		return false, service.markRechargeForOffice(ctx, order, unsafe, unsafeReason)
	}
	return false, service.planRechargeCheck(ctx, order, nextRechargeCheck(order.CreatedAt, service.now()))
}

// rechargeRefundReason: any refund, whole or part, means the money must not be
// added by itself. Razorpay can still call a refunded payment captured.
func rechargeRefundReason(data map[string]interface{}) string {
	refunded, _ := providerInt64(data, "amount_refunded")
	status := strings.ToLower(providerString(data, "status"))
	refundStatus := strings.ToLower(providerString(data, "refund_status"))
	if refunded <= 0 && status != "refunded" && refundStatus != "full" && refundStatus != "partial" {
		return ""
	}
	amount, known := providerInt64(data, "amount")
	if status == "refunded" || refundStatus == "full" || (known && refunded >= amount) {
		return constants.RechargeOfficeRefunded
	}
	return constants.RechargeOfficePartlyRefunded
}

func rechargeMismatchReason(order models.WalletRechargeOrder, data map[string]interface{}) string {
	amount, ok := providerInt64(data, "amount")
	if !ok || amount != order.AmountMinor || providerString(data, "currency") != order.Currency ||
		providerString(data, "id") == "" || providerString(data, "order_id") != rechargeProviderOrderID(order) {
		return constants.RechargeOfficeAmountMismatch
	}
	return ""
}

// rechargeCreditBlocker is why a good payment must still not be added by
// itself. The caller holds the wallet lock, which an account delete and an
// office credit also need, so the answer cannot change before the commit.
func rechargeCreditBlocker(tx *gorm.DB, order models.WalletRechargeOrder) (string, error) {
	var facts struct {
		Deleted        bool
		OfficeCredited bool
	}
	if err := tx.Raw(`SELECT c.status = ? AS deleted, EXISTS (
		    SELECT 1 FROM wallet_adjustments a WHERE a.cpo_id = c.cpo_id AND a.customer_id = c.id
		       AND a.reason_category = ? AND a.direction = 'CREDIT' AND a.created_at >= ?) AS office_credited
		  FROM customers c WHERE c.cpo_id = ? AND c.id = ?`,
		constants.CustomerStatusDeleted, constants.WalletReasonPaidNotCredited, order.CreatedAt, order.CPOID, order.CustomerID).Scan(&facts).Error; err != nil {
		return "", fmt.Errorf("check recharge customer: %w", err)
	}
	switch {
	case facts.Deleted:
		return constants.RechargeOfficeAccountDeleted, nil
	case facts.OfficeCredited:
		return constants.RechargeOfficeCredited, nil
	}
	return "", nil
}

// markRechargeForOffice keeps the payment that was received but not added, and
// stops the checks. An order that was paid in the meantime is left alone.
func (service *Service) markRechargeForOffice(ctx context.Context, order models.WalletRechargeOrder, data map[string]interface{}, reason string) error {
	return service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		locked, err := lockRechargeOrder(tx, order)
		if err != nil || locked.Status == constants.WalletRechargeOrderStatusPaid {
			return err
		}
		now := service.now()
		amount, _ := providerInt64(data, "amount")
		id := providerString(data, "id")
		// The payments table holds INR amounts above zero only.
		if id != "" && amount > 0 && providerString(data, "currency") == walletRechargeCurrency {
			payment := buildRechargePayment(order, data, id, "", constants.WalletRechargePaymentStatusCaptured, false, now)
			payment.AmountMinor = amount
			if err := upsertRechargePayment(tx, payment); err != nil {
				return err
			}
		}
		return markRechargeForOfficeTx(tx, locked, reason, now)
	})
}

func markRechargeForOfficeTx(tx *gorm.DB, order models.WalletRechargeOrder, reason string, now time.Time) error {
	if err := tx.Model(&models.WalletRechargeOrder{}).Where("cpo_id = ? AND id = ?", order.CPOID, order.ID).Updates(map[string]interface{}{
		"office_reason": reason, "next_check_at": nil, "check_count": gorm.Expr("check_count + 1"), "updated_at": now,
	}).Error; err != nil {
		return fmt.Errorf("mark recharge order for the office: %w", err)
	}
	return nil
}

// rechargeCheckFailed plans the next check after a failed one. After the last
// one nobody knows whether the money was paid, so the office is asked to look.
func (service *Service) rechargeCheckFailed(ctx context.Context, order models.WalletRechargeOrder) error {
	now := service.now()
	next := nextRechargeCheck(order.CreatedAt, now)
	if next == nil {
		if order.CheckCount+1 >= rechargeLastTries {
			return service.updateOpenRecharge(ctx, order, map[string]interface{}{"office_reason": constants.RechargeOfficeNotChecked, "next_check_at": nil})
		}
		retry := now.Add(time.Hour)
		next = &retry
	}
	return service.planRechargeCheck(ctx, order, next)
}

func (service *Service) planRechargeCheck(ctx context.Context, order models.WalletRechargeOrder, next *time.Time) error {
	return service.updateOpenRecharge(ctx, order, map[string]interface{}{"next_check_at": next, "check_count": gorm.Expr("check_count + 1")})
}

// postponeRechargeCheck moves a check that was not made.
func (service *Service) postponeRechargeCheck(ctx context.Context, order models.WalletRechargeOrder) error {
	return service.updateOpenRecharge(ctx, order, map[string]interface{}{"next_check_at": service.now().Add(rechargeRetryAfter)})
}

// updateOpenRecharge changes the plan of an order that is still being checked;
// one that was paid or marked since is left alone.
func (service *Service) updateOpenRecharge(ctx context.Context, order models.WalletRechargeOrder, updates map[string]interface{}) error {
	if err := service.database.WithContext(ctx).Model(&models.WalletRechargeOrder{}).
		Where("cpo_id = ? AND id = ? AND status = ? AND next_check_at IS NOT NULL", order.CPOID, order.ID, constants.WalletRechargeOrderStatusPaymentPending).Updates(updates).Error; err != nil {
		return fmt.Errorf("plan next top-up check: %w", err)
	}
	return nil
}

// rechargeOfficeError tells the app why the paid money was not added.
func rechargeOfficeError(reason string) *APIError {
	switch reason {
	case constants.RechargeOfficeRefunded, constants.RechargeOfficePartlyRefunded:
		return &APIError{http.StatusConflict, "payment_refunded", "This payment was refunded, so it was not added to your wallet. Contact the operator if this looks wrong."}
	default:
		return &APIError{http.StatusConflict, "recharge_needs_office", "This payment was not added automatically. Check your wallet: the operator may already have added it. If the money is missing, contact the operator."}
	}
}
