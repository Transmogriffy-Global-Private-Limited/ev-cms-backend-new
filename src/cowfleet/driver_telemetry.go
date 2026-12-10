package cowfleet

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Driver plane (CoW slices 6 and 7): the Driver app reads its assigned Unit
// and sends that Unit's position and battery (source DRIVER_APP). Readings
// need an ACTIVE Driver on an open, unexpired duty shift, and a live
// assignment to the Unit. A Driver can never post for another Unit.
//
// Lock order matches driverduty (CPO row SHARE, Driver account, roster row,
// open duty session), then the Unit, then the assignment row, so a reading
// cannot commit after a suspension, a duty end, an unassign or a Unit retire
// that it raced with.

var (
	errDriverTelemetryUnavailable = apiError(http.StatusForbidden, "cow_driver_unavailable", "CoW driver access is not available.")
	errDriverNotOnDuty            = apiError(http.StatusConflict, "duty_not_active", "Start duty before sending Unit readings.")
)

// DriverUnitView is GET /api/v1/driver/unit: the Driver's live assignment and
// that Unit's latest position and battery. Both are null when no Unit is
// assigned.
type DriverUnitView struct {
	Assignment *DriverAssignment  `json:"assignment"`
	Unit       *UnitTelemetryView `json:"unit"`
	// FixedSpot is the Unit's current FIXED spot (slice 11b), null when none.
	FixedSpot *FixedSpot `json:"fixed_spot"`
	// ModeSwitch says whether the Driver can switch the Unit's mode now
	// (ADR 0018 rule 3); null when no Unit is assigned.
	ModeSwitch *DriverModeSwitch `json:"mode_switch"`
}

// DriverAssignment is the Driver's own view of an assignment.
type DriverAssignment struct {
	ID         uuid.UUID `json:"id"`
	AssignedAt time.Time `json:"assigned_at"`
	Note       *string   `json:"note"`
}

func validDriverPrincipal(service *Service, principal driverauth.Principal) bool {
	return service != nil && service.database != nil && principal.CPOID != uuid.Nil && principal.DriverID != uuid.Nil
}

// GetDriverUnit returns the Driver's assigned Unit with its latest readings.
// It does not need an open duty shift.
func (service *Service) GetDriverUnit(ctx context.Context, principal driverauth.Principal) (DriverUnitView, error) {
	ctx = requireContext(ctx)
	if !validDriverPrincipal(service, principal) {
		return DriverUnitView{}, errDriverTelemetryUnavailable
	}
	database := service.database.WithContext(ctx)
	var allowed int64
	if err := database.Raw(`SELECT count(*) FROM cpos c
        JOIN cpo_module_entitlements e ON e.cpo_id = c.id AND e.module_key = 'cow' AND e.enabled
        JOIN cow_driver_accounts a ON a.cpo_id = c.id AND a.id = ? AND a.status = ?
        WHERE c.id = ? AND c.status = ?`, principal.DriverID, StatusActive, principal.CPOID, string(constants.CPOStatusActive)).Scan(&allowed).Error; err != nil {
		return DriverUnitView{}, fmt.Errorf("check driver: %w", err)
	}
	if allowed != 1 {
		return DriverUnitView{}, errDriverTelemetryUnavailable
	}
	var rows []assignmentRow
	if err := database.Where("cpo_id = ? AND driver_id = ? AND ended_at IS NULL", principal.CPOID, principal.DriverID).Find(&rows).Error; err != nil {
		return DriverUnitView{}, fmt.Errorf("load assignment: %w", err)
	}
	if len(rows) != 1 {
		return DriverUnitView{}, nil
	}
	var units []unitRow
	if err := database.Where("cpo_id = ? AND id = ?", principal.CPOID, rows[0].UnitID).Find(&units).Error; err != nil || len(units) != 1 {
		return DriverUnitView{}, fmt.Errorf("load unit: %v", err)
	}
	views, err := unitTelemetryViews(database, principal.CPOID, units, service.now())
	if err != nil {
		return DriverUnitView{}, err
	}
	view := DriverUnitView{
		Assignment: &DriverAssignment{ID: rows[0].ID, AssignedAt: rows[0].AssignedAt, Note: rows[0].Note},
		Unit:       &views[0],
	}
	spots, err := CurrentFixedSpots(database, principal.CPOID, []uuid.UUID{units[0].ID}, service.now())
	if err != nil {
		return DriverUnitView{}, err
	}
	if spot, ok := spots[units[0].ID]; ok {
		view.FixedSpot = &spot
	}
	if view.ModeSwitch, err = driverModeSwitch(database, principal.CPOID, principal.DriverID, units[0], service.now()); err != nil {
		return DriverUnitView{}, err
	}
	return view, nil
}

// RecordDriverUnitTelemetry stores one position and/or battery reading for
// the Driver's assigned Unit. Same body and rules as RecordUnitTelemetry.
// No audit row is written: the reading itself records the Driver.
func (service *Service) RecordDriverUnitTelemetry(ctx context.Context, principal driverauth.Principal, request TelemetryRequest) (TelemetryReadingView, error) {
	ctx = requireContext(ctx)
	if !validDriverPrincipal(service, principal) {
		return TelemetryReadingView{}, errDriverTelemetryUnavailable
	}
	input, err := validateTelemetryRequest(request)
	if err != nil {
		return TelemetryReadingView{}, err
	}
	now := service.now()
	var result TelemetryReadingView
	err = service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockDriverOnDuty(tx, principal.CPOID, principal.DriverID, now); err != nil {
			return err
		}
		// Which Unit: read first, then lock the Unit (inside recordTelemetry)
		// and only then the assignment, to keep the lock order.
		var current []assignmentRow
		if err := tx.Where("cpo_id = ? AND driver_id = ? AND ended_at IS NULL", principal.CPOID, principal.DriverID).Find(&current).Error; err != nil {
			return fmt.Errorf("load assignment: %w", err)
		}
		if len(current) != 1 {
			return errDriverNoUnit
		}
		driverID := principal.DriverID
		row, err := recordTelemetry(tx, principal.CPOID, current[0].UnitID, input, telemetryActor{source: SourceDriverApp, driverID: &driverID}, now)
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
		names, err := zoneNames(tx, principal.CPOID, []telemetryRow{row})
		if err != nil {
			return err
		}
		result = telemetryReadingView(row, names)
		return nil
	})
	if err != nil {
		return TelemetryReadingView{}, asAPIError(err)
	}
	return result, nil
}

// lockDriverOnDuty proves, under SHARE locks, that the CPO is ACTIVE with CoW
// enabled, the Driver account is ACTIVE, the Driver is ACTIVE on the roster,
// and an open shift has not passed its deadline.
func lockDriverOnDuty(tx *gorm.DB, cpoID, driverID uuid.UUID, now time.Time) error {
	ok, err := lockCowCPO(tx, cpoID)
	if err != nil {
		return err
	}
	if !ok {
		return errDriverTelemetryUnavailable
	}
	var accounts []string
	if err := tx.Raw(`SELECT status FROM cow_driver_accounts WHERE cpo_id = ? AND id = ? FOR SHARE`, cpoID, driverID).Scan(&accounts).Error; err != nil {
		return fmt.Errorf("lock driver account: %w", err)
	}
	if len(accounts) != 1 || accounts[0] != StatusActive {
		return errDriverTelemetryUnavailable
	}
	var roster []string
	if err := tx.Raw(`SELECT status FROM cow_driver_workforce WHERE cpo_id = ? AND driver_id = ? FOR SHARE`, cpoID, driverID).Scan(&roster).Error; err != nil {
		return fmt.Errorf("lock driver roster: %w", err)
	}
	if len(roster) != 1 || roster[0] != StatusActive {
		return errDriverNotOnDuty
	}
	var sessions []uuid.UUID
	if err := tx.Raw(`SELECT id FROM cow_driver_duty_sessions WHERE cpo_id = ? AND driver_id = ? AND ended_at IS NULL AND max_end_at > ? FOR SHARE`,
		cpoID, driverID, now).Scan(&sessions).Error; err != nil {
		return fmt.Errorf("lock duty session: %w", err)
	}
	if len(sessions) != 1 {
		return errDriverNotOnDuty
	}
	return nil
}

// RegisterDriverRoutes mounts GET /unit, POST /unit/telemetry, PUT
// /unit/operating-mode and PUT and DELETE /unit/fixed-spot on the
// Driver group (normally /api/v1/driver). They need a strict Driver session
// and the matching X-CPO-App-ID header, like every Driver route.
func RegisterDriverRoutes(group *gin.RouterGroup, authService *driverauth.Service, service *Service) {
	if group == nil || authService == nil || service == nil {
		return
	}
	unit := group.Group("/unit", driverNoStore, authService.Authenticate(), driverauth.RequireAppID())
	unit.GET("", func(ctx *gin.Context) {
		principal, ok := driverauth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errDriverTelemetryUnavailable)
			return
		}
		view, err := service.GetDriverUnit(ctx.Request.Context(), principal)
		if err != nil {
			WriteError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, view)
	})
	unit.POST("/telemetry", func(ctx *gin.Context) {
		principal, ok := driverauth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errDriverTelemetryUnavailable)
			return
		}
		var request TelemetryRequest
		if !DecodeJSON(ctx, &request) {
			return
		}
		view, err := service.RecordDriverUnitTelemetry(ctx.Request.Context(), principal, request)
		if err != nil {
			WriteError(ctx, err)
			return
		}
		ctx.JSON(http.StatusCreated, view)
	})
	unit.PUT("/fixed-spot", func(ctx *gin.Context) {
		principal, ok := driverauth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errDriverTelemetryUnavailable)
			return
		}
		var request FixedSpotRequest
		if !DecodeJSON(ctx, &request) {
			return
		}
		spot, err := service.SetDriverFixedSpot(ctx.Request.Context(), principal, request)
		if err != nil {
			WriteError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, gin.H{"fixed_spot": spot})
	})
	unit.PUT("/operating-mode", func(ctx *gin.Context) {
		principal, ok := driverauth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errDriverTelemetryUnavailable)
			return
		}
		var request DriverModeRequest
		if !DecodeJSON(ctx, &request) {
			return
		}
		view, err := service.SetDriverUnitMode(ctx.Request.Context(), principal, request)
		if err != nil {
			WriteError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, view)
	})
	unit.DELETE("/fixed-spot", func(ctx *gin.Context) {
		principal, ok := driverauth.CurrentPrincipal(ctx)
		if !ok {
			WriteError(ctx, errDriverTelemetryUnavailable)
			return
		}
		if _, err := service.ClearDriverFixedSpot(ctx.Request.Context(), principal); err != nil {
			WriteError(ctx, err)
			return
		}
		ctx.Status(http.StatusNoContent)
	})
}

func driverNoStore(ctx *gin.Context) {
	ctx.Header("Cache-Control", "no-store")
	ctx.Header("Pragma", "no-cache")
	ctx.Next()
}
