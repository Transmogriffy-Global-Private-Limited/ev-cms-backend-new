package driverapplication

import (
	"bytes"
	"context"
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
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func TestCPODriverApplicationAndDocumentRoutesWithPostgreSQL(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	f := newFixture(t)
	store, err := NewDocumentStore(t.TempDir(), "test-key", bytes.Repeat([]byte("k"), 32))
	if err != nil {
		t.Fatalf("create document store: %v", err)
	}
	f.service.SetDocumentStore(store)

	ten := f.tenant(true)
	otherTen := f.tenant(true)

	tokens, err := security.NewTokenManager(
		"cow-drvapp-test",
		"cow-drvapp-test-api",
		15*time.Minute,
		[]byte(strings.Repeat("s", 32)),
		[]byte(strings.Repeat("e", 32)),
	)
	if err != nil {
		t.Fatalf("create token manager: %v", err)
	}
	authService, err := auth.NewService(
		f.database,
		config.Auth{
			Issuer:          "cow-drvapp-test",
			Audience:        "cow-drvapp-test-api",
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

	issueStaffToken := func(p auth.Principal) string {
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
		if err := f.database.Create(&session).Error; err != nil {
			t.Fatalf("create staff session: %v", err)
		}
		tok, _, err := tokens.Issue(now, p.UserID, sessionID, constants.AuthScopeCPO, p.CPOID, p.Role, 1)
		if err != nil {
			t.Fatalf("issue staff token: %v", err)
		}
		return tok
	}

	ownerToken := issueStaffToken(ten.owner)
	otherOwnerToken := issueStaffToken(otherTen.owner)
	viewerToken := issueStaffToken(f.staff(ten.cpo.ID, constants.CPORoleViewer))

	// Create two submitted applications (first with uploaded encrypted docs, second seeded) for paging & filter tests.
	ctx := context.Background()
	driver1 := f.driver(ten.cpo)
	app1, err := f.service.SaveOwn(ctx, driver1, completeRequest(0))
	if err != nil {
		t.Fatalf("save app1: %v", err)
	}
	expiry := time.Now().UTC().AddDate(5, 0, 0).Format(dateLayout)
	docsRes, err := f.service.UploadOwnDocument(ctx, driver1, DocDrivingLicence, UploadDocumentRequest{
		ExpectedVersion: version(app1.Version),
		Number:          "WB0620110012345",
		ExpiryDate:      expiry,
		Front:           &DocumentFileInput{Content: dummyPDF},
	})
	if err != nil {
		t.Fatalf("upload DL: %v", err)
	}
	docsRes, err = f.service.UploadOwnDocument(ctx, driver1, DocEPIC, UploadDocumentRequest{
		ExpectedVersion: version(docsRes.ApplicationVersion),
		Number:          "ABC1234567",
		Front:           &DocumentFileInput{Content: dummyPNG},
	})
	if err != nil {
		t.Fatalf("upload EPIC: %v", err)
	}
	app1, err = f.service.SubmitOwn(ctx, driver1, VersionRequest{ExpectedVersion: version(docsRes.ApplicationVersion)})
	if err != nil {
		t.Fatalf("submit app1: %v", err)
	}

	driver2 := f.driver(ten.cpo)
	app2, err := f.service.SaveOwn(ctx, driver2, completeRequest(0))
	if err != nil {
		t.Fatalf("save app2: %v", err)
	}
	f.seedVerifiedDocuments(ten, app2.ID)
	app2, err = f.service.SubmitOwn(ctx, driver2, VersionRequest{ExpectedVersion: version(app2.Version)})
	if err != nil {
		t.Fatalf("submit app2: %v", err)
	}

	// Issue a Driver bearer token to verify strict plane separation (403 forbidden on CPO routes).
	driverSessionID := uuid.New()
	now := time.Now().UTC()
	if err := f.database.Exec(`INSERT INTO cow_driver_sessions (id, cpo_id, driver_id, token_version, created_at, last_seen_at, expires_at)
        VALUES (?, ?, ?, 1, ?, ?, ?)`, driverSessionID, ten.cpo.ID, driver1.DriverID, now, now, now.Add(time.Hour)).Error; err != nil {
		t.Fatalf("create driver session: %v", err)
	}
	driverToken, _, err := tokens.Issue(now, driver1.DriverID, driverSessionID, constants.AuthScopeDriver, &ten.cpo.ID, nil, 1)
	if err != nil {
		t.Fatalf("issue driver token: %v", err)
	}

	router := gin.New()
	RegisterCPORoutes(router.Group("/api/v1/cpo/cow/driver-applications"), authService, f.service)

	rawCall := func(method, path, appID, bearer string, body any) *httptest.ResponseRecorder {
		var payload []byte
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				t.Fatalf("marshal request body: %v", err)
			}
			payload = b
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(payload))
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
		return rec
	}
	call := func(method, path, appID, bearer string, body any) (int, map[string]any) {
		rec := rawCall(method, path, appID, bearer, body)
		var decoded map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &decoded)
		if rec.Code == http.StatusOK && rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s 200 missing Cache-Control: no-store", method, path)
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

	app := ten.cpo.AppID
	base := "/api/v1/cpo/cow/driver-applications"
	app1Path := base + "/" + app1.ID.String()
	app2Path := base + "/" + app2.ID.String()

	// 1. All 9 routes: 401 without token and 403 forbidden with Driver token.
	routes := []struct{ method, path string }{
		{http.MethodGet, base},
		{http.MethodGet, app1Path},
		{http.MethodPost, app1Path + "/start-review"},
		{http.MethodPost, app1Path + "/request-changes"},
		{http.MethodPost, app1Path + "/approve"},
		{http.MethodPost, app1Path + "/reject"},
		{http.MethodGet, app1Path + "/documents/DRIVING_LICENCE/files/front"},
		{http.MethodPost, app1Path + "/documents/DRIVING_LICENCE/verify"},
		{http.MethodPost, app1Path + "/documents/DRIVING_LICENCE/reject"},
	}
	for _, r := range routes {
		if code, _ := call(r.method, r.path, app, "", nil); code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s %s = %d, want 401", r.method, r.path, code)
		}
		if code, _ := call(r.method, r.path, app, driverToken, nil); code != http.StatusForbidden {
			t.Fatalf("driver token %s %s = %d, want 403", r.method, r.path, code)
		}
	}

	// 2. Owner & Viewer: list, detail, document download, document verify/reject, start-review, approve.
	if code, list := call(http.MethodGet, base, app, viewerToken, nil); code != http.StatusOK || len(list["items"].([]any)) != 2 {
		t.Fatalf("viewer GET list = %d %v, want 2 items", code, list)
	}
	if code, detail := call(http.MethodGet, app1Path, app, viewerToken, nil); code != http.StatusOK || len(detail["history"].([]any)) == 0 {
		t.Fatalf("viewer GET detail = %d %v", code, detail)
	}
	dlRec := rawCall(http.MethodGet, app1Path+"/documents/DRIVING_LICENCE/files/front", app, viewerToken, nil)
	if dlRec.Code != http.StatusOK || !bytes.Equal(dlRec.Body.Bytes(), dummyPDF) || dlRec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("GET document file = %d len=%d nosniff=%q", dlRec.Code, dlRec.Body.Len(), dlRec.Header().Get("X-Content-Type-Options"))
	}

	// Viewer cannot start-review, verify, or approve.
	if code, _ := call(http.MethodPost, app1Path+"/approve", app, viewerToken, map[string]any{"expected_version": app1.Version}); code != http.StatusForbidden {
		t.Fatalf("viewer POST approve = %d, want 403", code)
	}
	if code, _ := call(http.MethodPost, app1Path+"/documents/DRIVING_LICENCE/verify", app, viewerToken, map[string]any{"expected_version": app1.Version}); code != http.StatusForbidden {
		t.Fatalf("viewer POST doc verify = %d, want 403", code)
	}

	// Owner: start-review -> verify documents -> approve.
	code, started := call(http.MethodPost, app1Path+"/start-review", app, ownerToken, map[string]any{"expected_version": app1.Version})
	if code != http.StatusOK || started["status"] != StatusUnderReview {
		t.Fatalf("POST start-review = %d %v", code, started)
	}
	v := int64(started["version"].(float64))

	code, docVerify1 := call(http.MethodPost, app1Path+"/documents/DRIVING_LICENCE/verify", app, ownerToken, map[string]any{"expected_version": v})
	if code != http.StatusOK {
		t.Fatalf("POST doc verify DL = %d %v", code, docVerify1)
	}
	v = int64(docVerify1["application_version"].(float64))

	code, docVerify2 := call(http.MethodPost, app1Path+"/documents/EPIC/verify", app, ownerToken, map[string]any{"expected_version": v})
	if code != http.StatusOK {
		t.Fatalf("POST doc verify EPIC = %d %v", code, docVerify2)
	}
	v = int64(docVerify2["application_version"].(float64))

	code, approved := call(http.MethodPost, app1Path+"/approve", app, ownerToken, map[string]any{"expected_version": v})
	if code != http.StatusOK || approved["status"] != StatusApproved {
		t.Fatalf("POST approve = %d %v", code, approved)
	}

	// 4. Malformed ID & another CPO's ID -> 404 application_not_found.
	if code, body := call(http.MethodGet, base+"/not-a-uuid", app, ownerToken, nil); code != http.StatusNotFound || errorCode(body) != "application_not_found" {
		t.Fatalf("bad uuid = %d %v, want 404 application_not_found", code, body)
	}
	if code, body := call(http.MethodGet, app1Path, otherTen.cpo.AppID, otherOwnerToken, nil); code != http.StatusNotFound || errorCode(body) != "application_not_found" {
		t.Fatalf("cross-CPO = %d %v, want 404 application_not_found", code, body)
	}

	// 5. Stale expected_version -> 409; reject without reason -> 400 invalid_reason; unknown body field -> 400 invalid_request.
	code, started2 := call(http.MethodPost, app2Path+"/start-review", app, ownerToken, map[string]any{"expected_version": app2.Version})
	if code != http.StatusOK {
		t.Fatalf("app2 start-review = %d %v", code, started2)
	}
	v2 := int64(started2["version"].(float64))
	if code, body := call(http.MethodPost, app2Path+"/approve", app, ownerToken, map[string]any{"expected_version": 999}); code != http.StatusConflict || errorCode(body) != "application_version_conflict" {
		t.Fatalf("stale version = %d %v, want 409 application_version_conflict", code, body)
	}
	if code, body := call(http.MethodPost, app2Path+"/reject", app, ownerToken, map[string]any{"expected_version": v2}); code != http.StatusBadRequest || errorCode(body) != "invalid_reason" {
		t.Fatalf("reject without reason = %d %v, want 400 invalid_reason", code, body)
	}
	if code, body := call(http.MethodPost, app2Path+"/documents/DRIVING_LICENCE/reject", app, ownerToken, map[string]any{"expected_version": v2}); code != http.StatusBadRequest || errorCode(body) != "invalid_reason" {
		t.Fatalf("doc reject without reason = %d %v, want 400 invalid_reason", code, body)
	}
	if code, body := call(http.MethodPost, app2Path+"/approve", app, ownerToken, map[string]any{"expected_version": v2, "extra": true}); code != http.StatusBadRequest || errorCode(body) != "invalid_request" {
		t.Fatalf("unknown field = %d %v, want 400 invalid_request", code, body)
	}

	// 6. List query filters & paging.
	if code, list := call(http.MethodGet, base+"?status=APPROVED&status=UNDER_REVIEW", app, ownerToken, nil); code != http.StatusOK || len(list["items"].([]any)) != 2 {
		t.Fatalf("repeated status filter = %d %v", code, list)
	}
	if code, list := call(http.MethodGet, base+"?status=APPROVED,UNDER_REVIEW", app, ownerToken, nil); code != http.StatusOK || len(list["items"].([]any)) != 2 {
		t.Fatalf("comma status filter = %d %v", code, list)
	}
	if code, body := call(http.MethodGet, base+"?driver_id=not-a-uuid", app, ownerToken, nil); code != http.StatusBadRequest || errorCode(body) != "invalid_driver_id" {
		t.Fatalf("bad driver_id = %d %v, want 400 invalid_driver_id", code, body)
	}
	if code, body := call(http.MethodGet, base+"?limit=abc", app, ownerToken, nil); code != http.StatusBadRequest || errorCode(body) != "invalid_limit" {
		t.Fatalf("bad limit = %d %v, want 400 invalid_limit", code, body)
	}
	code, page1 := call(http.MethodGet, base+"?limit=1", app, ownerToken, nil)
	if code != http.StatusOK || len(page1["items"].([]any)) != 1 || page1["next_cursor"] == nil {
		t.Fatalf("page1 limit=1 = %d %v", code, page1)
	}
	code, page2 := call(http.MethodGet, base+"?limit=1&cursor="+page1["next_cursor"].(string), app, ownerToken, nil)
	if code != http.StatusOK || len(page2["items"].([]any)) != 1 || page2["next_cursor"] != nil {
		t.Fatalf("page2 limit=1 = %d %v", code, page2)
	}
}
