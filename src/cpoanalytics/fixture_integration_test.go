package cpoanalytics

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
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

var bg = context.Background()

// testNow is the clock of these tests: Tuesday 22 December 2026, 15:30 in
// India.
var testNow = time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

// ist is a moment in Indian time.
func ist(month, day, hour, minute int) time.Time {
	return time.Date(2026, time.Month(month), day, hour, minute, 0, 0, India)
}

// fixture is one CPO with an owner. Tests make two to prove that nothing
// leaks between CPOs.
type fixture struct {
	t       *testing.T
	db      *gorm.DB
	service *Service
	cpo     uuid.UUID
	owner   auth.Principal
	tariff  uuid.UUID
}

type testCustomer struct{ id, wallet uuid.UUID }

type testCharger struct {
	id, connector uuid.UUID
	hub           *uuid.UUID
}

func openDatabase(t *testing.T) *gorm.DB {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	gormDB, sqlDB, err := db.Open(bg, url)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.ApplyMigrations(bg, sqlDB); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	return gormDB
}

func newFixture(t *testing.T, database *gorm.DB) *fixture {
	t.Helper()
	service := NewService(database)
	service.now = func() time.Time { return testNow }
	f := &fixture{t: t, db: database, service: service, cpo: uuid.New(), tariff: uuid.New()}
	now := time.Now().UTC()
	f.must(database.Create(&models.CPO{ID: f.cpo, Slug: "analytics-" + uuid.NewString()[:8], BusinessName: "Analytics CPO", CompanyType: constants.CPOCompanyTypeCompany,
		GSTIN: testsupport.ValidGSTIN("19"), Address: "1 Test Road", City: "Kolkata", State: "West Bengal", Pincode: "700001", Status: constants.CPOStatusActive,
		StatusReason: "Integration test", StatusChangedAt: now, AppID: "cpo_dummy_" + uuid.NewString(), AppIDMode: constants.CPOAppIDModeDummy, AppIDUpdatedAt: now,
		CreatedAt: now, UpdatedAt: now}).Error)
	f.owner = f.staff(constants.CPORoleOwner)
	group := uuid.New()
	f.exec(`INSERT INTO user_groups (id, cpo_id, name) VALUES (?, ?, 'Test group')`, group, f.cpo)
	f.exec(`INSERT INTO tariffs (id, cpo_id, price_per_unit, assigned_to, user_group_id) VALUES (?, ?, 10, 'usergroup', ?)`, f.tariff, f.cpo, group)
	return f
}

func (f *fixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatalf("fixture: %v", err)
	}
}

func (f *fixture) exec(sql string, arguments ...any) {
	f.t.Helper()
	if err := f.db.Exec(sql, arguments...).Error; err != nil {
		f.t.Fatalf("%s: %v", sql, err)
	}
}

func (f *fixture) staff(role constants.CPORole) auth.Principal {
	f.t.Helper()
	now := time.Now().UTC()
	user := models.User{ID: uuid.New(), Email: uuid.NewString() + "@example.com", PasswordHash: "not-used", FullName: "Staff",
		IsActive: true, IsVerified: true, PasswordChangedAt: now, CreatedAt: now, UpdatedAt: now}
	f.must(f.db.Create(&user).Error)
	f.must(f.db.Create(&models.CPOMembership{ID: uuid.New(), CPOID: f.cpo, UserID: user.ID, Role: role,
		Status: constants.MembershipStatusActive, CreatedAt: now, UpdatedAt: now}).Error)
	cpoID := f.cpo
	return auth.Principal{UserID: user.ID, Scope: constants.AuthScopeCPO, CPOID: &cpoID, Role: &role}
}

func (f *fixture) deny(principal auth.Principal, permission string) {
	f.t.Helper()
	f.exec(`INSERT INTO cpo_membership_permission_overrides (membership_id, permission, effect, created_by)
        SELECT id, ?, 'DENY', user_id FROM cpo_memberships WHERE cpo_id = ? AND user_id = ?`, permission, f.cpo, principal.UserID)
}

func (f *fixture) customer(name, balance string, joined time.Time) testCustomer {
	f.t.Helper()
	c := testCustomer{id: uuid.New(), wallet: uuid.New()}
	f.must(f.db.Create(&models.Customer{ID: c.id, CPOID: f.cpo, Email: "c-" + uuid.NewString() + "@example.com", PasswordHash: "x", FullName: name,
		IsVerified: true, PasswordChangedAt: joined, Status: constants.CustomerStatusActive, CreatedAt: joined, UpdatedAt: joined}).Error)
	f.must(f.db.Create(&models.Wallet{ID: c.wallet, CPOID: f.cpo, CustomerID: c.id, Balance: decimal.RequireFromString(balance), Currency: "INR",
		CreatedAt: joined, UpdatedAt: joined}).Error)
	return c
}

func (f *fixture) hub(name string) *uuid.UUID {
	f.t.Helper()
	id := uuid.New()
	f.exec(`INSERT INTO hubs (id, cpo_id, name, address, latitude, longitude, state) VALUES (?, ?, ?, '1 Test Road', 22.5, 88.3, 'West Bengal')`, id, f.cpo, name)
	return &id
}

// charger makes a charger with one connector; mode FIXED or MOBILE.
func (f *fixture) charger(name string, hub *uuid.UUID, mode string) testCharger {
	f.t.Helper()
	c := testCharger{id: uuid.New(), connector: uuid.New(), hub: hub}
	status := "ACTIVE"
	if hub == nil {
		status = "INACTIVE" // the database lets only hub chargers be ACTIVE
	}
	f.exec(`INSERT INTO chargers (id, cpo_id, hub_id, charger_id, ocpp_identity, status, charger_name, deployment_mode, max_power_kw, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 60, ?)`,
		c.id, f.cpo, hub, testsupport.ChargerPublicID(), "OCPP-"+c.id.String(), status, name, mode, ist(11, 1, 0, 0))
	f.exec(`INSERT INTO connectors (id, cpo_id, charger_id, connector_number, connector_type, created_at) VALUES (?, ?, ?, 1, 'CCS2', ?)`, c.connector, f.cpo, c.id, ist(11, 1, 0, 0))
	return c
}

// start saves a tap; with failure "" it is one that began or is still open.
func (f *fixture) start(c testCustomer, charger testCharger, at time.Time, status, failure string) uuid.UUID {
	f.t.Helper()
	id := uuid.New()
	tax := `{"cgst_rate":"9","sgst_rate":"9","igst_rate":"0"}`
	f.exec(`INSERT INTO charging_start_intents (id, cpo_id, customer_id, charger_id, connector_id, wallet_id, tariff_id, status, credential_hash,
            credential_expires_at, command_expires_at, energy_limit_wh, max_duration_seconds, tariff_snapshot, tax_snapshot, created_at, updated_at)
          VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, '{}', ?::jsonb, ?, ?)`, id, f.cpo, c.id, charger.id, charger.connector, c.wallet, f.tariff, status,
		uuid.New().String()[:8]+uuid.New().String()[:8], at.Add(5*time.Minute), at.Add(6*time.Minute), tax, at, at)
	if failure != "" {
		f.exec(`INSERT INTO hal_command_records (cms_command_id, cpo_id, kind, start_intent_id, state, command_expires_at, last_error_category) VALUES (?, ?, 'START', ?, 'CLOSED_NO_CHARGE', ?, ?)`,
			uuid.New(), f.cpo, id, at.Add(6*time.Minute), failure)
	}
	return id
}

// charge saves an ended hub charge, billed at settled ("" amount: no debit).
func (f *fixture) charge(c testCustomer, charger testCharger, started, ended, settled time.Time, energy, amount string) uuid.UUID {
	f.t.Helper()
	intent := f.start(c, charger, started, "ACTUALLY_STARTED", "")
	id := uuid.New()
	f.exec(`INSERT INTO charging_sessions (id, cpo_id, start_intent_id, transaction_id, customer_id, charger_id, connector_id, start_time, end_time, meter_start_wh, meter_stop_wh,
            total_kwh, total_amount, tax_snapshot, status, settlement_status, settled_at, ocpp_stop_reason, created_at, updated_at)
        VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, (?::numeric * 1000)::bigint, ?, ?, '{"cgst_rate":"9","sgst_rate":"9","igst_rate":"0"}', 'COMPLETED', 'SETTLED', ?, 'EVDisconnected', ?, ?)`,
		id, f.cpo, intent, time.Now().UnixNano(), c.id, charger.id, charger.connector, started, ended, energy, energy, amount, settled, started, settled)
	f.exec(`UPDATE charging_start_intents SET materialized_session_id = ? WHERE id = ?`, id, intent)
	if decimal.RequireFromString(amount).IsPositive() {
		f.debit(c, id, amount, settled, "charging-settlement-"+id.String())
	}
	return id
}

func (f *fixture) debit(c testCustomer, session uuid.UUID, amount string, at time.Time, key string) {
	f.t.Helper()
	f.exec(`INSERT INTO wallet_transactions (cpo_id, wallet_id, session_id, amount, transaction_type, status, idempotency_key, created_at, updated_at)
        VALUES (?, ?, ?, ?, 'DEBIT', 'COMPLETED', ?, ?, ?)`, f.cpo, c.wallet, session, amount, key, at, at)
}

func equal(t *testing.T, what string, got, want any) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}
