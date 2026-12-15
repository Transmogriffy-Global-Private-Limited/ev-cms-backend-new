package cowfleet

// CoW FIXED spot (slice 11b): where a FIXED van stands, as a point and a
// label. The Driver on duty sets it from the Driver app; CPO staff (office)
// can set or clear it as backup, and an office spot wins: the Driver cannot
// replace or clear it. A spot is display only. The FIXED start gate
// (FixedChargingSiteForCharger) never reads it.
//
// Rows in cow_unit_fixed_spots are append-only. A spot is never cleared by
// the writers that end a duty shift, unassign a Driver or change a Unit:
// instead every read keeps the newest row of a Unit only when it is a SET
// and still valid (validFixedSpotsSQL): the same duty shift is open and not
// past its max end, the same assignment is live, the Unit stayed ACTIVE in
// the same Zone in FIXED mode in every version since the spot was set, and
// the point is still inside the Zone circle (a Zone edit can move it).
//
// Lock order. Driver write: CPO row SHARE, Driver account, roster row and
// open shift SHARE (lockDriverOnDuty), the Unit NO KEY UPDATE, then the
// assignment SHARE (the RecordDriverUnitTelemetry order). Staff write: CPO
// row SHARE, the Unit NO KEY UPDATE, the Zone, the assignment, the Driver
// account, roster and shift SHARE (the FIXED start order). The Unit lock
// serializes spot writes of one Unit. NO KEY UPDATE still lets other
// transactions insert rows that reference the Unit (GPS readings); a FIXED
// start or a Driver GPS reading (both FOR SHARE on the Unit) waits for the
// short spot write to commit.

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	SpotActionSet   = "SET"
	SpotActionClear = "CLEAR"
	SpotActorDriver = "DRIVER"
	SpotActorOffice = "OFFICE"

	// SpotAwayMeters: a fresh GPS reading farther than this from the spot
	// means the van is away from its spot.
	SpotAwayMeters = 150.0

	minSpotLabelChars = 3
	maxSpotLabelChars = 80

	auditFixedSpotSet     = "COW_UNIT_FIXED_SPOT_SET"
	auditFixedSpotCleared = "COW_UNIT_FIXED_SPOT_CLEARED"
)

var (
	errSpotLabel        = apiError(http.StatusBadRequest, "invalid_label", "label must contain 3 to 80 characters.")
	errSpotPosition     = apiError(http.StatusBadRequest, "invalid_position", "latitude (-90 to 90) and longitude (-180 to 180) are required and cannot both be 0.")
	errSpotUnitInactive = apiError(http.StatusConflict, "unit_not_active", "The unit is not ACTIVE.")
	errSpotUnitNotFixed = apiError(http.StatusConflict, "unit_not_fixed", "The unit is not in FIXED mode in a Zone.")
	errSpotOutsideZone  = apiError(http.StatusConflict, "spot_outside_zone", "The spot must be inside the unit's Zone.")
	errSpotSetByOffice  = apiError(http.StatusConflict, "spot_set_by_office", "The office set this spot; only the office can change or clear it.")
	errSpotNoDriver     = apiError(http.StatusConflict, "no_driver_assigned", "The unit has no Driver assigned.")
	errSpotDriverOff    = apiError(http.StatusConflict, "driver_not_on_duty", "The unit's Driver is not on duty.")
)

// FixedSpotRequest sets a spot: the point, optional GPS accuracy, and a
// label of 3 to 80 characters. reason is for staff only (3 to 1000 bytes,
// required there) and refused from the Driver app.
type FixedSpotRequest struct {
	Latitude       *float64 `json:"latitude"`
	Longitude      *float64 `json:"longitude"`
	AccuracyMeters *float64 `json:"accuracy_meters,omitempty"`
	Label          string   `json:"label"`
	Reason         string   `json:"reason,omitempty"`
}

// FixedSpotClearRequest clears a spot (staff only; reason 3 to 1000 bytes).
type FixedSpotClearRequest struct {
	Reason string `json:"reason"`
}

// FixedSpot is a Unit's current spot. Away is true when the Unit's latest
// GPS reading is fresh (under 30 minutes) and farther than 150 m from the
// spot.
type FixedSpot struct {
	Latitude        float64    `json:"latitude"`
	Longitude       float64    `json:"longitude"`
	AccuracyMeters  *float64   `json:"accuracy_meters"`
	Label           string     `json:"label"`
	SetBy           string     `json:"set_by"`
	SetAt           time.Time  `json:"set_at"`
	Away            bool       `json:"away"`
	SetByDriverID   *uuid.UUID `json:"-"`
	SetByUserID     *uuid.UUID `json:"-"`
	Reason          *string    `json:"-"`
	ZoneID          uuid.UUID  `json:"-"`
	DriverReadingID *uuid.UUID `json:"-"`
}

// StaffFixedSpot is the CPO staff view of a spot: who set it and why.
type StaffFixedSpot struct {
	Latitude        float64    `json:"latitude"`
	Longitude       float64    `json:"longitude"`
	AccuracyMeters  *float64   `json:"accuracy_meters"`
	Label           string     `json:"label"`
	SetBy           string     `json:"set_by"`
	SetAt           time.Time  `json:"set_at"`
	SetByDriverID   *uuid.UUID `json:"set_by_driver_id"`
	SetByUserID     *uuid.UUID `json:"set_by_user_id"`
	Reason          *string    `json:"reason"`
	Away            bool       `json:"away"`
	DriverReadingID *uuid.UUID `json:"driver_reading_id"`
}

// StaffFixedSpotView is the answer of the staff set and clear: the Unit and
// its current spot (null after a clear).
type StaffFixedSpotView struct {
	UnitID   uuid.UUID       `json:"unit_id"`
	UnitCode string          `json:"unit_code"`
	Spot     *StaffFixedSpot `json:"spot"`
}

// StaffView turns a spot into the CPO staff view.
func (spot FixedSpot) StaffView() *StaffFixedSpot {
	return &StaffFixedSpot{Latitude: spot.Latitude, Longitude: spot.Longitude, AccuracyMeters: spot.AccuracyMeters, Label: spot.Label,
		SetBy: spot.SetBy, SetAt: spot.SetAt, SetByDriverID: spot.SetByDriverID, SetByUserID: spot.SetByUserID, Reason: spot.Reason,
		Away: spot.Away, DriverReadingID: spot.DriverReadingID}
}

type fixedSpotRow struct {
	ID             uuid.UUID  `gorm:"column:id;type:uuid;primaryKey"`
	CPOID          uuid.UUID  `gorm:"column:cpo_id;type:uuid"`
	UnitID         uuid.UUID  `gorm:"column:unit_id;type:uuid"`
	Action         string     `gorm:"column:action"`
	Actor          string     `gorm:"column:actor"`
	DriverID       *uuid.UUID `gorm:"column:driver_id;type:uuid"`
	UserID         *uuid.UUID `gorm:"column:user_id;type:uuid"`
	Reason         *string    `gorm:"column:reason"`
	DutySessionID  *uuid.UUID `gorm:"column:duty_session_id;type:uuid"`
	AssignmentID   *uuid.UUID `gorm:"column:assignment_id;type:uuid"`
	UnitVersion    *int64     `gorm:"column:unit_version"`
	ZoneID         *uuid.UUID `gorm:"column:zone_id;type:uuid"`
	ZoneVersion    *int64     `gorm:"column:zone_version"`
	Latitude       *float64   `gorm:"column:latitude"`
	Longitude      *float64   `gorm:"column:longitude"`
	AccuracyMeters *float64   `gorm:"column:accuracy_meters"`
	Label          *string    `gorm:"column:label"`
	ReadingID      *uuid.UUID `gorm:"column:reading_id;type:uuid"`
	CreatedAt      time.Time  `gorm:"column:created_at"`
}

func (fixedSpotRow) TableName() string { return "cow_unit_fixed_spots" }

// validFixedSpotsSQL returns, for the given Units, the newest spot row when
// it is a SET that is still valid, with the Zone circle for the last check
// (done in Go with DistanceKM, the same distance the start gate uses).
// Arguments: cpo_id, unit ids, now.
const validFixedSpotsSQL = `WITH latest AS (
        SELECT DISTINCT ON (s.unit_id) s.* FROM cow_unit_fixed_spots s
        WHERE s.cpo_id = ? AND s.unit_id IN ?
        ORDER BY s.unit_id, s.created_at DESC, s.id DESC
    )
    SELECT l.*, z.center_latitude AS zone_center_latitude, z.center_longitude AS zone_center_longitude,
        z.radius_meters AS zone_radius_meters
    FROM latest l
    JOIN cow_driver_duty_sessions d ON d.id = l.duty_session_id AND d.ended_at IS NULL AND d.max_end_at > ?
    JOIN cow_unit_driver_assignments a ON a.id = l.assignment_id AND a.ended_at IS NULL AND a.driver_id = d.driver_id
    JOIN cow_units u ON u.cpo_id = l.cpo_id AND u.id = l.unit_id AND u.status = 'ACTIVE'
        AND u.zone_id = l.zone_id AND u.operating_mode = 'FIXED'
    JOIN cow_zones z ON z.cpo_id = l.cpo_id AND z.id = l.zone_id
    WHERE l.action = 'SET'
      AND NOT EXISTS (
        SELECT 1 FROM cow_unit_history h
        WHERE h.unit_id = l.unit_id AND h.version > l.unit_version
          AND (h.status <> 'ACTIVE' OR h.zone_id IS DISTINCT FROM l.zone_id OR h.operating_mode IS DISTINCT FROM 'FIXED')
      )`

type validFixedSpotRow struct {
	ID                  uuid.UUID  `gorm:"column:id;type:uuid;primaryKey"`
	CPOID               uuid.UUID  `gorm:"column:cpo_id;type:uuid"`
	UnitID              uuid.UUID  `gorm:"column:unit_id;type:uuid"`
	Action              string     `gorm:"column:action"`
	Actor               string     `gorm:"column:actor"`
	DriverID            *uuid.UUID `gorm:"column:driver_id;type:uuid"`
	UserID              *uuid.UUID `gorm:"column:user_id;type:uuid"`
	Reason              *string    `gorm:"column:reason"`
	DutySessionID       *uuid.UUID `gorm:"column:duty_session_id;type:uuid"`
	AssignmentID        *uuid.UUID `gorm:"column:assignment_id;type:uuid"`
	UnitVersion         *int64     `gorm:"column:unit_version"`
	ZoneID              *uuid.UUID `gorm:"column:zone_id;type:uuid"`
	ZoneVersion         *int64     `gorm:"column:zone_version"`
	Latitude            *float64   `gorm:"column:latitude"`
	Longitude           *float64   `gorm:"column:longitude"`
	AccuracyMeters      *float64   `gorm:"column:accuracy_meters"`
	Label               *string    `gorm:"column:label"`
	ReadingID           *uuid.UUID `gorm:"column:reading_id;type:uuid"`
	CreatedAt           time.Time  `gorm:"column:created_at"`
	ZoneCenterLatitude  float64    `gorm:"column:zone_center_latitude"`
	ZoneCenterLongitude float64    `gorm:"column:zone_center_longitude"`
	ZoneRadiusMeters    int        `gorm:"column:zone_radius_meters"`
}

// CurrentFixedSpots returns the current spot of each given Unit of the CPO
// that has one, with the away flag against the Unit's latest GPS reading.
// It is a read; writers call it inside their transaction after the Unit
// lock.
func CurrentFixedSpots(database *gorm.DB, cpoID uuid.UUID, unitIDs []uuid.UUID, now time.Time) (map[uuid.UUID]FixedSpot, error) {
	result := map[uuid.UUID]FixedSpot{}
	if len(unitIDs) == 0 {
		return result, nil
	}
	var rows []validFixedSpotRow
	if err := database.Raw(validFixedSpotsSQL, cpoID, unitIDs, now).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load fixed spots: %w", err)
	}
	if len(rows) == 0 {
		return result, nil
	}
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.UnitID)
	}
	positions, err := latestPositions(database, cpoID, ids)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.Latitude == nil || row.Longitude == nil || row.Label == nil || row.ZoneID == nil {
			continue
		}
		if DistanceKM(*row.Latitude, *row.Longitude, row.ZoneCenterLatitude, row.ZoneCenterLongitude)*1000 > float64(row.ZoneRadiusMeters) {
			continue
		}
		spot := FixedSpot{Latitude: *row.Latitude, Longitude: *row.Longitude, AccuracyMeters: row.AccuracyMeters, Label: *row.Label,
			SetBy: row.Actor, SetAt: row.CreatedAt.UTC(), SetByDriverID: row.DriverID, SetByUserID: row.UserID, Reason: row.Reason,
			ZoneID: *row.ZoneID, DriverReadingID: row.ReadingID}
		if position, ok := positions[row.UnitID]; ok && position.Latitude != nil && position.Longitude != nil && !isStale(position.ObservedAt, now) {
			spot.Away = SpotAway(spot, *position.Latitude, *position.Longitude)
		}
		result[row.UnitID] = spot
	}
	return result, nil
}

// SpotAway reports whether a GPS point is farther than SpotAwayMeters from
// the spot.
func SpotAway(spot FixedSpot, latitude, longitude float64) bool {
	return DistanceKM(spot.Latitude, spot.Longitude, latitude, longitude)*1000 > SpotAwayMeters
}

// latestPositions loads each Unit's newest reading that carries a position.
func latestPositions(database *gorm.DB, cpoID uuid.UUID, unitIDs []uuid.UUID) (map[uuid.UUID]telemetryRow, error) {
	result := map[uuid.UUID]telemetryRow{}
	if len(unitIDs) == 0 {
		return result, nil
	}
	var rows []telemetryRow
	if err := database.Raw(`SELECT DISTINCT ON (unit_id) * FROM cow_unit_telemetry
        WHERE cpo_id = ? AND unit_id IN ? AND latitude IS NOT NULL
        ORDER BY unit_id, observed_at DESC, id DESC`, cpoID, unitIDs).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load latest positions: %w", err)
	}
	for _, row := range rows {
		result[row.UnitID] = row
	}
	return result, nil
}

// spotInput is a validated spot.
type spotInput struct {
	latitude  float64
	longitude float64
	accuracy  *float64
	label     string
}

func validateSpotRequest(request FixedSpotRequest) (spotInput, error) {
	if request.Latitude == nil || request.Longitude == nil {
		return spotInput{}, errSpotPosition
	}
	reading, err := validateTelemetryRequest(TelemetryRequest{Latitude: request.Latitude, Longitude: request.Longitude, AccuracyMeters: request.AccuracyMeters})
	if err != nil {
		return spotInput{}, err
	}
	label := strings.TrimSpace(request.Label)
	if !utf8.ValidString(label) || utf8.RuneCountInString(label) < minSpotLabelChars || utf8.RuneCountInString(label) > maxSpotLabelChars {
		return spotInput{}, errSpotLabel
	}
	return spotInput{latitude: reading.latitude, longitude: reading.longitude, accuracy: reading.accuracy, label: label}, nil
}

// lockSpotUnit locks the Unit for a spot write and checks it can hold a
// spot: ACTIVE, in FIXED mode in a Zone that is ACTIVE, with the point
// inside that Zone's circle when one is given.
func lockSpotUnit(tx *gorm.DB, cpoID, unitID uuid.UUID) (unitRow, error) {
	var units []unitRow
	if err := tx.Raw(`SELECT * FROM cow_units WHERE cpo_id = ? AND id = ? FOR NO KEY UPDATE`, cpoID, unitID).Scan(&units).Error; err != nil {
		return unitRow{}, fmt.Errorf("lock unit: %w", err)
	}
	if len(units) != 1 {
		return unitRow{}, errUnitNotFound
	}
	return units[0], nil
}

func spotZone(tx *gorm.DB, unit unitRow) (zoneRow, error) {
	if unit.Status == StatusRetired {
		return zoneRow{}, errUnitRetired
	}
	if unit.Status != StatusActive {
		return zoneRow{}, errSpotUnitInactive
	}
	if unit.ZoneID == nil || unit.OperatingMode == nil || *unit.OperatingMode != ModeFixed {
		return zoneRow{}, errSpotUnitNotFixed
	}
	var zones []zoneRow
	if err := tx.Raw(`SELECT * FROM cow_zones WHERE cpo_id = ? AND id = ? FOR SHARE`, unit.CPOID, *unit.ZoneID).Scan(&zones).Error; err != nil {
		return zoneRow{}, fmt.Errorf("lock zone: %w", err)
	}
	if len(zones) != 1 {
		return zoneRow{}, errZoneNotFound
	}
	if zones[0].Status != StatusActive {
		return zoneRow{}, errZoneNotActive
	}
	return zones[0], nil
}

func insideZone(zone zoneRow, latitude, longitude float64) bool {
	return DistanceKM(latitude, longitude, zone.CenterLatitude, zone.CenterLongitude)*1000 <= float64(zone.RadiusMeters)
}

// openShiftID returns the Driver's open, unexpired duty shift.
func openShiftID(tx *gorm.DB, cpoID, driverID uuid.UUID, now time.Time) (uuid.UUID, bool, error) {
	var ids []uuid.UUID
	if err := tx.Raw(`SELECT id FROM cow_driver_duty_sessions WHERE cpo_id = ? AND driver_id = ? AND ended_at IS NULL AND max_end_at > ?`,
		cpoID, driverID, now).Scan(&ids).Error; err != nil {
		return uuid.Nil, false, fmt.Errorf("load duty session: %w", err)
	}
	if len(ids) != 1 {
		return uuid.Nil, false, nil
	}
	return ids[0], true, nil
}

// spotCreatedAt keeps a Unit's spot rows strictly ordered: a row is never
// older than or equal to the Unit's newest row.
func spotCreatedAt(tx *gorm.DB, cpoID, unitID uuid.UUID, now time.Time) (time.Time, error) {
	var newest []time.Time
	if err := tx.Raw(`SELECT created_at FROM cow_unit_fixed_spots WHERE cpo_id = ? AND unit_id = ? ORDER BY created_at DESC, id DESC LIMIT 1`,
		cpoID, unitID).Scan(&newest).Error; err != nil {
		return time.Time{}, fmt.Errorf("load newest spot: %w", err)
	}
	if len(newest) == 1 && !now.After(newest[0]) {
		return newest[0].Add(time.Microsecond), nil
	}
	return now, nil
}

func currentSpot(tx *gorm.DB, cpoID, unitID uuid.UUID, now time.Time) (*FixedSpot, error) {
	spots, err := CurrentFixedSpots(tx, cpoID, []uuid.UUID{unitID}, now)
	if err != nil {
		return nil, err
	}
	if spot, ok := spots[unitID]; ok {
		return &spot, nil
	}
	return nil, nil
}

// driverSpotUnit runs the Driver side of a spot write: the Driver is on
// duty (locked), has a live assignment (locked after the Unit), and the
// Unit is locked. It returns the Unit, the assignment and the open shift.
func driverSpotUnit(tx *gorm.DB, principal driverauth.Principal, now time.Time) (unitRow, assignmentRow, uuid.UUID, error) {
	if err := lockDriverOnDuty(tx, principal.CPOID, principal.DriverID, now); err != nil {
		return unitRow{}, assignmentRow{}, uuid.Nil, err
	}
	shiftID, open, err := openShiftID(tx, principal.CPOID, principal.DriverID, now)
	if err != nil {
		return unitRow{}, assignmentRow{}, uuid.Nil, err
	}
	if !open {
		return unitRow{}, assignmentRow{}, uuid.Nil, errDriverNotOnDuty
	}
	var current []assignmentRow
	if err := tx.Where("cpo_id = ? AND driver_id = ? AND ended_at IS NULL", principal.CPOID, principal.DriverID).Find(&current).Error; err != nil {
		return unitRow{}, assignmentRow{}, uuid.Nil, fmt.Errorf("load assignment: %w", err)
	}
	if len(current) != 1 {
		return unitRow{}, assignmentRow{}, uuid.Nil, errDriverNoUnit
	}
	unit, err := lockSpotUnit(tx, principal.CPOID, current[0].UnitID)
	if err != nil {
		return unitRow{}, assignmentRow{}, uuid.Nil, err
	}
	live, found, err := lockLiveAssignment(tx, principal.CPOID, "driver_id", principal.DriverID, "SHARE")
	if err != nil {
		return unitRow{}, assignmentRow{}, uuid.Nil, err
	}
	if !found || live.ID != current[0].ID {
		return unitRow{}, assignmentRow{}, uuid.Nil, errDriverNoUnit
	}
	return unit, live, shiftID, nil
}

// SetDriverFixedSpot is PUT /api/v1/driver/unit/fixed-spot: the Driver on
// duty sets the spot of the assigned FIXED Unit. The point must be inside
// the Unit's Zone; the Unit must not be busy; an office spot cannot be
// replaced. The same transaction stores a DRIVER_APP GPS reading at the
// point, so the Unit's position is fresh.
func (service *Service) SetDriverFixedSpot(ctx context.Context, principal driverauth.Principal, request FixedSpotRequest) (FixedSpot, error) {
	ctx = requireContext(ctx)
	if !validDriverPrincipal(service, principal) {
		return FixedSpot{}, errDriverTelemetryUnavailable
	}
	if strings.TrimSpace(request.Reason) != "" {
		return FixedSpot{}, apiError(http.StatusBadRequest, "invalid_reason", "reason is for CPO staff only.")
	}
	input, err := validateSpotRequest(request)
	if err != nil {
		return FixedSpot{}, err
	}
	now := service.now()
	var result FixedSpot
	err = service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		unit, assignment, shiftID, err := driverSpotUnit(tx, principal, now)
		if err != nil {
			return err
		}
		zone, err := spotZone(tx, unit)
		if err != nil {
			return err
		}
		if !insideZone(zone, input.latitude, input.longitude) {
			return errSpotOutsideZone
		}
		current, err := currentSpot(tx, principal.CPOID, unit.ID, now)
		if err != nil {
			return err
		}
		if current != nil && current.SetBy == SpotActorOffice {
			return errSpotSetByOffice
		}
		if err := requireUnitIdle(tx, unit); err != nil {
			return err
		}
		driverID := principal.DriverID
		reading, err := recordTelemetry(tx, principal.CPOID, unit.ID, telemetryInput{hasPosition: true, latitude: input.latitude,
			longitude: input.longitude, accuracy: input.accuracy}, telemetryActor{source: SourceDriverApp, driverID: &driverID}, now)
		if err != nil {
			return err
		}
		createdAt, err := spotCreatedAt(tx, principal.CPOID, unit.ID, now)
		if err != nil {
			return err
		}
		lat, lon, label, version, zoneID, zoneVersion, readingID := input.latitude, input.longitude, input.label, unit.Version, zone.ID, zone.Version, reading.ID
		row := fixedSpotRow{ID: uuid.New(), CPOID: principal.CPOID, UnitID: unit.ID, Action: SpotActionSet, Actor: SpotActorDriver,
			DriverID: &driverID, DutySessionID: &shiftID, AssignmentID: &assignment.ID, UnitVersion: &version, ZoneID: &zoneID,
			ZoneVersion: &zoneVersion, Latitude: &lat, Longitude: &lon, AccuracyMeters: input.accuracy, Label: &label,
			ReadingID: &readingID, CreatedAt: createdAt}
		if err := tx.Create(&row).Error; err != nil {
			return fmt.Errorf("write fixed spot: %w", err)
		}
		spot, err := currentSpot(tx, principal.CPOID, unit.ID, now)
		if err != nil {
			return err
		}
		if spot == nil {
			return fmt.Errorf("fixed spot %s is not current after write", row.ID)
		}
		if err := service.publish(tx, notify.OfficeDriverFixedSpot, principal.CPOID, driverID, unit.ID,
			models.JSONB{"unit_code": unit.Code, "action": SpotActionSet}); err != nil {
			return err
		}
		result = *spot
		return nil
	})
	if err != nil {
		return FixedSpot{}, asAPIError(err)
	}
	return result, nil
}

// ClearDriverFixedSpot is DELETE /api/v1/driver/unit/fixed-spot: the Driver
// on duty clears the spot they set. Allowed while the Unit is busy. An
// office spot cannot be cleared (409 spot_set_by_office). cleared is false
// when there was no current spot (nothing is written).
func (service *Service) ClearDriverFixedSpot(ctx context.Context, principal driverauth.Principal) (bool, error) {
	ctx = requireContext(ctx)
	if !validDriverPrincipal(service, principal) {
		return false, errDriverTelemetryUnavailable
	}
	now := service.now()
	cleared := false
	err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		unit, _, _, err := driverSpotUnit(tx, principal, now)
		if err != nil {
			return err
		}
		current, err := currentSpot(tx, principal.CPOID, unit.ID, now)
		if err != nil || current == nil {
			return err
		}
		if current.SetBy == SpotActorOffice {
			return errSpotSetByOffice
		}
		createdAt, err := spotCreatedAt(tx, principal.CPOID, unit.ID, now)
		if err != nil {
			return err
		}
		driverID := principal.DriverID
		row := fixedSpotRow{ID: uuid.New(), CPOID: principal.CPOID, UnitID: unit.ID, Action: SpotActionClear, Actor: SpotActorDriver,
			DriverID: &driverID, CreatedAt: createdAt}
		if err := tx.Create(&row).Error; err != nil {
			return fmt.Errorf("write fixed spot clear: %w", err)
		}
		if err := service.publish(tx, notify.OfficeDriverFixedSpot, principal.CPOID, driverID, unit.ID,
			models.JSONB{"unit_code": unit.Code, "action": SpotActionClear}); err != nil {
			return err
		}
		cleared = true
		return nil
	})
	if err != nil {
		return false, asAPIError(err)
	}
	return cleared, nil
}

// staffSpotDriver checks, under SHARE locks in the start-gate order, that
// the Unit has a live Driver assignment and that Driver is on duty. It
// returns the assignment and the open shift.
func staffSpotDriver(tx *gorm.DB, cpoID uuid.UUID, unit unitRow, now time.Time) (assignmentRow, uuid.UUID, error) {
	live, found, err := lockLiveAssignment(tx, cpoID, "unit_id", unit.ID, "SHARE")
	if err != nil {
		return assignmentRow{}, uuid.Nil, err
	}
	if !found {
		return assignmentRow{}, uuid.Nil, errSpotNoDriver
	}
	onDuty, err := fixedChargingDriverOnDuty(tx, cpoID, live.DriverID, now, " FOR SHARE")
	if err != nil {
		return assignmentRow{}, uuid.Nil, err
	}
	if !onDuty {
		return assignmentRow{}, uuid.Nil, errSpotDriverOff
	}
	shiftID, open, err := openShiftID(tx, cpoID, live.DriverID, now)
	if err != nil {
		return assignmentRow{}, uuid.Nil, err
	}
	if !open {
		return assignmentRow{}, uuid.Nil, errSpotDriverOff
	}
	return live, shiftID, nil
}

func spotAuditDetails(row fixedSpotRow, previous *FixedSpot) models.JSONB {
	details := models.JSONB{"spot_id": row.ID.String(), "action": row.Action, "reason": row.Reason, "previous_set_by": nil}
	if row.Action == SpotActionSet {
		details["latitude"], details["longitude"], details["label"] = *row.Latitude, *row.Longitude, *row.Label
		details["zone_id"], details["zone_version"] = row.ZoneID.String(), *row.ZoneVersion
	}
	if previous != nil {
		details["previous_set_by"] = previous.SetBy
	}
	return details
}

// SetUnitFixedSpotByStaff is the office spot (cow.fleet.maintenance): CPO
// staff set the spot of a FIXED Unit whose Driver is on duty, with a reason.
// It replaces any Driver spot, is not a GPS reading (it never changes
// whether the Unit can sell), and is refused with 409 unit_busy while the
// Unit is busy. One audit row is written.
func (service *Service) SetUnitFixedSpotByStaff(ctx context.Context, principal auth.Principal, unitID uuid.UUID, request FixedSpotRequest) (StaffFixedSpotView, error) {
	ctx = requireContext(ctx)
	input, err := validateSpotRequest(request)
	if err != nil {
		return StaffFixedSpotView{}, err
	}
	reason, err := normalizeReason(request.Reason, true)
	if err != nil {
		return StaffFixedSpotView{}, err
	}
	var result StaffFixedSpotView
	err = service.write(ctx, principal, cpopermissions.CowFleetMaintenance, func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error {
		unit, err := lockSpotUnit(tx, cpoID, unitID)
		if err != nil {
			return err
		}
		zone, err := spotZone(tx, unit)
		if err != nil {
			return err
		}
		assignment, shiftID, err := staffSpotDriver(tx, cpoID, unit, now)
		if err != nil {
			return err
		}
		if !insideZone(zone, input.latitude, input.longitude) {
			return errSpotOutsideZone
		}
		if err := requireUnitIdle(tx, unit); err != nil {
			return err
		}
		previous, err := currentSpot(tx, cpoID, unit.ID, now)
		if err != nil {
			return err
		}
		createdAt, err := spotCreatedAt(tx, cpoID, unit.ID, now)
		if err != nil {
			return err
		}
		userID := principal.UserID
		lat, lon, label, version, zoneID, zoneVersion := input.latitude, input.longitude, input.label, unit.Version, zone.ID, zone.Version
		row := fixedSpotRow{ID: uuid.New(), CPOID: cpoID, UnitID: unit.ID, Action: SpotActionSet, Actor: SpotActorOffice, UserID: &userID,
			Reason: reason, DutySessionID: &shiftID, AssignmentID: &assignment.ID, UnitVersion: &version, ZoneID: &zoneID,
			ZoneVersion: &zoneVersion, Latitude: &lat, Longitude: &lon, AccuracyMeters: input.accuracy, Label: &label, CreatedAt: createdAt}
		if err := tx.Create(&row).Error; err != nil {
			return fmt.Errorf("write fixed spot: %w", err)
		}
		if err := writeAudit(tx, cpoID, principal.UserID, auditFixedSpotSet, auditUnit, unit.ID, spotAuditDetails(row, previous), now); err != nil {
			return err
		}
		spot, err := currentSpot(tx, cpoID, unit.ID, now)
		if err != nil {
			return err
		}
		if spot == nil {
			return fmt.Errorf("fixed spot %s is not current after write", row.ID)
		}
		if err := service.publish(tx, notify.DriverFixedSpotChanged, cpoID, assignment.DriverID, unit.ID,
			models.JSONB{"unit_code": unit.Code, "action": SpotActionSet, "by": SpotActorOffice}); err != nil {
			return err
		}
		result = StaffFixedSpotView{UnitID: unit.ID, UnitCode: unit.Code, Spot: spot.StaffView()}
		return nil
	})
	if err != nil {
		return StaffFixedSpotView{}, err
	}
	return result, nil
}

// ClearUnitFixedSpotByStaff clears a Unit's current spot, Driver or office
// (cow.fleet.maintenance), with a reason. Allowed while the Unit is busy.
// With no current spot nothing is written and the answer has spot null.
func (service *Service) ClearUnitFixedSpotByStaff(ctx context.Context, principal auth.Principal, unitID uuid.UUID, request FixedSpotClearRequest) (StaffFixedSpotView, error) {
	ctx = requireContext(ctx)
	reason, err := normalizeReason(request.Reason, true)
	if err != nil {
		return StaffFixedSpotView{}, err
	}
	var result StaffFixedSpotView
	err = service.write(ctx, principal, cpopermissions.CowFleetMaintenance, func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error {
		unit, err := lockSpotUnit(tx, cpoID, unitID)
		if err != nil {
			return err
		}
		result = StaffFixedSpotView{UnitID: unit.ID, UnitCode: unit.Code}
		previous, err := currentSpot(tx, cpoID, unit.ID, now)
		if err != nil || previous == nil {
			return err
		}
		createdAt, err := spotCreatedAt(tx, cpoID, unit.ID, now)
		if err != nil {
			return err
		}
		userID := principal.UserID
		row := fixedSpotRow{ID: uuid.New(), CPOID: cpoID, UnitID: unit.ID, Action: SpotActionClear, Actor: SpotActorOffice, UserID: &userID,
			Reason: reason, CreatedAt: createdAt}
		if err := tx.Create(&row).Error; err != nil {
			return fmt.Errorf("write fixed spot clear: %w", err)
		}
		if driverID, err := liveDriverID(tx, cpoID, unit.ID); err != nil {
			return err
		} else if driverID != nil {
			if err := service.publish(tx, notify.DriverFixedSpotChanged, cpoID, *driverID, unit.ID,
				models.JSONB{"unit_code": unit.Code, "action": SpotActionClear, "by": SpotActorOffice}); err != nil {
				return err
			}
		}
		return writeAudit(tx, cpoID, principal.UserID, auditFixedSpotCleared, auditUnit, unit.ID, spotAuditDetails(row, previous), now)
	})
	if err != nil {
		return StaffFixedSpotView{}, err
	}
	return result, nil
}

// NearbyFixedUnit is a FIXED Unit that passes the FIXED start gate now, with
// the point a customer is shown: the spot when the Unit has one and is not
// away from it, otherwise its latest GPS reading.
type NearbyFixedUnit struct {
	Site       FixedChargingSite
	Spot       *FixedSpot
	Latitude   float64
	Longitude  float64
	FromSpot   bool
	LastSeenAt time.Time
	DistanceKM float64
	// Charge is the van's latest battery reading, never stale here.
	Charge VanCharge
}

// FixedUnitsNear lists the CPO's FIXED Units whose shown point is within
// radiusKM of the given point and that pass the FIXED start gate
// (FixedChargingSiteForCharger, no locks), nearest first, then by Unit code.
// Pricing is the caller's check. Units are pre-filtered by their latest GPS
// reading and their latest battery reading before the gate runs: a Unit with
// no battery reading, or one older than StaleAfter, is not listed (owner,
// 2026-12-10).
func FixedUnitsNear(database *gorm.DB, cpoID uuid.UUID, latitude, longitude, radiusKM float64, now time.Time) ([]NearbyFixedUnit, error) {
	var units []unitRow
	if err := database.Raw(`SELECT u.* FROM cow_units u JOIN cow_zones z ON z.cpo_id = u.cpo_id AND z.id = u.zone_id
        WHERE u.cpo_id = ? AND u.status = ? AND u.operating_mode = ? AND z.status = ?`,
		cpoID, StatusActive, ModeFixed, StatusActive).Scan(&units).Error; err != nil {
		return nil, fmt.Errorf("load fixed units: %w", err)
	}
	if len(units) == 0 {
		return []NearbyFixedUnit{}, nil
	}
	ids := make([]uuid.UUID, 0, len(units))
	for _, unit := range units {
		ids = append(ids, unit.ID)
	}
	positions, err := latestPositions(database, cpoID, ids)
	if err != nil {
		return nil, err
	}
	spots, err := CurrentFixedSpots(database, cpoID, ids, now)
	if err != nil {
		return nil, err
	}
	charges, err := LatestVanCharges(database, cpoID, ids, now)
	if err != nil {
		return nil, err
	}
	result := []NearbyFixedUnit{}
	for _, unit := range units {
		position, ok := positions[unit.ID]
		if !ok || position.Latitude == nil || position.Longitude == nil || isStale(position.ObservedAt, now) {
			continue
		}
		charge, ok := charges[unit.ID]
		if !ok || charge.Stale {
			continue
		}
		item := NearbyFixedUnit{Latitude: *position.Latitude, Longitude: *position.Longitude, LastSeenAt: position.ObservedAt.UTC(), Charge: charge}
		if spot, ok := spots[unit.ID]; ok {
			spotCopy := spot
			item.Spot = &spotCopy
			if !spot.Away {
				item.Latitude, item.Longitude, item.FromSpot = spot.Latitude, spot.Longitude, true
			}
		}
		item.DistanceKM = roundTo(DistanceKM(latitude, longitude, item.Latitude, item.Longitude), 3)
		if item.DistanceKM > radiusKM {
			continue
		}
		site, found, err := FixedChargingSiteForCharger(database, cpoID, unit.ChargerID, now, false)
		if err != nil {
			return nil, err
		}
		if !found || !site.Ready || site.UnitID != unit.ID {
			continue
		}
		item.Site = site
		result = append(result, item)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].DistanceKM != result[j].DistanceKM {
			return result[i].DistanceKM < result[j].DistanceKM
		}
		return result[i].Site.UnitCode < result[j].Site.UnitCode
	})
	return result, nil
}
