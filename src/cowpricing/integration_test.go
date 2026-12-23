package cowpricing

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

var ctx = context.Background()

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
	gormDB, sqlDB, err := db.Open(ctx, url)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.ApplyMigrations(ctx, sqlDB); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	f := &fixture{t: t, database: gormDB, service: NewService(gormDB),
		clock: time.Now().UTC().Truncate(time.Microsecond)}
	f.service.now = func() time.Time {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.clock = f.clock.Add(time.Millisecond)
		return f.clock
	}
	return f
}

func (f *fixture) advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clock = f.clock.Add(d)
}

func (f *fixture) now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.clock
}

type tenant struct {
	cpo   models.CPO
	owner auth.Principal
	gst   uuid.UUID
}

func (f *fixture) tenant(cowOn bool) tenant {
	f.t.Helper()
	now := time.Now().UTC()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")
	record := models.CPO{
		ID: uuid.New(), Slug: "cowpricing-" + suffix, BusinessName: "Pricing CPO",
		CompanyType: constants.CPOCompanyTypeCompany, Status: constants.CPOStatusActive,
		GSTIN: testsupport.ValidGSTIN("19"), Address: "1 Test Road", City: "Kolkata",
		State: "West Bengal", Pincode: "700001", StatusReason: "Pricing fixture", StatusChangedAt: now,
		AppID: "cpo_dummy_" + suffix, AppIDMode: constants.CPOAppIDModeDummy, AppIDUpdatedAt: now, CreatedAt: now, UpdatedAt: now,
	}
	if err := f.database.Create(&record).Error; err != nil {
		f.t.Fatalf("create CPO: %v", err)
	}
	owner := f.staff(record.ID, constants.CPORoleOwner)
	if err := f.database.Exec(`INSERT INTO cpo_module_entitlements (cpo_id,module_key,enabled,version,reason,changed_by_user_id,changed_at)
        VALUES (?, 'cow', ?, 1, 'Pricing test', ?, ?)`, record.ID, cowOn, owner.UserID, now).Error; err != nil {
		f.t.Fatal(err)
	}
	return tenant{cpo: record, owner: owner, gst: f.gst(record.ID, "9", "9", "0")}
}

func (f *fixture) gst(cpoID uuid.UUID, sgst, cgst, igst string) uuid.UUID {
	f.t.Helper()
	id := uuid.New()
	if err := f.database.Exec(`INSERT INTO gsts (id, cpo_id, name, state, sgst_rate, cgst_rate, igst_rate, is_active) VALUES (?, ?, ?, 'West Bengal', ?, ?, ?, true)`,
		id, cpoID, "GST "+id.String()[:8], sgst, cgst, igst).Error; err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *fixture) staff(cpoID uuid.UUID, role constants.CPORole, deny ...string) auth.Principal {
	f.t.Helper()
	now := time.Now().UTC()
	user := models.User{ID: uuid.New(), Email: uuid.NewString() + "@example.com", PasswordHash: "not-used", FullName: "Pricing Test Staff",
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
	id, r := cpoID, role
	return auth.Principal{UserID: user.ID, Scope: constants.AuthScopeCPO, CPOID: &id, Role: &r}
}

// testZone is the part of a cow_zones row these tests read.
type testZone struct {
	ID      uuid.UUID
	Version int64
}

// zone inserts an ACTIVE 5 km Zone straight into cow_zones. It does not use
// the cowfleet service, because cowfleet imports this package (Unit
// assignment checks Zone readiness) and a test import back would be a cycle.
func (f *fixture) zone(tn tenant, name string, gst uuid.UUID) testZone {
	f.t.Helper()
	id, now := uuid.New(), time.Now().UTC()
	lat := 22.5 + float64(id.ID()%100000)/1e7
	if err := f.database.Exec(`INSERT INTO cow_zones (id, cpo_id, name, center_latitude, center_longitude, radius_meters, state, gst_id, status, version,
            created_by_user_id, updated_by_user_id, created_at, updated_at)
        VALUES (?, ?, ?, ?, 88.4, 5000, 'West Bengal', ?, 'ACTIVE', 1, ?, ?, ?, ?)`,
		id, tn.cpo.ID, name, lat, gst, tn.owner.UserID, tn.owner.UserID, now, now).Error; err != nil {
		f.t.Fatalf("create zone: %v", err)
	}
	return testZone{ID: id, Version: 1}
}

// closeZone sets a Zone INACTIVE, as cowfleet SetZoneStatus would.
func (f *fixture) closeZone(zoneID uuid.UUID, reason string) {
	f.t.Helper()
	if err := f.database.Exec(`UPDATE cow_zones SET status = 'INACTIVE', status_reason = ?, version = version + 1, updated_at = ? WHERE id = ?`,
		reason, time.Now().UTC(), zoneID).Error; err != nil {
		f.t.Fatalf("close zone: %v", err)
	}
}

func (f *fixture) userGroup(cpoID uuid.UUID, active bool) uuid.UUID {
	f.t.Helper()
	id := uuid.New()
	if err := f.database.Exec(`INSERT INTO user_groups (id, cpo_id, name, is_active) VALUES (?, ?, ?, ?)`, id, cpoID, "Group "+id.String()[:8], active).Error; err != nil {
		f.t.Fatal(err)
	}
	return id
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

func wantCode(t *testing.T, err error, want string) {
	t.Helper()
	if got := code(err); got != want {
		t.Fatalf("error code = %q, want %q", got, want)
	}
}

func fixedRequest(price string) CreatePriceSheetRequest {
	return CreatePriceSheetRequest{Channel: ChannelFixed, PriceVersionRequest: PriceVersionRequest{PriceType: "energy", PricePerUnit: dec(price)}}
}

func policyRequest(wait int, buffer string, expected *int64) RoamingPolicyRequest {
	geofence, yes, no := 150, true, false
	return RoamingPolicyRequest{ExpectedVersion: expected, NoShowWaitMinutes: &wait, ArrivalGeofenceMeters: &geofence,
		SafetyBufferAmount: dec(buffer), EnRouteCancelChargesVisitFees: &yes, NoShowChargesVisitFees: &no}
}

func TestZonePricingPostgres(t *testing.T) {
	f := newFixture(t)
	tn := f.tenant(true)
	zone := f.zone(tn, "Salt Lake", tn.gst)

	// Nothing priced yet: neither mode is enabled.
	ready := must(f.service.GetZoneReadiness(ctx, tn.owner, zone.ID))(t)
	if ready.Fixed.Ready || ready.Roaming.Ready || ready.GST == nil || !ready.GST.SGSTRate.Equal(decimal.NewFromInt(9)) ||
		strings.Join(ready.Fixed.Missing, ",") != ReasonPriceMissing ||
		strings.Join(ready.Roaming.Missing, ",") != ReasonPriceMissing+","+ReasonRoamingPolicyMissing {
		t.Fatalf("empty readiness = %+v", ready)
	}

	// FIXED default sheet.
	fixed := must(f.service.CreatePriceSheet(ctx, tn.owner, zone.ID, fixedRequest("18.5")))(t)
	if fixed.Channel != ChannelFixed || fixed.IsGroupOverride || fixed.Version != 1 || fixed.LatestPriceVersion != 1 || fixed.Current == nil ||
		fixed.Current.PricePerUnit != "18.5000" || *fixed.Current.Units != "kwh" || fixed.Current.TariffType != "fixed" || len(fixed.Scheduled) != 0 {
		t.Fatalf("fixed sheet = %+v", fixed)
	}
	_, err := f.service.CreatePriceSheet(ctx, tn.owner, zone.ID, fixedRequest("19"))
	wantCode(t, err, "price_sheet_exists")

	// ROAMING default sheet with fees and slabs; per kWh only.
	timeRoaming := CreatePriceSheetRequest{Channel: ChannelRoaming, PriceVersionRequest: roamingRequest()}
	timeRoaming.PriceType = "time"
	_, err = f.service.CreatePriceSheet(ctx, tn.owner, zone.ID, timeRoaming)
	wantCode(t, err, "roaming_price_type_energy_only")
	roaming := must(f.service.CreatePriceSheet(ctx, tn.owner, zone.ID, CreatePriceSheetRequest{Channel: ChannelRoaming, PriceVersionRequest: roamingRequest()}))(t)
	if roaming.Current == nil || *roaming.Current.TransportFee != "120.00" || *roaming.Current.VisitFee != "30.00" || len(roaming.Current.Slabs) != 3 ||
		roaming.Current.Slabs[1].FromKM != 3 || *roaming.Current.Slabs[1].ToKM != 10.5 || roaming.Current.Slabs[2].ToKM != nil ||
		roaming.Current.Slabs[2].MinimumCharge != "200.50" {
		t.Fatalf("roaming sheet = %+v", roaming.Current)
	}
	ready = must(f.service.GetZoneReadiness(ctx, tn.owner, zone.ID))(t)
	if !ready.Fixed.Ready || ready.Roaming.Ready || strings.Join(ready.Roaming.Missing, ",") != ReasonRoamingPolicyMissing {
		t.Fatalf("readiness without policy = %+v", ready)
	}

	// Roaming policy: CPO-wide default enables ROAMING.
	_, err = f.service.GetCPORoamingPolicy(ctx, tn.owner)
	wantCode(t, err, "roaming_policy_not_found")
	cpoPolicy := must(f.service.PutCPORoamingPolicy(ctx, tn.owner, policyRequest(15, "25", nil)))(t)
	if cpoPolicy.Scope != PolicyScopeCPO || cpoPolicy.Version != 1 || cpoPolicy.SafetyBufferAmount != "25.00" || !cpoPolicy.EnRouteCancelChargesVisitFees {
		t.Fatalf("cpo policy = %+v", cpoPolicy)
	}
	_, err = f.service.PutCPORoamingPolicy(ctx, tn.owner, policyRequest(20, "25", nil))
	wantCode(t, err, "invalid_expected_version")
	_, err = f.service.PutCPORoamingPolicy(ctx, tn.owner, policyRequest(20, "25", ptr(int64(9))))
	wantCode(t, err, "roaming_policy_version_conflict")
	cpoPolicy = must(f.service.PutCPORoamingPolicy(ctx, tn.owner, policyRequest(20, "30", ptr(int64(1)))))(t)
	if cpoPolicy.Version != 2 || cpoPolicy.NoShowWaitMinutes != 20 {
		t.Fatalf("updated cpo policy = %+v", cpoPolicy)
	}
	ready = must(f.service.GetZoneReadiness(ctx, tn.owner, zone.ID))(t)
	if !ready.Fixed.Ready || !ready.Roaming.Ready || len(ready.Roaming.Missing) != 0 {
		t.Fatalf("full readiness = %+v", ready)
	}

	// Zone override wins while ACTIVE; the CPO policy applies while it is off.
	override := must(f.service.PutZoneRoamingPolicy(ctx, tn.owner, zone.ID, policyRequest(10, "50", nil)))(t)
	resolved, ok, err := ResolveRoamingPolicy(f.database, tn.cpo.ID, zone.ID)
	if err != nil || !ok || resolved.Scope != PolicyScopeZone || resolved.PolicyID != override.ID || !resolved.SafetyBufferAmount.Equal(decimal.NewFromInt(50)) {
		t.Fatalf("resolved override = %+v %v %v", resolved, ok, err)
	}
	_, err = f.service.SetZoneRoamingPolicyStatus(ctx, tn.owner, zone.ID, RoamingPolicyStatusRequest{ExpectedVersion: ptr(int64(1)), Status: StatusInactive})
	wantCode(t, err, "invalid_reason")
	override = must(f.service.SetZoneRoamingPolicyStatus(ctx, tn.owner, zone.ID, RoamingPolicyStatusRequest{ExpectedVersion: ptr(int64(1)), Status: StatusInactive, Reason: "Use CPO rules"}))(t)
	if override.Status != StatusInactive || override.Version != 2 {
		t.Fatalf("override off = %+v", override)
	}
	zonePolicy := must(f.service.GetZoneRoamingPolicy(ctx, tn.owner, zone.ID))(t)
	if zonePolicy.EffectiveScope == nil || *zonePolicy.EffectiveScope != PolicyScopeCPO || zonePolicy.Effective.ID != cpoPolicy.ID || zonePolicy.Override == nil {
		t.Fatalf("zone policy view = %+v", zonePolicy)
	}
	_, err = f.service.SetZoneRoamingPolicyStatus(ctx, tn.owner, zone.ID, RoamingPolicyStatusRequest{ExpectedVersion: ptr(int64(2)), Status: StatusInactive, Reason: "Again"})
	wantCode(t, err, "roaming_policy_status_unchanged")
	versions := must(f.service.ListRoamingPolicyVersions(ctx, tn.owner, override.ID, 1, ""))(t)
	if len(versions.Items) != 1 || versions.Items[0].Change != PolicyChangeDeactivated || versions.NextCursor == nil {
		t.Fatalf("policy versions = %+v", versions)
	}
	versions = must(f.service.ListRoamingPolicyVersions(ctx, tn.owner, override.ID, 5, *versions.NextCursor))(t)
	if len(versions.Items) != 1 || versions.Items[0].Change != PolicyChangeCreated || versions.Items[0].NoShowWaitMinutes != 10 {
		t.Fatalf("policy versions page 2 = %+v", versions)
	}

	// Resolve now: Zone GST, fees, slabs, pinned versions.
	price, reason, err := ResolveZonePrice(f.database, tn.cpo.ID, zone.ID, ChannelRoaming, nil, f.now())
	if err != nil || reason != "" || price.PriceSheetID != roaming.ID || price.PriceVersion != 1 || price.DefaultVersion != 1 ||
		!price.PricePerUnit.Equal(decimal.RequireFromString("22.5")) || !price.VisitFees().Equal(decimal.NewFromInt(150)) ||
		price.GST.ID != tn.gst || price.ZoneVersion != zone.Version || len(price.Slabs) != 3 {
		t.Fatalf("resolved roaming = %+v, %q, %v", price, reason, err)
	}
	if slab, ok := price.SlabFor(4.2); !ok || !slab.MinimumCharge.Equal(decimal.NewFromInt(150)) {
		t.Fatalf("slab at 4.2 km = %+v %v", slab, ok)
	}

	// Scheduled change: current stays, scheduled lists it, resolver switches at the time.
	start := f.now().Add(time.Hour)
	next := roamingRequest()
	next.EffectiveFrom, next.PricePerUnit = &start, dec("24")
	_, err = f.service.PublishPriceVersion(ctx, tn.owner, roaming.ID, PublishPriceVersionRequest{ExpectedVersion: ptr(int64(9)), PriceVersionRequest: next})
	wantCode(t, err, "price_sheet_version_conflict")
	_, err = f.service.PublishPriceVersion(ctx, tn.owner, roaming.ID, PublishPriceVersionRequest{PriceVersionRequest: next})
	wantCode(t, err, "invalid_expected_version")
	roaming = must(f.service.PublishPriceVersion(ctx, tn.owner, roaming.ID, PublishPriceVersionRequest{ExpectedVersion: ptr(int64(1)), PriceVersionRequest: next}))(t)
	if roaming.Version != 2 || roaming.LatestPriceVersion != 2 || roaming.Current.PriceVersion != 1 || len(roaming.Scheduled) != 1 || roaming.Scheduled[0].PricePerUnit != "24.0000" {
		t.Fatalf("scheduled = %+v", roaming)
	}
	// The audit row keeps the old price beside the new one.
	var audit models.AuditLog
	if err := f.database.First(&audit, "action = 'COW_PRICE_SHEET_VERSION_PUBLISHED' AND entity_id = ?", roaming.ID).Error; err != nil {
		t.Fatal(err)
	}
	if old, _ := audit.Details["previous_fields"].(map[string]any); audit.Details["price_per_unit"] != "24.0000" || old["price_per_unit"] != "22.5000" || old["visit_fee"] == nil {
		t.Fatalf("price audit = %+v", audit.Details)
	}
	// Correct the scheduled version: same effective_from, highest price_version wins.
	next.PricePerUnit = dec("23.75")
	roaming = must(f.service.PublishPriceVersion(ctx, tn.owner, roaming.ID, PublishPriceVersionRequest{ExpectedVersion: ptr(int64(2)), PriceVersionRequest: next}))(t)
	if len(roaming.Scheduled) != 1 || roaming.Scheduled[0].PriceVersion != 3 || roaming.Current.PriceVersion != 1 {
		t.Fatalf("corrected schedule = %+v", roaming.Scheduled)
	}
	price = mustResolve(t, f, tn, zone.ID, ChannelRoaming, nil, start.Add(-time.Microsecond))
	if price.PriceVersion != 1 {
		t.Fatalf("before start = v%d", price.PriceVersion)
	}
	price = mustResolve(t, f, tn, zone.ID, ChannelRoaming, nil, start)
	if price.PriceVersion != 3 || !price.PricePerUnit.Equal(decimal.RequireFromString("23.75")) || price.DefaultVersion != 3 {
		t.Fatalf("at start = %+v", price)
	}
	page := must(f.service.ListPriceVersions(ctx, tn.owner, roaming.ID, 2, ""))(t)
	if len(page.Items) != 2 || page.Items[0].PriceVersion != 3 || page.NextCursor == nil || len(page.Items[0].Slabs) != 3 {
		t.Fatalf("versions page = %+v", page)
	}
	page = must(f.service.ListPriceVersions(ctx, tn.owner, roaming.ID, 2, *page.NextCursor))(t)
	if len(page.Items) != 1 || page.Items[0].PriceVersion != 1 || page.NextCursor != nil {
		t.Fatalf("versions page 2 = %+v", page)
	}
	f.advance(2 * time.Hour)
	roaming = must(f.service.GetPriceSheet(ctx, tn.owner, roaming.ID))(t)
	if roaming.Current.PriceVersion != 3 || len(roaming.Scheduled) != 0 {
		t.Fatalf("after start = %+v", roaming)
	}

	// Customer-group override replaces only the price per unit.
	group := f.userGroup(tn.cpo.ID, true)
	other := f.zone(tn, "New Town", tn.gst)
	_, err = f.service.CreatePriceSheet(ctx, tn.owner, other.ID, CreatePriceSheetRequest{Channel: ChannelFixed, UserGroupID: &group,
		PriceVersionRequest: PriceVersionRequest{PriceType: "energy", PricePerUnit: dec("10")}})
	wantCode(t, err, "default_price_sheet_required")
	_, err = f.service.CreatePriceSheet(ctx, tn.owner, zone.ID, CreatePriceSheetRequest{Channel: ChannelRoaming, UserGroupID: &group, PriceVersionRequest: roamingRequest()})
	wantCode(t, err, "fees_not_allowed")
	_, err = f.service.CreatePriceSheet(ctx, tn.owner, zone.ID, CreatePriceSheetRequest{Channel: ChannelRoaming, UserGroupID: ptr(f.userGroup(tn.cpo.ID, false)),
		PriceVersionRequest: PriceVersionRequest{PriceType: "energy", PricePerUnit: dec("20")}})
	wantCode(t, err, "user_group_inactive")
	groupSheet := must(f.service.CreatePriceSheet(ctx, tn.owner, zone.ID, CreatePriceSheetRequest{Channel: ChannelRoaming, UserGroupID: &group,
		PriceVersionRequest: PriceVersionRequest{PriceType: "energy", PricePerUnit: dec("20")}}))(t)
	price = mustResolve(t, f, tn, zone.ID, ChannelRoaming, &group, f.now())
	if price.PriceSheetID != groupSheet.ID || price.AppliedUserGroup == nil || !price.PricePerUnit.Equal(decimal.NewFromInt(20)) ||
		price.DefaultSheetID != roaming.ID || !price.VisitFees().Equal(decimal.NewFromInt(150)) || len(price.Slabs) != 3 {
		t.Fatalf("group price = %+v", price)
	}
	_, err = f.service.SetPriceSheetStatus(ctx, tn.owner, roaming.ID, PriceSheetStatusRequest{ExpectedVersion: &roaming.Version, Status: StatusInactive, Reason: "Pause"})
	wantCode(t, err, "default_price_sheet_always_active")
	groupSheet = must(f.service.SetPriceSheetStatus(ctx, tn.owner, groupSheet.ID, PriceSheetStatusRequest{ExpectedVersion: ptr(int64(1)), Status: StatusInactive, Reason: "Promo ended"}))(t)
	if groupSheet.Status != StatusInactive || groupSheet.Version != 2 || groupSheet.StatusReason == nil {
		t.Fatalf("group off = %+v", groupSheet)
	}
	price = mustResolve(t, f, tn, zone.ID, ChannelRoaming, &group, f.now())
	if price.PriceSheetID != roaming.ID || price.AppliedUserGroup != nil {
		t.Fatalf("group off price = %+v", price)
	}
	_, err = f.service.SetPriceSheetStatus(ctx, tn.owner, groupSheet.ID, PriceSheetStatusRequest{ExpectedVersion: ptr(int64(2)), Status: StatusInactive, Reason: "Again"})
	wantCode(t, err, "price_sheet_status_unchanged")
	sheets := must(f.service.ListZonePriceSheets(ctx, tn.owner, zone.ID, PriceSheetFilter{}))(t)
	if len(sheets) != 3 || sheets[0].Channel != ChannelFixed || sheets[1].ID != roaming.ID || sheets[2].ID != groupSheet.ID {
		t.Fatalf("zone sheets = %+v", sheets)
	}
	sheets = must(f.service.ListZonePriceSheets(ctx, tn.owner, zone.ID, PriceSheetFilter{Channel: ChannelRoaming, Status: StatusActive}))(t)
	if len(sheets) != 1 || sheets[0].ID != roaming.ID {
		t.Fatalf("filtered sheets = %+v", sheets)
	}
	_, err = f.service.ListZonePriceSheets(ctx, tn.owner, zone.ID, PriceSheetFilter{Channel: "PARKED"})
	wantCode(t, err, "invalid_channel")

	// An inactive Zone or an unusable Zone GST cannot be sold.
	badGST := f.gst(tn.cpo.ID, "9", "9", "18")
	broken := f.zone(tn, "Rajarhat", badGST)
	must(f.service.CreatePriceSheet(ctx, tn.owner, broken.ID, fixedRequest("15")))(t)
	if _, reason, _ := ResolveZonePrice(f.database, tn.cpo.ID, broken.ID, ChannelFixed, nil, f.now()); reason != ReasonZoneGSTUnavailable {
		t.Fatalf("bad GST reason = %q", reason)
	}
	ready = must(f.service.GetZoneReadiness(ctx, tn.owner, broken.ID))(t)
	if ready.Fixed.Ready || ready.GST != nil || ready.Fixed.Missing[0] != ReasonZoneGSTUnavailable {
		t.Fatalf("bad GST readiness = %+v", ready)
	}
	f.closeZone(other.ID, "Closed")
	if _, reason, _ := ResolveZonePrice(f.database, tn.cpo.ID, other.ID, ChannelFixed, nil, f.now()); reason != ReasonZoneInactive {
		t.Fatalf("inactive zone reason = %q", reason)
	}
	if _, reason, _ := ResolveZonePrice(f.database, tn.cpo.ID, uuid.New(), ChannelFixed, nil, f.now()); reason != ReasonZoneNotFound {
		t.Fatalf("missing zone reason = %q", reason)
	}

	// Every write is audited.
	var audits int64
	if err := f.database.Model(&models.AuditLog{}).Where("cpo_id = ? AND entity IN ?", tn.cpo.ID, []string{auditPriceSheet, auditRoamingPolicy}).Count(&audits).Error; err != nil {
		t.Fatal(err)
	}
	if audits != 11 {
		t.Fatalf("audit rows = %d, want 11", audits)
	}
}

func mustResolve(t *testing.T, f *fixture, tn tenant, zoneID uuid.UUID, channel string, group *uuid.UUID, at time.Time) ResolvedZonePrice {
	t.Helper()
	price, reason, err := ResolveZonePrice(f.database, tn.cpo.ID, zoneID, channel, group, at)
	if err != nil || reason != "" {
		t.Fatalf("resolve = %q, %v", reason, err)
	}
	return price
}

func TestZonePricingAccessPostgres(t *testing.T) {
	f := newFixture(t)
	tn := f.tenant(true)
	zone := f.zone(tn, "Howrah", tn.gst)
	sheet := must(f.service.CreatePriceSheet(ctx, tn.owner, zone.ID, fixedRequest("18")))(t)
	policy := must(f.service.PutCPORoamingPolicy(ctx, tn.owner, policyRequest(15, "25", nil)))(t)

	// Another CPO sees the same 404 as a missing record.
	stranger := f.tenant(true)
	_, err := f.service.GetPriceSheet(ctx, stranger.owner, sheet.ID)
	wantCode(t, err, "price_sheet_not_found")
	_, err = f.service.CreatePriceSheet(ctx, stranger.owner, zone.ID, fixedRequest("1"))
	wantCode(t, err, "zone_not_found")
	_, err = f.service.PublishPriceVersion(ctx, stranger.owner, sheet.ID, PublishPriceVersionRequest{ExpectedVersion: ptr(int64(1)),
		PriceVersionRequest: PriceVersionRequest{PriceType: "energy", PricePerUnit: dec("1")}})
	wantCode(t, err, "price_sheet_not_found")
	_, err = f.service.ListRoamingPolicyVersions(ctx, stranger.owner, policy.ID, 0, "")
	wantCode(t, err, "roaming_policy_not_found")
	_, err = f.service.GetZoneRoamingPolicy(ctx, stranger.owner, zone.ID)
	wantCode(t, err, "zone_not_found")
	if _, reason, _ := ResolveZonePrice(f.database, stranger.cpo.ID, zone.ID, ChannelFixed, nil, f.now()); reason != ReasonZoneNotFound {
		t.Fatalf("cross-CPO resolve reason = %q", reason)
	}

	// Permissions: pricing reads need cow.pricing.read, writes cow.pricing.manage;
	// policy reads/writes need cow.system.settings.*.
	noPricing := f.staff(tn.cpo.ID, constants.CPORoleOwner, cpopermissions.CowPricingManage)
	_, err = f.service.CreatePriceSheet(ctx, noPricing, zone.ID, CreatePriceSheetRequest{Channel: ChannelRoaming, PriceVersionRequest: roamingRequest()})
	wantCode(t, err, "forbidden")
	must(f.service.GetPriceSheet(ctx, noPricing, sheet.ID))(t)
	noRead := f.staff(tn.cpo.ID, constants.CPORoleOwner, cpopermissions.CowPricingRead)
	_, err = f.service.ListZonePriceSheets(ctx, noRead, zone.ID, PriceSheetFilter{})
	wantCode(t, err, "forbidden")
	_, err = f.service.GetZoneReadiness(ctx, noRead, zone.ID)
	wantCode(t, err, "forbidden")
	noSettings := f.staff(tn.cpo.ID, constants.CPORoleOwner, cpopermissions.CowSystemSettingsManage)
	_, err = f.service.PutZoneRoamingPolicy(ctx, noSettings, zone.ID, policyRequest(15, "25", nil))
	wantCode(t, err, "forbidden")
	must(f.service.GetCPORoamingPolicy(ctx, noSettings))(t)

	// CoW switched off: every call refuses.
	off := f.tenant(false)
	offZoneID := uuid.New()
	_, err = f.service.CreatePriceSheet(ctx, off.owner, offZoneID, fixedRequest("1"))
	wantCode(t, err, "forbidden")
	_, err = f.service.GetCPORoamingPolicy(ctx, off.owner)
	wantCode(t, err, "forbidden")
}

func TestZonePricingDatabaseGuardsPostgres(t *testing.T) {
	f := newFixture(t)
	tn := f.tenant(true)
	zone := f.zone(tn, "Dum Dum", tn.gst)
	sheet := must(f.service.CreatePriceSheet(ctx, tn.owner, zone.ID, CreatePriceSheetRequest{Channel: ChannelRoaming, PriceVersionRequest: roamingRequest()}))(t)

	// The table itself refuses a per-minute ROAMING price and fees on FIXED.
	err := f.database.Exec(`INSERT INTO cow_zone_price_versions (sheet_id, price_version, cpo_id, channel, is_group_override, effective_from,
        tariff_type, price_type, units, price_per_unit, currency, transport_fee, visit_fee, created_by_user_id, created_at)
        VALUES (?, 99, ?, 'ROAMING', false, now(), 'fixed', 'time', 'minutes', 1, 'INR', 1, 1, ?, now())`, sheet.ID, tn.cpo.ID, tn.owner.UserID).Error
	if err == nil || !strings.Contains(err.Error(), "chk_cow_zone_price_versions_roaming_energy") {
		t.Fatalf("roaming time insert = %v", err)
	}
	err = f.database.Exec(`INSERT INTO cow_zone_price_versions (sheet_id, price_version, cpo_id, channel, is_group_override, effective_from,
        tariff_type, price_type, units, price_per_unit, currency, created_by_user_id, created_at)
        VALUES (?, 99, ?, 'ROAMING', false, now(), 'fixed', 'energy', 'kwh', 1, 'INR', ?, now())`, sheet.ID, tn.cpo.ID, tn.owner.UserID).Error
	if err == nil || !strings.Contains(err.Error(), "chk_cow_zone_price_versions_fees") {
		t.Fatalf("roaming without fees insert = %v", err)
	}

	// The existing tariffs table is untouched by this slice.
	var tariffColumns int64
	if err := f.database.Raw(`SELECT count(*) FROM information_schema.columns WHERE table_name = 'tariffs' AND column_name IN ('zone_id', 'channel')`).Scan(&tariffColumns).Error; err != nil {
		t.Fatal(err)
	}
	if tariffColumns != 0 {
		t.Fatalf("tariffs gained %d CoW columns", tariffColumns)
	}

	// DOWN refuses once prices exist and leaves everything in place.
	down, err := os.ReadFile("../../db/migrations/000091_cow_zone_pricing.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	downErr := f.database.Transaction(func(tx *gorm.DB) error { return tx.Exec(string(down)).Error })
	if downErr == nil || !strings.Contains(downErr.Error(), "000091 down refused") {
		t.Fatalf("down = %v", downErr)
	}
	var sheets int64
	if err := f.database.Raw(`SELECT count(*) FROM cow_zone_price_sheets WHERE id = ?`, sheet.ID).Scan(&sheets).Error; err != nil || sheets != 1 {
		t.Fatalf("sheet after refused down = %d, %v", sheets, err)
	}
}
