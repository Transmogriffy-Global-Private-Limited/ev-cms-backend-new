package customerauth

import (
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/invoice"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// endUnbilled leaves an ended charge waiting for its bill, last touched at
// queuedAt (the recovery pass takes the oldest first).
func (h *settlementHarness) endUnbilled(run *settlementRun, queuedAt time.Time) {
	h.t.Helper()
	if err := h.db.Exec(`UPDATE charging_sessions SET status = 'RECONCILIATION_REQUIRED', settlement_status = 'RECONCILIATION_REQUIRED',
            meter_stop_wh = 1100, total_kwh = 1, total_amount = 11.80, end_time = ?, updated_at = ? WHERE id = ?`,
		run.evidence.ActualCompletedAt, queuedAt, run.session.ID).Error; err != nil {
		h.t.Fatalf("leave session unbilled: %v", err)
	}
	h.reload(run)
}

// One charge that cannot be billed must not keep the charges behind it
// unbilled, not even when it fills the whole batch.
func TestBrokenBillDoesNotBlockOthersWithPostgreSQL(t *testing.T) {
	h := newSettlementHarness(t)
	broken, healthy := h.start(time.Hour), h.start(time.Hour)
	old := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	h.endUnbilled(&broken, old)
	h.endUnbilled(&healthy, old.Add(time.Minute))
	// The settlement key is already taken, so writing the debit fails.
	blocker := models.WalletTransaction{ID: uuid.New(), CPOID: h.fixture.cpo.ID, WalletID: broken.hold.WalletID, Amount: decimal.NewFromInt(1),
		TransactionType: constants.WalletTransactionTypeDebit, Description: "blocker", Status: constants.FinancialStatusCompleted,
		IdempotencyKey: chargingStringPtr("charging-settlement-" + broken.session.ID.String()), CreatedAt: old, UpdatedAt: old}
	if err := h.db.Create(&blocker).Error; err != nil {
		t.Fatal(err)
	}

	// A batch of one: the first pass meets only the broken charge and names it.
	if err := h.service.ReconcileCompletedSettlements(h.ctx, 1); err == nil || !strings.Contains(err.Error(), broken.session.ID.String()) {
		t.Fatalf("first pass error=%v, want the broken charge named", err)
	}
	if err := h.service.ReconcileCompletedSettlements(h.ctx, 1); err != nil {
		t.Fatalf("second pass: %v", err)
	}
	h.reload(&healthy)
	requireSettled(t, h, healthy, decimal.RequireFromString("11.80"), decimal.RequireFromString("988.20"))
	h.reload(&broken)
	if broken.session.SettlementStatus != "RECONCILIATION_REQUIRED" {
		t.Fatalf("broken charge settlement=%s, want still waiting", broken.session.SettlementStatus)
	}

	// Once the cause is gone it is billed by the next pass, exactly once.
	if err := h.db.Delete(&blocker).Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := h.service.ReconcileCompletedSettlements(h.ctx, 50); err != nil {
			t.Fatalf("pass after repair: %v", err)
		}
	}
	h.reload(&broken)
	requireSettled(t, h, broken, decimal.RequireFromString("11.80"), decimal.RequireFromString("988.20"))
}

// Charges whose invoice cannot be issued must not hide the charges behind
// them, not even when they fill the whole batch.
func TestBrokenInvoiceDoesNotBlockOthersWithPostgreSQL(t *testing.T) {
	broken, healthy := newSettlementHarness(t), newSettlementHarness(t)
	first, second, last := broken.start(time.Hour), broken.start(time.Hour), healthy.start(time.Hour)
	broken.complete(&first, 1000)
	broken.complete(&second, 1000)
	healthy.complete(&last, 1000)
	// The two broken charges are the oldest of all.
	for run, end := range map[uuid.UUID]time.Time{first.session.ID: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), second.session.ID: time.Date(2000, 1, 2, 0, 0, 0, 0, time.UTC)} {
		if err := broken.db.Exec(`UPDATE charging_sessions SET start_time = ?, end_time = ? WHERE id = ?`, end.Add(-time.Hour), end, run).Error; err != nil {
			t.Fatal(err)
		}
	}
	setLogo := func(value any) {
		if err := broken.db.Exec(`INSERT INTO settings (cpo_id, invoice_logo) VALUES (?, ?) ON CONFLICT (cpo_id) DO UPDATE SET invoice_logo = excluded.invoice_logo`, broken.fixture.cpo.ID, value).Error; err != nil {
			t.Fatal(err)
		}
	}
	setLogo("missing-logo.png")
	zone, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		t.Fatal(err)
	}
	invoices, err := invoice.NewService(broken.db, config.Invoice{StorageRoot: t.TempDir(), WorkerPoll: time.Second, BatchSize: 2}, zone)
	if err != nil {
		t.Fatal(err)
	}
	count := func(id uuid.UUID) (n int64) {
		if err := broken.db.Model(&models.ChargingSessionInvoice{}).Where("session_id = ?", id).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}
	if err := invoices.Reconcile(broken.ctx, 2); err == nil || !strings.Contains(err.Error(), first.session.ID.String()) {
		t.Fatalf("first pass error=%v, want the broken charge named", err)
	}
	// Other tests share this database, so the healthy charge may be some pages
	// further on.
	for pass := 0; pass < 2000 && count(last.session.ID) == 0; pass++ {
		_ = invoices.Reconcile(broken.ctx, 2)
	}
	if count(last.session.ID) != 1 || count(first.session.ID) != 0 {
		t.Fatalf("invoices healthy=%d broken=%d, want 1 and 0", count(last.session.ID), count(first.session.ID))
	}
	// Repaired, the walk comes round again and issues each once.
	setLogo(nil)
	for pass := 0; pass < 2000 && (count(first.session.ID) == 0 || count(second.session.ID) == 0); pass++ {
		_ = invoices.Reconcile(broken.ctx, 2)
	}
	if count(first.session.ID) != 1 || count(second.session.ID) != 1 {
		t.Fatalf("repaired invoices = %d and %d, want 1 each", count(first.session.ID), count(second.session.ID))
	}
}
