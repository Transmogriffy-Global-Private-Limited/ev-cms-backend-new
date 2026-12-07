package cpo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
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
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func TestValidateChargerListQueryUsageScope(t *testing.T) {
	q := ChargerListQuery{UsageScope: "  hub_only "}
	if err := validateChargerListQuery(&q); err != nil {
		t.Fatalf("unexpected error for hub_only: %v", err)
	}
	if q.UsageScope != constants.ChargerUsageHubOnly {
		t.Fatalf("normalized UsageScope = %q, want %q", q.UsageScope, constants.ChargerUsageHubOnly)
	}

	empty := ChargerListQuery{}
	if err := validateChargerListQuery(&empty); err != nil {
		t.Fatalf("unexpected error for empty UsageScope: %v", err)
	}

	bad := ChargerListQuery{UsageScope: "VAN"}
	err := validateChargerListQuery(&bad)
	var apiErr *auth.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadRequest || apiErr.Code != "invalid_usage_scope" {
		t.Fatalf("err = %v, want 400 invalid_usage_scope", err)
	}
}

func TestListChargersUsageScopeFilterWithPostgreSQL(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	gormDB, sqlDB, err := db.Open(ctx, databaseURL)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	defer sqlDB.Close()
	if err := db.ApplyMigrations(ctx, sqlDB); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	now := time.Now().UTC()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")
	cpoRecord := models.CPO{
		ID: uuid.New(), Slug: "scope-" + suffix, BusinessName: "Usage Scope CPO",
		CompanyType: constants.CPOCompanyTypeCompany, Status: constants.CPOStatusActive,
		GSTIN: testsupport.ValidGSTIN("19"), Address: "1 Test Road", City: "Kolkata",
		State: constants.WestBengal, Pincode: "700001", StatusReason: "Usage scope test",
		StatusChangedAt: now, AppID: "cpo_dummy_" + suffix, AppIDMode: constants.CPOAppIDModeDummy,
		AppIDUpdatedAt: now, CreatedAt: now, UpdatedAt: now,
	}
	if err := gormDB.Create(&cpoRecord).Error; err != nil {
		t.Fatalf("create CPO: %v", err)
	}

	adminUser := models.User{
		ID: uuid.New(), Email: "scope-" + uuid.NewString() + "@example.com",
		PasswordHash: "not-used", FullName: "Scope Admin", IsActive: true, IsVerified: true,
		PasswordChangedAt: now, CreatedAt: now, UpdatedAt: now,
	}
	if err := gormDB.Create(&adminUser).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	role := constants.CPORoleAdmin
	membership := models.CPOMembership{
		ID: uuid.New(), CPOID: cpoRecord.ID, UserID: adminUser.ID, Role: role,
		Status: constants.MembershipStatusActive, CreatedAt: now, UpdatedAt: now,
	}
	if err := gormDB.Create(&membership).Error; err != nil {
		t.Fatalf("create membership: %v", err)
	}
	session := models.AuthSession{
		ID: uuid.New(), UserID: adminUser.ID, Scope: constants.AuthScopeCPO,
		CPOID: &cpoRecord.ID, Role: &role, TokenVersion: 1,
		CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(time.Hour),
	}
	if err := gormDB.Create(&session).Error; err != nil {
		t.Fatalf("create session: %v", err)
	}

	tokens, err := security.NewTokenManager("scope-test", "scope-test-api", time.Hour, []byte(strings.Repeat("s", 32)), []byte(strings.Repeat("e", 32)))
	if err != nil {
		t.Fatalf("token manager: %v", err)
	}
	token, _, err := tokens.Issue(now, adminUser.ID, session.ID, constants.AuthScopeCPO, &cpoRecord.ID, &role, 1)
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	authService, err := auth.NewService(gormDB, config.Auth{Issuer: "scope-test", Audience: "scope-test-api", AccessTTL: time.Hour}, false, nil, tokens)
	if err != nil {
		t.Fatalf("auth service: %v", err)
	}
	box, err := security.NewSecretBox("scope-box", bytes.Repeat([]byte{8}, 32))
	if err != nil {
		t.Fatalf("secret box: %v", err)
	}
	cpoService := NewService(gormDB, cmsmail.NewOutbox(box), true, "dummy.connection.url")

	gin.SetMode(gin.TestMode)
	router := gin.New()
	RegisterCPORoutes(router.Group("/api/v1/cpo"), authService, cpoService)

	principal := auth.Principal{UserID: adminUser.ID, Scope: constants.AuthScopeCPO, CPOID: &cpoRecord.ID, Role: &role}
	lat, lon := 22.5524, 88.3521
	hub, err := cpoService.CreateHub(ctx, principal, CreateHubRequest{
		Name: "Scope Hub", Address: "1 Test Road", State: constants.WestBengal, Latitude: &lat, Longitude: &lon,
	})
	if err != nil {
		t.Fatalf("create hub: %v", err)
	}

	registerCharger := func(name, scope string, hubID *uuid.UUID) ChargerResponse {
		t.Helper()
		payload := new(bytes.Buffer)
		writer := multipart.NewWriter(payload)
		reqBytes, _ := json.Marshal(CreateChargerRequest{
			HubID:        hubID,
			UsageScope:   scope,
			ChargerName:  name,
			Vendor:       "Delta",
			Model:        "Wallbox",
			SerialNumber: "SN-" + strings.ToUpper(uuid.NewString()[:8]),
			MaxPowerKW:   22,
			Connectors:   []CreateConnectorRequest{{ConnectorNumber: 1, ConnectorType: "CCS2"}},
		})
		_ = writer.WriteField("data", string(reqBytes))
		_ = writer.Close()

		req := httptest.NewRequest(http.MethodPost, "/api/v1/cpo/chargers", payload)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set(auth.CPOAppIDHeader, cpoRecord.AppID)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("register charger %s = %d %s", scope, rec.Code, rec.Body.String())
		}
		var resp ChargerResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode charger: %v", err)
		}
		return resp
	}

	anyAlpha := registerCharger("AlphaAny", constants.ChargerUsageAny, nil)
	hubOnly := registerCharger("BetaHubOnly", constants.ChargerUsageHubOnly, &hub.ID)
	cowOnly := registerCharger("GammaCowOnly", constants.ChargerUsageCowOnly, nil)

	list := func(query string) (int, ChargerListResponse, map[string]any) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/cpo/chargers"+query, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set(auth.CPOAppIDHeader, cpoRecord.AppID)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var out ChargerListResponse
		var raw map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		_ = json.Unmarshal(rec.Body.Bytes(), &raw)
		return rec.Code, out, raw
	}

	if code, out, _ := list("?usage_scope=COW_ONLY"); code != http.StatusOK || len(out.Chargers) != 1 || out.Chargers[0].ID != cowOnly.ID {
		t.Fatalf("COW_ONLY filter = %d %#v", code, out.Chargers)
	}
	if code, out, _ := list("?usage_scope=hub_only"); code != http.StatusOK || len(out.Chargers) != 1 || out.Chargers[0].ID != hubOnly.ID {
		t.Fatalf("hub_only filter = %d %#v", code, out.Chargers)
	}
	if code, out, _ := list(""); code != http.StatusOK || len(out.Chargers) != 3 {
		t.Fatalf("unfiltered list = %d len=%d, want 3", code, len(out.Chargers))
	}
	if code, _, raw := list("?usage_scope=VAN"); code != http.StatusBadRequest || raw["error"].(map[string]any)["code"] != "invalid_usage_scope" {
		t.Fatalf("invalid usage_scope = %d %v, want 400 invalid_usage_scope", code, raw)
	}
	if code, out, _ := list("?usage_scope=ANY&q=AlphaAny"); code != http.StatusOK || len(out.Chargers) != 1 || out.Chargers[0].ID != anyAlpha.ID {
		t.Fatalf("combined filter = %d %#v", code, out.Chargers)
	}

	// Pair COW_ONLY charger into a live CoW Unit assigned to a Zone and verify zone_id/zone_name in GET /cpo/chargers.
	gstID := uuid.New()
	if err := gormDB.Exec(`INSERT INTO gsts (id, cpo_id, name, state, sgst_rate, cgst_rate, igst_rate, is_active) VALUES (?, ?, 'Zone GST', ?, 9, 9, 0, true)`,
		gstID, cpoRecord.ID, constants.WestBengal).Error; err != nil {
		t.Fatalf("insert gst: %v", err)
	}
	zoneID := uuid.New()
	if err := gormDB.Exec(`INSERT INTO cow_zones (id, cpo_id, name, center_latitude, center_longitude, radius_meters, state, gst_id, status, version, created_by_user_id, updated_by_user_id, created_at, updated_at)
		VALUES (?, ?, 'Salt Lake CoW Zone', 22.58, 88.41, 5000, ?, ?, 'ACTIVE', 1, ?, ?, ?, ?)`,
		zoneID, cpoRecord.ID, constants.WestBengal, gstID, adminUser.ID, adminUser.ID, now, now).Error; err != nil {
		t.Fatalf("insert zone: %v", err)
	}
	vehicleID := uuid.New()
	if err := gormDB.Exec(`INSERT INTO cow_service_vehicles (id, cpo_id, registration_number, make, model, status, version, created_by_user_id, updated_by_user_id, created_at, updated_at)
		VALUES (?, ?, 'WB01CW9999', 'Tata', 'Ace EV', 'ACTIVE', 1, ?, ?, ?, ?)`,
		vehicleID, cpoRecord.ID, adminUser.ID, adminUser.ID, now, now).Error; err != nil {
		t.Fatalf("insert vehicle: %v", err)
	}
	unitID := uuid.New()
	if err := gormDB.Exec(`INSERT INTO cow_units (id, cpo_id, code, vehicle_id, charger_id, battery_capacity_kwh, status, zone_id, operating_mode, zone_assigned_at, zone_assigned_by_user_id, version, created_by_user_id, updated_by_user_id, created_at, updated_at)
		VALUES (?, ?, 'COW-99', ?, ?, 60.0, 'ACTIVE', ?, 'ROAMING', ?, ?, 1, ?, ?, ?, ?)`,
		unitID, cpoRecord.ID, vehicleID, cowOnly.ID, zoneID, now, adminUser.ID, adminUser.ID, adminUser.ID, now, now).Error; err != nil {
		t.Fatalf("insert unit: %v", err)
	}
	if code, out, _ := list("?usage_scope=COW_ONLY"); code != http.StatusOK || len(out.Chargers) != 1 ||
		out.Chargers[0].ZoneID == nil || *out.Chargers[0].ZoneID != zoneID ||
		out.Chargers[0].ZoneName == nil || *out.Chargers[0].ZoneName != "Salt Lake CoW Zone" {
		t.Fatalf("COW_ONLY charger with zone = %d %#v", code, out.Chargers)
	}

	detailReq := httptest.NewRequest(http.MethodGet, "/api/v1/cpo/chargers/"+cowOnly.ChargerID, nil)
	detailReq.Header.Set("Authorization", "Bearer "+token)
	detailReq.Header.Set(auth.CPOAppIDHeader, cpoRecord.AppID)
	detailRec := httptest.NewRecorder()
	router.ServeHTTP(detailRec, detailReq)
	var detailResp ChargerResponse
	_ = json.Unmarshal(detailRec.Body.Bytes(), &detailResp)
	if detailRec.Code != http.StatusOK || detailResp.ZoneID == nil || *detailResp.ZoneID != zoneID ||
		detailResp.ZoneName == nil || *detailResp.ZoneName != "Salt Lake CoW Zone" {
		t.Fatalf("GET /cpo/chargers/{id} with zone = %d %#v", detailRec.Code, detailResp)
	}
}
