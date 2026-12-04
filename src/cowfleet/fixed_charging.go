package cowfleet

import (
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Reasons a CoW Unit cannot take a new FIXED (walk-up) charging start. They
// are stable codes shown to customers as chargeability reasons.
const (
	FixedReasonUnitNotActive      = "UNIT_NOT_ACTIVE"
	FixedReasonUnitNotFixed       = "UNIT_NOT_IN_FIXED_MODE"
	FixedReasonZoneNotActive      = "ZONE_NOT_ACTIVE"
	FixedReasonNoDriverAssigned   = "NO_DRIVER_ASSIGNED"
	FixedReasonDriverNotOnDuty    = "DRIVER_NOT_ON_DUTY"
	FixedReasonPositionMissing    = "UNIT_POSITION_MISSING"
	FixedReasonPositionStale      = "UNIT_POSITION_STALE"
	FixedReasonUnitOutsideZone    = "UNIT_OUTSIDE_ZONE"
	fixedChargingStatusRetired    = "RETIRED"
	fixedChargingDriverStatusLive = "ACTIVE"
)

// FixedChargingPosition is the Unit's latest GPS reading used for a start.
type FixedChargingPosition struct {
	ReadingID      uuid.UUID `json:"reading_id"`
	Latitude       float64   `json:"latitude"`
	Longitude      float64   `json:"longitude"`
	AccuracyMeters *float64  `json:"accuracy_meters,omitempty"`
	ObservedAt     time.Time `json:"observed_at"`
	// ZoneDistanceKM and InsideZone are against the Unit's assigned Zone
	// (nil when the Unit has no Zone).
	ZoneDistanceKM *float64 `json:"zone_distance_km,omitempty"`
	InsideZone     *bool    `json:"inside_zone,omitempty"`
	Stale          bool     `json:"stale"`
}

// FixedChargingSite is a live Unit whose MOBILE charger a customer may try
// to charge on in FIXED mode. Ready is true only when every rule holds;
// otherwise Reason is one of the FixedReason* codes. Zone fields are set
// whenever the Unit is assigned to a Zone.
type FixedChargingSite struct {
	UnitID      uuid.UUID
	UnitCode    string
	ChargerID   uuid.UUID
	ZoneID      *uuid.UUID
	ZoneName    string
	ZoneState   string
	ZoneVersion int64
	DriverID    *uuid.UUID
	Position    *FixedChargingPosition
	Ready       bool
	Reason      string
}

// FixedChargingSiteForCharger is internal machinery (no permission check) for
// the customer CoW Fixed charging start. It finds the live (not RETIRED) Unit
// holding the charger and checks, in this order: Unit ACTIVE; assigned to a
// Zone in FIXED mode; Zone ACTIVE; a live Driver assignment; that Driver's
// account and roster ACTIVE with an open, unexpired duty shift; the Unit's
// latest position present, not older than StaleAfter, and inside the Zone.
// found is false when the charger is not in a live Unit.
//
// With lock=true the Unit, Zone, assignment, Driver account, roster row and
// duty session are read FOR SHARE, so a start cannot commit across an
// unassign, a retire, a duty end or a suspension. Callers that lock must
// already hold the CPO row (every CoW writer locks the CPO row first).
func FixedChargingSiteForCharger(tx *gorm.DB, cpoID, chargerID uuid.UUID, now time.Time, lock bool) (FixedChargingSite, bool, error) {
	share := ""
	if lock {
		share = " FOR SHARE"
	}
	var units []unitRow
	if err := tx.Raw(`SELECT * FROM cow_units WHERE cpo_id = ? AND charger_id = ? AND status <> ?`+share,
		cpoID, chargerID, fixedChargingStatusRetired).Scan(&units).Error; err != nil {
		return FixedChargingSite{}, false, fmt.Errorf("load CoW unit for charger: %w", err)
	}
	if len(units) != 1 {
		return FixedChargingSite{}, false, nil
	}
	unit := units[0]
	site := FixedChargingSite{UnitID: unit.ID, UnitCode: unit.Code, ChargerID: unit.ChargerID, ZoneID: unit.ZoneID}
	var zone *zoneRow
	if unit.ZoneID != nil {
		var zones []zoneRow
		if err := tx.Raw(`SELECT * FROM cow_zones WHERE cpo_id = ? AND id = ?`+share, cpoID, *unit.ZoneID).Scan(&zones).Error; err != nil {
			return FixedChargingSite{}, false, fmt.Errorf("load CoW zone: %w", err)
		}
		if len(zones) == 1 {
			zone = &zones[0]
			site.ZoneName, site.ZoneState, site.ZoneVersion = zone.Name, zone.State, zone.Version
		}
	}
	var readings []telemetryRow
	if err := tx.Raw(`SELECT * FROM cow_unit_telemetry WHERE cpo_id = ? AND unit_id = ? AND latitude IS NOT NULL
        ORDER BY observed_at DESC, id DESC LIMIT 1`, cpoID, unit.ID).Scan(&readings).Error; err != nil {
		return FixedChargingSite{}, false, fmt.Errorf("load unit position: %w", err)
	}
	if len(readings) == 1 && readings[0].Latitude != nil && readings[0].Longitude != nil {
		reading := readings[0]
		site.Position = &FixedChargingPosition{ReadingID: reading.ID, Latitude: *reading.Latitude, Longitude: *reading.Longitude,
			AccuracyMeters: reading.AccuracyMeters, ObservedAt: reading.ObservedAt.UTC(), Stale: isStale(reading.ObservedAt, now)}
		if zone != nil {
			distance := DistanceKM(*reading.Latitude, *reading.Longitude, zone.CenterLatitude, zone.CenterLongitude)
			rounded, inside := roundTo(distance, 3), distance*1000 <= float64(zone.RadiusMeters)
			site.Position.ZoneDistanceKM, site.Position.InsideZone = &rounded, &inside
		}
	}
	fail := func(reason string) (FixedChargingSite, bool, error) {
		site.Ready, site.Reason = false, reason
		return site, true, nil
	}
	if unit.Status != StatusActive {
		return fail(FixedReasonUnitNotActive)
	}
	if unit.ZoneID == nil || unit.OperatingMode == nil || *unit.OperatingMode != ModeFixed {
		return fail(FixedReasonUnitNotFixed)
	}
	if zone == nil || zone.Status != StatusActive {
		return fail(FixedReasonZoneNotActive)
	}
	var drivers []uuid.UUID
	if err := tx.Raw(`SELECT driver_id FROM cow_unit_driver_assignments WHERE cpo_id = ? AND unit_id = ? AND ended_at IS NULL`+share,
		cpoID, unit.ID).Scan(&drivers).Error; err != nil {
		return FixedChargingSite{}, false, fmt.Errorf("load unit driver assignment: %w", err)
	}
	if len(drivers) != 1 {
		return fail(FixedReasonNoDriverAssigned)
	}
	driverID := drivers[0]
	site.DriverID = &driverID
	onDuty, err := fixedChargingDriverOnDuty(tx, cpoID, driverID, now, share)
	if err != nil {
		return FixedChargingSite{}, false, err
	}
	if !onDuty {
		return fail(FixedReasonDriverNotOnDuty)
	}
	if site.Position == nil {
		return fail(FixedReasonPositionMissing)
	}
	if site.Position.Stale {
		return fail(FixedReasonPositionStale)
	}
	if !*site.Position.InsideZone {
		return fail(FixedReasonUnitOutsideZone)
	}
	site.Ready = true
	return site, true, nil
}

func fixedChargingDriverOnDuty(tx *gorm.DB, cpoID, driverID uuid.UUID, now time.Time, share string) (bool, error) {
	var accounts []string
	if err := tx.Raw(`SELECT status FROM cow_driver_accounts WHERE cpo_id = ? AND id = ?`+share, cpoID, driverID).Scan(&accounts).Error; err != nil {
		return false, fmt.Errorf("load driver account: %w", err)
	}
	if len(accounts) != 1 || accounts[0] != fixedChargingDriverStatusLive {
		return false, nil
	}
	var roster []string
	if err := tx.Raw(`SELECT status FROM cow_driver_workforce WHERE cpo_id = ? AND driver_id = ?`+share, cpoID, driverID).Scan(&roster).Error; err != nil {
		return false, fmt.Errorf("load driver roster: %w", err)
	}
	if len(roster) != 1 || roster[0] != fixedChargingDriverStatusLive {
		return false, nil
	}
	var shifts []uuid.UUID
	if err := tx.Raw(`SELECT id FROM cow_driver_duty_sessions WHERE cpo_id = ? AND driver_id = ? AND ended_at IS NULL AND max_end_at > ?`+share,
		cpoID, driverID, now).Scan(&shifts).Error; err != nil {
		return false, fmt.Errorf("load driver duty session: %w", err)
	}
	return len(shifts) == 1, nil
}
