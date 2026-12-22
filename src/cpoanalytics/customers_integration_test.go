package cpoanalytics

import (
	"slices"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func (f *fixture) topUp(c testCustomer, amount string, at time.Time) {
	f.t.Helper()
	order := uuid.New()
	f.exec(`INSERT INTO wallet_recharge_orders (id, cpo_id, customer_id, wallet_id, idempotency_key, amount_minor, receipt, status) VALUES (?, ?, ?, ?, ?, (?::numeric * 100)::bigint, 'r', 'PAID')`,
		order, f.cpo, c.id, c.wallet, order.String(), amount)
	f.exec(`INSERT INTO wallet_transactions (cpo_id, wallet_id, recharge_order_id, amount, transaction_type, status, created_at) VALUES (?, ?, ?, ?, 'CREDIT', 'COMPLETED', ?)`, f.cpo, c.wallet, order, amount, at)
}

func (f *fixture) office(c testCustomer, action, direction, amount, reason string, at time.Time) {
	f.t.Helper()
	id, transaction := uuid.New(), uuid.New()
	f.exec(`INSERT INTO wallet_transactions (id, cpo_id, wallet_id, amount, transaction_type, status, created_at) VALUES (?, ?, ?, ?, ?, 'COMPLETED', ?)`, transaction, f.cpo, c.wallet, amount, direction, at)
	f.exec(`INSERT INTO wallet_adjustments (id, cpo_id, customer_id, wallet_id, wallet_transaction_id, action, direction, amount, reason_category, note, created_by_user_id, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'test note', ?, ?)`,
		id, f.cpo, c.id, c.wallet, transaction, action, direction, amount, reason, f.owner.UserID, at)
	f.exec(`UPDATE wallet_transactions SET wallet_adjustment_id = ? WHERE id = ?`, id, transaction)
}

func (f *fixture) invoice(c testCustomer, session uuid.UUID, serial int, amount string, at time.Time) {
	f.t.Helper()
	f.exec(`INSERT INTO charging_session_invoices (id, cpo_id, customer_id, session_id, invoice_number, financial_year, serial, issued_at, snapshot_version, renderer_version, snapshot, generation_status, available_at, created_at, updated_at)
        VALUES (?, ?, ?, ?, 'INV/26-27/' || lpad(?::int::text, 6, '0'), '26-27', ?, ?, 1, 'v1', jsonb_build_object('commercial', jsonb_build_object('TotalAmount', ?::text, 'Tax', '{"cgst_rate":"9","sgst_rate":"9","igst_rate":"0"}'::jsonb)), 'PENDING', ?, ?, ?)`,
		uuid.New(), f.cpo, c.id, session, serial, serial, at, amount, at, at, at)
}

// invoiceAll gives every billed charge its invoice, but not the given ones.
func (f *fixture) invoiceAll(except ...uuid.UUID) {
	f.t.Helper()
	var rows []struct {
		ID, CustomerID uuid.UUID
		TotalAmount    string
		SettledAt      time.Time
	}
	f.must(f.db.Raw(`SELECT id, customer_id, total_amount::text, settled_at FROM charging_sessions WHERE cpo_id = ? AND settlement_status = 'SETTLED' ORDER BY settled_at`, f.cpo).Scan(&rows).Error)
	for index, row := range rows {
		if !slices.Contains(except, row.ID) {
			f.invoice(testCustomer{id: row.CustomerID}, row.ID, index+1, row.TotalAmount, row.SettledAt)
		}
	}
}

func TestCustomersWithPostgreSQL(t *testing.T) {
	database := openDatabase(t)
	f, other := newFixture(t, database), newFixture(t, database)
	for _, one := range []*fixture{f, other} {
		charger := one.charger("A", one.hub("North"), "FIXED")
		asha, ravi, mina := one.customer("Asha", "-10", ist(10, 1, 9, 0)), one.customer("Ravi", "-5.50", ist(12, 2, 9, 0)), one.customer("Mina", "50", ist(12, 3, 9, 0))
		one.exec(`UPDATE customers SET status = 'BLOCKED', blocked_reason = 'test block', blocked_at = now(), blocked_by_user_id = ? WHERE id = ?`, one.owner.UserID, mina.id)
		one.charge(asha, charger, ist(11, 5, 9, 0), ist(11, 5, 10, 0), ist(11, 5, 10, 0), "1", "11.80")
		one.charge(asha, charger, ist(12, 5, 9, 0), ist(12, 5, 10, 0), ist(12, 5, 10, 0), "30", "118.00")
		one.charge(ravi, charger, ist(12, 6, 9, 0), ist(12, 6, 10, 0), ist(12, 6, 10, 0), "5", "118.00")
		one.charge(ravi, charger, ist(12, 7, 9, 0), ist(12, 7, 10, 0), ist(12, 7, 10, 0), "5", "118.00")
	}
	got, err := f.service.Customers(bg, f.owner, Query{})
	if err != nil {
		t.Fatal(err)
	}
	now := got.Current
	equal(t, "signed up", now.SignedUp, int64(2))
	equal(t, "active new returning repeat", [4]int64{now.Active, now.New, now.Returning, now.Repeat}, [4]int64{2, 1, 1, 1})
	equal(t, "repeat share and average", *now.RepeatPercent+" "+*now.AverageCharges, "50.0 1.5")
	equal(t, "before", [2]int64{got.Previous.Active, got.Previous.New}, [2]int64{1, 1})
	equal(t, "top by money", *got.TopByMoney[0].Name+" "+got.TopByMoney[0].Money, "Ravi 236.00")
	equal(t, "top by kwh", *got.TopByKWh[0].Name+" "+got.TopByKWh[0].KWh, "Asha 30.000")
	equal(t, "top size", len(got.TopByMoney), 2)
	equal(t, "owing", got.Owing, Owing{Customers: 2, Amount: "15.50"})
	equal(t, "blocked", got.Blocked, int64(1))
	plain := f.staff(constants.CPORoleViewer)
	f.deny(plain, cpopermissions.CustomersRead)
	hidden, err := f.service.Customers(bg, plain, Query{})
	if err != nil {
		t.Fatal(err)
	}
	if top := hidden.TopByMoney[0]; top.Name != nil || top.CustomerID != nil || top.Money != "236.00" {
		t.Errorf("top without customers.read = %+v", top)
	}
}

func TestMoneyViewWithPostgreSQL(t *testing.T) {
	database := openDatabase(t)
	f, other := newFixture(t, database), newFixture(t, database)
	for _, one := range []*fixture{f, other} {
		charger := one.charger("A", one.hub("North"), "FIXED")
		asha, ravi := one.customer("Asha", "300", ist(10, 1, 9, 0)), one.customer("Ravi", "-20", ist(10, 1, 9, 0))
		first := one.charge(asha, charger, ist(11, 30, 22, 0), ist(11, 30, 23, 0), ist(11, 30, 23, 0), "1", "118.00")
		second := one.charge(asha, charger, ist(12, 5, 9, 0), ist(12, 5, 10, 0), ist(12, 5, 10, 0), "1", "999.99")
		one.charge(ravi, charger, ist(12, 6, 9, 0), ist(12, 6, 10, 0), ist(12, 6, 10, 0), "1", "59.00") // no invoice yet
		one.debit(asha, second, "11.80", ist(12, 7, 9, 0), "charging-late-completion-"+second.String())
		// Billed in November, invoiced after midnight: December's GST.
		one.invoice(asha, first, 1, "118.00", ist(12, 1, 0, 5))
		one.invoice(asha, second, 2, "999.99", ist(12, 5, 10, 5))
		one.topUp(asha, "500.00", ist(12, 1, 9, 0))
		one.topUp(asha, "100.00", ist(11, 5, 9, 0))
		one.office(asha, "CREDIT_OFFICE", "CREDIT", "50.00", "GOODWILL", ist(12, 8, 9, 0))
		one.office(asha, "CORRECTION", "DEBIT", "5.00", "BILLING_MISTAKE", ist(12, 8, 9, 0))
		start := one.start(asha, charger, ist(12, 22, 15, 0), "REQUESTED", "")
		one.exec(`INSERT INTO wallet_holds (id, cpo_id, wallet_id, start_intent_id, amount, currency, status) VALUES (?, ?, ?, ?, 120, 'INR', 'HELD')`, uuid.New(), one.cpo, asha.wallet, start)
	}
	got, err := f.service.Money(bg, f.owner, Query{From: "2026-11-15", To: "2026-12-22"})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "earned", got.Earned.Total, "1188.79")
	equal(t, "top-ups", got.TopUps, CountedMoney{Count: 1, Amount: "500.00"})
	equal(t, "top-ups before", got.TopUpsBefore, CountedMoney{Count: 1, Amount: "100.00"})
	equal(t, "office", got.OfficeGiven+" "+got.OfficeTaken, "50.00 5.00")
	equal(t, "reason", got.OfficeActions[0].ReasonLabel, "Goodwill")
	equal(t, "wallets now", got.WalletsNow, WalletsNow{InWallets: "300.00", Held: "120.00", Owing: Owing{Customers: 1, Amount: "20.00"}})
	d := decimal.RequireFromString
	if in := d(got.TopUps.Amount).Add(d(got.OfficeGiven)); money(in) != got.WalletIn {
		t.Errorf("in: %s, wallets say %s", in, got.WalletIn)
	}
	if out := d(got.Earned.Total).Add(d(got.OfficeTaken)); money(out) != got.WalletOut {
		t.Errorf("out: %s, wallets say %s", out, got.WalletOut)
	}
	if len(got.GSTByMonth) != 2 {
		t.Fatalf("months = %+v", got.GSTByMonth)
	}
	equal(t, "November", got.GSTByMonth[0], GSTMonth{Month: "2026-11", Total: "0.00", Taxable: "0.00", GST: "0.00", LateExtraGST: "0.00", DebitNoteTotal: "0.00", DebitNoteTaxable: "0.00", DebitNoteGST: "0.00",
		CreditNoteTotal: "0.00", CreditNoteTaxable: "0.00", CreditNoteGST: "0.00"})
	equal(t, "December", got.GSTByMonth[1], GSTMonth{Month: "2026-12", Invoices: 2, Total: "1117.99", Taxable: "947.45", GST: "170.54", LateExtraGST: "1.80", DebitNoteTotal: "0.00", DebitNoteTaxable: "0.00", DebitNoteGST: "0.00",
		CreditNoteTotal: "0.00", CreditNoteTaxable: "0.00", CreditNoteGST: "0.00"})
	equal(t, "GST on papers", got.GSTInvoiced, "170.54")
	equal(t, "without invoice", got.BillsNoInvoice, int64(1))

	// Its debit note is made: the same 1.80 moves onto the paper, once.
	f.exec(`INSERT INTO debit_notes (id, cpo_id, customer_id, wallet_transaction_id, session_invoice_id, note_number, financial_year, serial, issued_at, taxable, gst, total,
            snapshot_version, renderer_version, snapshot, generation_status, available_at, created_at, updated_at)
        SELECT gen_random_uuid(), w.cpo_id, i.customer_id, w.id, i.id, 'DN/26-27/000001', '26-27', 1, ?, 10.00, 1.80, 11.80, 1, 'test', '{}', 'PENDING', now(), now(), now()
        FROM wallet_transactions w JOIN charging_session_invoices i ON i.session_id = w.session_id WHERE w.cpo_id = ? AND w.idempotency_key LIKE 'charging-late-completion-%'`, ist(12, 9, 9, 0), f.cpo)
	if got, err = f.service.Money(bg, f.owner, Query{From: "2026-11-15", To: "2026-12-22"}); err != nil {
		t.Fatal(err)
	}
	equal(t, "December with a note", got.GSTByMonth[1], GSTMonth{Month: "2026-12", Invoices: 2, Total: "1117.99", Taxable: "947.45", GST: "170.54", LateExtraGST: "0.00",
		DebitNotes: 1, DebitNoteTotal: "11.80", DebitNoteTaxable: "10.00", DebitNoteGST: "1.80", CreditNoteTotal: "0.00", CreditNoteTaxable: "0.00", CreditNoteGST: "0.00"})
	equal(t, "GST on papers with a note", got.GSTInvoiced, "172.34")
	equal(t, "earned with a note", got.Earned.Total, "1188.79")

	// Money given back has its own columns; earned and the invoices stay.
	f.exec(`INSERT INTO credit_notes (id, cpo_id, customer_id, wallet_transaction_id, session_invoice_id, note_number, financial_year, serial, issued_at, taxable, gst, total,
            snapshot_version, renderer_version, snapshot, generation_status, available_at, created_at, updated_at)
        SELECT gen_random_uuid(), i.cpo_id, i.customer_id, w.id, i.id, 'CN/26-27/000001', '26-27', 1, ?, 5.00, 0.90, 5.90, 1, 'test', '{}', 'PENDING', now(), now(), now()
        FROM charging_session_invoices i JOIN wallet_transactions w ON w.session_id = i.session_id WHERE i.cpo_id = ? ORDER BY w.created_at LIMIT 1`, ist(12, 10, 9, 0), f.cpo)
	if got, err = f.service.Money(bg, f.owner, Query{From: "2026-11-15", To: "2026-12-22"}); err != nil {
		t.Fatal(err)
	}
	equal(t, "December with a credit note", got.GSTByMonth[1], GSTMonth{Month: "2026-12", Invoices: 2, Total: "1117.99", Taxable: "947.45", GST: "170.54", LateExtraGST: "0.00",
		DebitNotes: 1, DebitNoteTotal: "11.80", DebitNoteTaxable: "10.00", DebitNoteGST: "1.80", CreditNotes: 1, CreditNoteTotal: "5.90", CreditNoteTaxable: "5.00", CreditNoteGST: "0.90"})
	equal(t, "GST on papers with a credit note", got.GSTInvoiced+" "+got.GSTGivenBack, "172.34 0.90")
	equal(t, "earned with a credit note", got.Earned.Total, "1188.79")
}
