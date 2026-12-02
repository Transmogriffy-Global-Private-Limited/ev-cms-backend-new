package driverapplication

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestDocumentFieldsRules(t *testing.T) {
	today := time.Date(2026, time.December, 2, 0, 0, 0, 0, time.UTC)
	number, last4, expiry, err := documentFields(DocDrivingLicence, UploadDocumentRequest{Number: " wb-06 2011/0012345 ", ExpiryDate: "2030-01-31"}, today)
	if err != nil || *number != "WB0620110012345" || last4 != nil || expiry.Format(dateLayout) != "2030-01-31" {
		t.Fatalf("licence = %v %v %v %v", number, last4, expiry, err)
	}
	if _, last4, _, err := documentFields(DocAadhaar, UploadDocumentRequest{AadhaarLast4: "0042"}, today); err != nil || *last4 != "0042" {
		t.Fatalf("aadhaar = %v %v", last4, err)
	}
	bad := map[string]struct {
		docType string
		request UploadDocumentRequest
	}{
		"aadhaar number": {DocAadhaar, UploadDocumentRequest{Number: "1234 5678 9012", AadhaarLast4: "9012"}},
		"aadhaar 5":      {DocAadhaar, UploadDocumentRequest{AadhaarLast4: "12345"}},
		"last4 on PAN":   {DocPAN, UploadDocumentRequest{Number: "ABCDE1234F", AadhaarLast4: "1234"}},
		"bad PAN":        {DocPAN, UploadDocumentRequest{Number: "ABCD1234F"}},
		"bad EPIC":       {DocEPIC, UploadDocumentRequest{Number: "AB12345678"}},
		"expiry on EPIC": {DocEPIC, UploadDocumentRequest{Number: "ABC1234567", ExpiryDate: "2030-01-01"}},
		"DL no expiry":   {DocDrivingLicence, UploadDocumentRequest{Number: "WB0620110012345"}},
		"DL expired":     {DocDrivingLicence, UploadDocumentRequest{Number: "WB0620110012345", ExpiryDate: "2026-12-01"}},
		"DL far future":  {DocDrivingLicence, UploadDocumentRequest{Number: "WB0620110012345", ExpiryDate: "2077-01-01"}},
		"DL bad date":    {DocDrivingLicence, UploadDocumentRequest{Number: "WB0620110012345", ExpiryDate: "01-01-2030"}},
	}
	for name, c := range bad {
		if _, _, _, err := documentFields(c.docType, c.request, today); err == nil {
			t.Errorf("%s: accepted", name)
		} else {
			wantCode(t, err, "invalid_document")
		}
	}
	// Expiring today is still valid.
	if _, _, _, err := documentFields(DocDrivingLicence, UploadDocumentRequest{Number: "WB0620110012345", ExpiryDate: "2026-12-02"}, today); err != nil {
		t.Fatalf("expires today = %v", err)
	}
}

func TestMissingDocumentsAndApprovable(t *testing.T) {
	today := time.Date(2026, time.December, 2, 0, 0, 0, 0, time.UTC)
	future, past := today.AddDate(1, 0, 0), today.AddDate(0, 0, -1)
	dl := documentRow{DocType: DocDrivingLicence, Status: DocStatusVerified, ExpiryDate: &future}
	epic := documentRow{DocType: DocEPIC, Status: DocStatusUploaded}
	if got := strings.Join(missingDocuments(nil, today), ","); got != "DRIVING_LICENCE,EPIC_OR_AADHAAR" {
		t.Fatalf("none = %s", got)
	}
	if got := missingDocuments([]documentRow{dl, epic}, today); len(got) != 0 {
		t.Fatalf("complete = %v", got)
	}
	if documentsApprovable([]documentRow{dl, epic}, today) {
		t.Fatal("unverified EPIC approvable")
	}
	epic.Status = DocStatusVerified
	pan := documentRow{DocType: DocPAN, Status: DocStatusUploaded}
	if documentsApprovable([]documentRow{dl, epic, pan}, today) || !documentsApprovable([]documentRow{dl, epic}, today) {
		t.Fatal("optional PAN must be verified once present")
	}
	expired := dl
	expired.ExpiryDate = &past
	aadhaar := documentRow{DocType: DocAadhaar, Status: DocStatusRejected}
	if got := strings.Join(missingDocuments([]documentRow{expired, epic, aadhaar}, today), ","); got != "DRIVING_LICENCE_EXPIRED,AADHAAR_REJECTED" {
		t.Fatalf("expired+rejected = %s", got)
	}
}

func TestPrepareFileSniffsType(t *testing.T) {
	for content, want := range map[string]string{string(dummyJPEG): "image/jpeg", string(dummyPNG): "image/png", string(dummyPDF): "application/pdf"} {
		file, err := prepareFile("front", &DocumentFileInput{Content: []byte(content)})
		if err != nil || file.contentType != want || len(file.digest) != 64 {
			t.Fatalf("%s = %+v %v", want, file, err)
		}
	}
	for _, content := range [][]byte{{}, []byte("<html>"), []byte("GIF89a......")} {
		if _, err := prepareFile("front", &DocumentFileInput{Content: content}); err == nil {
			t.Fatalf("%q accepted", content)
		}
	}
}

func TestParseVersion(t *testing.T) {
	for raw, want := range map[string]int64{"0": 0, " 12 ": 12, "9223372036854775807": 9223372036854775807} {
		if got, ok := parseVersion(raw); !ok || got != want {
			t.Fatalf("%q = %d %v", raw, got, ok)
		}
	}
	for _, raw := range []string{"", "-1", "1.0", "9223372036854775808", "abc"} {
		if _, ok := parseVersion(raw); ok {
			t.Fatalf("%q accepted", raw)
		}
	}
}

func TestDocumentStoreRoundTripAndTamper(t *testing.T) {
	root := filepath.Join(t.TempDir(), "docs")
	if _, err := NewDocumentStore(root, "v1", []byte("short")); err == nil {
		t.Fatal("short key accepted")
	}
	store, err := NewDocumentStore(root, "v1", bytes.Repeat([]byte("k"), 32))
	if err != nil {
		t.Fatal(err)
	}
	cpo, fileA, fileB := uuid.New(), uuid.New(), uuid.New()
	keyA, err := store.Put(cpo, fileA, dummyPDF)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := store.Get(keyA, fileA); err != nil || !bytes.Equal(got, dummyPDF) {
		t.Fatalf("get = %v", err)
	}
	if _, err := store.Get(keyA, fileB); err == nil {
		t.Fatal("opened with the wrong file ID")
	}
	if _, err := store.Put(cpo, fileA, dummyPDF); err == nil {
		t.Fatal("overwrote an existing file")
	}
	// Windows has no POSIX permission bits (Go reports 0777/0666 there).
	if info, _ := os.Stat(filepath.Join(root, cpo.String())); runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Fatalf("directory mode %v", info.Mode())
	}
	for _, key := range []string{"../etc/passwd", cpo.String() + "/x.enc", "/abs/" + fileA.String() + ".enc"} {
		if _, err := store.Get(key, fileA); err == nil {
			t.Fatalf("key %q accepted", key)
		}
	}
	if err := store.Delete(keyA); err != nil || store.Delete(keyA) != nil {
		t.Fatalf("delete = %v", err)
	}
	other, _ := NewDocumentStore(root, "v1", bytes.Repeat([]byte("z"), 32))
	keyB, _ := store.Put(cpo, fileB, dummyPNG)
	if _, err := other.Get(keyB, fileB); err == nil {
		t.Fatal("opened with the wrong key")
	}
}
