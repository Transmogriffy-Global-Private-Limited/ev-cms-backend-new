package customerauth

import (
	"errors"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Lock-out core (wallet + accounts slice 1): one place decides when a
// customer account may be shut, and a charging start or van booking that
// raced a block re-reads the status under the wallet lock.

func lockOutStaff(t *testing.T, database *gorm.DB) uuid.UUID {
	t.Helper()
	now := time.Now().UTC()
	user := models.User{ID: uuid.New(), Email: uuid.NewString() + "@example.com", PasswordHash: "not-used", FullName: "Lock-out test staff",
		IsActive: true, IsVerified: true, PasswordChangedAt: now, CreatedAt: now, UpdatedAt: now}
	if err := database.Create(&user).Error; err != nil {
		t.Fatalf("create staff user: %v", err)
	}
	return user.ID
}

func blockRequest(principal Principal, staff uuid.UUID) LockOut {
	return LockOut{CPOID: principal.CPOID, CustomerID: principal.CustomerID, To: constants.CustomerStatusBlocked,
		StaffUserID: &staff, Reason: "Repeated unpaid charges", RefusedCode: "customer_has_open_items",
		RefusedMessage: "The customer has something open.", Now: time.Now().UTC()}
}

func lockOut(database *gorm.DB, request LockOut) (LockedOut, error) {
	var result LockedOut
	err := database.Transaction(func(tx *gorm.DB) error {
		var err error
		result, err = LockOutCustomer(tx, request)
		return err
	})
	return result, err
}

func requireReasons(t *testing.T, label string, err error, want ...string) {
	t.Helper()
	var refused *LockOutRefusedError
	if !errors.As(err, &refused) || refused.Code != "customer_has_open_items" {
		t.Fatalf("%s: err=%v, want LockOutRefusedError", label, err)
	}
	if !reflect.DeepEqual(refused.Reasons, want) {
		t.Fatalf("%s: reasons=%v, want %v", label, refused.Reasons, want)
	}
	if refused.Status() != http.StatusConflict {
		t.Fatalf("%s: status=%d", label, refused.Status())
	}
	body := refused.Body()["error"].(map[string]any)
	if !reflect.DeepEqual(body["reasons"], want) || body["code"] != "customer_has_open_items" {
		t.Fatalf("%s: body=%v", label, body)
	}
}

func customerStatus(t *testing.T, database *gorm.DB, customerID uuid.UUID) models.Customer {
	t.Helper()
	var customer models.Customer
	if err := database.First(&customer, "id = ?", customerID).Error; err != nil {
		t.Fatalf("load customer: %v", err)
	}
	return customer
}

func TestLockOutRefusesEveryOpenItemWithPostgreSQL(t *testing.T) {
	h := newSettlementHarness(t)
	staff := lockOutStaff(t, h.db)
	principal := createChargingAdmissionCustomer(t, h.db, h.fixture.cpo.ID, time.Now().UTC())

	// An open van booking with money held.
	bookingID := h.openBooking(principal, "OFFERED", "300.00")
	_, err := lockOut(h.db, blockRequest(principal, staff))
	requireReasons(t, "open booking", err, ReasonBookingOpen, ReasonMoneyHeld)

	// Closed, but its bill is not paid yet.
	h.closeBooking(bookingID)
	now := time.Now().UTC()
	if err := h.db.Exec(`UPDATE cow_roaming_bookings SET bill_status = 'PENDING', bill_reason = 'NO_SHOW', bill_next_try_at = ?, bill_retry_until = ? WHERE id = ?`,
		now, now.Add(time.Hour), bookingID).Error; err != nil {
		t.Fatalf("mark bill pending: %v", err)
	}
	_, err = lockOut(h.db, blockRequest(principal, staff))
	requireReasons(t, "unpaid bill", err, ReasonBookingBillUnpaid)
	if err := h.db.Exec(`UPDATE cow_roaming_bookings SET bill_status = 'FREE', bill_reason = 'FREE', bill_total = 0, billed_at = ?, bill_next_try_at = NULL, bill_retry_until = NULL WHERE id = ?`,
		now, bookingID).Error; err != nil {
		t.Fatalf("settle bill: %v", err)
	}

	// A charge start in flight (with its wallet hold).
	connector := h.fixture.newConnector(t)
	setChargingAdmissionProjection(t, h.db, h.fixture, connector.ID, "ONLINE", "Available", time.Now().UTC())
	started, err := h.service.StartCharging(h.ctx, principal, ChargingStartRequest{ChargerID: h.fixture.charger.ChargerID, ConnectorID: connector.ID}, uuid.NewString())
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	before := customerStatus(t, h.db, principal.CustomerID)
	_, err = lockOut(h.db, blockRequest(principal, staff))
	requireReasons(t, "open charge", err, ReasonChargingOpen, ReasonMoneyHeld)
	if after := customerStatus(t, h.db, principal.CustomerID); after.Status != constants.CustomerStatusActive || !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("refused block changed the customer: %+v", after)
	}
	if err := h.db.Model(&models.ChargingStartIntent{}).Where("id = ?", started.StartIntentID).Update("status", constants.StartIntentStatusExpired).Error; err != nil {
		t.Fatal(err)
	}
	if err := h.db.Model(&models.WalletHold{}).Where("start_intent_id = ?", started.StartIntentID).
		Updates(map[string]any{"status": constants.WalletHoldStatusReleased, "released_at": time.Now().UTC()}).Error; err != nil {
		t.Fatal(err)
	}

	// Nothing open: logins end, pending codes are void, the block is audited.
	sessionID := uuid.New()
	if err := h.db.Exec(`INSERT INTO customer_auth_sessions (id, cpo_id, customer_id, created_at, last_seen_at, expires_at) VALUES (?, ?, ?, ?, ?, ?)`,
		sessionID, principal.CPOID, principal.CustomerID, now, now, now.Add(time.Hour)).Error; err != nil {
		t.Fatalf("insert session: %v", err)
	}
	if err := h.db.Exec(`INSERT INTO customer_auth_refresh_tokens (id, session_id, token_hash, expires_at, created_at) VALUES (?, ?, ?, ?, ?)`,
		uuid.New(), sessionID, uuid.NewString(), now.Add(time.Hour), now).Error; err != nil {
		t.Fatalf("insert refresh token: %v", err)
	}
	if err := h.db.Exec(`INSERT INTO customer_auth_challenges (id, cpo_id, customer_id, purpose, code_hash, expires_at, attempts, max_attempts, resend_available_at, created_at)
		VALUES (?, ?, ?, 'CUSTOMER_LOGIN_2FA', '\x00', ?, 0, 5, ?, ?)`, uuid.New(), principal.CPOID, principal.CustomerID, now.Add(time.Hour), now, now).Error; err != nil {
		t.Fatalf("insert challenge: %v", err)
	}
	if _, err := lockOut(h.db, blockRequest(principal, staff)); err != nil {
		t.Fatalf("block: %v", err)
	}
	blocked := customerStatus(t, h.db, principal.CustomerID)
	if blocked.Status != constants.CustomerStatusBlocked || blocked.BlockedReason == nil || *blocked.BlockedReason != "Repeated unpaid charges" ||
		blocked.BlockedAt == nil || blocked.BlockedByUserID == nil || *blocked.BlockedByUserID != staff || blocked.DeletedAt != nil {
		t.Fatalf("blocked customer=%+v", blocked)
	}
	var open int64
	h.db.Raw(`SELECT count(*) FROM customer_auth_sessions WHERE customer_id = ? AND revoked_at IS NULL`, principal.CustomerID).Scan(&open)
	if open != 0 {
		t.Fatalf("open sessions=%d after block", open)
	}
	h.db.Raw(`SELECT count(*) FROM customer_auth_refresh_tokens WHERE session_id = ? AND revoked_at IS NULL`, sessionID).Scan(&open)
	if open != 0 {
		t.Fatalf("live refresh tokens=%d after block", open)
	}
	h.db.Raw(`SELECT count(*) FROM customer_auth_challenges WHERE customer_id = ? AND invalidated_at IS NULL`, principal.CustomerID).Scan(&open)
	if open != 0 {
		t.Fatalf("pending sign-in codes=%d after block", open)
	}
	var audit models.AuditLog
	if err := h.db.First(&audit, "entity_id = ? AND action = ?", principal.CustomerID, AuditCustomerBlocked).Error; err != nil {
		t.Fatalf("block audit: %v", err)
	}
	if audit.UserID == nil || *audit.UserID != staff || audit.Details["reason"] != "Repeated unpaid charges" {
		t.Fatalf("audit=%+v", audit)
	}

	// Blocking again is refused.
	if _, err := lockOut(h.db, blockRequest(principal, staff)); !errors.Is(err, ErrCustomerAlreadyBlocked) {
		t.Fatalf("second block: err=%v", err)
	}
	other := blockRequest(principal, staff)
	other.CustomerID = uuid.New()
	if _, err := lockOut(h.db, other); !errors.Is(err, ErrCustomerNotFound) {
		t.Fatalf("unknown customer: err=%v", err)
	}
}

func requireNotActive(t *testing.T, label string, err error) {
	t.Helper()
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusForbidden || apiErr.Code != "customer_not_active" {
		t.Fatalf("%s: err=%v, want 403 customer_not_active", label, err)
	}
}

// A start that began before the block committed waits on the wallet lock and
// is then refused: no intent, no hold, no HAL command.
func TestStartRacingABlockIsRefusedWithPostgreSQL(t *testing.T) {
	h := newSettlementHarness(t)
	staff := lockOutStaff(t, h.db)
	principal := createChargingAdmissionCustomer(t, h.db, h.fixture.cpo.ID, time.Now().UTC())
	connector := h.fixture.newConnector(t)
	setChargingAdmissionProjection(t, h.db, h.fixture, connector.ID, "ONLINE", "Available", time.Now().UTC())
	before := chargingAdmissionSideEffects(t, h.db, h.fixture.cpo.ID)

	tx := h.db.Begin()
	if _, err := LockOutCustomer(tx, blockRequest(principal, staff)); err != nil {
		tx.Rollback()
		t.Fatalf("block under lock: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := h.service.StartCharging(h.ctx, principal, ChargingStartRequest{ChargerID: h.fixture.charger.ChargerID, ConnectorID: connector.ID}, uuid.NewString())
		done <- err
	}()
	select {
	case err := <-done:
		tx.Rollback()
		t.Fatalf("start finished while the block held the wallet lock: %v", err)
	case <-time.After(500 * time.Millisecond):
	}
	if err := tx.Commit().Error; err != nil {
		t.Fatalf("commit block: %v", err)
	}
	select {
	case err := <-done:
		requireNotActive(t, "start after block", err)
	case <-time.After(10 * time.Second):
		t.Fatal("start never finished")
	}
	if after := chargingAdmissionSideEffects(t, h.db, h.fixture.cpo.ID); after != before {
		t.Fatalf("refused start left side effects: before=%+v after=%+v", before, after)
	}
}

// Placing a van booking takes the wallet lock through BookingMoney(lock):
// after a block it is refused there; the unlocked read (search) is unchanged.
func TestBookingMoneyRefusesBlockedCustomerWithPostgreSQL(t *testing.T) {
	h := newSettlementHarness(t)
	staff := lockOutStaff(t, h.db)
	principal := createChargingAdmissionCustomer(t, h.db, h.fixture.cpo.ID, time.Now().UTC())
	money, err := BookingMoney(h.db, principal.CPOID, principal.CustomerID, principal.Wallet.ID, true)
	if err != nil || !money.Equal(decimal.RequireFromString("1000.00")) {
		t.Fatalf("active customer: money=%s err=%v", money, err)
	}
	if _, err := lockOut(h.db, blockRequest(principal, staff)); err != nil {
		t.Fatalf("block: %v", err)
	}
	err = h.db.Transaction(func(tx *gorm.DB) error {
		_, err := BookingMoney(tx, principal.CPOID, principal.CustomerID, principal.Wallet.ID, true)
		return err
	})
	requireNotActive(t, "locked booking money after block", err)
	if _, err := BookingMoney(h.db, principal.CPOID, principal.CustomerID, principal.Wallet.ID, false); err != nil {
		t.Fatalf("unlocked read after block: %v", err)
	}
}
