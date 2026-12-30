package office_test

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
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/office"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func TestOfficeCPORoutesWithPostgreSQL(t *testing.T) {
	gin.SetMode(gin.TestMode)

	f := newFixture(t)
	var cpoRow models.CPO
	if err := f.db.First(&cpoRow, "id = ?", f.cpoID).Error; err != nil {
		t.Fatalf("load CPO: %v", err)
	}

	tokens, err := security.NewTokenManager(
		"office-test",
		"office-test-api",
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
	office.RegisterCPORoutes(router.Group("/api/v1"), authService, f.service)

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

	if rec := doReq(http.MethodGet, "/api/v1/cpo/office-messages", nil); rec.Code != http.StatusOK {
		t.Fatalf("GET office-messages: got %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/v1/cpo/office-messages/"+uuid.NewString()+"/read", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("POST office-messages/read missing: got %d, want 404 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/v1/cpo/office-messages/read-all", nil); rec.Code != http.StatusOK {
		t.Fatalf("POST office-messages/read-all: got %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodGet, "/api/v1/cpo/notification-choices", nil); rec.Code != http.StatusOK {
		t.Fatalf("GET notification-choices: got %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPut, "/api/v1/cpo/notification-choices/daily_summary", []byte(`{}`)); rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT notification-choices missing email: got %d, want 400 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPut, "/api/v1/cpo/notification-choices/daily_summary", []byte(`{"email":true}`)); rec.Code != http.StatusOK {
		t.Fatalf("PUT notification-choices: got %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
}
