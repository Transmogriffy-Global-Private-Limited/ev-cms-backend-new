package driverduty

import (
	"time"

	"github.com/google/uuid"
)

// DutyView is the open shift, as the Driver sees it.
type DutyView struct {
	ID            uuid.UUID `json:"id"`
	StartedAt     time.Time `json:"started_at"`
	AutoEndAt     time.Time `json:"auto_end_at"`
	MinutesOnDuty int       `json:"minutes_on_duty"`
}

// WorkView is GET /api/v1/driver/work and the answer to duty start/end.
// Version is the roster version (null before approval). AllowedActions lists
// what the Driver can do now: START_DUTY or END_DUTY.
type WorkView struct {
	WorkStatus               string     `json:"work_status"`
	Version                  *int64     `json:"version"`
	ActivatedAt              *time.Time `json:"activated_at"`
	SuspendedAt              *time.Time `json:"suspended_at"`
	SuspensionReason         *string    `json:"suspension_reason"`
	MaxContinuousDutyMinutes int        `json:"max_continuous_duty_minutes"`
	Duty                     *DutyView  `json:"duty"`
	AllowedActions           []string   `json:"allowed_actions"`
}

// SessionView is one shift. EndReason is null while it is open.
type SessionView struct {
	ID              uuid.UUID  `json:"id"`
	StartedAt       time.Time  `json:"started_at"`
	AutoEndAt       time.Time  `json:"auto_end_at"`
	EndedAt         *time.Time `json:"ended_at"`
	EndReason       *string    `json:"end_reason"`
	EndNote         *string    `json:"end_note"`
	DurationMinutes int        `json:"duration_minutes"`
}

// DutyPage is a page of shifts, newest first.
type DutyPage struct {
	Items      []SessionView `json:"items"`
	NextCursor *string       `json:"next_cursor"`
}

// StaffSessionView adds who ended the shift (STAFF or SUSPENDED only).
type StaffSessionView struct {
	SessionView
	EndedByUserID *uuid.UUID `json:"ended_by_user_id"`
}

type StaffDutyPage struct {
	Items      []StaffSessionView `json:"items"`
	NextCursor *string            `json:"next_cursor"`
}

type DriverSummary struct {
	ID            uuid.UUID `json:"id"`
	Email         string    `json:"email"`
	FullName      string    `json:"full_name"`
	Phone         *string   `json:"phone"`
	AccountStatus string    `json:"account_status"`
}

// RosterSummary is one list item for CPO staff.
type RosterSummary struct {
	Driver      DriverSummary `json:"driver"`
	Status      string        `json:"status"`
	Version     int64         `json:"version"`
	ActivatedAt time.Time     `json:"activated_at"`
	SuspendedAt *time.Time    `json:"suspended_at"`
	OnDuty      bool          `json:"on_duty"`
	// ModeSwitchAllowed is the Driver's mode-switch toggle (default true).
	ModeSwitchAllowed bool       `json:"mode_switch_allowed"`
	DutyStartedAt     *time.Time `json:"duty_started_at"`
	DutyAutoEndAt     *time.Time `json:"duty_auto_end_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

type RosterPage struct {
	Items      []RosterSummary `json:"items"`
	NextCursor *string         `json:"next_cursor"`
}

// RosterFilter is parsed from the staff list query by the route handler.
type RosterFilter struct {
	Statuses []string
	OnDuty   *bool
	Query    string
	Limit    int
	Cursor   string
}

// StaffDriverDetail is one Driver on the roster with the open shift and the
// latest shifts. AllowedActions is END_DUTY, SUSPEND or REINSTATE; it does not
// look at the caller's permissions.
type StaffDriverDetail struct {
	Driver DriverSummary `json:"driver"`
	// ApplicationID is set only for Drivers approved through the retired
	// application flow; Drivers created by CPO staff have none.
	ApplicationID     *uuid.UUID `json:"application_id"`
	Status            string     `json:"status"`
	Version           int64      `json:"version"`
	ActivatedAt       time.Time  `json:"activated_at"`
	ActivatedByUserID *uuid.UUID `json:"activated_by_user_id"`
	SuspendedAt       *time.Time `json:"suspended_at"`
	SuspendedByUserID *uuid.UUID `json:"suspended_by_user_id"`
	SuspensionReason  *string    `json:"suspension_reason"`
	// ModeSwitchAllowed is the Driver's mode-switch toggle (default true).
	// ModeSwitchChangedAt/ByUserID are null until staff first change it.
	ModeSwitchAllowed         bool               `json:"mode_switch_allowed"`
	ModeSwitchChangedAt       *time.Time         `json:"mode_switch_changed_at"`
	ModeSwitchChangedByUserID *uuid.UUID         `json:"mode_switch_changed_by_user_id"`
	UpdatedAt                 time.Time          `json:"updated_at"`
	Duty                      *StaffSessionView  `json:"duty"`
	RecentDuty                []StaffSessionView `json:"recent_duty"`
	AllowedActions            []string           `json:"allowed_actions"`
	MaxContinuousDuty         int                `json:"max_continuous_duty_minutes"`
	// Profile is the optional Driver details kept by CPO staff; null until
	// staff first save any detail.
	Profile *ProfileView `json:"profile"`
}

// StaffActionRequest is the body of end-duty, suspend and reinstate.
type StaffActionRequest struct {
	ExpectedVersion *int64 `json:"expected_version"`
	Reason          string `json:"reason"`
}

// ModeSwitchRequest is the body of the CPO mode-switch toggle route.
// Allowed is required; Reason is required (3 to 1000 bytes).
type ModeSwitchRequest struct {
	ExpectedVersion *int64 `json:"expected_version"`
	Allowed         *bool  `json:"allowed"`
	Reason          string `json:"reason"`
}

// PolicyView is the CPO's duty policy. Version 0 and IsDefault true mean no
// policy was saved yet and the default (480 minutes) applies.
type PolicyView struct {
	MaxContinuousDutyMinutes int        `json:"max_continuous_duty_minutes"`
	Version                  int64      `json:"version"`
	IsDefault                bool       `json:"is_default"`
	UpdatedAt                *time.Time `json:"updated_at"`
	UpdatedByUserID          *uuid.UUID `json:"updated_by_user_id"`
}

type PolicyRequest struct {
	ExpectedVersion          *int64 `json:"expected_version"`
	MaxContinuousDutyMinutes *int   `json:"max_continuous_duty_minutes"`
}
