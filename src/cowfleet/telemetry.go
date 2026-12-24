package cowfleet

// Unit position and battery readings (CoW slice 6).
//
// CPO staff type in where a Unit is (latitude/longitude, optional accuracy)
// and how full its battery is (percent or kWh), as one reading. Readings are
// append-only rows in cow_unit_telemetry with source MANUAL_OPERATOR; the
// Driver app stream (source DRIVER_APP) is a later slice and writes the same
// table through recordTelemetry. The latest position and the latest battery
// of a Unit are the newest readings (by observed_at) that carry them, so a
// back-dated reading never hides a newer one.
//
// Lock order in a write: CPO row (SHARE), then the Unit (SHARE), so a reading
// cannot race a Unit retire or a battery capacity change.

import (
	"context"
	"encoding/base64"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	SourceManualOperator = "MANUAL_OPERATOR"
	SourceDriverApp      = "DRIVER_APP"

	KindPosition = "POSITION"
	KindBattery  = "BATTERY"

	// StaleAfter: a latest position or battery older than this is stale.
	StaleAfter = 30 * time.Minute
	// LowBatteryPercent: a latest battery below this is low.
	LowBatteryPercent = 20.0
	// MaxBackdate: how far in the past observed_at may be when recorded.
	MaxBackdate = 24 * time.Hour
	// MaxFutureSkew: how far ahead of the server clock observed_at may be.
	MaxFutureSkew = 2 * time.Minute

	maxAccuracyMeters = 100000
	maxNoteBytes      = 500
	auditTelemetry    = "COW_UNIT_TELEMETRY_RECORDED"
)

var (
	errTelemetryEmpty    = apiError(http.StatusBadRequest, "empty_reading", "Send a position, a battery level, or both.")
	errTelemetryPosition = apiError(http.StatusBadRequest, "invalid_position", "latitude (-90 to 90) and longitude (-180 to 180) must be sent together and cannot both be 0.")
	errTelemetryAccuracy = apiError(http.StatusBadRequest, "invalid_accuracy", "accuracy_meters must be above 0 and at most 100000, and needs a position.")
	errTelemetryBattery  = apiError(http.StatusBadRequest, "invalid_battery", "Send either battery_percent (0 to 100) or battery_kwh (0 or more), not both.")
	errTelemetryKWH      = apiError(http.StatusBadRequest, "battery_above_capacity", "battery_kwh cannot be above the unit's battery capacity.")
	errTelemetryObserved = apiError(http.StatusBadRequest, "invalid_observed_at", "observed_at must be within the last 24 hours and not in the future.")
	errTelemetryBefore   = apiError(http.StatusConflict, "observed_before_unit", "observed_at is before the unit was created.")
	errTelemetryNote     = apiError(http.StatusBadRequest, "invalid_note", "note must contain 1 to 500 UTF-8 bytes.")
	errTelemetryKind     = apiError(http.StatusBadRequest, "invalid_kind", "kind must be POSITION or BATTERY.")
	errTelemetryRange    = apiError(http.StatusBadRequest, "invalid_time_range", "from must be before to.")
)

// TelemetryRequest is one staff reading. Send latitude+longitude, a battery
// level (battery_percent OR battery_kwh), or both. observed_at defaults to
// now and may be up to 24 hours in the past.
type TelemetryRequest struct {
	ObservedAt     *time.Time `json:"observed_at,omitempty"`
	Latitude       *float64   `json:"latitude,omitempty"`
	Longitude      *float64   `json:"longitude,omitempty"`
	AccuracyMeters *float64   `json:"accuracy_meters,omitempty"`
	BatteryPercent *float64   `json:"battery_percent,omitempty"`
	BatteryKWH     *float64   `json:"battery_kwh,omitempty"`
	Note           string     `json:"note,omitempty"`
}

// TelemetryZone is the ACTIVE Zone (smallest covering) a position fell in
// when it was recorded, with that Zone's version at the time.
type TelemetryZone struct {
	ID      uuid.UUID `json:"id"`
	Name    string    `json:"name"`
	Version int64     `json:"version"`
}

type TelemetryPosition struct {
	Latitude       float64        `json:"latitude"`
	Longitude      float64        `json:"longitude"`
	AccuracyMeters *float64       `json:"accuracy_meters"`
	Zone           *TelemetryZone `json:"zone"`
}

// TelemetryBattery: CapacityKWH is the Unit's capacity when recorded.
type TelemetryBattery struct {
	Percent     float64 `json:"percent"`
	KWH         float64 `json:"kwh"`
	CapacityKWH float64 `json:"capacity_kwh"`
}

// TelemetryReadingView is one saved reading.
type TelemetryReadingView struct {
	ID                 uuid.UUID          `json:"id"`
	UnitID             uuid.UUID          `json:"unit_id"`
	Source             string             `json:"source"`
	RecordedByUserID   *uuid.UUID         `json:"recorded_by_user_id"`
	RecordedByDriverID *uuid.UUID         `json:"recorded_by_driver_id"`
	ObservedAt         time.Time          `json:"observed_at"`
	RecordedAt         time.Time          `json:"recorded_at"`
	Position           *TelemetryPosition `json:"position"`
	Battery            *TelemetryBattery  `json:"battery"`
	Note               *string            `json:"note"`
	// ChargerWorking is the Driver's answer to "does the charger work?",
	// null when the reading carries none.
	ChargerWorking *bool `json:"charger_working"`
}

type TelemetryHistoryPage struct {
	Items      []TelemetryReadingView `json:"items"`
	NextCursor *string                `json:"next_cursor"`
}

// TelemetryHistoryFilter: kind POSITION (readings with a position) or
// BATTERY (readings with a battery level), default all; from (inclusive) and
// to (exclusive) bound observed_at.
type TelemetryHistoryFilter struct {
	Kind   string
	From   *time.Time
	To     *time.Time
	Limit  int
	Cursor string
}

// LatestPosition is a Unit's newest position. InsideAssignedZone and
// AssignedZoneDistanceKM compare it with the Unit's assigned Zone as it is
// now; both are null when the Unit has no Zone.
type LatestPosition struct {
	TelemetryPosition
	ReadingID              uuid.UUID `json:"reading_id"`
	Source                 string    `json:"source"`
	ObservedAt             time.Time `json:"observed_at"`
	AgeSeconds             int64     `json:"age_seconds"`
	Stale                  bool      `json:"stale"`
	InsideAssignedZone     *bool     `json:"inside_assigned_zone"`
	AssignedZoneDistanceKM *float64  `json:"assigned_zone_distance_km"`
}

// LatestBattery is a Unit's newest battery level.
type LatestBattery struct {
	TelemetryBattery
	ReadingID  uuid.UUID `json:"reading_id"`
	Source     string    `json:"source"`
	ObservedAt time.Time `json:"observed_at"`
	AgeSeconds int64     `json:"age_seconds"`
	Stale      bool      `json:"stale"`
	Low        bool      `json:"low"`
}

type TelemetryUnitZone struct {
	ID            uuid.UUID `json:"id"`
	Name          string    `json:"name"`
	Status        string    `json:"status"`
	OperatingMode string    `json:"operating_mode"`
}

// UnitTelemetryView is the latest position and battery of one Unit. Position
// and Battery are null until one is recorded. NeedsUpdate is true when either
// is missing or stale.
type UnitTelemetryView struct {
	UnitID            uuid.UUID          `json:"unit_id"`
	UnitCode          string             `json:"unit_code"`
	UnitStatus        string             `json:"unit_status"`
	AssignedZone      *TelemetryUnitZone `json:"assigned_zone"`
	Position          *LatestPosition    `json:"position"`
	Battery           *LatestBattery     `json:"battery"`
	NeedsUpdate       bool               `json:"needs_update"`
	StaleAfterSeconds int64              `json:"stale_after_seconds"`
	LowBatteryPercent float64            `json:"low_battery_percent"`
}

type FleetTelemetryPage struct {
	Items      []UnitTelemetryView `json:"items"`
	NextCursor *string             `json:"next_cursor"`
}

// FleetTelemetryFilter: status (default ACTIVE and MAINTENANCE), zone_id
// (assigned Zone), needs_update (true: position or battery missing or
// stale), low_battery (true: latest battery below 20%), q (Unit code or van
// registration). Ordered by Unit code.
type FleetTelemetryFilter struct {
	Statuses    []string
	ZoneID      *uuid.UUID
	NeedsUpdate *bool
	LowBattery  *bool
	Query       string
	Limit       int
	Cursor      string
}

type telemetryRow struct {
	ID                 uuid.UUID  `gorm:"column:id;type:uuid;primaryKey"`
	CPOID              uuid.UUID  `gorm:"column:cpo_id;type:uuid"`
	UnitID             uuid.UUID  `gorm:"column:unit_id;type:uuid"`
	Source             string     `gorm:"column:source"`
	RecordedByUserID   *uuid.UUID `gorm:"column:recorded_by_user_id;type:uuid"`
	RecordedByDriverID *uuid.UUID `gorm:"column:recorded_by_driver_id;type:uuid"`
	ObservedAt         time.Time  `gorm:"column:observed_at"`
	RecordedAt         time.Time  `gorm:"column:recorded_at"`
	Latitude           *float64   `gorm:"column:latitude"`
	Longitude          *float64   `gorm:"column:longitude"`
	AccuracyMeters     *float64   `gorm:"column:accuracy_meters"`
	ZoneID             *uuid.UUID `gorm:"column:zone_id;type:uuid"`
	ZoneVersion        *int64     `gorm:"column:zone_version"`
	BatteryPercent     *float64   `gorm:"column:battery_percent"`
	BatteryKWH         *float64   `gorm:"column:battery_kwh"`
	BatteryCapacityKWH *float64   `gorm:"column:battery_capacity_kwh"`
	Note               *string    `gorm:"column:note"`
	ChargerWorking     *bool      `gorm:"column:charger_working"`
}

func (telemetryRow) TableName() string { return "cow_unit_telemetry" }

// telemetryInput is a validated reading. Exactly one of percent and kwh is
// set when hasBattery; the other is derived from the Unit's capacity.
type telemetryInput struct {
	observedAt  *time.Time
	hasPosition bool
	latitude    float64
	longitude   float64
	accuracy    *float64
	hasBattery  bool
	percent     *float64
	kwh         *float64
	note        *string
	// chargerWorking is only ever set for a Driver.
	chargerWorking *bool
}

// telemetryActor is who produced a reading.
type telemetryActor struct {
	source   string
	userID   *uuid.UUID
	driverID *uuid.UUID
}

// validateTelemetryRequest checks shape only; battery_kwh against capacity
// and observed_at against the Unit are checked in the transaction.
func validateTelemetryRequest(request TelemetryRequest) (telemetryInput, error) {
	input := telemetryInput{observedAt: request.ObservedAt}
	if request.Latitude != nil || request.Longitude != nil {
		if request.Latitude == nil || request.Longitude == nil || !validFloat(*request.Latitude) || !validFloat(*request.Longitude) {
			return telemetryInput{}, errTelemetryPosition
		}
		lat, lon := roundTo(*request.Latitude, 8), roundTo(*request.Longitude, 8)
		if lat < -90 || lat > 90 || lon < -180 || lon > 180 || (lat == 0 && lon == 0) {
			return telemetryInput{}, errTelemetryPosition
		}
		input.hasPosition, input.latitude, input.longitude = true, lat, lon
	}
	if request.AccuracyMeters != nil {
		if !input.hasPosition || !validFloat(*request.AccuracyMeters) {
			return telemetryInput{}, errTelemetryAccuracy
		}
		accuracy := roundTo(*request.AccuracyMeters, 1)
		if accuracy <= 0 || accuracy > maxAccuracyMeters {
			return telemetryInput{}, errTelemetryAccuracy
		}
		input.accuracy = &accuracy
	}
	switch {
	case request.BatteryPercent != nil && request.BatteryKWH != nil:
		return telemetryInput{}, errTelemetryBattery
	case request.BatteryPercent != nil:
		if !validFloat(*request.BatteryPercent) {
			return telemetryInput{}, errTelemetryBattery
		}
		percent := roundTo(*request.BatteryPercent, 2)
		if percent < 0 || percent > 100 {
			return telemetryInput{}, errTelemetryBattery
		}
		input.hasBattery, input.percent = true, &percent
	case request.BatteryKWH != nil:
		if !validFloat(*request.BatteryKWH) {
			return telemetryInput{}, errTelemetryBattery
		}
		kwh := roundTo(*request.BatteryKWH, 2)
		if kwh < 0 || kwh > maxBatteryKWH {
			return telemetryInput{}, errTelemetryBattery
		}
		input.hasBattery, input.kwh = true, &kwh
	}
	if !input.hasPosition && !input.hasBattery {
		return telemetryInput{}, errTelemetryEmpty
	}
	if note := strings.TrimSpace(request.Note); note != "" {
		if len(note) > maxNoteBytes || !utf8.ValidString(note) {
			return telemetryInput{}, errTelemetryNote
		}
		input.note = &note
	} else if request.Note != "" {
		return telemetryInput{}, errTelemetryNote
	}
	return input, nil
}

// observedAt resolves observed_at against the server clock.
func observedAt(value *time.Time, now time.Time) (time.Time, error) {
	if value == nil {
		return now, nil
	}
	at := value.UTC().Truncate(time.Microsecond)
	if at.After(now.Add(MaxFutureSkew)) || at.Before(now.Add(-MaxBackdate)) {
		return time.Time{}, errTelemetryObserved
	}
	return at, nil
}

// batteryLevels derives percent and kWh from one of them and the capacity.
func batteryLevels(input telemetryInput, capacity float64) (float64, float64, error) {
	if input.percent != nil {
		kwh := math.Min(roundTo(capacity**input.percent/100, 2), capacity)
		return *input.percent, kwh, nil
	}
	if *input.kwh > capacity {
		return 0, 0, errTelemetryKWH
	}
	return math.Min(roundTo(*input.kwh/capacity*100, 2), 100), *input.kwh, nil
}

// recordTelemetry writes one reading for a Unit inside tx. The caller holds
// the CPO lock. It is the single writer for every source.
func recordTelemetry(tx *gorm.DB, cpoID, unitID uuid.UUID, input telemetryInput, actor telemetryActor, now time.Time) (telemetryRow, error) {
	var units []unitRow
	if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("cpo_id = ? AND id = ?", cpoID, unitID).Find(&units).Error; err != nil {
		return telemetryRow{}, fmt.Errorf("lock unit: %w", err)
	}
	if len(units) != 1 {
		return telemetryRow{}, errUnitNotFound
	}
	unit := units[0]
	if unit.Status == StatusRetired {
		return telemetryRow{}, errUnitRetired
	}
	at, err := observedAt(input.observedAt, now)
	if err != nil {
		return telemetryRow{}, err
	}
	if at.Before(unit.CreatedAt) {
		return telemetryRow{}, errTelemetryBefore
	}
	row := telemetryRow{
		ID: uuid.New(), CPOID: cpoID, UnitID: unitID, Source: actor.source, RecordedByUserID: actor.userID,
		RecordedByDriverID: actor.driverID, ObservedAt: at, RecordedAt: now, Note: input.note, ChargerWorking: input.chargerWorking,
	}
	if input.hasPosition {
		lat, lon := input.latitude, input.longitude
		row.Latitude, row.Longitude, row.AccuracyMeters = &lat, &lon, input.accuracy
		var zones []zoneRow
		if err := tx.Where("cpo_id = ? AND status = ?", cpoID, StatusActive).Find(&zones).Error; err != nil {
			return telemetryRow{}, fmt.Errorf("load active zones: %w", err)
		}
		if zone, _, ok := pickZone(zones, lat, lon); ok {
			zoneID, version := zone.ID, zone.Version
			row.ZoneID, row.ZoneVersion = &zoneID, &version
		}
	}
	if input.hasBattery {
		percent, kwh, err := batteryLevels(input, unit.BatteryCapacityKWH)
		if err != nil {
			return telemetryRow{}, err
		}
		capacity := unit.BatteryCapacityKWH
		row.BatteryPercent, row.BatteryKWH, row.BatteryCapacityKWH = &percent, &kwh, &capacity
	}
	if err := tx.Create(&row).Error; err != nil {
		return telemetryRow{}, fmt.Errorf("write unit telemetry: %w", err)
	}
	return row, nil
}

func telemetryAuditDetails(row telemetryRow) models.JSONB {
	details := models.JSONB{
		"reading_id": row.ID.String(), "source": row.Source, "observed_at": row.ObservedAt,
		"has_position": row.Latitude != nil, "has_battery": row.BatteryPercent != nil, "zone_id": nil,
	}
	if row.ZoneID != nil {
		details["zone_id"] = row.ZoneID.String()
	}
	if row.BatteryPercent != nil {
		details["battery_percent"] = *row.BatteryPercent
	}
	return details
}

// zoneNames loads the names of the Zone versions the readings point at.
func zoneNames(database *gorm.DB, cpoID uuid.UUID, rows []telemetryRow) (map[uuid.UUID]map[int64]string, error) {
	result := map[uuid.UUID]map[int64]string{}
	ids := []uuid.UUID{}
	for _, row := range rows {
		if row.ZoneID != nil {
			ids = append(ids, *row.ZoneID)
		}
	}
	if len(ids) == 0 {
		return result, nil
	}
	var versions []zoneVersionRow
	if err := database.Select("zone_id", "version", "name").Where("cpo_id = ? AND zone_id IN ?", cpoID, ids).Find(&versions).Error; err != nil {
		return nil, fmt.Errorf("load zone versions: %w", err)
	}
	for _, version := range versions {
		if result[version.ZoneID] == nil {
			result[version.ZoneID] = map[int64]string{}
		}
		result[version.ZoneID][version.Version] = version.Name
	}
	return result, nil
}

func telemetryPosition(row telemetryRow, names map[uuid.UUID]map[int64]string) *TelemetryPosition {
	if row.Latitude == nil || row.Longitude == nil {
		return nil
	}
	position := &TelemetryPosition{Latitude: *row.Latitude, Longitude: *row.Longitude, AccuracyMeters: row.AccuracyMeters}
	if row.ZoneID != nil && row.ZoneVersion != nil {
		position.Zone = &TelemetryZone{ID: *row.ZoneID, Name: names[*row.ZoneID][*row.ZoneVersion], Version: *row.ZoneVersion}
	}
	return position
}

func telemetryBattery(row telemetryRow) *TelemetryBattery {
	if row.BatteryPercent == nil || row.BatteryKWH == nil || row.BatteryCapacityKWH == nil {
		return nil
	}
	return &TelemetryBattery{Percent: *row.BatteryPercent, KWH: *row.BatteryKWH, CapacityKWH: *row.BatteryCapacityKWH}
}

func telemetryReadingView(row telemetryRow, names map[uuid.UUID]map[int64]string) TelemetryReadingView {
	return TelemetryReadingView{
		ID: row.ID, UnitID: row.UnitID, Source: row.Source, RecordedByUserID: row.RecordedByUserID, RecordedByDriverID: row.RecordedByDriverID,
		ObservedAt: row.ObservedAt, RecordedAt: row.RecordedAt, Position: telemetryPosition(row, names), Battery: telemetryBattery(row), Note: row.Note, ChargerWorking: row.ChargerWorking,
	}
}

func ageSeconds(observed, now time.Time) int64 {
	if observed.After(now) {
		return 0
	}
	return int64(now.Sub(observed) / time.Second)
}

func isStale(observed, now time.Time) bool { return now.Sub(observed) > StaleAfter }

// latestTelemetry returns, per Unit, the newest reading with a position and
// the newest reading with a battery level (either may be missing). It does
// no authorization of its own.
func latestTelemetry(database *gorm.DB, cpoID uuid.UUID, unitIDs []uuid.UUID) (map[uuid.UUID]telemetryRow, map[uuid.UUID]telemetryRow, error) {
	positions, err := latestReadingsWith(database, cpoID, unitIDs, "latitude")
	if err != nil {
		return nil, nil, err
	}
	batteries, err := latestReadingsWith(database, cpoID, unitIDs, "battery_percent")
	if err != nil {
		return nil, nil, err
	}
	return positions, batteries, nil
}

// latestReadingsWith returns, per Unit, the newest reading whose column (a
// fixed column name, never caller input) is set. It does no authorization of
// its own.
func latestReadingsWith(database *gorm.DB, cpoID uuid.UUID, unitIDs []uuid.UUID, column string) (map[uuid.UUID]telemetryRow, error) {
	result := map[uuid.UUID]telemetryRow{}
	if len(unitIDs) == 0 {
		return result, nil
	}
	var rows []telemetryRow
	if err := database.Raw(`SELECT DISTINCT ON (unit_id) * FROM cow_unit_telemetry
        WHERE cpo_id = ? AND unit_id IN ? AND `+column+` IS NOT NULL
        ORDER BY unit_id, observed_at DESC, id DESC`, cpoID, unitIDs).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load latest unit telemetry: %w", err)
	}
	for _, row := range rows {
		result[row.UnitID] = row
	}
	return result, nil
}

// unitTelemetryViews builds the latest view of each Unit, in the given order.
func unitTelemetryViews(database *gorm.DB, cpoID uuid.UUID, units []unitRow, now time.Time) ([]UnitTelemetryView, error) {
	views := make([]UnitTelemetryView, 0, len(units))
	if len(units) == 0 {
		return views, nil
	}
	ids, zoneIDs := make([]uuid.UUID, 0, len(units)), []uuid.UUID{}
	for _, unit := range units {
		ids = append(ids, unit.ID)
		if unit.ZoneID != nil {
			zoneIDs = append(zoneIDs, *unit.ZoneID)
		}
	}
	positions, batteries, err := latestTelemetry(database, cpoID, ids)
	if err != nil {
		return nil, err
	}
	all := make([]telemetryRow, 0, len(positions))
	for _, row := range positions {
		all = append(all, row)
	}
	names, err := zoneNames(database, cpoID, all)
	if err != nil {
		return nil, err
	}
	zoneByID := map[uuid.UUID]zoneRow{}
	if len(zoneIDs) > 0 {
		var zones []zoneRow
		if err := database.Where("cpo_id = ? AND id IN ?", cpoID, zoneIDs).Find(&zones).Error; err != nil {
			return nil, fmt.Errorf("load unit zones: %w", err)
		}
		for _, zone := range zones {
			zoneByID[zone.ID] = zone
		}
	}
	for _, unit := range units {
		view := UnitTelemetryView{
			UnitID: unit.ID, UnitCode: unit.Code, UnitStatus: unit.Status,
			StaleAfterSeconds: int64(StaleAfter / time.Second), LowBatteryPercent: LowBatteryPercent,
		}
		var assigned *zoneRow
		if unit.ZoneID != nil {
			if zone, ok := zoneByID[*unit.ZoneID]; ok {
				assigned = &zone
				mode := ""
				if unit.OperatingMode != nil {
					mode = *unit.OperatingMode
				}
				view.AssignedZone = &TelemetryUnitZone{ID: zone.ID, Name: zone.Name, Status: zone.Status, OperatingMode: mode}
			}
		}
		if row, ok := positions[unit.ID]; ok {
			latest := &LatestPosition{
				TelemetryPosition: *telemetryPosition(row, names), ReadingID: row.ID, Source: row.Source, ObservedAt: row.ObservedAt,
				AgeSeconds: ageSeconds(row.ObservedAt, now), Stale: isStale(row.ObservedAt, now),
			}
			if assigned != nil {
				distance := DistanceKM(latest.Latitude, latest.Longitude, assigned.CenterLatitude, assigned.CenterLongitude)
				inside := distance*1000 <= float64(assigned.RadiusMeters)
				rounded := roundTo(distance, 3)
				latest.InsideAssignedZone, latest.AssignedZoneDistanceKM = &inside, &rounded
			}
			view.Position = latest
		}
		if row, ok := batteries[unit.ID]; ok {
			battery := telemetryBattery(row)
			view.Battery = &LatestBattery{
				TelemetryBattery: *battery, ReadingID: row.ID, Source: row.Source, ObservedAt: row.ObservedAt,
				AgeSeconds: ageSeconds(row.ObservedAt, now), Stale: isStale(row.ObservedAt, now), Low: battery.Percent < LowBatteryPercent,
			}
		}
		view.NeedsUpdate = view.Position == nil || view.Position.Stale || view.Battery == nil || view.Battery.Stale
		views = append(views, view)
	}
	return views, nil
}

// RecordUnitTelemetry saves one staff-entered position and/or battery reading
// for a Unit (cow.fleet.maintenance). The Unit may be ACTIVE or MAINTENANCE,
// not RETIRED. Returns the saved reading; read GetUnitTelemetry for the latest
// view (a back-dated reading may not become the latest).
func (service *Service) RecordUnitTelemetry(ctx context.Context, principal auth.Principal, unitID uuid.UUID, request TelemetryRequest) (TelemetryReadingView, error) {
	ctx = requireContext(ctx)
	input, err := validateTelemetryRequest(request)
	if err != nil {
		return TelemetryReadingView{}, err
	}
	var result TelemetryReadingView
	err = service.write(ctx, principal, cpopermissions.CowFleetMaintenance, func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error {
		actor := principal.UserID
		row, err := recordTelemetry(tx, cpoID, unitID, input, telemetryActor{source: SourceManualOperator, userID: &actor}, now)
		if err != nil {
			return err
		}
		if err := writeAudit(tx, cpoID, principal.UserID, auditTelemetry, auditUnit, unitID, telemetryAuditDetails(row), now); err != nil {
			return err
		}
		names, err := zoneNames(tx, cpoID, []telemetryRow{row})
		if err != nil {
			return err
		}
		result = telemetryReadingView(row, names)
		return nil
	})
	return result, err
}

// GetUnitTelemetry returns the latest position and battery of one Unit,
// including RETIRED Units (cow.fleet.read).
func (service *Service) GetUnitTelemetry(ctx context.Context, principal auth.Principal, unitID uuid.UUID) (UnitTelemetryView, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowFleetRead)
	if err != nil {
		return UnitTelemetryView{}, err
	}
	database := service.database.WithContext(ctx)
	var units []unitRow
	if err := database.Where("cpo_id = ? AND id = ?", cpoID, unitID).Find(&units).Error; err != nil {
		return UnitTelemetryView{}, fmt.Errorf("load unit: %w", err)
	}
	if len(units) != 1 {
		return UnitTelemetryView{}, errUnitNotFound
	}
	views, err := unitTelemetryViews(database, cpoID, units, service.now())
	if err != nil {
		return UnitTelemetryView{}, err
	}
	return views[0], nil
}

// ListUnitTelemetryHistory pages one Unit's readings, newest observed first
// (cow.fleet.read).
func (service *Service) ListUnitTelemetryHistory(ctx context.Context, principal auth.Principal, unitID uuid.UUID, filter TelemetryHistoryFilter) (TelemetryHistoryPage, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowFleetRead)
	if err != nil {
		return TelemetryHistoryPage{}, err
	}
	size, err := pageLimit(filter.Limit)
	if err != nil {
		return TelemetryHistoryPage{}, err
	}
	if filter.Kind != "" && filter.Kind != KindPosition && filter.Kind != KindBattery {
		return TelemetryHistoryPage{}, errTelemetryKind
	}
	if filter.From != nil && filter.To != nil && !filter.From.Before(*filter.To) {
		return TelemetryHistoryPage{}, errTelemetryRange
	}
	at, id, hasCursor, err := decodeCursor(filter.Cursor)
	if err != nil {
		return TelemetryHistoryPage{}, err
	}
	database := service.database.WithContext(ctx)
	var count int64
	if err := database.Model(&unitRow{}).Where("cpo_id = ? AND id = ?", cpoID, unitID).Count(&count).Error; err != nil {
		return TelemetryHistoryPage{}, fmt.Errorf("load unit: %w", err)
	}
	if count != 1 {
		return TelemetryHistoryPage{}, errUnitNotFound
	}
	query := database.Where("cpo_id = ? AND unit_id = ?", cpoID, unitID)
	switch filter.Kind {
	case KindPosition:
		query = query.Where("latitude IS NOT NULL")
	case KindBattery:
		query = query.Where("battery_percent IS NOT NULL")
	}
	if filter.From != nil {
		query = query.Where("observed_at >= ?", filter.From.UTC())
	}
	if filter.To != nil {
		query = query.Where("observed_at < ?", filter.To.UTC())
	}
	if hasCursor {
		query = query.Where("(observed_at, id) < (?, ?)", at, id)
	}
	var rows []telemetryRow
	if err := query.Order("observed_at DESC, id DESC").Limit(size + 1).Find(&rows).Error; err != nil {
		return TelemetryHistoryPage{}, fmt.Errorf("list unit telemetry: %w", err)
	}
	page := TelemetryHistoryPage{Items: make([]TelemetryReadingView, 0, len(rows))}
	if len(rows) > size {
		rows = rows[:size]
		page.NextCursor = encodeCursor(rows[size-1].ObservedAt, rows[size-1].ID)
	}
	names, err := zoneNames(database, cpoID, rows)
	if err != nil {
		return TelemetryHistoryPage{}, err
	}
	for _, row := range rows {
		page.Items = append(page.Items, telemetryReadingView(row, names))
	}
	return page, nil
}

// Fleet board cursors are base64url("c<unit code>|<uuid>").
func encodeCodeCursor(code string, id uuid.UUID) *string {
	value := base64.RawURLEncoding.EncodeToString([]byte("c" + code + "|" + id.String()))
	return &value
}

func decodeCodeCursor(value string) (string, uuid.UUID, bool, error) {
	if value == "" {
		return "", uuid.Nil, false, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || len(raw) < 2 || raw[0] != 'c' {
		return "", uuid.Nil, false, errCursor
	}
	parts := strings.SplitN(string(raw[1:]), "|", 2)
	if len(parts) != 2 || !unitCodePattern.MatchString(parts[0]) {
		return "", uuid.Nil, false, errCursor
	}
	id, err := uuid.Parse(parts[1])
	if err != nil {
		return "", uuid.Nil, false, errCursor
	}
	return parts[0], id, true, nil
}

// ListFleetTelemetry pages the latest position and battery of the CPO's Units
// for a fleet board, ordered by Unit code (cow.fleet.read).
func (service *Service) ListFleetTelemetry(ctx context.Context, principal auth.Principal, filter FleetTelemetryFilter) (FleetTelemetryPage, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowFleetRead)
	if err != nil {
		return FleetTelemetryPage{}, err
	}
	size, err := pageLimit(filter.Limit)
	if err != nil {
		return FleetTelemetryPage{}, err
	}
	statuses := filter.Statuses
	if len(statuses) == 0 {
		statuses = []string{StatusActive, StatusMaintenance}
	}
	for _, status := range statuses {
		if status != StatusActive && status != StatusMaintenance && status != StatusRetired {
			return FleetTelemetryPage{}, apiError(http.StatusBadRequest, "invalid_status", "status must be ACTIVE, MAINTENANCE or RETIRED.")
		}
	}
	search, err := normalizeQuery(filter.Query)
	if err != nil {
		return FleetTelemetryPage{}, err
	}
	afterCode, afterID, hasCursor, err := decodeCodeCursor(filter.Cursor)
	if err != nil {
		return FleetTelemetryPage{}, err
	}
	now := service.now()
	staleBefore := now.Add(-StaleAfter)
	database := service.database.WithContext(ctx)
	query := database.Table("cow_units u").Select("u.*").Where("u.cpo_id = ? AND u.status IN ?", cpoID, statuses)
	if filter.ZoneID != nil {
		query = query.Where("u.zone_id = ?", *filter.ZoneID)
	}
	if search != "" {
		query = query.Joins("JOIN cow_service_vehicles v ON v.cpo_id = u.cpo_id AND v.id = u.vehicle_id").
			Where("(lower(u.code) LIKE ? OR lower(v.registration_number) LIKE ?)", likePattern(search), likePattern(NormalizeRegistration(search)))
	}
	if filter.NeedsUpdate != nil || filter.LowBattery != nil {
		query = query.
			Joins(`LEFT JOIN LATERAL (SELECT t.observed_at FROM cow_unit_telemetry t WHERE t.cpo_id = u.cpo_id AND t.unit_id = u.id
                AND t.latitude IS NOT NULL ORDER BY t.observed_at DESC, t.id DESC LIMIT 1) lp ON true`).
			Joins(`LEFT JOIN LATERAL (SELECT t.observed_at, t.battery_percent FROM cow_unit_telemetry t WHERE t.cpo_id = u.cpo_id AND t.unit_id = u.id
                AND t.battery_percent IS NOT NULL ORDER BY t.observed_at DESC, t.id DESC LIMIT 1) lb ON true`)
		needs := "(lp.observed_at IS NULL OR lp.observed_at < ? OR lb.observed_at IS NULL OR lb.observed_at < ?)"
		if filter.NeedsUpdate != nil {
			if *filter.NeedsUpdate {
				query = query.Where(needs, staleBefore, staleBefore)
			} else {
				query = query.Where("NOT "+needs, staleBefore, staleBefore)
			}
		}
		if filter.LowBattery != nil {
			if *filter.LowBattery {
				query = query.Where("lb.battery_percent < ?", LowBatteryPercent)
			} else {
				query = query.Where("(lb.battery_percent IS NULL OR lb.battery_percent >= ?)", LowBatteryPercent)
			}
		}
	}
	if hasCursor {
		query = query.Where("(u.code, u.id) > (?, ?)", afterCode, afterID)
	}
	var rows []unitRow
	if err := query.Order("u.code ASC, u.id ASC").Limit(size + 1).Scan(&rows).Error; err != nil {
		return FleetTelemetryPage{}, fmt.Errorf("list fleet telemetry: %w", err)
	}
	page := FleetTelemetryPage{}
	if len(rows) > size {
		rows = rows[:size]
		page.NextCursor = encodeCodeCursor(rows[size-1].Code, rows[size-1].ID)
	}
	page.Items, err = unitTelemetryViews(database, cpoID, rows, now)
	if err != nil {
		return FleetTelemetryPage{}, err
	}
	return page, nil
}
