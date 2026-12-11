package driverduty

// CPO-managed Driver onboarding (owner decision 2026-12-11). CPO staff create
// a Driver (account + roster row in one transaction), keep the optional
// details on cow_driver_profiles, and decide active/inactive by hand: the
// create request picks the starting state, and SuspendDriver/ReinstateDriver
// change it afterwards. There is no Driver signup, application or review.
// The Driver sets a first password through the forgot-password OTP flow.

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
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cow"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	minDriverAge          = 18
	maxDriverAge          = 100
	maxProfileNameBytes   = 255
	maxProfileCityBytes   = 100
	dateLayout            = "2006-01-02"
	defaultInactiveReason = "Created inactive by CPO staff."
)

var (
	profilePhonePattern   = regexp.MustCompile(`^\+?[0-9]{7,15}$`)
	profilePincodePattern = regexp.MustCompile(`^[1-9][0-9]{5}$`)
	indiaZone             = time.FixedZone("IST", 5*60*60+30*60)

	errProfileVersionConflict = apiError(http.StatusConflict, "driver_profile_version_conflict", "The driver details changed; read them again before retrying.")
	errMissingProfileVersion  = apiError(http.StatusBadRequest, "invalid_expected_profile_version", "A nonnegative expected_profile_version is required.")
)

type profileRow struct {
	CPOID                  uuid.UUID  `gorm:"column:cpo_id;type:uuid;primaryKey"`
	DriverID               uuid.UUID  `gorm:"column:driver_id;type:uuid;primaryKey"`
	LegalName              *string    `gorm:"column:legal_name"`
	DateOfBirth            *time.Time `gorm:"column:date_of_birth;type:date"`
	AddressLine1           *string    `gorm:"column:address_line1"`
	AddressLine2           *string    `gorm:"column:address_line2"`
	City                   *string    `gorm:"column:city"`
	State                  *string    `gorm:"column:state"`
	Pincode                *string    `gorm:"column:pincode"`
	EmergencyContactName   *string    `gorm:"column:emergency_contact_name"`
	EmergencyContactPhone  *string    `gorm:"column:emergency_contact_phone"`
	DrivingExperienceYears *int       `gorm:"column:driving_experience_years"`
	Version                int64      `gorm:"column:version"`
	UpdatedByUserID        uuid.UUID  `gorm:"column:updated_by_user_id;type:uuid"`
	CreatedAt              time.Time  `gorm:"column:created_at"`
	UpdatedAt              time.Time  `gorm:"column:updated_at"`
}

func (profileRow) TableName() string { return "cow_driver_profiles" }

// ProfileAddressInput and ProfileContactInput keep the old application
// request shape so CPO portal forms can reuse it.
type ProfileAddressInput struct {
	Line1   string `json:"line1"`
	Line2   string `json:"line2"`
	City    string `json:"city"`
	State   string `json:"state"`
	Pincode string `json:"pincode"`
}

type ProfileContactInput struct {
	Name  string `json:"name"`
	Phone string `json:"phone"`
}

// ProfileInput is the optional Driver details. Every field is optional; an
// empty string or a missing object clears the field (PUT semantics).
type ProfileInput struct {
	LegalName              string               `json:"legal_name"`
	DateOfBirth            string               `json:"date_of_birth"`
	Address                *ProfileAddressInput `json:"address"`
	EmergencyContact       *ProfileContactInput `json:"emergency_contact"`
	DrivingExperienceYears *int                 `json:"driving_experience_years"`
}

// CreateDriverRequest creates a Driver. Email (the login ID) and full_name
// are required. active defaults to true; false creates the Driver SUSPENDED
// with inactive_reason (optional, 3 to 1000 bytes).
type CreateDriverRequest struct {
	Email          string        `json:"email"`
	FullName       string        `json:"full_name"`
	Phone          *string       `json:"phone"`
	Active         *bool         `json:"active"`
	InactiveReason string        `json:"inactive_reason"`
	Profile        *ProfileInput `json:"profile"`
}

// UpdateDriverDetailsRequest replaces the Driver's full name, phone and every
// optional detail (PUT semantics). expected_profile_version is the
// profile.version last read, or 0 when the Driver has no profile yet. Email
// cannot change: it is the login ID.
type UpdateDriverDetailsRequest struct {
	ExpectedProfileVersion *int64        `json:"expected_profile_version"`
	FullName               string        `json:"full_name"`
	Phone                  *string       `json:"phone"`
	Profile                *ProfileInput `json:"profile"`
}

type ProfileAddressView struct {
	Line1   *string `json:"line1"`
	Line2   *string `json:"line2"`
	City    *string `json:"city"`
	State   *string `json:"state"`
	Pincode *string `json:"pincode"`
}

type ProfileContactView struct {
	Name  *string `json:"name"`
	Phone *string `json:"phone"`
}

// ProfileView is the Driver's optional details. Version is the
// expected_profile_version for the next details update.
type ProfileView struct {
	LegalName              *string            `json:"legal_name"`
	DateOfBirth            *string            `json:"date_of_birth"`
	Address                ProfileAddressView `json:"address"`
	EmergencyContact       ProfileContactView `json:"emergency_contact"`
	DrivingExperienceYears *int               `json:"driving_experience_years"`
	Version                int64              `json:"version"`
	UpdatedByUserID        uuid.UUID          `json:"updated_by_user_id"`
	UpdatedAt              time.Time          `json:"updated_at"`
}

func profileView(row profileRow) ProfileView {
	view := ProfileView{
		LegalName: row.LegalName,
		Address: ProfileAddressView{Line1: row.AddressLine1, Line2: row.AddressLine2, City: row.City,
			State: row.State, Pincode: row.Pincode},
		EmergencyContact:       ProfileContactView{Name: row.EmergencyContactName, Phone: row.EmergencyContactPhone},
		DrivingExperienceYears: row.DrivingExperienceYears,
		Version:                row.Version, UpdatedByUserID: row.UpdatedByUserID, UpdatedAt: row.UpdatedAt,
	}
	if row.DateOfBirth != nil {
		value := row.DateOfBirth.Format(dateLayout)
		view.DateOfBirth = &value
	}
	return view
}

func loadProfile(database *gorm.DB, cpoID, driverID uuid.UUID) (*ProfileView, error) {
	var rows []profileRow
	if err := database.Where("cpo_id = ? AND driver_id = ?", cpoID, driverID).Limit(1).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load driver profile: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	view := profileView(rows[0])
	return &view, nil
}

func invalidDetail(field, message string) *auth.APIError {
	return apiError(http.StatusBadRequest, "invalid_driver_details", field+": "+message)
}

func optionalProfileText(value string, maxBytes int, field string) (*string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	if len(value) > maxBytes || !utf8.ValidString(value) {
		return nil, invalidDetail(field, fmt.Sprintf("must be at most %d UTF-8 bytes", maxBytes))
	}
	return &value, nil
}

func optionalProfilePattern(value string, pattern *regexp.Regexp, field, message string) (*string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	if !pattern.MatchString(value) {
		return nil, invalidDetail(field, message)
	}
	return &value, nil
}

func ageOn(birth, day time.Time) int {
	years := day.Year() - birth.Year()
	if day.Month() < birth.Month() || (day.Month() == birth.Month() && day.Day() < birth.Day()) {
		years--
	}
	return years
}

// applyProfile validates every detail and copies it onto row. It keeps the
// old application format rules (Indian state name, 6-digit PIN, age 18 to
// 100 on today's India date) but requires none of the fields.
func applyProfile(row *profileRow, input ProfileInput, now time.Time) error {
	var err error
	if row.LegalName, err = optionalProfileText(input.LegalName, maxProfileNameBytes, "legal_name"); err != nil {
		return err
	}
	row.DateOfBirth = nil
	if dob := strings.TrimSpace(input.DateOfBirth); dob != "" {
		parsed, parseErr := time.Parse(dateLayout, dob)
		if parseErr != nil {
			return invalidDetail("date_of_birth", "must be a date in YYYY-MM-DD form")
		}
		local := now.In(indiaZone)
		age := ageOn(parsed, time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC))
		if age < minDriverAge {
			return invalidDetail("date_of_birth", "the driver must be at least 18 years old")
		}
		if age > maxDriverAge {
			return invalidDetail("date_of_birth", "is not a plausible date of birth")
		}
		row.DateOfBirth = &parsed
	}
	address := ProfileAddressInput{}
	if input.Address != nil {
		address = *input.Address
	}
	if row.AddressLine1, err = optionalProfileText(address.Line1, maxProfileNameBytes, "address.line1"); err != nil {
		return err
	}
	if row.AddressLine2, err = optionalProfileText(address.Line2, maxProfileNameBytes, "address.line2"); err != nil {
		return err
	}
	if row.City, err = optionalProfileText(address.City, maxProfileCityBytes, "address.city"); err != nil {
		return err
	}
	row.State = nil
	if state := strings.TrimSpace(address.State); state != "" {
		if !constants.IndianState(state).Valid() {
			return invalidDetail("address.state", "must be an Indian state or union territory name")
		}
		row.State = &state
	}
	if row.Pincode, err = optionalProfilePattern(address.Pincode, profilePincodePattern, "address.pincode", "must be a 6-digit Indian PIN code"); err != nil {
		return err
	}
	contact := ProfileContactInput{}
	if input.EmergencyContact != nil {
		contact = *input.EmergencyContact
	}
	if row.EmergencyContactName, err = optionalProfileText(contact.Name, maxProfileNameBytes, "emergency_contact.name"); err != nil {
		return err
	}
	if row.EmergencyContactPhone, err = optionalProfilePattern(contact.Phone, profilePhonePattern, "emergency_contact.phone", "must be 7 to 15 digits with an optional leading +"); err != nil {
		return err
	}
	row.DrivingExperienceYears = nil
	if input.DrivingExperienceYears != nil {
		years := *input.DrivingExperienceYears
		if years < 0 || years > 60 {
			return invalidDetail("driving_experience_years", "must be between 0 and 60")
		}
		row.DrivingExperienceYears = &years
	}
	return nil
}

func profileEmpty(row profileRow) bool {
	return row.LegalName == nil && row.DateOfBirth == nil && row.AddressLine1 == nil && row.AddressLine2 == nil &&
		row.City == nil && row.State == nil && row.Pincode == nil && row.EmergencyContactName == nil &&
		row.EmergencyContactPhone == nil && row.DrivingExperienceYears == nil
}

func sameProfile(a, b profileRow) bool {
	sameText := func(x, y *string) bool { return (x == nil && y == nil) || (x != nil && y != nil && *x == *y) }
	sameDate := func(x, y *time.Time) bool {
		return (x == nil && y == nil) || (x != nil && y != nil && x.Format(dateLayout) == y.Format(dateLayout))
	}
	sameInt := func(x, y *int) bool { return (x == nil && y == nil) || (x != nil && y != nil && *x == *y) }
	return sameText(a.LegalName, b.LegalName) && sameDate(a.DateOfBirth, b.DateOfBirth) &&
		sameText(a.AddressLine1, b.AddressLine1) && sameText(a.AddressLine2, b.AddressLine2) &&
		sameText(a.City, b.City) && sameText(a.State, b.State) && sameText(a.Pincode, b.Pincode) &&
		sameText(a.EmergencyContactName, b.EmergencyContactName) && sameText(a.EmergencyContactPhone, b.EmergencyContactPhone) &&
		sameInt(a.DrivingExperienceYears, b.DrivingExperienceYears)
}

// driverAuthError turns a driverauth staff-account error into this plane's
// API error so routes render it the same way.
func driverAuthError(err error) error {
	var authErr *driverauth.APIError
	if errors.As(err, &authErr) {
		return apiError(authErr.Status, authErr.Code, authErr.Message)
	}
	return err
}

func staffActor(principal auth.Principal) *uuid.UUID {
	actor := principal.UserID
	return &actor
}

// CreateDriver creates a Driver of the caller's CPO (cow.drivers.manage):
// the account (ACTIVE, unusable password), the roster row (ACTIVE, or
// SUSPENDED when active is false) and, when any detail is given, the profile,
// all in one transaction. A duplicate email returns 409
// driver_already_registered. The response is the roster detail.
func (service *Service) CreateDriver(ctx context.Context, principal auth.Principal, request CreateDriverRequest) (StaffDriverDetail, error) {
	ctx = requireContext(ctx)
	cpoID, err := staffAuthorize(ctx, service.database, principal, cpopermissions.CowDriversManage)
	if err != nil {
		return StaffDriverDetail{}, err
	}
	account, err := driverauth.NormalizeNewAccount(driverauth.NewAccount{Email: request.Email, FullName: request.FullName, Phone: request.Phone})
	if err != nil {
		return StaffDriverDetail{}, driverAuthError(err)
	}
	active := request.Active == nil || *request.Active
	var inactiveReason *string
	if active {
		if strings.TrimSpace(request.InactiveReason) != "" {
			return StaffDriverDetail{}, apiError(http.StatusBadRequest, "invalid_reason", "inactive_reason is allowed only when active is false.")
		}
	} else {
		if inactiveReason, err = normalizeReason(request.InactiveReason, false); err != nil {
			return StaffDriverDetail{}, err
		}
		if inactiveReason == nil {
			value := defaultInactiveReason
			inactiveReason = &value
		}
	}
	now := service.now()
	profile := profileRow{CPOID: cpoID}
	if request.Profile != nil {
		if err := applyProfile(&profile, *request.Profile, now); err != nil {
			return StaffDriverDetail{}, err
		}
	}
	var result StaffDriverDetail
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
		driverID, err := driverauth.CreateAccountTx(tx, cpoID, principal.UserID, account, now)
		if err != nil {
			return driverAuthError(err)
		}
		roster := rosterRow{
			CPOID: cpoID, DriverID: driverID, Status: StatusActive, Version: 1,
			ActivatedAt: now, ActivatedByUserID: staffActor(principal), ModeSwitchAllowed: true,
			CreatedAt: now, UpdatedAt: now,
		}
		if !active {
			roster.Status, roster.SuspendedAt, roster.SuspendedByUserID, roster.SuspensionReason = StatusSuspended, &now, staffActor(principal), inactiveReason
		}
		if err := tx.Create(&roster).Error; err != nil {
			return fmt.Errorf("create driver roster: %w", err)
		}
		details := models.JSONB{"created_active": active}
		if !profileEmpty(profile) {
			profile.DriverID, profile.Version, profile.UpdatedByUserID, profile.CreatedAt, profile.UpdatedAt = driverID, 1, principal.UserID, now, now
			if err := tx.Create(&profile).Error; err != nil {
				return fmt.Errorf("create driver profile: %w", err)
			}
			details["profile_version"] = profile.Version
		}
		if err := writeAudit(tx, roster, "COW_DRIVER_CREATED", staffActor(principal), details, now); err != nil {
			return err
		}
		result, err = service.detail(tx, cpoID, driverID, now)
		return err
	})
	if err != nil {
		return StaffDriverDetail{}, asAPIError(err)
	}
	return result, nil
}

// UpdateDriverDetails replaces a roster Driver's full name, phone and
// optional details (cow.drivers.manage), fenced by expected_profile_version.
// It works for every roster Driver, including ones approved through the
// retired application flow. Sending the current values changes nothing and
// returns the detail as it is.
func (service *Service) UpdateDriverDetails(ctx context.Context, principal auth.Principal, driverID uuid.UUID, request UpdateDriverDetailsRequest) (StaffDriverDetail, error) {
	ctx = requireContext(ctx)
	cpoID, err := staffAuthorize(ctx, service.database, principal, cpopermissions.CowDriversManage)
	if err != nil {
		return StaffDriverDetail{}, err
	}
	if request.ExpectedProfileVersion == nil || *request.ExpectedProfileVersion < 0 {
		return StaffDriverDetail{}, errMissingProfileVersion
	}
	expected := *request.ExpectedProfileVersion
	contact, err := driverauth.NormalizeAccountContact(driverauth.AccountContact{FullName: request.FullName, Phone: request.Phone})
	if err != nil {
		return StaffDriverDetail{}, driverAuthError(err)
	}
	now := service.now()
	next := profileRow{CPOID: cpoID, DriverID: driverID}
	if request.Profile != nil {
		if err := applyProfile(&next, *request.Profile, now); err != nil {
			return StaffDriverDetail{}, err
		}
	}
	if driverID == uuid.Nil {
		return StaffDriverDetail{}, errDriverNotFound
	}
	var result StaffDriverDetail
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
		// Account before roster: the Driver plane locks in that order too.
		// A Driver missing from the roster rolls the account write back.
		contactChanged, ok, err := driverauth.UpdateAccountContactTx(tx, cpoID, driverID, principal.UserID, contact, now)
		if err != nil {
			return err
		}
		if !ok {
			return errDriverNotFound
		}
		roster, found, err := lockRoster(tx, cpoID, driverID)
		if err != nil {
			return err
		}
		if !found {
			return errDriverNotFound
		}
		var current []profileRow
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("cpo_id = ? AND driver_id = ?", cpoID, driverID).
			Limit(1).Find(&current).Error; err != nil {
			return fmt.Errorf("lock driver profile: %w", err)
		}
		currentVersion := int64(0)
		if len(current) == 1 {
			currentVersion = current[0].Version
		}
		if currentVersion != expected {
			return errProfileVersionConflict
		}
		profileChanged := false
		switch {
		case len(current) == 0 && !profileEmpty(next):
			next.Version, next.UpdatedByUserID, next.CreatedAt, next.UpdatedAt = 1, principal.UserID, now, now
			if err := tx.Create(&next).Error; err != nil {
				return fmt.Errorf("create driver profile: %w", err)
			}
			profileChanged = true
		case len(current) == 1 && !sameProfile(current[0], next):
			if currentVersion == int64(^uint64(0)>>1) {
				return apiError(http.StatusConflict, "driver_profile_version_exhausted", "The driver details version cannot be advanced.")
			}
			next.Version, next.UpdatedByUserID, next.CreatedAt, next.UpdatedAt = currentVersion+1, principal.UserID, current[0].CreatedAt, now
			updated := tx.Model(&profileRow{}).Where("cpo_id = ? AND driver_id = ? AND version = ?", cpoID, driverID, currentVersion).
				Select("legal_name", "date_of_birth", "address_line1", "address_line2", "city", "state", "pincode",
					"emergency_contact_name", "emergency_contact_phone", "driving_experience_years", "version",
					"updated_by_user_id", "updated_at").Updates(&next)
			if updated.Error != nil {
				return fmt.Errorf("update driver profile: %w", updated.Error)
			}
			if updated.RowsAffected != 1 {
				return errProfileVersionConflict
			}
			profileChanged = true
		}
		if contactChanged || profileChanged {
			details := models.JSONB{"contact_changed": contactChanged, "profile_changed": profileChanged}
			if profileChanged {
				details["profile_version"] = next.Version
			}
			if err := writeAudit(tx, roster, "COW_DRIVER_DETAILS_UPDATED", staffActor(principal), details, now); err != nil {
				return err
			}
		}
		result, err = service.detail(tx, cpoID, driverID, now)
		return err
	})
	if err != nil {
		return StaffDriverDetail{}, asAPIError(err)
	}
	return result, nil
}
