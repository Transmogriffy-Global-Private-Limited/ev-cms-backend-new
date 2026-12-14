package cowfleet

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Driver-to-Unit assignment (CoW slice 7). CPO staff put one ACTIVE Driver on
// one ACTIVE Unit (cow.fleet.assign). At most one live assignment per Unit and
// per Driver. An assignment ends when staff unassign, the Unit is retired
// (RetireUnit) or the Driver is suspended on the roster (driverduty calls
// EndDriverAssignmentsTx). A Unit in MAINTENANCE keeps its Driver.
//
// Lock order in every transaction: CPO row (SHARE), Driver account, roster
// row, open duty session (Driver plane only), Unit, assignment row.

const (
	EndUnassigned      = "UNASSIGNED"
	EndUnitRetired     = "UNIT_RETIRED"
	EndDriverSuspended = "DRIVER_SUSPENDED"

	auditAssigned   = "COW_UNIT_DRIVER_ASSIGNED"
	auditUnassigned = "COW_UNIT_DRIVER_UNASSIGNED"
)

var (
	errAssignDriverNotFound = apiError(http.StatusNotFound, "driver_not_found", "The driver is not on this CPO's roster.")
	errAssignDriverInactive = apiError(http.StatusConflict, "driver_not_active", "Only an ACTIVE driver can be assigned to a unit.")
	errAssignUnitNotActive  = apiError(http.StatusConflict, "unit_not_active", "Only an ACTIVE unit can get a driver.")
	errUnitHasDriver        = apiError(http.StatusConflict, "unit_already_has_driver", "The unit already has a driver; unassign first.")
	errDriverHasUnit        = apiError(http.StatusConflict, "driver_already_assigned", "The driver is already assigned to another unit; unassign first.")
	errUnitNoDriver         = apiError(http.StatusConflict, "unit_has_no_driver", "The unit has no driver.")
	errAssignmentChanged    = apiError(http.StatusConflict, "assignment_changed", "The unit's driver changed; read it again before retrying.")
	errAssignmentNote       = apiError(http.StatusBadRequest, "invalid_note", "note must contain 1 to 500 UTF-8 bytes.")
	errAssignmentRequest    = apiError(http.StatusBadRequest, "invalid_driver_id", "driver_id is required.")
	errAssignmentIDMissing  = apiError(http.StatusBadRequest, "invalid_assignment_id", "assignment_id of the current assignment is required.")
	errDriverNoUnit         = apiError(http.StatusNotFound, "no_unit_assigned", "No unit is assigned to you.")
)

// AssignDriverRequest is the body of the staff assign call.
type AssignDriverRequest struct {
	DriverID *uuid.UUID `json:"driver_id"`
	Note     string     `json:"note,omitempty"`
}

// UnassignDriverRequest ends the Unit's current assignment. AssignmentID must
// be the live assignment's id (a guard against ending a newer one).
type UnassignDriverRequest struct {
	AssignmentID *uuid.UUID `json:"assignment_id"`
	Reason       string     `json:"reason,omitempty"`
}

// AssignmentDriver is the Driver side of an assignment.
type AssignmentDriver struct {
	ID       uuid.UUID `json:"id"`
	FullName string    `json:"full_name"`
	Status   string    `json:"roster_status"`
}

// AssignmentView is one assignment, live (ended_at null) or ended.
type AssignmentView struct {
	ID               uuid.UUID        `json:"id"`
	UnitID           uuid.UUID        `json:"unit_id"`
	UnitCode         string           `json:"unit_code"`
	Driver           AssignmentDriver `json:"driver"`
	AssignedAt       time.Time        `json:"assigned_at"`
	AssignedByUserID uuid.UUID        `json:"assigned_by_user_id"`
	Note             *string          `json:"note"`
	EndedAt          *time.Time       `json:"ended_at"`
	EndedByUserID    *uuid.UUID       `json:"ended_by_user_id"`
	EndReason        *string          `json:"end_reason"`
	EndNote          *string          `json:"end_note"`
}

// UnitDriverView is a Unit's current Driver (Assignment null when none).
type UnitDriverView struct {
	UnitID     uuid.UUID       `json:"unit_id"`
	UnitCode   string          `json:"unit_code"`
	UnitStatus string          `json:"unit_status"`
	Assignment *AssignmentView `json:"assignment"`
}

type AssignmentPage struct {
	Items      []AssignmentView `json:"items"`
	NextCursor *string          `json:"next_cursor"`
}

// AssignmentHistoryFilter pages assignments newest first, by Unit or by Driver.
type AssignmentHistoryFilter struct {
	Limit  int
	Cursor string
}

type assignmentRow struct {
	ID               uuid.UUID  `gorm:"column:id;type:uuid;primaryKey"`
	CPOID            uuid.UUID  `gorm:"column:cpo_id;type:uuid"`
	UnitID           uuid.UUID  `gorm:"column:unit_id;type:uuid"`
	DriverID         uuid.UUID  `gorm:"column:driver_id;type:uuid"`
	AssignedAt       time.Time  `gorm:"column:assigned_at"`
	AssignedByUserID uuid.UUID  `gorm:"column:assigned_by_user_id;type:uuid"`
	Note             *string    `gorm:"column:note"`
	EndedAt          *time.Time `gorm:"column:ended_at"`
	EndedByUserID    *uuid.UUID `gorm:"column:ended_by_user_id;type:uuid"`
	EndReason        *string    `gorm:"column:end_reason"`
	EndNote          *string    `gorm:"column:end_note"`
}

func (assignmentRow) TableName() string { return "cow_unit_driver_assignments" }

func normalizeAssignmentNote(value string) (*string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	if len(value) > maxNoteBytes || !utf8.ValidString(value) {
		return nil, errAssignmentNote
	}
	return &value, nil
}

// lockLiveAssignment locks the live assignment of a Unit or a Driver
// (column is unit_id or driver_id).
func lockLiveAssignment(tx *gorm.DB, cpoID uuid.UUID, column string, id uuid.UUID, strength string) (assignmentRow, bool, error) {
	var rows []assignmentRow
	if err := tx.Clauses(clause.Locking{Strength: strength}).Where("cpo_id = ? AND "+column+" = ? AND ended_at IS NULL", cpoID, id).Find(&rows).Error; err != nil {
		return assignmentRow{}, false, fmt.Errorf("lock assignment: %w", err)
	}
	if len(rows) == 0 {
		return assignmentRow{}, false, nil
	}
	return rows[0], true, nil
}

func endAssignment(tx *gorm.DB, row *assignmentRow, reason string, actor *uuid.UUID, note *string, now time.Time) error {
	ended := now
	if ended.Before(row.AssignedAt) {
		ended = row.AssignedAt
	}
	result := tx.Model(&assignmentRow{}).Where("id = ? AND ended_at IS NULL", row.ID).
		Updates(map[string]any{"ended_at": ended, "ended_by_user_id": actor, "end_reason": reason, "end_note": note})
	if result.Error != nil {
		return fmt.Errorf("end assignment: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return errAssignmentChanged
	}
	row.EndedAt, row.EndedByUserID, row.EndReason, row.EndNote = &ended, actor, &reason, note
	return nil
}

// endUnitAssignmentTx ends a Unit's live assignment, if any (Unit retire).
// The caller holds the Unit row lock.
func endUnitAssignmentTx(tx *gorm.DB, cpoID, unitID uuid.UUID, reason string, actor uuid.UUID, now time.Time) error {
	row, found, err := lockLiveAssignment(tx, cpoID, "unit_id", unitID, "UPDATE")
	if err != nil || !found {
		return err
	}
	return endAssignment(tx, &row, reason, &actor, nil, now)
}

// EndDriverAssignmentsTx ends the Driver's live assignment, if any, inside the
// caller's transaction. driverduty calls it when staff suspend a Driver; it
// must run after the roster row lock. It reports whether a Unit was taken off.
func EndDriverAssignmentsTx(tx *gorm.DB, cpoID, driverID, actor uuid.UUID, now time.Time) (bool, error) {
	row, found, err := lockLiveAssignment(tx, cpoID, "driver_id", driverID, "UPDATE")
	if err != nil || !found {
		return false, err
	}
	if err := endAssignment(tx, &row, EndDriverSuspended, &actor, nil, now); err != nil {
		return false, err
	}
	return true, nil
}

type assignmentDriverRow struct {
	ID       uuid.UUID `gorm:"column:id"`
	FullName string    `gorm:"column:full_name"`
	Status   string    `gorm:"column:status"`
}

func assignmentViews(database *gorm.DB, cpoID uuid.UUID, rows []assignmentRow) ([]AssignmentView, error) {
	views := make([]AssignmentView, 0, len(rows))
	if len(rows) == 0 {
		return views, nil
	}
	unitIDs, driverIDs := make([]uuid.UUID, 0, len(rows)), make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		unitIDs, driverIDs = append(unitIDs, row.UnitID), append(driverIDs, row.DriverID)
	}
	var units []unitRow
	if err := database.Select("id", "code").Where("cpo_id = ? AND id IN ?", cpoID, unitIDs).Find(&units).Error; err != nil {
		return nil, fmt.Errorf("load units: %w", err)
	}
	codes := make(map[uuid.UUID]string, len(units))
	for _, unit := range units {
		codes[unit.ID] = unit.Code
	}
	var drivers []assignmentDriverRow
	if err := database.Raw(`SELECT a.id, a.full_name, w.status FROM cow_driver_accounts a
        JOIN cow_driver_workforce w ON w.cpo_id = a.cpo_id AND w.driver_id = a.id
        WHERE a.cpo_id = ? AND a.id IN ?`, cpoID, driverIDs).Scan(&drivers).Error; err != nil {
		return nil, fmt.Errorf("load drivers: %w", err)
	}
	byID := make(map[uuid.UUID]assignmentDriverRow, len(drivers))
	for _, driver := range drivers {
		byID[driver.ID] = driver
	}
	for _, row := range rows {
		driver := byID[row.DriverID]
		views = append(views, AssignmentView{
			ID: row.ID, UnitID: row.UnitID, UnitCode: codes[row.UnitID],
			Driver:     AssignmentDriver{ID: row.DriverID, FullName: driver.FullName, Status: driver.Status},
			AssignedAt: row.AssignedAt, AssignedByUserID: row.AssignedByUserID, Note: row.Note,
			EndedAt: row.EndedAt, EndedByUserID: row.EndedByUserID, EndReason: row.EndReason, EndNote: row.EndNote,
		})
	}
	return views, nil
}

func assignmentAudit(row assignmentRow) models.JSONB {
	details := models.JSONB{"assignment_id": row.ID.String(), "unit_id": row.UnitID.String(), "driver_id": row.DriverID.String()}
	if row.EndReason != nil {
		details["end_reason"] = *row.EndReason
	}
	return details
}

// AssignUnitDriver puts an ACTIVE Driver on an ACTIVE Unit (cow.fleet.assign).
// 409 unit_already_has_driver / driver_already_assigned when either side is
// taken; staff unassign first.
func (service *Service) AssignUnitDriver(ctx context.Context, principal auth.Principal, unitID uuid.UUID, request AssignDriverRequest) (UnitDriverView, error) {
	ctx = requireContext(ctx)
	if request.DriverID == nil || *request.DriverID == uuid.Nil {
		return UnitDriverView{}, errAssignmentRequest
	}
	note, err := normalizeAssignmentNote(request.Note)
	if err != nil {
		return UnitDriverView{}, err
	}
	driverID := *request.DriverID
	var result UnitDriverView
	err = service.write(ctx, principal, cpopermissions.CowFleetAssign, func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error {
		var accounts []string
		if err := tx.Raw(`SELECT status FROM cow_driver_accounts WHERE cpo_id = ? AND id = ? FOR SHARE`, cpoID, driverID).Scan(&accounts).Error; err != nil {
			return fmt.Errorf("lock driver account: %w", err)
		}
		var roster []string
		if err := tx.Raw(`SELECT status FROM cow_driver_workforce WHERE cpo_id = ? AND driver_id = ? FOR SHARE`, cpoID, driverID).Scan(&roster).Error; err != nil {
			return fmt.Errorf("lock driver roster: %w", err)
		}
		if len(accounts) != 1 || len(roster) != 1 {
			return errAssignDriverNotFound
		}
		if accounts[0] != StatusActive || roster[0] != StatusActive {
			return errAssignDriverInactive
		}
		unit, err := lockUnit(tx, cpoID, unitID)
		if err != nil {
			return err
		}
		if unit.Status != StatusActive {
			if unit.Status == StatusRetired {
				return errUnitRetired
			}
			return errAssignUnitNotActive
		}
		if _, found, err := lockLiveAssignment(tx, cpoID, "unit_id", unitID, "UPDATE"); err != nil {
			return err
		} else if found {
			return errUnitHasDriver
		}
		if _, found, err := lockLiveAssignment(tx, cpoID, "driver_id", driverID, "UPDATE"); err != nil {
			return err
		} else if found {
			return errDriverHasUnit
		}
		row := assignmentRow{ID: uuid.New(), CPOID: cpoID, UnitID: unitID, DriverID: driverID, AssignedAt: now, AssignedByUserID: principal.UserID, Note: note}
		if err := tx.Create(&row).Error; err != nil {
			code, constraint := pgConstraint(err)
			if code == "23505" && constraint == "uq_cow_unit_driver_assignments_live_unit" {
				return errUnitHasDriver
			}
			if code == "23505" && constraint == "uq_cow_unit_driver_assignments_live_driver" {
				return errDriverHasUnit
			}
			return fmt.Errorf("create assignment: %w", err)
		}
		if err := writeAudit(tx, cpoID, principal.UserID, auditAssigned, auditUnit, unitID, assignmentAudit(row), now); err != nil {
			return err
		}
		if err := service.publish(tx, notify.DriverUnitAssigned, cpoID, driverID, unitID, models.JSONB{"unit_code": unit.Code}); err != nil {
			return err
		}
		views, err := assignmentViews(tx, cpoID, []assignmentRow{row})
		if err != nil {
			return err
		}
		result = UnitDriverView{UnitID: unit.ID, UnitCode: unit.Code, UnitStatus: unit.Status, Assignment: &views[0]}
		return nil
	})
	return result, err
}

// UnassignUnitDriver ends the Unit's live assignment (cow.fleet.assign).
// assignment_id must be the live one; reason is optional (3 to 1000 bytes).
func (service *Service) UnassignUnitDriver(ctx context.Context, principal auth.Principal, unitID uuid.UUID, request UnassignDriverRequest) (UnitDriverView, error) {
	ctx = requireContext(ctx)
	if request.AssignmentID == nil || *request.AssignmentID == uuid.Nil {
		return UnitDriverView{}, errAssignmentIDMissing
	}
	reason, err := normalizeReason(request.Reason, false)
	if err != nil {
		return UnitDriverView{}, err
	}
	var result UnitDriverView
	err = service.write(ctx, principal, cpopermissions.CowFleetAssign, func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error {
		// The Driver side is locked first (account, roster) to keep the lock
		// order; the live row says which Driver.
		var current []assignmentRow
		if err := tx.Where("cpo_id = ? AND unit_id = ? AND ended_at IS NULL", cpoID, unitID).Find(&current).Error; err != nil {
			return fmt.Errorf("load assignment: %w", err)
		}
		if len(current) == 1 {
			if err := tx.Exec(`SELECT 1 FROM cow_driver_accounts WHERE cpo_id = ? AND id = ? FOR SHARE`, cpoID, current[0].DriverID).Error; err != nil {
				return fmt.Errorf("lock driver account: %w", err)
			}
			if err := tx.Exec(`SELECT 1 FROM cow_driver_workforce WHERE cpo_id = ? AND driver_id = ? FOR SHARE`, cpoID, current[0].DriverID).Error; err != nil {
				return fmt.Errorf("lock driver roster: %w", err)
			}
		}
		unit, err := lockUnit(tx, cpoID, unitID)
		if err != nil {
			return err
		}
		row, found, err := lockLiveAssignment(tx, cpoID, "unit_id", unitID, "UPDATE")
		if err != nil {
			return err
		}
		if !found {
			return errUnitNoDriver
		}
		if row.ID != *request.AssignmentID {
			return errAssignmentChanged
		}
		actor := principal.UserID
		if err := endAssignment(tx, &row, EndUnassigned, &actor, reason, now); err != nil {
			return err
		}
		if err := writeAudit(tx, cpoID, principal.UserID, auditUnassigned, auditUnit, unitID, assignmentAudit(row), now); err != nil {
			return err
		}
		if err := service.publish(tx, notify.DriverUnitUnassigned, cpoID, row.DriverID, unitID,
			models.JSONB{"unit_code": unit.Code, "end_reason": EndUnassigned}); err != nil {
			return err
		}
		result = UnitDriverView{UnitID: unit.ID, UnitCode: unit.Code, UnitStatus: unit.Status}
		return nil
	})
	return result, err
}

// GetUnitDriver returns the Unit's current Driver, or assignment null
// (cow.fleet.read). RETIRED Units are readable.
func (service *Service) GetUnitDriver(ctx context.Context, principal auth.Principal, unitID uuid.UUID) (UnitDriverView, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowFleetRead)
	if err != nil {
		return UnitDriverView{}, err
	}
	database := service.database.WithContext(ctx)
	var units []unitRow
	if err := database.Where("cpo_id = ? AND id = ?", cpoID, unitID).Find(&units).Error; err != nil {
		return UnitDriverView{}, fmt.Errorf("load unit: %w", err)
	}
	if len(units) != 1 {
		return UnitDriverView{}, errUnitNotFound
	}
	view := UnitDriverView{UnitID: units[0].ID, UnitCode: units[0].Code, UnitStatus: units[0].Status}
	var rows []assignmentRow
	if err := database.Where("cpo_id = ? AND unit_id = ? AND ended_at IS NULL", cpoID, unitID).Find(&rows).Error; err != nil {
		return UnitDriverView{}, fmt.Errorf("load assignment: %w", err)
	}
	if len(rows) == 1 {
		views, err := assignmentViews(database, cpoID, rows)
		if err != nil {
			return UnitDriverView{}, err
		}
		view.Assignment = &views[0]
	}
	return view, nil
}

// ListUnitDriverHistory pages a Unit's assignments, newest first
// (cow.fleet.read).
func (service *Service) ListUnitDriverHistory(ctx context.Context, principal auth.Principal, unitID uuid.UUID, filter AssignmentHistoryFilter) (AssignmentPage, error) {
	return service.assignmentHistory(ctx, principal, "unit_id", unitID, errUnitNotFound, filter)
}

// ListDriverUnitHistory pages a Driver's assignments, newest first
// (cow.fleet.read).
func (service *Service) ListDriverUnitHistory(ctx context.Context, principal auth.Principal, driverID uuid.UUID, filter AssignmentHistoryFilter) (AssignmentPage, error) {
	return service.assignmentHistory(ctx, principal, "driver_id", driverID, errAssignDriverNotFound, filter)
}

func (service *Service) assignmentHistory(ctx context.Context, principal auth.Principal, column string, id uuid.UUID, notFound error, filter AssignmentHistoryFilter) (AssignmentPage, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowFleetRead)
	if err != nil {
		return AssignmentPage{}, err
	}
	size, err := pageLimit(filter.Limit)
	if err != nil {
		return AssignmentPage{}, err
	}
	at, cursorID, hasCursor, err := decodeCursor(filter.Cursor)
	if err != nil {
		return AssignmentPage{}, err
	}
	database := service.database.WithContext(ctx)
	var count int64
	exists := `SELECT count(*) FROM cow_units WHERE cpo_id = ? AND id = ?`
	if column == "driver_id" {
		exists = `SELECT count(*) FROM cow_driver_workforce WHERE cpo_id = ? AND driver_id = ?`
	}
	if err := database.Raw(exists, cpoID, id).Scan(&count).Error; err != nil {
		return AssignmentPage{}, fmt.Errorf("load owner: %w", err)
	}
	if count != 1 {
		return AssignmentPage{}, notFound
	}
	query := database.Where("cpo_id = ? AND "+column+" = ?", cpoID, id)
	if hasCursor {
		query = query.Where("(assigned_at, id) < (?, ?)", at, cursorID)
	}
	var rows []assignmentRow
	if err := query.Order("assigned_at DESC, id DESC").Limit(size + 1).Find(&rows).Error; err != nil {
		return AssignmentPage{}, fmt.Errorf("list assignments: %w", err)
	}
	page := AssignmentPage{}
	if len(rows) > size {
		rows = rows[:size]
		last := rows[size-1]
		page.NextCursor = encodeCursor(last.AssignedAt, last.ID)
	}
	page.Items, err = assignmentViews(database, cpoID, rows)
	if err != nil {
		return AssignmentPage{}, err
	}
	return page, nil
}
