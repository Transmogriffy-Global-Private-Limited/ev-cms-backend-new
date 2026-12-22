package walletadjust_test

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
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/walletadjust"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func TestWalletAdjustCPORoutesWithPostgreSQL(t *testing.T) {
	gin.SetMode(gin.TestMode)

	f := newFixture(t)
	other := newFixture(t)

	var cpoRow models.CPO
	if err := f.db.First(&cpoRow, "id = ?", f.cpoID).Error; err != nil {
		t.Fatalf("load CPO: %v", err)
	}

	tokens, err := security.NewTokenManager(
		"wallet-adjust-test",
		"wallet-adjust-test-api",
		15*time.Minute,
		[]byte(strings.Repeat("s", 32)),
		[]byte(strings.Repeat("e", 32)),
	)
	if err != nil {
		t.Fatalf("create token manager: %v", err)
	}
	authService, err := auth.NewService(
		f.db,
		config.Auth{
			Issuer:          "wallet-adjust-test",
			Audience:        "wallet-adjust-test-api",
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
		if err := f.db.Create(&session).Error; err != nil {
			t.Fatalf("create staff session: %v", err)
		}
		tok, _, err := tokens.Issue(now, p.UserID, sessionID, constants.AuthScopeCPO, p.CPOID, p.Role, 1)
		if err != nil {
			t.Fatalf("issue staff token: %v", err)
		}
		return tok
	}

	adminToken := issueToken(f.admin)
	viewerToken := issueToken(f.viewer)

	router := gin.New()
	walletadjust.RegisterCPORoutes(router.Group("/api/v1/cpo"), authService, f.service)

	call := func(path, appID, bearer, idemKey string, body any) (int, map[string]any) {
		var payload []byte
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				t.Fatalf("marshal request body: %v", err)
			}
			payload = b
		}
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if appID != "" {
			req.Header.Set("X-CPO-App-ID", appID)
		}
		if idemKey != "" {
			req.Header.Set(walletadjust.IdempotencyKeyHeader, idemKey)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var decoded map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &decoded)
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("POST %s missing Cache-Control: no-store", path)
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
	path := "/api/v1/cpo/customers/" + f.customer.String() + "/wallet-adjustments"
	creditBody := map[string]any{
		"action":          "CREDIT_OFFICE",
		"amount":          "50.00",
		"reason_category": "GOODWILL",
		"note":            "Goodwill credit for customer",
	}

	// 1. Viewer gives 403 forbidden.
	if code, body := call(path, app, viewerToken, uuid.NewString(), creditBody); code != http.StatusForbidden || errorCode(body) != "forbidden" {
		t.Fatalf("viewer POST = %d %v, want 403 forbidden", code, body)
	}

	// 2. Bad customer_id gives 400 invalid_request.
	if code, body := call("/api/v1/cpo/customers/not-a-uuid/wallet-adjustments", app, adminToken, uuid.NewString(), creditBody); code != http.StatusBadRequest || errorCode(body) != "invalid_request" {
		t.Fatalf("bad customer_id POST = %d %v, want 400 invalid_request", code, body)
	}

	// 3. Missing Idempotency-Key gives 400 invalid_idempotency_key.
	if code, body := call(path, app, adminToken, "", creditBody); code != http.StatusBadRequest || errorCode(body) != "invalid_idempotency_key" {
		t.Fatalf("missing Idempotency-Key POST = %d %v, want 400 invalid_idempotency_key", code, body)
	}

	// 4. Credit gives 201 with new wallet_balance (100.00 + 50.00 = 150.00).
	idemKey := uuid.NewString()
	code, created := call(path, app, adminToken, idemKey, creditBody)
	if code != http.StatusCreated || created["wallet_balance"] != "150.00" || created["replayed"] != false {
		t.Fatalf("credit POST = %d %v, want 201 wallet_balance=150.00 replayed=false", code, created)
	}

	// 5. Same key and same body again gives 200 with replayed=true, balance unchanged.
	code, replayed := call(path, app, adminToken, idemKey, creditBody)
	if code != http.StatusOK || replayed["wallet_balance"] != "150.00" || replayed["replayed"] != true {
		t.Fatalf("replay POST = %d %v, want 200 wallet_balance=150.00 replayed=true", code, replayed)
	}

	// 6. Same key with a different body gives 409 idempotency_conflict.
	diffBody := map[string]any{
		"action":          "CREDIT_OFFICE",
		"amount":          "60.00",
		"reason_category": "GOODWILL",
		"note":            "Different goodwill amount",
	}
	if code, body := call(path, app, adminToken, idemKey, diffBody); code != http.StatusConflict || errorCode(body) != "idempotency_conflict" {
		t.Fatalf("conflict POST = %d %v, want 409 idempotency_conflict", code, body)
	}

	// 7. A DEBIT bigger than the balance gives 409 correction_exceeds_available.
	debitBody := map[string]any{
		"action":          "CORRECTION",
		"direction":       "DEBIT",
		"amount":          "999.00",
		"reason_category": "BILLING_MISTAKE",
		"note":            "Debit exceeding available balance",
	}
	if code, body := call(path, app, adminToken, uuid.NewString(), debitBody); code != http.StatusConflict || errorCode(body) != "correction_exceeds_available" {
		t.Fatalf("excess debit POST = %d %v, want 409 correction_exceeds_available", code, body)
	}

	// 8. A customer of another CPO gives 404 customer_not_found.
	otherPath := "/api/v1/cpo/customers/" + other.customer.String() + "/wallet-adjustments"
	if code, body := call(otherPath, app, adminToken, uuid.NewString(), creditBody); code != http.StatusNotFound || errorCode(body) != "customer_not_found" {
		t.Fatalf("other CPO customer POST = %d %v, want 404 customer_not_found", code, body)
	}
}
