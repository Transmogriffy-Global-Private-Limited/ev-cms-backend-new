package cpoanalytics

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

// Money earned is the wallet debits of the range, to the paisa, on the
// Indian day they were taken, and only of this CPO.
func TestMoneyIsTheWalletDebitsWithPostgreSQL(t *testing.T) {
	database := openDatabase(t)
	one, two := newFixture(t, database), newFixture(t, database)
	for index, f := range []*fixture{one, two} {
		hub := f.hub("Hub")
		charger, loose := f.charger("Hub charger", hub, "FIXED"), f.charger("Loose charger", nil, "FIXED")
		c := f.customer("Asha", "500", ist(11, 1, 9, 0))
		add := []string{"118.00", "236.00"}[index]
		// 1 December 00:10 in India is still 30 November in UTC.
		first := f.charge(c, charger, ist(11, 30, 23, 0), ist(12, 1, 0, 5), ist(12, 1, 0, 10), "10", add)
		f.charge(c, loose, ist(12, 2, 9, 0), ist(12, 2, 10, 0), ist(12, 2, 10, 1), "3.333", "99.99")
		f.charge(c, charger, ist(11, 30, 9, 0), ist(11, 30, 10, 0), ist(11, 30, 10, 1), "50", "590.00")
		f.debit(c, first, "11.80", ist(12, 3, 9, 0), "charging-late-completion-"+first.String())
		// None of these is money earned.
		f.exec(`INSERT INTO wallet_transactions (cpo_id, wallet_id, session_id, amount, transaction_type, status, created_at) VALUES (?, ?, ?, 77, 'DEBIT', 'FAILED', ?), (?, ?, ?, 78, 'CREDIT', 'COMPLETED', ?), (?, ?, NULL, 79, 'DEBIT', 'COMPLETED', ?)`,
			f.cpo, c.wallet, first, ist(12, 2, 0, 0), f.cpo, c.wallet, first, ist(12, 2, 0, 0), f.cpo, c.wallet, ist(12, 2, 0, 0))
	}
	start, end := ist(12, 1, 0, 0), ist(12, 4, 0, 0)
	for index, f := range []*fixture{one, two} {
		got, err := LoadTotals(database, f.cpo, start, end, Filter{})
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "total", money(got.Total), []string{"229.79", "347.79"}[index])
		equal(t, "gst", money(got.GST), []string{"35.06", "53.06"}[index])
		equal(t, "late extra gst", money(got.LateExtraGST), "1.80")
		equal(t, "charges", got.Charges, int64(2))
		equal(t, "kwh", kwh(got.KWh), "13.333")
		var debits decimal.Decimal
		if err := database.Raw(`SELECT SUM(amount) FROM wallet_transactions WHERE cpo_id = ? AND transaction_type = 'DEBIT' AND status = 'COMPLETED'
            AND session_id IS NOT NULL AND created_at >= ? AND created_at < ?`, f.cpo, start, end).Row().Scan(&debits); err != nil {
			t.Fatal(err)
		}
		if parts := got.Charging.Add(got.VisitFees).Add(got.CancelFees).Add(got.GST); !got.Total.Equal(debits) || !parts.Equal(debits) {
			t.Errorf("total %s, parts %s, wallet debits %s", got.Total, parts, debits)
		}
		// Every place adds up to the whole.
		sum := decimal.Zero
		for _, site := range []string{"HUB", "COW_FIXED", "COW_ROAMING", SiteUnknown} {
			part, err := LoadTotals(database, f.cpo, start, end, Filter{Site: site})
			if err != nil {
				t.Fatal(err)
			}
			sum = sum.Add(part.Total)
		}
		if !sum.Equal(got.Total) {
			t.Errorf("places add up to %s, total is %s", sum, got.Total)
		}
	}
	if empty, err := LoadTotals(database, one.cpo, end, end.Add(24*time.Hour), Filter{}); err != nil || !empty.Total.IsZero() || empty.Charges != 0 {
		t.Errorf("empty day: %+v, %v", empty, err)
	}
}
