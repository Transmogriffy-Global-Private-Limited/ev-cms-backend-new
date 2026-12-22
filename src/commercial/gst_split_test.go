package commercial

import (
	"testing"

	"github.com/shopspring/decimal"
)

func TestSplitGST(t *testing.T) {
	d := decimal.RequireFromString
	for _, c := range []struct{ total, cgst, sgst, igst, net, tax string }{
		{"118.00", "9", "9", "0", "100.00", "18.00"},
		{"118.00", "0", "0", "18", "100.00", "18.00"},
		{"0.01", "9", "9", "0", "0.01", "0.00"},
		{"999.99", "9", "9", "0", "847.45", "152.54"},
		{"50.00", "0", "0", "0", "50.00", "0.00"},
	} {
		split, ok := SplitGST(d(c.total), d(c.cgst), d(c.sgst), d(c.igst))
		if !ok || !split.Net.Equal(d(c.net)) || !split.Tax().Equal(d(c.tax)) {
			t.Errorf("%+v: got %+v ok=%v", c, split, ok)
		}
		if sum := split.Net.Add(split.Tax()).Add(split.Rounding); !sum.Equal(d(c.total)) {
			t.Errorf("%s: parts add up to %s", c.total, sum)
		}
	}
	for _, bad := range []string{"-1.00", "1.005"} {
		if _, ok := SplitGST(d(bad), d("9"), d("9"), d("0")); ok {
			t.Errorf("%s was accepted", bad)
		}
	}
}
