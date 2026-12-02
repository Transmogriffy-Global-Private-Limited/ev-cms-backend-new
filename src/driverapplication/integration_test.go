package driverapplication

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	return &fixture{t: t, database: gormDB, service: NewService(gormDB)}
}

type tenantFixture struct {
	cpo   models.CPO
	owner auth.Principal
}

func (f *fixture) user() models.User {
	f.t.Helper()
	now := time.Now().UTC()
	user := models.User{ID: uuid.New(), Email: uuid.NewString() + "@example.com", PasswordHash: "not-used", FullName: "Application Test Staff",
		IsActive: true, IsVerified: true, PasswordChangedAt: now, CreatedAt: now, UpdatedAt: now}
	if err := f.database.Create(&user).Error; err != nil {
		f.t.Fatal(err)
	}
	return user
}

func (f *fixture) tenant(cowEnabled bool) tenantFixture {
	f.t.Helper()
	now := time.Now().UTC()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")
	cpo := models.CPO{
		ID: uuid.New(), Slug: "drvapp-" + suffix, BusinessName: "Driver Application CPO",
		CompanyType: constants.CPOCompanyTypeCompany, Status: constants.CPOStatusActive,
		GSTIN: testsupport.ValidGSTIN("19"), Address: "1 Test Road", City: "Kolkata",
		State: "West Bengal", Pincode: "700001", StatusReason: "Driver application fixture", StatusChangedAt: now,
		AppID: "cpo_dummy_" + suffix, AppIDMode: constants.CPOAppIDModeDummy, AppIDUpdatedAt: now, CreatedAt: now, UpdatedAt: now,
	}
	if err := f.database.Create(&cpo).Error; err != nil {
		f.t.Fatalf("create CPO: %v", err)
	}
	owner := f.staff(cpo.ID, constants.CPORoleOwner)
	if err := f.database.Exec(`INSERT INTO cpo_module_entitlements (cpo_id,module_key,enabled,version,reason,changed_by_user_id,changed_at)
        VALUES (?, 'cow', ?, 1, 'Driver application test', ?, ?)`, cpo.ID, cowEnabled, owner.UserID, now).Error; err != nil {
		f.t.Fatal(err)
	}
	return tenantFixture{cpo: cpo, owner: owner}
}

func (f *fixture) staff(cpoID uuid.UUID, role constants.CPORole, deny ...string) auth.Principal {
	f.t.Helper()
	now := time.Now().UTC()
	user := f.user()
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

func (f *fixture) driver(cpo models.CPO) driverauth.Principal {
	f.t.Helper()
	now := time.Now().UTC()
	id := uuid.New()
	email := "driver-" + id.String() + "@example.com"
	if err := f.database.Exec(`INSERT INTO cow_driver_accounts (id, cpo_id, email, password_hash, full_name, status, password_changed_at, created_at, updated_at)
        VALUES (?, ?, ?, 'not-used', 'Test Driver', 'ACTIVE', ?, ?, ?)`, id, cpo.ID, email, now, now, now).Error; err != nil {
		f.t.Fatal(err)
	}
	return driverauth.Principal{DriverID: id, CPOID: cpo.ID, CPOAppID: cpo.AppID}
}

func version(v int64) *int64 { return &v }

func completeRequest(expected int64) SaveRequest {
	years := 6
	return SaveRequest{
		ExpectedVersion: version(expected), LegalName: "Ravi Kumar", DateOfBirth: "1994-05-17", Phone: "+919800000001",
		Address:                &AddressInput{Line1: "12 Park Street", City: "Kolkata", State: "West Bengal", Pincode: "700016"},
		EmergencyContact:       &EmergencyContactInput{Name: "Sita Kumar", Phone: "+919800000002"},
		DrivingExperienceYears: &years,
	}
}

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

func TestDriverApplicationLifecyclePostgres(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tenant := f.tenant(true)
	driver := f.driver(tenant.cpo)
	reviewer := f.staff(tenant.cpo.ID, constants.CPORoleAdmin)

	_, err := f.service.GetOwn(ctx, driver)
	wantCode(t, err, "application_not_found")

	// Draft may be incomplete; formats are still enforced.
	_, err = f.service.SaveOwn(ctx, driver, SaveRequest{ExpectedVersion: version(0), Phone: "12ab"})
	wantCode(t, err, "invalid_application")
	_, err = f.service.SaveOwn(ctx, driver, SaveRequest{ExpectedVersion: version(0), DateOfBirth: time.Now().AddDate(-17, 0, 0).Format(dateLayout)})
	wantCode(t, err, "invalid_application")
	draft := must(f.service.SaveOwn(ctx, driver, SaveRequest{ExpectedVersion: version(0), LegalName: "Ravi Kumar"}))(t)
	if draft.Status != StatusDraft || draft.Version != 1 || draft.AttemptNo != 1 || len(draft.MissingFields) != 9 {
		t.Fatalf("draft = %+v", draft)
	}
	// A second create while one is open is a version conflict.
	_, err = f.service.SaveOwn(ctx, driver, SaveRequest{ExpectedVersion: version(0)})
	wantCode(t, err, "application_version_conflict")
	_, err = f.service.SubmitOwn(ctx, driver, VersionRequest{ExpectedVersion: version(1)})
	wantCode(t, err, "application_incomplete")

	full := must(f.service.SaveOwn(ctx, driver, completeRequest(1)))(t)
	f.seedVerifiedDocuments(tenant, full.ID)
	if full.Version != 2 || len(full.MissingFields) != 0 {
		t.Fatalf("full = %+v", full)
	}
	_, err = f.service.SubmitOwn(ctx, driver, VersionRequest{ExpectedVersion: version(1)})
	wantCode(t, err, "application_version_conflict")
	submitted := must(f.service.SubmitOwn(ctx, driver, VersionRequest{ExpectedVersion: version(2)}))(t)
	if submitted.Status != StatusSubmitted || submitted.SubmittedAt == nil || strings.Join(submitted.AllowedActions, ",") != ActionWithdraw {
		t.Fatalf("submitted = %+v", submitted)
	}
	_, err = f.service.SaveOwn(ctx, driver, completeRequest(3))
	wantCode(t, err, "application_not_editable")

	// Staff queue: summary excludes sensitive fields.
	list := must(f.service.ListApplications(ctx, reviewer, ListFilter{Statuses: []string{StatusSubmitted}}))(t)
	if len(list.Items) != 1 || list.Items[0].ID != draft.ID || list.Items[0].Driver.ID != driver.DriverID {
		t.Fatalf("list = %+v", list)
	}
	raw, _ := json.Marshal(list)
	for _, secret := range []string{"1994-05-17", "+919800000001", "Park Street", "Sita"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("queue leaks %q: %s", secret, raw)
		}
	}

	// Reviewer cannot decide before starting review.
	_, err = f.service.Approve(ctx, reviewer, draft.ID, ReasonRequest{ExpectedVersion: version(3)})
	wantCode(t, err, "invalid_application_transition")
	review := must(f.service.StartReview(ctx, reviewer, draft.ID, ReasonRequest{ExpectedVersion: version(3)}))(t)
	if review.Status != StatusUnderReview || review.ReviewerUserID == nil || *review.ReviewerUserID != reviewer.UserID {
		t.Fatalf("review = %+v", review)
	}
	// Driver cannot withdraw once review started.
	_, err = f.service.WithdrawOwn(ctx, driver, ReasonRequest{ExpectedVersion: version(4)})
	wantCode(t, err, "invalid_application_transition")
	_, err = f.service.RequestChanges(ctx, reviewer, draft.ID, ReasonRequest{ExpectedVersion: version(4)})
	wantCode(t, err, "invalid_reason")
	changes := must(f.service.RequestChanges(ctx, reviewer, draft.ID, ReasonRequest{ExpectedVersion: version(4), Reason: "Phone number does not match licence"}))(t)
	if changes.Status != StatusActionRequired || changes.DecisionReason == nil {
		t.Fatalf("changes = %+v", changes)
	}
	own := must(f.service.GetOwn(ctx, driver))(t)
	if own.DecisionReason == nil || *own.DecisionReason != "Phone number does not match licence" || own.Status != StatusActionRequired {
		t.Fatalf("own after changes = %+v", own)
	}
	fixed := completeRequest(5)
	fixed.Phone = "+919800000009"
	must(f.service.SaveOwn(ctx, driver, fixed))(t)
	resubmitted := must(f.service.SubmitOwn(ctx, driver, VersionRequest{ExpectedVersion: version(6)}))(t)
	if resubmitted.Status != StatusSubmitted || resubmitted.DecisionReason != nil || resubmitted.DecidedAt != nil {
		t.Fatalf("resubmitted = %+v", resubmitted)
	}
	must(f.service.StartReview(ctx, reviewer, draft.ID, ReasonRequest{ExpectedVersion: version(7)}))(t)
	approved := must(f.service.Approve(ctx, reviewer, draft.ID, ReasonRequest{ExpectedVersion: version(8), Reason: "All good"}))(t)
	if approved.Status != StatusApproved || approved.DecidedByUserID == nil || len(approved.AllowedActions) != 0 {
		t.Fatalf("approved = %+v", approved)
	}
	// Slice 4: approval puts the Driver on the roster as ACTIVE, once.
	var roster []struct {
		Status            string
		Version           int64
		ApplicationID     uuid.UUID
		ActivatedByUserID uuid.UUID
	}
	if err := f.database.Raw(`SELECT status, version, application_id, activated_by_user_id FROM cow_driver_workforce WHERE cpo_id = ? AND driver_id = ?`,
		tenant.cpo.ID, driver.DriverID).Scan(&roster).Error; err != nil {
		t.Fatal(err)
	}
	if len(roster) != 1 || roster[0].Status != "ACTIVE" || roster[0].Version != 1 || roster[0].ApplicationID != draft.ID || roster[0].ActivatedByUserID != reviewer.UserID {
		t.Fatalf("roster = %+v", roster)
	}
	var activations int64
	f.database.Table("audit_logs").Where("cpo_id = ? AND action = 'COW_DRIVER_ACTIVATED' AND entity_id = ?", tenant.cpo.ID, driver.DriverID).Count(&activations)
	if activations != 1 {
		t.Fatalf("activation audits = %d", activations)
	}
	_, err = f.service.SaveOwn(ctx, driver, SaveRequest{ExpectedVersion: version(0)})
	wantCode(t, err, "application_version_conflict") // APPROVED is still open: no second application.

	detail := must(f.service.GetApplication(ctx, reviewer, draft.ID))(t)
	var path []string
	for _, event := range detail.History {
		path = append(path, event.ToStatus)
	}
	if got := strings.Join(path, ">"); got != "DRAFT>SUBMITTED>UNDER_REVIEW>ACTION_REQUIRED>SUBMITTED>UNDER_REVIEW>APPROVED" {
		t.Fatalf("history = %s", got)
	}
	if detail.History[3].ActorUserID == nil || *detail.History[3].ActorUserID != reviewer.UserID || detail.Application.Phone == nil || *detail.Application.Phone != "+919800000009" {
		t.Fatalf("detail = %+v", detail)
	}
	driverHistory := must(f.service.HistoryOwn(ctx, driver))(t)
	if len(driverHistory.Events) != 7 {
		t.Fatalf("driver history = %+v", driverHistory)
	}
	historyJSON, _ := json.Marshal(driverHistory)
	if strings.Contains(string(historyJSON), reviewer.UserID.String()) {
		t.Fatalf("driver history leaks staff identity: %s", historyJSON)
	}

	// Events are append-only.
	if err := f.database.Exec(`UPDATE cow_driver_application_events SET reason = 'x' WHERE application_id = ?`, draft.ID).Error; err == nil ||
		!strings.Contains(err.Error(), "append-only") {
		t.Fatalf("event update = %v", err)
	}
	// Audit rows: driver actions carry actor_driver_id, staff actions user_id.
	var staffAudits, driverAudits int64
	f.database.Model(&models.AuditLog{}).Where("entity = ? AND entity_id = ? AND user_id = ?", auditEntity, draft.ID, reviewer.UserID).Count(&staffAudits)
	f.database.Model(&models.AuditLog{}).Where("entity = ? AND entity_id = ? AND user_id IS NULL AND details->>'actor_driver_id' = ?", auditEntity, draft.ID, driver.DriverID.String()).Count(&driverAudits)
	if staffAudits != 4 || driverAudits != 3 {
		t.Fatalf("audits staff=%d driver=%d", staffAudits, driverAudits)
	}

	// Migration DOWN refuses while applications exist.
	down, err := os.ReadFile("../../db/migrations/000085_cow_driver_applications.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	tx := f.database.Begin()
	downErr := tx.Exec(string(down)).Error
	tx.Rollback()
	if downErr == nil || !strings.Contains(downErr.Error(), "cannot roll back migration 85") {
		t.Fatalf("migration 85 down guard = %v", downErr)
	}
}

func TestDriverApplicationRejectWithdrawAndReapplyPostgres(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tenant := f.tenant(true)
	driver := f.driver(tenant.cpo)
	reviewer := f.staff(tenant.cpo.ID, constants.CPORoleOwner)

	first := must(f.service.SaveOwn(ctx, driver, completeRequest(0)))(t)
	f.seedVerifiedDocuments(tenant, first.ID)
	must(f.service.SubmitOwn(ctx, driver, VersionRequest{ExpectedVersion: version(1)}))(t)
	must(f.service.StartReview(ctx, reviewer, first.ID, ReasonRequest{ExpectedVersion: version(2)}))(t)
	_, err := f.service.Reject(ctx, reviewer, first.ID, ReasonRequest{ExpectedVersion: version(3), Reason: "  "})
	wantCode(t, err, "invalid_reason")
	rejected := must(f.service.Reject(ctx, reviewer, first.ID, ReasonRequest{ExpectedVersion: version(3), Reason: "Licence expired"}))(t)
	if rejected.Status != StatusRejected {
		t.Fatalf("rejected = %+v", rejected)
	}
	own := must(f.service.GetOwn(ctx, driver))(t)
	if strings.Join(own.AllowedActions, ",") != ActionStartNew {
		t.Fatalf("own after reject = %+v", own)
	}
	_, err = f.service.SaveOwn(ctx, driver, SaveRequest{ExpectedVersion: version(4)})
	wantCode(t, err, "application_version_conflict")
	second := must(f.service.SaveOwn(ctx, driver, SaveRequest{ExpectedVersion: version(0), LegalName: "Ravi K"}))(t)
	if second.AttemptNo != 2 || second.ID == first.ID || second.Status != StatusDraft {
		t.Fatalf("second = %+v", second)
	}
	withdrawn := must(f.service.WithdrawOwn(ctx, driver, ReasonRequest{ExpectedVersion: version(1), Reason: "Found another job"}))(t)
	if withdrawn.Status != StatusWithdrawn || withdrawn.WithdrawnAt == nil {
		t.Fatalf("withdrawn = %+v", withdrawn)
	}
	_, err = f.service.SubmitOwn(ctx, driver, VersionRequest{ExpectedVersion: version(2)})
	wantCode(t, err, "invalid_application_transition")
	third := must(f.service.SaveOwn(ctx, driver, SaveRequest{ExpectedVersion: version(0)}))(t)
	if third.AttemptNo != 3 {
		t.Fatalf("third = %+v", third)
	}
	list := must(f.service.ListApplications(ctx, reviewer, ListFilter{DriverID: &driver.DriverID}))(t)
	if len(list.Items) != 3 || list.Items[0].AttemptNo != 3 {
		t.Fatalf("driver attempts = %+v", list)
	}
}

func TestDriverApplicationAuthorizationPostgres(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tenant := f.tenant(true)
	other := f.tenant(true)
	driver := f.driver(tenant.cpo)
	app := must(f.service.SaveOwn(ctx, driver, completeRequest(0)))(t)
	f.seedVerifiedDocuments(tenant, app.ID)
	must(f.service.SubmitOwn(ctx, driver, VersionRequest{ExpectedVersion: version(1)}))(t)

	// Cross-CPO: another CPO's owner cannot see or act on it (reported as not found).
	_, err := f.service.GetApplication(ctx, other.owner, app.ID)
	wantCode(t, err, "application_not_found")
	_, err = f.service.StartReview(ctx, other.owner, app.ID, ReasonRequest{ExpectedVersion: version(2)})
	wantCode(t, err, "application_not_found")
	otherList := must(f.service.ListApplications(ctx, other.owner, ListFilter{}))(t)
	if len(otherList.Items) != 0 {
		t.Fatalf("cross-CPO list = %+v", otherList)
	}

	// VIEWER can read but not review; explicit DENY wins over the role.
	viewer := f.staff(tenant.cpo.ID, constants.CPORoleViewer)
	must(f.service.GetApplication(ctx, viewer, app.ID))(t)
	_, err = f.service.StartReview(ctx, viewer, app.ID, ReasonRequest{ExpectedVersion: version(2)})
	wantCode(t, err, "forbidden")
	denied := f.staff(tenant.cpo.ID, constants.CPORoleAdmin, cpopermissions.CowDriversRead)
	_, err = f.service.ListApplications(ctx, denied, ListFilter{})
	wantCode(t, err, "forbidden")
	// Staff from no membership at all.
	stranger := f.user()
	cpoID := tenant.cpo.ID
	_, err = f.service.ListApplications(ctx, auth.Principal{UserID: stranger.ID, Scope: constants.AuthScopeCPO, CPOID: &cpoID}, ListFilter{})
	wantCode(t, err, "forbidden")
	// A platform principal is not a CPO reviewer.
	_, err = f.service.ListApplications(ctx, auth.Principal{UserID: stranger.ID, Scope: constants.AuthScopePlatform}, ListFilter{})
	wantCode(t, err, "forbidden")

	// CoW switched off: staff and Driver are both refused; data is kept.
	if err := f.database.Exec(`UPDATE cpo_module_entitlements SET enabled = false WHERE cpo_id = ?`, tenant.cpo.ID).Error; err != nil {
		t.Fatal(err)
	}
	_, err = f.service.ListApplications(ctx, tenant.owner, ListFilter{})
	wantCode(t, err, "forbidden")
	_, err = f.service.WithdrawOwn(ctx, driver, ReasonRequest{ExpectedVersion: version(2)})
	wantCode(t, err, "cow_driver_unavailable")
	if err := f.database.Exec(`UPDATE cpo_module_entitlements SET enabled = true WHERE cpo_id = ?`, tenant.cpo.ID).Error; err != nil {
		t.Fatal(err)
	}
	// A suspended Driver account cannot change its application.
	if err := f.database.Exec(`UPDATE cow_driver_accounts SET status = 'SUSPENDED' WHERE id = ?`, driver.DriverID).Error; err != nil {
		t.Fatal(err)
	}
	_, err = f.service.WithdrawOwn(ctx, driver, ReasonRequest{ExpectedVersion: version(2)})
	wantCode(t, err, "cow_driver_unavailable")

	// Bad inputs.
	_, err = f.service.ListApplications(ctx, tenant.owner, ListFilter{Statuses: []string{"NOPE"}})
	wantCode(t, err, "invalid_status")
	_, err = f.service.ListApplications(ctx, tenant.owner, ListFilter{Cursor: "!!"})
	wantCode(t, err, "invalid_cursor")
	_, err = f.service.ListApplications(ctx, tenant.owner, ListFilter{Limit: 101})
	wantCode(t, err, "invalid_limit")
	_, err = f.service.StartReview(ctx, tenant.owner, app.ID, ReasonRequest{})
	wantCode(t, err, "invalid_expected_version")
}

func TestDriverApplicationQueuePagingAndSearchPostgres(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tenant := f.tenant(true)
	marker := strings.ReplaceAll(uuid.NewString()[:8], "-", "")
	for i := range 5 {
		driver := f.driver(tenant.cpo)
		request := completeRequest(0)
		request.LegalName = fmt.Sprintf("Queue %s %d", marker, i)
		must(f.service.SaveOwn(ctx, driver, request))(t)
	}
	seen := map[uuid.UUID]bool{}
	cursor := ""
	for page := 0; page < 5; page++ {
		result := must(f.service.ListApplications(ctx, tenant.owner, ListFilter{Limit: 2, Cursor: cursor, Query: "queue " + marker}))(t)
		for _, item := range result.Items {
			if seen[item.ID] {
				t.Fatalf("duplicate %s", item.ID)
			}
			seen[item.ID] = true
		}
		if result.NextCursor == nil {
			break
		}
		cursor = *result.NextCursor
	}
	if len(seen) != 5 {
		t.Fatalf("paged %d applications, want 5", len(seen))
	}
	// LIKE wildcards in q are literal.
	none := must(f.service.ListApplications(ctx, tenant.owner, ListFilter{Query: "%"}))(t)
	if len(none.Items) != 0 {
		t.Fatalf("wildcard query matched %d", len(none.Items))
	}
}

func TestDriverApplicationConcurrentReviewersOneWinnerPostgres(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tenant := f.tenant(true)
	driver := f.driver(tenant.cpo)
	app := must(f.service.SaveOwn(ctx, driver, completeRequest(0)))(t)
	f.seedVerifiedDocuments(tenant, app.ID)
	must(f.service.SubmitOwn(ctx, driver, VersionRequest{ExpectedVersion: version(1)}))(t)
	must(f.service.StartReview(ctx, tenant.owner, app.ID, ReasonRequest{ExpectedVersion: version(2)}))(t)
	reviewers := []auth.Principal{f.staff(tenant.cpo.ID, constants.CPORoleAdmin), f.staff(tenant.cpo.ID, constants.CPORoleAdmin),
		f.staff(tenant.cpo.ID, constants.CPORoleOwner), f.staff(tenant.cpo.ID, constants.CPORoleAdmin)}
	start := make(chan struct{})
	var group sync.WaitGroup
	results := make(chan error, len(reviewers))
	for i, reviewer := range reviewers {
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			var err error
			if i%2 == 0 {
				_, err = f.service.Approve(ctx, reviewer, app.ID, ReasonRequest{ExpectedVersion: version(3)})
			} else {
				_, err = f.service.Reject(ctx, reviewer, app.ID, ReasonRequest{ExpectedVersion: version(3), Reason: "Not suitable"})
			}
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
		wantCode(t, err, "application_version_conflict")
	}
	if wins != 1 {
		t.Fatalf("winners = %d", wins)
	}
	var events int64
	f.database.Model(&eventRow{}).Where("application_id = ?", app.ID).Count(&events)
	if events != 4 {
		t.Fatalf("events = %d", events)
	}
	var status string
	f.database.Raw(`SELECT status FROM cow_driver_applications WHERE id = ?`, app.ID).Scan(&status)
	var rosterRows int64
	f.database.Table("cow_driver_workforce").Where("cpo_id = ?", tenant.cpo.ID).Count(&rosterRows)
	if (status == StatusApproved) != (rosterRows == 1) || rosterRows > 1 {
		t.Fatalf("status %s with %d roster rows", status, rosterRows)
	}
}

func TestDriverApplicationConcurrentCreateOneDraftPostgres(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tenant := f.tenant(true)
	driver := f.driver(tenant.cpo)
	start := make(chan struct{})
	var group sync.WaitGroup
	results := make(chan error, 4)
	for range 4 {
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			_, err := f.service.SaveOwn(ctx, driver, SaveRequest{ExpectedVersion: version(0)})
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
		wantCode(t, err, "application_version_conflict")
	}
	var count int64
	f.database.Model(&applicationRow{}).Where("driver_id = ?", driver.DriverID).Count(&count)
	if wins != 1 || count != 1 {
		t.Fatalf("wins=%d rows=%d", wins, count)
	}
}

// TestDriverApplicationHTTPPostgres drives the real Driver routes with a real
// Driver access token: header binding, decoding and the error envelope.
func TestDriverApplicationHTTPPostgres(t *testing.T) {
	f := newFixture(t)
	gin.SetMode(gin.TestMode)
	tenant := f.tenant(true)
	driver := f.driver(tenant.cpo)
	box, err := security.NewSecretBox("drvapp-test", []byte(strings.Repeat("m", 32)))
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := security.NewTokenManager("drvapp-test", "drvapp-test"+driverauth.AudienceSuffix, 15*time.Minute, []byte(strings.Repeat("s", 32)), []byte(strings.Repeat("e", 32)))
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
	driverauth.RegisterRoutes(group, authService)
	RegisterDriverRoutes(group, authService, f.service)

	call := func(method, path, appID, body string) (int, map[string]any) {
		var reader *bytes.Reader
		if body == "" {
			reader = bytes.NewReader(nil)
		} else {
			reader = bytes.NewReader([]byte(body))
		}
		request := httptest.NewRequest(method, path, reader)
		request.Header.Set("Authorization", "Bearer "+token)
		if appID != "" {
			request.Header.Set(driverauth.CPOAppIDHeader, appID)
		}
		request.Header.Set("Content-Type", "application/json")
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
	if code, body := call("GET", "/api/v1/driver/application", app, ""); code != 404 || errorCode(body) != "application_not_found" {
		t.Fatalf("GET empty = %d %v", code, body)
	}
	if code, body := call("GET", "/api/v1/driver/application", "", ""); code != 400 || errorCode(body) != "missing_cpo_app_id" {
		t.Fatalf("GET no app = %d %v", code, body)
	}
	if code, body := call("PUT", "/api/v1/driver/application", app, `{"expected_version":0,"surprise":1}`); code != 400 || errorCode(body) != "invalid_request" {
		t.Fatalf("PUT unknown field = %d %v", code, body)
	}
	full := `{"expected_version":0,"legal_name":"Ravi Kumar","date_of_birth":"1994-05-17","phone":"+919800000001",
        "address":{"line1":"12 Park Street","city":"Kolkata","state":"West Bengal","pincode":"700016"},
        "emergency_contact":{"name":"Sita Kumar","phone":"+919800000002"},"driving_experience_years":6}`
	code, body := call("PUT", "/api/v1/driver/application", app, full)
	if code != 200 || body["status"] != StatusDraft || body["date_of_birth"] != "1994-05-17" {
		t.Fatalf("PUT = %d %v", code, body)
	}
	if code, body := call("POST", "/api/v1/driver/application/submit", app, `{"expected_version":1}`); code != 400 || errorCode(body) != "application_documents_incomplete" {
		t.Fatalf("submit without documents = %d %v", code, body)
	}
	f.seedVerifiedDocuments(tenant, uuid.MustParse(body["id"].(string)))
	if code, body := call("POST", "/api/v1/driver/application/submit", app, `{"expected_version":1}`); code != 200 || body["status"] != StatusSubmitted {
		t.Fatalf("submit = %d %v", code, body)
	}
	if code, body := call("POST", "/api/v1/driver/application/withdraw", app, `{"expected_version":2,"reason":"Changed my mind"}`); code != 200 || body["status"] != StatusWithdrawn {
		t.Fatalf("withdraw = %d %v", code, body)
	}
	if code, body := call("GET", "/api/v1/driver/application/history", app, ""); code != 200 || len(body["events"].([]any)) != 3 {
		t.Fatalf("history = %d %v", code, body)
	}
	if err := f.database.Exec(`UPDATE cpo_module_entitlements SET enabled = false WHERE cpo_id = ?`, tenant.cpo.ID).Error; err != nil {
		t.Fatal(err)
	}
	if code, body := call("GET", "/api/v1/driver/application", app, ""); code != 403 || errorCode(body) != "cow_driver_unavailable" {
		t.Fatalf("GET with CoW off = %d %v", code, body)
	}
}
