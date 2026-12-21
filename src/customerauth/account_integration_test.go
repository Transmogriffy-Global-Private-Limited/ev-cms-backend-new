package customerauth

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/invoice"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/google/uuid"
)

// Wallet + accounts slices 3 and 4: what a blocked customer sees at login,
// and a customer deleting their own account.

const accountTestPassword = "CustomerPassword!123"

// accountServices returns a mail-enabled customer service on the harness
// database (sign-in codes and the delete mail go to the outbox) and the box
// that opens its mail.
func accountServices(t *testing.T, h *settlementHarness) (*Service, *security.SecretBox) {
	t.Helper()
	box, err := security.NewSecretBox("customer-account-test", []byte(strings.Repeat("m", 32)))
	if err != nil {
		t.Fatalf("create mail encryption: %v", err)
	}
	tokens, err := security.NewTokenManager("customer-account-test", "customer-account-test-api", 15*time.Minute, []byte(strings.Repeat("s", 32)), []byte(strings.Repeat("e", 32)))
	if err != nil {
		t.Fatalf("create token manager: %v", err)
	}
	service, err := NewService(h.db, config.Auth{OTPExpiry: 10 * time.Minute, OTPResendCooldown: time.Second, OTPHMACKey: []byte(strings.Repeat("o", 32)),
		RateLimitWindow: time.Minute, RateLimitMax: 100, SessionTTL: 24 * time.Hour, LoginMaxAttempts: 5, LoginLockDuration: time.Minute}, true, cmsmail.NewOutbox(box), tokens)
	if err != nil {
		t.Fatalf("create customer service: %v", err)
	}
	return service, box
}

// withPassword gives a test customer a real password and email.
func withPassword(t *testing.T, h *settlementHarness, principal Principal) string {
	t.Helper()
	hash, err := security.HashPassword(accountTestPassword)
	if err != nil {
		t.Fatal(err)
	}
	email := "account-" + uuid.NewString() + "@example.com"
	if err := h.db.Model(&models.Customer{}).Where("id = ?", principal.CustomerID).
		Updates(map[string]any{"password_hash": hash, "email": email, "full_name": "Asha Roy", "phone": "+919800000000"}).Error; err != nil {
		t.Fatal(err)
	}
	return email
}

func TestBlockedCustomerLoginWithPostgreSQL(t *testing.T) {
	h := newSettlementHarness(t)
	service, box := accountServices(t, h)
	principal := createChargingAdmissionCustomer(t, h.db, h.fixture.cpo.ID, time.Now().UTC())
	email := withPassword(t, h, principal)
	ip := "127.0.0.1"
	metadata := RequestMetadata{IPAddress: &ip, UserAgent: "account-test"}
	tokens := loginCustomer(t, h.ctx, h.db, box, service, h.fixture.cpo.AppID, email, accountTestPassword, metadata)
	if _, err := service.ValidateAccess(h.ctx, tokens.AccessToken); err != nil {
		t.Fatalf("access before block: %v", err)
	}

	staff := lockOutStaff(t, h.db)
	if _, err := lockOut(h.db, blockRequest(principal, staff)); err != nil {
		t.Fatalf("block: %v", err)
	}
	if _, err := service.ValidateAccess(h.ctx, tokens.AccessToken); err == nil {
		t.Fatal("access token still works after block")
	}
	if _, err := service.Refresh(h.ctx, h.fixture.cpo.AppID, RefreshRequest{RefreshToken: tokens.RefreshToken}, metadata); err == nil {
		t.Fatal("refresh token still works after block")
	}
	// The right password: the blocked message. A wrong one: the usual answer.
	_, err := service.Login(h.ctx, h.fixture.cpo.AppID, LoginRequest{Email: email, Password: accountTestPassword}, metadata)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusForbidden || apiErr.Code != "customer_blocked" {
		t.Fatalf("blocked login: err=%v, want 403 customer_blocked", err)
	}
	_, err = service.Login(h.ctx, h.fixture.cpo.AppID, LoginRequest{Email: email, Password: "WrongPassword!123"}, metadata)
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusUnauthorized || apiErr.Code != "invalid_credentials" {
		t.Fatalf("blocked login, wrong password: err=%v, want 401 invalid_credentials", err)
	}

	// Unblocked (as the office does it): login works again.
	if err := h.db.Exec(`UPDATE customers SET status = 'ACTIVE', blocked_reason = NULL, blocked_at = NULL, blocked_by_user_id = NULL WHERE id = ?`, principal.CustomerID).Error; err != nil {
		t.Fatal(err)
	}
	again := loginCustomer(t, h.ctx, h.db, box, service, h.fixture.cpo.AppID, email, accountTestPassword, metadata)
	if _, err := service.ValidateAccess(h.ctx, again.AccessToken); err != nil {
		t.Fatalf("access after unblock: %v", err)
	}
}

func requireNotDeletable(t *testing.T, label string, err error, want ...string) {
	t.Helper()
	var refused *LockOutRefusedError
	if !errors.As(err, &refused) || refused.Code != "account_not_deletable" || !reflect.DeepEqual(refused.Reasons, want) {
		t.Fatalf("%s: err=%v (%+v), want account_not_deletable %v", label, err, refused, want)
	}
}

func TestCustomerDeletesOwnAccountWithPostgreSQL(t *testing.T) {
	h := newSettlementHarness(t)
	service, box := accountServices(t, h)

	// A finished, invoiced charge first.
	run := h.start(20 * time.Minute)
	h.complete(&run, 5000)
	if run.session.Status != constants.SessionStatusCompleted || run.session.SettlementStatus != "SETTLED" {
		t.Fatalf("charge did not settle: %+v", run.session)
	}
	invoices, err := invoice.NewService(h.db, config.Invoice{StorageRoot: t.TempDir(), WorkerPoll: time.Minute, BatchSize: 20}, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	issued, err := invoices.EnsureInvoice(h.ctx, run.session.ID)
	if err != nil || issued.ID == uuid.Nil {
		t.Fatalf("issue invoice: %+v %v", issued, err)
	}
	snapshotBefore, _ := json.Marshal(issued.Snapshot)

	principal := run.principal
	email := withPassword(t, h, principal)
	metadata := RequestMetadata{UserAgent: "account-test"}
	del := func(password string) error {
		return service.DeleteAccount(h.ctx, principal, DeleteAccountRequest{Password: password}, metadata)
	}

	// Personal things to erase.
	now := time.Now().UTC()
	mustExec := func(sql string, args ...any) {
		t.Helper()
		if err := h.db.Exec(sql, args...).Error; err != nil {
			t.Fatalf("%s: %v", strings.Fields(sql)[0:3], err)
		}
	}
	vehicleID, addressID, sessionID := uuid.New(), uuid.New(), uuid.New()
	mustExec(`INSERT INTO vehicles (id, cpo_id, customer_id, vehicle_number, date_added, created_at, updated_at, version) VALUES (?, ?, ?, 'WB01AB1234', ?, ?, ?, 1)`,
		vehicleID, principal.CPOID, principal.CustomerID, now, now, now)
	mustExec(`INSERT INTO cow_customer_addresses (id, cpo_id, customer_id, label, line1, line2, locality, city, state, postal_code, country_code, landmark, building_instructions, floor, contact_instructions, geocode_provider, geocode_provider_place_id, is_default, is_active, version, created_at, updated_at)
		VALUES (?, ?, ?, 'Home', '1 Lake Road', '', '', 'Kolkata', 'West Bengal', '700001', 'IN', '', '', '', '', '', '', true, true, 1, ?, ?)`,
		addressID, principal.CPOID, principal.CustomerID, now, now)
	mustExec(`INSERT INTO customer_favorite_chargers (cpo_id, customer_id, charger_id, created_at) VALUES (?, ?, ?, ?)`, principal.CPOID, principal.CustomerID, h.fixture.charger.ID, now)
	mustExec(`INSERT INTO customer_inbox_messages (id, cpo_id, customer_id, message_type, title, body, resource_type, resource_id, created_at) VALUES (?, ?, ?, 'x', 't', 'b', 'R', 'r', ?)`,
		uuid.New(), principal.CPOID, principal.CustomerID, now)
	mustExec(`INSERT INTO customer_ratings (id, cpo_id, customer_id, charger_id, session_id, overall_rating, reason, created_at, updated_at) VALUES (?, ?, ?, ?, ?, 4, 'Slow charger near my office', ?, ?)`,
		uuid.New(), principal.CPOID, principal.CustomerID, h.fixture.charger.ID, run.session.ID, now, now)
	mustExec(`INSERT INTO customer_auth_sessions (id, cpo_id, customer_id, created_at, last_seen_at, expires_at, user_agent) VALUES (?, ?, ?, ?, ?, ?, 'phone')`,
		sessionID, principal.CPOID, principal.CustomerID, now, now, now.Add(time.Hour))
	mustExec(`INSERT INTO customer_auth_refresh_tokens (id, session_id, token_hash, expires_at, created_at) VALUES (?, ?, ?, ?, ?)`, uuid.New(), sessionID, uuid.NewString(), now.Add(time.Hour), now)
	// A van booking that is closed and billed keeps its snapshots; its saved
	// vehicle and address links are cleared.
	bookingID := h.openBooking(principal, "OFFERED", "")
	h.closeBooking(bookingID)
	mustExec(`UPDATE cow_roaming_bookings SET vehicle_id = ?, address_id = ?, address_snapshot = '{"line1":"1 Lake Road"}', bill_status = 'FREE', bill_reason = 'FREE', bill_total = 0, billed_at = ? WHERE id = ?`,
		vehicleID, addressID, now, bookingID)

	// Wrong password.
	err = del("WrongPassword!123")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusForbidden || apiErr.Code != "invalid_password" {
		t.Fatalf("wrong password: err=%v", err)
	}

	// Money left, a top-up just started, an open dispute: every reason at once.
	var walletRow string
	h.db.Raw(`SELECT id::text FROM wallet_transactions WHERE wallet_id = ? LIMIT 1`, principal.Wallet.ID).Scan(&walletRow)
	disputeID := uuid.New()
	mustExec(`INSERT INTO support_tickets (id, cpo_id, channel, customer_id, subject, status, dispute_reason, wallet_transaction_id, created_at, updated_at) VALUES (?, ?, 'CUSTOMER_CPO', ?, 'Charged wrong', 'OPEN', 'WRONG_AMOUNT', ?, ?, ?)`,
		disputeID, principal.CPOID, principal.CustomerID, walletRow, now, now)
	orderID := uuid.New()
	mustExec(`INSERT INTO wallet_recharge_orders (id, cpo_id, customer_id, wallet_id, provider, idempotency_key, amount_minor, currency, receipt, status, provider_order_payload, created_at, updated_at)
		VALUES (?, ?, ?, ?, 'RAZORPAY', ?, 10000, 'INR', 'r1', 'PAYMENT_PENDING', '{}', ?, ?)`, orderID, principal.CPOID, principal.CustomerID, principal.Wallet.ID, uuid.NewString(), now, now)
	requireNotDeletable(t, "money, top-up, dispute", del(accountTestPassword), ReasonWalletHasMoney, ReasonTopUpInProgress, ReasonDisputeOpen)

	// Money owed; the top-up is older than 30 minutes; the dispute resolved.
	mustExec(`UPDATE wallets SET balance = -5 WHERE id = ?`, principal.Wallet.ID)
	mustExec(`UPDATE wallet_recharge_orders SET created_at = ? WHERE id = ?`, now.Add(-31*time.Minute), orderID)
	mustExec(`UPDATE support_tickets SET status = 'RESOLVED' WHERE id = ?`, disputeID)
	requireNotDeletable(t, "money owed", del(accountTestPassword), ReasonWalletOwesMoney)

	// An open charge (shared lock-out reasons come first).
	mustExec(`UPDATE wallets SET balance = 0 WHERE id = ?`, principal.Wallet.ID)
	open := h.openBooking(principal, "PICKING", "")
	requireNotDeletable(t, "open booking", del(accountTestPassword), ReasonBookingOpen)
	h.closeBooking(open)
	mustExec(`UPDATE cow_roaming_bookings SET bill_status = 'FREE', bill_reason = 'FREE', bill_total = 0, billed_at = ? WHERE id = ?`, now, open)

	// Exactly zero and nothing open: deleted.
	if err := del(accountTestPassword); err != nil {
		t.Fatalf("delete: %v", err)
	}
	customer := customerStatus(t, h.db, principal.CustomerID)
	if customer.Status != constants.CustomerStatusDeleted || customer.DeletedAt == nil || customer.FullName != DeletedCustomerName ||
		customer.Email != DeletedCustomerEmail(principal.CustomerID) || customer.Phone != nil || customer.UserGroupID != nil {
		t.Fatalf("deleted customer=%+v", customer)
	}
	if ok, _ := security.VerifyPassword(accountTestPassword, customer.PasswordHash); ok {
		t.Fatal("the old password still matches")
	}
	counts := map[string]string{
		"vehicles":                     `SELECT count(*) FROM vehicles WHERE customer_id = ?`,
		"addresses":                    `SELECT count(*) FROM cow_customer_addresses WHERE customer_id = ?`,
		"favourites":                   `SELECT count(*) FROM customer_favorite_chargers WHERE customer_id = ?`,
		"inbox":                        `SELECT count(*) FROM customer_inbox_messages WHERE customer_id = ?`,
		"sessions":                     `SELECT count(*) FROM customer_auth_sessions WHERE customer_id = ?`,
		"challenges":                   `SELECT count(*) FROM customer_auth_challenges WHERE customer_id = ?`,
		"rating comments":              `SELECT count(*) FROM customer_ratings WHERE customer_id = ? AND reason IS NOT NULL`,
		"bookings still pointing back": `SELECT count(*) FROM cow_roaming_bookings WHERE customer_id = ? AND (vehicle_id IS NOT NULL OR address_id IS NOT NULL)`,
	}
	for label, sql := range counts {
		var n int64
		h.db.Raw(sql, principal.CustomerID).Scan(&n)
		if n != 0 {
			t.Fatalf("%s left after delete: %d", label, n)
		}
	}
	var kept struct {
		Ratings, Sessions, Tickets, WalletRows, Bookings int64
		Snapshot                                         string
	}
	h.db.Raw(`SELECT (SELECT count(*) FROM customer_ratings WHERE customer_id = ? AND overall_rating = 4) AS ratings,
		(SELECT count(*) FROM charging_sessions WHERE customer_id = ?) AS sessions,
		(SELECT count(*) FROM support_tickets WHERE customer_id = ?) AS tickets,
		(SELECT count(*) FROM wallet_transactions WHERE wallet_id = ?) AS wallet_rows,
		(SELECT count(*) FROM cow_roaming_bookings WHERE customer_id = ?) AS bookings,
		(SELECT address_snapshot::text FROM cow_roaming_bookings WHERE id = ?) AS snapshot`,
		principal.CustomerID, principal.CustomerID, principal.CustomerID, principal.Wallet.ID, principal.CustomerID, bookingID).Scan(&kept)
	if kept.Ratings != 1 || kept.Sessions != 1 || kept.Tickets != 1 || kept.WalletRows == 0 || kept.Bookings != 2 || !strings.Contains(kept.Snapshot, "1 Lake Road") {
		t.Fatalf("history kept=%+v", kept)
	}
	var after models.ChargingSessionInvoice
	if err := h.db.First(&after, "id = ?", issued.ID).Error; err != nil {
		t.Fatalf("invoice after delete: %v", err)
	}
	if snapshotAfter, _ := json.Marshal(after.Snapshot); string(snapshotAfter) != string(snapshotBefore) {
		t.Fatal("invoice snapshot changed on delete")
	}
	if err := invoices.Reconcile(h.ctx, 500); err != nil {
		t.Logf("invoice reconcile (other rows of the shared test database may fail): %v", err)
	}
	download, err := invoices.OpenCPOSession(h.ctx, principal.CPOID, run.session.ID)
	if err != nil {
		t.Fatalf("CPO invoice download after delete: %v", err)
	}
	pdf, _ := io.ReadAll(download.Content)
	_ = download.Content.Close()
	if !strings.HasPrefix(string(pdf), "%PDF") {
		t.Fatalf("invoice download is not a PDF (%d bytes)", len(pdf))
	}

	// One confirmation mail to the old address, and the audit row.
	mail := readCustomerOTPMessage(t, h.db, box, strings.ToLower(email), accountDeletedMailTemplate, principal.CPOID)
	if mail.RecipientName != "Asha Roy" || mail.CPOName == "" || mail.OccurredAt.IsZero() {
		t.Fatalf("delete mail payload=%+v", mail)
	}
	var audit models.AuditLog
	if err := h.db.First(&audit, "entity_id = ? AND action = ?", principal.CustomerID, AuditCustomerDeleted).Error; err != nil || audit.UserID != nil ||
		audit.Details["actor_customer_id"] != principal.CustomerID.String() {
		t.Fatalf("delete audit=%+v err=%v", audit, err)
	}

	// Final: a second delete is refused; the email can sign up again as a new
	// account (the old row no longer holds it).
	if err := del(accountTestPassword); !errors.Is(err, errUnauthorized) {
		t.Fatalf("second delete: err=%v", err)
	}
	fresh := models.Customer{ID: uuid.New(), CPOID: principal.CPOID, Email: email, PasswordHash: "test-password-hash", FullName: "New Asha",
		Status: constants.CustomerStatusActive, PasswordChangedAt: now, CreatedAt: now, UpdatedAt: now}
	if err := h.db.Create(&fresh).Error; err != nil {
		t.Fatalf("same email as a new account: %v", err)
	}
}
