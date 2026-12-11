package driverduty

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
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func TestCPOStaffDutyRoutesWithPostgreSQL(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	f := newFixture(t)
	tenant := f.tenant()
	otherTenant := f.tenant()

	driver1 := f.driver(tenant)
	f.activate(tenant, driver1)
	driver2 := f.driver(tenant)
	f.activate(tenant, driver2)
	otherDriver := f.driver(otherTenant)
	f.activate(otherTenant, otherDriver)

	// Start an active shift for driver1 so ListRoster / GetRosterDriver / EndDriverDuty / SuspendDriver can exercise it.
	if _, err := f.service.StartOwnDuty(t.Context(), driver1); err != nil {
		t.Fatalf("start driver1 duty: %v", err)
	}
	f.advance(time.Minute)

	tokens, err := security.NewTokenManager(
		"cpo-duty-test",
		"cpo-duty-test-api",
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
			Issuer:          "cpo-duty-test",
			Audience:        "cpo-duty-test-api",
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

	issueStaffToken := func(p auth.Principal) string {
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

	ownerToken := issueStaffToken(tenant.owner)
	viewer := f.staff(tenant.cpo.ID, constants.CPORoleViewer)
	viewerToken := issueStaffToken(viewer)
	deniedReader := f.staff(tenant.cpo.ID, constants.CPORoleOwner, cpopermissions.CowDriversRead)
	deniedReaderToken := issueStaffToken(deniedReader)

	// Driver token must be rejected on CPO routes.
	driverTokens, err := security.NewTokenManager(
		"cpo-duty-test",
		"cpo-duty-test"+driverauth.AudienceSuffix,
		15*time.Minute,
		[]byte(strings.Repeat("s", 32)),
		[]byte(strings.Repeat("e", 32)),
	)
	if err != nil {
		t.Fatalf("create driver token manager: %v", err)
	}
	driverSessionID := uuid.New()
	now := time.Now().UTC()
	if err := f.database.Exec(
		`INSERT INTO cow_driver_auth_sessions (id, cpo_id, driver_id, token_version, created_at, last_seen_at, expires_at)
		 VALUES (?, ?, ?, 1, ?, ?, ?)`,
		driverSessionID, tenant.cpo.ID, driver1.DriverID, now, now, now.Add(time.Hour),
	).Error; err != nil {
		t.Fatalf("insert driver session: %v", err)
	}
	cpoID := tenant.cpo.ID
	driverToken, _, err := driverTokens.Issue(now, driver1.DriverID, driverSessionID, constants.AuthScopeDriver, &cpoID, nil, 1)
	if err != nil {
		t.Fatalf("issue driver token: %v", err)
	}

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
			code, _ := e["code"].(string)
			return code
		}
		return ""
	}

	app := tenant.cpo.AppID

	// 1. Auth, X-CPO-App-ID, Driver-token rejection, and permission checks across all 8 routes.
	allRoutes := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/cpo/cow/drivers"},
		{http.MethodGet, "/api/v1/cpo/cow/drivers/" + driver1.DriverID.String()},
		{http.MethodGet, "/api/v1/cpo/cow/drivers/" + driver1.DriverID.String() + "/duty"},
		{http.MethodPost, "/api/v1/cpo/cow/drivers/" + driver1.DriverID.String() + "/end-duty"},
		{http.MethodPost, "/api/v1/cpo/cow/drivers/" + driver1.DriverID.String() + "/suspend"},
		{http.MethodPost, "/api/v1/cpo/cow/drivers/" + driver1.DriverID.String() + "/reinstate"},
		{http.MethodGet, "/api/v1/cpo/cow/duty-policy"},
		{http.MethodPut, "/api/v1/cpo/cow/duty-policy"},
	}
	for _, rt := range allRoutes {
		if code, _ := call(rt.method, rt.path, app, "", nil); code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s %s = %d, want 401", rt.method, rt.path, code)
		}
		if code, _ := call(rt.method, rt.path, app, driverToken, nil); code != http.StatusUnauthorized {
			t.Fatalf("driver token on %s %s = %d, want 401", rt.method, rt.path, code)
		}
	}
	if code, body := call(http.MethodGet, "/api/v1/cpo/cow/drivers", "", ownerToken, nil); code != http.StatusBadRequest || errorCode(body) != "missing_cpo_app_id" {
		t.Fatalf("missing app ID GET /drivers = %d %v, want 400 missing_cpo_app_id", code, body)
	}
	if code, body := call(http.MethodGet, "/api/v1/cpo/cow/drivers", otherTenant.cpo.AppID, ownerToken, nil); code != http.StatusForbidden || errorCode(body) != "cpo_app_id_mismatch" {
		t.Fatalf("wrong app ID GET /drivers = %d %v, want 403 cpo_app_id_mismatch", code, body)
	}
	if code, _ := call(http.MethodGet, "/api/v1/cpo/cow/drivers", app, deniedReaderToken, nil); code != http.StatusForbidden {
		t.Fatalf("denied cow.drivers.read = %d, want 403", code)
	}
	if code, _ := call(http.MethodPost, "/api/v1/cpo/cow/drivers/"+driver1.DriverID.String()+"/suspend", app, viewerToken, map[string]any{"expected_version": 1, "reason": "No perm"}); code != http.StatusForbidden {
		t.Fatalf("viewer suspend = %d, want 403", code)
	}
	if code, _ := call(http.MethodPost, "/api/v1/cpo/cow/drivers/"+driver1.DriverID.String()+"/end-duty", app, viewerToken, map[string]any{"expected_version": 1, "reason": "No perm"}); code != http.StatusForbidden {
		t.Fatalf("viewer end-duty = %d, want 403", code)
	}
	if code, _ := call(http.MethodPut, "/api/v1/cpo/cow/duty-policy", app, viewerToken, map[string]any{"expected_version": 0, "max_continuous_duty_minutes": 600}); code != http.StatusForbidden {
		t.Fatalf("viewer PUT duty-policy = %d, want 403", code)
	}

	// 2. ListRoster with repeatable & comma-separated status, on_duty, limit=1 walking until next_cursor is null.
	var walked int
	cursor := ""
	for {
		path := "/api/v1/cpo/cow/drivers?status=ACTIVE&status=SUSPENDED&limit=1"
		if cursor != "" {
			path = "/api/v1/cpo/cow/drivers?status=ACTIVE,SUSPENDED&limit=1&cursor=" + cursor
		}
		code, page := call(http.MethodGet, path, app, viewerToken, nil)
		if code != http.StatusOK {
			t.Fatalf("GET %s = %d %v", path, code, page)
		}
		items, _ := page["items"].([]any)
		for _, rawItem := range items {
			item, _ := rawItem.(map[string]any)
			driverObj, _ := item["driver"].(map[string]any)
			if driverObj["phone"] != "+919800000001" {
				t.Fatalf("expected driver.phone=+919800000001 in GET /drivers, got %v", driverObj)
			}
		}
		walked += len(items)
		next, _ := page["next_cursor"].(string)
		if next == "" {
			if page["next_cursor"] != nil {
				t.Fatalf("expected next_cursor null on last page, got %v", page["next_cursor"])
			}
			break
		}
		cursor = next
	}
	if walked != 2 {
		t.Fatalf("walked %d roster rows with limit=1, want 2", walked)
	}
	if code, body := call(http.MethodGet, "/api/v1/cpo/cow/drivers?on_duty=maybe", app, viewerToken, nil); code != http.StatusBadRequest || errorCode(body) != "invalid_on_duty" {
		t.Fatalf("invalid on_duty = %d %v, want 400 invalid_on_duty", code, body)
	}
	if code, body := call(http.MethodGet, "/api/v1/cpo/cow/drivers?limit=abc", app, viewerToken, nil); code != http.StatusBadRequest || errorCode(body) != "invalid_limit" {
		t.Fatalf("invalid limit = %d %v, want 400 invalid_limit", code, body)
	}

	// 3. GetRosterDriver: valid (Viewer & Owner), non-UUID -> 404 driver_not_found, cross-CPO -> 404 driver_not_found.
	if code, body := call(http.MethodGet, "/api/v1/cpo/cow/drivers/not-a-uuid", app, ownerToken, nil); code != http.StatusNotFound || errorCode(body) != "driver_not_found" {
		t.Fatalf("non-UUID driver_id = %d %v, want 404 driver_not_found", code, body)
	}
	if code, body := call(http.MethodGet, "/api/v1/cpo/cow/drivers/"+otherDriver.DriverID.String(), app, ownerToken, nil); code != http.StatusNotFound || errorCode(body) != "driver_not_found" {
		t.Fatalf("cross-CPO driver_id = %d %v, want 404 driver_not_found", code, body)
	}
	if code, viewerDetail := call(http.MethodGet, "/api/v1/cpo/cow/drivers/"+driver1.DriverID.String(), app, viewerToken, nil); code != http.StatusOK || viewerDetail["status"] != StatusActive {
		t.Fatalf("Viewer GET /drivers/{id} = %d %v", code, viewerDetail)
	}
	code, detail := call(http.MethodGet, "/api/v1/cpo/cow/drivers/"+driver1.DriverID.String(), app, ownerToken, nil)
	if code != http.StatusOK || detail["status"] != StatusActive || detail["duty"] == nil {
		t.Fatalf("GET /drivers/{id} = %d %v", code, detail)
	}

	// 4. ListDriverDuty (Viewer & Owner).
	if code, viewerDuty := call(http.MethodGet, "/api/v1/cpo/cow/drivers/"+driver1.DriverID.String()+"/duty?limit=10", app, viewerToken, nil); code != http.StatusOK {
		t.Fatalf("Viewer GET /drivers/{id}/duty = %d %v", code, viewerDuty)
	}
	code, dutyPage := call(http.MethodGet, "/api/v1/cpo/cow/drivers/"+driver1.DriverID.String()+"/duty?limit=10", app, ownerToken, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /drivers/{id}/duty = %d %v", code, dutyPage)
	}
	if dutyItems, _ := dutyPage["items"].([]any); len(dutyItems) != 1 {
		t.Fatalf("expected 1 shift in duty history, got %v", dutyPage)
	}

	// 5. EndDriverDuty: missing body / unknown field -> 400, stale version -> 409, valid -> 200, Driver history shows end_note.
	if code, body := call(http.MethodPost, "/api/v1/cpo/cow/drivers/"+driver1.DriverID.String()+"/end-duty", app, ownerToken, nil); code != http.StatusBadRequest || errorCode(body) != "invalid_request" {
		t.Fatalf("end-duty empty body = %d %v, want 400 invalid_request", code, body)
	}
	if code, body := call(http.MethodPost, "/api/v1/cpo/cow/drivers/"+driver1.DriverID.String()+"/end-duty", app, ownerToken, map[string]any{"expected_version": 1, "reason": "ok", "extra": 1}); code != http.StatusBadRequest || errorCode(body) != "invalid_request" {
		t.Fatalf("end-duty unknown field = %d %v, want 400 invalid_request", code, body)
	}
	if code, body := call(http.MethodPost, "/api/v1/cpo/cow/drivers/"+driver1.DriverID.String()+"/end-duty", app, ownerToken, map[string]any{"expected_version": 99, "reason": "Shift ended"}); code != http.StatusConflict || errorCode(body) != "driver_version_conflict" {
		t.Fatalf("end-duty stale version = %d %v, want 409 driver_version_conflict", code, body)
	}
	v1 := int64(detail["version"].(float64))
	code, endedDetail := call(http.MethodPost, "/api/v1/cpo/cow/drivers/"+driver1.DriverID.String()+"/end-duty", app, ownerToken, map[string]any{"expected_version": v1, "reason": "Dispatcher ended shift"})
	if code != http.StatusOK || endedDetail["duty"] != nil {
		t.Fatalf("end-duty valid = %d %v", code, endedDetail)
	}
	ownHistory, err := f.service.ListOwnDuty(t.Context(), driver1, 10, "")
	if err != nil || len(ownHistory.Items) != 1 || ownHistory.Items[0].EndNote == nil || *ownHistory.Items[0].EndNote != "Dispatcher ended shift" {
		t.Fatalf("Driver own history after end-duty = %+v, err=%v", ownHistory, err)
	}

	// 6. SuspendDriver (without reason -> 400 invalid_reason, valid -> 200, double-suspend -> 409).
	if _, err := f.service.StartOwnDuty(t.Context(), driver1); err != nil {
		t.Fatalf("restart driver1 duty: %v", err)
	}
	// Re-read after StartOwnDuty because starting duty increments the roster version.
	code, refreshedDetail := call(http.MethodGet, "/api/v1/cpo/cow/drivers/"+driver1.DriverID.String(), app, ownerToken, nil)
	if code != http.StatusOK || refreshedDetail["duty"] == nil {
		t.Fatalf("GET /drivers/{id} after StartOwnDuty = %d %v", code, refreshedDetail)
	}
	v2 := int64(refreshedDetail["version"].(float64))
	if code, body := call(http.MethodPost, "/api/v1/cpo/cow/drivers/"+driver1.DriverID.String()+"/suspend", app, ownerToken, map[string]any{"expected_version": v2}); code != http.StatusBadRequest || errorCode(body) != "invalid_reason" {
		t.Fatalf("suspend without reason = %d %v, want 400 invalid_reason", code, body)
	}
	code, suspendedDetail := call(http.MethodPost, "/api/v1/cpo/cow/drivers/"+driver1.DriverID.String()+"/suspend", app, ownerToken, map[string]any{"expected_version": v2, "reason": "Safety audit hold"})
	if code != http.StatusOK || suspendedDetail["status"] != StatusSuspended || suspendedDetail["duty"] != nil {
		t.Fatalf("suspend valid = %d %v", code, suspendedDetail)
	}
	v3 := int64(suspendedDetail["version"].(float64))
	if code, body := call(http.MethodPost, "/api/v1/cpo/cow/drivers/"+driver1.DriverID.String()+"/suspend", app, ownerToken, map[string]any{"expected_version": v3, "reason": "Duplicate"}); code != http.StatusConflict || errorCode(body) != "invalid_driver_transition" {
		t.Fatalf("double suspend = %d %v, want 409 invalid_driver_transition", code, body)
	}

	// 7. ReinstateDriver.
	code, reinstatedDetail := call(http.MethodPost, "/api/v1/cpo/cow/drivers/"+driver1.DriverID.String()+"/reinstate", app, ownerToken, map[string]any{"expected_version": v3, "reason": "Cleared"})
	if code != http.StatusOK || reinstatedDetail["status"] != StatusActive {
		t.Fatalf("reinstate valid = %d %v", code, reinstatedDetail)
	}
	v4 := int64(reinstatedDetail["version"].(float64))

	// 7b. SetDriverModeSwitch.
	modeSwitchPath := "/api/v1/cpo/cow/drivers/" + driver1.DriverID.String() + "/mode-switch"
	if code, body := call(http.MethodPost, modeSwitchPath, app, ownerToken, map[string]any{"expected_version": v4, "allowed": false}); code != http.StatusBadRequest || errorCode(body) != "invalid_reason" {
		t.Fatalf("mode-switch without reason = %d %v, want 400 invalid_reason", code, body)
	}
	if code, body := call(http.MethodPost, modeSwitchPath, app, ownerToken, map[string]any{"expected_version": v4, "reason": "Keep FIXED"}); code != http.StatusBadRequest || errorCode(body) != "invalid_allowed" {
		t.Fatalf("mode-switch without allowed = %d %v, want 400 invalid_allowed", code, body)
	}
	if code, _ := call(http.MethodPost, modeSwitchPath, app, viewerToken, map[string]any{"expected_version": v4, "allowed": false, "reason": "No perm"}); code != http.StatusForbidden {
		t.Fatalf("viewer mode-switch = %d, want 403", code)
	}
	if code, body := call(http.MethodPost, "/api/v1/cpo/cow/drivers/"+otherDriver.DriverID.String()+"/mode-switch", app, ownerToken, map[string]any{"expected_version": 1, "allowed": false, "reason": "Foreign"}); code != http.StatusNotFound || errorCode(body) != "driver_not_found" {
		t.Fatalf("foreign driver mode-switch = %d %v, want 404 driver_not_found", code, body)
	}
	code, modeSwitchedDetail := call(http.MethodPost, modeSwitchPath, app, ownerToken, map[string]any{"expected_version": v4, "allowed": false, "reason": "Keep the van FIXED this week"})
	if code != http.StatusOK || modeSwitchedDetail["mode_switch_allowed"] != false {
		t.Fatalf("mode-switch valid = %d %v", code, modeSwitchedDetail)
	}
	v5 := int64(modeSwitchedDetail["version"].(float64))
	if code, body := call(http.MethodPost, modeSwitchPath, app, ownerToken, map[string]any{"expected_version": v4, "allowed": true, "reason": "Stale"}); code != http.StatusConflict || errorCode(body) != "driver_version_conflict" {
		t.Fatalf("mode-switch stale version = %d %v, want 409 driver_version_conflict", code, body)
	}
	if code, body := call(http.MethodPost, modeSwitchPath, app, ownerToken, map[string]any{"expected_version": v5, "allowed": false, "reason": "Repeat"}); code != http.StatusConflict || errorCode(body) != "mode_switch_unchanged" {
		t.Fatalf("mode-switch unchanged = %d %v, want 409 mode_switch_unchanged", code, body)
	}

	// 8. GetDutyPolicy (default) & 9. UpdateDutyPolicy (create, conflict, invalid).
	code, policy := call(http.MethodGet, "/api/v1/cpo/cow/duty-policy", app, ownerToken, nil)
	if code != http.StatusOK || policy["is_default"] != true || int(policy["max_continuous_duty_minutes"].(float64)) != DefaultMaxContinuousDutyMinutes {
		t.Fatalf("GET /duty-policy default = %d %v", code, policy)
	}
	if code, body := call(http.MethodPut, "/api/v1/cpo/cow/duty-policy", app, ownerToken, map[string]any{"expected_version": 0, "max_continuous_duty_minutes": 30}); code != http.StatusBadRequest || errorCode(body) != "invalid_duty_policy" {
		t.Fatalf("PUT /duty-policy invalid minutes = %d %v, want 400 invalid_duty_policy", code, body)
	}
	code, updatedPolicy := call(http.MethodPut, "/api/v1/cpo/cow/duty-policy", app, ownerToken, map[string]any{"expected_version": 0, "max_continuous_duty_minutes": 600})
	if code != http.StatusOK || updatedPolicy["is_default"] != false || int(updatedPolicy["version"].(float64)) != 1 || int(updatedPolicy["max_continuous_duty_minutes"].(float64)) != 600 {
		t.Fatalf("PUT /duty-policy create = %d %v", code, updatedPolicy)
	}
	if code, body := call(http.MethodPut, "/api/v1/cpo/cow/duty-policy", app, ownerToken, map[string]any{"expected_version": 0, "max_continuous_duty_minutes": 720}); code != http.StatusConflict || errorCode(body) != "duty_policy_version_conflict" {
		t.Fatalf("PUT /duty-policy stale version = %d %v, want 409 duty_policy_version_conflict", code, body)
	}

	// Disabled CoW grant blocks CPO routes.
	if err := f.database.Exec(`UPDATE cpo_module_entitlements SET enabled = false WHERE cpo_id = ? AND module_key = 'cow'`, tenant.cpo.ID).Error; err != nil {
		t.Fatal(err)
	}
	if code, _ := call(http.MethodGet, "/api/v1/cpo/cow/drivers", app, ownerToken, nil); code != http.StatusForbidden {
		t.Fatalf("disabled CoW grant GET /drivers = %d, want 403", code)
	}
}
