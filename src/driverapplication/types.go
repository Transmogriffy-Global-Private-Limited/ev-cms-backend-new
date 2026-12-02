package driverapplication

import (
	"time"

	"github.com/google/uuid"
)

// Application statuses. ONBOARDING and ACTIVE are reserved for Run 3C; no
// transition in this package produces them yet.
const (
	StatusDraft          = "DRAFT"
	StatusSubmitted      = "SUBMITTED"
	StatusUnderReview    = "UNDER_REVIEW"
	StatusActionRequired = "ACTION_REQUIRED"
	StatusApproved       = "APPROVED"
	StatusRejected       = "REJECTED"
	StatusWithdrawn      = "WITHDRAWN"
	StatusOnboarding     = "ONBOARDING"
	StatusActive         = "ACTIVE"
)

// Actions advertised in allowed_actions. Driver actions and CPO staff
// actions are disjoint so each projection only lists what its caller may do.
const (
	ActionSave           = "SAVE"
	ActionSubmit         = "SUBMIT"
	ActionWithdraw       = "WITHDRAW"
	ActionStartNew       = "START_NEW_APPLICATION"
	ActionStartReview    = "START_REVIEW"
	ActionRequestChanges = "REQUEST_CHANGES"
	ActionApprove        = "APPROVE"
	ActionReject         = "REJECT"
)

const (
	actorDriver   = "DRIVER"
	actorCPOStaff = "CPO_STAFF"
)

type applicationRow struct {
	ID                     uuid.UUID  `gorm:"column:id;type:uuid;primaryKey"`
	CPOID                  uuid.UUID  `gorm:"column:cpo_id;type:uuid"`
	DriverID               uuid.UUID  `gorm:"column:driver_id;type:uuid"`
	AttemptNo              int        `gorm:"column:attempt_no"`
	Status                 string     `gorm:"column:status"`
	Version                int64      `gorm:"column:version"`
	LegalName              *string    `gorm:"column:legal_name"`
	DateOfBirth            *time.Time `gorm:"column:date_of_birth;type:date"`
	Phone                  *string    `gorm:"column:phone"`
	AddressLine1           *string    `gorm:"column:address_line1"`
	AddressLine2           *string    `gorm:"column:address_line2"`
	City                   *string    `gorm:"column:city"`
	State                  *string    `gorm:"column:state"`
	Pincode                *string    `gorm:"column:pincode"`
	EmergencyContactName   *string    `gorm:"column:emergency_contact_name"`
	EmergencyContactPhone  *string    `gorm:"column:emergency_contact_phone"`
	DrivingExperienceYears *int       `gorm:"column:driving_experience_years"`
	SubmittedAt            *time.Time `gorm:"column:submitted_at"`
	ReviewStartedAt        *time.Time `gorm:"column:review_started_at"`
	ReviewerUserID         *uuid.UUID `gorm:"column:reviewer_user_id;type:uuid"`
	DecidedAt              *time.Time `gorm:"column:decided_at"`
	DecidedByUserID        *uuid.UUID `gorm:"column:decided_by_user_id;type:uuid"`
	DecisionReason         *string    `gorm:"column:decision_reason"`
	WithdrawnAt            *time.Time `gorm:"column:withdrawn_at"`
	CreatedAt              time.Time  `gorm:"column:created_at"`
	UpdatedAt              time.Time  `gorm:"column:updated_at"`
}

func (applicationRow) TableName() string { return "cow_driver_applications" }

type eventRow struct {
	ID            uuid.UUID  `gorm:"column:id;type:uuid;primaryKey"`
	CPOID         uuid.UUID  `gorm:"column:cpo_id;type:uuid"`
	ApplicationID uuid.UUID  `gorm:"column:application_id;type:uuid"`
	Version       int64      `gorm:"column:version"`
	FromStatus    *string    `gorm:"column:from_status"`
	ToStatus      string     `gorm:"column:to_status"`
	ActorType     string     `gorm:"column:actor_type"`
	ActorDriverID *uuid.UUID `gorm:"column:actor_driver_id;type:uuid"`
	ActorUserID   *uuid.UUID `gorm:"column:actor_user_id;type:uuid"`
	Reason        *string    `gorm:"column:reason"`
	OccurredAt    time.Time  `gorm:"column:occurred_at"`
}

func (eventRow) TableName() string { return "cow_driver_application_events" }

// ---- Requests ----

// AddressInput is the applicant's residential address.
type AddressInput struct {
	Line1   string `json:"line1"`
	Line2   string `json:"line2"`
	City    string `json:"city"`
	State   string `json:"state"`
	Pincode string `json:"pincode"`
}

type EmergencyContactInput struct {
	Name  string `json:"name"`
	Phone string `json:"phone"`
}

// SaveRequest replaces every applicant field (PUT semantics). Empty strings
// clear a field. A DRAFT may be incomplete; submission requires all of them
// except address.line2. expected_version is 0 to create a new application.
type SaveRequest struct {
	ExpectedVersion        *int64                 `json:"expected_version"`
	LegalName              string                 `json:"legal_name"`
	DateOfBirth            string                 `json:"date_of_birth"`
	Phone                  string                 `json:"phone"`
	Address                *AddressInput          `json:"address"`
	EmergencyContact       *EmergencyContactInput `json:"emergency_contact"`
	DrivingExperienceYears *int                   `json:"driving_experience_years"`
}

// VersionRequest fences a lifecycle action against the version the caller read.
type VersionRequest struct {
	ExpectedVersion *int64 `json:"expected_version"`
}

// ReasonRequest is a versioned action with an optional or required reason.
type ReasonRequest struct {
	ExpectedVersion *int64 `json:"expected_version"`
	Reason          string `json:"reason"`
}

// ListFilter selects a page of the CPO's application queue.
type ListFilter struct {
	Statuses []string   // empty = every status
	DriverID *uuid.UUID // optional: one Driver's attempts
	Query    string     // optional: case-insensitive match on email, account name or legal name
	Limit    int        // 1..100, default 25
	Cursor   string     // opaque next_cursor from the previous page
}

// ---- Views ----

type AddressView struct {
	Line1   *string `json:"line1"`
	Line2   *string `json:"line2"`
	City    *string `json:"city"`
	State   *string `json:"state"`
	Pincode *string `json:"pincode"`
}

type EmergencyContactView struct {
	Name  *string `json:"name"`
	Phone *string `json:"phone"`
}

// ApplicationView is the Driver's own projection.
type ApplicationView struct {
	ID                     uuid.UUID            `json:"id"`
	AttemptNo              int                  `json:"attempt_no"`
	Status                 string               `json:"status"`
	Version                int64                `json:"version"`
	LegalName              *string              `json:"legal_name"`
	DateOfBirth            *string              `json:"date_of_birth"`
	Phone                  *string              `json:"phone"`
	Address                AddressView          `json:"address"`
	EmergencyContact       EmergencyContactView `json:"emergency_contact"`
	DrivingExperienceYears *int                 `json:"driving_experience_years"`
	MissingFields          []string             `json:"missing_fields"`
	SubmittedAt            *time.Time           `json:"submitted_at"`
	ReviewStartedAt        *time.Time           `json:"review_started_at"`
	DecidedAt              *time.Time           `json:"decided_at"`
	DecisionReason         *string              `json:"decision_reason"`
	WithdrawnAt            *time.Time           `json:"withdrawn_at"`
	CreatedAt              time.Time            `json:"created_at"`
	UpdatedAt              time.Time            `json:"updated_at"`
	AllowedActions         []string             `json:"allowed_actions"`
}

// DriverEventView is a history entry as the Driver sees it: staff identity is
// not disclosed.
type DriverEventView struct {
	Version    int64     `json:"version"`
	FromStatus *string   `json:"from_status"`
	ToStatus   string    `json:"to_status"`
	ActorType  string    `json:"actor_type"`
	Reason     *string   `json:"reason"`
	OccurredAt time.Time `json:"occurred_at"`
}

type DriverHistoryResponse struct {
	ApplicationID uuid.UUID         `json:"application_id"`
	Events        []DriverEventView `json:"events"`
}

// DriverSummary identifies the Driver account behind an application.
type DriverSummary struct {
	ID            uuid.UUID `json:"id"`
	Email         string    `json:"email"`
	FullName      string    `json:"full_name"`
	AccountStatus string    `json:"account_status"`
}

// StaffApplicationSummary is the queue row. It deliberately omits date of
// birth, address, phone numbers and emergency contact.
type StaffApplicationSummary struct {
	ID          uuid.UUID     `json:"id"`
	Driver      DriverSummary `json:"driver"`
	AttemptNo   int           `json:"attempt_no"`
	Status      string        `json:"status"`
	Version     int64         `json:"version"`
	LegalName   *string       `json:"legal_name"`
	SubmittedAt *time.Time    `json:"submitted_at"`
	UpdatedAt   time.Time     `json:"updated_at"`
}

type StaffListResponse struct {
	Items      []StaffApplicationSummary `json:"items"`
	NextCursor *string                   `json:"next_cursor"`
}

// StaffApplicationView is the full CPO staff projection of one application.
type StaffApplicationView struct {
	ApplicationView
	Driver          DriverSummary `json:"driver"`
	ReviewerUserID  *uuid.UUID    `json:"reviewer_user_id"`
	DecidedByUserID *uuid.UUID    `json:"decided_by_user_id"`
}

type StaffEventView struct {
	Version       int64      `json:"version"`
	FromStatus    *string    `json:"from_status"`
	ToStatus      string     `json:"to_status"`
	ActorType     string     `json:"actor_type"`
	ActorUserID   *uuid.UUID `json:"actor_user_id"`
	ActorDriverID *uuid.UUID `json:"actor_driver_id"`
	Reason        *string    `json:"reason"`
	OccurredAt    time.Time  `json:"occurred_at"`
}

type StaffApplicationDetail struct {
	Application StaffApplicationView `json:"application"`
	History     []StaffEventView     `json:"history"`
	// Documents and MissingDocuments are the slice 3 document state.
	Documents        []StaffDocumentView `json:"documents"`
	MissingDocuments []string            `json:"missing_documents"`
}
