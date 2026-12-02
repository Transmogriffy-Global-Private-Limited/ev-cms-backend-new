package driverapplication

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// Dummy test files only: tiny byte strings that sniff as JPEG, PNG and PDF.
var (
	dummyJPEG = append([]byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00"), bytes.Repeat([]byte("j"), 64)...)
	dummyPNG  = append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte("p"), 64)...)
	dummyPDF  = []byte("%PDF-1.4\n% dummy test document, not a real ID\n%%EOF\n")
)

// seedVerifiedDocuments inserts a VERIFIED licence and EPIC straight into the
// table (no files, no version bump) so lifecycle tests can submit and approve.
func (f *fixture) seedVerifiedDocuments(tenant tenantFixture, applicationID uuid.UUID) {
	f.t.Helper()
	now := time.Now().UTC()
	expiry := now.AddDate(5, 0, 0).Format(dateLayout)
	for _, seed := range []struct{ docType, number string }{{DocDrivingLicence, "WB0620110012345"}, {DocEPIC, "ABC1234567"}} {
		var expiryValue any
		if seed.docType == DocDrivingLicence {
			expiryValue = expiry
		}
		fileID := uuid.New()
		if err := f.database.Exec(`INSERT INTO cow_driver_documents (id, cpo_id, application_id, doc_type, status, document_number, expiry_date,
            encryption_key_id, front_file_id, front_content_type, front_size_bytes, front_sha256, front_storage_key,
            uploaded_at, reviewed_at, reviewed_by_user_id, created_at, updated_at)
            VALUES (?, ?, ?, ?, 'VERIFIED', ?, ?, 'seed', ?, 'application/pdf', 10, ?, ?, ?, ?, ?, ?, ?)`,
			uuid.New(), tenant.cpo.ID, applicationID, seed.docType, seed.number, expiryValue, fileID,
			strings.Repeat("a", 64), tenant.cpo.ID.String()+"/"+fileID.String()+".enc", now, now, tenant.owner.UserID, now, now).Error; err != nil {
			f.t.Fatalf("seed documents: %v", err)
		}
	}
}

func (f *fixture) withStore() string {
	f.t.Helper()
	root := filepath.Join(f.t.TempDir(), "driver-documents")
	store, err := NewDocumentStore(root, "test-v1", bytes.Repeat([]byte("k"), 32))
	if err != nil {
		f.t.Fatal(err)
	}
	f.service.SetDocumentStore(store)
	return root
}

func licence(expected int64) UploadDocumentRequest {
	return UploadDocumentRequest{ExpectedVersion: version(expected), Number: "wb06 2011-0012345",
		ExpiryDate: time.Now().AddDate(3, 0, 0).Format(dateLayout), Front: &DocumentFileInput{Content: dummyJPEG}}
}

func TestDriverDocumentsLifecyclePostgres(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tenant := f.tenant(true)
	driver := f.driver(tenant.cpo)
	reviewer := f.staff(tenant.cpo.ID, constants.CPORoleAdmin)
	app := must(f.service.SaveOwn(ctx, driver, completeRequest(0)))(t)

	// No store configured: 503 before anything else happens.
	_, err := f.service.UploadOwnDocument(ctx, driver, DocDrivingLicence, licence(1))
	wantCode(t, err, "driver_documents_unavailable")
	root := f.withStore()

	empty := must(f.service.ListOwnDocuments(ctx, driver))(t)
	if !empty.Editable || len(empty.Documents) != 0 || strings.Join(empty.MissingDocuments, ",") != "DRIVING_LICENCE,EPIC_OR_AADHAAR" {
		t.Fatalf("empty = %+v", empty)
	}
	_, err = f.service.SubmitOwn(ctx, driver, VersionRequest{ExpectedVersion: version(1)})
	wantCode(t, err, "application_documents_incomplete")

	// Input rules.
	bad := map[string]UploadDocumentRequest{
		"full aadhaar": {ExpectedVersion: version(1), Number: "123412341234", AadhaarLast4: "1234", Front: &DocumentFileInput{Content: dummyPDF}},
		"aadhaar 12":   {ExpectedVersion: version(1), AadhaarLast4: "123412341234", Front: &DocumentFileInput{Content: dummyPDF}},
		"no front":     {ExpectedVersion: version(1), AadhaarLast4: "1234"},
		"text file":    {ExpectedVersion: version(1), AadhaarLast4: "1234", Front: &DocumentFileInput{Content: []byte("hello, plain text")}},
		"empty back":   {ExpectedVersion: version(1), AadhaarLast4: "1234", Front: &DocumentFileInput{Content: dummyPDF}, Back: &DocumentFileInput{}},
		"too large":    {ExpectedVersion: version(1), AadhaarLast4: "1234", Front: &DocumentFileInput{Content: append(append([]byte{}, dummyPDF...), make([]byte, MaxDocumentFileBytes)...)}},
		"expiry on ID": {ExpectedVersion: version(1), AadhaarLast4: "1234", ExpiryDate: "2030-01-01", Front: &DocumentFileInput{Content: dummyPDF}},
	}
	for name, request := range bad {
		if _, err := f.service.UploadOwnDocument(ctx, driver, DocAadhaar, request); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
	expired := licence(1)
	expired.ExpiryDate = time.Now().AddDate(0, 0, -2).Format(dateLayout)
	_, err = f.service.UploadOwnDocument(ctx, driver, DocDrivingLicence, expired)
	wantCode(t, err, "invalid_document")
	badNumber := licence(1)
	badNumber.Number = "12"
	_, err = f.service.UploadOwnDocument(ctx, driver, DocDrivingLicence, badNumber)
	wantCode(t, err, "invalid_document")
	_, err = f.service.UploadOwnDocument(ctx, driver, "PASSPORT", licence(1))
	wantCode(t, err, "document_not_found")
	_, err = f.service.UploadOwnDocument(ctx, driver, DocDrivingLicence, licence(7))
	wantCode(t, err, "application_version_conflict")
	if entries, _ := filepath.Glob(filepath.Join(root, "*", "*")); len(entries) != 0 {
		t.Fatalf("failed uploads left files: %v", entries)
	}

	// Upload licence and masked Aadhaar (front + back).
	afterDL := must(f.service.UploadOwnDocument(ctx, driver, DocDrivingLicence, licence(1)))(t)
	if afterDL.ApplicationVersion != 2 || len(afterDL.Documents) != 1 || *afterDL.Documents[0].DocumentNumber != "WB0620110012345" ||
		afterDL.Documents[0].Front.ContentType != "image/jpeg" || strings.Join(afterDL.MissingDocuments, ",") != "EPIC_OR_AADHAAR" {
		t.Fatalf("after DL = %+v", afterDL)
	}
	afterID := must(f.service.UploadOwnDocument(ctx, driver, DocAadhaar, UploadDocumentRequest{ExpectedVersion: version(2), AadhaarLast4: "4321",
		Front: &DocumentFileInput{Content: dummyPDF}, Back: &DocumentFileInput{Content: dummyPNG}}))(t)
	if afterID.ApplicationVersion != 3 || len(afterID.MissingDocuments) != 0 || afterID.Documents[1].DocType != DocAadhaar ||
		afterID.Documents[1].DocumentNumber != nil || *afterID.Documents[1].AadhaarLast4 != "4321" || afterID.Documents[1].Back == nil {
		t.Fatalf("after Aadhaar = %+v", afterID)
	}
	files, _ := filepath.Glob(filepath.Join(root, tenant.cpo.ID.String(), "*.enc"))
	if len(files) != 3 {
		t.Fatalf("stored files = %v", files)
	}
	for _, path := range files {
		sealed, _ := os.ReadFile(path)
		if bytes.Contains(sealed, []byte("PDF")) || bytes.Contains(sealed, []byte("JFIF")) || bytes.Contains(sealed, []byte("PNG")) {
			t.Fatalf("%s is not encrypted", path)
		}
		if info, _ := os.Stat(path); runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode %v", path, info.Mode())
		}
	}
	back := must(f.service.OwnDocumentFile(ctx, driver, DocAadhaar, SideBack))(t)
	if !bytes.Equal(back.Content, dummyPNG) || back.ContentType != "image/png" || back.FileName != "aadhaar-back.png" {
		t.Fatalf("back = %+v", back.FileName)
	}
	_, err = f.service.OwnDocumentFile(ctx, driver, DocDrivingLicence, SideBack)
	wantCode(t, err, "document_not_found")

	// Replace the licence: old file is deleted, new one stored.
	replaced := licence(3)
	replaced.Front = &DocumentFileInput{Content: dummyPDF}
	afterReplace := must(f.service.UploadOwnDocument(ctx, driver, DocDrivingLicence, replaced))(t)
	if afterReplace.ApplicationVersion != 4 || afterReplace.Documents[0].Front.ContentType != "application/pdf" {
		t.Fatalf("after replace = %+v", afterReplace)
	}
	if files, _ = filepath.Glob(filepath.Join(root, tenant.cpo.ID.String(), "*.enc")); len(files) != 3 {
		t.Fatalf("after replace files = %v", files)
	}

	submitted := must(f.service.SubmitOwn(ctx, driver, VersionRequest{ExpectedVersion: version(4)}))(t)
	if submitted.Status != StatusSubmitted {
		t.Fatalf("submitted = %+v", submitted)
	}
	_, err = f.service.UploadOwnDocument(ctx, driver, DocPAN, UploadDocumentRequest{ExpectedVersion: version(5), Number: "ABCDE1234F", Front: &DocumentFileInput{Content: dummyPDF}})
	wantCode(t, err, "application_not_editable")
	_, err = f.service.DeleteOwnDocument(ctx, driver, DocAadhaar, VersionRequest{ExpectedVersion: version(5)})
	wantCode(t, err, "application_not_editable")

	// Staff: documents are part of the detail; review only while UNDER_REVIEW.
	detail := must(f.service.GetApplication(ctx, reviewer, app.ID))(t)
	if len(detail.Documents) != 2 || len(detail.MissingDocuments) != 0 {
		t.Fatalf("detail documents = %+v", detail.Documents)
	}
	viewed := must(f.service.DocumentFile(ctx, reviewer, app.ID, DocDrivingLicence, SideFront))(t)
	if !bytes.Equal(viewed.Content, dummyPDF) {
		t.Fatal("staff file content mismatch")
	}
	_, err = f.service.VerifyDocument(ctx, reviewer, app.ID, DocDrivingLicence, DocumentReviewRequest{ExpectedVersion: version(5)})
	wantCode(t, err, "invalid_document_transition")
	must(f.service.StartReview(ctx, reviewer, app.ID, ReasonRequest{ExpectedVersion: version(5)}))(t)
	_, err = f.service.Approve(ctx, reviewer, app.ID, ReasonRequest{ExpectedVersion: version(6)})
	wantCode(t, err, "application_documents_unverified")
	verified := must(f.service.VerifyDocument(ctx, reviewer, app.ID, DocDrivingLicence, DocumentReviewRequest{ExpectedVersion: version(6)}))(t)
	if verified.ApplicationVersion != 7 || verified.Documents[0].Status != DocStatusVerified || *verified.Documents[0].ReviewedByUserID != reviewer.UserID {
		t.Fatalf("verified = %+v", verified)
	}
	_, err = f.service.VerifyDocument(ctx, reviewer, app.ID, DocDrivingLicence, DocumentReviewRequest{ExpectedVersion: version(7)})
	wantCode(t, err, "invalid_document_transition")
	_, err = f.service.RejectDocument(ctx, reviewer, app.ID, DocAadhaar, DocumentReviewRequest{ExpectedVersion: version(7)})
	wantCode(t, err, "invalid_reason")
	rejected := must(f.service.RejectDocument(ctx, reviewer, app.ID, DocAadhaar, DocumentReviewRequest{ExpectedVersion: version(7), Reason: "Aadhaar is not masked"}))(t)
	if rejected.Documents[1].Status != DocStatusRejected || strings.Join(rejected.MissingDocuments, ",") != "EPIC_OR_AADHAAR,AADHAAR_REJECTED" {
		t.Fatalf("rejected = %+v", rejected)
	}
	_, err = f.service.Approve(ctx, reviewer, app.ID, ReasonRequest{ExpectedVersion: version(8)})
	wantCode(t, err, "application_documents_unverified")
	must(f.service.RequestChanges(ctx, reviewer, app.ID, ReasonRequest{ExpectedVersion: version(8), Reason: "Please upload a masked Aadhaar or your EPIC"}))(t)

	// Driver fixes it: the rejected Aadhaar blocks resubmission until deleted or replaced.
	own := must(f.service.ListOwnDocuments(ctx, driver))(t)
	if !own.Editable || own.Documents[1].RejectionReason == nil || *own.Documents[1].RejectionReason != "Aadhaar is not masked" {
		t.Fatalf("driver view = %+v", own)
	}
	_, err = f.service.SubmitOwn(ctx, driver, VersionRequest{ExpectedVersion: version(9)})
	wantCode(t, err, "application_documents_incomplete")
	must(f.service.DeleteOwnDocument(ctx, driver, DocAadhaar, VersionRequest{ExpectedVersion: version(9)}))(t)
	must(f.service.UploadOwnDocument(ctx, driver, DocEPIC, UploadDocumentRequest{ExpectedVersion: version(10), Number: "abc 1234567", Front: &DocumentFileInput{Content: dummyJPEG}}))(t)
	if files, _ = filepath.Glob(filepath.Join(root, tenant.cpo.ID.String(), "*.enc")); len(files) != 2 {
		t.Fatalf("after delete+EPIC files = %v", files)
	}
	must(f.service.SubmitOwn(ctx, driver, VersionRequest{ExpectedVersion: version(11)}))(t)
	must(f.service.StartReview(ctx, reviewer, app.ID, ReasonRequest{ExpectedVersion: version(12)}))(t)
	// The licence verified in the first review stays verified.
	must(f.service.VerifyDocument(ctx, reviewer, app.ID, DocEPIC, DocumentReviewRequest{ExpectedVersion: version(13)}))(t)
	approved := must(f.service.Approve(ctx, reviewer, app.ID, ReasonRequest{ExpectedVersion: version(14)}))(t)
	if approved.Status != StatusApproved {
		t.Fatalf("approved = %+v", approved)
	}

	var audits []string
	f.database.Raw(`SELECT action FROM audit_logs WHERE entity = 'cow_driver_document' AND details->>'application_id' = ? ORDER BY created_at, action`, app.ID.String()).Scan(&audits)
	joined := strings.Join(audits, ",")
	for _, want := range []string{"COW_DRIVER_DOCUMENT_UPLOADED", "COW_DRIVER_DOCUMENT_VIEWED", "COW_DRIVER_DOCUMENT_VERIFIED", "COW_DRIVER_DOCUMENT_REJECTED", "COW_DRIVER_DOCUMENT_DELETED"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("audit %s missing from %s", want, joined)
		}
	}
	if strings.Contains(joined, "4321") {
		t.Fatal("audit leaked document data")
	}

	// Migration DOWN refuses while documents exist.
	down, err := os.ReadFile("../../db/migrations/000086_cow_driver_documents.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	tx := f.database.Begin()
	downErr := tx.Exec(string(down)).Error
	tx.Rollback()
	if downErr == nil || !strings.Contains(downErr.Error(), "cannot roll back migration 86") {
		t.Fatalf("migration 86 down guard = %v", downErr)
	}
}

func TestDriverDocumentsAuthorizationAndIntegrityPostgres(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	root := f.withStore()
	tenant := f.tenant(true)
	other := f.tenant(true)
	driver := f.driver(tenant.cpo)
	app := must(f.service.SaveOwn(ctx, driver, completeRequest(0)))(t)
	must(f.service.UploadOwnDocument(ctx, driver, DocDrivingLicence, licence(1)))(t)
	must(f.service.UploadOwnDocument(ctx, driver, DocEPIC, UploadDocumentRequest{ExpectedVersion: version(2), Number: "ABC1234567", Front: &DocumentFileInput{Content: dummyPDF}}))(t)
	must(f.service.SubmitOwn(ctx, driver, VersionRequest{ExpectedVersion: version(3)}))(t)
	must(f.service.StartReview(ctx, tenant.owner, app.ID, ReasonRequest{ExpectedVersion: version(4)}))(t)

	// Another CPO sees nothing.
	_, err := f.service.ListDocuments(ctx, other.owner, app.ID)
	wantCode(t, err, "application_not_found")
	_, err = f.service.DocumentFile(ctx, other.owner, app.ID, DocEPIC, SideFront)
	wantCode(t, err, "application_not_found")
	_, err = f.service.VerifyDocument(ctx, other.owner, app.ID, DocEPIC, DocumentReviewRequest{ExpectedVersion: version(5)})
	wantCode(t, err, "application_not_found")
	// Viewer reads and downloads, but cannot review; DENY on read blocks downloads.
	viewer := f.staff(tenant.cpo.ID, constants.CPORoleViewer)
	must(f.service.ListDocuments(ctx, viewer, app.ID))(t)
	must(f.service.DocumentFile(ctx, viewer, app.ID, DocEPIC, SideFront))(t)
	_, err = f.service.VerifyDocument(ctx, viewer, app.ID, DocEPIC, DocumentReviewRequest{ExpectedVersion: version(5)})
	wantCode(t, err, "forbidden")
	denied := f.staff(tenant.cpo.ID, constants.CPORoleAdmin, cpopermissions.CowDriversRead)
	_, err = f.service.DocumentFile(ctx, denied, app.ID, DocEPIC, SideFront)
	wantCode(t, err, "forbidden")
	// Other Drivers have no application, so no documents.
	_, err = f.service.OwnDocumentFile(ctx, f.driver(tenant.cpo), DocEPIC, SideFront)
	wantCode(t, err, "application_not_found")

	// A file swapped on disk fails to open (the ciphertext is bound to its file ID).
	files, _ := filepath.Glob(filepath.Join(root, tenant.cpo.ID.String(), "*.enc"))
	if len(files) != 2 {
		t.Fatalf("files = %v", files)
	}
	first, _ := os.ReadFile(files[0])
	if err := os.WriteFile(files[1], first, 0o600); err != nil {
		t.Fatal(err)
	}
	_, errA := f.service.DocumentFile(ctx, tenant.owner, app.ID, DocEPIC, SideFront)
	_, errB := f.service.DocumentFile(ctx, tenant.owner, app.ID, DocDrivingLicence, SideFront)
	if (errA == nil) == (errB == nil) {
		t.Fatalf("swap detection: epic=%v dl=%v", errA, errB)
	}

	// Database guards: no full Aadhaar number, no VERIFIED without reviewer.
	now := time.Now().UTC()
	fileID := uuid.New()
	err = f.database.Exec(`INSERT INTO cow_driver_documents (id, cpo_id, application_id, doc_type, status, document_number, aadhaar_last4,
        encryption_key_id, front_file_id, front_content_type, front_size_bytes, front_sha256, front_storage_key, uploaded_at, created_at, updated_at)
        VALUES (?, ?, ?, 'AADHAAR', 'UPLOADED', '123412341234', '1234', 'x', ?, 'application/pdf', 1, ?, 'k', ?, ?, ?)`,
		uuid.New(), tenant.cpo.ID, app.ID, fileID, strings.Repeat("a", 64), now, now, now).Error
	if err == nil || !strings.Contains(err.Error(), "chk_cow_driver_document_number") {
		t.Fatalf("full Aadhaar insert = %v", err)
	}
	err = f.database.Exec(`UPDATE cow_driver_documents SET status = 'VERIFIED' WHERE application_id = ? AND doc_type = 'EPIC'`, app.ID).Error
	if err == nil || !strings.Contains(err.Error(), "chk_cow_driver_document_review") {
		t.Fatalf("verified without reviewer = %v", err)
	}
}

func TestDriverDocumentsHTTPPostgres(t *testing.T) {
	f := newFixture(t)
	gin.SetMode(gin.TestMode)
	f.withStore()
	tenant := f.tenant(true)
	driver := f.driver(tenant.cpo)
	must(f.service.SaveOwn(context.Background(), driver, completeRequest(0)))(t)
	box, err := security.NewSecretBox("drvdoc-test", []byte(strings.Repeat("m", 32)))
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := security.NewTokenManager("drvdoc-test", "drvdoc-test"+driverauth.AudienceSuffix, 15*time.Minute, []byte(strings.Repeat("s", 32)), []byte(strings.Repeat("e", 32)))
	if err != nil {
		t.Fatal(err)
	}
	authService, err := driverauth.NewService(f.database, config.Auth{OTPHMACKey: []byte(strings.Repeat("o", 32)), SessionTTL: time.Hour, RateLimitWindow: time.Minute, RateLimitMax: 100}, true, cmsmail.NewOutbox(box), tokens)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	sessionID := uuid.New()
	if err := f.database.Exec(`INSERT INTO cow_driver_auth_sessions (id, cpo_id, driver_id, token_version, created_at, last_seen_at, expires_at)
        VALUES (?, ?, ?, 1, ?, ?, ?)`, sessionID, tenant.cpo.ID, driver.DriverID, now, now, now.Add(time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	cpoID := tenant.cpo.ID
	token, _, err := tokens.Issue(now, driver.DriverID, sessionID, constants.AuthScopeDriver, &cpoID, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	group := router.Group("/api/v1/driver")
	RegisterDriverRoutes(group, authService, f.service)

	send := func(method, path, contentType string, body []byte) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, bytes.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set(driverauth.CPOAppIDHeader, tenant.cpo.AppID)
		if contentType != "" {
			request.Header.Set("Content-Type", contentType)
		}
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		return recorder
	}
	type part struct {
		name, file string
		data       []byte
	}
	form := func(parts ...part) (string, []byte) {
		var buffer bytes.Buffer
		writer := multipart.NewWriter(&buffer)
		for _, p := range parts {
			if p.file != "" {
				w, _ := writer.CreateFormFile(p.name, p.file)
				w.Write(p.data)
			} else {
				writer.WriteField(p.name, string(p.data))
			}
		}
		writer.Close()
		return writer.FormDataContentType(), buffer.Bytes()
	}
	decode := func(recorder *httptest.ResponseRecorder) map[string]any {
		var body map[string]any
		_ = json.Unmarshal(recorder.Body.Bytes(), &body)
		return body
	}
	errorCode := func(recorder *httptest.ResponseRecorder) string {
		if e, ok := decode(recorder)["error"].(map[string]any); ok {
			code, _ := e["code"].(string)
			return code
		}
		return ""
	}
	expiry := time.Now().AddDate(2, 0, 0).Format(dateLayout)

	if r := send("PUT", "/api/v1/driver/application/documents/DRIVING_LICENCE", "application/json", []byte(`{}`)); r.Code != 400 || errorCode(r) != "invalid_request" {
		t.Fatalf("json upload = %d %s", r.Code, r.Body)
	}
	ct, body := form(part{name: "expected_version", data: []byte("1")}, part{name: "colour", data: []byte("red")})
	if r := send("PUT", "/api/v1/driver/application/documents/DRIVING_LICENCE", ct, body); r.Code != 400 || errorCode(r) != "invalid_request" {
		t.Fatalf("unknown field = %d %s", r.Code, r.Body)
	}
	ct, body = form(part{name: "expected_version", data: []byte("1")}, part{name: "expected_version", data: []byte("1")})
	if r := send("PUT", "/api/v1/driver/application/documents/DRIVING_LICENCE", ct, body); r.Code != 400 || errorCode(r) != "invalid_request" {
		t.Fatalf("duplicate field = %d %s", r.Code, r.Body)
	}
	ct, body = form(part{name: "expected_version", data: []byte("1")}, part{name: "number", data: []byte("WB0620110012345")},
		part{name: "expiry_date", data: []byte(expiry)}, part{name: "front", file: "dl.jpg", data: bytes.Repeat([]byte("x"), MaxDocumentFileBytes+10)})
	if r := send("PUT", "/api/v1/driver/application/documents/DRIVING_LICENCE", ct, body); r.Code != 400 || errorCode(r) != "invalid_document" {
		t.Fatalf("large file = %d %s", r.Code, r.Body)
	}
	ct, body = form(part{name: "expected_version", data: []byte("1")}, part{name: "number", data: []byte("WB0620110012345")},
		part{name: "expiry_date", data: []byte(expiry)}, part{name: "front", file: "dl.pdf", data: dummyPDF})
	r := send("PUT", "/api/v1/driver/application/documents/DRIVING_LICENCE", ct, body)
	if r.Code != 200 || decode(r)["application_version"] != float64(2) || r.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("upload = %d %s", r.Code, r.Body)
	}
	if r := send("GET", "/api/v1/driver/application/documents", "", nil); r.Code != 200 || len(decode(r)["documents"].([]any)) != 1 {
		t.Fatalf("list = %d %s", r.Code, r.Body)
	}
	r = send("GET", "/api/v1/driver/application/documents/DRIVING_LICENCE/files/front", "", nil)
	if r.Code != 200 || !bytes.Equal(r.Body.Bytes(), dummyPDF) || r.Header().Get("Content-Type") != "application/pdf" ||
		!strings.Contains(r.Header().Get("Content-Disposition"), "driving_licence-front.pdf") || r.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("download = %d %v", r.Code, r.Header())
	}
	if r := send("GET", "/api/v1/driver/application/documents/DRIVING_LICENCE/files/side", "", nil); r.Code != 404 || errorCode(r) != "document_not_found" {
		t.Fatalf("bad side = %d %s", r.Code, r.Body)
	}
	if r := send("DELETE", "/api/v1/driver/application/documents/DRIVING_LICENCE", "application/json", []byte(`{"expected_version":2}`)); r.Code != 200 || len(decode(r)["documents"].([]any)) != 0 {
		t.Fatalf("delete = %d %s", r.Code, r.Body)
	}
	if r := send("DELETE", "/api/v1/driver/application/documents/DRIVING_LICENCE", "application/json", []byte(`{"expected_version":3}`)); r.Code != 404 || errorCode(r) != "document_not_found" {
		t.Fatalf("delete again = %d %s", r.Code, r.Body)
	}
}
