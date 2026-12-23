package cowboard

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cow"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverduty"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// What a Driver is doing now. The first state that fits wins, in this order.
const (
	DriverOnJob          = "ON_JOB"
	DriverChargingAtSpot = "CHARGING_AT_SPOT"
	DriverOfferWaiting   = "OFFER_WAITING"
	DriverSuspended      = "SUSPENDED"
	DriverOffDuty        = "OFF_DUTY"
	DriverNoVan          = "ON_DUTY_NO_VAN"
	DriverFree           = "FREE"
)

// DriverStates lists every Driver state in board order.
var DriverStates = []string{DriverOnJob, DriverChargingAtSpot, DriverOfferWaiting, DriverSuspended, DriverOffDuty, DriverNoVan, DriverFree}

// DriverVan is the van the Driver has now, with what the van board shows for
// it. State and Reason are the van board's own.
type DriverVan struct {
	UnitID uuid.UUID `json:"unit_id"`
	Code   string    `json:"code"`
	Zone   *Place    `json:"zone"`
	Mode   *string   `json:"operating_mode"`
	State  string    `json:"state"`
	Reason *string   `json:"reason"`
}

// DocumentWarning is a Driver's document that has expired or will soon. It
// only warns.
type DocumentWarning struct {
	ID           uuid.UUID `json:"id"`
	Label        string    `json:"label"`
	ExpiryDate   string    `json:"expiry_date"`
	ExpiryStatus string    `json:"expiry_status"`
	DaysLeft     int       `json:"days_left"`
}

// DriverItem is one Driver on the roster.
type DriverItem struct {
	ID               uuid.UUID         `json:"id"`
	Name             string            `json:"name"`
	Phone            *string           `json:"phone"`
	State            string            `json:"state"`
	StateSince       *time.Time        `json:"state_since"`
	OnDuty           bool              `json:"on_duty"`
	OnDutySince      *time.Time        `json:"on_duty_since"`
	AutoEndAt        *time.Time        `json:"auto_end_at"`
	Van              *DriverVan        `json:"van"`
	Booking          *BookingRef       `json:"booking"`
	DocumentWarnings []DocumentWarning `json:"document_warnings"`
}

// DriverCounts covers the whole roster, whatever the filter. States has
// every state, also those at 0.
type DriverCounts struct {
	Drivers          int            `json:"drivers"`
	OnDuty           int            `json:"on_duty"`
	States           map[string]int `json:"states"`
	DocumentWarnings int            `json:"with_document_warnings"`
}

// DriverBoard is every Driver on the roster, by name.
type DriverBoard struct {
	AsOf               time.Time    `json:"as_of"`
	ReloadAfterSeconds int          `json:"reload_after_seconds"`
	Counts             DriverCounts `json:"counts"`
	Items              []DriverItem `json:"items"`
}

// DriverFilter narrows Items, never Counts. Query matches the name, phone or
// van code; ZoneID is the Zone of the Driver's van.
type DriverFilter struct {
	States []string
	ZoneID *uuid.UUID
	OnDuty *bool
	Query  string
}

type rosterRow struct {
	ID        uuid.UUID  `gorm:"column:id"`
	FullName  string     `gorm:"column:full_name"`
	Phone     *string    `gorm:"column:phone"`
	Active    bool       `gorm:"column:active"`
	StartedAt *time.Time `gorm:"column:started_at"`
	MaxEndAt  *time.Time `gorm:"column:max_end_at"`
}

// loadRoster reads the roster with each open, unexpired shift. A Driver is
// active when both the account and the roster row are.
func loadRoster(database *gorm.DB, cpoID uuid.UUID, now time.Time) ([]rosterRow, error) {
	var rows []rosterRow
	if err := database.Raw(`SELECT d.id, d.full_name, COALESCE(NULLIF(btrim(d.phone), ''), app.phone) AS phone,
            (d.status = 'ACTIVE' AND w.status = 'ACTIVE') AS active, s.started_at, s.max_end_at
        FROM cow_driver_workforce w
        JOIN cow_driver_accounts d ON d.cpo_id = w.cpo_id AND d.id = w.driver_id
        LEFT JOIN LATERAL (SELECT phone FROM cow_driver_applications
            WHERE cpo_id = w.cpo_id AND driver_id = w.driver_id ORDER BY attempt_no DESC LIMIT 1) app ON true
        LEFT JOIN cow_driver_duty_sessions s ON s.cpo_id = w.cpo_id AND s.driver_id = w.driver_id AND s.ended_at IS NULL AND s.max_end_at > ?
            AND d.status = 'ACTIVE' AND w.status = 'ACTIVE'
        WHERE w.cpo_id = ? ORDER BY lower(d.full_name), d.id`, now, cpoID).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load board roster: %w", err)
	}
	return rows, nil
}

func loadDocumentWarnings(database *gorm.DB, cpoID uuid.UUID, now time.Time) (map[uuid.UUID][]DocumentWarning, error) {
	var rows []struct {
		ID         uuid.UUID `gorm:"column:id"`
		DriverID   uuid.UUID `gorm:"column:driver_id"`
		Label      string    `gorm:"column:label"`
		ExpiryDate time.Time `gorm:"column:expiry_date"`
	}
	// Two days of slack: ExpiryMark decides by the Indian date.
	if err := database.Raw(`SELECT id, driver_id, label, expiry_date FROM cow_driver_labelled_documents
        WHERE cpo_id = ? AND expiry_date <= ? ORDER BY expiry_date, id`, cpoID, now.AddDate(0, 0, driverduty.ExpiringSoonDays+2).Format("2006-01-02")).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load expiring driver documents: %w", err)
	}
	result := map[uuid.UUID][]DocumentWarning{}
	for _, row := range rows {
		status, days := driverduty.ExpiryMark(&row.ExpiryDate, now)
		if status == driverduty.ExpiryExpired || status == driverduty.ExpiryExpiringSoon {
			result[row.DriverID] = append(result[row.DriverID], DocumentWarning{ID: row.ID, Label: row.Label,
				ExpiryDate: row.ExpiryDate.Format("2006-01-02"), ExpiryStatus: status, DaysLeft: *days})
		}
	}
	return result, nil
}

// Drivers is the Driver board (cow.drivers.read).
func (service *Service) Drivers(ctx context.Context, principal auth.Principal, filter DriverFilter) (DriverBoard, error) {
	database := service.database.WithContext(ctx)
	if err := cow.Authorize(ctx, database, principal, cpopermissions.CowDriversRead); err != nil {
		return DriverBoard{}, err
	}
	for _, state := range filter.States {
		if !slices.Contains(DriverStates, state) {
			return DriverBoard{}, invalidQuery("state must be one of " + strings.Join(DriverStates, ", ") + ".")
		}
	}
	cpoID, now := *principal.CPOID, service.now()
	roster, err := loadRoster(database, cpoID, now)
	if err != nil {
		return DriverBoard{}, err
	}
	known, err := service.load(ctx, cpoID, now)
	if err != nil {
		return DriverBoard{}, err
	}
	warnings, err := loadDocumentWarnings(database, cpoID, now)
	if err != nil {
		return DriverBoard{}, err
	}
	vans, byUnit := map[uuid.UUID]cowfleet.BoardVan{}, map[uuid.UUID]cowfleet.BoardVan{}
	for _, van := range known.vans {
		byUnit[van.UnitID] = van
		if van.Driver != nil {
			vans[van.Driver.ID] = van
		}
	}
	// An open booking belongs to the Driver it was given to, who may no longer
	// be the van's assigned Driver.
	jobs := map[uuid.UUID]job{}
	for _, open := range known.jobs {
		if held, ok := jobs[open.DriverID]; !ok || held.State != "ACCEPTED" {
			jobs[open.DriverID] = open
		}
	}
	board := DriverBoard{AsOf: now, ReloadAfterSeconds: ReloadAfterSeconds, Items: []DriverItem{}, Counts: DriverCounts{Drivers: len(roster), States: map[string]int{}}}
	for _, state := range DriverStates {
		board.Counts.States[state] = 0
	}
	query := strings.ToLower(strings.TrimSpace(filter.Query))
	for _, person := range roster {
		item := DriverItem{ID: person.ID, Name: person.FullName, Phone: person.Phone, OnDuty: person.StartedAt != nil,
			OnDutySince: utc(person.StartedAt), AutoEndAt: utc(person.MaxEndAt), DocumentWarnings: warnings[person.ID]}
		if item.DocumentWarnings == nil {
			item.DocumentWarnings = []DocumentWarning{}
		} else {
			board.Counts.DocumentWarnings++
		}
		open, busy := jobs[person.ID]
		van, assigned := vans[person.ID]
		if busy {
			van, assigned = byUnit[open.UnitID]
			item.Booking = &BookingRef{ID: open.BookingID, Status: open.BookingStatus}
		}
		var vanState string
		var since *time.Time
		if assigned {
			view := vanItem(van, known.jobOf(van.UnitID), false)
			vanState, since = view.State, view.StateSince
			item.Van = &DriverVan{UnitID: view.UnitID, Code: view.Code, Zone: view.Zone, Mode: view.Mode, State: view.State, Reason: view.Reason}
		}
		switch {
		case busy && open.State == "ACCEPTED":
			item.State, item.StateSince = DriverOnJob, since
		case vanState == VanChargingAtSpot:
			item.State, item.StateSince = DriverChargingAtSpot, since
		case busy:
			item.State, item.StateSince = DriverOfferWaiting, since
		case !person.Active:
			item.State = DriverSuspended
		case !item.OnDuty:
			item.State = DriverOffDuty
		case !assigned:
			item.State, item.StateSince = DriverNoVan, item.OnDutySince
		default:
			item.State = DriverFree
		}
		board.Counts.States[item.State]++
		if item.OnDuty {
			board.Counts.OnDuty++
		}
		if len(filter.States) > 0 && !slices.Contains(filter.States, item.State) ||
			filter.OnDuty != nil && *filter.OnDuty != item.OnDuty ||
			filter.ZoneID != nil && (item.Van == nil || item.Van.Zone == nil || item.Van.Zone.ID != *filter.ZoneID) {
			continue
		}
		if query != "" {
			text := item.Name
			if item.Phone != nil {
				text += "\n" + *item.Phone
			}
			if item.Van != nil {
				text += "\n" + item.Van.Code
			}
			if !strings.Contains(strings.ToLower(text), query) {
				continue
			}
		}
		board.Items = append(board.Items, item)
	}
	return board, nil
}
