package driverduty

// Labelled Driver documents uploaded by CPO staff (owner decision
// 2026-12-11). A Driver on the roster can have up to MaxDriverDocuments
// documents. Each has a free-text label; doc_type is an optional preset
// (DRIVING_LICENCE, EPIC, AADHAAR, PAN) that keeps the old number rules but
// leaves the number optional. There is no verify or reject step: staff
// uploaded it. Documents are added and deleted, never edited.
//
// Files are sealed with the shared driverdocs.DocumentStore (same root and
// key as the retired application documents). Files are written before the
// row and removed again if the transaction fails; a deleted document's files
// are removed after the delete commits. A failed removal leaves an orphan
// file (logged), never a row without its file.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cow"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverdocs"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	DocPresetDrivingLicence = "DRIVING_LICENCE"
	DocPresetEPIC           = "EPIC"
	DocPresetAadhaar        = "AADHAAR"
	DocPresetPAN            = "PAN"

	SideFront = "front"
	SideBack  = "back"

	// MaxDriverDocuments is the most documents one Driver can have.
	MaxDriverDocuments = 20
	// MaxDocumentFileBytes is the largest accepted file (5 MiB).
	MaxDocumentFileBytes = 5 << 20

	maxLabelRunes           = 100
	maxFreeNumberRunes      = 50
	auditLabelledDocument   = "cow_driver_labelled_document"
	minExpiryYear           = 1950
	maxExpiryYearsFromToday = 50
)

var (
	documentPresets = map[string]*regexp.Regexp{
		DocPresetDrivingLicence: regexp.MustCompile(`^[A-Z]{2}[0-9A-Z]{8,18}$`),
		DocPresetEPIC:           regexp.MustCompile(`^[A-Z]{3}[0-9]{7}$`),
		DocPresetPAN:            regexp.MustCompile(`^[A-Z]{5}[0-9]{4}[A-Z]$`),
		DocPresetAadhaar:        nil,
	}
	aadhaarLast4Pattern = regexp.MustCompile(`^[0-9]{4}$`)
	numberSeparators    = strings.NewReplacer(" ", "", "-", "", "/", "")

	errDocumentsUnavailable = apiError(http.StatusServiceUnavailable, "driver_documents_unavailable", "Document storage is not configured on this server.")
	errDocumentNotFound     = apiError(http.StatusNotFound, "document_not_found", "The document was not found.")
	errDocumentLimit        = apiError(http.StatusConflict, "driver_document_limit", fmt.Sprintf("A driver can have at most %d documents; delete one first.", MaxDriverDocuments))
)

type labelledDocumentRow struct {
	ID               uuid.UUID  `gorm:"column:id;type:uuid;primaryKey"`
	CPOID            uuid.UUID  `gorm:"column:cpo_id;type:uuid"`
	DriverID         uuid.UUID  `gorm:"column:driver_id;type:uuid"`
	Label            string     `gorm:"column:label"`
	DocType          *string    `gorm:"column:doc_type"`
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
	UploadedByUserID uuid.UUID  `gorm:"column:uploaded_by_user_id;type:uuid"`
	CreatedAt        time.Time  `gorm:"column:created_at"`
}

func (labelledDocumentRow) TableName() string { return "cow_driver_labelled_documents" }

// DocumentFileInput is one uploaded file. The content type is sniffed from
// the bytes; whatever the client claimed is ignored.
type DocumentFileInput struct {
	Content []byte
}

// UploadDriverDocumentRequest adds one document. Label and Front are
// required. DocType is an optional preset. Number is optional: with a
// DRIVING_LICENCE, EPIC or PAN preset it must match that format (spaces,
// hyphens and slashes are dropped, letters upper-cased); with no preset it is
// free text (up to 50 characters); with AADHAAR it must be empty (send
// AadhaarLast4, the last four digits, instead). ExpiryDate is optional
// (YYYY-MM-DD).
type UploadDriverDocumentRequest struct {
	Label        string
	DocType      string
	Number       string
	AadhaarLast4 string
	ExpiryDate   string
	Front        *DocumentFileInput
	Back         *DocumentFileInput
}

type DriverDocumentFileView struct {
	ContentType string `json:"content_type"`
	SizeBytes   int    `json:"size_bytes"`
	SHA256      string `json:"sha256"`
}

// DriverDocumentView is one labelled document.
type DriverDocumentView struct {
	ID               uuid.UUID               `json:"id"`
	Label            string                  `json:"label"`
	DocType          *string                 `json:"doc_type"`
	DocumentNumber   *string                 `json:"document_number"`
	AadhaarLast4     *string                 `json:"aadhaar_last4"`
	ExpiryDate       *string                 `json:"expiry_date"`
	Front            DriverDocumentFileView  `json:"front"`
	Back             *DriverDocumentFileView `json:"back"`
	UploadedByUserID uuid.UUID               `json:"uploaded_by_user_id"`
	CreatedAt        time.Time               `json:"created_at"`
}

// DriverDocumentsResponse lists a Driver's documents, newest first.
type DriverDocumentsResponse struct {
	DriverID     uuid.UUID            `json:"driver_id"`
	Documents    []DriverDocumentView `json:"documents"`
	MaxDocuments int                  `json:"max_documents"`
}

// DriverDocumentFile is a decrypted file ready to send.
type DriverDocumentFile struct {
	ContentType string
	FileName    string
	Content     []byte
}

// SetDocumentStore enables the document features. Without a store every
// document call answers 503 driver_documents_unavailable.
func (service *Service) SetDocumentStore(store *driverdocs.DocumentStore) { service.documents = store }

func documentView(row labelledDocumentRow) DriverDocumentView {
	view := DriverDocumentView{
		ID: row.ID, Label: row.Label, DocType: row.DocType, DocumentNumber: row.DocumentNumber, AadhaarLast4: row.AadhaarLast4,
		Front:            DriverDocumentFileView{ContentType: row.FrontContentType, SizeBytes: row.FrontSizeBytes, SHA256: row.FrontSHA256},
		UploadedByUserID: row.UploadedByUserID, CreatedAt: row.CreatedAt,
	}
	if row.ExpiryDate != nil {
		value := row.ExpiryDate.Format(dateLayout)
		view.ExpiryDate = &value
	}
	if row.BackFileID != nil && row.BackContentType != nil && row.BackSizeBytes != nil && row.BackSHA256 != nil {
		view.Back = &DriverDocumentFileView{ContentType: *row.BackContentType, SizeBytes: *row.BackSizeBytes, SHA256: *row.BackSHA256}
	}
	return view
}

func invalidDocument(field, message string) *auth.APIError {
	return apiError(http.StatusBadRequest, "invalid_document", field+": "+message)
}

type documentFields struct {
	label   string
	docType *string
	number  *string
	last4   *string
	expiry  *time.Time
}

// validateDocumentFields checks everything except the files.
func validateDocumentFields(request UploadDriverDocumentRequest, now time.Time) (documentFields, error) {
	var fields documentFields
	label := strings.TrimSpace(request.Label)
	if label == "" || !utf8.ValidString(label) || utf8.RuneCountInString(label) > maxLabelRunes {
		return fields, invalidDocument("label", fmt.Sprintf("must contain 1 to %d characters", maxLabelRunes))
	}
	fields.label = label
	docType := strings.ToUpper(strings.TrimSpace(request.DocType))
	rawNumber := strings.TrimSpace(request.Number)
	rawLast4 := strings.TrimSpace(request.AadhaarLast4)
	if docType != "" {
		pattern, ok := documentPresets[docType]
		if !ok {
			return fields, invalidDocument("doc_type", "must be DRIVING_LICENCE, EPIC, AADHAAR, PAN or empty")
		}
		fields.docType = &docType
		if docType == DocPresetAadhaar {
			if rawNumber != "" {
				return fields, invalidDocument("number", "do not send the Aadhaar number; send aadhaar_last4 only")
			}
			if rawLast4 != "" {
				if !aadhaarLast4Pattern.MatchString(rawLast4) {
					return fields, invalidDocument("aadhaar_last4", "must be exactly the last 4 digits of the Aadhaar number")
				}
				fields.last4 = &rawLast4
			}
		} else if rawNumber != "" {
			normalized := numberSeparators.Replace(strings.ToUpper(rawNumber))
			if !pattern.MatchString(normalized) {
				return fields, invalidDocument("number", "is not a valid "+strings.ToLower(strings.ReplaceAll(docType, "_", " "))+" number")
			}
			fields.number = &normalized
		}
	} else if rawNumber != "" {
		if !utf8.ValidString(rawNumber) || utf8.RuneCountInString(rawNumber) > maxFreeNumberRunes {
			return fields, invalidDocument("number", fmt.Sprintf("must be at most %d characters", maxFreeNumberRunes))
		}
		fields.number = &rawNumber
	}
	if rawLast4 != "" && (fields.docType == nil || *fields.docType != DocPresetAadhaar) {
		return fields, invalidDocument("aadhaar_last4", "only the AADHAAR preset takes aadhaar_last4")
	}
	if rawExpiry := strings.TrimSpace(request.ExpiryDate); rawExpiry != "" {
		parsed, err := time.Parse(dateLayout, rawExpiry)
		if err != nil {
			return fields, invalidDocument("expiry_date", "must be a date in YYYY-MM-DD form")
		}
		if parsed.Year() < minExpiryYear || parsed.After(now.AddDate(maxExpiryYearsFromToday, 0, 0)) {
			return fields, invalidDocument("expiry_date", "is not a plausible expiry date")
		}
		fields.expiry = &parsed
	}
	return fields, nil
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

func (service *Service) removeFiles(keys []string) {
	for _, key := range keys {
		if err := service.documents.Delete(key); err != nil {
			log.Printf("driver document file cleanup failed: storage_key=%s error=%v", key, err)
		}
	}
}

func writeDocumentAudit(tx *gorm.DB, row labelledDocumentRow, action string, userID uuid.UUID, now time.Time) error {
	cpoID, entityID, actor := row.CPOID, row.ID, userID
	details := models.JSONB{"driver_id": row.DriverID.String(), "doc_type": row.DocType}
	record := models.AuditLog{
		ID: uuid.New(), CPOID: &cpoID, UserID: &actor, Action: action, Entity: auditLabelledDocument,
		EntityID: &entityID, Details: details, CreatedAt: now,
	}
	if err := tx.Create(&record).Error; err != nil {
		return fmt.Errorf("audit driver document: %w", err)
	}
	return nil
}

func rosterExists(database *gorm.DB, cpoID, driverID uuid.UUID) (bool, error) {
	var count int64
	if err := database.Model(&rosterRow{}).Where("cpo_id = ? AND driver_id = ?", cpoID, driverID).Count(&count).Error; err != nil {
		return false, fmt.Errorf("load driver roster: %w", err)
	}
	return count == 1, nil
}

func loadDocuments(database *gorm.DB, cpoID, driverID uuid.UUID) ([]labelledDocumentRow, error) {
	var rows []labelledDocumentRow
	if err := database.Where("cpo_id = ? AND driver_id = ?", cpoID, driverID).Order("created_at DESC, id DESC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load driver documents: %w", err)
	}
	return rows, nil
}

// ListDriverDocuments lists a roster Driver's documents, newest first
// (cow.drivers.read). It works without a document store: it reads rows only.
func (service *Service) ListDriverDocuments(ctx context.Context, principal auth.Principal, driverID uuid.UUID) (DriverDocumentsResponse, error) {
	ctx = requireContext(ctx)
	cpoID, err := staffAuthorize(ctx, service.database, principal, cpopermissions.CowDriversRead)
	if err != nil {
		return DriverDocumentsResponse{}, err
	}
	database := service.database.WithContext(ctx)
	found, err := rosterExists(database, cpoID, driverID)
	if err != nil {
		return DriverDocumentsResponse{}, err
	}
	if !found {
		return DriverDocumentsResponse{}, errDriverNotFound
	}
	rows, err := loadDocuments(database, cpoID, driverID)
	if err != nil {
		return DriverDocumentsResponse{}, err
	}
	response := DriverDocumentsResponse{DriverID: driverID, Documents: make([]DriverDocumentView, 0, len(rows)), MaxDocuments: MaxDriverDocuments}
	for _, row := range rows {
		response.Documents = append(response.Documents, documentView(row))
	}
	return response, nil
}

// UploadDriverDocument adds one document to a roster Driver
// (cow.drivers.manage). Suspended Drivers can have documents too.
func (service *Service) UploadDriverDocument(ctx context.Context, principal auth.Principal, driverID uuid.UUID, request UploadDriverDocumentRequest) (DriverDocumentView, error) {
	ctx = requireContext(ctx)
	cpoID, err := staffAuthorize(ctx, service.database, principal, cpopermissions.CowDriversManage)
	if err != nil {
		return DriverDocumentView{}, err
	}
	if service.documents == nil {
		return DriverDocumentView{}, errDocumentsUnavailable
	}
	if driverID == uuid.Nil {
		return DriverDocumentView{}, errDriverNotFound
	}
	now := service.now()
	fields, err := validateDocumentFields(request, now)
	if err != nil {
		return DriverDocumentView{}, err
	}
	if request.Front == nil {
		return DriverDocumentView{}, invalidDocument("front", "a front file is required")
	}
	front, err := prepareFile("front", request.Front)
	if err != nil {
		return DriverDocumentView{}, err
	}
	back, err := prepareFile("back", request.Back)
	if err != nil {
		return DriverDocumentView{}, err
	}

	written := []string{}
	frontKey, err := service.documents.Put(cpoID, front.id, front.content)
	if err != nil {
		return DriverDocumentView{}, err
	}
	written = append(written, frontKey)
	row := labelledDocumentRow{
		ID: uuid.New(), CPOID: cpoID, DriverID: driverID, Label: fields.label, DocType: fields.docType,
		DocumentNumber: fields.number, AadhaarLast4: fields.last4, ExpiryDate: fields.expiry,
		EncryptionKeyID: service.documents.KeyID(), FrontFileID: front.id, FrontContentType: front.contentType,
		FrontSizeBytes: front.size, FrontSHA256: front.digest, FrontStorageKey: frontKey,
		UploadedByUserID: principal.UserID, CreatedAt: now,
	}
	if back != nil {
		key, err := service.documents.Put(cpoID, back.id, back.content)
		if err != nil {
			service.removeFiles(written)
			return DriverDocumentView{}, err
		}
		written = append(written, key)
		row.BackFileID, row.BackContentType, row.BackSizeBytes, row.BackSHA256, row.BackStorageKey = &back.id, &back.contentType, &back.size, &back.digest, &key
	}

	err = service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		ok, err := lockCowCPO(tx, cpoID)
		if err != nil {
			return err
		}
		if !ok {
			return errForbidden
		}
		if err := cow.Authorize(ctx, tx, principal, cpopermissions.CowDriversManage); err != nil {
			return err
		}
		// The roster row lock serializes uploads for one Driver, so the
		// document limit holds under concurrency.
		if _, found, err := lockRoster(tx, cpoID, driverID); err != nil {
			return err
		} else if !found {
			return errDriverNotFound
		}
		var count int64
		if err := tx.Model(&labelledDocumentRow{}).Where("cpo_id = ? AND driver_id = ?", cpoID, driverID).Count(&count).Error; err != nil {
			return fmt.Errorf("count driver documents: %w", err)
		}
		if count >= MaxDriverDocuments {
			return errDocumentLimit
		}
		if err := tx.Create(&row).Error; err != nil {
			return fmt.Errorf("create driver document: %w", err)
		}
		return writeDocumentAudit(tx, row, "COW_DRIVER_DOCUMENT_UPLOADED", principal.UserID, now)
	})
	if err != nil {
		service.removeFiles(written)
		return DriverDocumentView{}, asAPIError(err)
	}
	return documentView(row), nil
}

// DeleteDriverDocument deletes one document (cow.drivers.manage). Its files
// are removed after the delete commits.
func (service *Service) DeleteDriverDocument(ctx context.Context, principal auth.Principal, driverID, documentID uuid.UUID) error {
	ctx = requireContext(ctx)
	cpoID, err := staffAuthorize(ctx, service.database, principal, cpopermissions.CowDriversManage)
	if err != nil {
		return err
	}
	if service.documents == nil {
		return errDocumentsUnavailable
	}
	now := service.now()
	var obsolete []string
	err = service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		ok, err := lockCowCPO(tx, cpoID)
		if err != nil {
			return err
		}
		if !ok {
			return errForbidden
		}
		if err := cow.Authorize(ctx, tx, principal, cpopermissions.CowDriversManage); err != nil {
			return err
		}
		if _, found, err := lockRoster(tx, cpoID, driverID); err != nil {
			return err
		} else if !found {
			return errDriverNotFound
		}
		var rows []labelledDocumentRow
		if err := tx.Where("id = ? AND cpo_id = ? AND driver_id = ?", documentID, cpoID, driverID).Limit(1).Find(&rows).Error; err != nil {
			return fmt.Errorf("load driver document: %w", err)
		}
		if len(rows) == 0 {
			return errDocumentNotFound
		}
		row := rows[0]
		deleted := tx.Where("id = ?", row.ID).Delete(&labelledDocumentRow{})
		if deleted.Error != nil {
			return fmt.Errorf("delete driver document: %w", deleted.Error)
		}
		if deleted.RowsAffected != 1 {
			return errDocumentNotFound
		}
		obsolete = append(obsolete, row.FrontStorageKey)
		if row.BackStorageKey != nil {
			obsolete = append(obsolete, *row.BackStorageKey)
		}
		return writeDocumentAudit(tx, row, "COW_DRIVER_DOCUMENT_DELETED", principal.UserID, now)
	})
	if err != nil {
		return asAPIError(err)
	}
	service.removeFiles(obsolete)
	return nil
}

// DriverDocumentFile decrypts one side ("front" or "back") of a document
// (cow.drivers.read).
func (service *Service) DriverDocumentFile(ctx context.Context, principal auth.Principal, driverID, documentID uuid.UUID, side string) (DriverDocumentFile, error) {
	ctx = requireContext(ctx)
	cpoID, err := staffAuthorize(ctx, service.database, principal, cpopermissions.CowDriversRead)
	if err != nil {
		return DriverDocumentFile{}, err
	}
	if service.documents == nil {
		return DriverDocumentFile{}, errDocumentsUnavailable
	}
	if side != SideFront && side != SideBack {
		return DriverDocumentFile{}, errDocumentNotFound
	}
	database := service.database.WithContext(ctx)
	found, err := rosterExists(database, cpoID, driverID)
	if err != nil {
		return DriverDocumentFile{}, err
	}
	if !found {
		return DriverDocumentFile{}, errDriverNotFound
	}
	return service.openDocumentFile(database, cpoID, driverID, documentID, side)
}

// openDocumentFile decrypts one side of one Driver's document. The caller has
// checked who is asking; the document must belong to that CPO and Driver.
func (service *Service) openDocumentFile(database *gorm.DB, cpoID, driverID, documentID uuid.UUID, side string) (DriverDocumentFile, error) {
	if service.documents == nil {
		return DriverDocumentFile{}, errDocumentsUnavailable
	}
	if side != SideFront && side != SideBack {
		return DriverDocumentFile{}, errDocumentNotFound
	}
	var rows []labelledDocumentRow
	if err := database.Where("id = ? AND cpo_id = ? AND driver_id = ?", documentID, cpoID, driverID).Limit(1).Find(&rows).Error; err != nil {
		return DriverDocumentFile{}, fmt.Errorf("load driver document: %w", err)
	}
	if len(rows) == 0 {
		return DriverDocumentFile{}, errDocumentNotFound
	}
	row := rows[0]
	key, fileID, contentType := row.FrontStorageKey, row.FrontFileID, row.FrontContentType
	if side == SideBack {
		if row.BackStorageKey == nil || row.BackFileID == nil || row.BackContentType == nil {
			return DriverDocumentFile{}, errDocumentNotFound
		}
		key, fileID, contentType = *row.BackStorageKey, *row.BackFileID, *row.BackContentType
	}
	if row.EncryptionKeyID != service.documents.KeyID() {
		return DriverDocumentFile{}, fmt.Errorf("driver document sealed with key %q, server has %q", row.EncryptionKeyID, service.documents.KeyID())
	}
	content, err := service.documents.Get(key, fileID)
	if err != nil {
		return DriverDocumentFile{}, err
	}
	return DriverDocumentFile{ContentType: contentType, FileName: "driver-document-" + side + fileExtension(contentType), Content: content}, nil
}
