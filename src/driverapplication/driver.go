package driverapplication

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// driverAccountGate locks the Driver account row after the CPO row, so a
// Driver's create/submit/withdraw calls serialize with each other and with
// account suspension/closure. Lock order: CPO, account, application.
func driverAccountGate(tx *gorm.DB, principal driverauth.Principal) error {
	ok, err := lockCowCPO(tx, principal.CPOID)
	if err != nil {
		return err
	}
	if !ok {
		return errDriverUnavail
	}
	var statuses []string
	if err := tx.Raw(`SELECT status FROM cow_driver_accounts WHERE cpo_id = ? AND id = ? FOR UPDATE`,
		principal.CPOID, principal.DriverID).Scan(&statuses).Error; err != nil {
		return fmt.Errorf("lock driver account: %w", err)
	}
	if len(statuses) != 1 || statuses[0] != accountStatusActive {
		return errDriverUnavail
	}
	return nil
}

func (service *Service) validDriver(principal driverauth.Principal) bool {
	return service != nil && service.database != nil && principal.CPOID != uuid.Nil && principal.DriverID != uuid.Nil
}

// GetOwn returns the Driver's latest application (the highest attempt).
func (service *Service) GetOwn(ctx context.Context, principal driverauth.Principal) (ApplicationView, error) {
	if !service.validDriver(principal) {
		return ApplicationView{}, errForbidden
	}
	row, found, err := latestApplication(service.database.WithContext(requireContext(ctx)), principal.CPOID, principal.DriverID, false)
	if err != nil {
		return ApplicationView{}, err
	}
	if !found {
		return ApplicationView{}, errNotFound
	}
	return viewOf(row), nil
}

// SaveOwn creates a DRAFT (expected_version 0, when the Driver has no open
// application) or replaces the fields of a DRAFT / ACTION_REQUIRED application.
func (service *Service) SaveOwn(ctx context.Context, principal driverauth.Principal, request SaveRequest) (ApplicationView, error) {
	if !service.validDriver(principal) {
		return ApplicationView{}, errForbidden
	}
	expected, err := expectedVersion(request.ExpectedVersion)
	if err != nil {
		return ApplicationView{}, err
	}
	now := service.now()
	var candidate applicationRow
	if err := applyDetails(&candidate, request, indiaToday(now)); err != nil {
		return ApplicationView{}, err
	}
	var result applicationRow
	err = service.database.WithContext(requireContext(ctx)).Transaction(func(tx *gorm.DB) error {
		if err := driverAccountGate(tx, principal); err != nil {
			return err
		}
		latest, found, err := latestApplication(tx, principal.CPOID, principal.DriverID, true)
		if err != nil {
			return err
		}
		if !found || latest.Status == StatusRejected || latest.Status == StatusWithdrawn {
			if expected != 0 {
				return errVersionConflict
			}
			attempt := 1
			if found {
				attempt = latest.AttemptNo + 1
			}
			row := candidate
			row.ID, row.CPOID, row.DriverID = uuid.New(), principal.CPOID, principal.DriverID
			row.AttemptNo, row.Status, row.Version = attempt, StatusDraft, 1
			row.CreatedAt, row.UpdatedAt = now, now
			if err := tx.Create(&row).Error; err != nil {
				return fmt.Errorf("create driver application: %w", err)
			}
			driverID := principal.DriverID
			if err := appendEvent(tx, row, nil, actorDriver, &driverID, nil, nil, now); err != nil {
				return err
			}
			if err := writeAudit(tx, row, "COW_DRIVER_APPLICATION_CREATED", nil, models.JSONB{"actor_driver_id": driverID.String(), "attempt_no": attempt}, now); err != nil {
				return err
			}
			result = row
			return nil
		}
		if err := versionCheck(latest, expected); err != nil {
			return err
		}
		if latest.Status != StatusDraft && latest.Status != StatusActionRequired {
			return errNotEditable
		}
		row := latest
		copyDetails(&row, candidate)
		row.Version, row.UpdatedAt = latest.Version+1, now
		if err := updateRow(tx, row, latest.Version); err != nil {
			return err
		}
		result = row
		return nil
	})
	if err != nil {
		return ApplicationView{}, asAPIError(err)
	}
	return viewOf(result), nil
}

func copyDetails(row *applicationRow, source applicationRow) {
	row.LegalName, row.DateOfBirth, row.Phone = source.LegalName, source.DateOfBirth, source.Phone
	row.AddressLine1, row.AddressLine2, row.City, row.State, row.Pincode = source.AddressLine1, source.AddressLine2, source.City, source.State, source.Pincode
	row.EmergencyContactName, row.EmergencyContactPhone = source.EmergencyContactName, source.EmergencyContactPhone
	row.DrivingExperienceYears = source.DrivingExperienceYears
}

// SubmitOwn moves DRAFT or ACTION_REQUIRED to SUBMITTED once every required
// field is present and the applicant is still at least 18 today.
func (service *Service) SubmitOwn(ctx context.Context, principal driverauth.Principal, request VersionRequest) (ApplicationView, error) {
	return service.driverTransition(ctx, principal, request.ExpectedVersion, nil, func(tx *gorm.DB, row *applicationRow, now applicationClock) error {
		if row.Status != StatusDraft && row.Status != StatusActionRequired {
			return invalidTransition(row.Status)
		}
		if missing := missingFields(*row); len(missing) > 0 {
			return apiError(400, "application_incomplete", "Complete these fields before submitting: "+joinFields(missing)+".")
		}
		documents, err := loadDocuments(tx, row.CPOID, row.ID, true)
		if err != nil {
			return err
		}
		if missing := missingDocuments(documents, indiaToday(now.at)); len(missing) > 0 {
			return apiError(400, "application_documents_incomplete", "Upload or fix these documents before submitting: "+joinFields(missing)+".")
		}
		if ageOn(*row.DateOfBirth, indiaToday(now.at)) < minApplicantAge {
			return invalidField("date_of_birth", "the applicant must be at least 18 years old")
		}
		row.Status = StatusSubmitted
		row.SubmittedAt = ptr(now.at)
		// A resubmission starts a fresh review; history keeps the old decision.
		row.DecidedAt, row.DecidedByUserID, row.DecisionReason = nil, nil, nil
		return nil
	}, "COW_DRIVER_APPLICATION_SUBMITTED")
}

// WithdrawOwn ends a DRAFT, SUBMITTED or ACTION_REQUIRED application. Once a
// reviewer has started (UNDER_REVIEW) the Driver must wait for the decision.
func (service *Service) WithdrawOwn(ctx context.Context, principal driverauth.Principal, request ReasonRequest) (ApplicationView, error) {
	reason, err := normalizeReason(request.Reason, false)
	if err != nil {
		return ApplicationView{}, err
	}
	return service.driverTransition(ctx, principal, request.ExpectedVersion, reason, func(_ *gorm.DB, row *applicationRow, now applicationClock) error {
		switch row.Status {
		case StatusDraft, StatusSubmitted, StatusActionRequired:
		default:
			return invalidTransition(row.Status)
		}
		row.Status = StatusWithdrawn
		row.WithdrawnAt = ptr(now.at)
		return nil
	}, "COW_DRIVER_APPLICATION_WITHDRAWN")
}

type applicationClock struct{ at time.Time }

func (service *Service) driverTransition(ctx context.Context, principal driverauth.Principal, expectedValue *int64, reason *string,
	mutate func(*gorm.DB, *applicationRow, applicationClock) error, auditAction string) (ApplicationView, error) {
	if !service.validDriver(principal) {
		return ApplicationView{}, errForbidden
	}
	expected, err := expectedVersion(expectedValue)
	if err != nil {
		return ApplicationView{}, err
	}
	now := service.now()
	var result applicationRow
	err = service.database.WithContext(requireContext(ctx)).Transaction(func(tx *gorm.DB) error {
		if err := driverAccountGate(tx, principal); err != nil {
			return err
		}
		latest, found, err := latestApplication(tx, principal.CPOID, principal.DriverID, true)
		if err != nil {
			return err
		}
		if !found {
			return errNotFound
		}
		if err := versionCheck(latest, expected); err != nil {
			return err
		}
		row := latest
		if err := mutate(tx, &row, applicationClock{at: now}); err != nil {
			return err
		}
		row.Version, row.UpdatedAt = latest.Version+1, now
		if err := updateRow(tx, row, latest.Version); err != nil {
			return err
		}
		from := latest.Status
		driverID := principal.DriverID
		if err := appendEvent(tx, row, &from, actorDriver, &driverID, nil, reason, now); err != nil {
			return err
		}
		details := models.JSONB{"actor_driver_id": driverID.String(), "from_status": from, "to_status": row.Status}
		if err := writeAudit(tx, row, auditAction, nil, details, now); err != nil {
			return err
		}
		result = row
		return nil
	})
	if err != nil {
		return ApplicationView{}, asAPIError(err)
	}
	return viewOf(result), nil
}

// HistoryOwn returns the lifecycle history of the Driver's latest application
// without revealing which staff member acted.
func (service *Service) HistoryOwn(ctx context.Context, principal driverauth.Principal) (DriverHistoryResponse, error) {
	if !service.validDriver(principal) {
		return DriverHistoryResponse{}, errForbidden
	}
	database := service.database.WithContext(requireContext(ctx))
	row, found, err := latestApplication(database, principal.CPOID, principal.DriverID, false)
	if err != nil {
		return DriverHistoryResponse{}, err
	}
	if !found {
		return DriverHistoryResponse{}, errNotFound
	}
	events, err := loadEvents(database, row.CPOID, row.ID)
	if err != nil {
		return DriverHistoryResponse{}, err
	}
	response := DriverHistoryResponse{ApplicationID: row.ID, Events: make([]DriverEventView, 0, len(events))}
	for _, event := range events {
		response.Events = append(response.Events, DriverEventView{
			Version: event.Version, FromStatus: event.FromStatus, ToStatus: event.ToStatus,
			ActorType: event.ActorType, Reason: event.Reason, OccurredAt: event.OccurredAt,
		})
	}
	return response, nil
}

func loadEvents(database *gorm.DB, cpoID, applicationID uuid.UUID) ([]eventRow, error) {
	var events []eventRow
	if err := database.Where("cpo_id = ? AND application_id = ?", cpoID, applicationID).Order("version ASC").Find(&events).Error; err != nil {
		return nil, fmt.Errorf("load driver application history: %w", err)
	}
	return events, nil
}

func joinFields(fields []string) string { return strings.Join(fields, ", ") }
