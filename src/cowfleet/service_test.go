package cowfleet

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func code(err error) string {
	var apiErr *auth.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Code
	}
	if err == nil {
		return ""
	}
	return "non-api:" + err.Error()
}

// apiMessage is the message of an *auth.APIError, or "".
func apiMessage(err error) string {
	var apiErr *auth.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Message
	}
	return ""
}

func TestRadiusMeters(t *testing.T) {
	cases := []struct {
		km   float64
		want int
		ok   bool
	}{
		{0.1, 100, true}, {2.5, 2500, true}, {200, 200000, true}, {1.234, 1234, true},
		{0.0999, 0, false}, {200.001, 0, false}, {1.2345, 0, false}, {-1, 0, false}, {math.NaN(), 0, false}, {math.Inf(1), 0, false},
	}
	for _, c := range cases {
		got, ok := radiusMeters(&c.km)
		if got != c.want || ok != c.ok {
			t.Errorf("radiusMeters(%v) = %d,%v want %d,%v", c.km, got, ok, c.want, c.ok)
		}
	}
	if _, ok := radiusMeters(nil); ok {
		t.Error("nil radius accepted")
	}
}

func TestDistanceKM(t *testing.T) {
	// Kolkata (Esplanade) to Howrah station is about 2.3 km.
	d := DistanceKM(22.5646, 88.3510, 22.5839, 88.3426)
	if d < 2.0 || d > 2.6 {
		t.Fatalf("distance = %v", d)
	}
	if DistanceKM(22.5, 88.3, 22.5, 88.3) != 0 {
		t.Fatal("same point not zero")
	}
	// One degree of latitude is about 111.2 km.
	if d := DistanceKM(0, 0, 1, 0); math.Abs(d-111.195) > 0.05 {
		t.Fatalf("one degree = %v", d)
	}
}

func TestPickZoneSmallestThenNearest(t *testing.T) {
	big := zoneRow{ID: uuid.MustParse("00000000-0000-0000-0000-000000000001"), CenterLatitude: 22.57, CenterLongitude: 88.36, RadiusMeters: 20000}
	small := zoneRow{ID: uuid.MustParse("00000000-0000-0000-0000-000000000002"), CenterLatitude: 22.58, CenterLongitude: 88.36, RadiusMeters: 3000}
	sameA := zoneRow{ID: uuid.MustParse("00000000-0000-0000-0000-000000000003"), CenterLatitude: 22.60, CenterLongitude: 88.36, RadiusMeters: 5000}
	sameB := zoneRow{ID: uuid.MustParse("00000000-0000-0000-0000-000000000004"), CenterLatitude: 22.61, CenterLongitude: 88.36, RadiusMeters: 5000}
	if row, _, ok := pickZone([]zoneRow{big, small}, 22.58, 88.36); !ok || row.ID != small.ID {
		t.Fatalf("smallest did not win: %v %v", row.ID, ok)
	}
	if row, _, ok := pickZone([]zoneRow{big, sameA, sameB}, 22.608, 88.36); !ok || row.ID != sameB.ID {
		t.Fatalf("nearest of equal radius did not win: %v", row.ID)
	}
	if _, _, ok := pickZone([]zoneRow{small}, 23.5, 88.36); ok {
		t.Fatal("point outside covered")
	}
	if row, _, ok := pickZone([]zoneRow{big}, 22.57, 88.36); !ok || row.ID != big.ID {
		t.Fatal("center not covered")
	}
}

func TestValidateZoneRequest(t *testing.T) {
	gst := uuid.New()
	ok := ZoneRequest{Name: "  Salt Lake  ", CenterLatitude: ptr(22.58), CenterLongitude: ptr(88.41), RadiusKM: ptr(5.0), State: "West Bengal", GSTID: &gst}
	input, err := validateZoneRequest(ok)
	if err != nil || input.name != "Salt Lake" || input.radiusMeters != 5000 {
		t.Fatalf("valid zone: %+v %v", input, err)
	}
	bad := []struct {
		change func(*ZoneRequest)
		code   string
	}{
		{func(r *ZoneRequest) { r.Name = " " }, "invalid_zone_name"},
		{func(r *ZoneRequest) { r.Name = strings.Repeat("a", 121) }, "invalid_zone_name"},
		{func(r *ZoneRequest) { r.CenterLatitude = ptr(91.0) }, "invalid_center"},
		{func(r *ZoneRequest) { r.CenterLongitude = nil }, "invalid_center"},
		{func(r *ZoneRequest) { r.RadiusKM = ptr(0.05) }, "invalid_radius"},
		{func(r *ZoneRequest) { r.State = "Bengal" }, "invalid_state"},
		{func(r *ZoneRequest) { r.GSTID = nil }, "invalid_gst_id"},
	}
	for _, b := range bad {
		request := ok
		b.change(&request)
		if _, err := validateZoneRequest(request); code(err) != b.code {
			t.Errorf("want %s, got %v", b.code, err)
		}
	}
}

func TestVehicleAndUnitValidation(t *testing.T) {
	if got := NormalizeRegistration(" wb 02-ab.1234 "); got != "WB02AB1234" {
		t.Fatalf("registration = %q", got)
	}
	if got := NormalizeUnitCode(" cow-01 "); got != "COW-01" {
		t.Fatalf("code = %q", got)
	}
	request := VehicleRequest{RegistrationNumber: "WB02AB1234", Make: "Tata", Model: "Ace EV", InsuranceValidUntil: ptr("2027-03-31")}
	input, err := validateVehicleRequest(request)
	if err != nil || formatDate(input.insurance) == nil || *formatDate(input.insurance) != "2027-03-31" || input.fitness != nil {
		t.Fatalf("vehicle: %+v %v", input, err)
	}
	for _, c := range []struct {
		change func(*VehicleRequest)
		code   string
	}{
		{func(r *VehicleRequest) { r.RegistrationNumber = "WB1" }, "invalid_registration_number"},
		{func(r *VehicleRequest) { r.RegistrationNumber = "WB02AB1234567" }, "invalid_registration_number"},
		{func(r *VehicleRequest) { r.Make = "" }, "invalid_make"},
		{func(r *VehicleRequest) { r.Model = strings.Repeat("m", 101) }, "invalid_model"},
		{func(r *VehicleRequest) { r.FitnessValidUntil = ptr("31-03-2027") }, "invalid_date"},
		{func(r *VehicleRequest) { r.FitnessValidUntil = ptr("1999-01-01") }, "invalid_date"},
	} {
		r := request
		c.change(&r)
		if _, err := validateVehicleRequest(r); code(err) != c.code {
			t.Errorf("want %s, got %v", c.code, err)
		}
	}
	vehicle, charger := uuid.New(), uuid.New()
	unit := UnitRequest{Code: "cow-01", VehicleID: &vehicle, ChargerID: &charger, BatteryCapacityKWH: ptr(60.5)}
	if in, err := validateUnitRequest(unit); err != nil || in.code != "COW-01" || in.battery != 60.5 {
		t.Fatalf("unit: %+v %v", in, err)
	}
	for _, c := range []struct {
		change func(*UnitRequest)
		code   string
	}{
		{func(r *UnitRequest) { r.Code = "-COW" }, "invalid_unit_code"},
		{func(r *UnitRequest) { r.Code = "COW 1" }, "invalid_unit_code"},
		{func(r *UnitRequest) { r.VehicleID = nil }, "invalid_vehicle_id"},
		{func(r *UnitRequest) { r.ChargerID = &uuid.Nil }, "invalid_charger_id"},
		{func(r *UnitRequest) { r.BatteryCapacityKWH = ptr(0.0) }, "invalid_battery_capacity"},
		{func(r *UnitRequest) { r.BatteryCapacityKWH = ptr(2000.01) }, "invalid_battery_capacity"},
		{func(r *UnitRequest) { r.BatteryCapacityKWH = ptr(60.555) }, "invalid_battery_capacity"},
	} {
		r := unit
		c.change(&r)
		if _, err := validateUnitRequest(r); code(err) != c.code {
			t.Errorf("want %s, got %v", c.code, err)
		}
	}
}

func TestCivilDateAndExpiry(t *testing.T) {
	var d civilDate
	if err := d.Scan(time.Date(2027, 3, 31, 0, 0, 0, 0, time.FixedZone("x", -8*3600))); err != nil {
		t.Fatal(err)
	}
	value, _ := d.Value()
	if value != "2027-03-31" {
		t.Fatalf("value = %v", value)
	}
	// 2027-03-31 18:31 UTC is already 1 April in IST.
	if !expired(&d, time.Date(2027, 3, 31, 18, 31, 0, 0, time.UTC)) {
		t.Fatal("not expired on 1 April IST")
	}
	if expired(&d, time.Date(2027, 3, 31, 18, 29, 0, 0, time.UTC)) {
		t.Fatal("expired on its last valid day")
	}
	if expired(nil, time.Now()) {
		t.Fatal("nil date expired")
	}
}

func TestCursors(t *testing.T) {
	at := time.Date(2026, 12, 3, 5, 0, 0, 123000, time.UTC)
	id := uuid.New()
	gotAt, gotID, ok, err := decodeCursor(*encodeCursor(at, id))
	if err != nil || !ok || !gotAt.Equal(at) || gotID != id {
		t.Fatalf("cursor round trip: %v %v %v %v", gotAt, gotID, ok, err)
	}
	if _, _, _, err := decodeCursor("!!"); code(err) != "invalid_cursor" {
		t.Fatal("bad cursor accepted")
	}
	version, ok, err := decodeVersionCursor(*encodeVersionCursor(7))
	if err != nil || !ok || version != 7 {
		t.Fatal("version cursor round trip")
	}
	if _, _, err := decodeVersionCursor(*encodeCursor(at, id)); code(err) != "invalid_cursor" {
		t.Fatal("time cursor accepted as version cursor")
	}
}

func TestUnitActions(t *testing.T) {
	zone := uuid.New()
	if got := unitActions(unitRow{Status: StatusActive}, false); strings.Join(got, ",") != "UPDATE,SET_MAINTENANCE,RETIRE,ASSIGN_ZONE" {
		t.Fatal(got)
	}
	if got := unitActions(unitRow{Status: StatusMaintenance, ZoneID: &zone}, false); strings.Join(got, ",") != "UPDATE,SET_ACTIVE,RETIRE,UNASSIGN_ZONE" {
		t.Fatal(got)
	}
	if got := unitActions(unitRow{Status: StatusRetired}, false); len(got) != 0 || got == nil {
		t.Fatal(got)
	}
	// Busy (ADR 0018 rule 2): only MAINTENANCE -> ACTIVE stays.
	if got := unitActions(unitRow{Status: StatusActive, ZoneID: &zone}, true); len(got) != 0 || got == nil {
		t.Fatal(got)
	}
	if got := unitActions(unitRow{Status: StatusMaintenance, ZoneID: &zone}, true); strings.Join(got, ",") != "SET_ACTIVE" {
		t.Fatal(got)
	}
	if got := unitActions(unitRow{Status: StatusRetired}, true); len(got) != 0 || got == nil {
		t.Fatal(got)
	}
}

func TestHTTPHelpers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	run := func(target string, body string, handler func(*gin.Context)) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
		handler(ctx)
		return recorder
	}
	errorCode := func(recorder *httptest.ResponseRecorder) string {
		var body struct {
			Error struct{ Code string } `json:"error"`
		}
		_ = json.Unmarshal(recorder.Body.Bytes(), &body)
		return body.Error.Code
	}
	if rec := run("/", `{"name":"x","extra":1}`, func(c *gin.Context) { var r ZoneRequest; DecodeJSON(c, &r) }); rec.Code != 400 || errorCode(rec) != "invalid_request" {
		t.Fatalf("unknown field: %d %s", rec.Code, rec.Body.String())
	}
	if rec := run("/", `{"name":"x"}{}`, func(c *gin.Context) { var r ZoneRequest; DecodeJSON(c, &r) }); rec.Code != 400 {
		t.Fatal("two objects accepted")
	}
	if rec := run("/", ``, func(c *gin.Context) { c.Params = gin.Params{{Key: "unit_id", Value: "nope"}}; UnitIDParam(c) }); rec.Code != 404 || errorCode(rec) != "unit_not_found" {
		t.Fatal("bad unit id")
	}
	if rec := run("/", ``, func(c *gin.Context) { c.Params = gin.Params{{Key: "driver_id", Value: "nope"}}; DriverIDParam(c) }); rec.Code != 404 || errorCode(rec) != "driver_not_found" {
		t.Fatal("bad unit id")
	}
	if rec := run("/?zone_id=bad", ``, func(c *gin.Context) { ParseUnitFilter(c) }); errorCode(rec) != "invalid_zone_id" {
		t.Fatal("bad zone_id filter")
	}
	if rec := run("/?in_unit=yes", ``, func(c *gin.Context) { ParseVehicleFilter(c) }); errorCode(rec) != "invalid_in_unit" {
		t.Fatal("bad in_unit")
	}
	var filter UnitFilter
	zone := uuid.New()
	run("/?status=ACTIVE,MAINTENANCE&status=RETIRED&zone_id="+zone.String()+"&in_zone=true&operating_mode=FIXED&limit=5", ``, func(c *gin.Context) {
		filter, _ = ParseUnitFilter(c)
	})
	if len(filter.Statuses) != 3 || *filter.ZoneID != zone || !*filter.InZone || filter.OperatingMode != ModeFixed || filter.Limit != 5 {
		t.Fatalf("filter = %+v", filter)
	}
	if rec := run("/", ``, func(c *gin.Context) { WriteError(c, errors.New("secret detail")) }); rec.Code != 500 || strings.Contains(rec.Body.String(), "secret") {
		t.Fatal("internal error leaked")
	}
	var lat, lon *float64
	run("/?latitude=22.5&longitude=abc", ``, func(c *gin.Context) { lat, lon = ParsePoint(c) })
	if lat == nil || *lat != 22.5 || lon != nil {
		t.Fatal("ParsePoint")
	}
}
