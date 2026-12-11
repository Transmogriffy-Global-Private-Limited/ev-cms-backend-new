package driverduty

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverdocs"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type staffHTTP struct {
	t      *testing.T
	router *gin.Engine
	issue  func(auth.Principal) string
}

func newStaffHTTP(t *testing.T, f *fixture) staffHTTP {
	t.Helper()
	gin.SetMode(gin.TestMode)
	tokens, err := security.NewTokenManager("cpo-onboard-test", "cpo-onboard-test-api", 15*time.Minute,
		[]byte(strings.Repeat("s", 32)), []byte(strings.Repeat("e", 32)))
	if err != nil {
		t.Fatal(err)
	}
	authService, err := auth.NewService(f.database, config.Auth{
		Issuer: "cpo-onboard-test", Audience: "cpo-onboard-test-api", AccessTTL: 15 * time.Minute,
		SessionTTL: time.Hour, RateLimitWindow: time.Minute, RateLimitMax: 100,
	}, false, nil, tokens)
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	RegisterCPORoutes(router.Group("/api/v1/cpo/cow"), authService, f.service)
	issue := func(p auth.Principal) string {
		now := time.Now().UTC()
		sessionID := uuid.New()
		session := models.AuthSession{ID: sessionID, UserID: p.UserID, Scope: constants.AuthScopeCPO, CPOID: p.CPOID, Role: p.Role,
			TokenVersion: 1, CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(time.Hour)}
		if err := f.database.Create(&session).Error; err != nil {
			t.Fatal(err)
		}
		token, _, err := tokens.Issue(now, p.UserID, sessionID, constants.AuthScopeCPO, p.CPOID, p.Role, 1)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	return staffHTTP{t: t, router: router, issue: issue}
}

func (h staffHTTP) do(req *http.Request, appID, bearer string) *httptest.ResponseRecorder {
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	req.Header.Set("X-CPO-App-ID", appID)
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func (h staffHTTP) json(method, path, appID, bearer string, body any) (int, map[string]any) {
	h.t.Helper()
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			h.t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(payload))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := h.do(req, appID, bearer)
	var decoded map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &decoded)
	return rec.Code, decoded
}

type uploadPart struct {
	name, value string
	file        []byte
}

func (h staffHTTP) upload(path, appID, bearer string, parts ...uploadPart) (int, map[string]any) {
	h.t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for _, part := range parts {
		if part.file != nil {
			w, err := writer.CreateFormFile(part.name, part.name+".bin")
			if err != nil {
				h.t.Fatal(err)
			}
			_, _ = w.Write(part.file)
			continue
		}
		if err := writer.WriteField(part.name, part.value); err != nil {
			h.t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		h.t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := h.do(req, appID, bearer)
	var decoded map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &decoded)
	return rec.Code, decoded
}

func errCode(body map[string]any) string {
	e, _ := body["error"].(map[string]any)
	code, _ := e["code"].(string)
	return code
}

func TestCPOOnboardingRoutesPostgres(t *testing.T) {
	f := newFixture(t)
	h := newStaffHTTP(t, f)
	tenant := f.tenant()
	other := f.tenant()
	app := tenant.cpo.AppID
	owner := h.issue(tenant.owner)
	viewer := h.issue(f.staff(tenant.cpo.ID, constants.CPORoleViewer))
	noManage := h.issue(f.staff(tenant.cpo.ID, constants.CPORoleOwner, cpopermissions.CowDriversManage))
	noRead := h.issue(f.staff(tenant.cpo.ID, constants.CPORoleOwner, cpopermissions.CowDriversRead))
	base := "/api/v1/cpo/cow/drivers"

	// Create: 201, inactive at create maps to SUSPENDED, details optional.
	code, created := h.json(http.MethodPost, base, app, owner, map[string]any{
		"email": newEmail("http"), "full_name": "HTTP Driver", "phone": "+919800000077", "active": false,
		"profile": map[string]any{"legal_name": "HTTP Driver", "address": map[string]any{"city": "Kolkata", "state": "West Bengal", "pincode": "700001"}},
	})
	if code != http.StatusCreated || created["status"] != StatusSuspended || created["application_id"] != nil {
		t.Fatalf("create = %d %v", code, created)
	}
	profile, _ := created["profile"].(map[string]any)
	if profile == nil || profile["version"] != float64(1) {
		t.Fatalf("create profile = %v", created["profile"])
	}
	driverID := created["driver"].(map[string]any)["id"].(string)
	driverPath := base + "/" + driverID

	if code, body := h.json(http.MethodPost, base, app, owner, map[string]any{"email": created["driver"].(map[string]any)["email"], "full_name": "Again"}); code != http.StatusConflict || errCode(body) != "driver_already_registered" {
		t.Fatalf("duplicate create = %d %v", code, body)
	}
	if code, body := h.json(http.MethodPost, base, app, owner, map[string]any{"email": newEmail("x"), "full_name": "X", "surprise": 1}); code != http.StatusBadRequest || errCode(body) != "invalid_request" {
		t.Fatalf("unknown field create = %d %v", code, body)
	}
	if code, _ := h.json(http.MethodPost, base, app, noManage, map[string]any{"email": newEmail("y"), "full_name": "Y"}); code != http.StatusForbidden {
		t.Fatalf("create without manage = %d", code)
	}
	if code, _ := h.json(http.MethodPost, base, app, "", map[string]any{"email": newEmail("z"), "full_name": "Z"}); code != http.StatusUnauthorized {
		t.Fatalf("create without token = %d", code)
	}

	// Details: PUT with the profile version fence.
	code, updated := h.json(http.MethodPut, driverPath+"/details", app, owner, map[string]any{
		"expected_profile_version": 1, "full_name": "HTTP Driver Two", "profile": map[string]any{"driving_experience_years": 4},
	})
	if code != http.StatusOK || updated["driver"].(map[string]any)["full_name"] != "HTTP Driver Two" || updated["profile"].(map[string]any)["version"] != float64(2) {
		t.Fatalf("details = %d %v", code, updated)
	}
	if code, body := h.json(http.MethodPut, driverPath+"/details", app, owner, map[string]any{"expected_profile_version": 1, "full_name": "Stale"}); code != http.StatusConflict || errCode(body) != "driver_profile_version_conflict" {
		t.Fatalf("stale details = %d %v", code, body)
	}
	if code, _ := h.json(http.MethodPut, driverPath+"/details", app, viewer, map[string]any{"expected_profile_version": 2, "full_name": "Viewer"}); code != http.StatusForbidden {
		t.Fatalf("viewer details = %d", code)
	}
	otherDriver := must(f.service.CreateDriver(t.Context(), other.owner, CreateDriverRequest{Email: newEmail("other"), FullName: "Other"}))(t)
	if code, body := h.json(http.MethodPut, base+"/"+otherDriver.Driver.ID.String()+"/details", app, owner, map[string]any{"expected_profile_version": 0, "full_name": "Cross"}); code != http.StatusNotFound || errCode(body) != "driver_not_found" {
		t.Fatalf("cross-CPO details = %d %v", code, body)
	}

	// Documents without a store: list works, upload is 503.
	if code, body := h.json(http.MethodGet, driverPath+"/documents", app, viewer, nil); code != http.StatusOK || body["max_documents"] != float64(MaxDriverDocuments) {
		t.Fatalf("list without store = %d %v", code, body)
	}
	if code, body := h.upload(driverPath+"/documents", app, owner, uploadPart{name: "label", value: "Licence"}, uploadPart{name: "front", file: testPNG}); code != http.StatusServiceUnavailable || errCode(body) != "driver_documents_unavailable" {
		t.Fatalf("upload without store = %d %v", code, body)
	}
	store, err := driverdocs.NewDocumentStore(t.TempDir(), "test-v1", bytes.Repeat([]byte("k"), 32))
	if err != nil {
		t.Fatal(err)
	}
	f.service.SetDocumentStore(store)

	// Upload: 201 with preset normalisation and a back side.
	code, doc := h.upload(driverPath+"/documents", app, owner,
		uploadPart{name: "label", value: "Driving licence"}, uploadPart{name: "doc_type", value: "DRIVING_LICENCE"},
		uploadPart{name: "number", value: "WB-12 2019 0001234"}, uploadPart{name: "expiry_date", value: "2035-01-31"},
		uploadPart{name: "front", file: testPNG}, uploadPart{name: "back", file: testPDF})
	if code != http.StatusCreated || doc["document_number"] != "WB1220190001234" || doc["back"] == nil {
		t.Fatalf("upload = %d %v", code, doc)
	}
	docID := doc["id"].(string)
	for _, bad := range []struct {
		name  string
		parts []uploadPart
		want  string
	}{
		{"no front", []uploadPart{{name: "label", value: "X"}}, "invalid_document"},
		{"unknown field", []uploadPart{{name: "label", value: "X"}, {name: "colour", value: "red"}, {name: "front", file: testPNG}}, "invalid_request"},
		{"repeated field", []uploadPart{{name: "label", value: "X"}, {name: "label", value: "Y"}, {name: "front", file: testPNG}}, "invalid_request"},
		{"text field as file", []uploadPart{{name: "label", file: []byte("X")}, {name: "front", file: testPNG}}, "invalid_request"},
		{"bad aadhaar", []uploadPart{{name: "label", value: "A"}, {name: "doc_type", value: "AADHAAR"}, {name: "number", value: "123412341234"}, {name: "front", file: testPNG}}, "invalid_document"},
	} {
		if code, body := h.upload(driverPath+"/documents", app, owner, bad.parts...); code != http.StatusBadRequest || errCode(body) != bad.want {
			t.Fatalf("%s = %d %v", bad.name, code, body)
		}
	}
	if code, _ := h.upload(driverPath+"/documents", app, viewer, uploadPart{name: "label", value: "V"}, uploadPart{name: "front", file: testPNG}); code != http.StatusForbidden {
		t.Fatalf("viewer upload = %d", code)
	}
	bigReq := httptest.NewRequest(http.MethodPost, driverPath+"/documents", strings.NewReader("x"))
	bigReq.Header.Set("Content-Type", "application/json")
	if rec := h.do(bigReq, app, owner); rec.Code != http.StatusBadRequest {
		t.Fatalf("non-multipart upload = %d", rec.Code)
	}
	var huge bytes.Buffer
	mw := multipart.NewWriter(&huge)
	_ = mw.WriteField("label", "Huge")
	fw, _ := mw.CreateFormFile("front", "f.png")
	_, _ = fw.Write(append(testPNG, bytes.Repeat([]byte{0}, MaxDocumentFileBytes)...))
	_ = mw.Close()
	hugeReq := httptest.NewRequest(http.MethodPost, driverPath+"/documents", &huge)
	hugeReq.Header.Set("Content-Type", mw.FormDataContentType())
	if rec := h.do(hugeReq, app, owner); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_document") {
		t.Fatalf("oversize file = %d %s", rec.Code, rec.Body.String())
	}

	// List and download (read permission).
	code, list := h.json(http.MethodGet, driverPath+"/documents", app, viewer, nil)
	if docs, _ := list["documents"].([]any); code != http.StatusOK || len(docs) != 1 {
		t.Fatalf("list = %d %v", code, list)
	}
	if code, _ := h.json(http.MethodGet, driverPath+"/documents", app, noRead, nil); code != http.StatusForbidden {
		t.Fatalf("list without read = %d", code)
	}
	rec := h.do(httptest.NewRequest(http.MethodGet, driverPath+"/documents/"+docID+"/files/back", nil), app, viewer)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/pdf" || !bytes.Equal(rec.Body.Bytes(), testPDF) ||
		rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
		!strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("download back = %d %v", rec.Code, rec.Header())
	}
	for _, path := range []string{
		driverPath + "/documents/" + docID + "/files/middle",
		driverPath + "/documents/not-a-uuid/files/front",
		driverPath + "/documents/" + uuid.NewString() + "/files/front",
	} {
		if code, body := h.json(http.MethodGet, path, app, viewer, nil); code != http.StatusNotFound || errCode(body) != "document_not_found" {
			t.Fatalf("GET %s = %d %v", path, code, body)
		}
	}

	// Delete: manage only, 204, then gone.
	if code, _ := h.json(http.MethodDelete, driverPath+"/documents/"+docID, app, viewer, nil); code != http.StatusForbidden {
		t.Fatalf("viewer delete = %d", code)
	}
	if rec := h.do(httptest.NewRequest(http.MethodDelete, driverPath+"/documents/"+docID, nil), app, owner); rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body.String())
	}
	if code, body := h.json(http.MethodDelete, driverPath+"/documents/"+docID, app, owner, nil); code != http.StatusNotFound || errCode(body) != "document_not_found" {
		t.Fatalf("delete again = %d %v", code, body)
	}

	// The created-inactive Driver is reinstated with the existing route.
	code, detail := h.json(http.MethodGet, driverPath, app, viewer, nil)
	if code != http.StatusOK {
		t.Fatalf("detail = %d %v", code, detail)
	}
	if code, body := h.json(http.MethodPost, driverPath+"/reinstate", app, owner, map[string]any{"expected_version": detail["version"], "reason": "Ready"}); code != http.StatusOK || body["status"] != StatusActive {
		t.Fatalf("reinstate = %d %v", code, body)
	}
}
