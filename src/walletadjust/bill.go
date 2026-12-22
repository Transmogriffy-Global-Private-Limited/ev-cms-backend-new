package walletadjust

import (
	"fmt"
	"net/http"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// A refund for a charge or booking, and a billing mistake, change a bill that
// had GST on it. They name that bill, so the refund can never be more than was
// paid for it and the GST paper can name its invoice.

var (
	errBillRequired = apiError(http.StatusBadRequest, "bill_required",
		"Pick the charge or van booking this money is about. If it is not about one bill, use Goodwill or Other.")
	errBillNotAllowed = apiError(http.StatusBadRequest, "bill_not_allowed",
		"Only a refund for a charge or booking, or a billing mistake, can name a charge or van booking.")
	errBill        = apiError(http.StatusBadRequest, "invalid_bill", "Name one charge or van booking of this customer.")
	errOtherBill   = apiError(http.StatusBadRequest, "dispute_other_bill", "The linked dispute is about another charge or van booking.")
	errBillNotMade = apiError(http.StatusConflict, "bill_not_ready",
		"This charge or van booking has no bill yet, so there is nothing to correct. Try again once it is billed.")
)

// bill is the charge or van booking an office action is about.
type bill struct{ sessionID, bookingID *uuid.UUID }

func (b bill) none() bool { return b.sessionID == nil && b.bookingID == nil }

func (b bill) same(other bill) bool {
	return sameID(b.sessionID, other.sessionID) && sameID(b.bookingID, other.bookingID)
}

func sameID(a, b *uuid.UUID) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

// needsBill tells whether a reason changes a bill.
func needsBill(reason string) bool {
	return reason == constants.WalletReasonChargeRefund || reason == constants.WalletReasonBillingMistake
}

// resolveBill finds the bill of a request: the one it names, or else the one
// its dispute is about. A charge under a van booking is billed on the booking.
func resolveBill(tx *gorm.DB, cpoID, customerID uuid.UUID, request Request) (bill, error) {
	named := bill{request.ChargingSessionID, request.RoamingBookingID}
	if !needsBill(request.ReasonCategory) {
		if !named.none() {
			return bill{}, errBillNotAllowed
		}
		return bill{}, nil
	}
	if named.sessionID != nil && named.bookingID != nil {
		return bill{}, errBill
	}
	named, err := billedOn(tx, cpoID, customerID, named)
	if err != nil {
		return bill{}, err
	}
	if request.SupportTicketID == nil {
		if named.none() {
			return bill{}, errBillRequired
		}
		return named, nil
	}
	var disputed []struct {
		ChargingSessionID, RoamingBookingID *uuid.UUID
	}
	if err := tx.Raw(`SELECT COALESCE(t.charging_session_id, w.session_id, a.charging_session_id) AS charging_session_id,
            COALESCE(t.roaming_booking_id, w.roaming_booking_id, a.roaming_booking_id) AS roaming_booking_id
        FROM support_tickets t LEFT JOIN wallet_transactions w ON w.cpo_id = t.cpo_id AND w.id = t.wallet_transaction_id
        LEFT JOIN wallet_adjustments a ON a.cpo_id = w.cpo_id AND a.id = w.wallet_adjustment_id
        WHERE t.cpo_id = ? AND t.id = ?`, cpoID, *request.SupportTicketID).Scan(&disputed).Error; err != nil {
		return bill{}, fmt.Errorf("find the bill of a dispute: %w", err)
	}
	about := bill{}
	if len(disputed) == 1 {
		about = bill{disputed[0].ChargingSessionID, disputed[0].RoamingBookingID}
		if about.bookingID != nil {
			about.sessionID = nil
		}
	}
	if about, err = billedOn(tx, cpoID, customerID, about); err != nil {
		return bill{}, err
	}
	switch {
	case named.none() && about.none():
		return bill{}, errBillRequired
	case named.none():
		return about, nil
	case !about.none() && !named.same(about):
		return bill{}, errOtherBill
	}
	return named, nil
}

// billedOn checks that the bill is the customer's own, and turns a charge
// under a van booking into its booking.
func billedOn(tx *gorm.DB, cpoID, customerID uuid.UUID, about bill) (bill, error) {
	if about.none() {
		return about, nil
	}
	var rows []struct{ RoamingBookingID *uuid.UUID }
	query := tx.Table("charging_sessions").Select("roaming_booking_id").Where("cpo_id = ? AND customer_id = ? AND id = ?", cpoID, customerID, about.sessionID)
	if about.bookingID != nil {
		query = tx.Table("cow_roaming_bookings").Select("id AS roaming_booking_id").Where("cpo_id = ? AND customer_id = ? AND id = ?", cpoID, customerID, about.bookingID)
	}
	if err := query.Scan(&rows).Error; err != nil {
		return bill{}, fmt.Errorf("find the bill: %w", err)
	}
	if len(rows) != 1 {
		return bill{}, errBill
	}
	if rows[0].RoamingBookingID != nil {
		return bill{bookingID: rows[0].RoamingBookingID}, nil
	}
	return about, nil
}

// billMoney is what a customer paid for one bill and got back so far.
type billMoney struct {
	BilledAt   *time.Time
	Paid, Back decimal.Decimal
}

// loadBillMoney adds up the wallet rows of a bill: its debits (the bill, late
// extras, corrections that took money) and what the office gave back. The
// caller holds the wallet lock, so two refunds cannot both pass the limit.
func loadBillMoney(tx *gorm.DB, cpoID uuid.UUID, about bill) (billMoney, error) {
	billedAt := `SELECT settled_at FROM charging_sessions WHERE cpo_id = @cpo AND id = @id AND settlement_status = 'SETTLED'`
	column, link, id := "session_id", "charging_session_id", about.sessionID
	if about.bookingID != nil {
		billedAt = `SELECT billed_at FROM cow_roaming_bookings WHERE cpo_id = @cpo AND id = @id AND bill_status = 'BILLED'`
		column, link, id = "roaming_booking_id", "roaming_booking_id", about.bookingID
	}
	var money billMoney
	if err := tx.Raw(`SELECT (`+billedAt+`) AS billed_at,
            (SELECT COALESCE(SUM(amount), 0) FROM wallet_transactions WHERE cpo_id = @cpo AND `+column+` = @id AND transaction_type = 'DEBIT' AND status = 'COMPLETED')
            + (SELECT COALESCE(SUM(amount), 0) FROM wallet_adjustments WHERE cpo_id = @cpo AND `+link+` = @id AND direction = 'DEBIT') AS paid,
            (SELECT COALESCE(SUM(amount), 0) FROM wallet_adjustments WHERE cpo_id = @cpo AND `+link+` = @id AND direction = 'CREDIT') AS back`,
		map[string]any{"cpo": cpoID, "id": *id}).Scan(&money).Error; err != nil {
		return billMoney{}, fmt.Errorf("add up the money of a bill: %w", err)
	}
	return money, nil
}

// checkBill applies the limit and tells which GST paper the action gets.
func checkBill(tx *gorm.DB, cpoID uuid.UUID, about bill, direction string, amount decimal.Decimal, now time.Time) (string, error) {
	money, err := loadBillMoney(tx, cpoID, about)
	if err != nil {
		return "", err
	}
	if money.BilledAt == nil {
		return "", errBillNotMade
	}
	if direction == "DEBIT" {
		return constants.GSTPaperDebitNote, nil
	}
	if left := money.Paid.Sub(money.Back); amount.GreaterThan(left) {
		return "", apiError(http.StatusConflict, "refund_exceeds_paid", fmt.Sprintf(
			"At most %s can go back for this bill: the customer paid %s and already got %s back. Give anything more as Goodwill.",
			decimal.Max(left, decimal.Zero).StringFixed(2), money.Paid.StringFixed(2), money.Back.StringFixed(2)))
	}
	if now.Before(creditNoteDeadline(*money.BilledAt)) {
		return constants.GSTPaperCreditNote, nil
	}
	return constants.GSTPaperTooLate, nil
}

var india = time.FixedZone("IST", 5*3600+30*60)

// creditNoteDeadline is the first moment at which a bill can get no credit
// note any more: the end of 30 November after its financial year (April to
// March, Indian time; CGST Act section 34). An annual return filed earlier
// ends it sooner, which the backend cannot know.
func creditNoteDeadline(billedAt time.Time) time.Time {
	billed := billedAt.In(india)
	year := billed.Year() // the year in which the financial year ends
	if billed.Month() >= time.April {
		year++
	}
	return time.Date(year, time.December, 1, 0, 0, 0, 0, india)
}

// paperMessage tells staff what happens with the GST paper of an action.
func paperMessage(paper *string) string {
	if paper == nil {
		return ""
	}
	switch *paper {
	case constants.GSTPaperCreditNote:
		return "A GST credit note is made for this refund and emailed to the customer."
	case constants.GSTPaperDebitNote:
		return "A GST debit note is made for this amount and emailed to the customer."
	case constants.GSTPaperTooLate:
		return "The money went back, but no GST credit note is made: the last date for this bill, 30 November after its financial year, has passed. The GST already paid on it cannot be reduced."
	}
	return ""
}
