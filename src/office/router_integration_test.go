package office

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
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport/tenantfixture"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func TestOfficeCPORoutesWithPostgreSQL(t *testing.T) {
	gin.SetMode(gin.TestMode)

	database := tenantfixture.OpenDatabase(t)
	tf := tenantfixture.New(t, database)
	var cpoRow models.CPO
	if err := database.First(&cpoRow, "id = ?", tf.CPOID).Error; err != nil {
		t.Fatalf("load CPO: %v", err)
	}

	svc := NewService(database, operationalrealtime.New(database, config.Platform{}), nil, nil)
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
	authService, err := auth.NewService(
		database,
		config.Auth{
			Issuer:          "office-test",
			Audience:        "office-test-api",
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
		now, sessionID := time.Now().UTC(), uuid.New()
		if err := database.Create(&models.AuthSession{ID: sessionID, UserID: p.UserID, Scope: constants.AuthScopeCPO, CPOID: p.CPOID, Role: p.Role,
			TokenVersion: 1, CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(time.Hour)}).Error; err != nil {
			t.Fatalf("create staff session: %v", err)
		}
		issued, _, err := tokens.Issue(now, p.UserID, sessionID, constants.AuthScopeCPO, p.CPOID, p.Role, 1)
		if err != nil {
			t.Fatalf("issue token: %v", err)
		}
		return issued
	}
	token := issueToken(tf.Staff(t, constants.CPORoleOwner))
	limited := tf.Staff(t, constants.CPORoleViewer) // before the messages: staff don't see older ones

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

	if err := svc.Tell(database, Message{CPOID: tf.CPOID, Topic: TopicChargers, Kind: "charger_offline", Title: "Offline", Line: "Charger down", NextStep: "Check", ResourceType: "charger", ResourceID: "C1"}); err != nil {
		t.Fatalf("tell charger message: %v", err)
	}
	if err := svc.Tell(database, Message{CPOID: tf.CPOID, Topic: Topic("daily_summary"), Kind: "daily_summary", Title: "Summary", Line: "Daily", NextStep: "Review", ResourceType: "summary", ResourceID: "D1"}); err != nil {
		t.Fatalf("tell summary message: %v", err)
	}

	rec := doReq(http.MethodGet, "/api/v1/cpo/office-messages", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET office-messages: got %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var page PageView
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode office-messages: %v", err)
	}
	if len(page.Items) < 2 || page.UnreadCount < 2 {
		t.Fatalf("expected >=2 messages and unread, got %d items, %d unread", len(page.Items), page.UnreadCount)
	}
	if rec := doReq(http.MethodPost, "/api/v1/cpo/office-messages/"+page.Items[0].ID.String()+"/read", nil); rec.Code != http.StatusOK {
		t.Fatalf("POST office-messages/read: got %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/v1/cpo/office-messages/"+uuid.NewString()+"/read", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("POST office-messages/read missing: got %d, want 404 (%s)", rec.Code, rec.Body.String())
	}
	recAll := doReq(http.MethodPost, "/api/v1/cpo/office-messages/read-all", nil)
	if recAll.Code != http.StatusOK {
		t.Fatalf("POST office-messages/read-all: got %d, want 200 (%s)", recAll.Code, recAll.Body.String())
	}
	var readAll ReadAllView
	if err := json.Unmarshal(recAll.Body.Bytes(), &readAll); err != nil || readAll.UnreadCount != 0 {
		t.Fatalf("expected unread_count 0 after read-all, got %+v (%v)", readAll, err)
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

	// Staff with only chargers.read see only Chargers, in the bell and in the choices.
	for _, topic := range topics {
		if topic.key == TopicChargers {
			continue
		}
		if err := database.Exec(`INSERT INTO cpo_membership_permission_overrides (membership_id, permission, effect, created_by) SELECT id, ?, 'DENY', user_id FROM cpo_memberships WHERE user_id = ?`,
			topic.permission, limited.UserID).Error; err != nil {
			t.Fatalf("deny %s: %v", topic.permission, err)
		}
	}
	token = issueToken(limited)
	rec = doReq(http.MethodGet, "/api/v1/cpo/office-messages", nil)
	var seen PageView
	if err := json.Unmarshal(rec.Body.Bytes(), &seen); err != nil || rec.Code != http.StatusOK || len(seen.Items) != 1 || seen.Items[0].Topic != TopicChargers {
		t.Fatalf("bell with only chargers.read: got %d (%s), want the charger message only", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodGet, "/api/v1/cpo/notification-choices", nil)
	var choices ChoicesView
	if err := json.Unmarshal(rec.Body.Bytes(), &choices); err != nil || rec.Code != http.StatusOK || len(choices.Topics) != 1 || choices.Topics[0].Topic != TopicChargers {
		t.Fatalf("choices with only chargers.read: got %d (%s), want Chargers only", rec.Code, rec.Body.String())
	}

	// Another company can't see or read the message.
	otherTF := tenantfixture.New(t, database)
	cpoRow = models.CPO{}
	if err := database.First(&cpoRow, "id = ?", otherTF.CPOID).Error; err != nil {
		t.Fatalf("load other CPO: %v", err)
	}
	token = issueToken(otherTF.Staff(t, constants.CPORoleOwner))
	if rec := doReq(http.MethodPost, "/api/v1/cpo/office-messages/"+page.Items[0].ID.String()+"/read", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("other CPO POST office-messages/read: got %d, want 404 (%s)", rec.Code, rec.Body.String())
	}
}
