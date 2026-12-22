package customerauth

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/invoice"
	"github.com/google/uuid"
)

// passObserver records what one invoice pass reports, then stops the worker.
type passObserver struct {
	stop      context.CancelFunc
	items     int
	unhealthy bool
}

func (*passObserver) Heartbeat(context.Context, string, string) error    { return nil }
func (*passObserver) JobCompleted(context.Context, string, string) error { return nil }
func (observer *passObserver) MarkUnhealthy(context.Context, string, string) error {
	observer.unhealthy = true
	return nil
}
func (observer *passObserver) ItemsFailing(_ context.Context, _, _ string, count int) error {
	observer.items = count
	observer.stop()
	return nil
}

func onePass(h *settlementHarness, invoices *invoice.Service) *passObserver {
	ctx, cancel := context.WithCancel(h.ctx)
	observer := &passObserver{stop: cancel}
	invoices.WithWorkerObserver(observer, "invoice-worker", uuid.NewString()).Run(ctx)
	return observer
}

// A charge whose invoice cannot be made is an alert: the worker stays healthy.
func TestBrokenInvoiceIsAnAlertWithPostgreSQL(t *testing.T) {
	h := newSettlementHarness(t)
	setLogo := func(value any) {
		if err := h.db.Exec(`INSERT INTO settings (cpo_id, invoice_logo) VALUES (?, ?) ON CONFLICT (cpo_id) DO UPDATE SET invoice_logo = excluded.invoice_logo`, h.fixture.cpo.ID, value).Error; err != nil {
			t.Fatal(err)
		}
	}
	sender := &noteSender{}
	invoices := h.invoices(sender)
	h.othersMayFail(invoices.Reconcile(h.ctx, 1000))
	setLogo("missing-logo.png")
	run := h.start(time.Hour)
	h.complete(&run, 1000)
	broken := onePass(h, invoices)
	if broken.items < 1 || broken.unhealthy {
		t.Fatalf("with a missing logo = %+v, want an alert and a healthy worker", broken)
	}
	setLogo(nil)
	if fixed := onePass(h, invoices); fixed.items != broken.items-1 || fixed.unhealthy {
		t.Fatalf("after the repair = %+v, want one item less than %d", fixed, broken.items)
	}
}

// A PDF that used up its quick tries is tried again a day later, and its email
// goes out then.
func TestFailedInvoiceFileIsRetriedDailyWithPostgreSQL(t *testing.T) {
	h := newSettlementHarness(t)
	sender := &noteSender{}
	root := filepath.Join(t.TempDir(), "blocked")
	invoices := h.invoicesAt(root, sender)
	run := h.start(time.Hour)
	h.complete(&run, 1000)
	h.othersMayFail(invoices.Reconcile(h.ctx, 1000), run)
	var invoiceID uuid.UUID
	if err := h.db.Raw(`SELECT id FROM charging_session_invoices WHERE session_id = ?`, run.session.ID).Row().Scan(&invoiceID); err != nil {
		t.Fatal(err)
	}
	// As the 8th failure leaves it, with the email given up too.
	set := func(age string) {
		if err := h.db.Exec(`UPDATE charging_session_invoices SET generation_status = 'FAILED', generation_attempts = 8, storage_path = NULL, mime_type = NULL, file_size = NULL, sha256 = NULL, ready_at = NULL,
            last_generation_error = 'x', available_at = now() - CAST(? AS interval) WHERE id = ?`, age, invoiceID).Error; err != nil {
			t.Fatal(err)
		}
	}
	state := func() (status string, attempts int, email string) {
		if err := h.db.Raw(`SELECT i.generation_status, i.generation_attempts, d.status FROM charging_session_invoices i JOIN invoice_deliveries d ON d.invoice_id = i.id WHERE i.id = ?`, invoiceID).
			Row().Scan(&status, &attempts, &email); err != nil {
			t.Fatal(err)
		}
		return status, attempts, email
	}
	if err := h.db.Exec(`UPDATE invoice_deliveries SET status = 'FAILED', attempts = max_attempts WHERE invoice_id = ?`, invoiceID).Error; err != nil {
		t.Fatal(err)
	}
	set("23 hours")
	h.othersMayFail(invoices.Reconcile(h.ctx, 1000), run)
	if status, attempts, _ := state(); status != "FAILED" || attempts != 8 {
		t.Fatalf("before a day = %s after %d tries", status, attempts)
	}
	// The next try fails too: it waits for another day.
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(root, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	set("25 hours")
	h.othersMayFail(invoices.Reconcile(h.ctx, 1000), run)
	if status, attempts, email := state(); status != "FAILED" || attempts != 9 || email != "FAILED" {
		t.Fatalf("a failed daily try = %s after %d tries, email %s", status, attempts, email)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	h.othersMayFail(invoices.Reconcile(h.ctx, 1000), run)
	if status, attempts, _ := state(); status != "FAILED" || attempts != 9 {
		t.Fatalf("right after a daily try = %s after %d tries, want no new one", status, attempts)
	}
	set("25 hours")
	h.othersMayFail(invoices.Reconcile(h.ctx, 1000), run)
	if err := invoices.DeliverPending(h.ctx, 1000); err != nil {
		t.Fatal(err)
	}
	if status, _, email := state(); status != "READY" || email != "SENT" {
		t.Fatalf("after the daily try = %s, email %s, want READY and SENT", status, email)
	}
}
