package walletadjust_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpo"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/inbox"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/walletadjust"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type fixture struct {
	t        *testing.T
	ctx      context.Context
	db       *gorm.DB
	service  *walletadjust.Service
	cpoID    uuid.UUID
	admin    auth.Principal
	viewer   auth.Principal
	customer uuid.UUID
	wallet   uuid.UUID
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	gormDB, sqlDB, err := db.Open(ctx, databaseURL)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.ApplyMigrations(ctx, sqlDB); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	now := time.Now().UTC()
	cpoRow := models.CPO{ID: uuid.New(), Slug: "wallet-adjust-" + uuid.NewString()[:8], BusinessName: "Wallet Adjust CPO", CompanyType: constants.CPOCompanyTypeCompany,
		GSTIN: testsupport.ValidGSTIN("19"), Address: "1 Test Road", City: "Kolkata", State: "West Bengal", Pincode: "700001", Status: constants.CPOStatusActive,
		StatusReason: "Integration test", StatusChangedAt: now, AppID: "cpo_dummy_" + uuid.NewString(), AppIDMode: constants.CPOAppIDModeDummy, AppIDUpdatedAt: now,
		CreatedAt: now, UpdatedAt: now}
	if err := gormDB.Create(&cpoRow).Error; err != nil {
		t.Fatalf("create CPO: %v", err)
	}
	events := operationalrealtime.New(gormDB, config.Platform{EventRetention: time.Hour})
	f := &fixture{t: t, ctx: ctx, db: gormDB, cpoID: cpoRow.ID,
		service: walletadjust.NewService(gormDB).WithNotifier(notify.New(events).WithInbox(inbox.NewWriter(events)))}
	f.admin = f.staff(constants.CPORoleAdmin)
	f.viewer = f.staff(constants.CPORoleViewer)
	f.customer, f.wallet = f.newCustomer("100.00")
	return f
}

func (f *fixture) staff(role constants.CPORole) auth.Principal {
	f.t.Helper()
	now := time.Now().UTC()
	user := models.User{ID: uuid.New(), Email: uuid.NewString() + "@example.test", PasswordHash: "integration-test-only", FullName: "Office " + string(role),
		IsActive: true, IsVerified: true, PasswordChangedAt: now, CreatedAt: now, UpdatedAt: now}
	if err := f.db.Create(&user).Error; err != nil {
		f.t.Fatalf("create staff: %v", err)
	}
	membership := models.CPOMembership{ID: uuid.New(), CPOID: f.cpoID, UserID: user.ID, Role: role, Status: constants.MembershipStatusActive, CreatedAt: now, UpdatedAt: now}
	if err := f.db.Create(&membership).Error; err != nil {
		f.t.Fatalf("create membership: %v", err)
	}
	cpoID := f.cpoID
	return auth.Principal{UserID: user.ID, Scope: constants.AuthScopeCPO, CPOID: &cpoID, Role: &role}
}

func (f *fixture) newCustomer(balance string) (uuid.UUID, uuid.UUID) {
	f.t.Helper()
	now := time.Now().UTC()
	customer := models.Customer{ID: uuid.New(), CPOID: f.cpoID, Email: "adjust-" + uuid.NewString() + "@example.com", PasswordHash: "test-password-hash",
		FullName: "Wallet customer", IsVerified: true, PasswordChangedAt: now, Status: constants.CustomerStatusActive, CreatedAt: now, UpdatedAt: now}
	if err := f.db.Create(&customer).Error; err != nil {
		f.t.Fatalf("create customer: %v", err)
	}
	wallet := models.Wallet{ID: uuid.New(), CPOID: f.cpoID, CustomerID: customer.ID, Balance: decimal.RequireFromString(balance), Currency: "INR", CreatedAt: now, UpdatedAt: now}
	if err := f.db.Create(&wallet).Error; err != nil {
		f.t.Fatalf("create wallet: %v", err)
	}
	return customer.ID, wallet.ID
}

func (f *fixture) balance(walletID uuid.UUID) string {
	f.t.Helper()
	var wallet models.Wallet
	if err := f.db.First(&wallet, "id = ?", walletID).Error; err != nil {
		f.t.Fatalf("load wallet: %v", err)
	}
	return wallet.Balance.StringFixed(2)
}

func (f *fixture) ticket(customerID uuid.UUID, dispute bool) uuid.UUID {
	f.t.Helper()
	now := time.Now().UTC()
	id := uuid.New()
	var err error
	if dispute {
		var txID string
		f.db.Raw(`SELECT wt.id::text FROM wallet_transactions wt JOIN wallets w ON w.id = wt.wallet_id WHERE w.customer_id = ? LIMIT 1`, customerID).Scan(&txID)
		if txID == "" {
			f.t.Fatalf("dispute needs a wallet row of the customer")
		}
		err = f.db.Exec(`INSERT INTO support_tickets (id, cpo_id, channel, customer_id, subject, status, dispute_reason, wallet_transaction_id, created_at, updated_at)
			VALUES (?, ?, 'CUSTOMER_CPO', ?, 'Wrong amount', 'CLOSED', 'WRONG_AMOUNT', ?, ?, ?)`, id, f.cpoID, customerID, txID, now, now).Error
	} else {
		err = f.db.Exec(`INSERT INTO support_tickets (id, cpo_id, channel, customer_id, subject, status, created_at, updated_at)
			VALUES (?, ?, 'CUSTOMER_CPO', ?, 'Hello', 'OPEN', ?, ?)`, id, f.cpoID, customerID, now, now).Error
	}
	if err != nil {
		f.t.Fatalf("insert ticket: %v", err)
	}
	return id
}

// bookingHold puts money on hold for a van booking of the customer.
func (f *fixture) bookingHold(customerID, walletID uuid.UUID, amount string) {
	f.t.Helper()
	now := time.Now().UTC()
	gstID, zoneID, bookingID := uuid.New(), uuid.New(), uuid.New()
	steps := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO gsts (id, cpo_id, name, state, sgst_rate, cgst_rate, igst_rate, is_active) VALUES (?, ?, ?, ?, 9, 9, 0, true)`,
			[]any{gstID, f.cpoID, "Adjust GST " + gstID.String()[:8], constants.WestBengal}},
		{`INSERT INTO cow_zones (id, cpo_id, name, center_latitude, center_longitude, radius_meters, state, gst_id, status, version, created_by_user_id, updated_by_user_id, created_at, updated_at)
			VALUES (?, ?, ?, 22.58, 88.41, 5000, ?, ?, 'ACTIVE', 1, ?, ?, ?, ?)`,
			[]any{zoneID, f.cpoID, "Adjust zone " + zoneID.String()[:8], constants.WestBengal, gstID, f.admin.UserID, f.admin.UserID, now, now}},
		{`INSERT INTO cow_roaming_bookings (id, cpo_id, customer_id, wallet_id, zone_id, kind, status, status_changed_at,
			vehicle_snapshot, address_snapshot, service_latitude, service_longitude, version, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, 'NOW', 'OFFERED', ?, '{}', '{}', 22.58, 88.41, 1, ?, ?)`,
			[]any{bookingID, f.cpoID, customerID, walletID, zoneID, now, now, now}},
		{`INSERT INTO cow_roaming_booking_holds (id, cpo_id, customer_id, booking_id, wallet_id, amount, currency, status, version, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, 'INR', 'HELD', 1, ?, ?)`,
			[]any{uuid.New(), f.cpoID, customerID, bookingID, walletID, decimal.RequireFromString(amount), now, now}},
	}
	for _, step := range steps {
		if err := f.db.Exec(step.sql, step.args...).Error; err != nil {
			f.t.Fatalf("booking hold: %v", err)
		}
	}
}

func wantError(t *testing.T, label string, err error, status int, code string) {
	t.Helper()
	var apiErr *auth.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != status || apiErr.Code != code {
		t.Fatalf("%s: err=%v, want %d %s", label, err, status, code)
	}
}

func credit(amount, note string) walletadjust.Request {
	return walletadjust.Request{Action: "CREDIT_OFFICE", Amount: amount, ReasonCategory: "GOODWILL", Note: note}
}

func TestOfficeCreditWritesEverythingOnceWithPostgreSQL(t *testing.T) {
	f := newFixture(t)

	// Viewer has no wallets.adjust; nothing changes.
	_, err := f.service.Adjust(f.ctx, f.viewer, f.customer, credit("50", "Sorry for the wait"), "k1")
	wantError(t, "viewer", err, http.StatusForbidden, "forbidden")
	if got := f.balance(f.wallet); got != "100.00" {
		t.Fatalf("balance=%s after refused credit", got)
	}

	result, err := f.service.Adjust(f.ctx, f.admin, f.customer, credit("50.5", "Sorry for the wait"), "k1")
	if err != nil {
		t.Fatalf("credit: %v", err)
	}
	if result.Replayed || result.WalletBalance != "150.50" || result.Adjustment.Direction != "CREDIT" || result.Adjustment.Amount != "50.50" ||
		result.Adjustment.ReasonLabel != "Goodwill" || result.Adjustment.CreatedByUserID != f.admin.UserID {
		t.Fatalf("result=%+v", result)
	}
	if got := f.balance(f.wallet); got != "150.50" {
		t.Fatalf("balance=%s, want 150.50", got)
	}
	var row models.WalletTransaction
	if err := f.db.First(&row, "id = ?", result.Adjustment.WalletTransactionID).Error; err != nil {
		t.Fatalf("wallet row: %v", err)
	}
	if row.WalletAdjustmentID == nil || *row.WalletAdjustmentID != result.Adjustment.ID || row.SessionID != nil || row.RoamingBookingID != nil ||
		row.RechargeOrderID != nil || row.Status != constants.FinancialStatusCompleted || row.TransactionType != constants.WalletTransactionTypeCredit ||
		row.Description != "Office credit: Goodwill" || strings.Contains(row.Description, "Sorry") {
		t.Fatalf("wallet row=%+v", row)
	}
	var count int64
	f.db.Model(&models.AuditLog{}).Where("action = ? AND entity_id = ? AND user_id = ?", walletadjust.AuditWalletAdjusted, f.customer, f.admin.UserID).Count(&count)
	if count != 1 {
		t.Fatalf("audit rows=%d", count)
	}
	var inboxBody string
	f.db.Raw(`SELECT title || ' / ' || body FROM customer_inbox_messages WHERE customer_id = ? AND message_type = ?`, f.customer, notify.CustomerWalletAdjusted).Scan(&inboxBody)
	if inboxBody != "Money added to your wallet / The operator added money to your wallet. Open your wallet for details." {
		t.Fatalf("inbox=%q", inboxBody)
	}
	var event models.OperationalEvent
	if err := f.db.First(&event, "customer_id = ? AND event_type = ?", f.customer, notify.CustomerWalletAdjusted).Error; err != nil {
		t.Fatalf("feed event: %v", err)
	}
	if event.Data["amount"] != "50.50" || event.Data["kind"] != "OFFICE_CREDIT" || event.Data["note"] != nil {
		t.Fatalf("feed data=%v", event.Data)
	}

	// The same key and request: the first answer, nothing new.
	again, err := f.service.Adjust(f.ctx, f.admin, f.customer, credit("50.50", " Sorry for the wait "), "k1")
	if err != nil || !again.Replayed || again.Adjustment.ID != result.Adjustment.ID || f.balance(f.wallet) != "150.50" {
		t.Fatalf("replay=%+v err=%v balance=%s", again, err, f.balance(f.wallet))
	}
	// The same key, another request: refused.
	_, err = f.service.Adjust(f.ctx, f.admin, f.customer, credit("60", "Sorry for the wait"), "k1")
	wantError(t, "key reuse", err, http.StatusConflict, "idempotency_conflict")
	f.db.Model(&models.WalletAdjustment{}).Where("customer_id = ?", f.customer).Count(&count)
	if count != 1 {
		t.Fatalf("adjustments=%d after replay and conflict", count)
	}

	// The customer's list: kind and label, never the note.
	customers, err := customerauth.NewService(f.db, config.Auth{}, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	list, err := customers.ListCustomerWalletTransactions(f.ctx, customerauth.Principal{CPOID: f.cpoID, CustomerID: f.customer}, customerauth.CustomerWalletTransactionQuery{})
	if err != nil || len(list.Transactions) != 1 {
		t.Fatalf("customer list=%+v err=%v", list, err)
	}
	if got := list.Transactions[0]; got.Kind != "OFFICE_CREDIT" || got.ReasonLabel != "Goodwill" || got.SessionID != nil {
		t.Fatalf("customer row=%+v", got)
	}

	// The CPO list: kind, reason, note, who and the link.
	cpoService := cpo.NewService(f.db, nil, false, "")
	staffList, err := cpoService.ListWalletTransactions(f.ctx, f.admin, cpo.WalletTransactionListQuery{CustomerID: &f.customer})
	if err != nil || len(staffList.Transactions) != 1 {
		t.Fatalf("CPO list=%+v err=%v", staffList, err)
	}
	if got := staffList.Transactions[0]; got.Kind != "OFFICE_CREDIT" || got.ReasonCategory != "GOODWILL" || got.ReasonLabel != "Goodwill" ||
		got.Note != "Sorry for the wait" || got.CreatedByUserID == nil || *got.CreatedByUserID != f.admin.UserID || got.CreatedByName != "Office ADMIN" ||
		got.WalletAdjustmentID == nil || got.SupportTicketID != nil {
		t.Fatalf("CPO row=%+v", got)
	}
	// The customer page's usage list stays charges and bookings only.
	detail, err := cpoService.GetCustomer(f.ctx, f.admin, f.customer)
	if err != nil || len(detail.UsageWalletTransactions) != 0 {
		t.Fatalf("usage list=%+v err=%v", detail.UsageWalletTransactions, err)
	}
}

func TestOfficeCorrectionLimitsWithPostgreSQL(t *testing.T) {
	f := newFixture(t)
	debit := func(amount string) walletadjust.Request {
		return walletadjust.Request{Action: "CORRECTION", Direction: "DEBIT", Amount: amount, ReasonCategory: "BILLING_MISTAKE", Note: "Double top-up credited"}
	}
	// Below zero is refused; down to exactly zero is fine.
	_, err := f.service.Adjust(f.ctx, f.admin, f.customer, debit("100.01"), "d1")
	wantError(t, "below zero", err, http.StatusConflict, "correction_exceeds_available")
	result, err := f.service.Adjust(f.ctx, f.admin, f.customer, debit("40"), "d2")
	if err != nil || result.WalletBalance != "60.00" || result.Adjustment.Direction != "DEBIT" {
		t.Fatalf("debit: %+v %v", result, err)
	}
	var row models.WalletTransaction
	f.db.First(&row, "id = ?", result.Adjustment.WalletTransactionID)
	if row.TransactionType != constants.WalletTransactionTypeDebit || row.Description != "Office correction: Billing mistake" {
		t.Fatalf("debit row=%+v", row)
	}
	// Money held for a booking cannot be taken.
	f.bookingHold(f.customer, f.wallet, "50.00")
	_, err = f.service.Adjust(f.ctx, f.admin, f.customer, debit("10.01"), "d3")
	wantError(t, "held money", err, http.StatusConflict, "correction_exceeds_available")
	if _, err := f.service.Adjust(f.ctx, f.admin, f.customer, debit("10"), "d4"); err != nil {
		t.Fatalf("debit down to the held money: %v", err)
	}
	if got := f.balance(f.wallet); got != "50.00" {
		t.Fatalf("balance=%s, want 50.00", got)
	}
	// A wallet in debt: a write-off credit brings it back; no debit at all.
	owing, owingWallet := f.newCustomer("-25.00")
	_, err = f.service.Adjust(f.ctx, f.admin, owing, debit("1"), "d5")
	wantError(t, "debit on owing wallet", err, http.StatusConflict, "correction_exceeds_available")
	writeOff := walletadjust.Request{Action: "CORRECTION", Direction: "CREDIT", Amount: "25", ReasonCategory: "WRITE_OFF", Note: "Fault on our side"}
	if _, err := f.service.Adjust(f.ctx, f.admin, owing, writeOff, "w1"); err != nil || f.balance(owingWallet) != "0.00" {
		t.Fatalf("write-off: %v balance=%s", err, f.balance(owingWallet))
	}
}

func TestOfficeActionChecksWithPostgreSQL(t *testing.T) {
	f := newFixture(t)
	bad := []struct {
		label   string
		request walletadjust.Request
		key     string
		code    string
	}{
		{"no key", credit("1", "Valid note"), " ", "invalid_idempotency_key"},
		{"long key", credit("1", "Valid note"), strings.Repeat("k", 65), "invalid_idempotency_key"},
		{"action", walletadjust.Request{Action: "REFUND", Amount: "1", ReasonCategory: "GOODWILL", Note: "Valid note"}, "a", "invalid_action"},
		{"credit that removes", walletadjust.Request{Action: "CREDIT_OFFICE", Direction: "DEBIT", Amount: "1", ReasonCategory: "GOODWILL", Note: "Valid note"}, "a", "invalid_direction"},
		{"correction without direction", walletadjust.Request{Action: "CORRECTION", Amount: "1", ReasonCategory: "GOODWILL", Note: "Valid note"}, "a", "invalid_direction"},
		{"zero", credit("0", "Valid note"), "a", "invalid_amount"},
		{"three decimals", credit("1.005", "Valid note"), "a", "invalid_amount"},
		{"too large", credit("1000000000000", "Valid note"), "a", "amount_too_large"},
		{"category", walletadjust.Request{Action: "CREDIT_OFFICE", Amount: "1", ReasonCategory: "BONUS", Note: "Valid note"}, "a", "invalid_reason_category"},
		{"short note", credit("1", " abcd "), "a", "invalid_note"},
		{"long note", credit("1", strings.Repeat("n", 501)), "a", "invalid_note"},
	}
	for _, c := range bad {
		_, err := f.service.Adjust(f.ctx, f.admin, f.customer, c.request, c.key)
		wantError(t, c.label, err, http.StatusBadRequest, c.code)
	}
	_, err := f.service.Adjust(f.ctx, f.admin, uuid.New(), credit("1", "Valid note"), "a")
	wantError(t, "unknown customer", err, http.StatusNotFound, "customer_not_found")

	// Dispute link: same customer's dispute only.
	if _, err := f.service.Adjust(f.ctx, f.admin, f.customer, credit("1", "Seed row"), "seed"); err != nil {
		t.Fatal(err)
	}
	other, _ := f.newCustomer("0")
	if _, err := f.service.Adjust(f.ctx, f.admin, other, credit("1", "Seed row"), "seed"); err != nil {
		t.Fatal(err)
	}
	mine, theirs, general := f.ticket(f.customer, true), f.ticket(other, true), f.ticket(f.customer, false)
	for label, ticket := range map[string]uuid.UUID{"other customer's dispute": theirs, "not a dispute": general, "unknown": uuid.New()} {
		request := credit("5", "Refund for dispute")
		request.SupportTicketID = &ticket
		_, err := f.service.Adjust(f.ctx, f.admin, f.customer, request, "t-"+label)
		wantError(t, label, err, http.StatusBadRequest, "invalid_support_ticket")
	}
	request := walletadjust.Request{Action: "CREDIT_OFFICE", Amount: "5", ReasonCategory: "CHARGE_REFUND", Note: "Refund for dispute", SupportTicketID: &mine}
	result, err := f.service.Adjust(f.ctx, f.admin, f.customer, request, "t-mine")
	if err != nil || result.Adjustment.SupportTicketID == nil || *result.Adjustment.SupportTicketID != mine {
		t.Fatalf("linked credit: %+v %v", result, err)
	}
	var status string
	f.db.Raw(`SELECT status FROM support_tickets WHERE id = ?`, mine).Scan(&status)
	if status != "CLOSED" {
		t.Fatalf("linking changed the ticket: %s", status)
	}

	// Blocked: allowed (to settle up). Deleted: refused.
	f.db.Exec(`UPDATE customers SET status = 'BLOCKED' WHERE id = ?`, other)
	if _, err := f.service.Adjust(f.ctx, f.admin, other, credit("1", "Settle before block"), "b1"); err != nil {
		t.Fatalf("blocked customer: %v", err)
	}
	f.db.Exec(`UPDATE customers SET status = 'DELETED', deleted_at = now() WHERE id = ?`, other)
	_, err = f.service.Adjust(f.ctx, f.admin, other, credit("1", "After delete"), "x1")
	wantError(t, "deleted customer", err, http.StatusConflict, "customer_deleted")

	// Another CPO's staff cannot reach this customer.
	g := newFixture(t)
	_, err = g.service.Adjust(g.ctx, g.admin, f.customer, credit("1", "Wrong tenant"), "x2")
	wantError(t, "other CPO", err, http.StatusNotFound, "customer_not_found")
}
