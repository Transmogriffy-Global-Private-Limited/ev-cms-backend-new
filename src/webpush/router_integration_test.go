package webpush_test

import (
	"bytes"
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
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/webpush"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func TestWebPushCPORoutesWithPostgreSQL(t *testing.T) {
	gin.SetMode(gin.TestMode)

	f := newFixture(t)
	var cpoRow models.CPO
	if err := f.db.First(&cpoRow, "id = ?", f.cpoID).Error; err != nil {
		t.Fatalf("load CPO: %v", err)
	}

	tokens, err := security.NewTokenManager(
		"webpush-test",
		"webpush-test-api",
		15*time.Minute,
		[]byte(strings.Repeat("s", 32)),
		[]byte(strings.Repeat("e", 32)),
	)
	if err != nil {
		t.Fatalf("create token manager: %v", err)
	}
	authService, err := auth.NewService(f.db, config.Auth{AccessTokenTTL: 15 * time.Minute}, false, nil, tokens)
	if err != nil {
		t.Fatalf("create auth service: %v", err)
	}

	router := gin.New()
	webpush.RegisterCPORoutes(router.Group("/api/v1"), authService, f.service)

	owner := f.staff(constants.CPORoleOwner)
	pair, err := tokens.IssueTokenPair(security.SessionClaims{
		UserID:       owner.UserID,
		SessionID:    uuid.New(),
		Email:        "owner@example.com",
		UserKind:     constants.UserKindCPOStaff,
		TokenVersion: 1,
		CPOID:        &f.cpoID,
		CPORole:      &owner.Role,
	})
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	token := pair.AccessToken

	doReq := func(method, path string, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-CPO-App-Id", cpoRow.AppID)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	if rec := doReq(http.MethodGet, "/api/v1/cpo/browser-popups/key", nil); rec.Code != http.StatusOK {
		t.Fatalf("GET browser-popups/key: got %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/v1/cpo/browser-popups/subscribe", []byte(`{}`)); rec.Code != http.StatusBadRequest {
		t.Fatalf("POST browser-popups/subscribe empty: got %d, want 400 (%s)", rec.Code, rec.Body.String())
	}
	subBody := []byte(`{"endpoint":"https://push.example/1","expirationTime":null,"keys":{"p256dh":"k1","auth":"a1"}}`)
	if rec := doReq(http.MethodPost, "/api/v1/cpo/browser-popups/subscribe", subBody); rec.Code != http.StatusNoContent {
		t.Fatalf("POST browser-popups/subscribe: got %d, want 204 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/v1/cpo/browser-popups/unsubscribe", []byte(`{"endpoint":"https://push.example/1"}`)); rec.Code != http.StatusNoContent {
		t.Fatalf("POST browser-popups/unsubscribe: got %d, want 204 (%s)", rec.Code, rec.Body.String())
	}
}
