package customerauth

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
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func TestCowCustomerAvailabilityHTTPWithPostgreSQL(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	database, sqlDB, err := db.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	if err := db.ApplyMigrations(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	tokens, err := security.NewTokenManager("cow-availability-test", "cow-availability-test-api", 15*time.Minute,
		[]byte(strings.Repeat("s", 32)), []byte(strings.Repeat("e", 32)))
	if err != nil {
		t.Fatal(err)
	}
	service, err := NewService(database, config.Auth{SessionTTL: time.Hour, RateLimitWindow: time.Minute, RateLimitMax: 100}, false, nil, tokens)
	if err != nil {
		t.Fatal(err)
	}
	cpoA := createActiveTestCPO(t, database)
	cpoB := createActiveTestCPO(t, database)
	customerA := createVehicleTestCustomer(t, database, cpoA.ID, "cow-avail-a-"+uuid.NewString()+"@example.com")
	customerB := createVehicleTestCustomer(t, database, cpoB.ID, "cow-avail-b-"+uuid.NewString()+"@example.com")
	tokenA := cowAvailabilityToken(t, database, tokens, cpoA.ID, customerA.ID)
	tokenB := cowAvailabilityToken(t, database, tokens, cpoB.ID, customerB.ID)

	gin.SetMode(gin.TestMode)
	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/app"), service)
	call := func(appID, token string) (int, string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/app/cow/availability", nil)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		if appID != "" {
			r.Header.Set("X-CPO-App-ID", appID)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	expect := func(label, appID, token string, available bool) {
		t.Helper()
		code, body := call(appID, token)
		if code != http.StatusOK {
			t.Fatalf("%s: status %d body %s, want 200", label, code, body)
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(body), &got); err != nil {
			t.Fatalf("%s: decode %q: %v", label, body, err)
		}
		if len(got) != 2 || got["module"] != "cow" || got["available"] != available {
			t.Fatalf("%s: body %s, want module=cow available=%v", label, body, available)
		}
	}

	// Default off: 200 false, never 403.
	expect("default off", cpoA.AppID, tokenA, false)
	// CPO B's grant must not leak to CPO A.
	activateCowAddressTestCPO(t, database, cpoB.ID)
	expect("other CPO granted", cpoA.AppID, tokenA, false)
	expect("CPO B granted", cpoB.AppID, tokenB, true)
	// On for A.
	activateCowAddressTestCPO(t, database, cpoA.ID)
	expect("granted", cpoA.AppID, tokenA, true)
	// Off again: evaluated at request time.
	if err := database.Exec(`UPDATE cpo_module_entitlements SET enabled=false, version=version+1 WHERE cpo_id=? AND module_key='cow'`, cpoA.ID).Error; err != nil {
		t.Fatal(err)
	}
	expect("switched off again", cpoA.AppID, tokenA, false)
	expect("CPO B unaffected", cpoB.AppID, tokenB, true)

	// The address routes share the same check.
	if _, err := service.ListCowAddresses(ctx, Principal{CPOID: cpoA.ID, CustomerID: customerA.ID}, 10, nil, nil); apiErrorCode(err) != "cow_unavailable" {
		t.Fatalf("address list while off: %v, want cow_unavailable", err)
	}
	if _, err := service.ListCowAddresses(ctx, Principal{CPOID: cpoB.ID, CustomerID: customerB.ID}, 10, nil, nil); err != nil {
		t.Fatalf("address list while on: %v", err)
	}

	// Boundary failures stay the normal customer auth errors.
	if code, _ := call(cpoA.AppID, ""); code != http.StatusUnauthorized {
		t.Fatalf("no auth = %d, want 401", code)
	}
	if code, _ := call(cpoB.AppID, tokenA); code != http.StatusForbidden {
		t.Fatalf("wrong app ID = %d, want 403", code)
	}
	if code, _ := call("", tokenA); code != http.StatusBadRequest {
		t.Fatalf("missing app ID = %d, want 400", code)
	}

	// Service-level: a blocked customer is simply not available.
	if err := database.Model(&models.Customer{}).Where("id = ?", customerB.ID).Update("status", constants.CustomerStatusBlocked).Error; err != nil {
		t.Fatal(err)
	}
	view, err := service.GetCowAvailability(ctx, Principal{CPOID: cpoB.ID, CustomerID: customerB.ID})
	if err != nil || view.Available || view.Module != "cow" {
		t.Fatalf("blocked customer: %+v %v", view, err)
	}
	// Mismatched CPO/customer pair never reads as available.
	view, err = service.GetCowAvailability(ctx, Principal{CPOID: cpoB.ID, CustomerID: customerA.ID})
	if err != nil || view.Available {
		t.Fatalf("cross-tenant principal: %+v %v", view, err)
	}
	if _, err := service.GetCowAvailability(ctx, Principal{}); apiErrorCode(err) != "forbidden" {
		t.Fatalf("empty principal: %v", err)
	}
}

func cowAvailabilityToken(t *testing.T, database *gorm.DB, tokens *security.TokenManager, cpoID, customerID uuid.UUID) string {
	t.Helper()
	now := time.Now().UTC()
	wallet := models.Wallet{ID: uuid.New(), CPOID: cpoID, CustomerID: customerID, Currency: "INR", CreatedAt: now, UpdatedAt: now}
	if err := database.Create(&wallet).Error; err != nil {
		t.Fatal(err)
	}
	session := models.CustomerAuthSession{ID: uuid.New(), CPOID: cpoID, CustomerID: customerID,
		TokenVersion: 1, CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(time.Hour)}
	if err := database.Create(&session).Error; err != nil {
		t.Fatal(err)
	}
	token, _, err := tokens.Issue(now, customerID, session.ID, constants.AuthScopeCustomer, &cpoID, nil, session.TokenVersion)
	if err != nil {
		t.Fatal(err)
	}
	return token
}
