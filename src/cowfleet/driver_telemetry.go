package cowfleet

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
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
	// ChargerCheck is what the app must ask the Driver about the charger;
	// null when it has nothing to ask.
	ChargerCheck *DriverChargerCheck `json:"charger_check"`
}

// DriverTelemetryRequest is a Driver's reading: the staff body plus the
// Driver's answer about the charger, which needs a position and a battery
// level in the same reading.
type DriverTelemetryRequest struct {
	TelemetryRequest
	ChargerWorking *bool `json:"charger_working,omitempty"`
}

// DriverTelemetryView is the saved reading with the charger question as it
// stands after it.
type DriverTelemetryView struct {
	TelemetryReadingView
	ChargerCheck *DriverChargerCheck `json:"charger_check"`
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
	if view.ChargerCheck, err = driverChargerCheck(database, principal.CPOID, units[0], service.now()); err != nil {
		return DriverUnitView{}, err
	}
	return view, nil
}

// RecordDriverUnitTelemetry stores one position and/or battery reading for
// the Driver's assigned Unit. Same rules as RecordUnitTelemetry; the Driver
// may also answer whether the charger works.
// No audit row is written: the reading itself records the Driver.
func (service *Service) RecordDriverUnitTelemetry(ctx context.Context, principal driverauth.Principal, request DriverTelemetryRequest) (DriverTelemetryView, error) {
	ctx = requireContext(ctx)
	if !validDriverPrincipal(service, principal) {
		return DriverTelemetryView{}, errDriverTelemetryUnavailable
	}
	input, err := validateTelemetryRequest(request.TelemetryRequest)
	if err != nil {
		return DriverTelemetryView{}, err
	}
	if request.ChargerWorking != nil {
		if !input.hasPosition || !input.hasBattery {
			return DriverTelemetryView{}, errChargerAnswerReading
		}
		input.chargerWorking = request.ChargerWorking
	}
	now := service.now()
	var result DriverTelemetryView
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
		if err := service.pushBookingVanLocation(tx, row); err != nil {
			return err
		}
		names, err := zoneNames(tx, principal.CPOID, []telemetryRow{row})
		if err != nil {
			return err
		}
		var units []unitRow
		if err := tx.Where("cpo_id = ? AND id = ?", principal.CPOID, row.UnitID).Find(&units).Error; err != nil || len(units) != 1 {
			return fmt.Errorf("load unit: %v", err)
		}
		check, err := driverChargerCheck(tx, principal.CPOID, units[0], now)
		if err != nil {
			return err
		}
		result = DriverTelemetryView{TelemetryReadingView: telemetryReadingView(row, names), ChargerCheck: check}
		return nil
	})
	if err != nil {
		return DriverTelemetryView{}, asAPIError(err)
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
	duty, err := loadDriverDuty(tx, cpoID, driverID, now, true)
	switch {
	case err != nil:
		return err
	case !duty.accountActive:
		return errDriverTelemetryUnavailable
	case !duty.onShift():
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
		var request DriverTelemetryRequest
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

// pushBookingVanLocation sends a Driver reading with a position to the
// customer whose ROAMING booking the van has accepted, until the van arrives
// (ADR 0018, van location on the customer feed). Only that customer gets it.
func (service *Service) pushBookingVanLocation(tx *gorm.DB, row telemetryRow) error {
	if service.notifier == nil || row.Latitude == nil || row.Longitude == nil {
		return nil
	}
	var bookings []struct {
		ID         uuid.UUID `gorm:"column:id"`
		CustomerID uuid.UUID `gorm:"column:customer_id"`
	}
	if err := tx.Raw(`SELECT b.id, b.customer_id FROM cow_roaming_booking_vans v
        JOIN cow_roaming_bookings b ON b.cpo_id = v.cpo_id AND b.id = v.booking_id
        WHERE v.cpo_id = ? AND v.unit_id = ? AND v.state = 'ACCEPTED' AND v.arrived_at IS NULL
          AND b.status IN ('ACCEPTED', 'EN_ROUTE')`, row.CPOID, row.UnitID).Scan(&bookings).Error; err != nil {
		return fmt.Errorf("load booking of van: %w", err)
	}
	for _, booking := range bookings {
		customerID := booking.CustomerID
		data := models.JSONB{"booking_id": booking.ID.String(), "latitude": *row.Latitude, "longitude": *row.Longitude,
			"observed_at": row.ObservedAt.UTC().Format(time.RFC3339)}
		if err := service.notifier.Publish(tx, notify.Notice{Type: notify.CustomerBookingVanLocation, CPOID: row.CPOID,
			CustomerID: &customerID, ResourceID: booking.ID.String(), Data: data}); err != nil {
			return err
		}
	}
	return nil
}

// TapPosition is the phone position a van booking tap carries (arrived,
// no-show, set off).
type TapPosition struct {
	Latitude       float64  `json:"latitude"`
	Longitude      float64  `json:"longitude"`
	AccuracyMeters *float64 `json:"accuracy_meters,omitempty"`
}

// RecordTapPosition stores the position a Driver's van booking tap carries
// as a normal Driver-app reading of the van, so a tap is never refused only
// because the background location report is late. The caller holds the CPO
// lock and has checked the Driver drives the van. It answers the stored
// reading's place and time.
func RecordTapPosition(tx *gorm.DB, cpoID, unitID, driverID uuid.UUID, position TapPosition, now time.Time) (float64, float64, time.Time, error) {
	latitude, longitude := position.Latitude, position.Longitude
	input, err := validateTelemetryRequest(TelemetryRequest{Latitude: &latitude, Longitude: &longitude, AccuracyMeters: position.AccuracyMeters})
	if err != nil {
		return 0, 0, time.Time{}, asAPIError(err)
	}
	row, err := recordTelemetry(tx, cpoID, unitID, input, telemetryActor{source: SourceDriverApp, driverID: &driverID}, now)
	if err != nil {
		return 0, 0, time.Time{}, asAPIError(err)
	}
	return *row.Latitude, *row.Longitude, row.ObservedAt, nil
}
