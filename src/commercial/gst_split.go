package commercial

import "github.com/shopspring/decimal"

// GSTSplit is a GST-inclusive amount taken apart. Every part is rounded on
// its own; Rounding is what is left, so Net + CGST + SGST + IGST + Rounding
// is always the total.
type GSTSplit struct {
	Net, CGST, SGST, IGST, Rounding decimal.Decimal
}

// Tax is the GST in the amount.
func (split GSTSplit) Tax() decimal.Decimal { return split.CGST.Add(split.SGST).Add(split.IGST) }

// SplitGST takes a GST-inclusive total apart with its frozen rates. Invoices
// and analytics both use it, so their GST agrees to the paisa. It reports
// false for a total or rates that are not valid money or GST.
func SplitGST(total, cgst, sgst, igst decimal.Decimal) (GSTSplit, bool) {
	if total.IsNegative() || !total.Equal(total.Round(2)) || ValidateGSTComponents(&sgst, &cgst, &igst) != nil {
		return GSTSplit{}, false
	}
	base := total.Div(GSTMultiplier(sgst, cgst, igst))
	part := func(rate decimal.Decimal) decimal.Decimal {
		return base.Mul(rate).Div(decimal.NewFromInt(100)).Round(2)
	}
	split := GSTSplit{Net: base.Round(2), CGST: part(cgst), SGST: part(sgst), IGST: part(igst)}
	split.Rounding = total.Sub(split.Net).Sub(split.Tax())
	return split, true
}
