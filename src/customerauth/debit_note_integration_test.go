package customerauth

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/invoice"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

type noteMail struct {
	recipient, subject, body, name string
	content                        []byte
}

type noteSender struct{ sent []noteMail }

func (sender *noteSender) PrepareInvoice(_ uuid.UUID, recipient, subject, body string, content []byte, name, _ string) (func(context.Context) error, error) {
	return func(context.Context) error {
		sender.sent = append(sender.sent, noteMail{recipient, subject, body, name, content})
		return nil
	}, nil
}

func (sender *noteSender) to(recipient string) (mails []noteMail) {
	for _, mail := range sender.sent {
		if mail.recipient == recipient && strings.Contains(mail.subject, "debit note") {
			mails = append(mails, mail)
		}
	}
	return mails
}

type noteRow struct {
	ID                  uuid.UUID
	WalletTransactionID uuid.UUID
	NoteNumber          string
	Serial              int64
	Taxable, GST, Total decimal.Decimal
	GenerationStatus    string
	Snapshot            string
}

func (h *settlementHarness) notes(runs ...settlementRun) (rows []noteRow) {
	h.t.Helper()
	ids := []uuid.UUID{}
	for _, run := range runs {
		ids = append(ids, run.session.ID)
	}
	if err := h.db.Raw(`SELECT n.id, n.wallet_transaction_id, n.note_number, n.serial, n.taxable, n.gst, n.total, n.generation_status, n.snapshot::text AS snapshot
        FROM debit_notes n JOIN charging_session_invoices i ON i.id = n.session_invoice_id WHERE i.session_id IN ? ORDER BY n.serial`, ids).Scan(&rows).Error; err != nil {
		h.t.Fatal(err)
	}
	return rows
}

func (h *settlementHarness) invoices(sender invoice.DeliverySender) *invoice.Service {
	h.t.Helper()
	return h.invoicesAt(h.t.TempDir(), sender)
}

func (h *settlementHarness) invoicesAt(root string, sender invoice.DeliverySender) *invoice.Service {
	h.t.Helper()
	zone, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		h.t.Fatal(err)
	}
	service, err := invoice.NewService(h.db, config.Invoice{StorageRoot: root, WorkerPoll: time.Second, BatchSize: 50}, zone)
	if err != nil {
		h.t.Fatal(err)
	}
	return service.WithDeliverySender(sender)
}

// othersMayFail accepts errors about rows that other tests left in the shared
// test database, never about the given charges or their late debits.
func (h *settlementHarness) othersMayFail(err error, runs ...settlementRun) {
	h.t.Helper()
	if err == nil {
		return
	}
	for _, run := range runs {
		ids := []uuid.UUID{run.session.ID}
		for _, debit := range h.lateDebits(run) {
			ids = append(ids, debit.ID)
		}
		for _, id := range ids {
			if strings.Contains(err.Error(), id.String()) {
				h.t.Fatal(err)
			}
		}
	}
	h.t.Logf("rows of other tests in the shared database: %v", err)
}

// lateExtra closes a charge at 5.90 and lets the charger's real reading add
// another 5.90 later.
func (h *settlementHarness) lateExtra() settlementRun {
	h.t.Helper()
	run := h.start(time.Hour)
	h.closeAt(&run, 500)
	h.complete(&run, 1000)
	if len(h.lateDebits(run)) != 1 {
		h.t.Fatal("no late debit to test with")
	}
	return run
}

// Money taken after the invoice gets one GST debit note: own number series,
// the first invoice named and unchanged, a PDF and one email.
func TestLateExtraGetsOneDebitNoteWithPostgreSQL(t *testing.T) {
	h := newSettlementHarness(t)
	sender := &noteSender{}
	invoices := h.invoices(sender)
	saved := &savedMessages{}
	h.service.WithNotifier(notify.New(operationalrealtime.New(h.db, config.Platform{EventRetention: time.Hour})).WithInbox(saved))
	first, second := h.lateExtra(), h.lateExtra()
	// The customer is told once per extra, on the charge itself.
	saved.messages = slices.DeleteFunc(saved.messages, func(message notify.InboxMessage) bool { return message.Type != notify.CustomerExtraCharged })
	if len(saved.messages) != 2 || saved.messages[0].ResourceType != notify.ResourceChargingSession || saved.messages[0].ResourceID != first.session.ID.String() ||
		saved.messages[0].CustomerID != first.principal.CustomerID || !strings.Contains(saved.messages[0].Body, "debit note") {
		t.Fatalf("messages = %+v", saved.messages)
	}

	// No first invoice yet: the note waits for it and uses no number.
	h.othersMayFail(invoices.ReconcileDebitNotes(h.ctx, 1000), first, second)
	if got := h.notes(first, second); len(got) != 0 {
		t.Fatalf("notes before the invoice = %+v", got)
	}
	h.othersMayFail(invoices.Reconcile(h.ctx, 1000), first, second)
	var before, after []models.ChargingSessionInvoice
	load := func(target *[]models.ChargingSessionInvoice) {
		if err := h.db.Where("session_id IN ?", []uuid.UUID{first.session.ID, second.session.ID}).Order("serial").Find(target).Error; err != nil {
			t.Fatal(err)
		}
	}
	load(&before)
	if len(before) != 2 {
		t.Fatalf("first invoices = %d", len(before))
	}
	for range 3 { // repeating changes nothing
		h.othersMayFail(invoices.ReconcileDebitNotes(h.ctx, 1000), first, second)
		if err := invoices.DeliverPendingDebitNotes(h.ctx, 1000); err != nil {
			t.Fatal(err)
		}
	}
	load(&after)
	for index := range before {
		if before[index].InvoiceNumber != after[index].InvoiceNumber || *before[index].SHA256 != *after[index].SHA256 {
			t.Fatal("the first invoice changed")
		}
	}
	notes := h.notes(first, second)
	if len(notes) != 2 {
		t.Fatalf("notes = %+v, want one per extra", notes)
	}
	for index, note := range notes {
		if note.Serial != int64(index+1) || !strings.HasPrefix(note.NoteNumber, "DN/") || !strings.HasSuffix(note.NoteNumber, "/00000"+string(rune('1'+index))) || note.GenerationStatus != "READY" {
			t.Fatalf("note %d = %+v", index, note)
		}
		// 5.90 at 18%: 5.00 + 0.45 + 0.45.
		if note.Total.StringFixed(2) != "5.90" || note.Taxable.StringFixed(2) != "5.00" || note.GST.StringFixed(2) != "0.90" {
			t.Fatalf("amounts = %s + %s = %s", note.Taxable, note.GST, note.Total)
		}
	}
	var email string
	if err := h.db.Raw(`SELECT email FROM customers WHERE id = ?`, first.principal.CustomerID).Scan(&email).Error; err != nil {
		t.Fatal(err)
	}
	mails := sender.to(email)
	if len(mails) != 1 || !bytes.HasPrefix(mails[0].content, []byte("%PDF")) || !strings.HasPrefix(mails[0].name, "DN-") || !strings.Contains(mails[0].body, "5.90") || !strings.Contains(mails[0].body, "INV/") {
		t.Fatalf("mails = %d %+v", len(mails), mails)
	}

	// The customer opens their own note; nobody else can.
	summaries, err := invoice.ListDebitNotes(h.db, h.fixture.cpo.ID, []uuid.UUID{first.session.ID})
	if err != nil || len(summaries[first.session.ID]) != 1 || summaries[first.session.ID][0].Status != invoice.NoteReady || !strings.HasPrefix(summaries[first.session.ID][0].InvoiceNumber, "INV/") {
		t.Fatalf("summaries = %+v %v", summaries, err)
	}
	noteID := summaries[first.session.ID][0].ID
	content, _, _, err := invoices.OpenDebitNote(h.ctx, h.fixture.cpo.ID, &first.principal.CustomerID, first.session.ID, noteID)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(content)
	content.Close()
	if !bytes.Equal(data, mails[0].content) {
		t.Fatal("download differs from the emailed file")
	}
	if path := os.Getenv("DEBIT_NOTE_SAMPLE"); path != "" {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, _, err := invoices.OpenDebitNote(h.ctx, h.fixture.cpo.ID, &second.principal.CustomerID, first.session.ID, noteID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("another customer: %v", err)
	}
	if _, _, _, err := invoices.OpenDebitNote(h.ctx, uuid.New(), nil, first.session.ID, noteID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("another company: %v", err)
	}
	if _, _, _, err := invoices.OpenDebitNote(h.ctx, h.fixture.cpo.ID, nil, second.session.ID, noteID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("another charge: %v", err)
	}
}

// A late debit whose note cannot be made uses no number and does not hold up
// the ones behind it; it gets its note once the cause is gone.
func TestBrokenDebitNoteDoesNotBlockOthersWithPostgreSQL(t *testing.T) {
	h := newSettlementHarness(t)
	invoices := h.invoices(nil)
	broken, healthy := h.lateExtra(), h.lateExtra()
	h.othersMayFail(invoices.Reconcile(h.ctx, 1000), broken, healthy)
	var kept string
	if err := h.db.Raw(`SELECT snapshot::text FROM charging_session_invoices WHERE session_id = ?`, broken.session.ID).Scan(&kept).Error; err != nil {
		t.Fatal(err)
	}
	set := func(snapshot string) {
		if err := h.db.Exec(`UPDATE charging_session_invoices SET snapshot = ?::jsonb WHERE session_id = ?`, snapshot, broken.session.ID).Error; err != nil {
			t.Fatal(err)
		}
	}
	set(`{}`)
	if err := invoices.ReconcileDebitNotes(h.ctx, 1000); err == nil || !strings.Contains(err.Error(), h.lateDebits(broken)[0].ID.String()) {
		t.Fatalf("error = %v, want the broken debit named", err)
	}
	if got := h.notes(broken, healthy); len(got) != 1 || got[0].Serial != 1 || got[0].WalletTransactionID != h.lateDebits(healthy)[0].ID {
		t.Fatalf("notes = %+v, want the healthy one with number 1", got)
	}
	set(kept)
	h.othersMayFail(invoices.ReconcileDebitNotes(h.ctx, 1000), broken, healthy)
	if got := h.notes(broken, healthy); len(got) != 2 || got[1].Serial != 2 {
		t.Fatalf("notes after repair = %+v", got)
	}
}
