package broadcast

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
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport/tenantfixture"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func TestBroadcastCPORoutesWithPostgreSQL(t *testing.T) {
	gin.SetMode(gin.TestMode)

	database := tenantfixture.OpenDatabase(t)
	tf := tenantfixture.New(t, database)
	var cpoRow models.CPO
	if err := database.First(&cpoRow, "id = ?", tf.CPOID).Error; err != nil {
		t.Fatalf("load CPO: %v", err)
	}

	svc := NewService(database, nil, nil)
	tokens, err := security.NewTokenManager(
		"broadcast-test",
		"broadcast-test-api",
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
			Issuer:          "broadcast-test",
			Audience:        "broadcast-test-api",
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

	if rec := doReq(http.MethodGet, "/api/v1/cpo/customer-news", viewerToken, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("GET customer-news as viewer: got %d, want 403 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/v1/cpo/customer-news/count", ownerToken, []byte(`{"all_customers":true}`)); rec.Code != http.StatusOK {
		t.Fatalf("POST customer-news/count: got %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/v1/cpo/customer-news", ownerToken, []byte(`{}`)); rec.Code != http.StatusBadRequest {
		t.Fatalf("POST customer-news empty body: got %d, want 400 (%s)", rec.Code, rec.Body.String())
	}

	ist := time.FixedZone("IST", 5*3600+30*60)
	nowIST := time.Now().In(ist)
	noonTomorrow := time.Date(nowIST.Year(), nowIST.Month(), nowIST.Day()+1, 12, 0, 0, 0, ist).UTC().Format(time.RFC3339)
	nightTomorrow := time.Date(nowIST.Year(), nowIST.Month(), nowIST.Day()+1, 23, 0, 0, 0, ist).UTC().Format(time.RFC3339)

	if rec := doReq(http.MethodPost, "/api/v1/cpo/customer-news/count", ownerToken, []byte(`{}`)); rec.Code != http.StatusBadRequest {
		t.Fatalf("POST customer-news/count empty: got %d, want 400 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/v1/cpo/customer-news", ownerToken, []byte(`{"title":"Night","line":"Too late","all_customers":true,"send_at":"`+nightTomorrow+`"}`)); rec.Code != http.StatusConflict {
		t.Fatalf("POST customer-news outside hours: got %d, want 409 (%s)", rec.Code, rec.Body.String())
	}

	createBody := []byte(`{"title":"Maintenance","line":"Planned tomorrow","all_customers":true,"send_at":"` + noonTomorrow + `"}`)
	rec := doReq(http.MethodPost, "/api/v1/cpo/customer-news", ownerToken, createBody)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST customer-news: got %d, want 201 (%s)", rec.Code, rec.Body.String())
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created news: %v", err)
	}
	if rec := doReq(http.MethodGet, "/api/v1/cpo/customer-news", ownerToken, nil); rec.Code != http.StatusOK {
		t.Fatalf("GET customer-news list: got %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodGet, "/api/v1/cpo/customer-news/"+created.ID, ownerToken, nil); rec.Code != http.StatusOK {
		t.Fatalf("GET customer-news/{id}: got %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPut, "/api/v1/cpo/customer-news/"+created.ID, ownerToken, []byte(`{}`)); rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT customer-news/{id} bad body: got %d, want 400 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPut, "/api/v1/cpo/customer-news/"+created.ID, ownerToken, []byte(`{"title":"Updated","line":"Updated line","all_customers":true,"send_at":"`+noonTomorrow+`"}`)); rec.Code != http.StatusOK {
		t.Fatalf("PUT customer-news/{id}: got %d, want 200 (%s)", rec.Code, rec.Body.String())
	}

	otherTF := tenantfixture.New(t, database)
	var otherCPO models.CPO
	if err := database.First(&otherCPO, "id = ?", otherTF.CPOID).Error; err != nil {
		t.Fatalf("load other CPO: %v", err)
	}
	otherToken := issueToken(otherTF.Staff(t, constants.CPORoleOwner))
	doOtherReq := func(method, path string, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+otherToken)
		req.Header.Set("X-CPO-App-Id", otherCPO.AppID)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	if rec := doOtherReq(http.MethodGet, "/api/v1/cpo/customer-news/"+created.ID, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("other CPO GET customer-news/{id}: got %d, want 404 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doOtherReq(http.MethodPut, "/api/v1/cpo/customer-news/"+created.ID, createBody); rec.Code != http.StatusNotFound {
		t.Fatalf("other CPO PUT customer-news/{id}: got %d, want 404 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doOtherReq(http.MethodPost, "/api/v1/cpo/customer-news/"+created.ID+"/cancel", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("other CPO POST cancel: got %d, want 404 (%s)", rec.Code, rec.Body.String())
	}

	if rec := doReq(http.MethodPost, "/api/v1/cpo/customer-news/"+created.ID+"/cancel", ownerToken, nil); rec.Code != http.StatusOK {
		t.Fatalf("POST customer-news/{id}/cancel: got %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/v1/cpo/customer-news/"+created.ID+"/cancel", ownerToken, nil); rec.Code != http.StatusConflict {
		t.Fatalf("POST customer-news/{id}/cancel twice: got %d, want 409 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodGet, "/api/v1/cpo/customer-news/"+uuid.NewString(), ownerToken, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("GET unknown news: got %d, want 404 (%s)", rec.Code, rec.Body.String())
	}
}
