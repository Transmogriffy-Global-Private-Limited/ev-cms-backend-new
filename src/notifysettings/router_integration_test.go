package notifysettings_test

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
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notifysettings"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func TestNotifySettingsCPORoutesWithPostgreSQL(t *testing.T) {
	gin.SetMode(gin.TestMode)

	f := newFixture(t)
	var cpoRow models.CPO
	if err := f.db.First(&cpoRow, "id = ?", f.cpoID).Error; err != nil {
		t.Fatalf("load CPO: %v", err)
	}

	tokens, err := security.NewTokenManager(
		"notifysettings-test",
		"notifysettings-test-api",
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
	notifysettings.RegisterCPORoutes(router.Group("/api/v1"), authService, f.service)

	issueToken := func(userID uuid.UUID, email string, role string) string {
		t.Helper()
		pair, err := tokens.IssueTokenPair(security.SessionClaims{
			UserID:       userID,
			SessionID:    uuid.New(),
			Email:        email,
			UserKind:     constants.UserKindCPOStaff,
			TokenVersion: 1,
			CPOID:        &f.cpoID,
			CPORole:      &role,
		})
		if err != nil {
			t.Fatalf("issue token: %v", err)
		}
		return pair.AccessToken
	}

	owner := f.staff(constants.CPORoleOwner)
	viewer := f.staff(constants.CPORoleViewer)
	ownerToken := issueToken(owner.UserID, "owner@example.com", constants.CPORoleOwner)
	viewerToken := issueToken(viewer.UserID, "viewer@example.com", constants.CPORoleViewer)

	doReq := func(method, path, token string, body []byte) *httptest.ResponseRecorder {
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

	if rec := doReq(http.MethodGet, "/api/v1/cpo/notification-rules", ownerToken, nil); rec.Code != http.StatusOK {
		t.Fatalf("GET notification-rules: got %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPut, "/api/v1/cpo/notification-rules/charging_started", viewerToken, []byte(`{"may_switch_off":false}`)); rec.Code != http.StatusForbidden {
		t.Fatalf("PUT notification-rules as viewer: got %d, want 403 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPut, "/api/v1/cpo/notification-rules/charging_started", ownerToken, []byte(`{}`)); rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT notification-rules missing field: got %d, want 400 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPut, "/api/v1/cpo/notification-rules/charging_started", ownerToken, []byte(`{"may_switch_off":false}`)); rec.Code != http.StatusOK {
		t.Fatalf("PUT notification-rules: got %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
}
