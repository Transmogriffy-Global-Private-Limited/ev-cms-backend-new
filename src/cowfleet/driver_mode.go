package cowfleet

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Driver mode switch (ADR 0018 rule 3): a Driver on duty switches their own
// assigned Unit between FIXED and ROAMING, never its Zone, while the
// per-Driver toggle set by CPO staff is on (cow_driver_workforce
// .mode_switch_allowed, ON by default). The checks match a staff mode change
// (AssignUnitZone): Unit ACTIVE in an ACTIVE Zone, not busy (rule 2), Zone
// ready to sell the new mode. The Unit version and its history row
// (MODE_CHANGED) name the Driver; no staff user is recorded. A switch away
// from FIXED ends any FIXED spot (derived from history, see fixed_spot.go).
//
// Lock order matches the other Driver writes: CPO, Driver account, roster
// row, open shift (lockDriverOnDuty), then the Unit FOR UPDATE, then the
// assignment, then the Zone.

// UnitChangeMode is the history change of a Driver mode switch.
const UnitChangeMode = "MODE_CHANGED"

// ErrCodeModeSwitchOff (409): CPO staff turned this Driver's toggle off.
const ErrCodeModeSwitchOff = "mode_switch_off"

var errModeSwitchOff = apiError(http.StatusConflict, ErrCodeModeSwitchOff,
	"CPO staff have turned off mode switching for you; ask the office to change the mode.")

// DriverModeRequest is the body of PUT /api/v1/driver/unit/operating-mode.
type DriverModeRequest struct {
	OperatingMode string `json:"operating_mode"`
}

// DriverModeSwitch tells the Driver app whether to offer the switch.
// AllowedByOffice is the staff toggle. CanSwitchNow is false with
// BlockedReason set to the error code a switch would answer now
// (duty_not_active, mode_switch_off, unit_not_active, unit_not_in_zone,
// zone_not_active, unit_busy). Zone readiness (zone_mode_not_ready) is
// checked only on the switch itself. A snapshot: the switch can still refuse.
type DriverModeSwitch struct {
	AllowedByOffice bool    `json:"allowed_by_office"`
	CanSwitchNow    bool    `json:"can_switch_now"`
	BlockedReason   *string `json:"blocked_reason"`
}

// SetDriverUnitMode is PUT /api/v1/driver/unit/operating-mode. Asking for the
// mode the Unit already has answers the current view with no write, so an
// app retry is safe. The answer is the GET /api/v1/driver/unit body.
func (service *Service) SetDriverUnitMode(ctx context.Context, principal driverauth.Principal, request DriverModeRequest) (DriverUnitView, error) {
	ctx = requireContext(ctx)
	if !validDriverPrincipal(service, principal) {
		return DriverUnitView{}, errDriverTelemetryUnavailable
	}
	mode := request.OperatingMode
	if mode != ModeFixed && mode != ModeRoaming {
		return DriverUnitView{}, apiError(http.StatusBadRequest, "invalid_operating_mode", "operating_mode must be FIXED or ROAMING.")
	}
	now := service.now()
	err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockDriverOnDuty(tx, principal.CPOID, principal.DriverID, now); err != nil {
			return err
		}
		allowed, err := modeSwitchAllowed(tx, principal.CPOID, principal.DriverID)
		if err != nil {
			return err
		}
		if !allowed {
			return errModeSwitchOff
		}
		var current []assignmentRow
		if err := tx.Where("cpo_id = ? AND driver_id = ? AND ended_at IS NULL", principal.CPOID, principal.DriverID).Find(&current).Error; err != nil {
			return fmt.Errorf("load assignment: %w", err)
		}
		if len(current) != 1 {
			return errDriverNoUnit
		}
		row, err := lockUnit(tx, principal.CPOID, current[0].UnitID)
		if err != nil {
			return err
		}
		live, found, err := lockLiveAssignment(tx, principal.CPOID, "driver_id", principal.DriverID, "SHARE")
		if err != nil {
			return err
		}
		if !found || live.ID != current[0].ID {
			return errDriverNoUnit
		}
		if row.Status != StatusActive {
			return errUnitNotActive
		}
		if row.ZoneID == nil || row.OperatingMode == nil {
			return errUnitNoZone
		}
		var zones []zoneRow
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("cpo_id = ? AND id = ?", row.CPOID, *row.ZoneID).Find(&zones).Error; err != nil {
			return fmt.Errorf("lock zone: %w", err)
		}
		if len(zones) != 1 || zones[0].Status != StatusActive {
			return errZoneNotActive
		}
		if *row.OperatingMode == mode {
			return nil
		}
		if err := requireUnitIdle(tx, row); err != nil {
			return err
		}
		if err := requireZoneModeReady(tx, row.CPOID, *row.ZoneID, mode, now); err != nil {
			return err
		}
		before := unitAuditDetails(row)
		previous := row.Version
		if row.Version, err = nextVersion(row.Version); err != nil {
			return err
		}
		driverID := principal.DriverID
		row.OperatingMode = &mode
		row.UpdatedByUserID, row.UpdatedByDriverID, row.UpdatedAt = nil, &driverID, now
		if err := saveUnit(tx, row, previous, UnitChangeMode, nil); err != nil {
			return err
		}
		details := unitAuditDetails(row)
		details["previous"] = before
		details["actor"] = "DRIVER"
		details["driver_id"] = driverID.String()
		record := models.AuditLog{ID: uuid.New(), CPOID: &row.CPOID, Action: "COW_UNIT_MODE_CHANGED", Entity: auditUnit,
			EntityID: &row.ID, Details: details, CreatedAt: now}
		if err := tx.Create(&record).Error; err != nil {
			return fmt.Errorf("audit %s: %w", auditUnit, err)
		}
		return service.publish(tx, notify.OfficeDriverUnitModeChanged, row.CPOID, driverID, row.ID,
			models.JSONB{"unit_code": row.Code, "operating_mode": mode})
	})
	if err != nil {
		return DriverUnitView{}, asAPIError(err)
	}
	return service.GetDriverUnit(ctx, principal)
}

func modeSwitchAllowed(database *gorm.DB, cpoID, driverID uuid.UUID) (bool, error) {
	var values []bool
	if err := database.Raw(`SELECT mode_switch_allowed FROM cow_driver_workforce WHERE cpo_id = ? AND driver_id = ?`,
		cpoID, driverID).Scan(&values).Error; err != nil {
		return false, fmt.Errorf("load mode switch: %w", err)
	}
	return len(values) == 1 && values[0], nil
}

// driverModeSwitch builds the mode_switch hint of GET /api/v1/driver/unit
// for the Driver's assigned Unit, in the same order as the switch checks.
func driverModeSwitch(database *gorm.DB, cpoID, driverID uuid.UUID, unit unitRow, now time.Time) (*DriverModeSwitch, error) {
	allowed, err := modeSwitchAllowed(database, cpoID, driverID)
	if err != nil {
		return nil, err
	}
	view := &DriverModeSwitch{AllowedByOffice: allowed}
	var onDuty int64
	if err := database.Raw(`SELECT count(*) FROM cow_driver_duty_sessions s
        JOIN cow_driver_workforce w ON w.cpo_id = s.cpo_id AND w.driver_id = s.driver_id AND w.status = ?
        WHERE s.cpo_id = ? AND s.driver_id = ? AND s.ended_at IS NULL AND s.max_end_at > ?`,
		StatusActive, cpoID, driverID, now).Scan(&onDuty).Error; err != nil {
		return nil, fmt.Errorf("check duty: %w", err)
	}
	block := func(code string) (*DriverModeSwitch, error) {
		view.BlockedReason = &code
		return view, nil
	}
	switch {
	case onDuty != 1:
		return block("duty_not_active")
	case !allowed:
		return block(ErrCodeModeSwitchOff)
	case unit.Status != StatusActive:
		return block("unit_not_active")
	case unit.ZoneID == nil:
		return block("unit_not_in_zone")
	}
	var zoneStatus []string
	if err := database.Raw(`SELECT status FROM cow_zones WHERE cpo_id = ? AND id = ?`, cpoID, *unit.ZoneID).Scan(&zoneStatus).Error; err != nil {
		return nil, fmt.Errorf("load zone: %w", err)
	}
	if len(zoneStatus) != 1 || zoneStatus[0] != StatusActive {
		return block("zone_not_active")
	}
	busy, err := busyChargerIDs(database, cpoID, []uuid.UUID{unit.ChargerID})
	if err != nil {
		return nil, err
	}
	if busy[unit.ChargerID] {
		return block(ErrCodeUnitBusy)
	}
	view.CanSwitchNow = true
	return view, nil
}
