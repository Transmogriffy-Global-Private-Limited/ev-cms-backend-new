package customerauth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The helpers below let CoW ROAMING van booking (src/roaming) apply the same
// customer rules as a charging start without copying them. They change
// nothing for the routes of this package.

// RequireCowCustomer refuses (403 cow_unavailable) a customer whose CPO is
// not ACTIVE with CoW on, or who is not ACTIVE. mutating takes FOR SHARE on
// the CPO row.
func (service *Service) RequireCowCustomer(ctx context.Context, tx *gorm.DB, principal Principal, mutating bool) error {
	return service.requireCowCustomer(ctx, tx, principal, mutating)
}

// RequireCommercialAdmission refuses a new purchase while the CPO
// subscription is expired (403 cpo_subscription_expired), exactly as a
// charging start.
func RequireCommercialAdmission(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error {
	return requireCustomerCommercialAdmission(tx, cpoID, now)
}

// CustomerHasOpenCharging reports an open start or session of the customer
// (ADR 0018 rule 24).
func CustomerHasOpenCharging(tx *gorm.DB, cpoID, customerID uuid.UUID) (bool, error) {
	return customerHasOpenCharging(tx, cpoID, customerID)
}

// ChargingSessionAlreadyOpen is the 409 a start gets while another charge
// of the customer is open.
func ChargingSessionAlreadyOpen() *APIError { return chargingSessionAlreadyOpen() }

// BookingMoney is the money a new ROAMING booking hold may take: the wallet
// balance minus the CPO buffer, minus every hold already outstanding (start
// holds and booking holds), the same rule a charging start applies. Below the
// CPO minimum balance, or with nothing usable, it is zero. With lock, the
// wallet row and then the CPO wallet policy row are locked FOR UPDATE, in the
// start path's order, so a start and a booking cannot both spend the money.
// With lock, a customer who is no longer ACTIVE is refused (403
// customer_not_active).
func BookingMoney(tx *gorm.DB, cpoID, customerID, walletID uuid.UUID, lock bool) (decimal.Decimal, error) {
	query := tx
	if lock {
		query = tx.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var wallet models.Wallet
	if err := query.First(&wallet, "id = ? AND cpo_id = ? AND customer_id = ?", walletID, cpoID, customerID).Error; err != nil {
		return decimal.Zero, fmt.Errorf("load wallet: %w", err)
	}
	if lock {
		// A block or account delete takes this wallet lock before it changes
		// the status (403 customer_not_active once it has).
		if err := requireActiveCustomerUnderLock(tx, cpoID, customerID); err != nil {
			return decimal.Zero, err
		}
	}
	settings := models.Settings{CPOID: cpoID}
	settingsQuery := tx
	if lock {
		settingsQuery = tx.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := settingsQuery.First(&settings, "cpo_id = ?", cpoID).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return decimal.Zero, fmt.Errorf("load CPO wallet policy: %w", err)
	}
	if settings.WalletMinBalance < 0 || settings.WalletBufferMinBalance < 0 {
		return decimal.Zero, errors.New("invalid CPO wallet policy")
	}
	usable, err := usableWalletBalance(wallet.Balance, settings)
	if err != nil {
		return decimal.Zero, nil
	}
	held, err := outstandingWalletHolds(tx, wallet.ID)
	if err != nil {
		return decimal.Zero, err
	}
	available := usable.Sub(held)
	if available.IsNegative() {
		return decimal.Zero, nil
	}
	return available, nil
}

// OutstandingWalletHolds is the money held on a wallet now: charging start
// holds (HELD, RECONCILING) plus van booking holds (HELD). Office wallet
// corrections may not take it away.
func OutstandingWalletHolds(tx *gorm.DB, walletID uuid.UUID) (decimal.Decimal, error) {
	return outstandingWalletHolds(tx, walletID)
}
