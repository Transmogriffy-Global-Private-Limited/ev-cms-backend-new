package cowfleet

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowpricing"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpo"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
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
		f.clock = f.clock.Add(time.Millisecond)
		return f.clock
	}
	return f
}

type tenant struct {
	cpo   models.CPO
	owner auth.Principal
	gst   uuid.UUID
}

var ctx = context.Background()

func (f *fixture) tenant(cowOn bool) tenant {
	f.t.Helper()
	now := time.Now().UTC()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")
	record := models.CPO{
		ID: uuid.New(), Slug: "cowfleet-" + suffix, BusinessName: "Fleet CPO",
		CompanyType: constants.CPOCompanyTypeCompany, Status: constants.CPOStatusActive,
		GSTIN: testsupport.ValidGSTIN("19"), Address: "1 Test Road", City: "Kolkata",
		State: "West Bengal", Pincode: "700001", StatusReason: "Fleet fixture", StatusChangedAt: now,
		AppID: "cpo_dummy_" + suffix, AppIDMode: constants.CPOAppIDModeDummy, AppIDUpdatedAt: now, CreatedAt: now, UpdatedAt: now,
	}
	if err := f.database.Create(&record).Error; err != nil {
		f.t.Fatalf("create CPO: %v", err)
	}
	owner := f.staff(record.ID, constants.CPORoleOwner)
	if err := f.database.Exec(`INSERT INTO cpo_module_entitlements (cpo_id,module_key,enabled,version,reason,changed_by_user_id,changed_at)
        VALUES (?, 'cow', ?, 1, 'Fleet test', ?, ?)`, record.ID, cowOn, owner.UserID, now).Error; err != nil {
		f.t.Fatal(err)
	}
	return tenant{cpo: record, owner: owner, gst: f.gst(record.ID, "West Bengal", true)}
}

func (f *fixture) gst(cpoID uuid.UUID, state string, active bool) uuid.UUID {
	f.t.Helper()
	id := uuid.New()
	if err := f.database.Exec(`INSERT INTO gsts (id, cpo_id, name, state, sgst_rate, cgst_rate, igst_rate, is_active) VALUES (?, ?, ?, ?, 9, 9, 0, ?)`,
		id, cpoID, "GST "+id.String()[:8], state, active).Error; err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *fixture) staff(cpoID uuid.UUID, role constants.CPORole, deny ...string) auth.Principal {
	f.t.Helper()
	now := time.Now().UTC()
	user := models.User{ID: uuid.New(), Email: uuid.NewString() + "@example.com", PasswordHash: "not-used", FullName: "Fleet Test Staff",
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

// priceZone makes a Zone ready to sell the given modes: a Zone default price
// for each mode and, for ROAMING, the CPO-wide Roaming policy. Prices start
// at the pricing service's real now, so the fleet clock is moved past it.
func (f *fixture) priceZone(tn tenant, zoneID uuid.UUID, modes ...string) {
	f.t.Helper()
	pricing := cowpricing.NewService(f.database)
	amount := func(value string) *decimal.Decimal { d := decimal.RequireFromString(value); return &d }
	for _, mode := range modes {
		version := cowpricing.PriceVersionRequest{PriceType: "energy", PricePerUnit: amount("20")}
		if mode == ModeRoaming {
			version.TransportFee, version.VisitFee = amount("100"), amount("25")
			version.Slabs = []cowpricing.SlabRequest{{FromKM: ptr(0.0), ToKM: ptr(5.0), MinimumCharge: amount("0")}, {FromKM: ptr(5.0), MinimumCharge: amount("150")}}
			if _, err := pricing.GetCPORoamingPolicy(ctx, tn.owner); err != nil {
				wait, geofence, yes := 15, 150, true
				must(pricing.PutCPORoamingPolicy(ctx, tn.owner, cowpricing.RoamingPolicyRequest{NoShowWaitMinutes: &wait, ArrivalGeofenceMeters: &geofence,
					SafetyBufferAmount: amount("25"), EnRouteCancelChargesVisitFees: &yes, NoShowChargesVisitFees: &yes}))(f.t)
			}
		}
		must(pricing.CreatePriceSheet(ctx, tn.owner, zoneID, cowpricing.CreatePriceSheetRequest{Channel: mode, PriceVersionRequest: version}))(f.t)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if now := time.Now().UTC().Truncate(time.Microsecond); f.clock.Before(now) {
		f.clock = now
	}
}

func randomPublicID() string {
	return testsupport.ChargerPublicID()
}

// charger inserts a hubless INACTIVE charger with one CCS2 connector.
func (f *fixture) charger(cpoID uuid.UUID) uuid.UUID {
	f.t.Helper()
	id := uuid.New()
	public := randomPublicID()
	if err := f.database.Exec(`INSERT INTO chargers (id, cpo_id, charger_id, ocpp_identity, status, charger_name, max_power_kw) VALUES (?, ?, ?, ?, 'INACTIVE', 'Van charger', 30)`,
		id, cpoID, public, "OCPP-"+id.String()).Error; err != nil {
		f.t.Fatal(err)
	}
	if err := f.database.Exec(`INSERT INTO connectors (cpo_id, charger_id, connector_number, connector_type) VALUES (?, ?, 1, 'CCS2')`, cpoID, id).Error; err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *fixture) hub(cpoID uuid.UUID) uuid.UUID {
	f.t.Helper()
	id := uuid.New()
	if err := f.database.Exec(`INSERT INTO hubs (id, cpo_id, name, address, latitude, longitude, state) VALUES (?, ?, 'Hub', '1 Hub Road', 22.5, 88.3, 'West Bengal')`,
		id, cpoID).Error; err != nil {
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

func zoneRequest(name string, lat, lon, km float64, gst uuid.UUID) ZoneRequest {
	return ZoneRequest{Name: name, CenterLatitude: &lat, CenterLongitude: &lon, RadiusKM: &km, State: "West Bengal", GSTID: &gst}
}

func (f *fixture) vehicle(tn tenant, registration string) VehicleView {
	f.t.Helper()
	return must(f.service.CreateVehicle(ctx, tn.owner, VehicleRequest{RegistrationNumber: registration, Make: "Tata", Model: "Ace EV"}))(f.t)
}

func (f *fixture) unit(tn tenant, unitCode string) (UnitView, uuid.UUID) {
	f.t.Helper()
	vehicle := f.vehicle(tn, "WB"+strings.ToUpper(randomPublicID()))
	charger := f.charger(tn.cpo.ID)
	unit := must(f.service.CreateUnit(ctx, tn.owner, UnitRequest{Code: unitCode, VehicleID: &vehicle.ID, ChargerID: &charger, BatteryCapacityKWH: ptr(60.0)}))(f.t)
	return unit, charger
}

func deploymentMode(t *testing.T, database *gorm.DB, chargerID uuid.UUID) string {
	t.Helper()
	var mode string
	if err := database.Raw(`SELECT deployment_mode FROM chargers WHERE id = ?`, chargerID).Scan(&mode).Error; err != nil {
		t.Fatal(err)
	}
	return mode
}

func TestZonesPostgres(t *testing.T) {
	f := newFixture(t)
	tn := f.tenant(true)

	zone := must(f.service.CreateZone(ctx, tn.owner, zoneRequest("  Salt Lake ", 22.58, 88.41, 5, tn.gst)))(t)
	if zone.Name != "Salt Lake" || zone.Version != 1 || zone.Status != StatusActive || zone.RadiusKM != 5 || zone.GST.ID != tn.gst || zone.GST.SGSTRate == nil {
		t.Fatalf("created zone = %+v", zone)
	}
	_, err := f.service.CreateZone(ctx, tn.owner, zoneRequest("salt lake", 22.0, 88.0, 1, tn.gst))
	wantCode(t, err, "zone_name_taken")
	_, err = f.service.CreateZone(ctx, tn.owner, zoneRequest("Twin", 22.58, 88.41, 5, tn.gst))
	wantCode(t, err, "zone_circle_taken")
	_, err = f.service.CreateZone(ctx, tn.owner, zoneRequest("Odd GST", 22.1, 88.1, 1, f.gst(tn.cpo.ID, "Odisha", true)))
	wantCode(t, err, "gst_state_mismatch")
	_, err = f.service.CreateZone(ctx, tn.owner, zoneRequest("Off GST", 22.1, 88.1, 1, f.gst(tn.cpo.ID, "West Bengal", false)))
	wantCode(t, err, "gst_profile_inactive")
	other := f.tenant(true)
	_, err = f.service.CreateZone(ctx, tn.owner, zoneRequest("Foreign GST", 22.1, 88.1, 1, other.gst))
	wantCode(t, err, "gst_profile_not_found")

	// Update with version fence and history.
	update := zoneRequest("Salt Lake Sector V", 22.575, 88.43, 3.5, tn.gst)
	_, err = f.service.UpdateZone(ctx, tn.owner, zone.ID, update)
	wantCode(t, err, "invalid_expected_version")
	update.ExpectedVersion = ptr(int64(1))
	zone = must(f.service.UpdateZone(ctx, tn.owner, zone.ID, update))(t)
	if zone.Version != 2 || zone.RadiusKM != 3.5 || zone.Name != "Salt Lake Sector V" {
		t.Fatalf("updated zone = %+v", zone)
	}
	_, err = f.service.UpdateZone(ctx, tn.owner, zone.ID, update)
	wantCode(t, err, "zone_version_conflict")

	// Lookup: the smaller Zone wins where both cover; outside is not covered.
	big := must(f.service.CreateZone(ctx, tn.owner, zoneRequest("Kolkata", 22.57, 88.36, 25, tn.gst)))(t)
	lookup := must(f.service.LookupZone(ctx, tn.owner, ptr(22.575), ptr(88.43)))(t)
	if !lookup.Covered || lookup.Zone.ID != zone.ID || *lookup.DistanceKM != 0 {
		t.Fatalf("lookup inner = %+v", lookup)
	}
	lookup = must(f.service.LookupZone(ctx, tn.owner, ptr(22.65), ptr(88.30)))(t)
	if !lookup.Covered || lookup.Zone.ID != big.ID {
		t.Fatalf("lookup outer = %+v", lookup)
	}
	lookup = must(f.service.LookupZone(ctx, tn.owner, ptr(26.0), ptr(88.0)))(t)
	if lookup.Covered || lookup.Zone != nil {
		t.Fatalf("lookup outside = %+v", lookup)
	}
	_, err = f.service.LookupZone(ctx, tn.owner, nil, ptr(88.0))
	wantCode(t, err, "invalid_point")

	// Deactivate needs a reason; an INACTIVE Zone is skipped by lookup.
	_, err = f.service.SetZoneStatus(ctx, tn.owner, zone.ID, ZoneStatusRequest{ExpectedVersion: ptr(int64(2)), Status: StatusInactive})
	wantCode(t, err, "invalid_reason")
	zone = must(f.service.SetZoneStatus(ctx, tn.owner, zone.ID, ZoneStatusRequest{ExpectedVersion: ptr(int64(2)), Status: StatusInactive, Reason: "Monsoon flooding"}))(t)
	if zone.Status != StatusInactive || zone.StatusReason == nil || zone.Version != 3 {
		t.Fatalf("deactivated = %+v", zone)
	}
	if lookup = must(f.service.LookupZone(ctx, tn.owner, ptr(22.575), ptr(88.43)))(t); lookup.Zone.ID != big.ID {
		t.Fatal("inactive zone still matched")
	}
	_, err = f.service.SetZoneStatus(ctx, tn.owner, zone.ID, ZoneStatusRequest{ExpectedVersion: ptr(int64(3)), Status: StatusInactive, Reason: "again"})
	wantCode(t, err, "invalid_zone_transition")
	zone = must(f.service.SetZoneStatus(ctx, tn.owner, zone.ID, ZoneStatusRequest{ExpectedVersion: ptr(int64(3)), Status: StatusActive}))(t)
	if zone.Status != StatusActive || zone.StatusReason != nil {
		t.Fatalf("reactivated = %+v", zone)
	}

	versions := must(f.service.ListZoneVersions(ctx, tn.owner, zone.ID, 2, ""))(t)
	if len(versions.Items) != 2 || versions.Items[0].Change != ZoneChangeActivated || versions.NextCursor == nil {
		t.Fatalf("versions page 1 = %+v", versions)
	}
	versions = must(f.service.ListZoneVersions(ctx, tn.owner, zone.ID, 2, *versions.NextCursor))(t)
	if len(versions.Items) != 2 || versions.Items[1].Change != ZoneChangeCreated || versions.Items[1].Name != "Salt Lake" || versions.NextCursor != nil {
		t.Fatalf("versions page 2 = %+v", versions)
	}

	page := must(f.service.ListZones(ctx, tn.owner, ZoneFilter{Limit: 1}))(t)
	if len(page.Items) != 1 || page.Items[0].ID != zone.ID || page.NextCursor == nil {
		t.Fatalf("zones page 1 = %+v", page)
	}
	page = must(f.service.ListZones(ctx, tn.owner, ZoneFilter{Limit: 1, Cursor: *page.NextCursor}))(t)
	if len(page.Items) != 1 || page.Items[0].ID != big.ID {
		t.Fatalf("zones page 2 = %+v", page)
	}
	if page = must(f.service.ListZones(ctx, tn.owner, ZoneFilter{Query: "sector"}))(t); len(page.Items) != 1 {
		t.Fatalf("zones search = %+v", page)
	}
	_, err = f.service.ListZones(ctx, tn.owner, ZoneFilter{Statuses: []string{"GONE"}})
	wantCode(t, err, "invalid_status")

	// Another CPO sees 404; audit rows exist.
	_, err = f.service.GetZone(ctx, other.owner, zone.ID)
	wantCode(t, err, "zone_not_found")
	var audits int64
	f.database.Model(&models.AuditLog{}).Where("entity = ? AND entity_id = ?", auditZone, zone.ID).Count(&audits)
	if audits != 4 {
		t.Fatalf("zone audits = %d", audits)
	}
}

func TestFleetPermissionsAndGrantPostgres(t *testing.T) {
	f := newFixture(t)
	tn := f.tenant(true)
	viewer := f.staff(tn.cpo.ID, constants.CPORoleViewer)
	operator := f.staff(tn.cpo.ID, constants.CPORoleOperator)
	denied := f.staff(tn.cpo.ID, constants.CPORoleAdmin, cpopermissions.CowFleetRead)

	must(f.service.ListZones(ctx, viewer, ZoneFilter{}))(t)
	_, err := f.service.CreateZone(ctx, viewer, zoneRequest("Viewer zone", 22.5, 88.3, 1, tn.gst))
	wantCode(t, err, "forbidden")
	_, err = f.service.CreateVehicle(ctx, operator, VehicleRequest{RegistrationNumber: "WB01OP0001", Make: "Tata", Model: "Ace"})
	wantCode(t, err, "forbidden")
	_, err = f.service.ListUnits(ctx, denied, UnitFilter{})
	wantCode(t, err, "forbidden")

	// Operator holds cow.fleet.maintenance and cow.fleet.assign but not manage.
	unit, _ := f.unit(tn, "COW-OPS")
	zone := must(f.service.CreateZone(ctx, tn.owner, zoneRequest("Ops", 22.5, 88.3, 2, tn.gst)))(t)
	f.priceZone(tn, zone.ID, ModeRoaming)
	unit = must(f.service.AssignUnitZone(ctx, operator, unit.ID, UnitZoneRequest{ExpectedVersion: &unit.Version, ZoneID: &zone.ID, OperatingMode: ModeRoaming}))(t)
	unit = must(f.service.SetUnitStatus(ctx, operator, unit.ID, StatusRequest{ExpectedVersion: &unit.Version, Status: StatusMaintenance, Reason: "Tyre change"}))(t)
	_, err = f.service.RetireUnit(ctx, operator, unit.ID, StatusRequest{ExpectedVersion: &unit.Version, Reason: "Sold"})
	wantCode(t, err, "forbidden")

	// CoW switched off: everything is forbidden, reads included.
	off := f.tenant(false)
	_, err = f.service.ListVehicles(ctx, off.owner, VehicleFilter{})
	wantCode(t, err, "forbidden")
	_, err = f.service.CreateZone(ctx, off.owner, zoneRequest("Off", 22.5, 88.3, 1, off.gst))
	wantCode(t, err, "forbidden")
}

func TestVehiclesPostgres(t *testing.T) {
	f := newFixture(t)
	tn := f.tenant(true)
	vehicle := must(f.service.CreateVehicle(ctx, tn.owner, VehicleRequest{RegistrationNumber: "wb 02 ab-1234", Make: "Tata", Model: "Ace EV",
		InsuranceValidUntil: ptr("2020-01-01"), FitnessValidUntil: ptr("2099-12-31")}))(t)
	if vehicle.RegistrationNumber != "WB02AB1234" || !vehicle.InsuranceExpired || vehicle.FitnessExpired || *vehicle.FitnessValidUntil != "2099-12-31" || vehicle.Unit != nil {
		t.Fatalf("vehicle = %+v", vehicle)
	}
	_, err := f.service.CreateVehicle(ctx, tn.owner, VehicleRequest{RegistrationNumber: "WB02AB1234", Make: "Mahindra", Model: "Treo"})
	wantCode(t, err, "vehicle_registration_taken")
	other := f.tenant(true)
	must(f.service.CreateVehicle(ctx, other.owner, VehicleRequest{RegistrationNumber: "WB02AB1234", Make: "Tata", Model: "Ace EV"}))(t)

	update := VehicleRequest{ExpectedVersion: ptr(int64(1)), RegistrationNumber: "WB02AB1234", Make: "Tata", Model: "Ace EV Plus"}
	vehicle = must(f.service.UpdateVehicle(ctx, tn.owner, vehicle.ID, update))(t)
	if vehicle.Version != 2 || vehicle.Model != "Ace EV Plus" || vehicle.InsuranceValidUntil != nil {
		t.Fatalf("updated = %+v", vehicle)
	}
	_, err = f.service.SetVehicleStatus(ctx, tn.owner, vehicle.ID, StatusRequest{ExpectedVersion: ptr(int64(2)), Status: StatusMaintenance})
	wantCode(t, err, "invalid_reason")
	vehicle = must(f.service.SetVehicleStatus(ctx, tn.owner, vehicle.ID, StatusRequest{ExpectedVersion: ptr(int64(2)), Status: StatusMaintenance, Reason: "Brake service"}))(t)
	if vehicle.Status != StatusMaintenance || *vehicle.StatusReason != "Brake service" {
		t.Fatalf("maintenance = %+v", vehicle)
	}

	// A van in maintenance can still be paired; a van in a live Unit cannot retire.
	charger := f.charger(tn.cpo.ID)
	unit := must(f.service.CreateUnit(ctx, tn.owner, UnitRequest{Code: "COW-1", VehicleID: &vehicle.ID, ChargerID: &charger, BatteryCapacityKWH: ptr(45.5)}))(t)
	vehicle = must(f.service.GetVehicle(ctx, tn.owner, vehicle.ID))(t)
	if vehicle.Unit == nil || vehicle.Unit.ID != unit.ID {
		t.Fatalf("vehicle unit = %+v", vehicle.Unit)
	}
	_, err = f.service.RetireVehicle(ctx, tn.owner, vehicle.ID, StatusRequest{ExpectedVersion: &vehicle.Version, Reason: "Scrapped"})
	wantCode(t, err, "vehicle_in_unit")
	inUnit, notInUnit := true, false
	if page := must(f.service.ListVehicles(ctx, tn.owner, VehicleFilter{InUnit: &inUnit}))(t); len(page.Items) != 1 {
		t.Fatalf("in_unit = %+v", page)
	}
	if page := must(f.service.ListVehicles(ctx, tn.owner, VehicleFilter{InUnit: &notInUnit}))(t); len(page.Items) != 0 {
		t.Fatalf("not in_unit = %+v", page)
	}
	unit = must(f.service.RetireUnit(ctx, tn.owner, unit.ID, StatusRequest{ExpectedVersion: &unit.Version, Reason: "Van scrapped"}))(t)
	vehicle = must(f.service.RetireVehicle(ctx, tn.owner, vehicle.ID, StatusRequest{ExpectedVersion: &vehicle.Version, Reason: "Scrapped"}))(t)
	if vehicle.Status != StatusRetired || vehicle.RetiredAt == nil || vehicle.Unit != nil {
		t.Fatalf("retired = %+v", vehicle)
	}
	_, err = f.service.UpdateVehicle(ctx, tn.owner, vehicle.ID, VehicleRequest{ExpectedVersion: &vehicle.Version, RegistrationNumber: "WB02AB1234", Make: "x", Model: "y"})
	wantCode(t, err, "vehicle_retired")
	// The registration number is free again.
	fresh := f.vehicle(tn, "WB02AB1234")
	_, err = f.service.CreateUnit(ctx, tn.owner, UnitRequest{Code: "COW-2", VehicleID: &vehicle.ID, ChargerID: &charger, BatteryCapacityKWH: ptr(45.5)})
	wantCode(t, err, "vehicle_retired")
	must(f.service.CreateUnit(ctx, tn.owner, UnitRequest{Code: "COW-1", VehicleID: &fresh.ID, ChargerID: &charger, BatteryCapacityKWH: ptr(45.5)}))(t)
	if page := must(f.service.ListVehicles(ctx, tn.owner, VehicleFilter{Statuses: []string{StatusRetired}, Query: "wb02"}))(t); len(page.Items) != 1 || page.Items[0].ID != vehicle.ID {
		t.Fatalf("retired search = %+v", page)
	}
}

func TestUnitsPairingAndZonesPostgres(t *testing.T) {
	f := newFixture(t)
	tn := f.tenant(true)
	other := f.tenant(true)
	vehicle := f.vehicle(tn, "WB01CW0001")
	charger := f.charger(tn.cpo.ID)

	// Charger rules: hub, decommissioned, other CPO.
	hubbed := f.charger(tn.cpo.ID)
	hub := f.hub(tn.cpo.ID)
	f.database.Exec(`UPDATE chargers SET hub_id = ? WHERE id = ?`, hub, hubbed)
	_, err := f.service.CreateUnit(ctx, tn.owner, UnitRequest{Code: "COW-X", VehicleID: &vehicle.ID, ChargerID: &hubbed, BatteryCapacityKWH: ptr(60.0)})
	wantCode(t, err, "charger_has_hub")
	dead := f.charger(tn.cpo.ID)
	f.database.Exec(`UPDATE chargers SET status = 'DECOMMISSIONED' WHERE id = ?`, dead)
	_, err = f.service.CreateUnit(ctx, tn.owner, UnitRequest{Code: "COW-X", VehicleID: &vehicle.ID, ChargerID: &dead, BatteryCapacityKWH: ptr(60.0)})
	wantCode(t, err, "charger_decommissioned")
	foreign := f.charger(other.cpo.ID)
	_, err = f.service.CreateUnit(ctx, tn.owner, UnitRequest{Code: "COW-X", VehicleID: &vehicle.ID, ChargerID: &foreign, BatteryCapacityKWH: ptr(60.0)})
	wantCode(t, err, "charger_not_found")

	pairable := must(f.service.ListPairableChargers(ctx, tn.owner, "", 0, ""))(t)
	if len(pairable.Items) != 1 || pairable.Items[0].ID != charger || len(pairable.Items[0].Connectors) != 1 ||
		pairable.Items[0].InUnit || pairable.Items[0].Unit != nil {
		t.Fatalf("pairable = %+v", pairable)
	}
	if onlyPaired := must(f.service.ListPairedChargers(ctx, tn.owner, "", 0, ""))(t); len(onlyPaired.Items) != 0 {
		t.Fatalf("paired before CreateUnit = %+v, want 0 items", onlyPaired)
	}

	unit := must(f.service.CreateUnit(ctx, tn.owner, UnitRequest{Code: " cow-01 ", VehicleID: &vehicle.ID, ChargerID: &charger, BatteryCapacityKWH: ptr(60.0)}))(t)
	if unit.Code != "COW-01" || unit.Status != StatusActive || unit.Charger.DeploymentMode != DeploymentMobile || unit.Vehicle.ID != vehicle.ID ||
		unit.Zone != nil || unit.Charger.Connectors[0].ConnectorType != "CCS2" {
		t.Fatalf("unit = %+v", unit)
	}
	if deploymentMode(t, f.database, charger) != DeploymentMobile {
		t.Fatal("charger not MOBILE")
	}
	if pairable = must(f.service.ListPairableChargers(ctx, tn.owner, "", 0, ""))(t); len(pairable.Items) != 0 {
		t.Fatal("paired charger still pairable")
	}
	paired := must(f.service.ListPairableChargersWithFilter(ctx, tn.owner, PairableChargerFilter{IncludePaired: true}))(t)
	if len(paired.Items) != 1 || paired.Items[0].ID != charger || !paired.Items[0].InUnit || paired.Items[0].Unit == nil || paired.Items[0].Unit.ID != unit.ID {
		t.Fatalf("paired include_paired=true = %+v", paired)
	}
	onlyPaired := must(f.service.ListPairedChargers(ctx, tn.owner, "", 0, ""))(t)
	if len(onlyPaired.Items) != 1 || onlyPaired.Items[0].ID != charger || !onlyPaired.Items[0].InUnit ||
		onlyPaired.Items[0].Unit == nil || onlyPaired.Items[0].Unit.ID != unit.ID || onlyPaired.Items[0].Unit.Vehicle.ID != vehicle.ID {
		t.Fatalf("ListPairedChargers = %+v", onlyPaired)
	}
	f.database.Exec(`UPDATE chargers SET status = 'DECOMMISSIONED' WHERE id = ?`, charger)
	stillPaired := must(f.service.ListPairedChargers(ctx, tn.owner, "", 0, ""))(t)
	if len(stillPaired.Items) != 1 || stillPaired.Items[0].ID != charger || !stillPaired.Items[0].InUnit ||
		stillPaired.Items[0].Unit == nil || stillPaired.Items[0].Unit.ID != unit.ID {
		t.Fatalf("ListPairedChargers with DECOMMISSIONED charger = %+v", stillPaired)
	}
	if pairableDecomm := must(f.service.ListPairableChargersWithFilter(ctx, tn.owner, PairableChargerFilter{IncludePaired: true}))(t); len(pairableDecomm.Items) != 0 {
		t.Fatalf("ListPairableChargers(include_paired=true) with DECOMMISSIONED charger = %+v, want 0 items", pairableDecomm)
	}
	f.database.Exec(`UPDATE chargers SET status = 'ACTIVE' WHERE id = ?`, charger)

	// Same van, same charger, same code are each refused for a second Unit.
	vehicle2 := f.vehicle(tn, "WB01CW0002")
	charger2 := f.charger(tn.cpo.ID)
	_, err = f.service.CreateUnit(ctx, tn.owner, UnitRequest{Code: "COW-02", VehicleID: &vehicle.ID, ChargerID: &charger2, BatteryCapacityKWH: ptr(60.0)})
	wantCode(t, err, "vehicle_in_unit")
	_, err = f.service.CreateUnit(ctx, tn.owner, UnitRequest{Code: "COW-02", VehicleID: &vehicle2.ID, ChargerID: &charger, BatteryCapacityKWH: ptr(60.0)})
	wantCode(t, err, "charger_in_unit")
	_, err = f.service.CreateUnit(ctx, tn.owner, UnitRequest{Code: "cow-01", VehicleID: &vehicle2.ID, ChargerID: &charger2, BatteryCapacityKWH: ptr(60.0)})
	wantCode(t, err, "unit_code_taken")

	// Swap the charger: old one back to FIXED, new one MOBILE.
	swap := UnitRequest{ExpectedVersion: &unit.Version, Code: "COW-01", VehicleID: &vehicle.ID, ChargerID: &charger2, BatteryCapacityKWH: ptr(72.5), Reason: "Charger fault"}
	unit = must(f.service.UpdateUnit(ctx, tn.owner, unit.ID, swap))(t)
	if unit.Version != 2 || unit.Charger.ID != charger2 || unit.BatteryCapacityKWH != 72.5 {
		t.Fatalf("swapped = %+v", unit)
	}
	if deploymentMode(t, f.database, charger) != DeploymentFixed || deploymentMode(t, f.database, charger2) != DeploymentMobile {
		t.Fatal("deployment modes after swap")
	}
	swap.ExpectedVersion = &unit.Version
	_, err = f.service.UpdateUnit(ctx, tn.owner, unit.ID, swap)
	wantCode(t, err, "unit_unchanged")

	// Zones: assign needs an ACTIVE Zone and an ACTIVE Unit.
	zone := must(f.service.CreateZone(ctx, tn.owner, zoneRequest("Howrah", 22.59, 88.31, 4, tn.gst)))(t)
	closed := must(f.service.CreateZone(ctx, tn.owner, zoneRequest("Closed", 22.4, 88.2, 4, tn.gst)))(t)
	closed = must(f.service.SetZoneStatus(ctx, tn.owner, closed.ID, ZoneStatusRequest{ExpectedVersion: &closed.Version, Status: StatusInactive, Reason: "Not yet open"}))(t)
	_, err = f.service.AssignUnitZone(ctx, tn.owner, unit.ID, UnitZoneRequest{ExpectedVersion: &unit.Version, ZoneID: &closed.ID, OperatingMode: ModeFixed})
	wantCode(t, err, "zone_not_active")
	_, err = f.service.AssignUnitZone(ctx, tn.owner, unit.ID, UnitZoneRequest{ExpectedVersion: &unit.Version, ZoneID: &zone.ID, OperatingMode: "PARKED"})
	wantCode(t, err, "invalid_operating_mode")
	foreignZone := must(f.service.CreateZone(ctx, other.owner, zoneRequest("Theirs", 22.59, 88.31, 4, other.gst)))(t)
	_, err = f.service.AssignUnitZone(ctx, tn.owner, unit.ID, UnitZoneRequest{ExpectedVersion: &unit.Version, ZoneID: &foreignZone.ID, OperatingMode: ModeFixed})
	wantCode(t, err, "zone_not_found")

	// A Zone runs a mode only with a Zone price in force for it; ROAMING also
	// needs a Roaming policy. Nothing is written when refused.
	_, err = f.service.AssignUnitZone(ctx, tn.owner, unit.ID, UnitZoneRequest{ExpectedVersion: &unit.Version, ZoneID: &zone.ID, OperatingMode: ModeFixed})
	wantCode(t, err, ErrCodeZoneModeNotReady)
	if !strings.Contains(apiMessage(err), cowpricing.ReasonPriceMissing) {
		t.Fatalf("not-ready message = %q", apiMessage(err))
	}
	f.priceZone(tn, zone.ID, ModeFixed)
	_, err = f.service.AssignUnitZone(ctx, tn.owner, unit.ID, UnitZoneRequest{ExpectedVersion: &unit.Version, ZoneID: &zone.ID, OperatingMode: ModeRoaming})
	wantCode(t, err, ErrCodeZoneModeNotReady)
	if msg := apiMessage(err); !strings.Contains(msg, cowpricing.ReasonPriceMissing) || !strings.Contains(msg, cowpricing.ReasonRoamingPolicyMissing) {
		t.Fatalf("roaming not-ready message = %q", msg)
	}
	if again := must(f.service.GetUnit(ctx, tn.owner, unit.ID))(t); again.Version != unit.Version || again.Zone != nil {
		t.Fatalf("refused assignment changed the unit: %+v", again)
	}
	unit = must(f.service.AssignUnitZone(ctx, tn.owner, unit.ID, UnitZoneRequest{ExpectedVersion: &unit.Version, ZoneID: &zone.ID, OperatingMode: ModeFixed}))(t)
	if unit.Zone == nil || unit.Zone.ID != zone.ID || *unit.OperatingMode != ModeFixed || unit.ZoneAssignedAt == nil {
		t.Fatalf("assigned = %+v", unit)
	}
	pairedWithZone := must(f.service.ListPairedChargers(ctx, tn.owner, "", 0, ""))(t)
	if len(pairedWithZone.Items) != 1 || pairedWithZone.Items[0].Unit == nil ||
		pairedWithZone.Items[0].Unit.Zone == nil || pairedWithZone.Items[0].Unit.Zone.ID != zone.ID ||
		pairedWithZone.Items[0].Unit.Zone.Name != "Howrah" || pairedWithZone.Items[0].Unit.Zone.Status != StatusActive {
		t.Fatalf("ListPairedChargers with assigned zone = %+v", pairedWithZone)
	}
	_, err = f.service.AssignUnitZone(ctx, tn.owner, unit.ID, UnitZoneRequest{ExpectedVersion: &unit.Version, ZoneID: &zone.ID, OperatingMode: ModeFixed})
	wantCode(t, err, "unit_unchanged")
	f.priceZone(tn, zone.ID, ModeRoaming)
	unit = must(f.service.AssignUnitZone(ctx, tn.owner, unit.ID, UnitZoneRequest{ExpectedVersion: &unit.Version, ZoneID: &zone.ID, OperatingMode: ModeRoaming}))(t)
	if zv := must(f.service.GetZone(ctx, tn.owner, zone.ID))(t); zv.UnitCount != 1 {
		t.Fatalf("zone unit count = %d", zv.UnitCount)
	}
	_, err = f.service.SetZoneStatus(ctx, tn.owner, zone.ID, ZoneStatusRequest{ExpectedVersion: ptr(int64(1)), Status: StatusInactive, Reason: "Close it"})
	wantCode(t, err, "zone_in_use")

	// Maintenance keeps the Zone; assignment then needs ACTIVE.
	unit = must(f.service.SetUnitStatus(ctx, tn.owner, unit.ID, StatusRequest{ExpectedVersion: &unit.Version, Status: StatusMaintenance, Reason: "Battery check"}))(t)
	if unit.Zone == nil || unit.Status != StatusMaintenance {
		t.Fatalf("maintenance = %+v", unit)
	}
	_, err = f.service.AssignUnitZone(ctx, tn.owner, unit.ID, UnitZoneRequest{ExpectedVersion: &unit.Version, ZoneID: &zone.ID, OperatingMode: ModeFixed})
	wantCode(t, err, "unit_not_active")
	inZone := true
	if page := must(f.service.ListUnits(ctx, tn.owner, UnitFilter{ZoneID: &zone.ID, InZone: &inZone, OperatingMode: ModeRoaming, Statuses: []string{StatusMaintenance}}))(t); len(page.Items) != 1 {
		t.Fatalf("unit filter = %+v", page)
	}
	if page := must(f.service.ListUnits(ctx, tn.owner, UnitFilter{Query: "cw0001"}))(t); len(page.Items) != 1 {
		t.Fatalf("unit search by registration = %+v", page)
	}
	unit = must(f.service.UnassignUnitZone(ctx, tn.owner, unit.ID, StatusRequest{ExpectedVersion: &unit.Version}))(t)
	if unit.Zone != nil || unit.OperatingMode != nil {
		t.Fatalf("unassigned = %+v", unit)
	}
	_, err = f.service.UnassignUnitZone(ctx, tn.owner, unit.ID, StatusRequest{ExpectedVersion: &unit.Version})
	wantCode(t, err, "unit_not_in_zone")
	unit = must(f.service.SetUnitStatus(ctx, tn.owner, unit.ID, StatusRequest{ExpectedVersion: &unit.Version, Status: StatusActive}))(t)
	unit = must(f.service.AssignUnitZone(ctx, tn.owner, unit.ID, UnitZoneRequest{ExpectedVersion: &unit.Version, ZoneID: &zone.ID, OperatingMode: ModeFixed}))(t)

	// Retire clears the Zone, frees the charger (FIXED) and the van.
	unit = must(f.service.RetireUnit(ctx, tn.owner, unit.ID, StatusRequest{ExpectedVersion: &unit.Version, Reason: "Decommissioned van"}))(t)
	if unit.Status != StatusRetired || unit.Zone != nil || unit.RetiredAt == nil || len(unit.AllowedActions) != 0 {
		t.Fatalf("retired = %+v", unit)
	}
	if deploymentMode(t, f.database, charger2) != DeploymentFixed {
		t.Fatal("retired unit charger still MOBILE")
	}
	_, err = f.service.SetUnitStatus(ctx, tn.owner, unit.ID, StatusRequest{ExpectedVersion: &unit.Version, Status: StatusActive})
	wantCode(t, err, "unit_retired")
	must(f.service.CreateUnit(ctx, tn.owner, UnitRequest{Code: "COW-01", VehicleID: &vehicle.ID, ChargerID: &charger2, BatteryCapacityKWH: ptr(60.0)}))(t)

	history := must(f.service.ListUnitHistory(ctx, tn.owner, unit.ID, 100, ""))(t)
	changes := []string{}
	for _, item := range history.Items {
		changes = append(changes, item.Change)
	}
	want := "RETIRED,ZONE_ASSIGNED,STATUS_CHANGED,ZONE_UNASSIGNED,STATUS_CHANGED,ZONE_ASSIGNED,ZONE_ASSIGNED,UPDATED,CREATED"
	if strings.Join(changes, ",") != want {
		t.Fatalf("history = %s", strings.Join(changes, ","))
	}
	if history.Items[7].ChargerID != charger2 || history.Items[8].ChargerID != charger || *history.Items[7].Reason != "Charger fault" {
		t.Fatalf("pairing history = %+v", history.Items[7:])
	}
	_, err = f.service.GetUnit(ctx, other.owner, unit.ID)
	wantCode(t, err, "unit_not_found")
}

func TestConcurrentPairingPostgres(t *testing.T) {
	f := newFixture(t)
	tn := f.tenant(true)
	charger := f.charger(tn.cpo.ID)
	vehicles := []VehicleView{f.vehicle(tn, "WB09RC0001"), f.vehicle(tn, "WB09RC0002"), f.vehicle(tn, "WB09RC0003"), f.vehicle(tn, "WB09RC0004")}
	var wg sync.WaitGroup
	errs := make([]error, len(vehicles))
	for i := range vehicles {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = f.service.CreateUnit(ctx, tn.owner, UnitRequest{Code: "RACE-" + string(rune('A'+i)), VehicleID: &vehicles[i].ID, ChargerID: &charger, BatteryCapacityKWH: ptr(50.0)})
		}(i)
	}
	wg.Wait()
	wins := 0
	for _, err := range errs {
		if err == nil {
			wins++
		} else if code(err) != "charger_in_unit" {
			t.Fatalf("race error = %v", err)
		}
	}
	var live int64
	f.database.Model(&unitRow{}).Where("cpo_id = ? AND charger_id = ? AND status <> 'RETIRED'", tn.cpo.ID, charger).Count(&live)
	if wins != 1 || live != 1 {
		t.Fatalf("wins=%d live=%d", wins, live)
	}
}

func TestMobileChargerHubGuardPostgres(t *testing.T) {
	f := newFixture(t)
	tn := f.tenant(true)
	_, charger := f.unit(tn, "COW-HUB")
	hub := f.hub(tn.cpo.ID)
	box, err := security.NewSecretBox("cowfleet-test", []byte(strings.Repeat("m", 32)))
	if err != nil {
		t.Fatal(err)
	}
	cpoService := cpo.NewService(f.database, cmsmail.NewOutbox(box), false, "dummy.connection.url")
	_, err = cpoService.AssignChargerToHub(ctx, tn.owner, hub, charger)
	wantCode(t, err, "charger_mobile")
	_, err = cpoService.UpdateChargerCustomerVisibility(ctx, tn.owner, charger, cpo.UpdateChargerCustomerVisibilityRequest{CustomerVisible: true})
	if code(err) != "charger_hub_required" && code(err) != "charger_mobile" {
		t.Fatalf("visibility = %v", err)
	}
	// Database backstop against any other writer.
	if err := f.database.Exec(`UPDATE chargers SET hub_id = ? WHERE id = ?`, hub, charger).Error; err == nil {
		t.Fatal("MOBILE charger got a hub")
	}
	// A FIXED charger still moves to a hub as before.
	fixed := f.charger(tn.cpo.ID)
	if _, err := cpoService.AssignChargerToHub(ctx, tn.owner, hub, fixed); err != nil {
		t.Fatalf("fixed charger assign: %v", err)
	}
}

func TestFleetMigrationDownGuardAndChecksPostgres(t *testing.T) {
	f := newFixture(t)
	tn := f.tenant(true)
	unit, _ := f.unit(tn, "COW-DOWN")
	down, err := os.ReadFile("../../db/migrations/000088_cow_fleet_zones.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	tx := f.database.Begin()
	downErr := tx.Exec(string(down)).Error
	tx.Rollback()
	if downErr == nil || !strings.Contains(downErr.Error(), "000088 down refused") {
		t.Fatalf("down guard = %v", downErr)
	}
	// CHECKs hold against a buggy writer.
	if err := f.database.Exec(`UPDATE cow_units SET zone_id = NULL, operating_mode = 'FIXED' WHERE id = ?`, unit.ID).Error; err == nil {
		t.Fatal("mode without zone accepted")
	}
	if err := f.database.Exec(`UPDATE cow_units SET status = 'MAINTENANCE' WHERE id = ?`, unit.ID).Error; err == nil {
		t.Fatal("MAINTENANCE without reason accepted")
	}
	if err := f.database.Exec(`UPDATE cow_units SET status = 'RETIRED', status_reason = 'x' WHERE id = ?`, unit.ID).Error; err == nil {
		t.Fatal("RETIRED without retired_at accepted")
	}
	if err := f.database.Exec(`UPDATE chargers SET deployment_mode = 'FLOATING' WHERE cpo_id = ?`, tn.cpo.ID).Error; err == nil {
		t.Fatal("unknown deployment mode accepted")
	}
}
