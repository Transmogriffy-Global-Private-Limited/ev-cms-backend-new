package roaming

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowpricing"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/maps"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

var bg = context.Background()

// The test Zone: centre in Kolkata, 10 km circle.
const (
	zoneLat = 22.5726
	zoneLng = 88.3639
)

type fixture struct {
	t         *testing.T
	database  *gorm.DB
	fleet     *cowfleet.Service
	pricing   *cowpricing.Service
	customers *customerauth.Service
	maps      *maps.Service
	cpo       models.CPO
	owner     auth.Principal
	gst       uuid.UUID
	zone      cowfleet.ZoneView
	mu        sync.Mutex
	vans      int
}

func amount(value string) *decimal.Decimal { v := decimal.RequireFromString(value); return &v }

func newFixture(t *testing.T) *fixture {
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
	customers, err := customerauth.NewService(gormDB, config.Auth{}, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	plug := maps.NewService(gormDB, maps.DefaultRegistry(), config.Maps{RequestTimeout: 5 * time.Second}, nil)
	if err := plug.Refresh(bg); err != nil {
		t.Fatalf("maps refresh: %v", err)
	}
	f := &fixture{t: t, database: gormDB, fleet: cowfleet.NewService(gormDB), pricing: cowpricing.NewService(gormDB), customers: customers, maps: plug}
	now := time.Now().UTC()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")
	f.cpo = models.CPO{
		ID: uuid.New(), Slug: "roaming-" + suffix, BusinessName: "Roaming CPO",
		CompanyType: constants.CPOCompanyTypeCompany, Status: constants.CPOStatusActive,
		GSTIN: testsupport.ValidGSTIN("19"), Address: "1 Test Road", City: "Kolkata",
		State: "West Bengal", Pincode: "700001", StatusReason: "Roaming fixture", StatusChangedAt: now,
		AppID: "cpo_dummy_" + suffix, AppIDMode: constants.CPOAppIDModeDummy, AppIDUpdatedAt: now, CreatedAt: now, UpdatedAt: now,
	}
	f.must(f.database.Create(&f.cpo).Error)
	user := models.User{ID: uuid.New(), Email: uuid.NewString() + "@example.com", PasswordHash: "not-used", FullName: "Roaming Owner",
		IsActive: true, IsVerified: true, PasswordChangedAt: now, CreatedAt: now, UpdatedAt: now}
	f.must(f.database.Create(&user).Error)
	f.must(f.database.Create(&models.CPOMembership{ID: uuid.New(), CPOID: f.cpo.ID, UserID: user.ID, Role: constants.CPORoleOwner,
		Status: constants.MembershipStatusActive, CreatedAt: now, UpdatedAt: now}).Error)
	cpoID, role := f.cpo.ID, constants.CPORoleOwner
	f.owner = auth.Principal{UserID: user.ID, Scope: constants.AuthScopeCPO, CPOID: &cpoID, Role: &role}
	f.exec(`INSERT INTO cpo_module_entitlements (cpo_id,module_key,enabled,version,reason,changed_by_user_id,changed_at)
        VALUES (?, 'cow', true, 1, 'Roaming test', ?, ?)`, f.cpo.ID, user.ID, now)
	f.gst = uuid.New()
	f.exec(`INSERT INTO gsts (id, cpo_id, name, state, sgst_rate, cgst_rate, igst_rate, is_active) VALUES (?, ?, 'Roaming GST', 'West Bengal', 9, 9, 0, true)`, f.gst, f.cpo.ID)
	f.zone = f.newZone("Central", zoneLat, zoneLng, 10)
	return f
}

func (f *fixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatalf("fixture: %v", err)
	}
}

func (f *fixture) exec(sql string, args ...any) {
	f.t.Helper()
	if err := f.database.Exec(sql, args...).Error; err != nil {
		f.t.Fatalf("%s: %v", sql, err)
	}
}

// newZone makes a Zone that sells ROAMING: price 20 per kWh, F = 60 + 40,
// slabs 0-3 km min 100, 3-8 km min 150, 8-15 km min 250; Roaming policy with
// B = 50 (CPO-wide, made once).
func (f *fixture) newZone(name string, lat, lng, km float64) cowfleet.ZoneView {
	f.t.Helper()
	zone, err := f.fleet.CreateZone(bg, f.owner, cowfleet.ZoneRequest{Name: name, CenterLatitude: &lat, CenterLongitude: &lng, RadiusKM: &km, State: "West Bengal", GSTID: &f.gst})
	f.must(err)
	ptr := func(v float64) *float64 { return &v }
	_, err = f.pricing.CreatePriceSheet(bg, f.owner, zone.ID, cowpricing.CreatePriceSheetRequest{Channel: cowpricing.ChannelRoaming,
		PriceVersionRequest: cowpricing.PriceVersionRequest{PriceType: "energy", PricePerUnit: amount("20"), TransportFee: amount("60"), VisitFee: amount("40"),
			Slabs: []cowpricing.SlabRequest{
				{FromKM: ptr(0), ToKM: ptr(3), MinimumCharge: amount("100")},
				{FromKM: ptr(3), ToKM: ptr(8), MinimumCharge: amount("150")},
				{FromKM: ptr(8), ToKM: ptr(15), MinimumCharge: amount("250")},
			}}})
	f.must(err)
	if _, err := f.pricing.GetCPORoamingPolicy(bg, f.owner); err != nil {
		wait, geofence, yes := 15, 150, true
		_, err = f.pricing.PutCPORoamingPolicy(bg, f.owner, cowpricing.RoamingPolicyRequest{NoShowWaitMinutes: &wait, ArrivalGeofenceMeters: &geofence,
			SafetyBufferAmount: amount("50"), EnRouteCancelChargesVisitFees: &yes, NoShowChargesVisitFees: &yes})
		f.must(err)
	}
	// Prices take effect at the pricing service's now: step past it.
	time.Sleep(5 * time.Millisecond)
	return zone
}

type testVan struct {
	unitID   uuid.UUID
	code     string
	driverID uuid.UUID
	charger  uuid.UUID
}

// van makes a ROAMING van in the Zone with an on-duty Driver and a fresh
// position and battery reading (kWh).
func (f *fixture) van(zoneID uuid.UUID, lat, lng, batteryKWh float64) testVan {
	f.t.Helper()
	f.mu.Lock()
	f.vans++
	code := fmt.Sprintf("VAN-%02d", f.vans)
	f.mu.Unlock()
	now := time.Now().UTC()
	vehicle, err := f.fleet.CreateVehicle(bg, f.owner, cowfleet.VehicleRequest{RegistrationNumber: "WB" + strings.ToUpper(uuid.NewString()[:8]), Make: "Tata", Model: "Ace EV"})
	f.must(err)
	charger := uuid.New()
	f.exec(`INSERT INTO chargers (id, cpo_id, charger_id, ocpp_identity, status, charger_name, max_power_kw) VALUES (?, ?, ?, ?, 'INACTIVE', 'Van charger', 30)`,
		charger, f.cpo.ID, testsupport.ChargerPublicID(), "OCPP-"+charger.String())
	f.exec(`INSERT INTO connectors (cpo_id, charger_id, connector_number, connector_type) VALUES (?, ?, 1, 'CCS2')`, f.cpo.ID, charger)
	f.link(charger, "ONLINE", now)
	capacity := 100.0
	unit, err := f.fleet.CreateUnit(bg, f.owner, cowfleet.UnitRequest{Code: code, VehicleID: &vehicle.ID, ChargerID: &charger, BatteryCapacityKWH: &capacity})
	f.must(err)
	f.exec(`UPDATE cow_units SET created_at = created_at - interval '2 hours' WHERE id = ?`, unit.ID)
	unit, err = f.fleet.AssignUnitZone(bg, f.owner, unit.ID, cowfleet.UnitZoneRequest{ExpectedVersion: &unit.Version, ZoneID: &zoneID, OperatingMode: cowfleet.ModeRoaming})
	f.must(err)
	driver := f.driver(true)
	_, err = f.fleet.AssignUnitDriver(bg, f.owner, unit.ID, cowfleet.AssignDriverRequest{DriverID: &driver})
	f.must(err)
	f.reading(unit.ID, lat, lng, batteryKWh, now)
	return testVan{unitID: unit.ID, code: code, driverID: driver, charger: charger}
}

// link reports a charger's connection the way the gateway's facts are saved:
// the newest state, and one history row for the change.
func (f *fixture) link(charger uuid.UUID, state string, at time.Time) {
	f.t.Helper()
	f.exec(`INSERT INTO hal_charger_runtime (cms_charger_id, cpo_id, connection_state, connection_generation, connection_sequence, observed_at) VALUES (?, ?, ?, 1, 1, ?)
        ON CONFLICT (cms_charger_id) DO UPDATE SET connection_state = excluded.connection_state, connection_sequence = hal_charger_runtime.connection_sequence + 1, observed_at = excluded.observed_at`,
		charger, f.cpo.ID, state, at)
	f.exec(`INSERT INTO charger_connection_history (cpo_id, charger_id, connection_state, connection_generation, connection_sequence, observed_at, recorded_at)
        SELECT cpo_id, cms_charger_id, connection_state, 1, connection_sequence, observed_at, observed_at FROM hal_charger_runtime WHERE cms_charger_id = ?`, charger)
}

func (f *fixture) reading(unitID uuid.UUID, lat, lng, batteryKWh float64, at time.Time) {
	f.t.Helper()
	_, err := f.fleet.RecordUnitTelemetry(bg, f.owner, unitID, cowfleet.TelemetryRequest{ObservedAt: &at, Latitude: &lat, Longitude: &lng, BatteryKWH: &batteryKWh})
	f.must(err)
}

// driver inserts an ACTIVE Driver on the roster, on shift when onDuty.
func (f *fixture) driver(onDuty bool) uuid.UUID {
	f.t.Helper()
	now := time.Now().UTC()
	id, applicationID := uuid.New(), uuid.New()
	f.exec(`INSERT INTO cow_driver_accounts (id, cpo_id, email, password_hash, full_name, phone, status, password_changed_at, created_at, updated_at)
        VALUES (?, ?, ?, 'not-used', 'Ravi Kumar', '+919800000001', 'ACTIVE', ?, ?, ?)`, id, f.cpo.ID, "drv-"+id.String()+"@example.com", now, now, now)
	f.exec(`INSERT INTO cow_driver_applications (id, cpo_id, driver_id, attempt_no, status, version, legal_name,
            date_of_birth, phone, address_line1, city, state, pincode, emergency_contact_name, emergency_contact_phone,
            driving_experience_years, submitted_at, review_started_at, reviewer_user_id, decided_at, decided_by_user_id, created_at, updated_at)
          VALUES (?, ?, ?, 1, 'APPROVED', 4, 'Ravi Kumar', '1994-05-17', '+919800000001', '12 Park Street', 'Kolkata', 'West Bengal',
            '700016', 'Sita Kumar', '+919800000002', 6, ?, ?, ?, ?, ?, ?, ?)`, applicationID, f.cpo.ID, id, now, now, f.owner.UserID, now, f.owner.UserID, now, now)
	f.exec(`INSERT INTO cow_driver_workforce (cpo_id, driver_id, application_id, status, version, activated_at, activated_by_user_id, created_at, updated_at)
        VALUES (?, ?, ?, 'ACTIVE', 1, ?, ?, ?, ?)`, f.cpo.ID, id, applicationID, now, f.owner.UserID, now, now)
	if onDuty {
		f.exec(`INSERT INTO cow_driver_duty_sessions (id, cpo_id, driver_id, started_at, max_end_at, created_at, updated_at)
            VALUES (?, ?, ?, ?, ?, ?, ?)`, uuid.New(), f.cpo.ID, id, now, now.Add(8*time.Hour), now, now)
	}
	return id
}

// customer makes a CoW customer with a wallet balance and a saved car
// (60 kWh, CCS2) and a saved address with a pin near the Zone centre.
func (f *fixture) customer(balance string) testCustomer {
	f.t.Helper()
	now := time.Now().UTC()
	phone := "+919811111111"
	customer := models.Customer{ID: uuid.New(), CPOID: f.cpo.ID, Email: "cust-" + uuid.NewString() + "@example.com", PasswordHash: "x",
		FullName: "Asha Sen", Phone: &phone, IsVerified: true, PasswordChangedAt: now, Status: constants.CustomerStatusActive, CreatedAt: now, UpdatedAt: now}
	f.must(f.database.Create(&customer).Error)
	wallet := models.Wallet{ID: uuid.New(), CPOID: f.cpo.ID, CustomerID: customer.ID, Balance: decimal.RequireFromString(balance), Currency: "INR", CreatedAt: now, UpdatedAt: now}
	f.must(f.database.Create(&wallet).Error)
	principal := customerauth.Principal{UserID: customer.ID, CustomerID: customer.ID, CPOID: f.cpo.ID,
		Customer: customerauth.CustomerView{ID: customer.ID, Status: string(customer.Status)},
		Wallet:   customerauth.WalletView{ID: wallet.ID, Balance: wallet.Balance.StringFixed(2), Currency: "INR"}}
	capacity := int64(60000)
	connectors := []string{"CCS2"}
	vehicle, err := f.customers.CreateVehicle(bg, principal, customerauth.CreateVehicleRequest{VehicleNumber: "WB02AB" + fmt.Sprint(now.UnixNano()%10000),
		VehicleCompatibilityFields: customerauth.VehicleCompatibilityFields{BatteryCapacityWh: &capacity, ConnectorTypes: &connectors}})
	f.must(err)
	lat, lng := zoneLat+0.01, zoneLng
	address, err := f.customers.CreateCowAddress(bg, principal, customerauth.CreateCowAddressRequest{CowAddressFields: customerauth.CowAddressFields{
		Label: "Home", Line1: "5 Lake Road", City: "Kolkata", State: "West Bengal", PostalCode: "700029", CountryCode: "IN", Latitude: &lat, Longitude: &lng}})
	f.must(err)
	return testCustomer{principal: principal, vehicleID: vehicle.ID, addressID: address.ID, pin: maps.Point{Latitude: lat, Longitude: lng}}
}

type testCustomer struct {
	principal customerauth.Principal
	vehicleID uuid.UUID
	addressID uuid.UUID
	pin       maps.Point
}
