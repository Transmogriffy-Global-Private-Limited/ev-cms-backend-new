package driverapplication

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cow"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverduty"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ---- CPO staff side ----
//
// Every method authorizes the caller itself (cow.Authorize: ACTIVE CPO staff
// membership + the named cow.drivers.* permission + ACTIVE CPO + enabled CoW
// grant). Route middleware is welcome but never sufficient. Mutations run the
// same check again inside their transaction, after the CPO row SHARE lock.

type staffRow struct {
	App                 applicationRow `gorm:"embedded"`
	DriverEmail         string         `gorm:"column:driver_email"`
	DriverFullName      string         `gorm:"column:driver_full_name"`
	DriverAccountStatus string         `gorm:"column:driver_account_status"`
}

const staffSelect = `a.*, d.email AS driver_email, d.full_name AS driver_full_name, d.status AS driver_account_status`

func staffBase(database *gorm.DB, cpoID uuid.UUID) *gorm.DB {
	return database.Table("cow_driver_applications AS a").
		Joins("JOIN cow_driver_accounts d ON d.cpo_id = a.cpo_id AND d.id = a.driver_id").
		Where("a.cpo_id = ?", cpoID).Select(staffSelect)
}

func staffAuthorize(ctx context.Context, database *gorm.DB, principal auth.Principal, permission string) (uuid.UUID, error) {
	if database == nil {
		return uuid.Nil, errInternal
	}
	if err := cow.Authorize(ctx, database, principal, permission); err != nil {
		return uuid.Nil, err
	}
	return *principal.CPOID, nil
}

func driverSummary(row staffRow) DriverSummary {
	return DriverSummary{ID: row.App.DriverID, Email: row.DriverEmail, FullName: row.DriverFullName, AccountStatus: row.DriverAccountStatus}
}

func staffViewOf(row staffRow) StaffApplicationView {
	view := StaffApplicationView{
		ApplicationView: viewOf(row.App),
		Driver:          driverSummary(row),
		ReviewerUserID:  row.App.ReviewerUserID, DecidedByUserID: row.App.DecidedByUserID,
	}
	view.AllowedActions = staffActions(row.App.Status)
	return view
}

func validStatus(status string) bool {
	switch status {
	case StatusDraft, StatusSubmitted, StatusUnderReview, StatusActionRequired, StatusApproved,
		StatusRejected, StatusWithdrawn, StatusOnboarding, StatusActive:
		return true
	}
	return false
}

func encodeCursor(updatedAt time.Time, id uuid.UUID) string {
	raw := updatedAt.UTC().Format(time.RFC3339Nano) + "|" + id.String()
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeCursor(cursor string) (time.Time, uuid.UUID, error) {
	invalid := apiError(http.StatusBadRequest, "invalid_cursor", "The cursor is invalid.")
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return time.Time{}, uuid.Nil, invalid
	}
	parts := strings.SplitN(string(raw), "|", 2)
	if len(parts) != 2 {
		return time.Time{}, uuid.Nil, invalid
	}
	at, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return time.Time{}, uuid.Nil, invalid
	}
	id, err := uuid.Parse(parts[1])
	if err != nil {
		return time.Time{}, uuid.Nil, invalid
	}
	return at, id, nil
}

func escapeLike(value string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(value)
}

// ListApplications returns the CPO's applications, most recently updated
// first. Requires cow.drivers.read.
func (service *Service) ListApplications(ctx context.Context, principal auth.Principal, filter ListFilter) (StaffListResponse, error) {
	ctx = requireContext(ctx)
	cpoID, err := staffAuthorize(ctx, service.database, principal, cpopermissions.CowDriversRead)
	if err != nil {
		return StaffListResponse{}, err
	}
	limit := filter.Limit
	if limit == 0 {
		limit = defaultPageSize
	}
	if limit < 1 || limit > maxPageSize {
		return StaffListResponse{}, apiError(http.StatusBadRequest, "invalid_limit", "limit must be between 1 and 100.")
	}
	query := staffBase(service.database.WithContext(ctx), cpoID)
	if len(filter.Statuses) > 0 {
		for _, status := range filter.Statuses {
			if !validStatus(status) {
				return StaffListResponse{}, apiError(http.StatusBadRequest, "invalid_status", "Unknown application status "+status+".")
			}
		}
		query = query.Where("a.status IN ?", filter.Statuses)
	}
	if filter.DriverID != nil {
		query = query.Where("a.driver_id = ?", *filter.DriverID)
	}
	if text := strings.TrimSpace(filter.Query); text != "" {
		if len(text) > 200 {
			return StaffListResponse{}, apiError(http.StatusBadRequest, "invalid_query", "q must be at most 200 bytes.")
		}
		pattern := "%" + escapeLike(strings.ToLower(text)) + "%"
		query = query.Where(`(d.email LIKE ? OR lower(d.full_name) LIKE ? OR lower(coalesce(a.legal_name, '')) LIKE ?)`, pattern, pattern, pattern)
	}
	if filter.Cursor != "" {
		at, id, err := decodeCursor(filter.Cursor)
		if err != nil {
			return StaffListResponse{}, err
		}
		query = query.Where("(a.updated_at, a.id) < (?, ?)", at, id)
	}
	var rows []staffRow
	if err := query.Order("a.updated_at DESC, a.id DESC").Limit(limit + 1).Scan(&rows).Error; err != nil {
		return StaffListResponse{}, fmt.Errorf("list driver applications: %w", err)
	}
	response := StaffListResponse{Items: make([]StaffApplicationSummary, 0, len(rows))}
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[len(rows)-1].App
		response.NextCursor = ptr(encodeCursor(last.UpdatedAt, last.ID))
	}
	for _, row := range rows {
		app := row.App
		response.Items = append(response.Items, StaffApplicationSummary{
			ID: app.ID, Driver: driverSummary(row), AttemptNo: app.AttemptNo, Status: app.Status,
			Version: app.Version, LegalName: app.LegalName, SubmittedAt: app.SubmittedAt, UpdatedAt: app.UpdatedAt,
		})
	}
	return response, nil
}

func loadStaffRow(database *gorm.DB, cpoID, applicationID uuid.UUID) (staffRow, error) {
	var rows []staffRow
	if err := staffBase(database, cpoID).Where("a.id = ?", applicationID).Limit(1).Scan(&rows).Error; err != nil {
		return staffRow{}, fmt.Errorf("load driver application: %w", err)
	}
	if len(rows) == 0 {
		return staffRow{}, errNotFound
	}
	return rows[0], nil
}

func staffEvents(events []eventRow) []StaffEventView {
	views := make([]StaffEventView, 0, len(events))
	for _, event := range events {
		views = append(views, StaffEventView{
			Version: event.Version, FromStatus: event.FromStatus, ToStatus: event.ToStatus, ActorType: event.ActorType,
			ActorUserID: event.ActorUserID, ActorDriverID: event.ActorDriverID, Reason: event.Reason, OccurredAt: event.OccurredAt,
		})
	}
	return views
}

// GetApplication returns one application with its full history. An ID from
// another CPO is reported as not found. Requires cow.drivers.read.
func (service *Service) GetApplication(ctx context.Context, principal auth.Principal, applicationID uuid.UUID) (StaffApplicationDetail, error) {
	ctx = requireContext(ctx)
	cpoID, err := staffAuthorize(ctx, service.database, principal, cpopermissions.CowDriversRead)
	if err != nil {
		return StaffApplicationDetail{}, err
	}
	if applicationID == uuid.Nil {
		return StaffApplicationDetail{}, errNotFound
	}
	database := service.database.WithContext(ctx)
	row, err := loadStaffRow(database, cpoID, applicationID)
	if err != nil {
		return StaffApplicationDetail{}, err
	}
	events, err := loadEvents(database, cpoID, applicationID)
	if err != nil {
		return StaffApplicationDetail{}, err
	}
	documents, err := loadDocuments(database, cpoID, applicationID, false)
	if err != nil {
		return StaffApplicationDetail{}, err
	}
	return StaffApplicationDetail{
		Application: staffViewOf(row), History: staffEvents(events),
		Documents: staffDocumentViews(documents), MissingDocuments: missingDocuments(documents, indiaToday(service.now())),
	}, nil
}

// StartReview claims a SUBMITTED application: SUBMITTED -> UNDER_REVIEW.
// The caller becomes reviewer_user_id. reason is optional. Requires cow.drivers.review.
func (service *Service) StartReview(ctx context.Context, principal auth.Principal, applicationID uuid.UUID, request ReasonRequest) (StaffApplicationView, error) {
	return service.review(ctx, principal, applicationID, request, false, StatusSubmitted, StatusUnderReview, "COW_DRIVER_APPLICATION_REVIEW_STARTED")
}

// RequestChanges sends the application back to the Driver:
// UNDER_REVIEW -> ACTION_REQUIRED. reason is required and shown to the Driver.
func (service *Service) RequestChanges(ctx context.Context, principal auth.Principal, applicationID uuid.UUID, request ReasonRequest) (StaffApplicationView, error) {
	return service.review(ctx, principal, applicationID, request, true, StatusUnderReview, StatusActionRequired, "COW_DRIVER_APPLICATION_CHANGES_REQUESTED")
}

// Approve accepts the application: UNDER_REVIEW -> APPROVED. reason is
// optional. Approval does not make the Driver operational (Run 3C onboarding).
func (service *Service) Approve(ctx context.Context, principal auth.Principal, applicationID uuid.UUID, request ReasonRequest) (StaffApplicationView, error) {
	return service.review(ctx, principal, applicationID, request, false, StatusUnderReview, StatusApproved, "COW_DRIVER_APPLICATION_APPROVED")
}

// Reject ends the application: UNDER_REVIEW -> REJECTED. reason is required
// and shown to the Driver, who may then start a new application.
func (service *Service) Reject(ctx context.Context, principal auth.Principal, applicationID uuid.UUID, request ReasonRequest) (StaffApplicationView, error) {
	return service.review(ctx, principal, applicationID, request, true, StatusUnderReview, StatusRejected, "COW_DRIVER_APPLICATION_REJECTED")
}

func (service *Service) review(ctx context.Context, principal auth.Principal, applicationID uuid.UUID, request ReasonRequest,
	reasonRequired bool, from, to, auditAction string) (StaffApplicationView, error) {
	ctx = requireContext(ctx)
	cpoID, err := staffAuthorize(ctx, service.database, principal, cpopermissions.CowDriversReview)
	if err != nil {
		return StaffApplicationView{}, err
	}
	expected, err := expectedVersion(request.ExpectedVersion)
	if err != nil {
		return StaffApplicationView{}, err
	}
	reason, err := normalizeReason(request.Reason, reasonRequired)
	if err != nil {
		return StaffApplicationView{}, err
	}
	if applicationID == uuid.Nil {
		return StaffApplicationView{}, errNotFound
	}
	now := service.now()
	var result staffRow
	err = service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		ok, err := lockCowCPO(tx, cpoID)
		if err != nil {
			return err
		}
		if !ok {
			return errForbidden
		}
		// Recheck membership, permission and grant under the CPO lock.
		if err := cow.Authorize(ctx, tx, principal, cpopermissions.CowDriversReview); err != nil {
			return err
		}
		current, err := lockApplication(tx, cpoID, applicationID)
		if err != nil {
			return err
		}
		if err := versionCheck(current, expected); err != nil {
			return err
		}
		if current.Status != from {
			return invalidTransition(current.Status)
		}
		if to == StatusApproved {
			documents, err := loadDocuments(tx, cpoID, applicationID, true)
			if err != nil {
				return err
			}
			if !documentsApprovable(documents, indiaToday(now)) {
				return apiError(http.StatusConflict, "application_documents_unverified",
					"Every required document must be present and every uploaded document VERIFIED before approval.")
			}
		}
		actor := principal.UserID
		row := current
		row.Status, row.Version, row.UpdatedAt = to, current.Version+1, now
		switch to {
		case StatusUnderReview:
			row.ReviewStartedAt, row.ReviewerUserID = ptr(now), &actor
		default:
			row.DecidedAt, row.DecidedByUserID, row.DecisionReason = ptr(now), &actor, reason
		}
		if err := updateRow(tx, row, current.Version); err != nil {
			return err
		}
		if err := appendEvent(tx, row, &current.Status, actorCPOStaff, nil, &actor, reason, now); err != nil {
			return err
		}
		details := models.JSONB{"from_status": current.Status, "to_status": to}
		if reason != nil {
			details["reason"] = *reason
		}
		if err := writeAudit(tx, row, auditAction, &actor, details, now); err != nil {
			return err
		}
		// Slice 4: approval puts the Driver on the roster as ACTIVE.
		if to == StatusApproved {
			if err := driverduty.ActivateTx(tx, cpoID, row.DriverID, row.ID, actor, now); err != nil {
				return err
			}
		}
		loaded, err := loadStaffRow(tx, cpoID, applicationID)
		if err != nil {
			return err
		}
		result = loaded
		return nil
	})
	if err != nil {
		var apiErr *auth.APIError
		if errors.As(err, &apiErr) {
			return StaffApplicationView{}, apiErr
		}
		return StaffApplicationView{}, err
	}
	return staffViewOf(result), nil
}
