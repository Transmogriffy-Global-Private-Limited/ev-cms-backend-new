package roaming

import (
	"fmt"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Close reasons written by the trip step.
const (
	CloseNoShow       = "NO_SHOW"
	CloseCannotCharge = "CANNOT_CHARGE"
)

// billing is what one close bills before GST.
type billing struct {
	reason      string
	base        decimal.Decimal
	gstPercent  decimal.Decimal
	wh          *int64
	slab        *int
	roadMeters  *int
	withoutMaps bool
	// pending: the road distance of an en-route cancel is not known yet; the
	// worker bills it later (decision Q6).
	pending bool
}

func freeBill(t terms) billing { return billing{reason: BillFree, gstPercent: t.gstPercent} }

// closeBooking ends every live van row and closes the booking with its bill:
// one debit (or none) and the hold captured or released (rules 17 to 20). It
// sends no message; the caller does.
func (service *Service) closeBooking(tx *gorm.DB, booking *bookingRow, status, reason string, bill billing, now time.Time) error {
	vans, err := loadVans(tx, booking.CPOID, booking.ID, []string{VanOffered, VanAccepted}, true)
	if err != nil {
		return err
	}
	for _, van := range vans {
		if err := endVan(tx, van, VanEnded, reason, now); err != nil {
			return err
		}
	}
	booking.BillReason = &bill.reason
	if bill.pending {
		pending, next, until := BillPending, now.Add(RouteRetryEvery), now.Add(RouteRetryFor)
		percent := bill.gstPercent
		booking.BillStatus, booking.BillNextTryAt, booking.BillRetryUntil, booking.BillGSTPercent = &pending, &next, &until, &percent
	} else if err := service.settleBill(tx, booking, bill, now); err != nil {
		return err
	}
	setStatus(booking, status, now)
	booking.ClosedAt, booking.CloseReason, booking.DueAt = &now, &reason, nil
	booking.CodeCiphertext, booking.CodeKeyID = nil, nil
	return saveBooking(tx, booking, now)
}

// settleBill takes the money: a total above zero is one wallet debit linked
// to the booking (idempotency key per booking, no payments row) and the hold
// is captured; a zero bill releases the hold. Rule 19: the debit is taken in
// full even above the hold and the wallet may go negative.
func (service *Service) settleBill(tx *gorm.DB, booking *bookingRow, bill billing, now time.Time) error {
	base := money(bill.base)
	gst := gstOf(base, bill.gstPercent)
	total := money(base.Add(gst))
	percent := bill.gstPercent
	booking.BillBase, booking.BillGSTPercent, booking.BillGST, booking.BillTotal = &base, &percent, &gst, &total
	booking.BilledWh, booking.FeeSlabOrdinal, booking.FeeRoadMeters, booking.FeeWithoutMaps = bill.wh, bill.slab, bill.roadMeters, bill.withoutMaps
	booking.BilledAt, booking.BillNextTryAt, booking.BillRetryUntil = &now, nil, nil
	if !total.IsPositive() {
		status := BillNone
		booking.BillStatus = &status
		return releaseHold(tx, booking.CPOID, booking.ID, "Booking closed with nothing to pay", now)
	}
	var wallet models.Wallet
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&wallet, "cpo_id = ? AND id = ?", booking.CPOID, booking.WalletID).Error; err != nil {
		return fmt.Errorf("lock booking wallet: %w", err)
	}
	key := "roaming-booking-" + booking.ID.String()
	bookingID := booking.ID
	ledger := models.WalletTransaction{ID: uuid.New(), CPOID: booking.CPOID, WalletID: wallet.ID, RoamingBookingID: &bookingID, Amount: total,
		TransactionType: constants.WalletTransactionTypeDebit, Description: "Van booking " + billDescription(bill.reason),
		IdempotencyKey: &key, Status: constants.FinancialStatusCompleted, CreatedAt: now, UpdatedAt: now}
	if err := tx.Create(&ledger).Error; err != nil {
		return fmt.Errorf("debit booking: %w", err)
	}
	if err := tx.Model(&models.Wallet{}).Where("id = ?", wallet.ID).Updates(map[string]any{"balance": wallet.Balance.Sub(total), "updated_at": now}).Error; err != nil {
		return fmt.Errorf("lower wallet balance: %w", err)
	}
	hold, ok, err := loadHold(tx, booking.CPOID, booking.ID, true)
	if err != nil {
		return err
	}
	if ok && hold.Status == HoldHeld {
		if _, err := changeHold(tx, hold, total, HoldCaptured, "CAPTURED", "Booking billed", nil, now); err != nil {
			return err
		}
	}
	status := BillBilled
	booking.BillStatus, booking.WalletTransactionID = &status, &ledger.ID
	return service.notifier.TellLowBalance(tx, wallet, wallet.Balance.Sub(total))
}

// billDescription is the wallet line text for a bill reason.
func billDescription(reason string) string {
	switch reason {
	case BillEnRouteCancel:
		return "cancelled on the way"
	case BillDoorCancel:
		return "cancelled at the door"
	case BillNoShow:
		return "no-show"
	case BillCannotCharge:
		return "could not charge"
	case BillCharged, BillChargedFault:
		return "charging"
	default:
		return "charge"
	}
}
