package cpo_test

import (
	"context"
	"encoding/json"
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
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpo"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func TestCPOListSiteFilterRoutesWithPostgreSQL(t *testing.T) {
	gin.SetMode(gin.TestMode)

	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	gormDB, sqlDB, err := db.Open(ctx, databaseURL)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.ApplyMigrations(ctx, sqlDB); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	now := time.Now().UTC()
	cpoRow := models.CPO{
		ID: uuid.New(), Slug: "site-filter-" + uuid.NewString()[:8], BusinessName: "Site Filter CPO",
		CompanyType: constants.CPOCompanyTypeCompany, GSTIN: testsupport.ValidGSTIN("19"),
		Address: "1 Test Road", City: "Kolkata", State: "West Bengal", Pincode: "700001",
		Status: constants.CPOStatusActive, StatusReason: "Integration test", StatusChangedAt: now,
		AppID: "cpo_dummy_" + uuid.NewString(), AppIDMode: constants.CPOAppIDModeDummy, AppIDUpdatedAt: now,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := gormDB.Create(&cpoRow).Error; err != nil {
		t.Fatalf("create CPO: %v", err)
	}

	user := models.User{
		ID: uuid.New(), Email: uuid.NewString() + "@example.test", PasswordHash: "test-hash",
		FullName: "Site Admin", IsActive: true, IsVerified: true, PasswordChangedAt: now,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := gormDB.Create(&user).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := gormDB.Create(&models.CPOMembership{
		ID: uuid.New(), CPOID: cpoRow.ID, UserID: user.ID, Role: constants.CPORoleOwner,
		Status: constants.MembershipStatusActive, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("create membership: %v", err)
	}

	hub := models.Hub{
		ID: uuid.New(), CPOID: cpoRow.ID, Name: "Test Hub", Address: "1 Hub St",
		CreatedAt: now, UpdatedAt: now,
	}
	if err := gormDB.Create(&hub).Error; err != nil {
		t.Fatalf("create hub: %v", err)
	}
	hubCharger := models.Charger{
		ID: uuid.New(), CPOID: cpoRow.ID, HubID: &hub.ID, ChargerID: "h" + uuid.NewString()[:5],
		OCPPIdentity: "h" + uuid.NewString()[:5], ChargerName: "Hub Charger",
		DeploymentMode: "FIXED", UsageScope: "HUB_ONLY",
		Status:    constants.ChargerStatusActive,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := gormDB.Create(&hubCharger).Error; err != nil {
		t.Fatalf("create hub charger: %v", err)
	}
	connector := models.Connector{
		ID: uuid.New(), CPOID: cpoRow.ID, ChargerID: hubCharger.ID, ConnectorNumber: 1,
		ConnectorType: "CCS2", Status: "ACTIVE",
		CreatedAt: now, UpdatedAt: now,
	}
	if err := gormDB.Create(&connector).Error; err != nil {
		t.Fatalf("create connector: %v", err)
	}

	customer := models.Customer{
		ID: uuid.New(), CPOID: cpoRow.ID, Email: uuid.NewString() + "@example.com",
		PasswordHash: "test-hash", FullName: "Hub Customer", IsVerified: true,
		PasswordChangedAt: now, Status: constants.CustomerStatusActive,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := gormDB.Create(&customer).Error; err != nil {
		t.Fatalf("create customer: %v", err)
	}
	wallet := models.Wallet{
		ID: uuid.New(), CPOID: cpoRow.ID, CustomerID: customer.ID, Currency: "INR",
		Balance: decimal.NewFromInt(500), CreatedAt: now, UpdatedAt: now,
	}
	if err := gormDB.Create(&wallet).Error; err != nil {
		t.Fatalf("create wallet: %v", err)
	}

	groupID := uuid.New()
	if err := gormDB.Exec(`INSERT INTO user_groups (id, cpo_id, name) VALUES (?, ?, 'Test group')`, groupID, cpoRow.ID).Error; err != nil {
		t.Fatalf("create user group: %v", err)
	}
	tariffID := uuid.New()
	if err := gormDB.Exec(`INSERT INTO tariffs (id, cpo_id, price_per_unit, assigned_to, user_group_id) VALUES (?, ?, 10, 'usergroup', ?)`, tariffID, cpoRow.ID, groupID).Error; err != nil {
		t.Fatalf("create tariff: %v", err)
	}

	sessionID := uuid.New()
	meterStop := int64(5000)
	session := models.ChargingSession{
		ID: sessionID, CPOID: cpoRow.ID, CustomerID: customer.ID,
		ChargerID: hubCharger.ID, ConnectorID: connector.ID, TariffID: tariffID,
		TransactionID: time.Now().UnixNano(),
		Status:        constants.SessionStatusCompleted, StartTime: now.Add(-time.Hour),
		EndTime: &now, MeterStartWh: 0, MeterStopWh: &meterStop,
		TotalAmount: decimal.NewFromInt(100), CreatedAt: now, UpdatedAt: now,
	}
	if err := gormDB.Create(&session).Error; err != nil {
		t.Fatalf("create session: %v", err)
	}
	if err := gormDB.Create(&models.WalletTransaction{
		ID: uuid.New(), WalletID: wallet.ID, CPOID: cpoRow.ID,
		SessionID: &sessionID, Amount: decimal.NewFromInt(100),
		TransactionType: constants.WalletTransactionTypeDebit, Status: "COMPLETED",
		CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("create session wallet tx: %v", err)
	}
	if err := gormDB.Create(&models.WalletTransaction{
		ID: uuid.New(), WalletID: wallet.ID, CPOID: cpoRow.ID,
		Amount:          decimal.NewFromInt(500),
		TransactionType: constants.WalletTransactionTypeCredit, Status: "COMPLETED",
		CreatedAt: now.Add(-2 * time.Hour), UpdatedAt: now.Add(-2 * time.Hour),
	}).Error; err != nil {
		t.Fatalf("create topup wallet tx: %v", err)
	}

	tokens, err := security.NewTokenManager(
		"cpo-site-test", "cpo-site-test-api", 15*time.Minute,
		[]byte(strings.Repeat("s", 32)), []byte(strings.Repeat("e", 32)),
	)
	if err != nil {
		t.Fatalf("create token manager: %v", err)
	}
	authService, err := auth.NewService(
		gormDB,
		config.Auth{
			Issuer: "cpo-site-test", Audience: "cpo-site-test-api",
			AccessTTL: 15 * time.Minute, SessionTTL: time.Hour,
			RateLimitWindow: time.Minute, RateLimitMax: 100,
		},
		false, nil, tokens,
	)
	if err != nil {
		t.Fatalf("create auth service: %v", err)
	}
	role := constants.CPORoleOwner
	sessionAuthID := uuid.New()
	if err := gormDB.Create(&models.AuthSession{
		ID: sessionAuthID, UserID: user.ID, Scope: constants.AuthScopeCPO,
		CPOID: &cpoRow.ID, Role: &role, TokenVersion: 1,
		CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(time.Hour),
	}).Error; err != nil {
		t.Fatalf("create auth session: %v", err)
	}
	tok, _, err := tokens.Issue(now, user.ID, sessionAuthID, constants.AuthScopeCPO, &cpoRow.ID, &role, 1)
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}

	router := gin.New()
	cpoService := cpo.NewService(gormDB, nil, false, "")
	cpo.RegisterCPORoutes(router.Group("/api/v1/cpo"), authService, cpoService)

	call := func(path string) (int, map[string]any) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("X-CPO-App-ID", cpoRow.AppID)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var decoded map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &decoded)
		return rec.Code, decoded
	}
	errorCode := func(body map[string]any) string {
		if e, ok := body["error"].(map[string]any); ok {
			c, _ := e["code"].(string)
			return c
		}
		return ""
	}

	// 1. site=HUB returns only hub rows on all three lists.
	if code, body := call("/api/v1/cpo/charging-sessions?site=HUB"); code != http.StatusOK {
		t.Fatalf("GET /charging-sessions?site=HUB = %d %v, want 200", code, body)
	} else if rows, _ := body["sessions"].([]any); len(rows) != 1 {
		t.Fatalf("GET /charging-sessions?site=HUB len = %d, want 1", len(rows))
	}

	for _, p := range []string{
		"/api/v1/cpo/wallet-transactions",
		"/api/v1/cpo/customers/" + customer.ID.String() + "/wallet-transactions",
	} {
		if code, body := call(p + "?site=HUB"); code != http.StatusOK {
			t.Fatalf("GET %s?site=HUB = %d %v, want 200", p, code, body)
		} else if rows, _ := body["transactions"].([]any); len(rows) != 1 {
			t.Fatalf("GET %s?site=HUB len = %d, want 1", p, len(rows))
		}
	}

	// 2. site=COW_ROAMING returns 0 rows on all three lists.
	if code, body := call("/api/v1/cpo/charging-sessions?site=COW_ROAMING"); code != http.StatusOK {
		t.Fatalf("GET /charging-sessions?site=COW_ROAMING = %d %v, want 200", code, body)
	} else if rows, _ := body["sessions"].([]any); len(rows) != 0 {
		t.Fatalf("GET /charging-sessions?site=COW_ROAMING len = %d, want 0", len(rows))
	}

	for _, p := range []string{
		"/api/v1/cpo/wallet-transactions",
		"/api/v1/cpo/customers/" + customer.ID.String() + "/wallet-transactions",
	} {
		if code, body := call(p + "?site=COW_ROAMING"); code != http.StatusOK {
			t.Fatalf("GET %s?site=COW_ROAMING = %d %v, want 200", p, code, body)
		} else if rows, _ := body["transactions"].([]any); len(rows) != 0 {
			t.Fatalf("GET %s?site=COW_ROAMING len = %d, want 0", p, len(rows))
		}
	}

	// 3. Wrong site returns 400 invalid_site on all three lists.
	for _, p := range []string{
		"/api/v1/cpo/charging-sessions",
		"/api/v1/cpo/wallet-transactions",
		"/api/v1/cpo/customers/" + customer.ID.String() + "/wallet-transactions",
	} {
		if code, body := call(p + "?site=NOPE"); code != http.StatusBadRequest || errorCode(body) != "invalid_site" {
			t.Fatalf("GET %s?site=NOPE = %d %v, want 400 invalid_site", p, code, body)
		}
	}
}
