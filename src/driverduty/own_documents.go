package driverduty

import (
	"context"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/google/uuid"
)

// Expiry marks of a document, by the Indian calendar date. A document is
// valid through its expiry date.
const (
	ExpiryNone         = "NO_EXPIRY"
	ExpiryValid        = "VALID"
	ExpiryExpiringSoon = "EXPIRING_SOON"
	ExpiryExpired      = "EXPIRED"

	// ExpiringSoonDays is how many days ahead a document counts as expiring
	// soon.
	ExpiringSoonDays = 30
)

// ExpiryMark says whether a document has expired or will within
// ExpiringSoonDays, and the days left (negative once expired). It only
// warns: an expired document never stops a Driver's duty.
func ExpiryMark(expiry *time.Time, now time.Time) (string, *int) {
	if expiry == nil {
		return ExpiryNone, nil
	}
	local := now.In(indiaZone)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	last := time.Date(expiry.Year(), expiry.Month(), expiry.Day(), 0, 0, 0, 0, time.UTC)
	days := int(last.Sub(today).Hours() / 24)
	switch {
	case days < 0:
		return ExpiryExpired, &days
	case days <= ExpiringSoonDays:
		return ExpiryExpiringSoon, &days
	default:
		return ExpiryValid, &days
	}
}

// OwnDocumentView is one of the Driver's documents as the Driver sees it. It
// leaves out who uploaded it.
type OwnDocumentView struct {
	ID             uuid.UUID               `json:"id"`
	Label          string                  `json:"label"`
	DocType        *string                 `json:"doc_type"`
	DocumentNumber *string                 `json:"document_number"`
	AadhaarLast4   *string                 `json:"aadhaar_last4"`
	ExpiryDate     *string                 `json:"expiry_date"`
	ExpiryStatus   string                  `json:"expiry_status"`
	DaysLeft       *int                    `json:"days_left"`
	Front          DriverDocumentFileView  `json:"front"`
	Back           *DriverDocumentFileView `json:"back"`
	CreatedAt      time.Time               `json:"created_at"`
}

// OwnDocumentsResponse lists the Driver's documents, newest first.
type OwnDocumentsResponse struct {
	Documents []OwnDocumentView `json:"documents"`
}

// ListOwnDocuments lists every document the office stored for the signed-in
// Driver. Suspended Drivers see theirs too.
func (service *Service) ListOwnDocuments(ctx context.Context, principal driverauth.Principal) (OwnDocumentsResponse, error) {
	if !service.validDriver(principal) {
		return OwnDocumentsResponse{}, errForbidden
	}
	rows, err := loadDocuments(service.database.WithContext(requireContext(ctx)), principal.CPOID, principal.DriverID)
	if err != nil {
		return OwnDocumentsResponse{}, err
	}
	now := service.now()
	response := OwnDocumentsResponse{Documents: make([]OwnDocumentView, 0, len(rows))}
	for _, row := range rows {
		view := documentView(row)
		own := OwnDocumentView{
			ID: view.ID, Label: view.Label, DocType: view.DocType, DocumentNumber: view.DocumentNumber, AadhaarLast4: view.AadhaarLast4,
			ExpiryDate: view.ExpiryDate, Front: view.Front, Back: view.Back, CreatedAt: view.CreatedAt.UTC(),
		}
		own.ExpiryStatus, own.DaysLeft = ExpiryMark(row.ExpiryDate, now)
		response.Documents = append(response.Documents, own)
	}
	return response, nil
}

// OwnDocumentFile decrypts one side ("front" or "back") of the signed-in
// Driver's own document. Another Driver's document answers 404, the same as
// one that does not exist.
func (service *Service) OwnDocumentFile(ctx context.Context, principal driverauth.Principal, documentID uuid.UUID, side string) (DriverDocumentFile, error) {
	if !service.validDriver(principal) {
		return DriverDocumentFile{}, errForbidden
	}
	return service.openDocumentFile(service.database.WithContext(requireContext(ctx)), principal.CPOID, principal.DriverID, documentID, side)
}
