// Package tenantfixture builds a CPO with its people for integration tests. It is
// apart from testsupport because it needs auth, whose own tests use testsupport.
package tenantfixture

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// OpenDatabase opens TEST_DATABASE_URL with every migration applied, and skips
// the test when it is not set.
func OpenDatabase(t *testing.T) *gorm.DB {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	gormDB, sqlDB, err := db.Open(context.Background(), url)
	Must(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	Must(t, db.ApplyMigrations(context.Background(), sqlDB))
	return gormDB
}

func Must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Tenant is one active CPO.
type Tenant struct {
	CPOID    uuid.UUID
	database *gorm.DB
}

func New(t *testing.T, database *gorm.DB) Tenant {
	t.Helper()
	now := time.Now().UTC()
	tenant := Tenant{CPOID: uuid.New(), database: database}
	Must(t, database.Create(&models.CPO{ID: tenant.CPOID, Slug: "tenant-" + uuid.NewString()[:8], BusinessName: "Test CPO", CompanyType: constants.CPOCompanyTypeCompany,
		GSTIN: testsupport.ValidGSTIN("19"), Address: "1 Test Road", City: "Kolkata", State: "West Bengal", Pincode: "700001",
		Status: constants.CPOStatusActive, StatusReason: "Integration test", StatusChangedAt: now, AppID: "cpo_dummy_" + uuid.NewString(),
		AppIDMode: constants.CPOAppIDModeDummy, AppIDUpdatedAt: now, CreatedAt: now, UpdatedAt: now}).Error)
	return tenant
}

// Customer adds an active customer.
func (tenant Tenant) Customer(t *testing.T) uuid.UUID {
	t.Helper()
	now, id := time.Now().UTC(), uuid.New()
	Must(t, tenant.database.Create(&models.Customer{ID: id, CPOID: tenant.CPOID, Email: id.String() + "@example.invalid", PasswordHash: "test-only",
		FullName: "Test customer", IsVerified: true, PasswordChangedAt: now, Status: constants.CustomerStatusActive, CreatedAt: now, UpdatedAt: now}).Error)
	return id
}

// Driver adds an active CoW Driver.
func (tenant Tenant) Driver(t *testing.T) uuid.UUID {
	t.Helper()
	now, id := time.Now().UTC(), uuid.New()
	Must(t, tenant.database.Exec(`INSERT INTO cow_driver_accounts (id, cpo_id, email, password_hash, full_name, status, password_changed_at, created_at, updated_at)
        VALUES (?, ?, ?, 'test-only', 'Test Driver', 'ACTIVE', ?, ?, ?)`, id, tenant.CPOID, id.String()+"@example.invalid", now, now, now).Error)
	return id
}

// Staff adds an active staff member with a role.
func (tenant Tenant) Staff(t *testing.T, role constants.CPORole) auth.Principal {
	t.Helper()
	now, id, cpoID := time.Now().UTC(), uuid.New(), tenant.CPOID
	Must(t, tenant.database.Create(&models.User{ID: id, Email: id.String() + "@example.invalid", PasswordHash: "test-only", FullName: "Test staff",
		IsActive: true, IsVerified: true, PasswordChangedAt: now, CreatedAt: now, UpdatedAt: now}).Error)
	Must(t, tenant.database.Create(&models.CPOMembership{ID: uuid.New(), CPOID: cpoID, UserID: id, Role: role, Status: constants.MembershipStatusActive,
		CreatedAt: now, UpdatedAt: now}).Error)
	return auth.Principal{UserID: id, Scope: constants.AuthScopeCPO, CPOID: &cpoID, Role: &role}
}
