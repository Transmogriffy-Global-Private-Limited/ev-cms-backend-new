package customerauth

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/walletsite"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowpricing"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpo"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/halops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/liveops"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// cowFixedFixture is a CPO with a normal hub charger (from the admission
// fixture) and a CoW Unit whose COW_ONLY charger stands in a FIXED Zone that
// uses the same GST profile and the same price, so hub and Zone starts can
// be compared one to one.
type cowFixedFixture struct {
	hub      chargingAdmissionFixture
	cow      chargingAdmissionFixture // same CPO, charger = the Unit's MOBILE charger
	owner    auth.Principal
	fleet    *cowfleet.Service
	pricing  *cowpricing.Service
	staff    *cpo.Service
	zone     cowfleet.ZoneView
	sheet    cowpricing.PriceSheetView
	unit     cowfleet.UnitView
	driverID uuid.UUID
	database *gorm.DB
}

const (
	cowZoneLatitude  = 22.5726
	cowZoneLongitude = 88.3639
)

func cowTestOwner(t *testing.T, database *gorm.DB, cpoID uuid.UUID) auth.Principal {
	t.Helper()
	now := time.Now().UTC()
	user := models.User{ID: uuid.New(), Email: uuid.NewString() + "@example.com", PasswordHash: "not-used", FullName: "CoW Fixed Owner",
		IsActive: true, IsVerified: true, PasswordChangedAt: now, CreatedAt: now, UpdatedAt: now}
	if err := database.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	membership := models.CPOMembership{ID: uuid.New(), CPOID: cpoID, UserID: user.ID, Role: constants.CPORoleOwner,
		Status: constants.MembershipStatusActive, CreatedAt: now, UpdatedAt: now}
	if err := database.Create(&membership).Error; err != nil {
		t.Fatal(err)
	}
	id, role := cpoID, constants.CPORoleOwner
	return auth.Principal{UserID: user.ID, Scope: constants.AuthScopeCPO, CPOID: &id, Role: &role}
}

func setCowEntitlement(t *testing.T, database *gorm.DB, cpoID, userID uuid.UUID, enabled bool) {
	t.Helper()
	if err := database.Exec(`INSERT INTO cpo_module_entitlements (cpo_id,module_key,enabled,version,reason,changed_by_user_id,changed_at)
        VALUES (?, 'cow', ?, 1, 'CoW Fixed test', ?, now())
        ON CONFLICT (cpo_id, module_key) DO UPDATE SET enabled = EXCLUDED.enabled, version = cpo_module_entitlements.version + 1`, cpoID, enabled, userID).Error; err != nil {
		t.Fatal(err)
	}
}

func newCowFixedFixture(t *testing.T, database *gorm.DB) *cowFixedFixture {
	t.Helper()
	ctx := context.Background()
	hub := newChargingAdmissionFixture(t, database)
	f := &cowFixedFixture{hub: hub, database: database, fleet: cowfleet.NewService(database), pricing: cowpricing.NewService(database)}
	f.owner = cowTestOwner(t, database, hub.cpo.ID)
	setCowEntitlement(t, database, hub.cpo.ID, f.owner.UserID, true)
	box, err := security.NewSecretBox("cow-fixed-test", []byte(strings.Repeat("m", 32)))
	if err != nil {
		t.Fatal(err)
	}
	f.staff = cpo.NewService(database, cmsmail.NewOutbox(box), false, "dummy.connection.url")

	var hubRow models.Hub
	if err := database.First(&hubRow, "id = ?", *hub.charger.HubID).Error; err != nil || hubRow.GSTID == nil {
		t.Fatalf("load hub GST: %v", err)
	}
	lat, lon, km := cowZoneLatitude, cowZoneLongitude, 2.0
	f.zone, err = f.fleet.CreateZone(ctx, f.owner, cowfleet.ZoneRequest{Name: "Salt Lake", CenterLatitude: &lat, CenterLongitude: &lon, RadiusKM: &km, State: "West Bengal", GSTID: hubRow.GSTID})
	if err != nil {
		t.Fatalf("create zone: %v", err)
	}
	price := decimal.RequireFromString("10")
	f.sheet, err = f.pricing.CreatePriceSheet(ctx, f.owner, f.zone.ID, cowpricing.CreatePriceSheetRequest{Channel: cowpricing.ChannelFixed,
		PriceVersionRequest: cowpricing.PriceVersionRequest{PriceType: "energy", PricePerUnit: &price}})
	if err != nil {
		t.Fatalf("create FIXED price sheet: %v", err)
	}

	now := time.Now().UTC()
	charger := models.Charger{ID: uuid.New(), CPOID: hub.cpo.ID, ChargerID: testsupport.ChargerPublicID(), OCPPIdentity: "cow-fixed-" + uuid.NewString(),
		Status: constants.ChargerStatusInactive, ChargerName: "Van charger", NumberOfConnectors: 8, UsageScope: constants.ChargerUsageCowOnly, CreatedAt: now, UpdatedAt: now}
	if err := database.Create(&charger).Error; err != nil {
		t.Fatalf("create CoW charger: %v", err)
	}
	vehicle, err := f.fleet.CreateVehicle(ctx, f.owner, cowfleet.VehicleRequest{RegistrationNumber: "WB02" + strings.ToUpper(uuid.NewString()[:6]), Make: "Tata", Model: "Ace EV"})
	if err != nil {
		t.Fatalf("create vehicle: %v", err)
	}
	battery := 60.0
	f.unit, err = f.fleet.CreateUnit(ctx, f.owner, cowfleet.UnitRequest{Code: "COW-FX", VehicleID: &vehicle.ID, ChargerID: &charger.ID, BatteryCapacityKWH: &battery})
	if err != nil {
		t.Fatalf("create unit: %v", err)
	}
	// The Unit has existed for a while, so a 40 minute old reading is valid.
	if err := database.Exec(`UPDATE cow_units SET created_at = created_at - interval '2 hours' WHERE id = ?`, f.unit.ID).Error; err != nil {
		t.Fatal(err)
	}
	f.unit, err = f.fleet.AssignUnitZone(ctx, f.owner, f.unit.ID, cowfleet.UnitZoneRequest{ExpectedVersion: &f.unit.Version, ZoneID: &f.zone.ID, OperatingMode: cowfleet.ModeFixed})
	if err != nil {
		t.Fatalf("assign unit zone: %v", err)
	}
	// The existing CPO charger status route switches the hubless MOBILE
	// charger on (a FIXED hubless charger still cannot be ACTIVE).
	if _, err := f.staff.UpdateChargerStatus(ctx, f.owner, charger.ID, cpo.UpdateChargerStatusRequest{Status: constants.ChargerStatusActive}); err != nil {
		t.Fatalf("activate MOBILE charger: %v", err)
	}
	if err := database.First(&charger, "id = ?", charger.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := database.Create(&models.HALChargerMapping{CMSChargerID: charger.ID, CPOID: hub.cpo.ID, ChargerOCPPIdentity: charger.OCPPIdentity, SyncState: "SYNCHRONIZED", CreatedAt: now, UpdatedAt: now}).Error; err != nil {
		t.Fatalf("CoW charger HAL mapping: %v", err)
	}
	f.cow = chargingAdmissionFixture{cpo: hub.cpo, charger: charger, firstPrincipal: hub.firstPrincipal, secondPrincipal: hub.secondPrincipal, database: database}
	f.cow.connector = f.cow.newConnector(t)
	return f
}

// driver inserts an ACTIVE Driver (approved application, ACTIVE roster) and,
// when onDuty, an open 8 hour shift.
func (f *cowFixedFixture) driver(t *testing.T, onDuty bool) uuid.UUID {
	t.Helper()
	now := time.Now().UTC()
	id, applicationID := uuid.New(), uuid.New()
	cpoID, owner := f.hub.cpo.ID, f.owner.UserID
	steps := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO cow_driver_accounts (id, cpo_id, email, password_hash, full_name, status, password_changed_at, created_at, updated_at)
            VALUES (?, ?, ?, 'not-used', 'Fixed Driver', 'ACTIVE', ?, ?, ?)`, []any{id, cpoID, "fixed-" + id.String() + "@example.com", now, now, now}},
		{`INSERT INTO cow_driver_applications (id, cpo_id, driver_id, attempt_no, status, version, legal_name,
            date_of_birth, phone, address_line1, city, state, pincode, emergency_contact_name, emergency_contact_phone,
            driving_experience_years, submitted_at, review_started_at, reviewer_user_id, decided_at, decided_by_user_id, created_at, updated_at)
          VALUES (?, ?, ?, 1, 'APPROVED', 4, 'Ravi Kumar', '1994-05-17', '+919800000001', '12 Park Street', 'Kolkata', 'West Bengal',
            '700016', 'Sita Kumar', '+919800000002', 6, ?, ?, ?, ?, ?, ?, ?)`, []any{applicationID, cpoID, id, now, now, owner, now, owner, now, now}},
		{`INSERT INTO cow_driver_workforce (cpo_id, driver_id, application_id, status, version, activated_at, activated_by_user_id, created_at, updated_at)
            VALUES (?, ?, ?, 'ACTIVE', 1, ?, ?, ?, ?)`, []any{cpoID, id, applicationID, now, owner, now, now}},
	}
	for _, step := range steps {
		if err := f.database.Exec(step.sql, step.args...).Error; err != nil {
			t.Fatalf("driver fixture: %v", err)
		}
	}
	if onDuty {
		f.startDuty(t, id)
	}
	return id
}

func (f *cowFixedFixture) startDuty(t *testing.T, driverID uuid.UUID) {
	t.Helper()
	now := time.Now().UTC()
	if err := f.database.Exec(`INSERT INTO cow_driver_duty_sessions (id, cpo_id, driver_id, started_at, max_end_at, created_at, updated_at)
        VALUES (?, ?, ?, ?, ?, ?, ?)`, uuid.New(), f.hub.cpo.ID, driverID, now, now.Add(8*time.Hour), now, now).Error; err != nil {
		t.Fatalf("start duty: %v", err)
	}
}

func (f *cowFixedFixture) position(t *testing.T, latitude, longitude float64, observedAt time.Time) {
	t.Helper()
	if _, err := f.fleet.RecordUnitTelemetry(context.Background(), f.owner, f.unit.ID, cowfleet.TelemetryRequest{ObservedAt: &observedAt, Latitude: &latitude, Longitude: &longitude}); err != nil {
		t.Fatalf("record unit position: %v", err)
	}
}

// battery records a battery-only reading (percent of the Unit's capacity)
// for the given Unit.
func (f *cowFixedFixture) battery(t *testing.T, unitID uuid.UUID, percent float64, observedAt time.Time) {
	t.Helper()
	if _, err := f.fleet.RecordUnitTelemetry(context.Background(), f.owner, unitID, cowfleet.TelemetryRequest{ObservedAt: &observedAt, BatteryPercent: &percent}); err != nil {
		t.Fatalf("record unit battery: %v", err)
	}
}

func cowFixedHAL(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch {
		case request.Method == http.MethodPut && strings.HasPrefix(request.URL.Path, "/v1/mappings/chargers/"):
			writer.WriteHeader(http.StatusNoContent)
		case request.Method == http.MethodPost && request.URL.Path == "/v1/remote-commands/start":
			var start struct {
				CMSCommandID uuid.UUID `json:"cms_command_id"`
			}
			_ = json.NewDecoder(request.Body).Decode(&start)
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"command": map[string]any{"hal_command_id": uuid.New(), "cms_command_id": start.CMSCommandID, "kind": "START", "state": "OCPP_ACCEPTED", "updated_at": time.Now().UTC()},
			})
		default:
			http.NotFound(writer, request)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func cowFixedService(t *testing.T, database *gorm.DB, halURL string) *Service {
	t.Helper()
	service, err := NewService(database, config.Auth{}, false, nil, nil)
	if err != nil {
		t.Fatalf("create customer service: %v", err)
	}
	hal := config.HAL{BaseURL: halURL, CMSBearerToken: "test", MeterStaleAfter: time.Minute, ConnectionStaleAfter: 15 * time.Minute}
	service.WithHALOperations(halops.New(database, hal), liveops.New(database, hal), hal)
	return service
}

func openCowFixedDatabase(t *testing.T) *gorm.DB {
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
	return gormDB
}

func wantStartCode(t *testing.T, err error, status int, code string) {
	t.Helper()
	apiError, ok := err.(*APIError)
	if !ok || apiError.Status != status || apiError.Code != code {
		t.Fatalf("error=%v, want %d %s", err, status, code)
	}
}

func TestCowFixedChargingWithPostgreSQL(t *testing.T) {
	database := openCowFixedDatabase(t)
	ctx := context.Background()
	f := newCowFixedFixture(t, database)
	service := cowFixedService(t, database, cowFixedHAL(t).URL)
	customer := f.hub.firstPrincipal
	setChargingAdmissionProjection(t, database, f.cow, f.cow.connector.ID, "ONLINE", "Available", time.Now().UTC())
	request := ChargingStartRequest{ChargerID: f.cow.charger.ChargerID, ConnectorID: f.cow.connector.ID}
	lookup := func(wantReason string) CustomerCowChargerView {
		t.Helper()
		view, err := service.GetCustomerCowCharger(ctx, customer, strings.ToUpper(f.cow.charger.ChargerID))
		if err != nil {
			t.Fatalf("CoW charger lookup: %v", err)
		}
		if view.ChargeabilityReason != wantReason || view.CanCharge != (wantReason == chargeabilityAvailable) {
			t.Fatalf("lookup chargeability = %v/%s, want %s", view.CanCharge, view.ChargeabilityReason, wantReason)
		}
		return view
	}
	notReady := func(reason string) {
		t.Helper()
		before := chargingAdmissionSideEffects(t, database, f.hub.cpo.ID)
		_, err := service.StartCharging(ctx, customer, request, uuid.NewString())
		wantStartCode(t, err, http.StatusConflict, "cow_unit_not_available")
		if message := err.(*APIError).Message; !strings.Contains(message, reason) {
			t.Fatalf("not-ready message %q does not name %s", message, reason)
		}
		if after := chargingAdmissionSideEffects(t, database, f.hub.cpo.ID); after != before {
			t.Fatalf("refused CoW start left side effects: %v -> %v", before, after)
		}
		lookup(reason)
	}

	// The CoW charger is invisible to the hub network and to customers
	// without CoW: the same 404 as an unknown charger.
	if _, err := service.GetCustomerCharger(ctx, customer, f.cow.charger.ChargerID); apiErrorCode(err) != "charger_not_found" {
		t.Fatalf("hub network lookup of CoW charger: %v", err)
	}
	setCowEntitlement(t, database, f.hub.cpo.ID, f.owner.UserID, false)
	_, err := service.StartCharging(ctx, customer, request, uuid.NewString())
	wantStartCode(t, err, http.StatusNotFound, "charger_not_found")
	if _, err := service.GetCustomerCowCharger(ctx, customer, f.cow.charger.ChargerID); apiErrorCode(err) != "charger_not_found" {
		t.Fatalf("CoW lookup with CoW off: %v", err)
	}
	setCowEntitlement(t, database, f.hub.cpo.ID, f.owner.UserID, true)
	if _, err := service.GetCustomerCowCharger(ctx, customer, "zz!"); apiErrorCode(err) != "invalid_charger_id" {
		t.Fatalf("bad id: %v", err)
	}
	if _, err := service.GetCustomerCowCharger(ctx, customer, f.hub.charger.ChargerID); apiErrorCode(err) != "charger_not_found" {
		t.Fatalf("CoW lookup of a hub charger: %v", err)
	}

	// Every rule in order: Driver, duty, position present, fresh, inside.
	notReady(cowfleet.FixedReasonNoDriverAssigned)
	view := lookup(cowfleet.FixedReasonNoDriverAssigned)
	if view.Price.Status != customerPriceAvailable || view.Price.PricePerUnit != "10.0000" || view.Price.GST == nil || view.Price.GST.SGSTRate != "9.00" ||
		view.Zone == nil || view.Zone.ID != f.zone.ID || view.Unit.Code != "COW-FX" || view.Position != nil || len(view.Connectors) != 1 || view.Charge != nil {
		t.Fatalf("lookup view = %+v", view)
	}
	f.driverID = f.driver(t, false)
	if _, err := f.fleet.AssignUnitDriver(ctx, f.owner, f.unit.ID, cowfleet.AssignDriverRequest{DriverID: &f.driverID}); err != nil {
		t.Fatalf("assign driver: %v", err)
	}
	notReady(cowfleet.FixedReasonDriverNotOnDuty)
	f.startDuty(t, f.driverID)
	notReady(cowfleet.FixedReasonPositionMissing)
	f.position(t, cowZoneLatitude, cowZoneLongitude, time.Now().UTC().Add(-40*time.Minute))
	notReady(cowfleet.FixedReasonPositionStale)
	f.position(t, cowZoneLatitude+0.05, cowZoneLongitude, time.Now().UTC()) // ~5.6 km north, Zone radius 2 km
	notReady(cowfleet.FixedReasonUnitOutsideZone)
	view = lookup(cowfleet.FixedReasonUnitOutsideZone)
	if view.Position == nil || view.Position.InsideZone || view.Position.Stale {
		t.Fatalf("outside position view = %+v", view.Position)
	}
	f.position(t, cowZoneLatitude+0.005, cowZoneLongitude, time.Now().UTC()) // ~560 m from the center
	// A stale battery reading shows "charge not updated" (no numbers) and
	// does not block the start: the FIXED start gate ignores the battery.
	f.battery(t, f.unit.ID, 50, time.Now().UTC().Add(-40*time.Minute))
	view = lookup(chargeabilityAvailable)
	if view.Position == nil || !view.Position.InsideZone || view.Connectors[0].ChargeabilityReason != chargeabilityAvailable {
		t.Fatalf("ready view = %+v", view)
	}
	if view.Charge == nil || !view.Charge.Stale || view.Charge.UsableKWH != nil || view.Charge.Percent != nil || view.Charge.ObservedAt.IsZero() {
		t.Fatalf("stale charge view = %+v", view.Charge)
	}

	// A ready Unit charges like a hub charger, priced and taxed by the Zone.
	started, err := service.StartCharging(ctx, customer, request, uuid.NewString())
	if err != nil || started.Status != constants.StartIntentStatusProtocolAcknowledged {
		t.Fatalf("CoW Fixed start = %+v, %v", started, err)
	}
	var intent models.ChargingStartIntent
	if err := database.First(&intent, "id = ?", started.StartIntentID).Error; err != nil {
		t.Fatal(err)
	}
	var tariffIsNull bool
	if err := database.Raw(`SELECT tariff_id IS NULL FROM charging_start_intents WHERE id = ?`, intent.ID).Scan(&tariffIsNull).Error; err != nil || !tariffIsNull {
		t.Fatalf("COW_ZONE intent tariff_id is not NULL (err %v)", err)
	}
	if intent.ChargingSiteKind != "COW_ZONE" || intent.CowUnitID == nil || *intent.CowUnitID != f.unit.ID || intent.CowZoneID == nil || *intent.CowZoneID != f.zone.ID ||
		intent.CowPriceSheetID == nil || *intent.CowPriceSheetID != f.sheet.ID || intent.CowPriceVersion == nil || *intent.CowPriceVersion != 1 || intent.ServiceLocationSnapshot == nil {
		t.Fatalf("COW_ZONE intent evidence = %+v", intent)
	}
	if intent.TariffSnapshot["price_per_unit"] != "10" || intent.TariffSnapshot["price_type"] != "energy" || intent.TariffSnapshot["units"] != "kwh" ||
		intent.TariffSnapshot["source"] != "COW_ZONE" || intent.TariffSnapshot["tariff_id"] != nil {
		t.Fatalf("COW_ZONE tariff snapshot = %#v", intent.TariffSnapshot)
	}
	if intent.TaxSnapshot["cow_zone_id"] != f.zone.ID.String() || intent.TaxSnapshot["sgst_rate"] != "9" || intent.TaxSnapshot["hub_id"] != nil {
		t.Fatalf("COW_ZONE tax snapshot = %#v", intent.TaxSnapshot)
	}
	location := *intent.ServiceLocationSnapshot
	if location["unit_code"] != "COW-FX" || location["zone_name"] != "Salt Lake" || location["zone_state"] != "West Bengal" || location["latitude"] == nil {
		t.Fatalf("service location = %#v", location)
	}
	replay, err := service.StartCharging(ctx, customer, request, uuid.NewString())
	if err != nil || replay.StartIntentID != started.StartIntentID {
		t.Fatalf("same-customer replay = %+v, %v", replay, err)
	}

	// A hub start in the same CPO still has no CoW evidence at all.
	setChargingAdmissionProjection(t, database, f.hub, f.hub.connector.ID, "ONLINE", "Available", time.Now().UTC())
	hubStart, err := service.StartCharging(ctx, f.hub.secondPrincipal, ChargingStartRequest{ChargerID: f.hub.charger.ChargerID, ConnectorID: f.hub.connector.ID}, uuid.NewString())
	if err != nil {
		t.Fatalf("hub start: %v", err)
	}
	var hubIntent models.ChargingStartIntent
	if err := database.First(&hubIntent, "id = ?", hubStart.StartIntentID).Error; err != nil {
		t.Fatal(err)
	}
	if hubIntent.ChargingSiteKind != "HUB" || hubIntent.TariffID == uuid.Nil || hubIntent.CowUnitID != nil || hubIntent.ServiceLocationSnapshot != nil || hubIntent.TaxSnapshot["hub_id"] == nil {
		t.Fatalf("hub intent changed shape: %+v", hubIntent)
	}

	// Maintenance and duty end stop new starts.
	second := f.cow.newConnector(t)
	setChargingAdmissionProjection(t, database, f.cow, second.ID, "ONLINE", "Available", time.Now().UTC())
	request.ConnectorID = second.ID
	customer = f.hub.secondPrincipal
	if err := database.Exec(`UPDATE cow_driver_duty_sessions SET ended_at = now(), end_reason = 'DRIVER' WHERE driver_id = ? AND ended_at IS NULL`, f.driverID).Error; err != nil {
		t.Fatal(err)
	}
	notReady(cowfleet.FixedReasonDriverNotOnDuty)
	f.startDuty(t, f.driverID)
	unit, err := f.fleet.GetUnit(ctx, f.owner, f.unit.ID)
	if err != nil {
		t.Fatal(err)
	}
	// ADR 0018 rule 2: MAINTENANCE is refused while the earlier start is open,
	// and the refusal leaves that start alone.
	if _, err := f.fleet.SetUnitStatus(ctx, f.owner, f.unit.ID, cowfleet.StatusRequest{ExpectedVersion: &unit.Version, Status: "MAINTENANCE", Reason: "Tyre change"}); !isFleetError(err, cowfleet.ErrCodeUnitBusy) {
		t.Fatalf("unit maintenance during an open start = %v, want %s", err, cowfleet.ErrCodeUnitBusy)
	}
	var openIntent models.ChargingStartIntent
	if err := database.First(&openIntent, "id = ?", started.StartIntentID).Error; err != nil || openIntent.Status != constants.StartIntentStatusProtocolAcknowledged {
		t.Fatalf("earlier start touched by refused maintenance: %+v %v", openIntent, err)
	}
	if err := database.Exec(`UPDATE charging_start_intents SET status = 'EXPIRED' WHERE id = ?`, started.StartIntentID).Error; err != nil {
		t.Fatalf("finish earlier start: %v", err)
	}
	if _, err := f.fleet.SetUnitStatus(ctx, f.owner, f.unit.ID, cowfleet.StatusRequest{ExpectedVersion: &unit.Version, Status: "MAINTENANCE", Reason: "Tyre change"}); err != nil {
		t.Fatalf("unit maintenance: %v", err)
	}
	notReady(cowfleet.FixedReasonUnitNotActive)

	// Once the charge runs, a wallet row for it is tagged COW_FIXED in the
	// Zone (no hub, no booking); a row with no charge or booking has no tag.
	// (The earlier start is put back to acknowledged so HAL's start fact lands.)
	if err := database.Exec(`UPDATE charging_start_intents SET status = ? WHERE id = ?`, constants.StartIntentStatusProtocolAcknowledged, intent.ID).Error; err != nil {
		t.Fatal(err)
	}
	_, fixedCommand, _ := loadStartAttempt(t, database, intent.ID)
	fixedTransaction := uuid.New()
	if err := service.MaterializeAuthoritativeStart(ctx, halops.StartEvidence{HALTransactionID: fixedTransaction, HALCommandID: *fixedCommand.HALCommandID,
		CMSCommandID: fixedCommand.CMSCommandID, CMSStartIntentID: intent.ID, CPOID: f.hub.cpo.ID, CMSChargerID: f.cow.charger.ID, CMSConnectorID: f.cow.connector.ID,
		ChargerOCPPIdentity: f.cow.charger.OCPPIdentity, OCPPConnectorNumber: f.cow.connector.ConnectorNumber, OCPPTransactionID: 9101, MeterStartWh: 100,
		ActualStartedAt: time.Now().UTC().Add(-time.Minute).Truncate(time.Second)}); err != nil {
		t.Fatalf("materialize CoW Fixed start: %v", err)
	}
	var fixedSession models.ChargingSession
	if err := database.First(&fixedSession, "hal_transaction_id = ?", fixedTransaction).Error; err != nil {
		t.Fatal(err)
	}
	chargeRow, topUpRow := uuid.New(), uuid.New()
	tags, err := walletsite.Tags(database, f.hub.cpo.ID, []walletsite.Ref{{ID: chargeRow, SessionID: &fixedSession.ID}, {ID: topUpRow}})
	if err != nil {
		t.Fatal(err)
	}
	if site, ok := tags[chargeRow]; !ok || site.Kind != walletsite.KindCowFixed || site.ZoneID == nil || *site.ZoneID != f.zone.ID ||
		site.ZoneName == nil || *site.ZoneName != "Salt Lake" || site.HubID != nil || site.BookingID != nil {
		t.Fatalf("CoW Fixed site = %+v", tags)
	}
	if _, ok := tags[topUpRow]; ok || len(tags) != 1 {
		t.Fatalf("untagged row got a site: %+v", tags)
	}
	// Another CPO never sees this charge's site.
	if other, err := walletsite.Tags(database, uuid.New(), []walletsite.Ref{{ID: chargeRow, SessionID: &fixedSession.ID}}); err != nil || len(other) != 0 {
		t.Fatalf("other CPO tags = %+v %v", other, err)
	}

	// Once a Zone priced a start, migration 000093 DOWN refuses to run.
	down, err := os.ReadFile("../../db/migrations/000093_cow_fixed_charging.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	tx := database.Begin()
	defer tx.Rollback()
	if downErr := tx.Exec(string(down)).Error; downErr == nil || !strings.Contains(downErr.Error(), "000093 down refused") {
		t.Fatalf("000093 down after a CoW Fixed start = %v, want refusal", downErr)
	}

}

// TestCowFixedChargingMatrixMatchesHubWithPostgreSQL proves the CoW Fixed
// limit/billing matrix is the hub one: for every billing basis and every
// customer limit type, a Zone start and a hub start with the same price and
// GST and the same wallet freeze identical limits and hold the same amount
// (or refuse with the same code).
func TestCowFixedChargingMatrixMatchesHubWithPostgreSQL(t *testing.T) {
	database := openCowFixedDatabase(t)
	ctx := context.Background()
	f := newCowFixedFixture(t, database)
	service := cowFixedService(t, database, cowFixedHAL(t).URL)
	f.driverID = f.driver(t, true)
	if _, err := f.fleet.AssignUnitDriver(ctx, f.owner, f.unit.ID, cowfleet.AssignDriverRequest{DriverID: &f.driverID}); err != nil {
		t.Fatalf("assign driver: %v", err)
	}
	f.position(t, cowZoneLatitude, cowZoneLongitude, time.Now().UTC())

	energy, duration, amount := decimal.RequireFromString("5"), int64(30), decimal.RequireFromString("100")
	limits := map[string]*ChargingLimitRequest{
		"AUTO":   nil,
		"ENERGY": {Type: constants.ChargingLimitTypeEnergy, EnergyKWh: &energy},
		"TIME":   {Type: constants.ChargingLimitTypeTime, DurationMinutes: &duration},
		"MONEY":  {Type: constants.ChargingLimitTypeMoney, Amount: &amount},
	}
	type frozen struct {
		code                                  string
		limitType                             constants.ChargingLimitType
		requested                             string
		energyWh, durationSeconds             int64
		energySource, durationSource, holdAmt string
		priceType, price                      string
	}
	start := func(fixture chargingAdmissionFixture, limit *ChargingLimitRequest) frozen {
		t.Helper()
		principal := createChargingAdmissionCustomer(t, database, fixture.cpo.ID, time.Now().UTC())
		connector := fixture.newConnector(t)
		setChargingAdmissionProjection(t, database, fixture, connector.ID, "ONLINE", "Available", time.Now().UTC())
		response, err := service.StartCharging(ctx, principal, ChargingStartRequest{ChargerID: fixture.charger.ChargerID, ConnectorID: connector.ID, Limit: limit}, uuid.NewString())
		if err != nil {
			return frozen{code: apiErrorCode(err)}
		}
		var intent models.ChargingStartIntent
		if err := database.First(&intent, "id = ?", response.StartIntentID).Error; err != nil {
			t.Fatal(err)
		}
		var hold models.WalletHold
		if err := database.First(&hold, "start_intent_id = ?", intent.ID).Error; err != nil {
			t.Fatal(err)
		}
		requested := ""
		if intent.RequestedLimitValue != nil {
			requested = intent.RequestedLimitValue.String()
		}
		return frozen{limitType: intent.LimitType, requested: requested, energyWh: intent.EnergyLimitWh, durationSeconds: intent.MaxDurationSeconds,
			energySource: string(intent.EnergyLimitSource), durationSource: string(intent.DurationLimitSource), holdAmt: hold.Amount.String(),
			priceType: snapshotString(intent.TariffSnapshot, "price_type", ""), price: snapshotString(intent.TariffSnapshot, "price_per_unit", "")}
	}

	started := 0
	for _, basis := range []struct {
		priceType constants.PriceType
		units     *constants.Unit
		price     string
	}{
		{constants.PriceTypeEnergy, ptrUnit(constants.UnitKWh), "12"},
		{constants.PriceTypeTime, ptrUnit(constants.UnitMinutes), "3"},
		{constants.PriceTypeSession, nil, "150"},
	} {
		// Same price and basis on the hub root tariff and the Zone FIXED sheet.
		if err := database.Model(&models.Tariff{}).Where("cpo_id = ? AND hub_id = ?", f.hub.cpo.ID, *f.hub.charger.HubID).
			Updates(map[string]any{"price_type": basis.priceType, "units": basis.units, "price_per_unit": decimal.RequireFromString(basis.price)}).Error; err != nil {
			t.Fatalf("set hub tariff basis: %v", err)
		}
		price := decimal.RequireFromString(basis.price)
		sheet, err := f.pricing.PublishPriceVersion(ctx, f.owner, f.sheet.ID, cowpricing.PublishPriceVersionRequest{ExpectedVersion: &f.sheet.Version,
			PriceVersionRequest: cowpricing.PriceVersionRequest{PriceType: string(basis.priceType), PricePerUnit: &price}})
		if err != nil {
			t.Fatalf("publish Zone price %s: %v", basis.priceType, err)
		}
		f.sheet = sheet
		time.Sleep(5 * time.Millisecond) // the new version's effective_from is strictly in the past
		for name, limit := range limits {
			hub, cow := start(f.hub, limit), start(f.cow, limit)
			if hub != cow {
				t.Fatalf("%s/%s: hub %+v != CoW Fixed %+v", basis.priceType, name, hub, cow)
			}
			if hub.code == "" {
				started++
			}
			if hub.code == "" && (hub.priceType != string(basis.priceType) || hub.price != basis.price) {
				t.Fatalf("%s/%s: started on the wrong price %+v", basis.priceType, name, hub)
			}
		}
	}
	if started < 6 {
		t.Fatalf("only %d of 12 matrix cells started; the comparison proves too little", started)
	}
}

func ptrUnit(value constants.Unit) *constants.Unit { return &value }

// TestMobileChargerActiveRulesWithPostgreSQL: a MOBILE charger may be ACTIVE
// without a hub; when its Unit is retired it returns to FIXED and is switched
// INACTIVE; a hubless FIXED charger still cannot be made ACTIVE.
func TestMobileChargerActiveRulesWithPostgreSQL(t *testing.T) {
	database := openCowFixedDatabase(t)
	ctx := context.Background()
	f := newCowFixedFixture(t, database)
	var status string
	if err := database.Raw(`SELECT status FROM chargers WHERE id = ?`, f.cow.charger.ID).Scan(&status).Error; err != nil || status != "ACTIVE" {
		t.Fatalf("MOBILE charger status = %s (%v)", status, err)
	}
	unit, err := f.fleet.GetUnit(ctx, f.owner, f.unit.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.fleet.RetireUnit(ctx, f.owner, f.unit.ID, cowfleet.StatusRequest{ExpectedVersion: &unit.Version, Reason: "Van sold"}); err != nil {
		t.Fatalf("retire unit: %v", err)
	}
	var row struct {
		Status         string
		DeploymentMode string
	}
	if err := database.Raw(`SELECT status, deployment_mode FROM chargers WHERE id = ?`, f.cow.charger.ID).Scan(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.Status != "INACTIVE" || row.DeploymentMode != "FIXED" {
		t.Fatalf("charger after retire = %+v, want INACTIVE FIXED", row)
	}
	_, err = f.staff.UpdateChargerStatus(ctx, f.owner, f.cow.charger.ID, cpo.UpdateChargerStatusRequest{Status: constants.ChargerStatusActive})
	if apiErr, ok := err.(*auth.APIError); !ok || apiErr.Code != "charger_hub_required" {
		t.Fatalf("activate hubless FIXED charger: %v", err)
	}
	if err := database.Exec(`UPDATE chargers SET status = 'ACTIVE' WHERE id = ?`, f.cow.charger.ID).Error; err == nil {
		t.Fatal("database let a hubless FIXED charger become ACTIVE")
	}
}

// isFleetError reports whether err is the cowfleet (auth.APIError) error code.
func isFleetError(err error, code string) bool {
	var apiErr *auth.APIError
	return errors.As(err, &apiErr) && apiErr.Code == code
}
