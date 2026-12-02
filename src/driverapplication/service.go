// Package driverapplication is the CoW Driver application lifecycle (Run 3A
// slice 2): a Driver fills in and submits an application, CPO staff review it
// and approve, reject or ask for changes.
//
// Two callers, two planes:
//   - Driver methods (*Own) take a driverauth.Principal and are served by the
//     Driver app routes in router.go.
//   - CPO staff methods take an auth.Principal and enforce cow.drivers.*
//     permissions plus the CPO's CoW grant themselves. Their HTTP routes are
//     owned by the CPO API team; see docs/contracts/api/cow-driver-applications.md.
//
// Every mutation runs in one transaction that takes the CPO row SHARE lock
// first (ordering it against the CoW grant change), rechecks the grant, then
// locks the application row and applies an expected_version fence.
package driverapplication

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	minApplicantAge     = 18
	maxApplicantAge     = 100
	maxReasonBytes      = 1000
	minReasonBytes      = 3
	defaultPageSize     = 25
	maxPageSize         = 100
	auditEntity         = "cow_driver_application"
	dateLayout          = "2006-01-02"
	maxNameBytes        = 255
	maxCityBytes        = 100
	accountStatusActive = "ACTIVE"
)

var (
	phonePattern   = regexp.MustCompile(`^\+?[0-9]{7,15}$`)
	pincodePattern = regexp.MustCompile(`^[1-9][0-9]{5}$`)
	indiaZone      = time.FixedZone("IST", 5*60*60+30*60)
)

func apiError(status int, code, message string) *auth.APIError {
	return &auth.APIError{Status: status, Code: code, Message: message}
}

var (
	errNotFound        = apiError(http.StatusNotFound, "application_not_found", "The driver application was not found.")
	errVersionConflict = apiError(http.StatusConflict, "application_version_conflict", "The application changed; read it again before retrying.")
	errNotEditable     = apiError(http.StatusConflict, "application_not_editable", "The application can only be edited while it is a draft or changes are requested.")
	errDriverUnavail   = apiError(http.StatusForbidden, "cow_driver_unavailable", "CoW driver access is not available for this application.")
	errForbidden       = apiError(http.StatusForbidden, "forbidden", "You do not have access to this operation.")
	errInternal        = apiError(http.StatusInternalServerError, "internal_error", "The request could not be completed.")
	errMissingVersion  = apiError(http.StatusBadRequest, "invalid_expected_version", "A nonnegative expected_version is required.")
)

func invalidTransition(status string) *auth.APIError {
	return apiError(http.StatusConflict, "invalid_application_transition",
		fmt.Sprintf("This action is not allowed while the application is %s.", status))
}

func invalidField(field, message string) *auth.APIError {
	return apiError(http.StatusBadRequest, "invalid_application", field+": "+message)
}

type Service struct {
	database  *gorm.DB
	now       func() time.Time
	documents *DocumentStore
}

func NewService(database *gorm.DB) *Service {
	return &Service{database: database, now: func() time.Time { return time.Now().UTC() }}
}

// lockCowCPO takes the CPO row SHARE lock and proves the CPO is ACTIVE with
// the CoW grant enabled. The Run 1 grant change locks the same row FOR UPDATE.
func lockCowCPO(tx *gorm.DB, cpoID uuid.UUID) (bool, error) {
	var ids []uuid.UUID
	err := tx.Raw(`SELECT c.id FROM cpos c
        JOIN cpo_module_entitlements e ON e.cpo_id = c.id AND e.module_key = 'cow' AND e.enabled
        WHERE c.id = ? AND c.status = ? FOR SHARE OF c`, cpoID, string(constants.CPOStatusActive)).Scan(&ids).Error
	if err != nil {
		return false, fmt.Errorf("lock CoW CPO: %w", err)
	}
	return len(ids) == 1, nil
}

func expectedVersion(value *int64) (int64, error) {
	if value == nil || *value < 0 {
		return 0, errMissingVersion
	}
	return *value, nil
}

func normalizeReason(value string, required bool) (*string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		if required {
			return nil, apiError(http.StatusBadRequest, "invalid_reason", "A reason of 3 to 1000 bytes is required.")
		}
		return nil, nil
	}
	if len(value) < minReasonBytes || len(value) > maxReasonBytes || !utf8.ValidString(value) {
		return nil, apiError(http.StatusBadRequest, "invalid_reason", "A reason must contain 3 to 1000 UTF-8 bytes.")
	}
	return &value, nil
}

func optionalText(value string, maxBytes int, field string) (*string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	if len(value) > maxBytes || !utf8.ValidString(value) {
		return nil, invalidField(field, fmt.Sprintf("must be at most %d UTF-8 bytes", maxBytes))
	}
	return &value, nil
}

func optionalPattern(value string, pattern *regexp.Regexp, field, message string) (*string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	if !pattern.MatchString(value) {
		return nil, invalidField(field, message)
	}
	return &value, nil
}

// applyDetails validates field formats and copies them onto the row. It does
// not require completeness; submission does.
func applyDetails(row *applicationRow, request SaveRequest, today time.Time) error {
	var err error
	if row.LegalName, err = optionalText(request.LegalName, maxNameBytes, "legal_name"); err != nil {
		return err
	}
	row.DateOfBirth = nil
	if dob := strings.TrimSpace(request.DateOfBirth); dob != "" {
		parsed, parseErr := time.Parse(dateLayout, dob)
		if parseErr != nil {
			return invalidField("date_of_birth", "must be a date in YYYY-MM-DD form")
		}
		age := ageOn(parsed, today)
		if age < minApplicantAge {
			return invalidField("date_of_birth", "the applicant must be at least 18 years old")
		}
		if age > maxApplicantAge {
			return invalidField("date_of_birth", "is not a plausible date of birth")
		}
		row.DateOfBirth = &parsed
	}
	if row.Phone, err = optionalPattern(request.Phone, phonePattern, "phone", "must be 7 to 15 digits with an optional leading +"); err != nil {
		return err
	}
	address := AddressInput{}
	if request.Address != nil {
		address = *request.Address
	}
	if row.AddressLine1, err = optionalText(address.Line1, maxNameBytes, "address.line1"); err != nil {
		return err
	}
	if row.AddressLine2, err = optionalText(address.Line2, maxNameBytes, "address.line2"); err != nil {
		return err
	}
	if row.City, err = optionalText(address.City, maxCityBytes, "address.city"); err != nil {
		return err
	}
	row.State = nil
	if state := strings.TrimSpace(address.State); state != "" {
		if !constants.IndianState(state).Valid() {
			return invalidField("address.state", "must be an Indian state or union territory name")
		}
		row.State = &state
	}
	if row.Pincode, err = optionalPattern(address.Pincode, pincodePattern, "address.pincode", "must be a 6-digit Indian PIN code"); err != nil {
		return err
	}
	contact := EmergencyContactInput{}
	if request.EmergencyContact != nil {
		contact = *request.EmergencyContact
	}
	if row.EmergencyContactName, err = optionalText(contact.Name, maxNameBytes, "emergency_contact.name"); err != nil {
		return err
	}
	if row.EmergencyContactPhone, err = optionalPattern(contact.Phone, phonePattern, "emergency_contact.phone", "must be 7 to 15 digits with an optional leading +"); err != nil {
		return err
	}
	row.DrivingExperienceYears = nil
	if request.DrivingExperienceYears != nil {
		years := *request.DrivingExperienceYears
		if years < 0 || years > 60 {
			return invalidField("driving_experience_years", "must be between 0 and 60")
		}
		row.DrivingExperienceYears = &years
	}
	return nil
}

// ageOn returns completed years on the given calendar day.
func ageOn(birth, day time.Time) int {
	years := day.Year() - birth.Year()
	if day.Month() < birth.Month() || (day.Month() == birth.Month() && day.Day() < birth.Day()) {
		years--
	}
	return years
}

func indiaToday(now time.Time) time.Time {
	local := now.In(indiaZone)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
}

// missingFields lists the applicant fields still needed before submission,
// using the request field names.
func missingFields(row applicationRow) []string {
	missing := []string{}
	if row.LegalName == nil {
		missing = append(missing, "legal_name")
	}
	if row.DateOfBirth == nil {
		missing = append(missing, "date_of_birth")
	}
	if row.Phone == nil {
		missing = append(missing, "phone")
	}
	if row.AddressLine1 == nil {
		missing = append(missing, "address.line1")
	}
	if row.City == nil {
		missing = append(missing, "address.city")
	}
	if row.State == nil {
		missing = append(missing, "address.state")
	}
	if row.Pincode == nil {
		missing = append(missing, "address.pincode")
	}
	if row.EmergencyContactName == nil {
		missing = append(missing, "emergency_contact.name")
	}
	if row.EmergencyContactPhone == nil {
		missing = append(missing, "emergency_contact.phone")
	}
	if row.DrivingExperienceYears == nil {
		missing = append(missing, "driving_experience_years")
	}
	return missing
}

func driverActions(status string) []string {
	switch status {
	case StatusDraft, StatusActionRequired:
		return []string{ActionSave, ActionSubmit, ActionWithdraw}
	case StatusSubmitted:
		return []string{ActionWithdraw}
	case StatusRejected, StatusWithdrawn:
		return []string{ActionStartNew}
	default:
		return []string{}
	}
}

func staffActions(status string) []string {
	switch status {
	case StatusSubmitted:
		return []string{ActionStartReview}
	case StatusUnderReview:
		return []string{ActionRequestChanges, ActionApprove, ActionReject}
	default:
		return []string{}
	}
}

func viewOf(row applicationRow) ApplicationView {
	var dob *string
	if row.DateOfBirth != nil {
		value := row.DateOfBirth.Format(dateLayout)
		dob = &value
	}
	return ApplicationView{
		ID: row.ID, AttemptNo: row.AttemptNo, Status: row.Status, Version: row.Version,
		LegalName: row.LegalName, DateOfBirth: dob, Phone: row.Phone,
		Address:                AddressView{Line1: row.AddressLine1, Line2: row.AddressLine2, City: row.City, State: row.State, Pincode: row.Pincode},
		EmergencyContact:       EmergencyContactView{Name: row.EmergencyContactName, Phone: row.EmergencyContactPhone},
		DrivingExperienceYears: row.DrivingExperienceYears,
		MissingFields:          missingFields(row),
		SubmittedAt:            row.SubmittedAt, ReviewStartedAt: row.ReviewStartedAt, DecidedAt: row.DecidedAt,
		DecisionReason: row.DecisionReason, WithdrawnAt: row.WithdrawnAt,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
		AllowedActions: driverActions(row.Status),
	}
}

func appendEvent(tx *gorm.DB, row applicationRow, from *string, actorType string, actorDriverID, actorUserID *uuid.UUID, reason *string, now time.Time) error {
	event := eventRow{
		ID: uuid.New(), CPOID: row.CPOID, ApplicationID: row.ID, Version: row.Version,
		FromStatus: from, ToStatus: row.Status, ActorType: actorType,
		ActorDriverID: actorDriverID, ActorUserID: actorUserID, Reason: reason, OccurredAt: now,
	}
	if err := tx.Create(&event).Error; err != nil {
		return fmt.Errorf("record driver application event: %w", err)
	}
	return nil
}

func writeAudit(tx *gorm.DB, row applicationRow, action string, userID *uuid.UUID, details models.JSONB, now time.Time) error {
	cpoID, entityID := row.CPOID, row.ID
	details["driver_id"] = row.DriverID.String()
	details["application_version"] = row.Version
	record := models.AuditLog{
		ID: uuid.New(), CPOID: &cpoID, UserID: userID, Action: action, Entity: auditEntity,
		EntityID: &entityID, Details: details, CreatedAt: now,
	}
	if err := tx.Create(&record).Error; err != nil {
		return fmt.Errorf("audit driver application: %w", err)
	}
	return nil
}

// updateRow writes the full head row with a compare-and-swap on the previous
// version, so a concurrent writer can never be silently overwritten.
func updateRow(tx *gorm.DB, row applicationRow, previousVersion int64) error {
	result := tx.Model(&applicationRow{}).Where("id = ? AND version = ?", row.ID, previousVersion).Select("*").Omit("id", "cpo_id", "driver_id", "attempt_no", "created_at").Updates(&row)
	if result.Error != nil {
		return fmt.Errorf("update driver application: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return errVersionConflict
	}
	return nil
}

func lockApplication(tx *gorm.DB, cpoID, applicationID uuid.UUID) (applicationRow, error) {
	var row applicationRow
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND cpo_id = ?", applicationID, cpoID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return applicationRow{}, errNotFound
	}
	if err != nil {
		return applicationRow{}, fmt.Errorf("lock driver application: %w", err)
	}
	return row, nil
}

func latestApplication(tx *gorm.DB, cpoID, driverID uuid.UUID, lock bool) (applicationRow, bool, error) {
	query := tx.Where("cpo_id = ? AND driver_id = ?", cpoID, driverID).Order("attempt_no DESC")
	if lock {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var rows []applicationRow
	if err := query.Limit(1).Find(&rows).Error; err != nil {
		return applicationRow{}, false, fmt.Errorf("load driver application: %w", err)
	}
	if len(rows) == 0 {
		return applicationRow{}, false, nil
	}
	return rows[0], true, nil
}

func asAPIError(err error) error {
	var apiErr *auth.APIError
	if errors.As(err, &apiErr) {
		return apiErr
	}
	return err
}

func versionCheck(row applicationRow, expected int64) error {
	if row.Version != expected {
		return errVersionConflict
	}
	if row.Version == int64(^uint64(0)>>1) {
		return apiError(http.StatusConflict, "application_version_exhausted", "The application version cannot be advanced.")
	}
	return nil
}

func ptr[T any](value T) *T { return &value }

func requireContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}
