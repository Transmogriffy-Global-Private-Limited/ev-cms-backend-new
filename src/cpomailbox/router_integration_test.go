package cpomailbox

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
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport/tenantfixture"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func TestCPOMailboxRoutesWithPostgreSQL(t *testing.T) {
	gin.SetMode(gin.TestMode)

	svc, _, database := setup(t)
	tf := tenantfixture.New(t, database)
	var cpoRow models.CPO
	if err := database.First(&cpoRow, "id = ?", tf.CPOID).Error; err != nil {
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
	authService, err := auth.NewService(
		database,
		config.Auth{
			Issuer:          "cpomailbox-test",
			Audience:        "cpomailbox-test-api",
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

	router := gin.New()
	RegisterCPORoutes(router.Group("/api/v1/cpo"), authService, svc)

	issueToken := func(p auth.Principal) string {
		t.Helper()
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
			t.Fatalf("issue token: %v", err)
		}
		return tok
	}

	owner := tf.Staff(t, constants.CPORoleOwner)
	viewer := tf.Staff(t, constants.CPORoleViewer)
	ownerToken := issueToken(owner)
	viewerToken := issueToken(viewer)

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
	if rec := doReq(http.MethodPost, "/api/v1/cpo/mailbox/test", viewerToken, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("POST mailbox/test as viewer: got %d, want 403 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodDelete, "/api/v1/cpo/mailbox", viewerToken, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("DELETE mailbox as viewer: got %d, want 403 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPut, "/api/v1/cpo/mailbox", ownerToken, []byte(`{}`)); rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT mailbox invalid body: got %d, want 400 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/v1/cpo/mailbox/test", ownerToken, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("POST mailbox/test unconfigured: got %d, want 404 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodDelete, "/api/v1/cpo/mailbox", ownerToken, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("DELETE mailbox unconfigured: got %d, want 404 (%s)", rec.Code, rec.Body.String())
	}
}
