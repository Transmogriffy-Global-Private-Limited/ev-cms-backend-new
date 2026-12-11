package driverduty

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverdocs"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
)

var (
	testPNG = append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{1}, 64)...)
	testPDF = append([]byte("%PDF-1.4\n"), bytes.Repeat([]byte("x"), 64)...)
)

func countFiles(t *testing.T, root string) int {
	t.Helper()
	count := 0
	if err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			count++
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestCPODriverDocumentsPostgres(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tenant := f.tenant()
	admin := f.staff(tenant.cpo.ID, constants.CPORoleAdmin)
	driver := must(f.service.CreateDriver(ctx, admin, CreateDriverRequest{Email: newEmail("docs"), FullName: "Docs Driver"}))(t)
	id := driver.Driver.ID

	// No store configured: uploads refused, listing still works.
	_, err := f.service.UploadDriverDocument(ctx, admin, id, UploadDriverDocumentRequest{Label: "Licence", Front: &DocumentFileInput{Content: testPNG}})
	wantCode(t, err, "driver_documents_unavailable")
	empty := must(f.service.ListDriverDocuments(ctx, admin, id))(t)
	if len(empty.Documents) != 0 || empty.MaxDocuments != MaxDriverDocuments {
		t.Fatalf("empty list = %+v", empty)
	}

	root := t.TempDir()
	store, err := driverdocs.NewDocumentStore(root, "test-v1", bytes.Repeat([]byte("k"), 32))
	if err != nil {
		t.Fatal(err)
	}
	f.service.SetDocumentStore(store)

	// Preset with a messy number: normalized; back side stored.
	licence := must(f.service.UploadDriverDocument(ctx, admin, id, UploadDriverDocumentRequest{
		Label: " Driving licence ", DocType: "driving_licence", Number: "wb-12 2019 0001234", ExpiryDate: "2035-01-31",
		Front: &DocumentFileInput{Content: testPNG}, Back: &DocumentFileInput{Content: testPDF}}))(t)
	if licence.Label != "Driving licence" || licence.DocType == nil || *licence.DocType != DocPresetDrivingLicence ||
		licence.DocumentNumber == nil || *licence.DocumentNumber != "WB1220190001234" || licence.ExpiryDate == nil || *licence.ExpiryDate != "2035-01-31" ||
		licence.Front.ContentType != "image/png" || licence.Back == nil || licence.Back.ContentType != "application/pdf" || licence.UploadedByUserID != admin.UserID {
		t.Fatalf("licence = %+v", licence)
	}
	f.advance(time.Second) // distinct created_at for a stable newest-first order
	// Free label, no preset, free-text number, front only.
	other := must(f.service.UploadDriverDocument(ctx, admin, id, UploadDriverDocumentRequest{
		Label: "Police verification", Number: "PV/2026/77", Front: &DocumentFileInput{Content: testPDF}}))(t)
	if other.DocType != nil || other.DocumentNumber == nil || *other.DocumentNumber != "PV/2026/77" || other.Back != nil {
		t.Fatalf("free document = %+v", other)
	}
	f.advance(time.Second) // distinct created_at for a stable newest-first order
	// Aadhaar preset: last four only; number optional for presets.
	aadhaar := must(f.service.UploadDriverDocument(ctx, admin, id, UploadDriverDocumentRequest{
		Label: "Aadhaar (masked)", DocType: "AADHAAR", AadhaarLast4: "4321", Front: &DocumentFileInput{Content: testPNG}}))(t)
	if aadhaar.AadhaarLast4 == nil || *aadhaar.AadhaarLast4 != "4321" || aadhaar.DocumentNumber != nil {
		t.Fatalf("aadhaar = %+v", aadhaar)
	}
	f.advance(time.Second) // distinct created_at for a stable newest-first order
	must(f.service.UploadDriverDocument(ctx, admin, id, UploadDriverDocumentRequest{Label: "PAN", DocType: "PAN", Front: &DocumentFileInput{Content: testPNG}}))(t)

	list := must(f.service.ListDriverDocuments(ctx, admin, id))(t)
	if len(list.Documents) != 4 || list.Documents[3].ID != licence.ID {
		t.Fatalf("list = %+v", list)
	}
	if files := countFiles(t, root); files != 5 {
		t.Fatalf("files on disk = %d, want 5", files)
	}
	front := must(f.service.DriverDocumentFile(ctx, admin, id, licence.ID, SideFront))(t)
	back := must(f.service.DriverDocumentFile(ctx, admin, id, licence.ID, SideBack))(t)
	if !bytes.Equal(front.Content, testPNG) || front.ContentType != "image/png" || !bytes.Equal(back.Content, testPDF) || !strings.HasSuffix(back.FileName, ".pdf") {
		t.Fatalf("files = %q %q", front.FileName, back.FileName)
	}
	_, err = f.service.DriverDocumentFile(ctx, admin, id, other.ID, SideBack)
	wantCode(t, err, "document_not_found")
	_, err = f.service.DriverDocumentFile(ctx, admin, id, other.ID, "side")
	wantCode(t, err, "document_not_found")

	// Validation: nothing is written for a rejected upload.
	beforeFiles := countFiles(t, root)
	for _, tc := range []UploadDriverDocumentRequest{
		{Label: "", Front: &DocumentFileInput{Content: testPNG}},
		{Label: strings.Repeat("x", 101), Front: &DocumentFileInput{Content: testPNG}},
		{Label: "Bad preset", DocType: "PASSPORT", Front: &DocumentFileInput{Content: testPNG}},
		{Label: "Bad PAN", DocType: "PAN", Number: "ABC", Front: &DocumentFileInput{Content: testPNG}},
		{Label: "Full Aadhaar", DocType: "AADHAAR", Number: "123412341234", Front: &DocumentFileInput{Content: testPNG}},
		{Label: "Last4 without preset", AadhaarLast4: "1234", Front: &DocumentFileInput{Content: testPNG}},
		{Label: "Long number", Number: strings.Repeat("9", 51), Front: &DocumentFileInput{Content: testPNG}},
		{Label: "Bad expiry", ExpiryDate: "31-01-2035", Front: &DocumentFileInput{Content: testPNG}},
		{Label: "No front"},
		{Label: "Text file", Front: &DocumentFileInput{Content: []byte("plain text, not a document")}},
		{Label: "Too big", Front: &DocumentFileInput{Content: append(testPNG, make([]byte, MaxDocumentFileBytes)...)}},
	} {
		_, err := f.service.UploadDriverDocument(ctx, admin, id, tc)
		wantCode(t, err, "invalid_document")
	}
	if files := countFiles(t, root); files != beforeFiles {
		t.Fatalf("files %d -> %d after rejected uploads", beforeFiles, files)
	}

	// Tenant isolation and permissions.
	otherTenant := f.tenant()
	_, err = f.service.ListDriverDocuments(ctx, otherTenant.owner, id)
	wantCode(t, err, "driver_not_found")
	_, err = f.service.DriverDocumentFile(ctx, otherTenant.owner, id, licence.ID, SideFront)
	wantCode(t, err, "driver_not_found")
	err = f.service.DeleteDriverDocument(ctx, otherTenant.owner, id, licence.ID)
	wantCode(t, err, "driver_not_found")
	_, err = f.service.UploadDriverDocument(ctx, otherTenant.owner, id, UploadDriverDocumentRequest{Label: "X", Front: &DocumentFileInput{Content: testPNG}})
	wantCode(t, err, "driver_not_found")
	denied := f.staff(tenant.cpo.ID, constants.CPORoleAdmin, cpopermissions.CowDriversManage)
	_, err = f.service.UploadDriverDocument(ctx, denied, id, UploadDriverDocumentRequest{Label: "X", Front: &DocumentFileInput{Content: testPNG}})
	wantCode(t, err, "forbidden")
	err = f.service.DeleteDriverDocument(ctx, denied, id, licence.ID)
	wantCode(t, err, "forbidden")
	must(f.service.ListDriverDocuments(ctx, denied, id))(t) // read still allowed
	if files := countFiles(t, root); files != beforeFiles {
		t.Fatalf("files %d -> %d after refused uploads", beforeFiles, files)
	}

	// Delete removes the row and both files; a second delete is 404.
	if err := f.service.DeleteDriverDocument(ctx, admin, id, licence.ID); err != nil {
		t.Fatal(err)
	}
	err = f.service.DeleteDriverDocument(ctx, admin, id, licence.ID)
	wantCode(t, err, "document_not_found")
	if files := countFiles(t, root); files != beforeFiles-2 {
		t.Fatalf("files after delete = %d, want %d", files, beforeFiles-2)
	}
	var audits int64
	f.database.Model(&models.AuditLog{}).Where("entity = ? AND action IN ('COW_DRIVER_DOCUMENT_UPLOADED','COW_DRIVER_DOCUMENT_DELETED') AND details->>'driver_id' = ?",
		auditLabelledDocument, id.String()).Count(&audits)
	if audits != 5 {
		t.Fatalf("document audits = %d, want 5", audits)
	}

	// Limit: at most MaxDriverDocuments per Driver.
	for i := len(list.Documents) - 1; i < MaxDriverDocuments; i++ {
		must(f.service.UploadDriverDocument(ctx, admin, id, UploadDriverDocumentRequest{Label: "Extra", Front: &DocumentFileInput{Content: testPNG}}))(t)
	}
	beforeFiles = countFiles(t, root)
	_, err = f.service.UploadDriverDocument(ctx, admin, id, UploadDriverDocumentRequest{Label: "One too many", Front: &DocumentFileInput{Content: testPNG}})
	wantCode(t, err, "driver_document_limit")
	if files := countFiles(t, root); files != beforeFiles {
		t.Fatalf("files %d -> %d after limit refusal (cleanup failed)", beforeFiles, files)
	}

	// Unknown Driver and a suspended Driver.
	_, err = f.service.ListDriverDocuments(ctx, admin, uuid.New())
	wantCode(t, err, "driver_not_found")
	inactive := must(f.service.CreateDriver(ctx, admin, CreateDriverRequest{Email: newEmail("inactive-docs"), FullName: "Inactive", Active: boolPtr(false)}))(t)
	must(f.service.UploadDriverDocument(ctx, admin, inactive.Driver.ID, UploadDriverDocumentRequest{Label: "Licence", Front: &DocumentFileInput{Content: testPNG}}))(t)
}
