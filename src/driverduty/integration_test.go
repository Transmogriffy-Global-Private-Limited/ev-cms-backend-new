package driverduty

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type fixture struct {
	t        *testing.T
	database *gorm.DB
	service  *Service
	clock    time.Time
	mu       sync.Mutex
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	gormDB, sqlDB, err := db.Open(ctx, url)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.ApplyMigrations(ctx, sqlDB); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	f := &fixture{t: t, database: gormDB, service: NewService(gormDB).WithNotifier(notify.New(operationalrealtime.New(gormDB, config.Platform{EventRetention: time.Hour}))), clock: time.Now().UTC().Truncate(time.Microsecond)}
	f.service.now = func() time.Time {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.clock
	}
	return f
}

func (f *fixture) advance(d time.Duration) {
	f.mu.Lock()
	f.clock = f.clock.Add(d)
	f.mu.Unlock()
}

func (f *fixture) now() time.Time { return f.service.now() }

type tenantFixture struct {
	cpo   models.CPO
	owner auth.Principal
}

func (f *fixture) tenant() tenantFixture {
	f.t.Helper()
	now := time.Now().UTC()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")
	cpo := models.CPO{
		ID: uuid.New(), Slug: "drvduty-" + suffix, BusinessName: "Driver Duty CPO",
		CompanyType: constants.CPOCompanyTypeCompany, Status: constants.CPOStatusActive,
		GSTIN: testsupport.ValidGSTIN("19"), Address: "1 Test Road", City: "Kolkata",
		State: "West Bengal", Pincode: "700001", StatusReason: "Driver duty fixture", StatusChangedAt: now,
		AppID: "cpo_dummy_" + suffix, AppIDMode: constants.CPOAppIDModeDummy, AppIDUpdatedAt: now, CreatedAt: now, UpdatedAt: now,
	}
	if err := f.database.Create(&cpo).Error; err != nil {
		f.t.Fatalf("create CPO: %v", err)
	}
	owner := f.staff(cpo.ID, constants.CPORoleOwner)
	if err := f.database.Exec(`INSERT INTO cpo_module_entitlements (cpo_id,module_key,enabled,version,reason,changed_by_user_id,changed_at)
        VALUES (?, 'cow', true, 1, 'Driver duty test', ?, ?)`, cpo.ID, owner.UserID, now).Error; err != nil {
		f.t.Fatal(err)
	}
	return tenantFixture{cpo: cpo, owner: owner}
}

func (f *fixture) staff(cpoID uuid.UUID, role constants.CPORole, deny ...string) auth.Principal {
	f.t.Helper()
	now := time.Now().UTC()
	user := models.User{ID: uuid.New(), Email: uuid.NewString() + "@example.com", PasswordHash: "not-used", FullName: "Duty Test Staff",
		IsActive: true, IsVerified: true, PasswordChangedAt: now, CreatedAt: now, UpdatedAt: now}
	if err := f.database.Create(&user).Error; err != nil {
		f.t.Fatal(err)
	}
	membership := models.CPOMembership{ID: uuid.New(), CPOID: cpoID, UserID: user.ID, Role: role,
		Status: constants.MembershipStatusActive, CreatedAt: now, UpdatedAt: now}
	if err := f.database.Create(&membership).Error; err != nil {
		f.t.Fatal(err)
	}
	for _, permission := range deny {
		if err := f.database.Create(&models.CPOMembershipPermissionOverride{ID: uuid.New(), MembershipID: membership.ID, Permission: permission,
			Effect: "DENY", CreatedBy: user.ID, CreatedAt: now, UpdatedAt: now}).Error; err != nil {
			f.t.Fatal(err)
		}
	}
	cpo := cpoID
	r := role
	return auth.Principal{UserID: user.ID, Scope: constants.AuthScopeCPO, CPOID: &cpo, Role: &r}
}

func (f *fixture) driver(tenant tenantFixture) driverauth.Principal {
	f.t.Helper()
	now := time.Now().UTC()
	id := uuid.New()
	email := "duty-" + id.String() + "@example.com"
	if err := f.database.Exec(`INSERT INTO cow_driver_accounts (id, cpo_id, email, password_hash, full_name, status, password_changed_at, created_at, updated_at)
        VALUES (?, ?, ?, 'not-used', 'Duty Driver', 'ACTIVE', ?, ?, ?)`, id, tenant.cpo.ID, email, now, now, now).Error; err != nil {
		f.t.Fatal(err)
	}
	return driverauth.Principal{DriverID: id, CPOID: tenant.cpo.ID, CPOAppID: tenant.cpo.AppID}
}

// approvedApplication inserts an APPROVED application row for the Driver.
func (f *fixture) approvedApplication(tenant tenantFixture, driver driverauth.Principal) uuid.UUID {
	f.t.Helper()
	now := time.Now().UTC()
	id := uuid.New()
	if err := f.database.Exec(`INSERT INTO cow_driver_applications (id, cpo_id, driver_id, attempt_no, status, version, legal_name,
            date_of_birth, phone, address_line1, city, state, pincode, emergency_contact_name, emergency_contact_phone,
            driving_experience_years, submitted_at, review_started_at, reviewer_user_id, decided_at, decided_by_user_id, created_at, updated_at)
        VALUES (?, ?, ?, 1, 'APPROVED', 4, 'Ravi Kumar', '1994-05-17', '+919800000001', '12 Park Street', 'Kolkata', 'West Bengal',
            '700016', 'Sita Kumar', '+919800000002', 6, ?, ?, ?, ?, ?, ?, ?)`,
		id, tenant.cpo.ID, driver.DriverID, now, now, tenant.owner.UserID, now, tenant.owner.UserID, now, now).Error; err != nil {
		f.t.Fatalf("approved application: %v", err)
	}
	return id
}

// activate puts the Driver on the roster as ACTIVE the way the retired
// application approval did (a legacy row with an application), so every
// test keeps covering Drivers approved before CPO-managed onboarding.
func (f *fixture) activate(tenant tenantFixture, driver driverauth.Principal) uuid.UUID {
	f.t.Helper()
	applicationID := f.approvedApplication(tenant, driver)
	f.insertLegacyRoster(tenant, driver, applicationID)
	return applicationID
}

func (f *fixture) insertLegacyRoster(tenant tenantFixture, driver driverauth.Principal, applicationID uuid.UUID) {
	f.t.Helper()
	now := f.now()
	if err := f.database.Exec(`INSERT INTO cow_driver_workforce (cpo_id, driver_id, application_id, status, version,
            activated_at, activated_by_user_id, created_at, updated_at)
        VALUES (?, ?, ?, 'ACTIVE', 1, ?, ?, ?, ?)`, tenant.cpo.ID, driver.DriverID, applicationID, now, tenant.owner.UserID, now, now).Error; err != nil {
		f.t.Fatalf("activate: %v", err)
	}
}

func (f *fixture) session(id uuid.UUID) sessionRow {
	f.t.Helper()
	var row sessionRow
	if err := f.database.Where("id = ?", id).Take(&row).Error; err != nil {
		f.t.Fatalf("load session: %v", err)
	}
	return row
}

func version(v int64) *int64 { return &v }
func minutes(v int) *int     { return &v }

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	var apiErr *auth.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != code {
		t.Fatalf("error = %v, want %s", err, code)
	}
}

func must[T any](value T, err error) func(*testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return value
	}
}

func TestDriverDutyLifecyclePostgres(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tenant := f.tenant()
	driver := f.driver(tenant)

	// Before approval: visible but cannot work.
	work := must(f.service.GetOwnWork(ctx, driver))(t)
	if work.WorkStatus != WorkStatusNotApproved || work.Version != nil || len(work.AllowedActions) != 0 || work.MaxContinuousDutyMinutes != 480 {
		t.Fatalf("work before approval = %+v", work)
	}
	_, err := f.service.StartOwnDuty(ctx, driver)
	wantCode(t, err, "driver_not_approved")
	_, err = f.service.EndOwnDuty(ctx, driver)
	wantCode(t, err, "duty_not_active")

	f.activate(tenant, driver)
	work = must(f.service.GetOwnWork(ctx, driver))(t)
	if work.WorkStatus != StatusActive || work.Version == nil || *work.Version != 1 || strings.Join(work.AllowedActions, ",") != ActionStartDuty || work.Duty != nil {
		t.Fatalf("work after approval = %+v", work)
	}

	started := must(f.service.StartOwnDuty(ctx, driver))(t)
	if started.Duty == nil || !started.Duty.AutoEndAt.Equal(f.now().Add(480*time.Minute)) || strings.Join(started.AllowedActions, ",") != ActionEndDuty || *started.Version != 2 {
		t.Fatalf("started = %+v", started)
	}
	_, err = f.service.StartOwnDuty(ctx, driver)
	wantCode(t, err, "duty_already_active")
	f.advance(30 * time.Minute)
	work = must(f.service.GetOwnWork(ctx, driver))(t)
	if work.Duty == nil || work.Duty.MinutesOnDuty != 30 {
		t.Fatalf("work on duty = %+v", work)
	}
	ended := must(f.service.EndOwnDuty(ctx, driver))(t)
	if ended.Duty != nil || strings.Join(ended.AllowedActions, ",") != ActionStartDuty {
		t.Fatalf("ended = %+v", ended)
	}
	_, err = f.service.EndOwnDuty(ctx, driver)
	wantCode(t, err, "duty_not_active")
	history := must(f.service.ListOwnDuty(ctx, driver, 0, ""))(t)
	if len(history.Items) != 1 || *history.Items[0].EndReason != EndDriver || history.Items[0].DurationMinutes != 30 || history.NextCursor != nil {
		t.Fatalf("history = %+v", history)
	}

	// Policy: default, create with version 0, CAS, range.
	policy := must(f.service.GetDutyPolicy(ctx, tenant.owner))(t)
	if !policy.IsDefault || policy.Version != 0 || policy.MaxContinuousDutyMinutes != 480 {
		t.Fatalf("default policy = %+v", policy)
	}
	_, err = f.service.UpdateDutyPolicy(ctx, tenant.owner, PolicyRequest{ExpectedVersion: version(0), MaxContinuousDutyMinutes: minutes(59)})
	wantCode(t, err, "invalid_duty_policy")
	_, err = f.service.UpdateDutyPolicy(ctx, tenant.owner, PolicyRequest{MaxContinuousDutyMinutes: minutes(120)})
	wantCode(t, err, "invalid_expected_version")
	policy = must(f.service.UpdateDutyPolicy(ctx, tenant.owner, PolicyRequest{ExpectedVersion: version(0), MaxContinuousDutyMinutes: minutes(120)}))(t)
	if policy.IsDefault || policy.Version != 1 || policy.MaxContinuousDutyMinutes != 120 {
		t.Fatalf("created policy = %+v", policy)
	}
	_, err = f.service.UpdateDutyPolicy(ctx, tenant.owner, PolicyRequest{ExpectedVersion: version(0), MaxContinuousDutyMinutes: minutes(90)})
	wantCode(t, err, "duty_policy_version_conflict")
	policy = must(f.service.UpdateDutyPolicy(ctx, tenant.owner, PolicyRequest{ExpectedVersion: version(1), MaxContinuousDutyMinutes: minutes(90)}))(t)
	if policy.Version != 2 || policy.MaxContinuousDutyMinutes != 90 {
		t.Fatalf("updated policy = %+v", policy)
	}

	// A shift keeps the deadline it started with.
	f.advance(time.Minute)
	second := must(f.service.StartOwnDuty(ctx, driver))(t)
	deadline := second.Duty.AutoEndAt
	if !deadline.Equal(f.now().Add(90 * time.Minute)) {
		t.Fatalf("second deadline = %s", deadline)
	}
	must(f.service.UpdateDutyPolicy(ctx, tenant.owner, PolicyRequest{ExpectedVersion: version(2), MaxContinuousDutyMinutes: minutes(600)}))(t)
	work = must(f.service.GetOwnWork(ctx, driver))(t)
	if work.MaxContinuousDutyMinutes != 600 || !work.Duty.AutoEndAt.Equal(deadline) {
		t.Fatalf("work after policy change = %+v", work)
	}

	// Past the deadline reads hide the shift before the worker runs.
	f.advance(100 * time.Minute)
	work = must(f.service.GetOwnWork(ctx, driver))(t)
	if work.Duty != nil || strings.Join(work.AllowedActions, ",") != ActionStartDuty {
		t.Fatalf("work past deadline = %+v", work)
	}
	history = must(f.service.ListOwnDuty(ctx, driver, 0, ""))(t)
	if *history.Items[0].EndReason != EndMaxDuration || !history.Items[0].EndedAt.Equal(deadline) || history.Items[0].DurationMinutes != 90 {
		t.Fatalf("lazy history = %+v", history.Items[0])
	}
	if row := f.session(second.Duty.ID); row.EndedAt != nil {
		t.Fatalf("worker has not run yet, row = %+v", row)
	}
	must(f.service.SweepDuty(ctx))(t)
	row := f.session(second.Duty.ID)
	if row.EndedAt == nil || !row.EndedAt.Equal(deadline) || *row.EndReason != EndMaxDuration || row.EndedByUserID != nil {
		t.Fatalf("swept row = %+v", row)
	}

	// A write past the deadline closes the old shift itself (no worker).
	third := must(f.service.StartOwnDuty(ctx, driver))(t)
	f.advance(601 * time.Minute)
	fourth := must(f.service.StartOwnDuty(ctx, driver))(t)
	if row := f.session(third.Duty.ID); row.EndedAt == nil || *row.EndReason != EndMaxDuration || !row.EndedAt.Equal(third.Duty.AutoEndAt) {
		t.Fatalf("lazily closed row = %+v", row)
	}
	if fourth.Duty.ID == third.Duty.ID {
		t.Fatal("fourth shift reused the third")
	}

	// Paging, newest first.
	page := must(f.service.ListOwnDuty(ctx, driver, 2, ""))(t)
	if len(page.Items) != 2 || page.Items[0].ID != fourth.Duty.ID || page.Items[1].ID != third.Duty.ID || page.NextCursor == nil {
		t.Fatalf("page 1 = %+v", page)
	}
	page = must(f.service.ListOwnDuty(ctx, driver, 2, *page.NextCursor))(t)
	if len(page.Items) != 2 || page.Items[0].ID != second.Duty.ID || page.NextCursor != nil {
		t.Fatalf("page 2 = %+v", page)
	}
	_, err = f.service.ListOwnDuty(ctx, driver, 101, "")
	wantCode(t, err, "invalid_limit")
	_, err = f.service.ListOwnDuty(ctx, driver, 0, "not a cursor")
	wantCode(t, err, "invalid_cursor")

	var audits int64
	f.database.Model(&models.AuditLog{}).Where("entity = ? AND entity_id = ? AND action IN ('COW_DRIVER_DUTY_STARTED','COW_DRIVER_DUTY_ENDED')", auditRoster, driver.DriverID).Count(&audits)
	if audits != 7 { // 4 starts, 3 ends (driver, sweep, lazy)
		t.Fatalf("duty audits = %d", audits)
	}
}

func TestDriverDutyStaffActionsPostgres(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tenant := f.tenant()
	admin := f.staff(tenant.cpo.ID, constants.CPORoleAdmin)
	driver := f.driver(tenant)
	idle := f.driver(tenant)
	f.activate(tenant, driver)
	f.activate(tenant, idle)
	shift := must(f.service.StartOwnDuty(ctx, driver))(t)

	roster := must(f.service.ListRoster(ctx, admin, RosterFilter{}))(t)
	if len(roster.Items) != 2 || roster.Items[0].Driver.ID != driver.DriverID ||
		roster.Items[0].Driver.Phone == nil || *roster.Items[0].Driver.Phone != "+919800000001" ||
		!roster.Items[0].OnDuty || roster.Items[1].OnDuty {
		t.Fatalf("roster = %+v", roster)
	}
	onDuty := true
	if page := must(f.service.ListRoster(ctx, admin, RosterFilter{OnDuty: &onDuty}))(t); len(page.Items) != 1 || page.Items[0].Driver.ID != driver.DriverID {
		t.Fatalf("on duty = %+v", page)
	}
	if page := must(f.service.ListRoster(ctx, admin, RosterFilter{Query: idle.DriverID.String()[:13]}))(t); len(page.Items) != 1 || page.Items[0].Driver.ID != idle.DriverID {
		t.Fatalf("search = %+v", page)
	}
	page := must(f.service.ListRoster(ctx, admin, RosterFilter{Limit: 1}))(t)
	if len(page.Items) != 1 || page.NextCursor == nil {
		t.Fatalf("paged roster = %+v", page)
	}
	if next := must(f.service.ListRoster(ctx, admin, RosterFilter{Limit: 1, Cursor: *page.NextCursor}))(t); len(next.Items) != 1 || next.Items[0].Driver.ID != idle.DriverID {
		t.Fatalf("roster page 2 = %+v", next)
	}
	_, err := f.service.ListRoster(ctx, admin, RosterFilter{Statuses: []string{"CLOSED"}})
	wantCode(t, err, "invalid_status")

	detail := must(f.service.GetRosterDriver(ctx, admin, driver.DriverID))(t)
	if detail.Version != 2 || detail.Duty == nil || detail.Duty.ID != shift.Duty.ID || strings.Join(detail.AllowedActions, ",") != "END_DUTY,SUSPEND" {
		t.Fatalf("detail = %+v", detail)
	}

	// End duty: version fence, reason required, note shown to the Driver.
	_, err = f.service.EndDriverDuty(ctx, admin, driver.DriverID, StaffActionRequest{ExpectedVersion: version(1), Reason: "Vehicle needed"})
	wantCode(t, err, "driver_version_conflict")
	_, err = f.service.EndDriverDuty(ctx, admin, driver.DriverID, StaffActionRequest{ExpectedVersion: version(2)})
	wantCode(t, err, "invalid_reason")
	f.advance(10 * time.Minute)
	detail = must(f.service.EndDriverDuty(ctx, admin, driver.DriverID, StaffActionRequest{ExpectedVersion: version(2), Reason: "Vehicle needed"}))(t)
	if detail.Duty != nil || detail.Version != 3 || *detail.RecentDuty[0].EndReason != EndStaff || *detail.RecentDuty[0].EndedByUserID != admin.UserID {
		t.Fatalf("after staff end = %+v", detail)
	}
	own := must(f.service.ListOwnDuty(ctx, driver, 0, ""))(t)
	if *own.Items[0].EndNote != "Vehicle needed" || own.Items[0].DurationMinutes != 10 {
		t.Fatalf("driver view = %+v", own.Items[0])
	}
	_, err = f.service.EndDriverDuty(ctx, admin, driver.DriverID, StaffActionRequest{ExpectedVersion: version(3), Reason: "Again"})
	wantCode(t, err, "duty_not_active")

	// Suspend ends the open shift; reinstate.
	shift = must(f.service.StartOwnDuty(ctx, driver))(t)
	_, err = f.service.SuspendDriver(ctx, admin, driver.DriverID, StaffActionRequest{ExpectedVersion: version(4), Reason: " "})
	wantCode(t, err, "invalid_reason")
	detail = must(f.service.SuspendDriver(ctx, admin, driver.DriverID, StaffActionRequest{ExpectedVersion: version(4), Reason: "Late documents"}))(t)
	if detail.Status != StatusSuspended || detail.Duty != nil || *detail.SuspensionReason != "Late documents" || strings.Join(detail.AllowedActions, ",") != ActionReinstate {
		t.Fatalf("suspended = %+v", detail)
	}
	if row := f.session(shift.Duty.ID); *row.EndReason != EndSuspended || *row.EndNote != "Late documents" {
		t.Fatalf("suspended shift = %+v", row)
	}
	work := must(f.service.GetOwnWork(ctx, driver))(t)
	if work.WorkStatus != StatusSuspended || *work.SuspensionReason != "Late documents" || len(work.AllowedActions) != 0 {
		t.Fatalf("driver suspended view = %+v", work)
	}
	_, err = f.service.StartOwnDuty(ctx, driver)
	wantCode(t, err, "driver_suspended")
	_, err = f.service.SuspendDriver(ctx, admin, driver.DriverID, StaffActionRequest{ExpectedVersion: version(detail.Version), Reason: "Twice"})
	wantCode(t, err, "invalid_driver_transition")
	_, err = f.service.ReinstateDriver(ctx, admin, idle.DriverID, StaffActionRequest{ExpectedVersion: version(1)})
	wantCode(t, err, "invalid_driver_transition")
	detail = must(f.service.ReinstateDriver(ctx, admin, driver.DriverID, StaffActionRequest{ExpectedVersion: version(detail.Version)}))(t)
	if detail.Status != StatusActive || detail.SuspensionReason != nil || detail.SuspendedAt != nil {
		t.Fatalf("reinstated = %+v", detail)
	}
	must(f.service.StartOwnDuty(ctx, driver))(t)

	var actions []string
	f.database.Model(&models.AuditLog{}).Where("entity = ? AND entity_id = ? AND user_id = ?", auditRoster, driver.DriverID, admin.UserID).
		Order("action").Pluck("action", &actions)
	if got := strings.Join(actions, ","); got != "COW_DRIVER_DUTY_ENDED,COW_DRIVER_REINSTATED,COW_DRIVER_SUSPENDED" {
		t.Fatalf("staff audits = %s", got)
	}
}

func TestDriverDutyAuthorizationPostgres(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tenant := f.tenant()
	other := f.tenant()
	driver := f.driver(tenant)
	f.activate(tenant, driver)
	must(f.service.StartOwnDuty(ctx, driver))(t)

	viewer := f.staff(tenant.cpo.ID, constants.CPORoleViewer)
	must(f.service.ListRoster(ctx, viewer, RosterFilter{}))(t)
	must(f.service.GetRosterDriver(ctx, viewer, driver.DriverID))(t)
	must(f.service.ListDriverDuty(ctx, viewer, driver.DriverID, 0, ""))(t)
	_, err := f.service.EndDriverDuty(ctx, viewer, driver.DriverID, StaffActionRequest{ExpectedVersion: version(2), Reason: "Viewer try"})
	wantCode(t, err, "forbidden")
	_, err = f.service.SuspendDriver(ctx, viewer, driver.DriverID, StaffActionRequest{ExpectedVersion: version(2), Reason: "Viewer try"})
	wantCode(t, err, "forbidden")
	_, err = f.service.UpdateDutyPolicy(ctx, viewer, PolicyRequest{ExpectedVersion: version(0), MaxContinuousDutyMinutes: minutes(120)})
	wantCode(t, err, "forbidden")

	denied := f.staff(tenant.cpo.ID, constants.CPORoleAdmin, cpopermissions.CowDriversSuspend, cpopermissions.CowDriversRead)
	_, err = f.service.SuspendDriver(ctx, denied, driver.DriverID, StaffActionRequest{ExpectedVersion: version(2), Reason: "Denied try"})
	wantCode(t, err, "forbidden")
	_, err = f.service.ListRoster(ctx, denied, RosterFilter{})
	wantCode(t, err, "forbidden")

	// Another CPO's staff cannot see or touch this Driver.
	_, err = f.service.GetRosterDriver(ctx, other.owner, driver.DriverID)
	wantCode(t, err, "driver_not_found")
	_, err = f.service.ListDriverDuty(ctx, other.owner, driver.DriverID, 0, "")
	wantCode(t, err, "driver_not_found")
	_, err = f.service.EndDriverDuty(ctx, other.owner, driver.DriverID, StaffActionRequest{ExpectedVersion: version(2), Reason: "Cross CPO"})
	wantCode(t, err, "driver_not_found")
	if page := must(f.service.ListRoster(ctx, other.owner, RosterFilter{}))(t); len(page.Items) != 0 {
		t.Fatalf("other CPO roster = %+v", page)
	}
	if detail := must(f.service.GetRosterDriver(ctx, tenant.owner, driver.DriverID))(t); detail.Version != 2 || detail.Duty == nil {
		t.Fatalf("cross-CPO attempts changed the driver: %+v", detail)
	}

	// A Driver principal of another CPO resolves nothing here.
	stranger := driverauth.Principal{DriverID: driver.DriverID, CPOID: other.cpo.ID, CPOAppID: other.cpo.AppID}
	if work := must(f.service.GetOwnWork(ctx, stranger))(t); work.WorkStatus != WorkStatusNotApproved {
		t.Fatalf("stranger work = %+v", work)
	}
	_, err = f.service.EndOwnDuty(ctx, stranger)
	wantCode(t, err, "cow_driver_unavailable")
	_, err = f.service.GetOwnWork(ctx, driverauth.Principal{})
	wantCode(t, err, "forbidden")
}

func TestDriverDutyWorkerEndsUnavailableShiftsPostgres(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tenant := f.tenant()
	held := f.driver(tenant)
	f.activate(tenant, held)
	heldShift := must(f.service.StartOwnDuty(ctx, held))(t)

	if err := f.database.Exec(`UPDATE cow_driver_accounts SET status = 'SUSPENDED' WHERE id = ?`, held.DriverID).Error; err != nil {
		t.Fatal(err)
	}
	must(f.service.SweepDuty(ctx))(t)
	if row := f.session(heldShift.Duty.ID); row.EndedAt == nil || *row.EndReason != EndAccountInactive {
		t.Fatalf("held shift = %+v", row)
	}

	cowOff := f.tenant()
	driver := f.driver(cowOff)
	f.activate(cowOff, driver)
	shift := must(f.service.StartOwnDuty(ctx, driver))(t)
	if err := f.database.Exec(`UPDATE cpo_module_entitlements SET enabled = false WHERE cpo_id = ? AND module_key = 'cow'`, cowOff.cpo.ID).Error; err != nil {
		t.Fatal(err)
	}
	_, err := f.service.EndOwnDuty(ctx, driver)
	wantCode(t, err, "cow_driver_unavailable")
	_, err = f.service.ListRoster(ctx, cowOff.owner, RosterFilter{})
	wantCode(t, err, "forbidden")
	must(f.service.SweepDuty(ctx))(t)
	if row := f.session(shift.Duty.ID); row.EndedAt == nil || *row.EndReason != EndCowUnavailable {
		t.Fatalf("CoW-off shift = %+v", row)
	}
	var systemAudits int64
	f.database.Model(&models.AuditLog{}).Where("entity = ? AND entity_id IN ? AND user_id IS NULL AND action = 'COW_DRIVER_DUTY_ENDED' AND details->>'actor' = 'SYSTEM'",
		auditRoster, []uuid.UUID{held.DriverID, driver.DriverID}).Count(&systemAudits)
	if systemAudits != 2 {
		t.Fatalf("system audits = %d", systemAudits)
	}

	// The run loop heartbeats and stops with its context.
	runCtx, cancel := context.WithCancel(ctx)
	observer := &heartbeats{}
	done := make(chan struct{})
	go func() { f.service.RunDutyLimits(runCtx, 10*time.Millisecond, observer, "test-instance"); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for observer.count() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if observer.count() < 2 {
		t.Fatalf("heartbeats = %d", observer.count())
	}
}

type heartbeats struct {
	mu sync.Mutex
	n  int
}

func (h *heartbeats) Heartbeat(_ context.Context, name, instance string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if name == WorkerName && instance == "test-instance" {
		h.n++
	}
	return nil
}

func (h *heartbeats) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.n
}

func TestDriverDutyConcurrentStartOneWinnerPostgres(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tenant := f.tenant()
	driver := f.driver(tenant)
	f.activate(tenant, driver)
	start := make(chan struct{})
	var group sync.WaitGroup
	results := make(chan error, 6)
	for range 6 {
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			_, err := f.service.StartOwnDuty(ctx, driver)
			results <- err
		}()
	}
	close(start)
	group.Wait()
	close(results)
	wins := 0
	for err := range results {
		if err == nil {
			wins++
			continue
		}
		wantCode(t, err, "duty_already_active")
	}
	var open int64
	f.database.Model(&sessionRow{}).Where("driver_id = ? AND ended_at IS NULL", driver.DriverID).Count(&open)
	if wins != 1 || open != 1 {
		t.Fatalf("wins=%d open=%d", wins, open)
	}
}

func TestDriverDutyMigrationBackfillAndDownGuardPostgres(t *testing.T) {
	f := newFixture(t)
	tenant := f.tenant()
	driver := f.driver(tenant)
	applicationID := f.approvedApplication(tenant, driver)

	up, err := os.ReadFile("../../db/migrations/000087_cow_driver_duty.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	text := string(up)
	from := strings.Index(text, "SELECT DISTINCT ON")
	if from < 0 {
		t.Fatal("backfill SELECT not found")
	}
	selectSQL := strings.TrimSuffix(strings.TrimSpace(text[from:strings.Index(text[from:], ";")+from]), ";")
	var rows []struct {
		CPOID         uuid.UUID `gorm:"column:cpo_id"`
		DriverID      uuid.UUID `gorm:"column:driver_id"`
		ApplicationID uuid.UUID `gorm:"column:id"`
	}
	if err := f.database.Raw(`SELECT b.cpo_id, b.driver_id, b.id FROM (`+selectSQL+`) b WHERE b.driver_id = ?`, driver.DriverID).Scan(&rows).Error; err != nil {
		t.Fatalf("backfill select: %v", err)
	}
	if len(rows) != 1 || rows[0].ApplicationID != applicationID || rows[0].CPOID != tenant.cpo.ID {
		t.Fatalf("backfill rows = %+v", rows)
	}

	// DOWN refuses once a shift exists.
	f.insertLegacyRoster(tenant, driver, applicationID)
	must(f.service.StartOwnDuty(context.Background(), driver))(t)
	down, err := os.ReadFile("../../db/migrations/000087_cow_driver_duty.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	tx := f.database.Begin()
	downErr := tx.Exec(string(down)).Error
	tx.Rollback()
	if downErr == nil || !strings.Contains(downErr.Error(), "cannot roll back migration 87") {
		t.Fatalf("migration 87 down guard = %v", downErr)
	}

	// Database CHECKs hold even against a buggy writer.
	now := time.Now().UTC()
	if err := f.database.Exec(`INSERT INTO cow_driver_duty_sessions (id, cpo_id, driver_id, started_at, max_end_at, created_at, updated_at)
        VALUES (?, ?, ?, ?, ?, ?, ?)`, uuid.New(), tenant.cpo.ID, driver.DriverID, now, now.Add(25*time.Hour), now, now).Error; err == nil {
		t.Fatal("a 25 hour shift or a second open shift was accepted")
	}
	if err := f.database.Exec(`UPDATE cow_driver_workforce SET status = 'SUSPENDED' WHERE driver_id = ?`, driver.DriverID).Error; err == nil {
		t.Fatal("SUSPENDED without a reason was accepted")
	}
	if err := f.database.Exec(`INSERT INTO cow_duty_policies (cpo_id, max_continuous_duty_minutes, version, created_at, updated_at) VALUES (?, 30, 1, ?, ?)`,
		tenant.cpo.ID, now, now).Error; err == nil {
		t.Fatal("a 30 minute policy was accepted")
	}
}

func TestDriverDutyHTTPPostgres(t *testing.T) {
	f := newFixture(t)
	gin.SetMode(gin.TestMode)
	tenant := f.tenant()
	driver := f.driver(tenant)
	box, err := security.NewSecretBox("drvduty-test", []byte(strings.Repeat("m", 32)))
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := security.NewTokenManager("drvduty-test", "drvduty-test"+driverauth.AudienceSuffix, 15*time.Minute, []byte(strings.Repeat("s", 32)), []byte(strings.Repeat("e", 32)))
	if err != nil {
		t.Fatal(err)
	}
	authService, err := driverauth.NewService(f.database, config.Auth{OTPHMACKey: []byte(strings.Repeat("o", 32)), SessionTTL: time.Hour, RateLimitWindow: time.Minute, RateLimitMax: 100}, true, cmsmail.NewOutbox(box), tokens)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	sessionID := uuid.New()
	if err := f.database.Exec(`INSERT INTO cow_driver_auth_sessions (id, cpo_id, driver_id, token_version, created_at, last_seen_at, expires_at)
        VALUES (?, ?, ?, 1, ?, ?, ?)`, sessionID, tenant.cpo.ID, driver.DriverID, now, now, now.Add(time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	cpoID := tenant.cpo.ID
	token, _, err := tokens.Issue(now, driver.DriverID, sessionID, constants.AuthScopeDriver, &cpoID, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	group := router.Group("/api/v1/driver")
	RegisterDriverRoutes(group, authService, f.service)

	call := func(method, path, appID, bearer string) (int, map[string]any) {
		request := httptest.NewRequest(method, path, bytes.NewReader(nil))
		if bearer != "" {
			request.Header.Set("Authorization", "Bearer "+bearer)
		}
		if appID != "" {
			request.Header.Set(driverauth.CPOAppIDHeader, appID)
		}
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		var decoded map[string]any
		_ = json.Unmarshal(recorder.Body.Bytes(), &decoded)
		if recorder.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s missing no-store", method, path)
		}
		return recorder.Code, decoded
	}
	errorCode := func(body map[string]any) string {
		if e, ok := body["error"].(map[string]any); ok {
			code, _ := e["code"].(string)
			return code
		}
		return ""
	}
	app := tenant.cpo.AppID
	if code, _ := call("GET", "/api/v1/driver/work", app, ""); code != 401 {
		t.Fatalf("GET work without token = %d", code)
	}
	if code, body := call("GET", "/api/v1/driver/work", "", token); code != 400 || errorCode(body) != "missing_cpo_app_id" {
		t.Fatalf("GET work without app = %d %v", code, body)
	}
	if code, body := call("GET", "/api/v1/driver/work", app, token); code != 200 || body["work_status"] != WorkStatusNotApproved || body["duty"] != nil {
		t.Fatalf("GET work = %d %v", code, body)
	}
	if code, body := call("POST", "/api/v1/driver/duty/start", app, token); code != 409 || errorCode(body) != "driver_not_approved" {
		t.Fatalf("start before approval = %d %v", code, body)
	}
	f.activate(tenant, driver)
	code, body := call("POST", "/api/v1/driver/duty/start", app, token)
	duty, _ := body["duty"].(map[string]any)
	if code != 200 || duty == nil || body["work_status"] != StatusActive {
		t.Fatalf("start = %d %v", code, body)
	}
	if code, body := call("POST", "/api/v1/driver/duty/start", app, token); code != 409 || errorCode(body) != "duty_already_active" {
		t.Fatalf("second start = %d %v", code, body)
	}
	if code, body := call("POST", "/api/v1/driver/duty/end", app, token); code != 200 || body["duty"] != nil {
		t.Fatalf("end = %d %v", code, body)
	}
	if code, body := call("GET", "/api/v1/driver/duty/history?limit=x", app, token); code != 400 || errorCode(body) != "invalid_limit" {
		t.Fatalf("history bad limit = %d %v", code, body)
	}
	code, body = call("GET", "/api/v1/driver/duty/history?limit=1", app, token)
	items, _ := body["items"].([]any)
	if code != 200 || len(items) != 1 || items[0].(map[string]any)["id"] != duty["id"] || items[0].(map[string]any)["end_reason"] != EndDriver {
		t.Fatalf("history = %d %v", code, body)
	}
	if _, ok := body["next_cursor"]; !ok {
		t.Fatalf("history has no next_cursor key: %v", body)
	}
	if code, body := call("GET", "/api/v1/driver/work/summary", app, token); code != 200 || len(body["days"].([]any)) != 7 {
		t.Fatalf("summary = %d %v", code, body)
	}
	if code, body := call("GET", "/api/v1/driver/work/summary?from=2026-12-01", app, token); code != 400 || errorCode(body) != "invalid_range" {
		t.Fatalf("summary half range = %d %v", code, body)
	}
	if code, body := call("GET", "/api/v1/driver/documents", app, token); code != 200 || len(body["documents"].([]any)) != 0 {
		t.Fatalf("documents = %d %v", code, body)
	}
	if code, body := call("GET", "/api/v1/driver/documents/not-an-id/files/front", app, token); code != 404 || errorCode(body) != "document_not_found" {
		t.Fatalf("document file = %d %v", code, body)
	}
	// CoW off: the strict Driver session is refused.
	if err := f.database.Exec(`UPDATE cpo_module_entitlements SET enabled = false WHERE cpo_id = ? AND module_key = 'cow'`, tenant.cpo.ID).Error; err != nil {
		t.Fatal(err)
	}
	if code, body := call("GET", "/api/v1/driver/work", app, token); code != 403 || errorCode(body) != "cow_driver_unavailable" {
		t.Fatalf("work with CoW off = %d %v", code, body)
	}
}
