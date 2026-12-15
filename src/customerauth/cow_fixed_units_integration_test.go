package customerauth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func TestCowFixedUnitsNearbyWithPostgreSQL(t *testing.T) {
	database := openCowFixedDatabase(t)
	ctx := context.Background()
	f := newCowFixedFixture(t, database)
	service := cowFixedService(t, database, cowFixedHAL(t).URL)
	customer := f.hub.firstPrincipal
	setChargingAdmissionProjection(t, database, f.cow, f.cow.connector.ID, "ONLINE", "Available", time.Now().UTC())
	lat, lng := cowZoneLatitude, cowZoneLongitude
	near := func(query CustomerCowFixedUnitsQuery) CustomerCowFixedUnitsResponse {
		t.Helper()
		response, err := service.ListCustomerCowFixedUnits(ctx, customer, query)
		if err != nil {
			t.Fatalf("nearby: %v", err)
		}
		return response
	}
	here := CustomerCowFixedUnitsQuery{Latitude: &lat, Longitude: &lng}

	// Query rules.
	for _, tc := range []struct {
		query CustomerCowFixedUnitsQuery
		code  string
	}{
		{CustomerCowFixedUnitsQuery{Longitude: &lng}, "invalid_latitude"},
		{CustomerCowFixedUnitsQuery{Latitude: &lat}, "invalid_longitude"},
		{CustomerCowFixedUnitsQuery{Latitude: ptrFloat(91), Longitude: &lng}, "invalid_latitude"},
		{CustomerCowFixedUnitsQuery{Latitude: &lat, Longitude: &lng, RadiusKM: ptrFloat(0)}, "invalid_radius_km"},
		{CustomerCowFixedUnitsQuery{Latitude: &lat, Longitude: &lng, RadiusKM: ptrFloat(50.01)}, "invalid_radius_km"},
		{CustomerCowFixedUnitsQuery{Latitude: &lat, Longitude: &lng, Limit: ptrInt(0)}, "invalid_limit"},
		{CustomerCowFixedUnitsQuery{Latitude: &lat, Longitude: &lng, Limit: ptrInt(51)}, "invalid_limit"},
	} {
		if _, err := service.ListCustomerCowFixedUnits(ctx, customer, tc.query); apiErrorCode(err) != tc.code {
			t.Fatalf("query %+v: %v, want %s", tc.query, err, tc.code)
		}
	}
	// CoW off: not found.
	setCowEntitlement(t, database, f.hub.cpo.ID, f.owner.UserID, false)
	if _, err := service.ListCustomerCowFixedUnits(ctx, customer, here); apiErrorCode(err) != "cow_not_available" {
		t.Fatalf("CoW off: %v", err)
	}
	setCowEntitlement(t, database, f.hub.cpo.ID, f.owner.UserID, true)

	// Not ready (no Driver): not listed.
	if got := near(here); len(got.Items) != 0 || got.RadiusKM != 10 {
		t.Fatalf("not-ready listed: %+v", got)
	}
	f.driverID = f.driver(t, true)
	if _, err := f.fleet.AssignUnitDriver(ctx, f.owner, f.unit.ID, cowfleet.AssignDriverRequest{DriverID: &f.driverID}); err != nil {
		t.Fatal(err)
	}
	f.position(t, cowZoneLatitude+0.005, cowZoneLongitude, time.Now().UTC()) // ~556 m north of the centre
	// Ready, but no battery reading yet: not listed; the QR view has no
	// charge and can still charge.
	if got := near(here); len(got.Items) != 0 {
		t.Fatalf("van without a battery reading listed: %+v", got)
	}
	if view, err := service.GetCustomerCowCharger(ctx, customer, f.cow.charger.ChargerID); err != nil || view.Charge != nil || !view.CanCharge {
		t.Fatalf("QR view without battery = %+v, %v", view, err)
	}
	// A battery reading 31 minutes old is stale: still not listed.
	f.battery(t, f.unit.ID, 80, time.Now().UTC().Add(-31*time.Minute))
	if got := near(here); len(got.Items) != 0 {
		t.Fatalf("van with a stale battery reading listed: %+v", got)
	}
	// 25 minutes old: listed, with usable kWh after the 10% loss
	// (50% of 60 kWh = 30 kWh, usable 27 kWh). The newest reading wins.
	f.battery(t, f.unit.ID, 50, time.Now().UTC().Add(-25*time.Minute))
	got := near(here)
	if len(got.Items) != 1 {
		t.Fatalf("ready unit not listed: %+v", got)
	}
	item := got.Items[0]
	if item.Charge.Stale || item.Charge.UsableKWH == nil || *item.Charge.UsableKWH != 27 || item.Charge.Percent == nil || *item.Charge.Percent != 50 ||
		item.Charge.ObservedAt.IsZero() || time.Since(item.Charge.ObservedAt) < 24*time.Minute {
		t.Fatalf("list charge = %+v", item.Charge)
	}
	if view, err := service.GetCustomerCowCharger(ctx, customer, f.cow.charger.ChargerID); err != nil || view.Charge == nil || view.Charge.Stale ||
		view.Charge.UsableKWH == nil || *view.Charge.UsableKWH != 27 || view.Charge.Percent == nil || *view.Charge.Percent != 50 || !view.Charge.ObservedAt.Equal(item.Charge.ObservedAt) {
		t.Fatalf("QR view charge = %+v, %v", view.Charge, err)
	}
	// A newer position-only reading does not hide the battery reading.
	f.position(t, cowZoneLatitude+0.005, cowZoneLongitude, time.Now().UTC())
	got = near(here)
	if len(got.Items) != 1 || got.Items[0].Charge.UsableKWH == nil || *got.Items[0].Charge.UsableKWH != 27 {
		t.Fatalf("after position-only reading: %+v", got)
	}
	item = got.Items[0]
	if item.Unit.Code != "COW-FX" || item.Zone.ID != f.zone.ID || item.Location.Source != "GPS" || item.Spot != nil ||
		item.DistanceKM < 0.5 || item.DistanceKM > 0.6 || item.Price.Status != customerPriceAvailable || item.Price.PricePerUnit != "10.0000" ||
		item.Charger.ChargerID != f.cow.charger.ChargerID || len(item.Charger.Connectors) != 1 || !item.Charger.CanCharge ||
		item.Charger.ChargeabilityReason != chargeabilityAvailable || item.LastSeenAt.IsZero() {
		t.Fatalf("item = %+v", item)
	}
	// Radius: about 22 km away is outside the default 10 km, inside 50 km.
	far := cowZoneLatitude + 0.2
	if got := near(CustomerCowFixedUnitsQuery{Latitude: &far, Longitude: &lng}); len(got.Items) != 0 {
		t.Fatalf("far customer sees %+v", got)
	}
	if got := near(CustomerCowFixedUnitsQuery{Latitude: &far, Longitude: &lng, RadiusKM: ptrFloat(50), Limit: ptrInt(1)}); len(got.Items) != 1 || got.RadiusKM != 50 {
		t.Fatalf("50 km radius = %+v", got)
	}

	// The Driver sets a spot: the van is shown at its spot, also on the QR view.
	driver := driverauth.Principal{DriverID: f.driverID, CPOID: f.hub.cpo.ID, CPOAppID: f.hub.cpo.AppID}
	spotLat, spotLng := cowZoneLatitude+0.001, cowZoneLongitude
	if _, err := f.fleet.SetDriverFixedSpot(ctx, driver, cowfleet.FixedSpotRequest{Latitude: &spotLat, Longitude: &spotLng, Label: "Gate 4"}); err != nil {
		t.Fatalf("set spot: %v", err)
	}
	item = near(here).Items[0]
	if item.Location.Source != "SPOT" || item.Location.Latitude != spotLat || item.Spot == nil || item.Spot.Label != "Gate 4" || item.Spot.Away {
		t.Fatalf("spot item = %+v / %+v", item.Location, item.Spot)
	}
	view, err := service.GetCustomerCowCharger(ctx, customer, f.cow.charger.ChargerID)
	if err != nil || view.Spot == nil || view.Spot.Label != "Gate 4" {
		t.Fatalf("QR view spot = %+v, %v", view.Spot, err)
	}
	// GPS 330 m from the spot: away, shown at the GPS point.
	f.position(t, spotLat+0.003, spotLng, time.Now().UTC())
	item = near(here).Items[0]
	if item.Location.Source != "GPS" || item.Spot == nil || !item.Spot.Away {
		t.Fatalf("away item = %+v / %+v", item.Location, item.Spot)
	}

	// A Zone that cannot price the customer: not listed (the gate alone
	// would still pass).
	if err := database.Model(&models.GST{}).Where("id = ?", f.zone.GST.ID).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	if got := near(here); len(got.Items) != 0 {
		t.Fatalf("unpriced zone listed: %+v", got)
	}
	if err := database.Model(&models.GST{}).Where("id = ?", f.zone.GST.ID).Update("is_active", true).Error; err != nil {
		t.Fatal(err)
	}

	// A second ready van 1.1 km away: nearest first, and limit cuts the list.
	// Its charger is not set up for charging, so it is listed with
	// can_charge false (connector status is shown, not filtered on).
	second := f.secondFixedUnit(t, cowZoneLatitude+0.01, cowZoneLongitude)
	both := near(here)
	if len(both.Items) != 2 || both.Items[0].Unit.Code != "COW-FX" || both.Items[1].Unit.Code != "COW-FX2" || both.Items[1].Charger.CanCharge {
		t.Fatalf("two vans = %+v", both.Items)
	}
	if got := near(CustomerCowFixedUnitsQuery{Latitude: &lat, Longitude: &lng, Limit: ptrInt(1)}); len(got.Items) != 1 || got.Items[0].Unit.Code != "COW-FX" {
		t.Fatalf("limit 1 = %+v", got.Items)
	}
	// A van that fails the gate with a fresh GPS reading (Driver off duty)
	// is not listed.
	if err := database.Exec(`UPDATE cow_driver_duty_sessions SET ended_at = started_at, end_reason = 'DRIVER' WHERE driver_id = ? AND ended_at IS NULL`, second).Error; err != nil {
		t.Fatal(err)
	}
	if got := near(here); len(got.Items) != 1 || got.Items[0].Unit.Code != "COW-FX" {
		t.Fatalf("off-duty van listed: %+v", got.Items)
	}

	// The QR view has no spot once the Driver clears it.
	f.position(t, spotLat, spotLng, time.Now().UTC())
	if _, err := f.fleet.ClearDriverFixedSpot(ctx, driver); err != nil {
		t.Fatal(err)
	}
	if view, err := service.GetCustomerCowCharger(ctx, customer, f.cow.charger.ChargerID); err != nil || view.Spot != nil {
		t.Fatalf("QR view after clear = %+v, %v", view.Spot, err)
	}

	// The route: query parsing and JSON shape.
	gin.SetMode(gin.TestMode)
	router := gin.New()
	handler := &Handler{service: service}
	router.GET("/fixed-units", func(c *gin.Context) {
		c.Set(principalContextKey, customer)
		handler.listCowFixedUnits(c)
	})
	call := func(query string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/fixed-units?"+query, nil))
		return recorder
	}
	if r := call("lat=abc&lng=88"); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "invalid_latitude") {
		t.Fatalf("bad lat = %d %s", r.Code, r.Body.String())
	}
	if r := call("lat=22.5726&lng=88.3639&limit=x"); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "invalid_limit") {
		t.Fatalf("bad limit = %d %s", r.Code, r.Body.String())
	}
	r := call("lat=22.5726&lng=88.3639&radius_km=5&limit=5")
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"code":"COW-FX"`) || !strings.Contains(r.Body.String(), `"spot":null`) ||
		!strings.Contains(r.Body.String(), `"radius_km":5`) || !strings.Contains(r.Body.String(), `"charge":{"usable_kwh":27,"percent":50,"observed_at":"`) ||
		!strings.Contains(r.Body.String(), `"stale":false}`) {
		t.Fatalf("route = %d %s", r.Code, r.Body.String())
	}
}

// secondFixedUnit adds a ready FIXED Unit "COW-FX2" in the fixture Zone with
// an on-duty Driver and a fresh GPS and battery reading at the point. Its charger stays
// INACTIVE with no HAL mapping. It returns the Driver id.
func (f *cowFixedFixture) secondFixedUnit(t *testing.T, latitude, longitude float64) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	charger := models.Charger{ID: uuid.New(), CPOID: f.hub.cpo.ID, ChargerID: testsupport.ChargerPublicID(), OCPPIdentity: "cow-fixed-2-" + uuid.NewString(),
		Status: constants.ChargerStatusInactive, ChargerName: "Van charger 2", NumberOfConnectors: 1, UsageScope: constants.ChargerUsageCowOnly, CreatedAt: now, UpdatedAt: now}
	if err := f.database.Create(&charger).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.database.Exec(`INSERT INTO connectors (cpo_id, charger_id, connector_number, connector_type) VALUES (?, ?, 1, 'CCS2')`, f.hub.cpo.ID, charger.ID).Error; err != nil {
		t.Fatal(err)
	}
	vehicle, err := f.fleet.CreateVehicle(ctx, f.owner, cowfleet.VehicleRequest{RegistrationNumber: "WB03" + strings.ToUpper(uuid.NewString()[:6]), Make: "Tata", Model: "Ace EV"})
	if err != nil {
		t.Fatal(err)
	}
	battery := 60.0
	unit, err := f.fleet.CreateUnit(ctx, f.owner, cowfleet.UnitRequest{Code: "COW-FX2", VehicleID: &vehicle.ID, ChargerID: &charger.ID, BatteryCapacityKWH: &battery})
	if err != nil {
		t.Fatal(err)
	}
	if unit, err = f.fleet.AssignUnitZone(ctx, f.owner, unit.ID, cowfleet.UnitZoneRequest{ExpectedVersion: &unit.Version, ZoneID: &f.zone.ID, OperatingMode: cowfleet.ModeFixed}); err != nil {
		t.Fatal(err)
	}
	driverID := f.driver(t, true)
	if _, err := f.fleet.AssignUnitDriver(ctx, f.owner, unit.ID, cowfleet.AssignDriverRequest{DriverID: &driverID}); err != nil {
		t.Fatal(err)
	}
	percent := 40.0
	if _, err := f.fleet.RecordUnitTelemetry(ctx, f.owner, unit.ID, cowfleet.TelemetryRequest{Latitude: &latitude, Longitude: &longitude, BatteryPercent: &percent}); err != nil {
		t.Fatal(err)
	}
	return driverID
}

func ptrFloat(value float64) *float64 { return &value }
func ptrInt(value int) *int           { return &value }
