package cowfleet

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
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
