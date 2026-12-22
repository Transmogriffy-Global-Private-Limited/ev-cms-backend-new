package invoice

import (
	"errors"
	"fmt"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// taxNames is the order of the GST lines on a paper. A booking whose parts do
// not add up shows one line, "GST".
var taxNames = []string{"CGST", "SGST", "IGST", "GST"}

// billLeft is what one bill still stands at: its invoice and debit notes, less
// the credit notes made so far.
type billLeft struct {
	total decimal.Decimal
	taxes map[string]decimal.Decimal
}

func (left billLeft) gst() decimal.Decimal {
	sum := decimal.Zero
	for _, amount := range left.taxes {
		sum = sum.Add(amount)
	}
	return sum
}

func (left *billLeft) add(total decimal.Decimal, taxes map[string]decimal.Decimal, sign int64) {
	factor := decimal.NewFromInt(sign)
	left.total = left.total.Add(total.Mul(factor))
	for name, amount := range taxes {
		left.taxes[name] = left.taxes[name].Add(amount.Mul(factor))
	}
}

// settleCreditNote checks a credit note against what is left of its bill (the
// caller holds the invoice row), and lets the refund that finishes the bill
// take exactly the GST that is left, so a bill given back in full, in one or
// many parts, ends at zero taxable value and zero GST.
func settleCreditNote(tx *gorm.DB, row *noteRow, snapshot *noteSnapshot) error {
	left, err := loadBillLeft(tx, *row)
	if err != nil {
		return err
	}
	if row.Total.GreaterThan(left.total) {
		return fmt.Errorf("credit of %s is more than the %s its papers still stand at; a debit note may still be missing", row.Total.StringFixed(2), left.total.StringFixed(2))
	}
	gst := left.gst()
	if row.Total.LessThan(left.total) {
		if row.GST.LessThanOrEqual(gst) {
			return nil
		}
	} else if row.GST.Equal(gst) && left.sameTaxes(snapshot.Taxes) {
		return nil
	}
	gst = decimal.Max(decimal.Zero, decimal.Min(gst, row.Total))
	rates := map[string]string{"GST": snapshot.GSTPercent}
	for _, tax := range snapshot.Taxes {
		rates[tax.Name] = tax.Rate
	}
	taxes := []noteTax{}
	usable := gst.Equal(left.gst())
	for _, name := range taxNames {
		amount := left.taxes[name]
		if amount.IsZero() && (rates[name] == "" || name == "GST") {
			continue
		}
		usable = usable && !amount.IsNegative() && rates[name] != "" && (name != "GST" || len(taxes) == 0)
		taxes = append(taxes, noteTax{Name: name, Rate: rates[name], Amount: amount.StringFixed(2)})
	}
	if !usable {
		taxes = []noteTax{{Name: "GST", Rate: snapshot.GSTPercent, Amount: gst.StringFixed(2)}}
	}
	percent, err := decimal.NewFromString(snapshot.GSTPercent)
	if err != nil {
		return errors.New("credit note has no usable GST percent")
	}
	snapshot.Taxes = taxes
	setNoteAmounts(row.Total, gst, percent, row, snapshot)
	return nil
}

func (left billLeft) sameTaxes(taxes []noteTax) bool {
	shown := noteTaxes(taxes)
	for _, name := range taxNames {
		if !left.taxes[name].Equal(shown[name]) {
			return false
		}
	}
	return true
}

// noteTaxes adds up GST lines by name.
func noteTaxes(taxes []noteTax) map[string]decimal.Decimal {
	result := map[string]decimal.Decimal{}
	for _, tax := range taxes {
		if amount, err := decimal.NewFromString(tax.Amount); err == nil {
			result[tax.Name] = result[tax.Name].Add(amount)
		}
	}
	return result
}

func loadBillLeft(tx *gorm.DB, row noteRow) (billLeft, error) {
	left := billLeft{taxes: map[string]decimal.Decimal{}}
	total, taxes, err := invoiceTaxes(tx, row.SessionInvoiceID, row.BookingInvoiceID)
	if err != nil {
		return left, err
	}
	left.add(total, taxes, 1)
	for _, kind := range []struct {
		noteKind
		sign int64
	}{{debitNotes, 1}, {creditNotes, -1}} {
		query, id := tx.Table(kind.table).Where("session_invoice_id = ?", row.SessionInvoiceID), row.SessionInvoiceID
		if id == nil {
			query = tx.Table(kind.table).Where("booking_invoice_id = ?", row.BookingInvoiceID)
		}
		var notes []noteRow
		if err := query.Find(&notes).Error; err != nil {
			return left, fmt.Errorf("load the %ss of a bill: %w", kind.name, err)
		}
		for _, note := range notes {
			snapshot, err := decodeNoteSnapshot(note.Snapshot)
			if err != nil {
				return left, err
			}
			left.add(note.Total, noteTaxes(snapshot.Taxes), kind.sign)
		}
	}
	return left, nil
}

// invoiceTaxes reads the total and the GST lines of a first invoice, exactly
// as the invoice shows them.
func invoiceTaxes(tx *gorm.DB, sessionInvoiceID, bookingInvoiceID *uuid.UUID) (decimal.Decimal, map[string]decimal.Decimal, error) {
	if sessionInvoiceID == nil {
		var first bookingInvoiceRow
		if err := tx.First(&first, "id = ?", bookingInvoiceID).Error; err != nil {
			return decimal.Zero, nil, fmt.Errorf("load first booking invoice: %w", err)
		}
		invoice, err := decodeBookingSnapshot(first.Snapshot)
		if err != nil {
			return decimal.Zero, nil, err
		}
		base, baseErr := decimal.NewFromString(invoice.Base)
		gst, gstErr := decimal.NewFromString(invoice.GST)
		if err := errors.Join(baseErr, gstErr); err != nil {
			return decimal.Zero, nil, fmt.Errorf("read first booking invoice: %w", err)
		}
		return base.Add(gst), noteTaxes(bookingTaxLines(base, gst, invoice.GSTPercent, invoice.Tax)), nil
	}
	var first models.ChargingSessionInvoice
	if err := tx.First(&first, "id = ?", sessionInvoiceID).Error; err != nil {
		return decimal.Zero, nil, fmt.Errorf("load first invoice: %w", err)
	}
	invoice, err := decodeSnapshot(first.Snapshot)
	if err != nil {
		return decimal.Zero, nil, err
	}
	total, err := decimal.NewFromString(invoice.Commercial.TotalAmount)
	if err != nil {
		return decimal.Zero, nil, fmt.Errorf("read first invoice: %w", err)
	}
	row, parts := noteRow{SessionInvoiceID: sessionInvoiceID}, noteSnapshot{Tax: invoice.Commercial.Tax}
	if err := splitNote(total, &row, &parts); err != nil {
		return decimal.Zero, nil, err
	}
	return total, noteTaxes(parts.Taxes), nil
}
