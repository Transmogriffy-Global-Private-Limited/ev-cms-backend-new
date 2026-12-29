package cpoanalytics

import (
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

func TestCPOAnalyticsRoutesWithPostgreSQL(t *testing.T) {
	gin.SetMode(gin.TestMode)

	database := openDatabase(t)
	f := newFixture(t, database)
	other := newFixture(t, database)

	var cpoRow, otherCPORow models.CPO
	if err := database.First(&cpoRow, "id = ?", f.cpo).Error; err != nil {
		t.Fatalf("load CPO: %v", err)
	}
	if err := database.First(&otherCPORow, "id = ?", other.cpo).Error; err != nil {
		t.Fatalf("load other CPO: %v", err)
	}

	hubID := f.hub("Main Hub")
	charger := f.charger("Main Charger", hubID, "FIXED")
	cust := f.customer("Ravi", "1000", ist(12, 1, 9, 0))
	f.charge(cust, charger, ist(12, 10, 10, 0), ist(12, 10, 10, 30), ist(12, 10, 10, 31), "10.000", "118.00")

	otherHubID := other.hub("Other Hub")
	otherCharger := other.charger("Other Charger", otherHubID, "FIXED")
	otherCust := other.customer("Other", "1000", ist(12, 1, 9, 0))
	other.charge(otherCust, otherCharger, ist(12, 10, 10, 0), ist(12, 10, 10, 30), ist(12, 10, 10, 31), "10.000", "118.00")

	tokens, err := security.NewTokenManager(
		"cpo-analytics-test",
		"cpo-analytics-test-api",
		15*time.Minute,
		[]byte(strings.Repeat("s", 32)),
		[]byte(strings.Repeat("e", 32)),
	)
	if err != nil {
		t.Fatalf("create token manager: %v", err)
	}
	authService, err := auth.NewService(
		database,
		config.Auth{
			Issuer:          "cpo-analytics-test",
			Audience:        "cpo-analytics-test-api",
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
		if err := database.Create(&session).Error; err != nil {
			t.Fatalf("create staff session: %v", err)
		}
		tok, _, err := tokens.Issue(now, p.UserID, sessionID, constants.AuthScopeCPO, p.CPOID, p.Role, 1)
		if err != nil {
			t.Fatalf("issue staff token: %v", err)
		}
		return tok
	}

	ownerToken := issueToken(f.owner)
	noAnalyticsStaff := f.staff(constants.CPORoleViewer)
	f.deny(noAnalyticsStaff, cpopermissions.AnalyticsRead)
	noAnalyticsToken := issueToken(noAnalyticsStaff)
	noCustomersStaff := f.staff(constants.CPORoleOperator)
	f.deny(noCustomersStaff, cpopermissions.CustomersRead)
	noCustomersToken := issueToken(noCustomersStaff)

	router := gin.New()
	RegisterCPORoutes(router.Group("/api/v1/cpo/analytics"), authService, f.service)
	RegisterReportRoutes(router.Group("/api/v1/cpo/reports"), authService, f.service)
	RegisterAlertSettingsRoutes(router.Group("/api/v1/cpo/alert-settings"), authService, f.service)
	noSettingsStaff := f.staff(constants.CPORoleOwner)
	f.deny(noSettingsStaff, cpopermissions.SettingsRead)
	f.deny(noSettingsStaff, cpopermissions.SettingsManage)
	checkAlertRoutes(t, router, cpoRow.AppID, otherCPORow.AppID, ownerToken, issueToken(noSettingsStaff))

	call := func(path, appID, bearer string) (int, map[string]any) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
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
			t.Fatalf("GET %s missing Cache-Control: no-store", path)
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

	app := cpoRow.AppID
	otherApp := otherCPORow.AppID
	allNine := []string{
		"/api/v1/cpo/analytics/overview",
		"/api/v1/cpo/analytics/trends",
		"/api/v1/cpo/analytics/chargers",
		"/api/v1/cpo/analytics/hubs",
		"/api/v1/cpo/analytics/busiest-hours",
		"/api/v1/cpo/analytics/uptime",
		"/api/v1/cpo/analytics/customers",
		"/api/v1/cpo/analytics/money",
		"/api/v1/cpo/analytics/vans",
	}

	// 1. Staff without analytics.read get 403 forbidden on all nine.
	for _, p := range allNine {
		if code, body := call(p, app, noAnalyticsToken); code != http.StatusForbidden || errorCode(body) != "forbidden" {
			t.Fatalf("denied analytics.read GET %s = %d %v, want 403 forbidden", p, code, body)
		}
	}

	// 2. Login of one company with another company's app ID gets 403.
	if code, _ := call("/api/v1/cpo/analytics/overview", otherApp, ownerToken); code != http.StatusForbidden {
		t.Fatalf("cross-CPO app ID GET /overview = %d, want 403", code)
	}

	// 3. hub_id of another company gives zeros or an empty list, not an error.
	if code, body := call("/api/v1/cpo/analytics/trends?hub_id="+otherHubID.String(), app, ownerToken); code != http.StatusOK {
		t.Fatalf("other CPO hub_id GET /trends = %d %v, want 200", code, body)
	} else if total, _ := body["total"].(map[string]any); total["charges"] != float64(0) {
		t.Fatalf("other CPO hub_id GET /trends charges = %v, want 0", total["charges"])
	}
	if code, body := call("/api/v1/cpo/analytics/chargers?hub_id="+otherHubID.String(), app, ownerToken); code != http.StatusOK {
		t.Fatalf("other CPO hub_id GET /chargers = %d %v, want 200", code, body)
	} else if items, _ := body["items"].([]any); len(items) != 0 {
		t.Fatalf("other CPO hub_id GET /chargers items = %v, want empty", items)
	}

	// 4. hub_id=zz, charger_id=zz, and limit=abc give 400 invalid_request.
	if code, body := call("/api/v1/cpo/analytics/trends?hub_id=zz", app, ownerToken); code != http.StatusBadRequest || errorCode(body) != "invalid_request" {
		t.Fatalf("hub_id=zz GET /trends = %d %v, want 400 invalid_request", code, body)
	}
	if code, body := call("/api/v1/cpo/analytics/busiest-hours?charger_id=zz", app, ownerToken); code != http.StatusBadRequest || errorCode(body) != "invalid_request" {
		t.Fatalf("charger_id=zz GET /busiest-hours = %d %v, want 400 invalid_request", code, body)
	}
	if code, body := call("/api/v1/cpo/analytics/chargers?limit=abc", app, ownerToken); code != http.StatusBadRequest || errorCode(body) != "invalid_request" {
		t.Fatalf("limit=abc GET /chargers = %d %v, want 400 invalid_request", code, body)
	}

	// 5. from without to gives 400 invalid_range.
	if code, body := call("/api/v1/cpo/analytics/overview?from=2026-12-01", app, ownerToken); code != http.StatusBadRequest || errorCode(body) != "invalid_range" {
		t.Fatalf("from without to GET /overview = %d %v, want 400 invalid_range", code, body)
	}

	// 6. vans gives 403 cow_not_enabled with module off, and 200 with it on.
	if code, body := call("/api/v1/cpo/analytics/vans", app, ownerToken); code != http.StatusForbidden || errorCode(body) != "cow_not_enabled" {
		t.Fatalf("cow off GET /vans = %d %v, want 403 cow_not_enabled", code, body)
	}
	if err := database.Exec(
		`INSERT INTO cpo_module_entitlements (cpo_id, module_key, enabled, version, reason, changed_by_user_id, changed_at)
		 VALUES (?, 'cow', true, 1, 'enable cow', ?, NOW())
		 ON CONFLICT (cpo_id, module_key) DO UPDATE SET enabled = true`,
		f.cpo, f.owner.UserID,
	).Error; err != nil {
		t.Fatalf("enable cow: %v", err)
	}
	if code, body := call("/api/v1/cpo/analytics/vans", app, ownerToken); code != http.StatusOK || body["bookings"] == nil {
		t.Fatalf("cow on GET /vans = %d %v, want 200", code, body)
	}

	// 7. Staff without customers.read see customer_id and name as null on /customers.
	if code, body := call("/api/v1/cpo/analytics/customers", app, noCustomersToken); code != http.StatusOK {
		t.Fatalf("no customers.read GET /customers = %d %v, want 200", code, body)
	} else if top, ok := body["top_by_money"].([]any); !ok || len(top) == 0 {
		t.Fatalf("no customers.read GET /customers missing top_by_money: %v", body)
	} else {
		row := top[0].(map[string]any)
		if row["customer_id"] != nil || row["name"] != nil {
			t.Fatalf("expected nil customer_id and name without customers.read, got %v", row)
		}
	}

	// 8. Report download: CSV for Owner, 403 for analytics.read without reports.download, 404 unknown report, 400 for 367 days.
	reqCSV := httptest.NewRequest(http.MethodGet, "/api/v1/cpo/reports/charging-sessions/download?from=2026-12-01&to=2026-12-31", nil)
	reqCSV.Header.Set("Authorization", "Bearer "+ownerToken)
	reqCSV.Header.Set("X-CPO-App-ID", app)
	recCSV := httptest.NewRecorder()
	router.ServeHTTP(recCSV, reqCSV)
	if recCSV.Code != http.StatusOK || !strings.HasPrefix(recCSV.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("owner GET report = %d %q, want 200 text/csv", recCSV.Code, recCSV.Header().Get("Content-Type"))
	}
	csvBody := recCSV.Body.String()
	if !strings.Contains(csvBody, "Main Charger") || strings.Contains(csvBody, "Other Charger") {
		t.Fatalf("owner GET report body unexpected (want Main Charger, not Other Charger): %s", csvBody)
	}

	noReportsStaff := f.staff(constants.CPORoleOperator)
	f.deny(noReportsStaff, cpopermissions.ReportsDownload)
	noReportsToken := issueToken(noReportsStaff)
	if code, body := call("/api/v1/cpo/reports/charging-sessions/download", app, noReportsToken); code != http.StatusForbidden || errorCode(body) != "forbidden" {
		t.Fatalf("no reports.download GET report = %d %v, want 403 forbidden", code, body)
	}
	if code, body := call("/api/v1/cpo/reports/nope/download", app, ownerToken); code != http.StatusNotFound || errorCode(body) != "report_not_found" {
		t.Fatalf("unknown report GET = %d %v, want 404 report_not_found", code, body)
	}
	if code, body := call("/api/v1/cpo/reports/charging-sessions/download?from=2025-01-01&to=2026-01-03", app, ownerToken); code != http.StatusBadRequest || errorCode(body) != "range_too_long" {
		t.Fatalf("367 days GET report = %d %v, want 400 range_too_long", code, body)
	}
}
