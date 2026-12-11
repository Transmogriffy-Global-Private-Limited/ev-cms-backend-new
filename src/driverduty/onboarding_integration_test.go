package driverduty

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func strPtr(v string) *string       { return &v }
func intPtr(v int) *int             { return &v }
func newEmail(prefix string) string { return prefix + "-" + uuid.NewString() + "@example.com" }

func principalFor(detail StaffDriverDetail, tenant tenantFixture) driverauth.Principal {
	return driverauth.Principal{DriverID: detail.Driver.ID, CPOID: tenant.cpo.ID, CPOAppID: tenant.cpo.AppID}
}

func TestCPOCreateDriverPostgres(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tenant := f.tenant()
	admin := f.staff(tenant.cpo.ID, constants.CPORoleAdmin)

	// Active by default, no details: no profile row, no application.
	email := newEmail("created")
	active := must(f.service.CreateDriver(ctx, admin, CreateDriverRequest{Email: " " + strings.ToUpper(email), FullName: " New Driver ", Phone: strPtr("+919800000555")}))(t)
	if active.Driver.Email != email || active.Driver.FullName != "New Driver" || active.Driver.Phone == nil || *active.Driver.Phone != "+919800000555" ||
		active.Driver.AccountStatus != "ACTIVE" || active.Status != StatusActive || active.Version != 1 || active.ApplicationID != nil ||
		active.ActivatedByUserID == nil || *active.ActivatedByUserID != admin.UserID || active.Profile != nil || !active.ModeSwitchAllowed {
		t.Fatalf("created active = %+v", active)
	}
	if strings.Join(active.AllowedActions, ",") != ActionSuspend {
		t.Fatalf("active allowed actions = %v", active.AllowedActions)
	}
	// It can work straight away.
	driver := principalFor(active, tenant)
	started := must(f.service.StartOwnDuty(ctx, driver))(t)
	if started.Duty == nil {
		t.Fatalf("created driver could not start duty: %+v", started)
	}
	var audits int64
	f.database.Model(&models.AuditLog{}).Where("entity = ? AND entity_id = ? AND action = 'COW_DRIVER_CREATED' AND user_id = ?", auditRoster, active.Driver.ID, admin.UserID).Count(&audits)
	if audits != 1 {
		t.Fatalf("created audits = %d", audits)
	}

	// Duplicate email for this CPO is refused, also in another letter case.
	_, err := f.service.CreateDriver(ctx, admin, CreateDriverRequest{Email: strings.ToUpper(email), FullName: "Copy"})
	wantCode(t, err, "driver_already_registered")
	// The same email is fine at another CPO.
	other := f.tenant()
	must(f.service.CreateDriver(ctx, other.owner, CreateDriverRequest{Email: email, FullName: "Other CPO Driver"}))(t)

	// Inactive: SUSPENDED with the default reason, then reinstated by hand.
	inactive := must(f.service.CreateDriver(ctx, admin, CreateDriverRequest{Email: newEmail("inactive"), FullName: "Inactive Driver", Active: boolPtr(false)}))(t)
	if inactive.Status != StatusSuspended || inactive.SuspensionReason == nil || *inactive.SuspensionReason != defaultInactiveReason ||
		inactive.SuspendedByUserID == nil || *inactive.SuspendedByUserID != admin.UserID || strings.Join(inactive.AllowedActions, ",") != ActionReinstate {
		t.Fatalf("created inactive = %+v", inactive)
	}
	_, err = f.service.StartOwnDuty(ctx, principalFor(inactive, tenant))
	wantCode(t, err, "driver_suspended")
	reinstated := must(f.service.ReinstateDriver(ctx, admin, inactive.Driver.ID, StaffActionRequest{ExpectedVersion: version(inactive.Version)}))(t)
	if reinstated.Status != StatusActive {
		t.Fatalf("reinstated = %+v", reinstated)
	}
	must(f.service.StartOwnDuty(ctx, principalFor(inactive, tenant)))(t)

	custom := must(f.service.CreateDriver(ctx, admin, CreateDriverRequest{Email: newEmail("custom"), FullName: "Custom", Active: boolPtr(false), InactiveReason: " Licence check pending "}))(t)
	if custom.SuspensionReason == nil || *custom.SuspensionReason != "Licence check pending" {
		t.Fatalf("custom reason = %+v", custom)
	}

	// With details: a profile row is created.
	withProfile := must(f.service.CreateDriver(ctx, admin, CreateDriverRequest{Email: newEmail("profile"), FullName: "Profile Driver",
		Profile: &ProfileInput{LegalName: "Profile Driver Kumar", DateOfBirth: "1990-02-03",
			Address:                &ProfileAddressInput{Line1: "12 Park Street", City: "Kolkata", State: "West Bengal", Pincode: "700016"},
			EmergencyContact:       &ProfileContactInput{Name: "Sita", Phone: "+919800000002"},
			DrivingExperienceYears: intPtr(5)}}))(t)
	p := withProfile.Profile
	if p == nil || p.Version != 1 || *p.LegalName != "Profile Driver Kumar" || *p.DateOfBirth != "1990-02-03" || *p.Address.State != "West Bengal" ||
		p.Address.Line2 != nil || *p.EmergencyContact.Phone != "+919800000002" || *p.DrivingExperienceYears != 5 || p.UpdatedByUserID != admin.UserID {
		t.Fatalf("profile = %+v", p)
	}

	// Validation happens before anything is written.
	before := countAccounts(t, f.database, tenant.cpo.ID)
	for _, tc := range []struct {
		request CreateDriverRequest
		code    string
	}{
		{CreateDriverRequest{Email: "bad", FullName: "X"}, "invalid_email"},
		{CreateDriverRequest{Email: newEmail("x"), FullName: ""}, "invalid_full_name"},
		{CreateDriverRequest{Email: newEmail("x"), FullName: "X", Phone: strPtr("12")}, "invalid_phone"},
		{CreateDriverRequest{Email: newEmail("x"), FullName: "X", InactiveReason: "not allowed when active"}, "invalid_reason"},
		{CreateDriverRequest{Email: newEmail("x"), FullName: "X", Active: boolPtr(false), InactiveReason: "no"}, "invalid_reason"},
		{CreateDriverRequest{Email: newEmail("x"), FullName: "X", Profile: &ProfileInput{DateOfBirth: time.Now().Format(dateLayout)}}, "invalid_driver_details"},
		{CreateDriverRequest{Email: newEmail("x"), FullName: "X", Profile: &ProfileInput{DateOfBirth: "03-02-1990"}}, "invalid_driver_details"},
		{CreateDriverRequest{Email: newEmail("x"), FullName: "X", Profile: &ProfileInput{Address: &ProfileAddressInput{State: "Atlantis"}}}, "invalid_driver_details"},
		{CreateDriverRequest{Email: newEmail("x"), FullName: "X", Profile: &ProfileInput{Address: &ProfileAddressInput{Pincode: "012345"}}}, "invalid_driver_details"},
		{CreateDriverRequest{Email: newEmail("x"), FullName: "X", Profile: &ProfileInput{DrivingExperienceYears: intPtr(61)}}, "invalid_driver_details"},
	} {
		_, err := f.service.CreateDriver(ctx, admin, tc.request)
		wantCode(t, err, tc.code)
	}
	if after := countAccounts(t, f.database, tenant.cpo.ID); after != before {
		t.Fatalf("accounts %d -> %d after rejected creates", before, after)
	}

	// Permission: cow.drivers.manage is required; DENY wins over the role.
	denied := f.staff(tenant.cpo.ID, constants.CPORoleAdmin, cpopermissions.CowDriversManage)
	_, err = f.service.CreateDriver(ctx, denied, CreateDriverRequest{Email: newEmail("denied"), FullName: "Denied"})
	wantCode(t, err, "forbidden")
	// CoW grant off: refused.
	if err := f.database.Exec(`UPDATE cpo_module_entitlements SET enabled = false WHERE cpo_id = ? AND module_key = 'cow'`, tenant.cpo.ID).Error; err != nil {
		t.Fatal(err)
	}
	_, err = f.service.CreateDriver(ctx, admin, CreateDriverRequest{Email: newEmail("nocow"), FullName: "No CoW"})
	if err == nil {
		t.Fatal("create succeeded with the CoW grant disabled")
	}
	if after := countAccounts(t, f.database, tenant.cpo.ID); after != before {
		t.Fatalf("accounts %d -> %d after refused creates", before, after)
	}
}

func countAccounts(t *testing.T, database *gorm.DB, cpoID uuid.UUID) int64 {
	t.Helper()
	var count int64
	if err := database.Table("cow_driver_accounts").Where("cpo_id = ?", cpoID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	return count
}

func TestCPOUpdateDriverDetailsPostgres(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tenant := f.tenant()
	admin := f.staff(tenant.cpo.ID, constants.CPORoleAdmin)
	created := must(f.service.CreateDriver(ctx, admin, CreateDriverRequest{Email: newEmail("details"), FullName: "Details Driver", Phone: strPtr("+919800000777")}))(t)
	id := created.Driver.ID

	_, err := f.service.UpdateDriverDetails(ctx, admin, id, UpdateDriverDetailsRequest{FullName: "X"})
	wantCode(t, err, "invalid_expected_profile_version")
	_, err = f.service.UpdateDriverDetails(ctx, admin, id, UpdateDriverDetailsRequest{ExpectedProfileVersion: version(1), FullName: "X"})
	wantCode(t, err, "driver_profile_version_conflict")

	// First save creates the profile (version 1); name and phone change too.
	updated := must(f.service.UpdateDriverDetails(ctx, admin, id, UpdateDriverDetailsRequest{ExpectedProfileVersion: version(0),
		FullName: "Renamed Driver", Phone: nil, Profile: &ProfileInput{LegalName: "Legal Name", DrivingExperienceYears: intPtr(3)}}))(t)
	if updated.Driver.FullName != "Renamed Driver" || updated.Driver.Phone != nil || updated.Profile == nil || updated.Profile.Version != 1 ||
		*updated.Profile.LegalName != "Legal Name" || *updated.Profile.DrivingExperienceYears != 3 {
		t.Fatalf("first details save = %+v", updated)
	}
	// Same values: no change, no version bump, no audit.
	same := must(f.service.UpdateDriverDetails(ctx, admin, id, UpdateDriverDetailsRequest{ExpectedProfileVersion: version(1),
		FullName: "Renamed Driver", Profile: &ProfileInput{LegalName: "Legal Name", DrivingExperienceYears: intPtr(3)}}))(t)
	if same.Profile.Version != 1 {
		t.Fatalf("unchanged save bumped version: %+v", same.Profile)
	}
	var audits int64
	f.database.Model(&models.AuditLog{}).Where("entity_id = ? AND action = 'COW_DRIVER_DETAILS_UPDATED'", id).Count(&audits)
	if audits != 1 {
		t.Fatalf("details audits = %d, want 1", audits)
	}
	// PUT semantics: omitted details are cleared. Stale version refused.
	cleared := must(f.service.UpdateDriverDetails(ctx, admin, id, UpdateDriverDetailsRequest{ExpectedProfileVersion: version(1), FullName: "Renamed Driver"}))(t)
	if cleared.Profile == nil || cleared.Profile.Version != 2 || cleared.Profile.LegalName != nil || cleared.Profile.DrivingExperienceYears != nil {
		t.Fatalf("cleared = %+v", cleared.Profile)
	}
	_, err = f.service.UpdateDriverDetails(ctx, admin, id, UpdateDriverDetailsRequest{ExpectedProfileVersion: version(1), FullName: "Renamed Driver"})
	wantCode(t, err, "driver_profile_version_conflict")

	// A Driver approved through the retired application flow can get details.
	legacy := f.driver(tenant)
	f.activate(tenant, legacy)
	legacyDetail := must(f.service.UpdateDriverDetails(ctx, admin, legacy.DriverID, UpdateDriverDetailsRequest{ExpectedProfileVersion: version(0),
		FullName: "Legacy Driver", Profile: &ProfileInput{LegalName: "Legacy Legal"}}))(t)
	if legacyDetail.ApplicationID == nil || legacyDetail.Profile == nil || *legacyDetail.Profile.LegalName != "Legacy Legal" {
		t.Fatalf("legacy details = %+v", legacyDetail)
	}

	// Another CPO's staff cannot see or change the Driver; unknown Driver 404.
	other := f.tenant()
	_, err = f.service.UpdateDriverDetails(ctx, other.owner, id, UpdateDriverDetailsRequest{ExpectedProfileVersion: version(2), FullName: "Hijack"})
	wantCode(t, err, "driver_not_found")
	_, err = f.service.UpdateDriverDetails(ctx, admin, uuid.New(), UpdateDriverDetailsRequest{ExpectedProfileVersion: version(0), FullName: "Nobody"})
	wantCode(t, err, "driver_not_found")
	denied := f.staff(tenant.cpo.ID, constants.CPORoleAdmin, cpopermissions.CowDriversManage)
	_, err = f.service.UpdateDriverDetails(ctx, denied, id, UpdateDriverDetailsRequest{ExpectedProfileVersion: version(2), FullName: "Denied"})
	wantCode(t, err, "forbidden")
}

func TestCPOOnboardingMigrationGuardsPostgres(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tenant := f.tenant()
	now := time.Now().UTC()

	// A roster row without an application must name its staff creator.
	bare := f.driver(tenant)
	if err := f.database.Exec(`INSERT INTO cow_driver_workforce (cpo_id, driver_id, status, version, activated_at, created_at, updated_at)
        VALUES (?, ?, 'ACTIVE', 1, ?, ?, ?)`, tenant.cpo.ID, bare.DriverID, now, now, now).Error; err == nil {
		t.Fatal("roster row with neither application nor staff creator was accepted")
	}
	// Labelled documents keep the preset number rules and never hold a full Aadhaar.
	staffDriver := must(f.service.CreateDriver(ctx, tenant.owner, CreateDriverRequest{Email: newEmail("docs"), FullName: "Docs Driver"}))(t)
	insertDoc := func(docType any, number any, last4 any) error {
		return f.database.Exec(`INSERT INTO cow_driver_labelled_documents (id, cpo_id, driver_id, label, doc_type, document_number, aadhaar_last4,
                encryption_key_id, front_file_id, front_content_type, front_size_bytes, front_sha256, front_storage_key, uploaded_by_user_id, created_at)
            VALUES (?, ?, ?, 'Label', ?, ?, ?, 'v1', ?, 'image/png', 10, ?, 'k', ?, ?)`,
			uuid.New(), tenant.cpo.ID, staffDriver.Driver.ID, docType, number, last4, uuid.New(), strings.Repeat("a", 64), tenant.owner.UserID, now).Error
	}
	if err := insertDoc(nil, "ANY-FREE-TEXT 1", nil); err != nil {
		t.Fatalf("free-text document refused: %v", err)
	}
	if err := insertDoc("PAN", nil, nil); err != nil {
		t.Fatalf("PAN preset without number refused: %v", err)
	}
	for _, bad := range []struct{ docType, number, last4 any }{
		{"PAN", "not-a-pan", nil},
		{"AADHAAR", "123412341234", nil},
		{nil, nil, "1234"},
		{"DRIVING_LICENCE", "WB12", nil},
	} {
		if err := insertDoc(bad.docType, bad.number, bad.last4); err == nil {
			t.Fatalf("document %+v was accepted", bad)
		}
	}

	// DOWN refuses once staff-created Drivers exist.
	down, err := os.ReadFile("../../db/migrations/000098_cow_driver_cpo_onboarding.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	tx := f.database.Begin()
	downErr := tx.Exec(string(down)).Error
	tx.Rollback()
	if downErr == nil || !strings.Contains(downErr.Error(), "000098 down refused") {
		t.Fatalf("migration 98 down guard = %v", downErr)
	}
}
