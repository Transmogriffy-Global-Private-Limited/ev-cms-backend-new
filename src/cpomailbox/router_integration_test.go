package cpomailbox_test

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
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpomailbox"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func TestCPOMailboxRoutesWithPostgreSQL(t *testing.T) {
	gin.SetMode(gin.TestMode)

	f := newFixture(t)
	var cpoRow models.CPO
	if err := f.db.First(&cpoRow, "id = ?", f.cpoID).Error; err != nil {
		t.Fatalf("load CPO: %v", err)
	}

	tokens, err := security.NewTokenManager(
		"cpomailbox-test",
		"cpomailbox-test-api",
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
	cpomailbox.RegisterCPORoutes(router.Group("/api/v1"), authService, f.service)

	issueToken := func(userID uuid.UUID, role string) string {
		t.Helper()
		pair, err := tokens.IssueTokenPair(security.SessionClaims{
			UserID:       userID,
			SessionID:    uuid.New(),
			Email:        "staff@example.com",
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
	ownerToken := issueToken(owner.UserID, constants.CPORoleOwner)
	viewerToken := issueToken(viewer.UserID, constants.CPORoleViewer)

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

	if rec := doReq(http.MethodGet, "/api/v1/cpo/mailbox", ownerToken, nil); rec.Code != http.StatusOK {
		t.Fatalf("GET mailbox: got %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPut, "/api/v1/cpo/mailbox", viewerToken, []byte(`{}`)); rec.Code != http.StatusForbidden {
		t.Fatalf("PUT mailbox as viewer: got %d, want 403 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPut, "/api/v1/cpo/mailbox", ownerToken, []byte(`{}`)); rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT mailbox invalid body: got %d, want 400 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/v1/cpo/mailbox/test", ownerToken, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("POST mailbox/test unconfigured: got %d, want 404 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodDelete, "/api/v1/cpo/mailbox", ownerToken, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE mailbox: got %d, want 204 (%s)", rec.Code, rec.Body.String())
	}
}
