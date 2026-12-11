package cowfleet

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func TestCPOFleetAndZonesRoutesWithPostgreSQL(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	f := newFixture(t)
	ten := f.tenant(true)
	otherTen := f.tenant(true)
	chargerID := f.charger(ten.cpo.ID)

	tokens, err := security.NewTokenManager(
		"cow-fleet-test",
		"cow-fleet-test-api",
		15*time.Minute,
		[]byte(strings.Repeat("s", 32)),
		[]byte(strings.Repeat("e", 32)),
	)
	if err != nil {
		t.Fatalf("create token manager: %v", err)
	}
	authService, err := auth.NewService(
		f.database,
		config.Auth{
			Issuer:          "cow-fleet-test",
			Audience:        "cow-fleet-test-api",
			AccessTTL:       15 * time.Minute,
			SessionTTL:      time.Hour,
			RateLimitWindow: time.Minute,
			RateLimitMax:    100,
		},
		false,
		nil,
		tokens,
	)
	if err != nil {
		t.Fatalf("create auth service: %v", err)
	}

	issueToken := func(p auth.Principal) string {
		now := time.Now().UTC()
		sessionID := uuid.New()
		session := models.AuthSession{
			ID:           sessionID,
			UserID:       p.UserID,
			Scope:        constants.AuthScopeCPO,
			CPOID:        p.CPOID,
			Role:         p.Role,
			TokenVersion: 1,
			CreatedAt:    now,
			LastSeenAt:   now,
			ExpiresAt:    now.Add(time.Hour),
		}
		if err := f.database.Create(&session).Error; err != nil {
			t.Fatalf("create staff session: %v", err)
		}
		tok, _, err := tokens.Issue(now, p.UserID, sessionID, constants.AuthScopeCPO, p.CPOID, p.Role, 1)
		if err != nil {
			t.Fatalf("issue staff token: %v", err)
		}
		return tok
	}

	ownerToken := issueToken(ten.owner)
	otherOwnerToken := issueToken(otherTen.owner)
	viewerToken := issueToken(f.staff(ten.cpo.ID, constants.CPORoleViewer))
	noReadToken := issueToken(f.staff(
		ten.cpo.ID,
		constants.CPORoleViewer,
		cpopermissions.CowSystemSettingsRead,
		cpopermissions.CowFleetRead,
	))

	router := gin.New()
	RegisterCPORoutes(router.Group("/api/v1/cpo/cow"), authService, f.service)

	call := func(method, path, appID, bearer string, body any) (int, map[string]any) {
		var payload []byte
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				t.Fatalf("marshal request body: %v", err)
			}
			payload = b
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(payload))
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if appID != "" {
			req.Header.Set("X-CPO-App-ID", appID)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var decoded map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &decoded)
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s missing Cache-Control: no-store", method, path)
		}
		return rec.Code, decoded
	}
	errorCode := func(body map[string]any) string {
		if e, ok := body["error"].(map[string]any); ok {
			c, _ := e["code"].(string)
			return c
		}
		return ""
	}

	app := ten.cpo.AppID

	// 1. 401 with no bearer and 403 for missing permission on one read & one write route of each group.
	permChecks := []struct {
		method    string
		path      string
		readToken string
	}{
		{http.MethodGet, "/api/v1/cpo/cow/zones", noReadToken},
		{http.MethodPost, "/api/v1/cpo/cow/zones", viewerToken},
		{http.MethodGet, "/api/v1/cpo/cow/vehicles", noReadToken},
		{http.MethodPost, "/api/v1/cpo/cow/vehicles", viewerToken},
		{http.MethodGet, "/api/v1/cpo/cow/units", noReadToken},
		{http.MethodPost, "/api/v1/cpo/cow/units", viewerToken},
	}
	for _, tc := range permChecks {
		if code, _ := call(tc.method, tc.path, app, "", nil); code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s %s = %d, want 401", tc.method, tc.path, code)
		}
		if code, _ := call(tc.method, tc.path, app, tc.readToken, nil); code != http.StatusForbidden {
			t.Fatalf("missing perm %s %s = %d, want 403", tc.method, tc.path, code)
		}
	}

	// 2. Create Zone, Vehicle, Unit -> 201; GET each back -> 200; PUT with stale expected_version -> 409.
	zoneReq := map[string]any{
		"name":             "Salt Lake",
		"center_latitude":  22.5867,
		"center_longitude": 88.4171,
		"radius_km":        6.0,
		"state":            "West Bengal",
		"gst_id":           ten.gst.String(),
	}
	code, zoneBody := call(http.MethodPost, "/api/v1/cpo/cow/zones", app, ownerToken, zoneReq)
	if code != http.StatusCreated {
		t.Fatalf("POST /zones = %d %v, want 201", code, zoneBody)
	}
	zoneID := zoneBody["id"].(string)

	vehicleReq := map[string]any{
		"registration_number":   "WB 02 AB 1234",
		"make":                  "Tata",
		"model":                 "Ace EV",
		"insurance_valid_until": "2027-03-31",
		"fitness_valid_until":   nil,
	}
	code, vehicleBody := call(http.MethodPost, "/api/v1/cpo/cow/vehicles", app, ownerToken, vehicleReq)
	if code != http.StatusCreated {
		t.Fatalf("POST /vehicles = %d %v, want 201", code, vehicleBody)
	}
	vehicleID := vehicleBody["id"].(string)

	unitReq := map[string]any{
		"code":                 "COW-01",
		"vehicle_id":           vehicleID,
		"charger_id":           chargerID.String(),
		"battery_capacity_kwh": 60.0,
	}
	code, unitBody := call(http.MethodPost, "/api/v1/cpo/cow/units", app, ownerToken, unitReq)
	if code != http.StatusCreated {
		t.Fatalf("POST /units = %d %v, want 201", code, unitBody)
	}
	unitID := unitBody["id"].(string)

	if code, got := call(http.MethodGet, "/api/v1/cpo/cow/zones/"+zoneID, app, viewerToken, nil); code != http.StatusOK || got["id"] != zoneID {
		t.Fatalf("GET /zones/{id} = %d %v", code, got)
	}
	if code, got := call(http.MethodGet, "/api/v1/cpo/cow/vehicles/"+vehicleID, app, viewerToken, nil); code != http.StatusOK || got["id"] != vehicleID {
		t.Fatalf("GET /vehicles/{id} = %d %v", code, got)
	}
	if code, got := call(http.MethodGet, "/api/v1/cpo/cow/units/"+unitID, app, viewerToken, nil); code != http.StatusOK || got["id"] != unitID {
		t.Fatalf("GET /units/{id} = %d %v", code, got)
	}

	// Stale expected_version -> 409 on each PUT.
	staleZoneReq := map[string]any{
		"expected_version": 99,
		"name":             "Salt Lake 2",
		"center_latitude":  22.5867,
		"center_longitude": 88.4171,
		"radius_km":        6.0,
		"state":            "West Bengal",
		"gst_id":           ten.gst.String(),
	}
	if code, body := call(http.MethodPut, "/api/v1/cpo/cow/zones/"+zoneID, app, ownerToken, staleZoneReq); code != http.StatusConflict || errorCode(body) != "zone_version_conflict" {
		t.Fatalf("PUT /zones stale = %d %v, want 409 zone_version_conflict", code, body)
	}
	staleVehicleReq := map[string]any{
		"expected_version":      99,
		"registration_number":   "WB 02 AB 1234",
		"make":                  "Tata",
		"model":                 "Ace EV",
		"insurance_valid_until": "2027-03-31",
		"fitness_valid_until":   nil,
	}
	if code, body := call(http.MethodPut, "/api/v1/cpo/cow/vehicles/"+vehicleID, app, ownerToken, staleVehicleReq); code != http.StatusConflict || errorCode(body) != "vehicle_version_conflict" {
		t.Fatalf("PUT /vehicles stale = %d %v, want 409 vehicle_version_conflict", code, body)
	}
	staleUnitReq := map[string]any{
		"expected_version":     99,
		"code":                 "COW-02",
		"vehicle_id":           vehicleID,
		"charger_id":           chargerID.String(),
		"battery_capacity_kwh": 60.0,
	}
	if code, body := call(http.MethodPut, "/api/v1/cpo/cow/units/"+unitID, app, ownerToken, staleUnitReq); code != http.StatusConflict || errorCode(body) != "unit_version_conflict" {
		t.Fatalf("PUT /units stale = %d %v, want 409 unit_version_conflict", code, body)
	}

	// 3. assign-zone then unassign-zone -> 200; GET /units?zone_id=not-a-uuid -> 400 invalid_zone_id.
	// An unpriced Zone cannot run a mode: 409 zone_mode_not_ready, then price it.
	if code, body := call(http.MethodPost, "/api/v1/cpo/cow/units/"+unitID+"/assign-zone", app, ownerToken, map[string]any{
		"expected_version": 1,
		"zone_id":          zoneID,
		"operating_mode":   "ROAMING",
	}); code != http.StatusConflict || errorCode(body) != ErrCodeZoneModeNotReady {
		t.Fatalf("POST /units/{id}/assign-zone unpriced = %d %v, want 409 %s", code, body, ErrCodeZoneModeNotReady)
	}
	f.priceZone(ten, uuid.MustParse(zoneID), ModeRoaming)
	code, assignedUnit := call(http.MethodPost, "/api/v1/cpo/cow/units/"+unitID+"/assign-zone", app, ownerToken, map[string]any{
		"expected_version": 1,
		"zone_id":          zoneID,
		"operating_mode":   "ROAMING",
	})
	if code != http.StatusOK || assignedUnit["operating_mode"] != "ROAMING" {
		t.Fatalf("POST /units/{id}/assign-zone = %d %v", code, assignedUnit)
	}
	vAfterAssign := int64(assignedUnit["version"].(float64))
	code, unassignedUnit := call(http.MethodPost, "/api/v1/cpo/cow/units/"+unitID+"/unassign-zone", app, ownerToken, map[string]any{
		"expected_version": vAfterAssign,
		"reason":           "Rebalancing",
	})
	if code != http.StatusOK || unassignedUnit["zone"] != nil {
		t.Fatalf("POST /units/{id}/unassign-zone = %d %v", code, unassignedUnit)
	}
	if code, body := call(http.MethodGet, "/api/v1/cpo/cow/units?zone_id=not-a-uuid", app, viewerToken, nil); code != http.StatusBadRequest || errorCode(body) != "invalid_zone_id" {
		t.Fatalf("GET /units?zone_id=not-a-uuid = %d %v, want 400 invalid_zone_id", code, body)
	}
	if code, body := call(http.MethodGet, "/api/v1/cpo/cow/pairable-chargers", app, viewerToken, nil); code != http.StatusOK || len(body["items"].([]any)) != 0 {
		t.Fatalf("GET /pairable-chargers default = %d %v, want 0 items", code, body)
	}
	if code, body := call(http.MethodGet, "/api/v1/cpo/cow/pairable-chargers?include_paired=true", app, viewerToken, nil); code != http.StatusOK || len(body["items"].([]any)) != 1 {
		t.Fatalf("GET /pairable-chargers?include_paired=true = %d %v, want 1 item", code, body)
	} else {
		item := body["items"].([]any)[0].(map[string]any)
		unitMap, ok := item["unit"].(map[string]any)
		vehicleMap, vOK := unitMap["vehicle"].(map[string]any)
		if item["in_unit"] != true || !ok || unitMap["id"] != unitID || !vOK || vehicleMap["id"] != vehicleID || vehicleMap["registration_number"] == "" {
			t.Fatalf("pairable paired item = %v, want in_unit=true, unit.id=%s, vehicle.id=%s", item, unitID, vehicleID)
		}
	}
	if code, body := call(http.MethodGet, "/api/v1/cpo/cow/pairable-chargers?include_paired=maybe", app, viewerToken, nil); code != http.StatusBadRequest || errorCode(body) != "invalid_include_paired" {
		t.Fatalf("GET /pairable-chargers?include_paired=maybe = %d %v, want 400 invalid_include_paired", code, body)
	}
	if code, body := call(http.MethodGet, "/api/v1/cpo/cow/paired-chargers", app, viewerToken, nil); code != http.StatusOK {
		t.Fatalf("GET /paired-chargers = %d %v, want 200", code, body)
	} else {
		items, itemsOK := body["items"].([]any)
		if !itemsOK || len(items) != 1 {
			t.Fatalf("GET /paired-chargers items = %v, want 1 item", body)
		}
		item, itemOK := items[0].(map[string]any)
		unitMap, ok := item["unit"].(map[string]any)
		_, hasZone := unitMap["zone"]
		vehicleMap, vOK := unitMap["vehicle"].(map[string]any)
		if !itemOK || item["in_unit"] != true || !ok || unitMap["id"] != unitID || !hasZone || !vOK || vehicleMap["id"] != vehicleID || vehicleMap["registration_number"] == "" {
			t.Fatalf("paired-chargers item = %v, want in_unit=true, unit.id=%s, zone key, vehicle.id=%s", item, unitID, vehicleID)
		}
	}

	// 4. GET /zones/not-a-uuid -> 404 zone_not_found; unknown field -> 400 invalid_request.
	if code, body := call(http.MethodGet, "/api/v1/cpo/cow/zones/not-a-uuid", app, ownerToken, nil); code != http.StatusNotFound || errorCode(body) != "zone_not_found" {
		t.Fatalf("GET /zones/not-a-uuid = %d %v, want 404 zone_not_found", code, body)
	}
	if code, body := call(http.MethodPost, "/api/v1/cpo/cow/zones", app, ownerToken, map[string]any{"name": "X", "extra_field": true}); code != http.StatusBadRequest || errorCode(body) != "invalid_request" {
		t.Fatalf("unknown field POST /zones = %d %v, want 400 invalid_request", code, body)
	}

	// 5. Another CPO's Zone answers 404 zone_not_found.
	if code, body := call(http.MethodGet, "/api/v1/cpo/cow/zones/"+zoneID, otherTen.cpo.AppID, otherOwnerToken, nil); code != http.StatusNotFound || errorCode(body) != "zone_not_found" {
		t.Fatalf("cross-CPO GET /zones/{id} = %d %v, want 404 zone_not_found", code, body)
	}
}

func TestCPOTelemetryAndDriverAssignmentRoutesWithPostgreSQL(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	f := newFixture(t)
	ten := f.tenant(true)
	otherTen := f.tenant(true)
	unit, _ := f.unit(ten, "COW-RT-1")
	retireUnit, _ := f.unit(ten, "COW-RT-2")
	driver, _ := f.onDutyDriver(ten)
	otherDriver, _ := f.onDutyDriver(otherTen)

	tokens, err := security.NewTokenManager(
		"cow-fleet-test",
		"cow-fleet-test-api",
		15*time.Minute,
		[]byte(strings.Repeat("s", 32)),
		[]byte(strings.Repeat("e", 32)),
	)
	if err != nil {
		t.Fatalf("create token manager: %v", err)
	}
	authService, err := auth.NewService(
		f.database,
		config.Auth{
			Issuer:          "cow-fleet-test",
			Audience:        "cow-fleet-test-api",
			AccessTTL:       15 * time.Minute,
			SessionTTL:      time.Hour,
			RateLimitWindow: time.Minute,
			RateLimitMax:    100,
		},
		false,
		nil,
		tokens,
	)
	if err != nil {
		t.Fatalf("create auth service: %v", err)
	}

	issueToken := func(p auth.Principal) string {
		now := time.Now().UTC()
		sessionID := uuid.New()
		session := models.AuthSession{
			ID:           sessionID,
			UserID:       p.UserID,
			Scope:        constants.AuthScopeCPO,
			CPOID:        p.CPOID,
			Role:         p.Role,
			TokenVersion: 1,
			CreatedAt:    now,
			LastSeenAt:   now,
			ExpiresAt:    now.Add(time.Hour),
		}
		if err := f.database.Create(&session).Error; err != nil {
			t.Fatalf("create staff session: %v", err)
		}
		tok, _, err := tokens.Issue(now, p.UserID, sessionID, constants.AuthScopeCPO, p.CPOID, p.Role, 1)
		if err != nil {
			t.Fatalf("issue staff token: %v", err)
		}
		return tok
	}

	ownerToken := issueToken(ten.owner)
	otherOwnerToken := issueToken(otherTen.owner)
	viewerToken := issueToken(f.staff(ten.cpo.ID, constants.CPORoleViewer))
	noReadToken := issueToken(f.staff(ten.cpo.ID, constants.CPORoleViewer, cpopermissions.CowFleetRead))
	noAssignToken := issueToken(f.staff(ten.cpo.ID, constants.CPORoleAdmin, cpopermissions.CowFleetAssign))

	router := gin.New()
	RegisterCPORoutes(router.Group("/api/v1/cpo/cow"), authService, f.service)

	call := func(method, path, appID, bearer string, body any) (int, map[string]any) {
		var payload []byte
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				t.Fatalf("marshal request body: %v", err)
			}
			payload = b
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(payload))
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if appID != "" {
			req.Header.Set("X-CPO-App-ID", appID)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var decoded map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &decoded)
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s missing Cache-Control: no-store", method, path)
		}
		return rec.Code, decoded
	}
	errorCode := func(body map[string]any) string {
		if e, ok := body["error"].(map[string]any); ok {
			c, _ := e["code"].(string)
			return c
		}
		return ""
	}

	app := ten.cpo.AppID
	unitPath := "/api/v1/cpo/cow/units/" + unit.ID.String()

	// Auth & permissions across telemetry and driver assignment routes.
	if code, _ := call(http.MethodPost, unitPath+"/telemetry", app, "", map[string]any{"battery_percent": 80}); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /telemetry = %d, want 401", code)
	}
	if code, _ := call(http.MethodPost, unitPath+"/telemetry", app, viewerToken, map[string]any{"battery_percent": 80}); code != http.StatusForbidden {
		t.Fatalf("viewer POST /telemetry = %d, want 403", code)
	}
	if code, _ := call(http.MethodGet, unitPath+"/telemetry", app, noReadToken, nil); code != http.StatusForbidden {
		t.Fatalf("noRead GET /units/{id}/telemetry = %d, want 403", code)
	}
	if code, _ := call(http.MethodGet, "/api/v1/cpo/cow/telemetry", app, noReadToken, nil); code != http.StatusForbidden {
		t.Fatalf("noRead GET /telemetry = %d, want 403", code)
	}
	if code, _ := call(http.MethodPost, unitPath+"/driver", app, noAssignToken, map[string]any{"driver_id": driver.DriverID.String()}); code != http.StatusForbidden {
		t.Fatalf("noAssign POST /driver = %d, want 403", code)
	}
	if code, _ := call(http.MethodPost, unitPath+"/driver/unassign", app, noAssignToken, map[string]any{"assignment_id": uuid.NewString()}); code != http.StatusForbidden {
		t.Fatalf("noAssign POST /driver/unassign = %d, want 403", code)
	}

	// Telemetry write & reads.
	if code, body := call(http.MethodPost, unitPath+"/telemetry", app, ownerToken, map[string]any{"unknown_field": true}); code != http.StatusBadRequest || errorCode(body) != "invalid_request" {
		t.Fatalf("unknown field POST /telemetry = %d %v, want 400 invalid_request", code, body)
	}
	if code, body := call(http.MethodPost, unitPath+"/telemetry", app, ownerToken, map[string]any{}); code != http.StatusBadRequest || errorCode(body) != "empty_reading" {
		t.Fatalf("empty POST /telemetry = %d %v, want 400 empty_reading", code, body)
	}
	if code, body := call(http.MethodPost, unitPath+"/telemetry", app, ownerToken, map[string]any{"latitude": 0, "longitude": 0}); code != http.StatusBadRequest || errorCode(body) != "invalid_position" {
		t.Fatalf("(0,0) POST /telemetry = %d %v, want 400 invalid_position", code, body)
	}

	code, reading := call(http.MethodPost, unitPath+"/telemetry", app, ownerToken, map[string]any{
		"latitude":        22.5726,
		"longitude":       88.3639,
		"accuracy_meters": 12.5,
		"battery_percent": 78.5,
		"note":            "Manual check",
	})
	if code != http.StatusCreated || reading["source"] != SourceManualOperator {
		t.Fatalf("POST /telemetry = %d %v, want 201 MANUAL_OPERATOR", code, reading)
	}

	if code, view := call(http.MethodGet, unitPath+"/telemetry", app, viewerToken, nil); code != http.StatusOK || view["position"] == nil || view["battery"] == nil {
		t.Fatalf("GET /units/{id}/telemetry = %d %v", code, view)
	}
	if code, hist := call(http.MethodGet, unitPath+"/telemetry/history?kind=POSITION", app, viewerToken, nil); code != http.StatusOK || len(hist["items"].([]any)) != 1 {
		t.Fatalf("GET /units/{id}/telemetry/history = %d %v", code, hist)
	}
	if code, fleet := call(http.MethodGet, "/api/v1/cpo/cow/telemetry", app, viewerToken, nil); code != http.StatusOK || len(fleet["items"].([]any)) < 1 {
		t.Fatalf("GET /telemetry = %d %v", code, fleet)
	}

	// Telemetry query & retired validation.
	if code, body := call(http.MethodGet, unitPath+"/telemetry/history?from=not-a-time", app, viewerToken, nil); code != http.StatusBadRequest || errorCode(body) != "invalid_from" {
		t.Fatalf("bad from = %d %v, want 400 invalid_from", code, body)
	}
	if code, body := call(http.MethodGet, unitPath+"/telemetry/history?kind=FOO", app, viewerToken, nil); code != http.StatusBadRequest || errorCode(body) != "invalid_kind" {
		t.Fatalf("bad kind = %d %v, want 400 invalid_kind", code, body)
	}
	if code, body := call(http.MethodGet, "/api/v1/cpo/cow/telemetry?zone_id=not-a-uuid", app, viewerToken, nil); code != http.StatusBadRequest || errorCode(body) != "invalid_zone_id" {
		t.Fatalf("bad zone_id = %d %v, want 400 invalid_zone_id", code, body)
	}
	if code, body := call(http.MethodGet, "/api/v1/cpo/cow/telemetry?needs_update=maybe", app, viewerToken, nil); code != http.StatusBadRequest || errorCode(body) != "invalid_needs_update" {
		t.Fatalf("bad needs_update = %d %v, want 400 invalid_needs_update", code, body)
	}
	if code, _ := call(http.MethodPost, "/api/v1/cpo/cow/units/"+retireUnit.ID.String()+"/retire", app, ownerToken, map[string]any{"expected_version": 1, "reason": "Retire for telemetry test"}); code != http.StatusOK {
		t.Fatalf("retire unit = %d, want 200", code)
	}
	if code, body := call(http.MethodPost, "/api/v1/cpo/cow/units/"+retireUnit.ID.String()+"/telemetry", app, ownerToken, map[string]any{"battery_percent": 50}); code != http.StatusConflict || errorCode(body) != "unit_retired" {
		t.Fatalf("POST /telemetry retired = %d %v, want 409 unit_retired", code, body)
	}

	// Driver assignment flow.
	if code, emptyView := call(http.MethodGet, unitPath+"/driver", app, viewerToken, nil); code != http.StatusOK || emptyView["assignment"] != nil {
		t.Fatalf("initial GET /driver = %d %v, want null assignment", code, emptyView)
	}
	if code, body := call(http.MethodPost, unitPath+"/driver", app, ownerToken, map[string]any{"extra": true}); code != http.StatusBadRequest || errorCode(body) != "invalid_request" {
		t.Fatalf("unknown field POST /driver = %d %v, want 400 invalid_request", code, body)
	}
	if code, body := call(http.MethodPost, unitPath+"/driver", app, ownerToken, map[string]any{}); code != http.StatusBadRequest || errorCode(body) != "invalid_driver_id" {
		t.Fatalf("missing driver_id POST /driver = %d %v, want 400 invalid_driver_id", code, body)
	}

	code, assignedView := call(http.MethodPost, unitPath+"/driver", app, ownerToken, map[string]any{
		"driver_id": driver.DriverID.String(),
		"note":      "Morning shift",
	})
	if code != http.StatusOK || assignedView["assignment"] == nil {
		t.Fatalf("POST /driver = %d %v, want 200 with assignment", code, assignedView)
	}
	assignmentMap := assignedView["assignment"].(map[string]any)
	assignmentID := assignmentMap["id"].(string)

	if code, body := call(http.MethodPost, unitPath+"/driver", app, ownerToken, map[string]any{"driver_id": driver.DriverID.String()}); code != http.StatusConflict || errorCode(body) != "unit_already_has_driver" {
		t.Fatalf("duplicate POST /driver = %d %v, want 409 unit_already_has_driver", code, body)
	}
	if code, cur := call(http.MethodGet, unitPath+"/driver", app, viewerToken, nil); code != http.StatusOK || cur["assignment"] == nil {
		t.Fatalf("GET /driver = %d %v", code, cur)
	}
	if code, uHist := call(http.MethodGet, unitPath+"/driver/history", app, viewerToken, nil); code != http.StatusOK || len(uHist["items"].([]any)) != 1 {
		t.Fatalf("GET /units/{id}/driver/history = %d %v", code, uHist)
	}
	if code, dHist := call(http.MethodGet, "/api/v1/cpo/cow/drivers/"+driver.DriverID.String()+"/units/history", app, viewerToken, nil); code != http.StatusOK || len(dHist["items"].([]any)) != 1 {
		t.Fatalf("GET /drivers/{id}/units/history = %d %v", code, dHist)
	}

	// Unassign stale/valid & tenant isolation.
	if code, body := call(http.MethodPost, unitPath+"/driver/unassign", app, ownerToken, map[string]any{"assignment_id": uuid.NewString()}); code != http.StatusConflict || errorCode(body) != "assignment_changed" {
		t.Fatalf("stale POST /driver/unassign = %d %v, want 409 assignment_changed", code, body)
	}
	if code, unassigned := call(http.MethodPost, unitPath+"/driver/unassign", app, ownerToken, map[string]any{"assignment_id": assignmentID, "reason": "Shift complete"}); code != http.StatusOK || unassigned["assignment"] != nil {
		t.Fatalf("POST /driver/unassign = %d %v, want 200 assignment null", code, unassigned)
	}
	if code, body := call(http.MethodPost, unitPath+"/driver/unassign", app, ownerToken, map[string]any{"assignment_id": assignmentID}); code != http.StatusConflict || errorCode(body) != "unit_has_no_driver" {
		t.Fatalf("second POST /driver/unassign = %d %v, want 409 unit_has_no_driver", code, body)
	}

	if code, body := call(http.MethodGet, "/api/v1/cpo/cow/units/not-a-uuid/telemetry", app, ownerToken, nil); code != http.StatusNotFound || errorCode(body) != "unit_not_found" {
		t.Fatalf("bad uuid telemetry = %d %v, want 404 unit_not_found", code, body)
	}
	if code, body := call(http.MethodGet, "/api/v1/cpo/cow/drivers/not-a-uuid/units/history", app, ownerToken, nil); code != http.StatusNotFound || errorCode(body) != "driver_not_found" {
		t.Fatalf("bad uuid driver history = %d %v, want 404 driver_not_found", code, body)
	}
	if code, body := call(http.MethodGet, unitPath+"/telemetry", otherTen.cpo.AppID, otherOwnerToken, nil); code != http.StatusNotFound || errorCode(body) != "unit_not_found" {
		t.Fatalf("cross-CPO telemetry = %d %v, want 404 unit_not_found", code, body)
	}
	if code, body := call(http.MethodGet, "/api/v1/cpo/cow/drivers/"+otherDriver.DriverID.String()+"/units/history", app, ownerToken, nil); code != http.StatusNotFound || errorCode(body) != "driver_not_found" {
		t.Fatalf("cross-CPO driver history = %d %v, want 404 driver_not_found", code, body)
	}
}
