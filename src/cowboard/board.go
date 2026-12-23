// Package cowboard answers "what is happening now" for the CPO office: one
// board of vans and one of Drivers. Both read the same facts and the same
// rule (doingNow), so they cannot disagree. It only reads.
//
// Machinery only: the CPO routes are written by the CPO API workstream.
package cowboard

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cow"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// What a van is doing now. The first state that fits wins, in this order.
const (
	VanBookingAccepted = "BOOKING_ACCEPTED"
	VanOnTheWay        = "ON_THE_WAY"
	VanAtCustomer      = "AT_CUSTOMER"
	VanBookingCharging = "CHARGING_AT_CUSTOMER"
	VanPackingUp       = "PACKING_UP"
	VanChargingAtSpot  = "CHARGING_AT_SPOT"
	VanOfferWaiting    = "OFFER_WAITING"
	VanMaintenance     = "IN_MAINTENANCE"
	VanInactive        = "INACTIVE"
	VanNoZone          = "NO_ZONE"
	VanNoDriver        = "NO_DRIVER"
	VanDriverOffDuty   = "DRIVER_OFF_DUTY"
	VanNotReady        = "NOT_READY"
	VanReady           = "READY"
)

// VanStates lists every van state in board order.
var VanStates = []string{VanBookingAccepted, VanOnTheWay, VanAtCustomer, VanBookingCharging, VanPackingUp, VanChargingAtSpot, VanOfferWaiting,
	VanMaintenance, VanInactive, VanNoZone, VanNoDriver, VanDriverOffDuty, VanNotReady, VanReady}

// ReloadAfterSeconds is how often the portal should read a board again: the
// office live messages leave out some customer booking steps.
const ReloadAfterSeconds = 30

const chargerOffline = "OFFLINE"

// BookingRef names the van booking behind a state.
type BookingRef struct {
	ID     uuid.UUID `json:"id"`
	Status string    `json:"status"`
}

// VanDriver is the van's assigned Driver. Phone is null for staff who may
// not view Drivers.
type VanDriver struct {
	ID          uuid.UUID  `json:"id"`
	Name        string     `json:"name"`
	Phone       *string    `json:"phone"`
	OnDuty      bool       `json:"on_duty"`
	OnDutySince *time.Time `json:"on_duty_since"`
	AutoEndAt   *time.Time `json:"auto_end_at"`
}

// Place names a Zone.
type Place struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

// VanItem is one van on the board. StateSince is when the state began, null
// when that is not recorded. Reason is set for NOT_READY only.
type VanItem struct {
	UnitID       uuid.UUID               `json:"unit_id"`
	Code         string                  `json:"code"`
	Registration string                  `json:"registration_number"`
	Zone         *Place                  `json:"zone"`
	Mode         *string                 `json:"operating_mode"`
	State        string                  `json:"state"`
	StateSince   *time.Time              `json:"state_since"`
	Reason       *string                 `json:"reason"`
	StatusReason *string                 `json:"status_reason"`
	Booking      *BookingRef             `json:"booking"`
	SessionID    *uuid.UUID              `json:"charging_session_id"`
	OfferEndsAt  *time.Time              `json:"offer_expires_at"`
	Driver       *VanDriver              `json:"driver"`
	Position     *cowfleet.BoardPosition `json:"position"`
	Battery      *cowfleet.BoardBattery  `json:"battery"`
	Charger      cowfleet.BoardCharger   `json:"charger"`
}

// VanCounts covers the whole fleet, whatever the filter. States has every
// state, also those at 0. ChargerOffline and LowBattery count vans in any
// state.
type VanCounts struct {
	Vans           int            `json:"vans"`
	States         map[string]int `json:"states"`
	ChargerOffline int            `json:"charger_offline"`
	LowBattery     int            `json:"low_battery"`
}

// VanBoard is every van that is not retired, by code.
type VanBoard struct {
	AsOf               time.Time `json:"as_of"`
	ReloadAfterSeconds int       `json:"reload_after_seconds"`
	Counts             VanCounts `json:"counts"`
	Items              []VanItem `json:"items"`
}

// VanFilter narrows Items, never Counts. Query matches the code,
// registration number or Driver name.
type VanFilter struct {
	States []string
	ZoneID *uuid.UUID
	Mode   string
	Query  string
}

// Service reads the boards.
type Service struct {
	database *gorm.DB
	fleet    *cowfleet.Service
	now      func() time.Time
}

func NewService(database *gorm.DB, fleet *cowfleet.Service) *Service {
	return &Service{database: database, fleet: fleet, now: func() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }}
}

func invalidQuery(message string) error {
	return &auth.APIError{Status: http.StatusBadRequest, Code: "invalid_query", Message: message}
}

// job is a van's or Driver's open row on a van booking.
type job struct {
	UnitID         uuid.UUID  `gorm:"column:unit_id"`
	DriverID       uuid.UUID  `gorm:"column:driver_id"`
	BookingID      uuid.UUID  `gorm:"column:booking_id"`
	State          string     `gorm:"column:state"`
	OfferedAt      time.Time  `gorm:"column:offered_at"`
	OfferExpiresAt time.Time  `gorm:"column:offer_expires_at"`
	RespondedAt    *time.Time `gorm:"column:responded_at"`
	DispatchedAt   *time.Time `gorm:"column:dispatched_at"`
	ArrivedAt      *time.Time `gorm:"column:arrived_at"`
	BookingStatus  string     `gorm:"column:booking_status"`
	ChangedAt      time.Time  `gorm:"column:status_changed_at"`
	ClosedAt       *time.Time `gorm:"column:closed_at"`
}

// loadJobs returns the open row of each van: a request still inside its time
// or an accepted booking until its cable is stowed. The database allows one
// per van.
func loadJobs(database *gorm.DB, cpoID uuid.UUID, now time.Time) (map[uuid.UUID]job, error) {
	var rows []job
	if err := database.Raw(`SELECT v.unit_id, v.driver_id, v.booking_id, v.state, v.offered_at, v.offer_expires_at, v.responded_at, v.dispatched_at, v.arrived_at,
            b.status AS booking_status, b.status_changed_at, b.closed_at
        FROM cow_roaming_booking_vans v JOIN cow_roaming_bookings b ON b.cpo_id = v.cpo_id AND b.id = v.booking_id
        WHERE v.cpo_id = ? AND (v.state = 'ACCEPTED' OR (v.state = 'OFFERED' AND v.offer_expires_at > ?))`, cpoID, now).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load board bookings: %w", err)
	}
	result := make(map[uuid.UUID]job, len(rows))
	for _, row := range rows {
		result[row.UnitID] = row
	}
	return result, nil
}

func utc(at *time.Time) *time.Time {
	if at == nil {
		return nil
	}
	value := at.UTC()
	return &value
}

// doingNow is the one rule for what a van is doing: its booking first, then
// a charge at its spot, then a waiting offer, then why it cannot work, then
// ready.
func doingNow(van cowfleet.BoardVan, open *job) (string, *time.Time) {
	if open != nil && open.State == "ACCEPTED" {
		switch {
		case open.ClosedAt != nil:
			return VanPackingUp, utc(open.ClosedAt)
		case open.BookingStatus == "CHARGING":
			return VanBookingCharging, utc(&open.ChangedAt)
		case open.ArrivedAt != nil:
			return VanAtCustomer, utc(open.ArrivedAt)
		case open.DispatchedAt != nil:
			return VanOnTheWay, utc(open.DispatchedAt)
		}
		return VanBookingAccepted, utc(open.RespondedAt)
	}
	switch {
	case van.Session != nil:
		return VanChargingAtSpot, utc(&van.Session.StartedAt)
	case open != nil:
		return VanOfferWaiting, utc(&open.OfferedAt)
	case van.Status == cowfleet.StatusMaintenance:
		return VanMaintenance, nil
	case van.Status != cowfleet.StatusActive:
		return VanInactive, nil
	case van.ZoneID == nil:
		return VanNoZone, nil
	case van.Driver == nil:
		return VanNoDriver, nil
	case van.Driver.OnDutySince == nil:
		return VanDriverOffDuty, nil
	case !van.Ready:
		return VanNotReady, nil
	}
	return VanReady, nil
}

// facts are what both boards read.
type facts struct {
	vans []cowfleet.BoardVan
	jobs map[uuid.UUID]job
}

func (service *Service) load(ctx context.Context, cpoID uuid.UUID, now time.Time) (facts, error) {
	vans, err := service.fleet.BoardVans(ctx, cpoID, now)
	if err != nil {
		return facts{}, err
	}
	jobs, err := loadJobs(service.database.WithContext(ctx), cpoID, now)
	return facts{vans: vans, jobs: jobs}, err
}

func (facts facts) jobOf(unitID uuid.UUID) *job {
	if open, ok := facts.jobs[unitID]; ok {
		return &open
	}
	return nil
}

// Vans is the van fleet board (cow.fleet.read).
func (service *Service) Vans(ctx context.Context, principal auth.Principal, filter VanFilter) (VanBoard, error) {
	if err := cow.Authorize(ctx, service.database.WithContext(ctx), principal, cpopermissions.CowFleetRead); err != nil {
		return VanBoard{}, err
	}
	for _, state := range filter.States {
		if !slices.Contains(VanStates, state) {
			return VanBoard{}, invalidQuery("state must be one of " + strings.Join(VanStates, ", ") + ".")
		}
	}
	if filter.Mode != "" && filter.Mode != cowfleet.ModeFixed && filter.Mode != cowfleet.ModeRoaming {
		return VanBoard{}, invalidQuery("operating_mode must be FIXED or ROAMING.")
	}
	_, phones, err := auth.EvaluateCPOPermission(ctx, service.database.WithContext(ctx), principal, cpopermissions.CowDriversRead)
	if err != nil {
		return VanBoard{}, err
	}
	now := service.now()
	known, err := service.load(ctx, *principal.CPOID, now)
	if err != nil {
		return VanBoard{}, err
	}
	board := VanBoard{AsOf: now, ReloadAfterSeconds: ReloadAfterSeconds, Items: []VanItem{}, Counts: VanCounts{Vans: len(known.vans), States: map[string]int{}}}
	for _, state := range VanStates {
		board.Counts.States[state] = 0
	}
	query := strings.ToLower(strings.TrimSpace(filter.Query))
	for _, van := range known.vans {
		item := vanItem(van, known.jobOf(van.UnitID), phones)
		board.Counts.States[item.State]++
		if van.Charger.ConnectionState == chargerOffline {
			board.Counts.ChargerOffline++
		}
		if van.Battery != nil && van.Battery.Low {
			board.Counts.LowBattery++
		}
		if len(filter.States) > 0 && !slices.Contains(filter.States, item.State) ||
			filter.ZoneID != nil && (van.ZoneID == nil || *van.ZoneID != *filter.ZoneID) ||
			filter.Mode != "" && van.Mode != filter.Mode {
			continue
		}
		if query != "" {
			text := van.Code + "\n" + van.Registration
			if van.Driver != nil {
				text += "\n" + van.Driver.Name
			}
			if !strings.Contains(strings.ToLower(text), query) {
				continue
			}
		}
		board.Items = append(board.Items, item)
	}
	return board, nil
}

func vanItem(van cowfleet.BoardVan, open *job, phones bool) VanItem {
	state, since := doingNow(van, open)
	item := VanItem{UnitID: van.UnitID, Code: van.Code, Registration: van.Registration, State: state, StateSince: since,
		StatusReason: van.StatusReason, Position: van.Position, Battery: van.Battery, Charger: van.Charger}
	if van.ZoneID != nil {
		item.Zone = &Place{ID: *van.ZoneID, Name: van.ZoneName}
	}
	if van.Mode != "" {
		item.Mode = &van.Mode
	}
	if state == VanNotReady {
		item.Reason = &van.Reason
	}
	if van.Session != nil {
		item.SessionID = van.Session.ID
	}
	if open != nil {
		item.Booking = &BookingRef{ID: open.BookingID, Status: open.BookingStatus}
		if state == VanOfferWaiting {
			item.OfferEndsAt = utc(&open.OfferExpiresAt)
		}
	}
	if van.Driver != nil {
		item.Driver = &VanDriver{ID: van.Driver.ID, Name: van.Driver.Name, OnDuty: van.Driver.OnDutySince != nil,
			OnDutySince: van.Driver.OnDutySince, AutoEndAt: van.Driver.AutoEndAt}
		if phones {
			item.Driver.Phone = van.Driver.Phone
		}
	}
	return item
}
