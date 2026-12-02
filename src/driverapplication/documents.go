package driverapplication

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cow"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Document types. A submitted application needs DRIVING_LICENCE plus one of
// EPIC or AADHAAR; PAN is optional.
const (
	DocDrivingLicence = "DRIVING_LICENCE"
	DocEPIC           = "EPIC"
	DocAadhaar        = "AADHAAR"
	DocPAN            = "PAN"
)

// Document statuses.
const (
	DocStatusUploaded = "UPLOADED"
	DocStatusVerified = "VERIFIED"
	DocStatusRejected = "REJECTED"
)

// File sides.
const (
	SideFront = "front"
	SideBack  = "back"
)

// Codes listed in missing_documents.
const (
	MissingDrivingLicence        = "DRIVING_LICENCE"
	MissingDrivingLicenceExpired = "DRIVING_LICENCE_EXPIRED"
	MissingIdentity              = "EPIC_OR_AADHAAR"
)

const (
	// MaxDocumentFileBytes is the largest accepted file (5 MiB).
	MaxDocumentFileBytes = 5 << 20
	documentAuditEntity  = "cow_driver_document"
	maxDLValidityYears   = 40
)

var (
	documentOrder         = []string{DocDrivingLicence, DocEPIC, DocAadhaar, DocPAN}
	drivingLicencePattern = regexp.MustCompile(`^[A-Z]{2}[0-9A-Z]{8,18}$`)
	epicPattern           = regexp.MustCompile(`^[A-Z]{3}[0-9]{7}$`)
	panPattern            = regexp.MustCompile(`^[A-Z]{5}[0-9]{4}[A-Z]$`)
	aadhaarLast4Pattern   = regexp.MustCompile(`^[0-9]{4}$`)
	numberSeparators      = strings.NewReplacer(" ", "", "-", "", "/", "")

	errDocumentsUnavailable = apiError(http.StatusServiceUnavailable, "driver_documents_unavailable", "Document storage is not configured on this server.")
	errDocumentNotFound     = apiError(http.StatusNotFound, "document_not_found", "The document was not found.")
)

func validDocType(docType string) bool {
	for _, candidate := range documentOrder {
		if candidate == docType {
			return true
		}
	}
	return false
}

func invalidDocument(field, message string) *auth.APIError {
	return apiError(http.StatusBadRequest, "invalid_document", field+": "+message)
}

type documentRow struct {
	ID               uuid.UUID  `gorm:"column:id;type:uuid;primaryKey"`
	CPOID            uuid.UUID  `gorm:"column:cpo_id;type:uuid"`
	ApplicationID    uuid.UUID  `gorm:"column:application_id;type:uuid"`
	DocType          string     `gorm:"column:doc_type"`
	Status           string     `gorm:"column:status"`
	DocumentNumber   *string    `gorm:"column:document_number"`
	AadhaarLast4     *string    `gorm:"column:aadhaar_last4"`
	ExpiryDate       *time.Time `gorm:"column:expiry_date;type:date"`
	EncryptionKeyID  string     `gorm:"column:encryption_key_id"`
	FrontFileID      uuid.UUID  `gorm:"column:front_file_id;type:uuid"`
	FrontContentType string     `gorm:"column:front_content_type"`
	FrontSizeBytes   int        `gorm:"column:front_size_bytes"`
	FrontSHA256      string     `gorm:"column:front_sha256"`
	FrontStorageKey  string     `gorm:"column:front_storage_key"`
	BackFileID       *uuid.UUID `gorm:"column:back_file_id;type:uuid"`
	BackContentType  *string    `gorm:"column:back_content_type"`
	BackSizeBytes    *int       `gorm:"column:back_size_bytes"`
	BackSHA256       *string    `gorm:"column:back_sha256"`
	BackStorageKey   *string    `gorm:"column:back_storage_key"`
	UploadedAt       time.Time  `gorm:"column:uploaded_at"`
	ReviewedAt       *time.Time `gorm:"column:reviewed_at"`
	ReviewedByUserID *uuid.UUID `gorm:"column:reviewed_by_user_id;type:uuid"`
	RejectionReason  *string    `gorm:"column:rejection_reason"`
	CreatedAt        time.Time  `gorm:"column:created_at"`
	UpdatedAt        time.Time  `gorm:"column:updated_at"`
}

func (documentRow) TableName() string { return "cow_driver_documents" }

// ---- Requests and views ----

// DocumentFileInput is one uploaded file. The content type is sniffed from
// the bytes; whatever the client claimed is ignored.
type DocumentFileInput struct {
	Content []byte
}

// UploadDocumentRequest creates or replaces one document of the Driver's
// application. Front is required; Back is optional.
type UploadDocumentRequest struct {
	ExpectedVersion *int64
	Number          string // DRIVING_LICENCE, EPIC, PAN
	AadhaarLast4    string // AADHAAR only: the last four digits, never the full number
	ExpiryDate      string // DRIVING_LICENCE only, YYYY-MM-DD
	Front           *DocumentFileInput
	Back            *DocumentFileInput
}

// DocumentReviewRequest is the body of a staff verify or reject.
type DocumentReviewRequest struct {
	ExpectedVersion *int64 `json:"expected_version"`
	Reason          string `json:"reason"`
}

type DocumentFileView struct {
	ContentType string `json:"content_type"`
	SizeBytes   int    `json:"size_bytes"`
	SHA256      string `json:"sha256"`
}

type DocumentView struct {
	DocType         string            `json:"doc_type"`
	Status          string            `json:"status"`
	DocumentNumber  *string           `json:"document_number"`
	AadhaarLast4    *string           `json:"aadhaar_last4"`
	ExpiryDate      *string           `json:"expiry_date"`
	Front           DocumentFileView  `json:"front"`
	Back            *DocumentFileView `json:"back"`
	UploadedAt      time.Time         `json:"uploaded_at"`
	ReviewedAt      *time.Time        `json:"reviewed_at"`
	RejectionReason *string           `json:"rejection_reason"`
	UpdatedAt       time.Time         `json:"updated_at"`
}

// DriverDocumentsResponse is the Driver's view of the documents on the latest
// application. ApplicationVersion is the expected_version for the next change.
type DriverDocumentsResponse struct {
	ApplicationID      uuid.UUID      `json:"application_id"`
	ApplicationStatus  string         `json:"application_status"`
	ApplicationVersion int64          `json:"application_version"`
	Editable           bool           `json:"editable"`
	Documents          []DocumentView `json:"documents"`
	MissingDocuments   []string       `json:"missing_documents"`
}

type StaffDocumentView struct {
	ID uuid.UUID `json:"id"`
	DocumentView
	ReviewedByUserID *uuid.UUID `json:"reviewed_by_user_id"`
}

// StaffDocumentsResponse is returned by the staff document actions.
type StaffDocumentsResponse struct {
	ApplicationID      uuid.UUID           `json:"application_id"`
	ApplicationStatus  string              `json:"application_status"`
	ApplicationVersion int64               `json:"application_version"`
	Documents          []StaffDocumentView `json:"documents"`
	MissingDocuments   []string            `json:"missing_documents"`
}

// DocumentFile is a decrypted file ready to send.
type DocumentFile struct {
	ContentType string
	FileName    string
	Content     []byte
}

func fileView(contentType string, size int, digest string) DocumentFileView {
	return DocumentFileView{ContentType: contentType, SizeBytes: size, SHA256: digest}
}

func documentViewOf(row documentRow) DocumentView {
	var expiry *string
	if row.ExpiryDate != nil {
		expiry = ptr(row.ExpiryDate.Format(dateLayout))
	}
	view := DocumentView{
		DocType: row.DocType, Status: row.Status, DocumentNumber: row.DocumentNumber, AadhaarLast4: row.AadhaarLast4,
		ExpiryDate: expiry, Front: fileView(row.FrontContentType, row.FrontSizeBytes, row.FrontSHA256),
		UploadedAt: row.UploadedAt, ReviewedAt: row.ReviewedAt, RejectionReason: row.RejectionReason, UpdatedAt: row.UpdatedAt,
	}
	if row.BackFileID != nil && row.BackContentType != nil && row.BackSizeBytes != nil && row.BackSHA256 != nil {
		back := fileView(*row.BackContentType, *row.BackSizeBytes, *row.BackSHA256)
		view.Back = &back
	}
	return view
}

func documentViews(rows []documentRow) []DocumentView {
	views := make([]DocumentView, 0, len(rows))
	for _, row := range rows {
		views = append(views, documentViewOf(row))
	}
	return views
}

func staffDocumentViews(rows []documentRow) []StaffDocumentView {
	views := make([]StaffDocumentView, 0, len(rows))
	for _, row := range rows {
		views = append(views, StaffDocumentView{ID: row.ID, DocumentView: documentViewOf(row), ReviewedByUserID: row.ReviewedByUserID})
	}
	return views
}

// ---- Rules ----

func documentRank(docType string) int {
	for index, candidate := range documentOrder {
		if candidate == docType {
			return index
		}
	}
	return len(documentOrder)
}

func loadDocuments(database *gorm.DB, cpoID, applicationID uuid.UUID, lock bool) ([]documentRow, error) {
	query := database.Where("cpo_id = ? AND application_id = ?", cpoID, applicationID)
	if lock {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var rows []documentRow
	if err := query.Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load driver documents: %w", err)
	}
	// Stable order: DL, EPIC, AADHAAR, PAN.
	for i := 1; i < len(rows); i++ {
		for j := i; j > 0 && documentRank(rows[j].DocType) < documentRank(rows[j-1].DocType); j-- {
			rows[j], rows[j-1] = rows[j-1], rows[j]
		}
	}
	return rows, nil
}

// missingDocuments lists what still blocks submission: an absent, expired or
// rejected licence, no usable EPIC/Aadhaar, and any rejected document (which
// the Driver must replace or delete).
func missingDocuments(rows []documentRow, today time.Time) []string {
	missing := []string{}
	byType := map[string]documentRow{}
	for _, row := range rows {
		byType[row.DocType] = row
	}
	licence, hasLicence := byType[DocDrivingLicence]
	switch {
	case !hasLicence:
		missing = append(missing, MissingDrivingLicence)
	case licence.ExpiryDate != nil && licence.ExpiryDate.Before(today):
		missing = append(missing, MissingDrivingLicenceExpired)
	}
	usableIdentity := false
	for _, docType := range []string{DocEPIC, DocAadhaar} {
		if row, ok := byType[docType]; ok && row.Status != DocStatusRejected {
			usableIdentity = true
		}
	}
	if !usableIdentity {
		missing = append(missing, MissingIdentity)
	}
	for _, docType := range documentOrder {
		if row, ok := byType[docType]; ok && row.Status == DocStatusRejected {
			missing = append(missing, docType+"_REJECTED")
		}
	}
	return missing
}

// documentsApprovable is true when nothing is missing and every present
// document (PAN included) has been verified.
func documentsApprovable(rows []documentRow, today time.Time) bool {
	if len(missingDocuments(rows, today)) > 0 {
		return false
	}
	for _, row := range rows {
		if row.Status != DocStatusVerified {
			return false
		}
	}
	return true
}

func normalizeDocumentNumber(value string) string {
	return numberSeparators.Replace(strings.ToUpper(strings.TrimSpace(value)))
}

// documentFields validates the typed fields of an upload.
func documentFields(docType string, request UploadDocumentRequest, today time.Time) (number, last4 *string, expiry *time.Time, err error) {
	rawNumber := strings.TrimSpace(request.Number)
	rawLast4 := strings.TrimSpace(request.AadhaarLast4)
	rawExpiry := strings.TrimSpace(request.ExpiryDate)
	if docType == DocAadhaar {
		if rawNumber != "" {
			return nil, nil, nil, invalidDocument("number", "do not send the Aadhaar number; send aadhaar_last4 only")
		}
		if !aadhaarLast4Pattern.MatchString(rawLast4) {
			return nil, nil, nil, invalidDocument("aadhaar_last4", "must be exactly the last 4 digits of the Aadhaar number")
		}
		if rawExpiry != "" {
			return nil, nil, nil, invalidDocument("expiry_date", "only a driving licence has an expiry date")
		}
		return nil, &rawLast4, nil, nil
	}
	if rawLast4 != "" {
		return nil, nil, nil, invalidDocument("aadhaar_last4", "only an Aadhaar document takes aadhaar_last4")
	}
	normalized := normalizeDocumentNumber(rawNumber)
	pattern := map[string]*regexp.Regexp{DocDrivingLicence: drivingLicencePattern, DocEPIC: epicPattern, DocPAN: panPattern}[docType]
	if normalized == "" || !pattern.MatchString(normalized) {
		return nil, nil, nil, invalidDocument("number", "is not a valid "+strings.ToLower(strings.ReplaceAll(docType, "_", " "))+" number")
	}
	if docType != DocDrivingLicence {
		if rawExpiry != "" {
			return nil, nil, nil, invalidDocument("expiry_date", "only a driving licence has an expiry date")
		}
		return &normalized, nil, nil, nil
	}
	parsed, parseErr := time.Parse(dateLayout, rawExpiry)
	if parseErr != nil {
		return nil, nil, nil, invalidDocument("expiry_date", "must be a date in YYYY-MM-DD format")
	}
	if parsed.Before(today) {
		return nil, nil, nil, invalidDocument("expiry_date", "the licence has expired")
	}
	if parsed.After(today.AddDate(maxDLValidityYears, 0, 0)) {
		return nil, nil, nil, invalidDocument("expiry_date", "is too far in the future")
	}
	return &normalized, nil, &parsed, nil
}

type preparedFile struct {
	id          uuid.UUID
	contentType string
	size        int
	digest      string
	content     []byte
}

func prepareFile(field string, input *DocumentFileInput) (*preparedFile, error) {
	if input == nil {
		return nil, nil
	}
	size := len(input.Content)
	if size == 0 {
		return nil, invalidDocument(field, "the file is empty")
	}
	if size > MaxDocumentFileBytes {
		return nil, invalidDocument(field, "the file is larger than 5 MiB")
	}
	contentType := http.DetectContentType(input.Content)
	switch contentType {
	case "image/jpeg", "image/png", "application/pdf":
	default:
		return nil, invalidDocument(field, "only JPEG, PNG or PDF files are accepted")
	}
	digest := sha256.Sum256(input.Content)
	return &preparedFile{id: uuid.New(), contentType: contentType, size: size, digest: hex.EncodeToString(digest[:]), content: input.Content}, nil
}

func fileExtension(contentType string) string {
	switch contentType {
	case "image/png":
		return ".png"
	case "application/pdf":
		return ".pdf"
	default:
		return ".jpg"
	}
}

func documentEditable(status string) bool {
	return status == StatusDraft || status == StatusActionRequired
}

// SetDocumentStore enables the document features. Without a store every
// document call answers 503 driver_documents_unavailable.
func (service *Service) SetDocumentStore(store *DocumentStore) { service.documents = store }

func (service *Service) removeFiles(keys []string) {
	for _, key := range keys {
		if err := service.documents.Delete(key); err != nil {
			log.Printf("driver document file cleanup failed: storage_key=%s error=%v", key, err)
		}
	}
}

func writeDocumentAudit(tx *gorm.DB, application applicationRow, document documentRow, action string, userID *uuid.UUID, details models.JSONB, now time.Time) error {
	cpoID, entityID := application.CPOID, document.ID
	details["driver_id"] = application.DriverID.String()
	details["application_id"] = application.ID.String()
	details["application_version"] = application.Version
	details["doc_type"] = document.DocType
	record := models.AuditLog{
		ID: uuid.New(), CPOID: &cpoID, UserID: userID, Action: action, Entity: documentAuditEntity,
		EntityID: &entityID, Details: details, CreatedAt: now,
	}
	if err := tx.Create(&record).Error; err != nil {
		return fmt.Errorf("audit driver document: %w", err)
	}
	return nil
}

// ---- Driver methods ----

func driverDocumentsResponse(application applicationRow, rows []documentRow, today time.Time) DriverDocumentsResponse {
	return DriverDocumentsResponse{
		ApplicationID: application.ID, ApplicationStatus: application.Status, ApplicationVersion: application.Version,
		Editable: documentEditable(application.Status), Documents: documentViews(rows),
		MissingDocuments: missingDocuments(rows, today),
	}
}

// ListOwnDocuments returns the documents on the Driver's latest application.
func (service *Service) ListOwnDocuments(ctx context.Context, principal driverauth.Principal) (DriverDocumentsResponse, error) {
	if !service.validDriver(principal) {
		return DriverDocumentsResponse{}, errForbidden
	}
	database := service.database.WithContext(requireContext(ctx))
	application, found, err := latestApplication(database, principal.CPOID, principal.DriverID, false)
	if err != nil {
		return DriverDocumentsResponse{}, err
	}
	if !found {
		return DriverDocumentsResponse{}, errNotFound
	}
	rows, err := loadDocuments(database, application.CPOID, application.ID, false)
	if err != nil {
		return DriverDocumentsResponse{}, err
	}
	return driverDocumentsResponse(application, rows, indiaToday(service.now())), nil
}

// UploadOwnDocument creates or replaces one document while the application is
// DRAFT or ACTION_REQUIRED. A replacement resets the document to UPLOADED and
// its old files are deleted after the change commits.
func (service *Service) UploadOwnDocument(ctx context.Context, principal driverauth.Principal, docType string, request UploadDocumentRequest) (DriverDocumentsResponse, error) {
	if !service.validDriver(principal) {
		return DriverDocumentsResponse{}, errForbidden
	}
	if !validDocType(docType) {
		return DriverDocumentsResponse{}, errDocumentNotFound
	}
	if service.documents == nil {
		return DriverDocumentsResponse{}, errDocumentsUnavailable
	}
	expected, err := expectedVersion(request.ExpectedVersion)
	if err != nil {
		return DriverDocumentsResponse{}, err
	}
	now := service.now()
	today := indiaToday(now)
	number, last4, expiry, err := documentFields(docType, request, today)
	if err != nil {
		return DriverDocumentsResponse{}, err
	}
	if request.Front == nil {
		return DriverDocumentsResponse{}, invalidDocument("front", "a front file is required")
	}
	front, err := prepareFile("front", request.Front)
	if err != nil {
		return DriverDocumentsResponse{}, err
	}
	back, err := prepareFile("back", request.Back)
	if err != nil {
		return DriverDocumentsResponse{}, err
	}

	written := []string{}
	frontKey, err := service.documents.Put(principal.CPOID, front.id, front.content)
	if err != nil {
		return DriverDocumentsResponse{}, err
	}
	written = append(written, frontKey)
	var backKey *string
	if back != nil {
		key, err := service.documents.Put(principal.CPOID, back.id, back.content)
		if err != nil {
			service.removeFiles(written)
			return DriverDocumentsResponse{}, err
		}
		written = append(written, key)
		backKey = &key
	}

	var result DriverDocumentsResponse
	var obsolete []string
	err = service.database.WithContext(requireContext(ctx)).Transaction(func(tx *gorm.DB) error {
		if err := driverAccountGate(tx, principal); err != nil {
			return err
		}
		application, found, err := latestApplication(tx, principal.CPOID, principal.DriverID, true)
		if err != nil {
			return err
		}
		if !found {
			return errNotFound
		}
		if err := versionCheck(application, expected); err != nil {
			return err
		}
		if !documentEditable(application.Status) {
			return errNotEditable
		}
		existing, err := loadDocuments(tx, application.CPOID, application.ID, true)
		if err != nil {
			return err
		}
		row := documentRow{
			ID: uuid.New(), CPOID: application.CPOID, ApplicationID: application.ID, DocType: docType, CreatedAt: now,
		}
		replaced := false
		for _, candidate := range existing {
			if candidate.DocType == docType {
				row, replaced = candidate, true
				obsolete = append(obsolete, candidate.FrontStorageKey)
				if candidate.BackStorageKey != nil {
					obsolete = append(obsolete, *candidate.BackStorageKey)
				}
			}
		}
		row.Status, row.DocumentNumber, row.AadhaarLast4, row.ExpiryDate = DocStatusUploaded, number, last4, expiry
		row.EncryptionKeyID = service.documents.KeyID()
		row.FrontFileID, row.FrontContentType, row.FrontSizeBytes, row.FrontSHA256, row.FrontStorageKey = front.id, front.contentType, front.size, front.digest, frontKey
		row.BackFileID, row.BackContentType, row.BackSizeBytes, row.BackSHA256, row.BackStorageKey = nil, nil, nil, nil, nil
		if back != nil {
			row.BackFileID, row.BackContentType, row.BackSizeBytes, row.BackSHA256, row.BackStorageKey = &back.id, &back.contentType, &back.size, &back.digest, backKey
		}
		row.UploadedAt, row.UpdatedAt = now, now
		row.ReviewedAt, row.ReviewedByUserID, row.RejectionReason = nil, nil, nil
		if replaced {
			if err := tx.Model(&documentRow{}).Where("id = ?", row.ID).Select("*").Omit("id", "cpo_id", "application_id", "doc_type", "created_at").Updates(&row).Error; err != nil {
				return fmt.Errorf("replace driver document: %w", err)
			}
		} else if err := tx.Create(&row).Error; err != nil {
			return fmt.Errorf("create driver document: %w", err)
		}
		next := application
		next.Version, next.UpdatedAt = application.Version+1, now
		if err := updateRow(tx, next, application.Version); err != nil {
			return err
		}
		details := models.JSONB{"actor_driver_id": principal.DriverID.String(), "replaced": replaced, "front_sha256": front.digest, "front_size_bytes": front.size}
		if back != nil {
			details["back_sha256"], details["back_size_bytes"] = back.digest, back.size
		}
		if err := writeDocumentAudit(tx, next, row, "COW_DRIVER_DOCUMENT_UPLOADED", nil, details, now); err != nil {
			return err
		}
		rows, err := loadDocuments(tx, next.CPOID, next.ID, false)
		if err != nil {
			return err
		}
		result = driverDocumentsResponse(next, rows, today)
		return nil
	})
	if err != nil {
		service.removeFiles(written)
		return DriverDocumentsResponse{}, asAPIError(err)
	}
	service.removeFiles(obsolete)
	return result, nil
}

// DeleteOwnDocument removes one document while the application is editable.
func (service *Service) DeleteOwnDocument(ctx context.Context, principal driverauth.Principal, docType string, request VersionRequest) (DriverDocumentsResponse, error) {
	if !service.validDriver(principal) {
		return DriverDocumentsResponse{}, errForbidden
	}
	if !validDocType(docType) {
		return DriverDocumentsResponse{}, errDocumentNotFound
	}
	if service.documents == nil {
		return DriverDocumentsResponse{}, errDocumentsUnavailable
	}
	expected, err := expectedVersion(request.ExpectedVersion)
	if err != nil {
		return DriverDocumentsResponse{}, err
	}
	now := service.now()
	var result DriverDocumentsResponse
	var obsolete []string
	err = service.database.WithContext(requireContext(ctx)).Transaction(func(tx *gorm.DB) error {
		if err := driverAccountGate(tx, principal); err != nil {
			return err
		}
		application, found, err := latestApplication(tx, principal.CPOID, principal.DriverID, true)
		if err != nil {
			return err
		}
		if !found {
			return errNotFound
		}
		if err := versionCheck(application, expected); err != nil {
			return err
		}
		if !documentEditable(application.Status) {
			return errNotEditable
		}
		existing, err := loadDocuments(tx, application.CPOID, application.ID, true)
		if err != nil {
			return err
		}
		var target *documentRow
		for index := range existing {
			if existing[index].DocType == docType {
				target = &existing[index]
			}
		}
		if target == nil {
			return errDocumentNotFound
		}
		if err := tx.Where("id = ?", target.ID).Delete(&documentRow{}).Error; err != nil {
			return fmt.Errorf("delete driver document: %w", err)
		}
		obsolete = append(obsolete, target.FrontStorageKey)
		if target.BackStorageKey != nil {
			obsolete = append(obsolete, *target.BackStorageKey)
		}
		next := application
		next.Version, next.UpdatedAt = application.Version+1, now
		if err := updateRow(tx, next, application.Version); err != nil {
			return err
		}
		details := models.JSONB{"actor_driver_id": principal.DriverID.String(), "front_sha256": target.FrontSHA256}
		if err := writeDocumentAudit(tx, next, *target, "COW_DRIVER_DOCUMENT_DELETED", nil, details, now); err != nil {
			return err
		}
		rows, err := loadDocuments(tx, next.CPOID, next.ID, false)
		if err != nil {
			return err
		}
		result = driverDocumentsResponse(next, rows, indiaToday(now))
		return nil
	})
	if err != nil {
		return DriverDocumentsResponse{}, asAPIError(err)
	}
	service.removeFiles(obsolete)
	return result, nil
}

func (service *Service) readFile(row documentRow, side string) (DocumentFile, error) {
	fileID, key, contentType, digest := row.FrontFileID, row.FrontStorageKey, row.FrontContentType, row.FrontSHA256
	if side == SideBack {
		if row.BackFileID == nil || row.BackStorageKey == nil || row.BackContentType == nil || row.BackSHA256 == nil {
			return DocumentFile{}, errDocumentNotFound
		}
		fileID, key, contentType, digest = *row.BackFileID, *row.BackStorageKey, *row.BackContentType, *row.BackSHA256
	} else if side != SideFront {
		return DocumentFile{}, errDocumentNotFound
	}
	if row.EncryptionKeyID != service.documents.KeyID() {
		return DocumentFile{}, fmt.Errorf("driver document sealed with key %q, server has %q", row.EncryptionKeyID, service.documents.KeyID())
	}
	content, err := service.documents.Get(key, fileID)
	if err != nil {
		return DocumentFile{}, err
	}
	sum := sha256.Sum256(content)
	if hex.EncodeToString(sum[:]) != digest {
		return DocumentFile{}, errors.New("driver document file failed its integrity check")
	}
	name := strings.ToLower(row.DocType) + "-" + side + fileExtension(contentType)
	return DocumentFile{ContentType: contentType, FileName: name, Content: content}, nil
}

// OwnDocumentFile returns one decrypted file of the Driver's latest application.
func (service *Service) OwnDocumentFile(ctx context.Context, principal driverauth.Principal, docType, side string) (DocumentFile, error) {
	if !service.validDriver(principal) {
		return DocumentFile{}, errForbidden
	}
	if !validDocType(docType) || (side != SideFront && side != SideBack) {
		return DocumentFile{}, errDocumentNotFound
	}
	if service.documents == nil {
		return DocumentFile{}, errDocumentsUnavailable
	}
	database := service.database.WithContext(requireContext(ctx))
	application, found, err := latestApplication(database, principal.CPOID, principal.DriverID, false)
	if err != nil {
		return DocumentFile{}, err
	}
	if !found {
		return DocumentFile{}, errNotFound
	}
	var rows []documentRow
	if err := database.Where("cpo_id = ? AND application_id = ? AND doc_type = ?", application.CPOID, application.ID, docType).Find(&rows).Error; err != nil {
		return DocumentFile{}, fmt.Errorf("load driver document: %w", err)
	}
	if len(rows) != 1 {
		return DocumentFile{}, errDocumentNotFound
	}
	return service.readFile(rows[0], side)
}

// ---- CPO staff methods ----

func staffDocumentsResponse(application applicationRow, rows []documentRow, today time.Time) StaffDocumentsResponse {
	return StaffDocumentsResponse{
		ApplicationID: application.ID, ApplicationStatus: application.Status, ApplicationVersion: application.Version,
		Documents: staffDocumentViews(rows), MissingDocuments: missingDocuments(rows, today),
	}
}

// ListDocuments returns the documents of one application of the caller's CPO.
// Requires cow.drivers.read.
func (service *Service) ListDocuments(ctx context.Context, principal auth.Principal, applicationID uuid.UUID) (StaffDocumentsResponse, error) {
	ctx = requireContext(ctx)
	cpoID, err := staffAuthorize(ctx, service.database, principal, cpopermissions.CowDriversRead)
	if err != nil {
		return StaffDocumentsResponse{}, err
	}
	database := service.database.WithContext(ctx)
	var applications []applicationRow
	if err := database.Where("cpo_id = ? AND id = ?", cpoID, applicationID).Find(&applications).Error; err != nil {
		return StaffDocumentsResponse{}, fmt.Errorf("load driver application: %w", err)
	}
	if len(applications) != 1 {
		return StaffDocumentsResponse{}, errNotFound
	}
	rows, err := loadDocuments(database, cpoID, applicationID, false)
	if err != nil {
		return StaffDocumentsResponse{}, err
	}
	return staffDocumentsResponse(applications[0], rows, indiaToday(service.now())), nil
}

// DocumentFile returns one decrypted file to CPO staff (cow.drivers.read) and
// records the view in the audit log.
func (service *Service) DocumentFile(ctx context.Context, principal auth.Principal, applicationID uuid.UUID, docType, side string) (DocumentFile, error) {
	ctx = requireContext(ctx)
	cpoID, err := staffAuthorize(ctx, service.database, principal, cpopermissions.CowDriversRead)
	if err != nil {
		return DocumentFile{}, err
	}
	if !validDocType(docType) || (side != SideFront && side != SideBack) {
		return DocumentFile{}, errDocumentNotFound
	}
	if service.documents == nil {
		return DocumentFile{}, errDocumentsUnavailable
	}
	database := service.database.WithContext(ctx)
	var applications []applicationRow
	if err := database.Where("cpo_id = ? AND id = ?", cpoID, applicationID).Find(&applications).Error; err != nil {
		return DocumentFile{}, fmt.Errorf("load driver application: %w", err)
	}
	if len(applications) != 1 {
		return DocumentFile{}, errNotFound
	}
	var rows []documentRow
	if err := database.Where("cpo_id = ? AND application_id = ? AND doc_type = ?", cpoID, applicationID, docType).Find(&rows).Error; err != nil {
		return DocumentFile{}, fmt.Errorf("load driver document: %w", err)
	}
	if len(rows) != 1 {
		return DocumentFile{}, errDocumentNotFound
	}
	file, err := service.readFile(rows[0], side)
	if err != nil {
		return DocumentFile{}, err
	}
	actor := principal.UserID
	if err := writeDocumentAudit(database, applications[0], rows[0], "COW_DRIVER_DOCUMENT_VIEWED", &actor, models.JSONB{"side": side}, service.now()); err != nil {
		return DocumentFile{}, err
	}
	return file, nil
}

// VerifyDocument marks one document VERIFIED while the application is
// UNDER_REVIEW. Requires cow.drivers.review. reason is optional.
func (service *Service) VerifyDocument(ctx context.Context, principal auth.Principal, applicationID uuid.UUID, docType string, request DocumentReviewRequest) (StaffDocumentsResponse, error) {
	return service.reviewDocument(ctx, principal, applicationID, docType, request, DocStatusVerified)
}

// RejectDocument marks one document REJECTED while the application is
// UNDER_REVIEW. reason is required and shown to the Driver. It does not change
// the application status: staff send it back with RequestChanges.
func (service *Service) RejectDocument(ctx context.Context, principal auth.Principal, applicationID uuid.UUID, docType string, request DocumentReviewRequest) (StaffDocumentsResponse, error) {
	return service.reviewDocument(ctx, principal, applicationID, docType, request, DocStatusRejected)
}

func (service *Service) reviewDocument(ctx context.Context, principal auth.Principal, applicationID uuid.UUID, docType string, request DocumentReviewRequest, to string) (StaffDocumentsResponse, error) {
	ctx = requireContext(ctx)
	cpoID, err := staffAuthorize(ctx, service.database, principal, cpopermissions.CowDriversReview)
	if err != nil {
		return StaffDocumentsResponse{}, err
	}
	expected, err := expectedVersion(request.ExpectedVersion)
	if err != nil {
		return StaffDocumentsResponse{}, err
	}
	reason, err := normalizeReason(request.Reason, to == DocStatusRejected)
	if err != nil {
		return StaffDocumentsResponse{}, err
	}
	if applicationID == uuid.Nil {
		return StaffDocumentsResponse{}, errNotFound
	}
	if !validDocType(docType) {
		return StaffDocumentsResponse{}, errDocumentNotFound
	}
	now := service.now()
	var result StaffDocumentsResponse
	err = service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		ok, err := lockCowCPO(tx, cpoID)
		if err != nil {
			return err
		}
		if !ok {
			return errForbidden
		}
		if err := cow.Authorize(ctx, tx, principal, cpopermissions.CowDriversReview); err != nil {
			return err
		}
		application, err := lockApplication(tx, cpoID, applicationID)
		if err != nil {
			return err
		}
		if err := versionCheck(application, expected); err != nil {
			return err
		}
		if application.Status != StatusUnderReview {
			return apiError(http.StatusConflict, "invalid_document_transition",
				fmt.Sprintf("Documents can be reviewed only while the application is UNDER_REVIEW, not %s.", application.Status))
		}
		existing, err := loadDocuments(tx, cpoID, applicationID, true)
		if err != nil {
			return err
		}
		var target *documentRow
		for index := range existing {
			if existing[index].DocType == docType {
				target = &existing[index]
			}
		}
		if target == nil {
			return errDocumentNotFound
		}
		if target.Status == to {
			return apiError(http.StatusConflict, "invalid_document_transition", "The document is already "+to+".")
		}
		actor := principal.UserID
		from := target.Status
		target.Status, target.ReviewedAt, target.ReviewedByUserID, target.UpdatedAt = to, ptr(now), &actor, now
		target.RejectionReason = nil
		if to == DocStatusRejected {
			target.RejectionReason = reason
		}
		update := tx.Model(&documentRow{}).Where("id = ? AND status = ?", target.ID, from).
			Select("status", "reviewed_at", "reviewed_by_user_id", "rejection_reason", "updated_at").Updates(target)
		if update.Error != nil {
			return fmt.Errorf("review driver document: %w", update.Error)
		}
		if update.RowsAffected != 1 {
			return errVersionConflict
		}
		next := application
		next.Version, next.UpdatedAt = application.Version+1, now
		if err := updateRow(tx, next, application.Version); err != nil {
			return err
		}
		action := "COW_DRIVER_DOCUMENT_VERIFIED"
		if to == DocStatusRejected {
			action = "COW_DRIVER_DOCUMENT_REJECTED"
		}
		details := models.JSONB{"from_status": from, "to_status": to}
		if reason != nil {
			details["reason"] = *reason
		}
		if err := writeDocumentAudit(tx, next, *target, action, &actor, details, now); err != nil {
			return err
		}
		rows, err := loadDocuments(tx, cpoID, applicationID, false)
		if err != nil {
			return err
		}
		result = staffDocumentsResponse(next, rows, indiaToday(now))
		return nil
	})
	if err != nil {
		return StaffDocumentsResponse{}, asAPIError(err)
	}
	return result, nil
}
