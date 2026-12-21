package customerblock_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpo"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerblock"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/inbox"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type fixture struct {
	t       *testing.T
	ctx     context.Context
	db      *gorm.DB
	service *customerblock.Service
	cpoID   uuid.UUID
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
	row := models.CPO{ID: uuid.New(), Slug: "block-" + uuid.NewString()[:8], BusinessName: "Block CPO", CompanyType: constants.CPOCompanyTypeCompany,
		GSTIN: testsupport.ValidGSTIN("19"), Address: "1 Test Road", City: "Kolkata", State: "West Bengal", Pincode: "700001", Status: constants.CPOStatusActive,
		StatusReason: "Integration test", StatusChangedAt: now, AppID: "cpo_dummy_" + uuid.NewString(), AppIDMode: constants.CPOAppIDModeDummy, AppIDUpdatedAt: now,
		CreatedAt: now, UpdatedAt: now}
	if err := gormDB.Create(&row).Error; err != nil {
		t.Fatalf("create CPO: %v", err)
	}
	events := operationalrealtime.New(gormDB, config.Platform{EventRetention: time.Hour})
	return &fixture{t: t, ctx: ctx, db: gormDB, cpoID: row.ID,
		service: customerblock.NewService(gormDB).WithNotifier(notify.New(events).WithInbox(inbox.NewWriter(events)))}
}

func (f *fixture) staff(role constants.CPORole) auth.Principal {
	f.t.Helper()
	now := time.Now().UTC()
	user := models.User{ID: uuid.New(), Email: uuid.NewString() + "@example.test", PasswordHash: "integration-test-only", FullName: "Office " + string(role),
		IsActive: true, IsVerified: true, PasswordChangedAt: now, CreatedAt: now, UpdatedAt: now}
	if err := f.db.Create(&user).Error; err != nil {
		f.t.Fatalf("create staff: %v", err)
	}
	if err := f.db.Create(&models.CPOMembership{ID: uuid.New(), CPOID: f.cpoID, UserID: user.ID, Role: role, Status: constants.MembershipStatusActive, CreatedAt: now, UpdatedAt: now}).Error; err != nil {
		f.t.Fatalf("create membership: %v", err)
	}
	cpoID := f.cpoID
	return auth.Principal{UserID: user.ID, Scope: constants.AuthScopeCPO, CPOID: &cpoID, Role: &role}
}

func (f *fixture) customer() (uuid.UUID, uuid.UUID) {
	f.t.Helper()
	now := time.Now().UTC()
	customer := models.Customer{ID: uuid.New(), CPOID: f.cpoID, Email: "block-" + uuid.NewString() + "@example.com", PasswordHash: "test-password-hash",
		FullName: "Block customer", IsVerified: true, PasswordChangedAt: now, Status: constants.CustomerStatusActive, CreatedAt: now, UpdatedAt: now}
	if err := f.db.Create(&customer).Error; err != nil {
		f.t.Fatalf("create customer: %v", err)
	}
	wallet := models.Wallet{ID: uuid.New(), CPOID: f.cpoID, CustomerID: customer.ID, Currency: "INR", CreatedAt: now, UpdatedAt: now}
	if err := f.db.Create(&wallet).Error; err != nil {
		f.t.Fatalf("create wallet: %v", err)
	}
	return customer.ID, wallet.ID
}

// openBooking gives the customer an open van booking (no hold).
func (f *fixture) openBooking(staff auth.Principal, customerID, walletID uuid.UUID) uuid.UUID {
	f.t.Helper()
	now := time.Now().UTC()
	gstID, zoneID, bookingID := uuid.New(), uuid.New(), uuid.New()
	for _, step := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO gsts (id, cpo_id, name, state, sgst_rate, cgst_rate, igst_rate, is_active) VALUES (?, ?, ?, ?, 9, 9, 0, true)`,
			[]any{gstID, f.cpoID, "Block GST " + gstID.String()[:8], constants.WestBengal}},
		{`INSERT INTO cow_zones (id, cpo_id, name, center_latitude, center_longitude, radius_meters, state, gst_id, status, version, created_by_user_id, updated_by_user_id, created_at, updated_at)
			VALUES (?, ?, ?, 22.58, 88.41, 5000, ?, ?, 'ACTIVE', 1, ?, ?, ?, ?)`,
			[]any{zoneID, f.cpoID, "Block zone " + zoneID.String()[:8], constants.WestBengal, gstID, staff.UserID, staff.UserID, now, now}},
		{`INSERT INTO cow_roaming_bookings (id, cpo_id, customer_id, wallet_id, zone_id, kind, status, status_changed_at,
			vehicle_snapshot, address_snapshot, service_latitude, service_longitude, version, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, 'NOW', 'PICKING', ?, '{}', '{}', 22.58, 88.41, 1, ?, ?)`,
			[]any{bookingID, f.cpoID, customerID, walletID, zoneID, now, now, now}},
	} {
		if err := f.db.Exec(step.sql, step.args...).Error; err != nil {
			f.t.Fatalf("open booking: %v", err)
		}
	}
	return bookingID
}

func wantError(t *testing.T, label string, err error, status int, code string) {
	t.Helper()
	var apiErr *auth.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != status || apiErr.Code != code {
		t.Fatalf("%s: err=%v, want %d %s", label, err, status, code)
	}
}

func TestBlockAndUnblockWithPostgreSQL(t *testing.T) {
	f := newFixture(t)
	admin, operator := f.staff(constants.CPORoleAdmin), f.staff(constants.CPORoleOperator)
	customerID, walletID := f.customer()
	reason := customerblock.BlockRequest{Reason: "Chargeback abuse"}

	_, err := f.service.Block(f.ctx, operator, customerID, reason)
	wantError(t, "operator", err, http.StatusForbidden, "forbidden")
	_, err = f.service.Block(f.ctx, admin, customerID, customerblock.BlockRequest{Reason: " abc "})
	wantError(t, "short reason", err, http.StatusBadRequest, "invalid_reason")
	_, err = f.service.Block(f.ctx, admin, uuid.New(), reason)
	wantError(t, "unknown", err, http.StatusNotFound, "customer_not_found")

	// Open van booking: refused with the reason list.
	bookingID := f.openBooking(admin, customerID, walletID)
	_, err = f.service.Block(f.ctx, admin, customerID, reason)
	var refused *customerauth.LockOutRefusedError
	if !errors.As(err, &refused) || refused.Code != "customer_has_open_items" || !reflect.DeepEqual(refused.Reasons, []string{customerauth.ReasonBookingOpen}) ||
		refused.Status() != http.StatusConflict {
		t.Fatalf("open booking: err=%v", err)
	}
	if err := f.db.Exec(`UPDATE cow_roaming_bookings SET status = 'CANCELLED', closed_at = now(), close_reason = 'test' WHERE id = ?`, bookingID).Error; err != nil {
		t.Fatal(err)
	}

	view, err := f.service.Block(f.ctx, admin, customerID, reason)
	if err != nil || view.Status != "BLOCKED" || view.BlockedReason == nil || *view.BlockedReason != "Chargeback abuse" ||
		view.BlockedByUserID == nil || *view.BlockedByUserID != admin.UserID || view.BlockedAt == nil {
		t.Fatalf("block: %+v %v", view, err)
	}
	_, err = f.service.Block(f.ctx, admin, customerID, reason)
	wantError(t, "block twice", err, http.StatusConflict, "customer_already_blocked")

	// The CPO customer view shows the block.
	cpoService := cpo.NewService(f.db, nil, false, "")
	detail, err := cpoService.GetCustomer(f.ctx, admin, customerID)
	if err != nil || detail.Status != constants.CustomerStatusBlocked || detail.BlockedReason == nil || *detail.BlockedReason != "Chargeback abuse" {
		t.Fatalf("CPO view: %+v %v", detail, err)
	}
	// The status filter accepts DELETED (no rows here).
	deleted := constants.CustomerStatusDeleted
	if list, err := cpoService.ListCustomers(f.ctx, admin, cpo.CPOAdminCustomerListQuery{Status: &deleted}); err != nil || len(list.Customers) != 0 {
		t.Fatalf("DELETED filter: %+v %v", list, err)
	}

	_, err = f.service.Unblock(f.ctx, operator, customerID)
	wantError(t, "operator unblock", err, http.StatusForbidden, "forbidden")
	view, err = f.service.Unblock(f.ctx, admin, customerID)
	if err != nil || view.Status != "ACTIVE" || view.BlockedReason != nil || view.BlockedAt != nil || view.BlockedByUserID != nil {
		t.Fatalf("unblock: %+v %v", view, err)
	}
	_, err = f.service.Unblock(f.ctx, admin, customerID)
	wantError(t, "unblock active", err, http.StatusConflict, "customer_not_blocked")
	var title string
	f.db.Raw(`SELECT title FROM customer_inbox_messages WHERE customer_id = ? AND message_type = ?`, customerID, notify.CustomerAccountUnblocked).Scan(&title)
	if title != "Account active again" {
		t.Fatalf("unblock inbox title=%q", title)
	}
	var audits int64
	f.db.Model(&models.AuditLog{}).Where("entity_id = ? AND action IN ?", customerID, []string{customerauth.AuditCustomerBlocked, customerauth.AuditCustomerUnblocked}).Count(&audits)
	if audits != 2 {
		t.Fatalf("audit rows=%d, want 2", audits)
	}

	// An Owner may allow customers.block to one operator.
	var membership models.CPOMembership
	f.db.First(&membership, "cpo_id = ? AND user_id = ?", f.cpoID, operator.UserID)
	if err := f.db.Exec(`INSERT INTO cpo_membership_permission_overrides (membership_id, permission, effect, created_by) VALUES (?, 'customers.block', 'ALLOW', ?)`, membership.ID, admin.UserID).Error; err != nil {
		t.Fatalf("allow override: %v", err)
	}
	if _, err := f.service.Block(f.ctx, operator, customerID, reason); err != nil {
		t.Fatalf("operator with override: %v", err)
	}

	// A deleted customer cannot be unblocked or blocked.
	f.db.Exec(`UPDATE customers SET status = 'DELETED', deleted_at = now(), blocked_reason = NULL, blocked_at = NULL, blocked_by_user_id = NULL WHERE id = ?`, customerID)
	_, err = f.service.Unblock(f.ctx, admin, customerID)
	wantError(t, "unblock deleted", err, http.StatusConflict, "customer_deleted")
	_, err = f.service.Block(f.ctx, admin, customerID, reason)
	wantError(t, "block deleted", err, http.StatusConflict, "customer_deleted")

	// Another CPO's staff cannot reach the customer.
	g := newFixture(t)
	other := g.staff(constants.CPORoleOwner)
	_, err = g.service.Block(g.ctx, other, customerID, reason)
	wantError(t, "other CPO", err, http.StatusNotFound, "customer_not_found")
}
