package cowpricing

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

func TestCPOZonePricingAndRoamingPolicyRoutesWithPostgreSQL(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	f := newFixture(t)
	ten := f.tenant(true)
	otherTen := f.tenant(true)
	zone := f.zone(ten, "Salt Lake Pricing", ten.gst)
	otherZone := f.zone(otherTen, "Other CPO Zone", otherTen.gst)
	groupID := f.userGroup(ten.cpo.ID, true)

	tokens, err := security.NewTokenManager(
		"cow-pricing-test",
		"cow-pricing-test-api",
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
			Issuer:          "cow-pricing-test",
			Audience:        "cow-pricing-test-api",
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
	noPricingReadToken := issueToken(f.staff(ten.cpo.ID, constants.CPORoleViewer, cpopermissions.CowPricingRead))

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
	zoneBase := "/api/v1/cpo/cow/zones/" + zone.ID.String()

	// 1. Create FIXED default (201), create ROAMING default with slabs (201), duplicate -> 409 price_sheet_exists.
	fixedReq := map[string]any{
		"channel":        "FIXED",
		"price_type":     "energy",
		"price_per_unit": "18.50",
	}
	code, fixedSheet := call(http.MethodPost, zoneBase+"/price-sheets", app, ownerToken, fixedReq)
	if code != http.StatusCreated || fixedSheet["channel"] != "FIXED" {
		t.Fatalf("POST FIXED price-sheet = %d %v", code, fixedSheet)
	}
	fixedSheetID := fixedSheet["id"].(string)

	roamingReq := map[string]any{
		"channel":        "ROAMING",
		"price_type":     "energy",
		"price_per_unit": "22.50",
		"transport_fee":  "120.00",
		"visit_fee":      "30.00",
		"slabs": []map[string]any{
			{"from_km": 0, "to_km": 3, "minimum_charge": "0"},
			{"from_km": 3, "to_km": 10.5, "minimum_charge": "150"},
			{"from_km": 10.5, "to_km": nil, "minimum_charge": "200.50"},
		},
		"note": "Launch prices",
	}
	code, roamingSheet := call(http.MethodPost, zoneBase+"/price-sheets", app, ownerToken, roamingReq)
	if code != http.StatusCreated || roamingSheet["channel"] != "ROAMING" {
		t.Fatalf("POST ROAMING price-sheet = %d %v", code, roamingSheet)
	}
	if code, body := call(http.MethodPost, zoneBase+"/price-sheets", app, ownerToken, fixedReq); code != http.StatusConflict || errorCode(body) != "price_sheet_exists" {
		t.Fatalf("duplicate POST price-sheet = %d %v, want 409 price_sheet_exists", code, body)
	}

	if code, listBody := call(http.MethodGet, zoneBase+"/price-sheets", app, ownerToken, nil); code != http.StatusOK || len(listBody["items"].([]any)) != 2 {
		t.Fatalf("GET /zones/{id}/price-sheets = %d %v", code, listBody)
	}
	if code, gotSheet := call(http.MethodGet, "/api/v1/cpo/cow/price-sheets/"+fixedSheetID, app, ownerToken, nil); code != http.StatusOK || gotSheet["id"] != fixedSheetID {
		t.Fatalf("GET /price-sheets/{id} = %d %v", code, gotSheet)
	}

	// 2. GET /zones/:zone_id/pricing-readiness before and after PUT /roaming-policy: roaming.ready false -> true.
	code, beforeReady := call(http.MethodGet, zoneBase+"/pricing-readiness", app, ownerToken, nil)
	if code != http.StatusOK || beforeReady["roaming"].(map[string]any)["ready"] != false {
		t.Fatalf("readiness before policy = %d %v, want roaming.ready=false", code, beforeReady)
	}
	policyReq := map[string]any{
		"no_show_wait_minutes":               15,
		"arrival_geofence_meters":            150,
		"safety_buffer_amount":               "25.00",
		"en_route_cancel_charges_visit_fees": true,
		"no_show_charges_visit_fees":         false,
	}
	code, cpoPolicy := call(http.MethodPut, "/api/v1/cpo/cow/roaming-policy", app, ownerToken, policyReq)
	if code != http.StatusOK || int64(cpoPolicy["version"].(float64)) != 1 {
		t.Fatalf("PUT /roaming-policy = %d %v", code, cpoPolicy)
	}
	cpoPolicyID := cpoPolicy["id"].(string)
	if code, gotPolicy := call(http.MethodGet, "/api/v1/cpo/cow/roaming-policy", app, ownerToken, nil); code != http.StatusOK || gotPolicy["id"] != cpoPolicyID {
		t.Fatalf("GET /roaming-policy = %d %v", code, gotPolicy)
	}
	code, afterReady := call(http.MethodGet, zoneBase+"/pricing-readiness", app, ownerToken, nil)
	if code != http.StatusOK || afterReady["roaming"].(map[string]any)["ready"] != true {
		t.Fatalf("readiness after policy = %d %v, want roaming.ready=true", code, afterReady)
	}

	// 3. Publish with stale expected_version -> 409; with future effective_from -> scheduled has 1 item.
	if code, body := call(http.MethodPost, "/api/v1/cpo/cow/price-sheets/"+fixedSheetID+"/versions", app, ownerToken, map[string]any{
		"expected_version": 99,
		"price_type":       "energy",
		"price_per_unit":   "19.00",
	}); code != http.StatusConflict || errorCode(body) != "price_sheet_version_conflict" {
		t.Fatalf("stale publish = %d %v, want 409 price_sheet_version_conflict", code, body)
	}
	futureTime := f.now().Add(48 * time.Hour).UTC().Format(time.RFC3339)
	code, scheduledSheet := call(http.MethodPost, "/api/v1/cpo/cow/price-sheets/"+fixedSheetID+"/versions", app, ownerToken, map[string]any{
		"expected_version": 1,
		"effective_from":   futureTime,
		"price_type":       "energy",
		"price_per_unit":   "20.00",
	})
	if code != http.StatusCreated || len(scheduledSheet["scheduled"].([]any)) != 1 {
		t.Fatalf("future publish = %d %v, want 1 scheduled item", code, scheduledSheet)
	}
	if code, vers := call(http.MethodGet, "/api/v1/cpo/cow/price-sheets/"+fixedSheetID+"/versions", app, ownerToken, nil); code != http.StatusOK || len(vers["items"].([]any)) != 2 {
		t.Fatalf("GET /price-sheets/{id}/versions = %d %v", code, vers)
	}

	// 4. Group override create, status INACTIVE (200), Zone default status -> 409 default_price_sheet_always_active.
	code, groupSheet := call(http.MethodPost, zoneBase+"/price-sheets", app, ownerToken, map[string]any{
		"channel":        "FIXED",
		"user_group_id":  groupID.String(),
		"price_type":     "energy",
		"price_per_unit": "16.00",
	})
	if code != http.StatusCreated || groupSheet["is_group_override"] != true {
		t.Fatalf("POST group override = %d %v", code, groupSheet)
	}
	groupSheetID := groupSheet["id"].(string)
	code, inactivated := call(http.MethodPost, "/api/v1/cpo/cow/price-sheets/"+groupSheetID+"/status", app, ownerToken, map[string]any{
		"expected_version": 1,
		"status":           "INACTIVE",
		"reason":           "Promo ended",
	})
	if code != http.StatusOK || inactivated["status"] != "INACTIVE" {
		t.Fatalf("POST override status INACTIVE = %d %v", code, inactivated)
	}
	if code, body := call(http.MethodPost, "/api/v1/cpo/cow/price-sheets/"+fixedSheetID+"/status", app, ownerToken, map[string]any{
		"expected_version": 2,
		"status":           "INACTIVE",
		"reason":           "Try disable default",
	}); code != http.StatusConflict || errorCode(body) != "default_price_sheet_always_active" {
		t.Fatalf("POST default status INACTIVE = %d %v, want 409 default_price_sheet_always_active", code, body)
	}

	// 5. Policy versions page with limit=1 returns next_cursor (also exercise Zone override PUT/GET/status).
	code, cpoPolicyV2 := call(http.MethodPut, "/api/v1/cpo/cow/roaming-policy", app, ownerToken, map[string]any{
		"expected_version":                   1,
		"no_show_wait_minutes":               20,
		"arrival_geofence_meters":            200,
		"safety_buffer_amount":               "30.00",
		"en_route_cancel_charges_visit_fees": false,
		"no_show_charges_visit_fees":         true,
	})
	if code != http.StatusOK || int64(cpoPolicyV2["version"].(float64)) != 2 {
		t.Fatalf("PUT /roaming-policy v2 = %d %v", code, cpoPolicyV2)
	}
	code, policyPage := call(http.MethodGet, "/api/v1/cpo/cow/roaming-policies/"+cpoPolicyID+"/versions?limit=1", app, ownerToken, nil)
	if code != http.StatusOK || policyPage["next_cursor"] == nil {
		t.Fatalf("GET /roaming-policies/{id}/versions?limit=1 = %d %v, want next_cursor", code, policyPage)
	}
	if code, zPolicy := call(http.MethodPut, zoneBase+"/roaming-policy", app, ownerToken, policyReq); code != http.StatusOK || zPolicy["scope"] != "ZONE" {
		t.Fatalf("PUT /zones/{id}/roaming-policy = %d %v", code, zPolicy)
	}
	if code, zView := call(http.MethodGet, zoneBase+"/roaming-policy", app, ownerToken, nil); code != http.StatusOK || zView["effective_scope"] != "ZONE" {
		t.Fatalf("GET /zones/{id}/roaming-policy = %d %v", code, zView)
	}
	if code, zOff := call(http.MethodPost, zoneBase+"/roaming-policy/status", app, ownerToken, map[string]any{
		"expected_version": 1,
		"status":           "INACTIVE",
		"reason":           "Use CPO rules",
	}); code != http.StatusOK || zOff["status"] != "INACTIVE" {
		t.Fatalf("POST /zones/{id}/roaming-policy/status = %d %v", code, zOff)
	}

	// 6. Staff with cow.pricing.read denied -> 403 on route 1; no bearer -> 401; wrong CPO's zone -> 404; zone_id=not-a-uuid -> 404.
	if code, _ := call(http.MethodGet, zoneBase+"/price-sheets", app, noPricingReadToken, nil); code != http.StatusForbidden {
		t.Fatalf("denied cow.pricing.read GET /price-sheets = %d, want 403", code)
	}
	if code, _ := call(http.MethodGet, zoneBase+"/price-sheets", app, "", nil); code != http.StatusUnauthorized {
		t.Fatalf("no bearer GET /price-sheets = %d, want 401", code)
	}
	if code, body := call(http.MethodGet, "/api/v1/cpo/cow/zones/"+otherZone.ID.String()+"/price-sheets", app, ownerToken, nil); code != http.StatusNotFound || errorCode(body) != "zone_not_found" {
		t.Fatalf("other CPO zone GET /price-sheets = %d %v, want 404 zone_not_found", code, body)
	}
	if code, body := call(http.MethodGet, "/api/v1/cpo/cow/zones/not-a-uuid/price-sheets", app, ownerToken, nil); code != http.StatusNotFound || errorCode(body) != "zone_not_found" {
		t.Fatalf("invalid uuid GET /price-sheets = %d %v, want 404 zone_not_found", code, body)
	}

	// 7. ROAMING settings routes (5): GET/PUT CPO-wide, GET/PUT Zone, versions.
	noSettingsManageToken := issueToken(f.staff(ten.cpo.ID, constants.CPORoleViewer, cpopermissions.CowSystemSettingsManage))

	if code, body := call(http.MethodGet, "/api/v1/cpo/cow/roaming-settings", app, ownerToken, nil); code != http.StatusOK || body["effective"] == nil {
		t.Fatalf("GET /roaming-settings = %d %v, want 200 with effective settings", code, body)
	}
	settingsReq := map[string]any{
		"offer_seconds": 90,
	}
	code, savedSettings := call(http.MethodPut, "/api/v1/cpo/cow/roaming-settings", app, ownerToken, settingsReq)
	if code != http.StatusOK {
		t.Fatalf("PUT /roaming-settings first save = %d %v, want 200", code, savedSettings)
	}
	defaultMap, ok := savedSettings["cpo_default"].(map[string]any)
	if !ok || defaultMap["id"] == nil {
		t.Fatalf("PUT /roaming-settings missing cpo_default row: %v", savedSettings)
	}
	settingsID := defaultMap["id"].(string)

	// Stale expected_version -> 409 roaming_settings_version_conflict.
	if code, body := call(http.MethodPut, "/api/v1/cpo/cow/roaming-settings", app, ownerToken, map[string]any{
		"expected_version": 99,
		"offer_seconds":    100,
	}); code != http.StatusConflict || errorCode(body) != "roaming_settings_version_conflict" {
		t.Fatalf("stale PUT /roaming-settings = %d %v, want 409 roaming_settings_version_conflict", code, body)
	}

	// Invalid offer_seconds -> 400 invalid_roaming_settings.
	if code, body := call(http.MethodPut, "/api/v1/cpo/cow/roaming-settings", app, ownerToken, map[string]any{
		"expected_version": 1,
		"offer_seconds":    5,
	}); code != http.StatusBadRequest || errorCode(body) != "invalid_roaming_settings" {
		t.Fatalf("invalid offer_seconds PUT /roaming-settings = %d %v, want 400 invalid_roaming_settings", code, body)
	}

	// Role without cow.system.settings.manage -> 403.
	if code, _ := call(http.MethodPut, "/api/v1/cpo/cow/roaming-settings", app, noSettingsManageToken, map[string]any{
		"offer_seconds": 90,
	}); code != http.StatusForbidden {
		t.Fatalf("denied cow.system.settings.manage PUT /roaming-settings = %d, want 403", code)
	}

	// GET/PUT Zone settings on another CPO's zone -> 404 zone_not_found.
	otherZoneSettingsPath := "/api/v1/cpo/cow/zones/" + otherZone.ID.String() + "/roaming-settings"
	if code, body := call(http.MethodGet, otherZoneSettingsPath, app, ownerToken, nil); code != http.StatusNotFound || errorCode(body) != "zone_not_found" {
		t.Fatalf("other CPO zone GET /roaming-settings = %d %v, want 404 zone_not_found", code, body)
	}
	if code, body := call(http.MethodPut, otherZoneSettingsPath, app, ownerToken, map[string]any{
		"offer_seconds": 90,
	}); code != http.StatusNotFound || errorCode(body) != "zone_not_found" {
		t.Fatalf("other CPO zone PUT /roaming-settings = %d %v, want 404 zone_not_found", code, body)
	}

	// Versions 200 with items, and unknown settings_id -> 404 roaming_settings_not_found.
	if code, body := call(http.MethodGet, "/api/v1/cpo/cow/roaming-settings/"+settingsID+"/versions", app, ownerToken, nil); code != http.StatusOK {
		t.Fatalf("GET /roaming-settings/{id}/versions = %d %v, want 200", code, body)
	} else if items, ok := body["items"].([]any); !ok || len(items) == 0 {
		t.Fatalf("GET /roaming-settings/{id}/versions missing items: %v", body)
	}
	if code, body := call(http.MethodGet, "/api/v1/cpo/cow/roaming-settings/"+uuid.NewString()+"/versions", app, ownerToken, nil); code != http.StatusNotFound || errorCode(body) != "roaming_settings_not_found" {
		t.Fatalf("unknown settings_id GET /versions = %d %v, want 404 roaming_settings_not_found", code, body)
	}
}
