package cowfleet

import (
	"context"
	"fmt"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowpricing"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/liveops"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// BoardReasonOutsideZone is the one "not ready" reason of a FIXED van that a
// ROAMING van never has. Every other reason on the boards is a RoamingReason*
// code, for both modes.
const BoardReasonOutsideZone = "outside_zone"

// fixedBoardReasons puts the FIXED start gate's codes in the boards' words.
var fixedBoardReasons = map[string]string{
	FixedReasonUnitNotActive: RoamingReasonUnitNotActive, FixedReasonZoneNotActive: RoamingReasonZoneNotActive,
	FixedReasonNoDriverAssigned: RoamingReasonNoDriver, FixedReasonDriverNotOnDuty: RoamingReasonDriverNotOnShift,
	FixedReasonPositionMissing: RoamingReasonPositionMissing, FixedReasonPositionStale: RoamingReasonPositionStale,
	FixedReasonUnitOutsideZone: BoardReasonOutsideZone,
}

// BoardDriver is the Driver a van is assigned to now. The shift fields are
// nil when the Driver is not on duty (on_shift.go's rule).
type BoardDriver struct {
	ID          uuid.UUID
	Name        string
	Phone       *string
	OnDutySince *time.Time
	AutoEndAt   *time.Time
}

// BoardPosition is the van's latest GPS reading.
type BoardPosition struct {
	Latitude   float64   `json:"latitude"`
	Longitude  float64   `json:"longitude"`
	ObservedAt time.Time `json:"observed_at"`
	AgeSeconds int64     `json:"age_seconds"`
	Stale      bool      `json:"stale"`
	InsideZone *bool     `json:"inside_zone"`
}

// BoardBattery is the van battery's latest reading.
type BoardBattery struct {
	Percent    float64   `json:"percent"`
	KWH        *float64  `json:"kwh"`
	ObservedAt time.Time `json:"observed_at"`
	AgeSeconds int64     `json:"age_seconds"`
	Stale      bool      `json:"stale"`
	Low        bool      `json:"low"`
}

// BoardCharger is the van's charger: ConnectionState is ONLINE, OFFLINE or
// UNKNOWN, Freshness how much to trust it.
type BoardCharger struct {
	ID              uuid.UUID `json:"id"`
	ChargerID       string    `json:"charger_id"`
	ConnectionState string    `json:"connection_state"`
	Freshness       string    `json:"connection_freshness"`
}

// BoardVan is one non-retired Unit with everything the boards need except
// its van booking. Reason is empty when a customer could use the van now
// (Ready), and one of the RoamingReason* codes or BoardReasonOutsideZone
// otherwise.
type BoardVan struct {
	UnitID       uuid.UUID
	Code         string
	Status       string
	StatusReason *string
	Registration string
	ZoneID       *uuid.UUID
	ZoneName     string
	Mode         string
	Driver       *BoardDriver
	Position     *BoardPosition
	Battery      *BoardBattery
	Charger      BoardCharger
	Session      *FixedDutySession
	Ready        bool
	Reason       string
}

// BoardVans loads the CPO's whole fleet, ordered by Unit code, with a number
// of queries that depends on the Zones with ROAMING vans and never on the
// number of vans. It does no authorization: the caller does.
//
// ROAMING vans are judged by RoamingVans itself, asked with the chargers'
// own connector types so that the customer's car never decides. FIXED vans
// follow FixedChargingSiteForCharger's checks in the same order, read in
// bulk; a test holds the two together.
func (service *Service) BoardVans(ctx context.Context, cpoID uuid.UUID, now time.Time) ([]BoardVan, error) {
	database := service.database.WithContext(requireContext(ctx))
	var units []unitRow
	if err := database.Where("cpo_id = ? AND status <> ?", cpoID, StatusRetired).Order("code, id").Find(&units).Error; err != nil {
		return nil, fmt.Errorf("load board units: %w", err)
	}
	vans := make([]BoardVan, 0, len(units))
	if len(units) == 0 {
		return vans, nil
	}
	unitIDs, chargerIDs, vehicleIDs, zoneIDs := []uuid.UUID{}, []uuid.UUID{}, []uuid.UUID{}, []uuid.UUID{}
	for _, unit := range units {
		unitIDs, chargerIDs, vehicleIDs = append(unitIDs, unit.ID), append(chargerIDs, unit.ChargerID), append(vehicleIDs, unit.VehicleID)
		if unit.ZoneID != nil {
			zoneIDs = append(zoneIDs, *unit.ZoneID)
		}
	}
	zones, err := boardZones(database, cpoID, zoneIDs)
	if err != nil {
		return nil, err
	}
	registrations, err := boardRegistrations(database, cpoID, vehicleIDs)
	if err != nil {
		return nil, err
	}
	drivers, err := boardDrivers(database, cpoID, unitIDs, now)
	if err != nil {
		return nil, err
	}
	positions, batteries, err := latestTelemetry(database, cpoID, unitIDs)
	if err != nil {
		return nil, err
	}
	chargers, err := service.boardChargers(ctx, database, cpoID, chargerIDs)
	if err != nil {
		return nil, err
	}
	sessions, err := fixedDutySessions(database, cpoID, chargerIDs)
	if err != nil {
		return nil, err
	}
	roaming, err := boardRoaming(database, cpoID, units, now)
	if err != nil {
		return nil, err
	}
	for _, unit := range units {
		van := BoardVan{UnitID: unit.ID, Code: unit.Code, Status: unit.Status, StatusReason: unit.StatusReason,
			Registration: registrations[unit.VehicleID], ZoneID: unit.ZoneID, Charger: chargers[unit.ChargerID]}
		if unit.OperatingMode != nil {
			van.Mode = *unit.OperatingMode
		}
		var zone *zoneRow
		if unit.ZoneID != nil {
			if row, ok := zones[*unit.ZoneID]; ok {
				zone, van.ZoneName = &row, row.Name
			}
		}
		if driver, ok := drivers[unit.ID]; ok {
			van.Driver = &driver
		}
		if row, ok := positions[unit.ID]; ok && row.Latitude != nil && row.Longitude != nil {
			van.Position = &BoardPosition{Latitude: *row.Latitude, Longitude: *row.Longitude, ObservedAt: row.ObservedAt.UTC(),
				AgeSeconds: ageSeconds(row.ObservedAt, now), Stale: isStale(row.ObservedAt, now)}
			if zone != nil {
				inside := insideZone(*zone, *row.Latitude, *row.Longitude)
				van.Position.InsideZone = &inside
			}
		}
		if row, ok := batteries[unit.ID]; ok && row.BatteryPercent != nil {
			van.Battery = &BoardBattery{Percent: *row.BatteryPercent, KWH: row.BatteryKWH, ObservedAt: row.ObservedAt.UTC(),
				AgeSeconds: ageSeconds(row.ObservedAt, now), Stale: isStale(row.ObservedAt, now), Low: *row.BatteryPercent < LowBatteryPercent}
		}
		if session, ok := sessions[unit.ChargerID]; ok {
			van.Session = &session
		}
		if judged, ok := roaming[unit.ID]; ok {
			van.Ready, van.Reason = judged.Eligible, judged.Reason
		} else {
			van.Reason = fixedBoardReasons[fixedBoardReason(van, zone)]
			van.Ready = van.Reason == ""
		}
		vans = append(vans, van)
	}
	return vans, nil
}

// fixedBoardReason is FixedChargingSiteForCharger's check order on loaded
// facts; "" is ready. A van with no Zone answers the Zone reason.
func fixedBoardReason(van BoardVan, zone *zoneRow) string {
	switch {
	case van.Status != StatusActive:
		return FixedReasonUnitNotActive
	case zone == nil || zone.Status != StatusActive:
		return FixedReasonZoneNotActive
	case van.Driver == nil:
		return FixedReasonNoDriverAssigned
	case van.Driver.OnDutySince == nil:
		return FixedReasonDriverNotOnDuty
	case van.Position == nil:
		return FixedReasonPositionMissing
	case van.Position.Stale:
		return FixedReasonPositionStale
	case van.Position.InsideZone == nil || !*van.Position.InsideZone:
		return FixedReasonUnitOutsideZone
	}
	return ""
}

func boardZones(database *gorm.DB, cpoID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]zoneRow, error) {
	result := map[uuid.UUID]zoneRow{}
	if len(ids) == 0 {
		return result, nil
	}
	var rows []zoneRow
	if err := database.Where("cpo_id = ? AND id IN ?", cpoID, ids).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load board zones: %w", err)
	}
	for _, row := range rows {
		result[row.ID] = row
	}
	return result, nil
}

func boardRegistrations(database *gorm.DB, cpoID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	var rows []struct {
		ID                 uuid.UUID `gorm:"column:id"`
		RegistrationNumber string    `gorm:"column:registration_number"`
	}
	if err := database.Raw(`SELECT id, registration_number FROM cow_service_vehicles WHERE cpo_id = ? AND id IN ?`, cpoID, ids).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load board vehicles: %w", err)
	}
	result := map[uuid.UUID]string{}
	for _, row := range rows {
		result[row.ID] = row.RegistrationNumber
	}
	return result, nil
}

// boardDrivers returns each Unit's assigned Driver; the shift is set only
// when the whole on-shift rule holds. The phone falls back to the retired
// application's, like the booking board.
func boardDrivers(database *gorm.DB, cpoID uuid.UUID, unitIDs []uuid.UUID, now time.Time) (map[uuid.UUID]BoardDriver, error) {
	var rows []struct {
		UnitID    uuid.UUID  `gorm:"column:unit_id"`
		DriverID  uuid.UUID  `gorm:"column:driver_id"`
		FullName  string     `gorm:"column:full_name"`
		Phone     *string    `gorm:"column:phone"`
		StartedAt *time.Time `gorm:"column:started_at"`
		MaxEndAt  *time.Time `gorm:"column:max_end_at"`
	}
	if err := database.Raw(`SELECT a.unit_id, a.driver_id, d.full_name, COALESCE(NULLIF(btrim(d.phone), ''), app.phone) AS phone, s.started_at, s.max_end_at
        FROM cow_unit_driver_assignments a
        JOIN cow_driver_accounts d ON d.cpo_id = a.cpo_id AND d.id = a.driver_id
        LEFT JOIN LATERAL (SELECT phone FROM cow_driver_applications
            WHERE cpo_id = a.cpo_id AND driver_id = a.driver_id ORDER BY attempt_no DESC LIMIT 1) app ON true
        LEFT JOIN cow_driver_workforce w ON w.cpo_id = a.cpo_id AND w.driver_id = a.driver_id
        LEFT JOIN cow_driver_duty_sessions s ON s.cpo_id = a.cpo_id AND s.driver_id = a.driver_id AND `+openShiftSQL("s.")+`
            AND d.status = ? AND w.status = ?
        WHERE a.cpo_id = ? AND a.unit_id IN ? AND a.ended_at IS NULL`, now, StatusActive, StatusActive, cpoID, unitIDs).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load board drivers: %w", err)
	}
	result := map[uuid.UUID]BoardDriver{}
	for _, row := range rows {
		driver := BoardDriver{ID: row.DriverID, Name: row.FullName, Phone: row.Phone}
		if row.StartedAt != nil && row.MaxEndAt != nil {
			since, until := row.StartedAt.UTC(), row.MaxEndAt.UTC()
			driver.OnDutySince, driver.AutoEndAt = &since, &until
		}
		result[row.UnitID] = driver
	}
	return result, nil
}

func (service *Service) boardChargers(ctx context.Context, database *gorm.DB, cpoID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]BoardCharger, error) {
	var rows []struct {
		ID        uuid.UUID `gorm:"column:id"`
		ChargerID string    `gorm:"column:charger_id"`
	}
	if err := database.Raw(`SELECT id, charger_id FROM chargers WHERE cpo_id = ? AND id IN ?`, cpoID, ids).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load board chargers: %w", err)
	}
	details := map[uuid.UUID]liveops.ChargerDetail{}
	if service.live != nil {
		var err error
		if details, err = service.live.GetChargerDetails(requireContext(ctx), cpoID, ids); err != nil {
			return nil, fmt.Errorf("load board charger state: %w", err)
		}
	}
	result := map[uuid.UUID]BoardCharger{}
	for _, row := range rows {
		charger := BoardCharger{ID: row.ID, ChargerID: row.ChargerID, ConnectionState: "UNKNOWN", Freshness: liveops.FreshnessUnknown}
		if live, ok := details[row.ID]; ok && live.Charger.ConnectionState != "" {
			charger.ConnectionState, charger.Freshness = live.Charger.ConnectionState, live.Charger.ConnectionFreshness
		}
		result[row.ID] = charger
	}
	return result, nil
}

// boardRoaming asks RoamingVans once per Zone that has ROAMING vans.
func boardRoaming(database *gorm.DB, cpoID uuid.UUID, units []unitRow, now time.Time) (map[uuid.UUID]RoamingVan, error) {
	result := map[uuid.UUID]RoamingVan{}
	zoneIDs, chargerIDs, seen := []uuid.UUID{}, []uuid.UUID{}, map[uuid.UUID]bool{}
	for _, unit := range units {
		if unit.ZoneID == nil || unit.OperatingMode == nil || *unit.OperatingMode != ModeRoaming {
			continue
		}
		chargerIDs = append(chargerIDs, unit.ChargerID)
		if !seen[*unit.ZoneID] {
			seen[*unit.ZoneID], zoneIDs = true, append(zoneIDs, *unit.ZoneID)
		}
	}
	if len(zoneIDs) == 0 {
		return result, nil
	}
	connectors, err := chargerConnectors(database, cpoID, chargerIDs)
	if err != nil {
		return nil, err
	}
	labels := []string{}
	for _, list := range connectors {
		for _, connector := range list {
			labels = append(labels, connector.ConnectorType)
		}
	}
	for _, zoneID := range zoneIDs {
		settings, err := cowpricing.LoadRoamingSettings(database, cpoID, zoneID)
		if err != nil {
			return nil, err
		}
		vans, err := RoamingVans(database, RoamingEligibilityInput{CPOID: cpoID, ZoneID: zoneID, CarConnectorTypes: labels, Settings: settings, Now: now})
		if err != nil {
			return nil, err
		}
		for _, van := range vans {
			result[van.UnitID] = van
		}
	}
	return result, nil
}
