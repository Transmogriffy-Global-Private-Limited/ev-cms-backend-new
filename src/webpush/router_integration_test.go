package webpush

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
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

func TestWebPushCPORoutesWithPostgreSQL(t *testing.T) {
	gin.SetMode(gin.TestMode)

	database := tenantfixture.OpenDatabase(t)
	tf := tenantfixture.New(t, database)
	var cpoRow models.CPO
	if err := database.First(&cpoRow, "id = ?", tf.CPOID).Error; err != nil {
		t.Fatalf("load CPO: %v", err)
	}

	box, err := security.NewSecretBox("test", []byte(strings.Repeat("k", 32)))
	if err != nil {
		t.Fatalf("create secret box: %v", err)
	}
	svc, err := NewService(t.Context(), database, box, "")
	if err != nil {
		t.Fatalf("create webpush service: %v", err)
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
	authService, err := auth.NewService(
		database,
		config.Auth{
			Issuer:          "webpush-test",
			Audience:        "webpush-test-api",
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

	owner := tf.Staff(t, constants.CPORoleOwner)
	now := time.Now().UTC()
	sessionID := uuid.New()
	session := models.AuthSession{
		ID:           sessionID,
		UserID:       owner.UserID,
		Scope:        constants.AuthScopeCPO,
		CPOID:        owner.CPOID,
		Role:         owner.Role,
		TokenVersion: 1,
		CreatedAt:    now,
		LastSeenAt:   now,
		ExpiresAt:    now.Add(time.Hour),
	}
	if err := database.Create(&session).Error; err != nil {
		t.Fatalf("create staff session: %v", err)
	}
	token, _, err := tokens.Issue(now, owner.UserID, sessionID, constants.AuthScopeCPO, owner.CPOID, owner.Role, 1)
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}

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
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate p256 key: %v", err)
	}
	authSecret := make([]byte, 16)
	if _, err := rand.Read(authSecret); err != nil {
		t.Fatalf("generate auth secret: %v", err)
	}
	p256dh := base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes())
	authB64 := base64.RawURLEncoding.EncodeToString(authSecret)
	subBody := []byte(`{"endpoint":"https://fcm.googleapis.com/fcm/send/test-1","expirationTime":null,"keys":{"p256dh":"` + p256dh + `","auth":"` + authB64 + `"}}`)
	if rec := doReq(http.MethodPost, "/api/v1/cpo/browser-popups/subscribe", subBody); rec.Code != http.StatusNoContent {
		t.Fatalf("POST browser-popups/subscribe: got %d, want 204 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/v1/cpo/browser-popups/unsubscribe", []byte(`{}`)); rec.Code != http.StatusBadRequest {
		t.Fatalf("POST browser-popups/unsubscribe empty: got %d, want 400 (%s)", rec.Code, rec.Body.String())
	}
	otherTF := tenantfixture.New(t, database)
	otherOwner := otherTF.Staff(t, constants.CPORoleOwner)
	if err := svc.Unsubscribe(t.Context(), otherOwner, "https://fcm.googleapis.com/fcm/send/test-1"); err != nil {
		t.Fatalf("other CPO unsubscribe: %v", err)
	}
	saved := func(want int64) {
		t.Helper()
		var count int64
		if err := database.Model(&subscriptionRow{}).Where("endpoint = ?", "https://fcm.googleapis.com/fcm/send/test-1").Count(&count).Error; err != nil || count != want {
			t.Fatalf("saved browsers = %d (%v), want %d", count, err, want)
		}
	}
	saved(1)
	if rec := doReq(http.MethodPost, "/api/v1/cpo/browser-popups/unsubscribe", []byte(`{"endpoint":"https://fcm.googleapis.com/fcm/send/test-1"}`)); rec.Code != http.StatusNoContent {
		t.Fatalf("POST browser-popups/unsubscribe: got %d, want 204 (%s)", rec.Code, rec.Body.String())
	}
	saved(0)
}
