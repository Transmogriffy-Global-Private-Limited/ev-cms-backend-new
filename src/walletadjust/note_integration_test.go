package walletadjust_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/invoice"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/walletadjust"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

type noteMail struct {
	recipient, subject, body string
	content                  []byte
}

type noteSender struct{ sent []noteMail }

func (sender *noteSender) PrepareInvoice(_ uuid.UUID, recipient, subject, body string, content []byte, _, _ string) (func(context.Context) error, error) {
	return func(context.Context) error {
		sender.sent = append(sender.sent, noteMail{recipient, subject, body, content})
		return nil
	}, nil
}

func (f *fixture) invoices(sender invoice.DeliverySender) *invoice.Service {
	f.t.Helper()
	zone, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		f.t.Fatal(err)
	}
	service, err := invoice.NewService(f.db, config.Invoice{StorageRoot: f.t.TempDir(), WorkerPoll: time.Second, BatchSize: 50}, zone)
	if err != nil {
		f.t.Fatal(err)
	}
	return service.WithDeliverySender(sender)
}

func creditNotes(f *fixture, charge uuid.UUID) []invoice.NoteSummary {
	f.t.Helper()
	notes, err := invoice.ListCreditNotes(f.db, f.cpoID, []uuid.UUID{charge})
	if err != nil {
		f.t.Fatal(err)
	}
	return notes[charge]
}

func debitNotes(f *fixture, charge uuid.UUID) []invoice.NoteSummary {
	f.t.Helper()
	notes, err := invoice.ListDebitNotes(f.db, f.cpoID, []uuid.UUID{charge})
	if err != nil {
		f.t.Fatal(err)
	}
	return notes[charge]
}

func (f *fixture) sum(notes []invoice.NoteSummary) (taxable, gst, total string) {
	sums := [3]decimal.Decimal{}
	for _, note := range notes {
		for index, amount := range []string{note.Taxable, note.GST, note.Total} {
			sums[index] = sums[index].Add(decimal.RequireFromString(amount))
		}
	}
	return sums[0].StringFixed(2), sums[1].StringFixed(2), sums[2].StringFixed(2)
}

// run lets errors about rows of other tests in the shared database pass, never
// about this company's wallet rows.
func (f *fixture) run(step func(context.Context, int) error) (own error) {
	f.t.Helper()
	err := step(f.ctx, 1000)
	if err == nil {
		return nil
	}
	var ids []string
	f.db.Raw(`SELECT id::text FROM wallet_transactions WHERE cpo_id = ? UNION ALL SELECT id::text FROM charging_sessions WHERE cpo_id = ?`, f.cpoID, f.cpoID).Scan(&ids)
	for _, id := range ids {
		if strings.Contains(err.Error(), id) {
			return err
		}
	}
	return nil
}

// Money given back has one credit note per refund. However it is split, the
// notes of a bill that is given back in full take back exactly its GST.
func TestRefundsGetCreditNotesWithPostgreSQL(t *testing.T) {
	f := newFixture(t)
	sender := &noteSender{}
	invoices := f.invoices(sender)
	now := time.Now().UTC()
	adjust := func(request walletadjust.Request) walletadjust.Result {
		t.Helper()
		result, err := f.service.Adjust(f.ctx, f.admin, f.customer, request, uuid.NewString())
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	parts, corrected, old := f.charge(f.customer, f.wallet, "118.00", now), f.charge(f.customer, f.wallet, "118.00", now), f.charge(f.customer, f.wallet, "118.00", now.AddDate(-3, 0, 0))
	for _, amount := range []string{"39.33", "39.33", "39.34"} {
		adjust(refund(amount, &parts))
	}
	mistake := refund("138", &corrected)
	mistake.ReasonCategory = "BILLING_MISTAKE"
	adjust(walletadjust.Request{Action: "CORRECTION", Direction: "DEBIT", Amount: "20", ReasonCategory: "BILLING_MISTAKE", Note: "Billed too little", ChargingSessionID: &corrected})
	adjust(mistake)
	if late := adjust(refund("118", &old)); paper(late) != "TOO_LATE" {
		t.Fatalf("refund of an old charge = %+v", late.Adjustment)
	}
	adjust(credit("5", "Sorry for the wait"))

	// No invoice yet: every note waits.
	if err := f.run(invoices.ReconcileCreditNotes); err != nil || len(creditNotes(f, parts)) != 0 {
		t.Fatalf("notes before the invoice: %v", err)
	}
	if err := f.run(invoices.Reconcile); err != nil {
		t.Fatal(err)
	}
	// The debit note of the corrected charge is missing, so its credit waits
	// and uses no number. The others are not held up.
	if err := f.run(invoices.ReconcileCreditNotes); err == nil || !strings.Contains(err.Error(), "debit note may still be missing") {
		t.Fatalf("credit above its papers = %v", err)
	}
	for range 2 { // repeating changes nothing
		for _, step := range []func(context.Context, int) error{invoices.ReconcileDebitNotes, invoices.ReconcileCreditNotes, invoices.DeliverPendingDebitNotes, invoices.DeliverPendingCreditNotes} {
			if err := f.run(step); err != nil {
				t.Fatal(err)
			}
		}
	}
	notes := creditNotes(f, parts)
	if len(notes) != 3 || !strings.HasPrefix(notes[0].Number, "CN/") || !strings.HasSuffix(notes[0].Number, "/000001") || !strings.HasSuffix(notes[2].Number, "/000003") ||
		notes[0].Status != invoice.NoteReady || !strings.HasPrefix(notes[0].InvoiceNumber, "INV/") {
		t.Fatalf("credit notes = %+v", notes)
	}
	if taxable, gst, total := f.sum(notes); taxable != "100.00" || gst != "18.00" || total != "118.00" {
		t.Fatalf("three parts = %s + %s = %s: %+v", taxable, gst, total, notes)
	}
	// 118 + 20 = 138: 116.95 + 21.05 or so; the credit mirrors both papers.
	extra, back := debitNotes(f, corrected), creditNotes(f, corrected)
	if len(extra) != 1 || len(back) != 1 || !strings.HasPrefix(extra[0].Number, "DN/") || !strings.HasSuffix(back[0].Number, "/000004") {
		t.Fatalf("correction = %+v %+v", extra, back)
	}
	extraTaxable, extraGST, extraTotal := f.sum(extra)
	taxable, gst, total := f.sum(back)
	if extraTotal != "20.00" || total != "138.00" || !decimal.RequireFromString(taxable).Equal(decimal.RequireFromString(extraTaxable).Add(decimal.NewFromInt(100))) ||
		!decimal.RequireFromString(gst).Equal(decimal.RequireFromString(extraGST).Add(decimal.NewFromInt(18))) {
		t.Fatalf("correction %s + %s, credit %s + %s", extraTaxable, extraGST, taxable, gst)
	}
	if got := creditNotes(f, old); len(got) != 0 {
		t.Fatalf("too late, yet %+v", got)
	}
	var count int64
	f.db.Raw(`SELECT COUNT(*) FROM credit_notes WHERE cpo_id = ?`, f.cpoID).Scan(&count)
	if count != 4 {
		t.Fatalf("credit notes = %d, want 4 (none for goodwill)", count)
	}

	var email string
	f.db.Raw(`SELECT email FROM customers WHERE id = ?`, f.customer).Scan(&email)
	mails := map[string]noteMail{}
	for _, mail := range sender.sent {
		if mail.recipient == email && !strings.Contains(mail.subject, "invoice") {
			if _, twice := mails[mail.subject]; twice {
				t.Fatalf("sent twice: %s", mail.subject)
			}
			mails[mail.subject] = mail
		}
	}
	first, correction := mails["Wallet Adjust CPO credit note "+notes[0].Number], mails["Wallet Adjust CPO debit note "+extra[0].Number]
	if len(mails) != 5 || !strings.Contains(first.body, "gave back money") || !strings.Contains(first.body, "39.33") || !strings.Contains(correction.body, "corrected the bill") {
		t.Fatalf("mails = %d, first %q, correction %q", len(mails), first.body, correction.body)
	}
	content, name, _, err := invoices.OpenCreditNote(f.ctx, f.cpoID, &f.customer, parts, notes[0].ID)
	if err != nil || !strings.HasPrefix(name, "CN-") {
		t.Fatalf("open = %s %v", name, err)
	}
	data, _ := io.ReadAll(content)
	content.Close()
	if !bytes.Equal(data, first.content) || !bytes.HasPrefix(data, []byte("%PDF")) {
		t.Fatal("download differs from the emailed file")
	}
	stranger, _ := f.newCustomer("0")
	for what, open := range map[string]func() error{
		"another customer": func() error {
			_, _, _, err := invoices.OpenCreditNote(f.ctx, f.cpoID, &stranger, parts, notes[0].ID)
			return err
		},
		"another company": func() error {
			_, _, _, err := invoices.OpenCreditNote(f.ctx, uuid.New(), nil, parts, notes[0].ID)
			return err
		},
		"another charge": func() error {
			_, _, _, err := invoices.OpenCreditNote(f.ctx, f.cpoID, nil, corrected, notes[0].ID)
			return err
		},
		"as a debit note": func() error {
			_, _, _, err := invoices.OpenDebitNote(f.ctx, f.cpoID, nil, parts, notes[0].ID)
			return err
		},
	} {
		if err := open(); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if dir := os.Getenv("NOTE_SAMPLE_DIR"); dir != "" {
		for file, mail := range map[string]noteMail{"credit": first, "debit": correction, "mistake": mails["Wallet Adjust CPO credit note "+back[0].Number]} {
			if err := os.WriteFile(dir+"/"+file+".pdf", mail.content, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
}
