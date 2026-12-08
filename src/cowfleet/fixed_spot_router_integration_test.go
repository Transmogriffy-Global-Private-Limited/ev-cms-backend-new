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
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// driverRouter mounts the cowfleet Driver routes with a real Driver session
// for the principal and returns a sender that sends appID as X-CPO-App-ID.
func (f *fixture) driverRouter(principal driverauth.Principal, appID string) func(method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	box, err := security.NewSecretBox("spot-test", []byte(strings.Repeat("m", 32)))
	if err != nil {
		f.t.Fatal(err)
	}
	tokens, err := security.NewTokenManager("spot-test", "spot-test"+driverauth.AudienceSuffix, 15*time.Minute, []byte(strings.Repeat("s", 32)), []byte(strings.Repeat("e", 32)))
	if err != nil {
		f.t.Fatal(err)
	}
	authService, err := driverauth.NewService(f.database, config.Auth{OTPHMACKey: []byte(strings.Repeat("o", 32)), SessionTTL: time.Hour, RateLimitWindow: time.Minute, RateLimitMax: 100}, true, cmsmail.NewOutbox(box), tokens)
	if err != nil {
		f.t.Fatal(err)
	}
	now := time.Now().UTC()
	sessionID := uuid.New()
	if err := f.database.Exec(`INSERT INTO cow_driver_auth_sessions (id, cpo_id, driver_id, token_version, created_at, last_seen_at, expires_at)
        VALUES (?, ?, ?, 1, ?, ?, ?)`, sessionID, principal.CPOID, principal.DriverID, now, now, now.Add(time.Hour)).Error; err != nil {
		f.t.Fatal(err)
	}
	cpoID := principal.CPOID
	token, _, err := tokens.Issue(now, principal.DriverID, sessionID, constants.AuthScopeDriver, &cpoID, nil, 1)
	if err != nil {
		f.t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	RegisterDriverRoutes(router.Group("/api/v1/driver"), authService, f.service)
	return func(method, path, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, bytes.NewReader([]byte(body)))
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set(driverauth.CPOAppIDHeader, appID)
		if body != "" {
			request.Header.Set("Content-Type", "application/json")
		}
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		return recorder
	}
}

func TestDriverFixedSpotRoutesWithPostgreSQL(t *testing.T) {
	f := newFixture(t)
	w := f.spotWorld("SPOT-HTTP")
	send := f.driverRouter(w.driver, w.driver.CPOAppID)
	decode := func(recorder *httptest.ResponseRecorder) map[string]any {
		var body map[string]any
		_ = json.Unmarshal(recorder.Body.Bytes(), &body)
		return body
	}
	errorCode := func(recorder *httptest.ResponseRecorder) string {
		if e, ok := decode(recorder)["error"].(map[string]any); ok {
			code, _ := e["code"].(string)
			return code
		}
		return ""
	}

	if r := send(http.MethodGet, "/api/v1/driver/unit", ""); r.Code != http.StatusOK || decode(r)["fixed_spot"] != nil ||
		!strings.Contains(r.Body.String(), `"fixed_spot":null`) || r.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("GET unit before = %d %s", r.Code, r.Body.String())
	}
	if r := send(http.MethodPut, "/api/v1/driver/unit/fixed-spot", `{"latitude":22.551,"longitude":88.351,"label":"Gate 2","extra":1}`); r.Code != http.StatusBadRequest {
		t.Fatalf("unknown field = %d %s", r.Code, r.Body.String())
	}
	if r := send(http.MethodPut, "/api/v1/driver/unit/fixed-spot", `{"latitude":22.58,"longitude":88.35,"label":"Gate 2"}`); r.Code != http.StatusConflict || errorCode(r) != "spot_outside_zone" {
		t.Fatalf("outside = %d %s", r.Code, r.Body.String())
	}
	r := send(http.MethodPut, "/api/v1/driver/unit/fixed-spot", `{"latitude":22.551,"longitude":88.351,"accuracy_meters":6,"label":"Gate 2"}`)
	spot, _ := decode(r)["fixed_spot"].(map[string]any)
	if r.Code != http.StatusOK || spot["label"] != "Gate 2" || spot["set_by"] != "DRIVER" || spot["away"] != false || spot["accuracy_meters"] != 6.0 {
		t.Fatalf("PUT = %d %s", r.Code, r.Body.String())
	}
	for _, hidden := range []string{"reason", "set_by_user_id", "set_by_driver_id", "zone_id"} {
		if _, ok := spot[hidden]; ok {
			t.Fatalf("Driver view leaks %s: %s", hidden, r.Body.String())
		}
	}
	if r := send(http.MethodGet, "/api/v1/driver/unit", ""); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"label":"Gate 2"`) {
		t.Fatalf("GET unit after = %d %s", r.Code, r.Body.String())
	}
	if r := send(http.MethodDelete, "/api/v1/driver/unit/fixed-spot", ""); r.Code != http.StatusNoContent || r.Body.Len() != 0 {
		t.Fatalf("DELETE = %d %s", r.Code, r.Body.String())
	}
	if r := send(http.MethodDelete, "/api/v1/driver/unit/fixed-spot", ""); r.Code != http.StatusNoContent {
		t.Fatalf("DELETE again = %d %s", r.Code, r.Body.String())
	}
	// Another CPO's app id is refused.
	other := f.tenant(true)
	if r := f.driverRouter(w.driver, other.cpo.AppID)(http.MethodPut, "/api/v1/driver/unit/fixed-spot", `{"latitude":22.551,"longitude":88.351,"label":"Gate 2"}`); r.Code != http.StatusForbidden {
		t.Fatalf("foreign app id = %d %s", r.Code, r.Body.String())
	}
}

func TestCPOFixedSpotRoutesWithPostgreSQL(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	f := newFixture(t)
	w := f.spotWorld("SPOT-CPO")
	must(f.service.SetDriverFixedSpot(ctx, w.driver, spotRequest(22.551, 88.351, "Driver gate")))(t)

	tokens, err := security.NewTokenManager(
		"cow-fixed-spot-test",
		"cow-fixed-spot-test-api",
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
			Issuer:          "cow-fixed-spot-test",
			Audience:        "cow-fixed-spot-test-api",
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

	ownerToken := issueToken(w.tn.owner)
	viewerToken := issueToken(f.staff(w.tn.cpo.ID, constants.CPORoleViewer))

	router := gin.New()
	RegisterCPORoutes(router.Group("/api/v1/cpo/cow"), authService, f.service)

	send := func(method, path, bearer, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewReader([]byte(body)))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		req.Header.Set("X-CPO-App-ID", w.tn.cpo.AppID)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s missing Cache-Control: no-store", method, path)
		}
		return rec
	}
	decode := func(rec *httptest.ResponseRecorder) map[string]any {
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return body
	}
	errorCode := func(rec *httptest.ResponseRecorder) string {
		if e, ok := decode(rec)["error"].(map[string]any); ok {
			code, _ := e["code"].(string)
			return code
		}
		return ""
	}

	// Route 1: GET /fixed-units lists the FIXED Unit with ready=true; bad ready=maybe -> 400.
	r := send(http.MethodGet, "/api/v1/cpo/cow/fixed-units", viewerToken, "")
	if r.Code != http.StatusOK {
		t.Fatalf("GET /fixed-units = %d %s", r.Code, r.Body.String())
	}
	items, ok := decode(r)["items"].([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("GET /fixed-units items = %s", r.Body.String())
	}
	if first, _ := items[0].(map[string]any); first["ready"] != true {
		t.Fatalf("GET /fixed-units first ready = %v, want true (%s)", first["ready"], r.Body.String())
	}
	if bad := send(http.MethodGet, "/api/v1/cpo/cow/fixed-units?ready=maybe", viewerToken, ""); bad.Code != http.StatusBadRequest || errorCode(bad) != "invalid_ready" {
		t.Fatalf("GET /fixed-units?ready=maybe = %d %s, want 400 invalid_ready", bad.Code, bad.Body.String())
	}

	spotPath := "/api/v1/cpo/cow/units/" + w.unit.ID.String() + "/fixed-spot"
	clearPath := spotPath + "/clear"

	// Viewer without cow.fleet.maintenance gets 403 on routes 2 and 3.
	if v := send(http.MethodPut, spotPath, viewerToken, `{"latitude":22.551,"longitude":88.351,"label":"Gate 2","reason":"Move van"}`); v.Code != http.StatusForbidden {
		t.Fatalf("viewer PUT /fixed-spot = %d %s, want 403", v.Code, v.Body.String())
	}
	if v := send(http.MethodPost, clearPath, viewerToken, `{"reason":"Done"}`); v.Code != http.StatusForbidden {
		t.Fatalf("viewer POST /fixed-spot/clear = %d %s, want 403", v.Code, v.Body.String())
	}

	// Route 2: missing reason -> 400; outside Zone -> 409 spot_outside_zone; valid -> 200 set_by=OFFICE.
	if bad := send(http.MethodPut, spotPath, ownerToken, `{"latitude":22.551,"longitude":88.351,"label":"Gate 2"}`); bad.Code != http.StatusBadRequest || errorCode(bad) != "invalid_reason" {
		t.Fatalf("PUT without reason = %d %s, want 400 invalid_reason", bad.Code, bad.Body.String())
	}
	if out := send(http.MethodPut, spotPath, ownerToken, `{"latitude":22.58,"longitude":88.35,"label":"Gate 2","reason":"Outside"}`); out.Code != http.StatusConflict || errorCode(out) != "spot_outside_zone" {
		t.Fatalf("PUT outside zone = %d %s, want 409 spot_outside_zone", out.Code, out.Body.String())
	}
	set := send(http.MethodPut, spotPath, ownerToken, `{"latitude":22.551,"longitude":88.351,"label":"Office Gate","reason":"Move to gate"}`)
	spot, _ := decode(set)["spot"].(map[string]any)
	if set.Code != http.StatusOK || spot["set_by"] != "OFFICE" || spot["label"] != "Office Gate" {
		t.Fatalf("PUT /fixed-spot = %d %s", set.Code, set.Body.String())
	}

	// Route 3: clear returns 200 with spot=null; second clear is still 200.
	clr := send(http.MethodPost, clearPath, ownerToken, `{"reason":"Shift over"}`)
	if body := decode(clr); clr.Code != http.StatusOK || body["spot"] != nil {
		t.Fatalf("POST /fixed-spot/clear = %d %s", clr.Code, clr.Body.String())
	}
	clr2 := send(http.MethodPost, clearPath, ownerToken, `{"reason":"Retry"}`)
	if body := decode(clr2); clr2.Code != http.StatusOK || body["spot"] != nil {
		t.Fatalf("second POST /fixed-spot/clear = %d %s", clr2.Code, clr2.Body.String())
	}
}
