package broadcast_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/broadcast"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func TestBroadcastCPORoutesWithPostgreSQL(t *testing.T) {
	gin.SetMode(gin.TestMode)

	f := newFixture(t)
	other := newFixture(t)

	var cpoRow models.CPO
	if err := f.db.First(&cpoRow, "id = ?", f.cpoID).Error; err != nil {
		t.Fatalf("load CPO: %v", err)
	}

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
	authService, err := auth.NewService(f.db, config.Auth{AccessTokenTTL: 15 * time.Minute}, false, nil, tokens)
	if err != nil {
		t.Fatalf("create auth service: %v", err)
	}

	router := gin.New()
	broadcast.RegisterCPORoutes(router.Group("/api/v1"), authService, f.service)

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

	if rec := doReq(http.MethodGet, "/api/v1/cpo/customer-news", viewerToken, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("GET customer-news as viewer: got %d, want 403 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/v1/cpo/customer-news/count", ownerToken, []byte(`{"all_customers":true}`)); rec.Code != http.StatusOK {
		t.Fatalf("POST customer-news/count: got %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/v1/cpo/customer-news", ownerToken, []byte(`{}`)); rec.Code != http.StatusBadRequest {
		t.Fatalf("POST customer-news empty body: got %d, want 400 (%s)", rec.Code, rec.Body.String())
	}

	scheduled := time.Now().UTC().Add(1 * time.Hour).Format(time.RFC3339)
	createBody := []byte(`{"title":"Maintenance","body":"Planned tonight","all_customers":true,"scheduled_for":"` + scheduled + `"}`)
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
	if rec := doReq(http.MethodGet, "/api/v1/cpo/customer-news/"+created.ID, ownerToken, nil); rec.Code != http.StatusOK {
		t.Fatalf("GET customer-news/{id}: got %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/api/v1/cpo/customer-news/"+created.ID+"/cancel", ownerToken, nil); rec.Code != http.StatusOK {
		t.Fatalf("POST customer-news/{id}/cancel: got %d, want 200 (%s)", rec.Code, rec.Body.String())
	}

	otherOwner := other.staff(constants.CPORoleOwner)
	otherView, err := other.service.Create(t.Context(), otherOwner, broadcast.Request{
		Title:        "Other",
		Body:         "Other CPO",
		AllCustomers: true,
	})
	if err != nil {
		t.Fatalf("create other news: %v", err)
	}
	if rec := doReq(http.MethodGet, "/api/v1/cpo/customer-news/"+otherView.ID.String(), ownerToken, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("GET other CPO news: got %d, want 404 (%s)", rec.Code, rec.Body.String())
	}
}
