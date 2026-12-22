package customerblock_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerblock"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func TestCustomerBlockCPORoutesWithPostgreSQL(t *testing.T) {
	gin.SetMode(gin.TestMode)

	f := newFixture(t)
	other := newFixture(t)
	admin := f.staff(constants.CPORoleAdmin)
	viewer := f.staff(constants.CPORoleViewer)
	customerID, _ := f.customer()
	openCustomerID, openWalletID := f.customer()
	f.openBooking(admin, openCustomerID, openWalletID)
	otherCustomerID, _ := other.customer()

	var cpoRow models.CPO
	if err := f.db.First(&cpoRow, "id = ?", f.cpoID).Error; err != nil {
		t.Fatalf("load CPO: %v", err)
	}

	tokens, err := security.NewTokenManager(
		"customer-block-test",
		"customer-block-test-api",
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
			Issuer:          "customer-block-test",
			Audience:        "customer-block-test-api",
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

	adminToken := issueToken(admin)
	viewerToken := issueToken(viewer)

	router := gin.New()
	customerblock.RegisterCPORoutes(router.Group("/api/v1/cpo"), authService, f.service)

	call := func(path, appID, bearer string, body any) (int, map[string]any) {
		var payload []byte
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				t.Fatalf("marshal request body: %v", err)
			}
			payload = b
		}
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(payload))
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
	blockPath := "/api/v1/cpo/customers/" + customerID.String() + "/block"
	unblockPath := "/api/v1/cpo/customers/" + customerID.String() + "/unblock"
	blockBody := map[string]any{"reason": "Chargeback abuse"}

	// 1. Viewer gives 403 forbidden on both block and unblock.
	if code, body := call(blockPath, app, viewerToken, blockBody); code != http.StatusForbidden || errorCode(body) != "forbidden" {
		t.Fatalf("viewer POST /block = %d %v, want 403 forbidden", code, body)
	}
	if code, body := call(unblockPath, app, viewerToken, nil); code != http.StatusForbidden || errorCode(body) != "forbidden" {
		t.Fatalf("viewer POST /unblock = %d %v, want 403 forbidden", code, body)
	}

	// 2. Bad customer_id gives 400 invalid_request.
	if code, body := call("/api/v1/cpo/customers/not-a-uuid/block", app, adminToken, blockBody); code != http.StatusBadRequest || errorCode(body) != "invalid_request" {
		t.Fatalf("bad customer_id POST /block = %d %v, want 400 invalid_request", code, body)
	}

	// 3. Block with an open booking gives 409 customer_has_open_items with reasons ["BOOKING_OPEN"].
	openBlockPath := "/api/v1/cpo/customers/" + openCustomerID.String() + "/block"
	code, refused := call(openBlockPath, app, adminToken, blockBody)
	if code != http.StatusConflict || errorCode(refused) != "customer_has_open_items" {
		t.Fatalf("open booking POST /block = %d %v, want 409 customer_has_open_items", code, refused)
	}
	errObj, _ := refused["error"].(map[string]any)
	rawReasons, _ := errObj["reasons"].([]any)
	reasons := make([]string, 0, len(rawReasons))
	for _, r := range rawReasons {
		if s, ok := r.(string); ok {
			reasons = append(reasons, s)
		}
	}
	if !reflect.DeepEqual(reasons, []string{"BOOKING_OPEN"}) {
		t.Fatalf("open booking POST /block reasons = %v, want [BOOKING_OPEN]", reasons)
	}

	// 4. Block gives 200 BLOCKED, and blocking again gives 409 customer_already_blocked.
	if code, body := call(blockPath, app, adminToken, blockBody); code != http.StatusOK || body["status"] != string(constants.CustomerStatusBlocked) {
		t.Fatalf("POST /block = %d %v, want 200 BLOCKED", code, body)
	}
	if code, body := call(blockPath, app, adminToken, blockBody); code != http.StatusConflict || errorCode(body) != "customer_already_blocked" {
		t.Fatalf("repeat POST /block = %d %v, want 409 customer_already_blocked", code, body)
	}

	// 5. Unblock with no body gives 200 ACTIVE, and again gives 409 customer_not_blocked.
	if code, body := call(unblockPath, app, adminToken, nil); code != http.StatusOK || body["status"] != string(constants.CustomerStatusActive) {
		t.Fatalf("POST /unblock = %d %v, want 200 ACTIVE", code, body)
	}
	if code, body := call(unblockPath, app, adminToken, nil); code != http.StatusConflict || errorCode(body) != "customer_not_blocked" {
		t.Fatalf("repeat POST /unblock = %d %v, want 409 customer_not_blocked", code, body)
	}

	// 6. A customer of another CPO gives 404 customer_not_found.
	otherBlockPath := "/api/v1/cpo/customers/" + otherCustomerID.String() + "/block"
	if code, body := call(otherBlockPath, app, adminToken, blockBody); code != http.StatusNotFound || errorCode(body) != "customer_not_found" {
		t.Fatalf("other CPO customer POST /block = %d %v, want 404 customer_not_found", code, body)
	}
}
