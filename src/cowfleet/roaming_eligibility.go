package cowfleet

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowpricing"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Why a ROAMING Unit cannot be offered to a customer now (ADR 0018 rule 6),
// in the order they are checked; only the first failing one is reported.
const (
	RoamingReasonUnitNotActive    = "unit_not_active"
	RoamingReasonZoneNotActive    = "zone_not_active"
	RoamingReasonNoDriver         = "no_driver_assigned"
	RoamingReasonDriverNotOnShift = "driver_not_on_shift"
	RoamingReasonPositionMissing  = "position_missing"
	RoamingReasonPositionStale    = "position_stale"
	RoamingReasonBatteryMissing   = "battery_missing"
	RoamingReasonBatteryStale     = "battery_stale"
	RoamingReasonChargerOffline   = "charger_offline"
	// The next two exist only where the CPO lets chargers go offline.
	RoamingReasonChargerNotWorking  = "charger_not_working"
	RoamingReasonChargerCheckNeeded = "charger_check_needed"
	RoamingReasonConnector          = "connector_mismatch"
	RoamingReasonBusy               = "unit_busy"
	RoamingReasonSpareBelowFloor    = "spare_below_floor"
)

// RoamingEligibilityInput asks which ROAMING Units of one Zone a customer's
// car could be offered.
type RoamingEligibilityInput struct {
	CPOID  uuid.UUID
	ZoneID uuid.UUID
	// CarConnectorTypes are the car's connector labels (upper case, as the
	// customer vehicle stores them). At least one must match the charger.
	CarConnectorTypes []string
	Settings          cowpricing.RoamingSettings
	Now               time.Time
}

// RoamingVan is one ROAMING Unit of the Zone with what the quote needs.
// Eligible is false with Reason when one of the rule 6 checks fails. The two
// checks that need the road km (minimum-charge check MC1 and "past the last
// slab") are not made here; the quote makes them for eligible vans.
type RoamingVan struct {
	UnitID     uuid.UUID
	UnitCode   string
	ChargerID  uuid.UUID
	MaxPowerKW float64
	DriverID   *uuid.UUID
	Latitude   *float64
	Longitude  *float64
	PositionAt *time.Time
	BatteryKWH *float64
	BatteryAt  *time.Time
	// SpareWh: battery kWh x (1 - loss), whole Wh rounded down; 0 without a
	// battery reading.
	SpareWh  int64
	Eligible bool
	Reason   string
}

// RoamingVans is the one ROAMING eligibility function (ADR 0018 rule 6, slot
// seam S6): every non-retired Unit in ROAMING mode in the Zone, ordered by
// Unit code, each marked eligible or with the first failing reason. It reads
// without locks (a snapshot for the van list); the pick re-checks under the
// CPO lock. It does no authorization: the caller resolves the CPO and Zone.
func RoamingVans(database *gorm.DB, input RoamingEligibilityInput) ([]RoamingVan, error) {
	var zones []zoneRow
	if err := database.Where("cpo_id = ? AND id = ?", input.CPOID, input.ZoneID).Find(&zones).Error; err != nil {
		return nil, fmt.Errorf("load zone: %w", err)
	}
	if len(zones) != 1 {
		return []RoamingVan{}, nil
	}
	zoneActive := zones[0].Status == StatusActive
	var units []unitRow
	if err := database.Where("cpo_id = ? AND zone_id = ? AND operating_mode = ? AND status <> ?", input.CPOID, input.ZoneID, ModeRoaming, StatusRetired).
		Order("code, id").Find(&units).Error; err != nil {
		return nil, fmt.Errorf("load roaming units: %w", err)
	}
	vans := make([]RoamingVan, 0, len(units))
	if len(units) == 0 {
		return vans, nil
	}
	unitIDs := make([]uuid.UUID, 0, len(units))
	chargerIDs := make([]uuid.UUID, 0, len(units))
	for _, unit := range units {
		unitIDs = append(unitIDs, unit.ID)
		chargerIDs = append(chargerIDs, unit.ChargerID)
	}

	var assignments []struct {
		UnitID   uuid.UUID `gorm:"column:unit_id"`
		DriverID uuid.UUID `gorm:"column:driver_id"`
	}
	if err := database.Raw(`SELECT unit_id, driver_id FROM cow_unit_driver_assignments WHERE cpo_id = ? AND unit_id IN ? AND ended_at IS NULL`,
		input.CPOID, unitIDs).Scan(&assignments).Error; err != nil {
		return nil, fmt.Errorf("load unit drivers: %w", err)
	}
	driverOf := map[uuid.UUID]uuid.UUID{}
	driverIDs := make([]uuid.UUID, 0, len(assignments))
	for _, row := range assignments {
		driverOf[row.UnitID] = row.DriverID
		driverIDs = append(driverIDs, row.DriverID)
	}
	onShift, err := onShiftByDriver(database, input.CPOID, driverIDs, input.Now)
	if err != nil {
		return nil, err
	}
	positions, batteries, err := latestTelemetry(database, input.CPOID, unitIDs)
	if err != nil {
		return nil, err
	}
	var chargers []chargerRow
	if err := database.Raw(`SELECT `+chargerColumns+` FROM chargers WHERE cpo_id = ? AND id IN ?`, input.CPOID, chargerIDs).Scan(&chargers).Error; err != nil {
		return nil, fmt.Errorf("load unit chargers: %w", err)
	}
	powerOf := map[uuid.UUID]float64{}
	for _, charger := range chargers {
		powerOf[charger.ID] = charger.MaxPowerKW
	}
	connectors, err := chargerConnectors(database, input.CPOID, chargerIDs)
	if err != nil {
		return nil, err
	}
	offline, err := OfflineChargers(database, input.CPOID, chargerIDs, input.Now)
	if err != nil {
		return nil, err
	}
	answers := map[uuid.UUID]ChargerAnswer{}
	if input.Settings.ChargersCanGoOffline {
		if answers, err = ChargerAnswers(database, input.CPOID, unitIDs, input.Now); err != nil {
			return nil, err
		}
	}
	busy, err := busyUnitIDs(database, input.CPOID, units)
	if err != nil {
		return nil, err
	}

	gpsStale := time.Duration(input.Settings.GPSStaleSeconds) * time.Second
	keep := decimal.NewFromInt(100).Sub(input.Settings.LossPercent).Div(decimal.NewFromInt(100))
	for _, unit := range units {
		_, chargerOffline := offline[unit.ChargerID]
		chargerReason := chargerReason(input.Settings, chargerOffline, answers[unit.ID], input.Now)
		van := RoamingVan{UnitID: unit.ID, UnitCode: unit.Code, ChargerID: unit.ChargerID, MaxPowerKW: powerOf[unit.ChargerID]}
		if driverID, ok := driverOf[unit.ID]; ok {
			van.DriverID = &driverID
		}
		if row, ok := positions[unit.ID]; ok && row.Latitude != nil && row.Longitude != nil {
			at := row.ObservedAt.UTC()
			van.Latitude, van.Longitude, van.PositionAt = row.Latitude, row.Longitude, &at
		}
		if row, ok := batteries[unit.ID]; ok && row.BatteryKWH != nil {
			at := row.ObservedAt.UTC()
			van.BatteryKWH, van.BatteryAt = row.BatteryKWH, &at
			wh := decimal.NewFromFloat(*row.BatteryKWH).Mul(decimal.NewFromInt(1000)).Mul(keep).Floor()
			van.SpareWh = int64(math.Max(0, wh.InexactFloat64()))
		}
		switch {
		case unit.Status != StatusActive:
			van.Reason = RoamingReasonUnitNotActive
		case !zoneActive:
			van.Reason = RoamingReasonZoneNotActive
		case van.DriverID == nil:
			van.Reason = RoamingReasonNoDriver
		case !onShift[*van.DriverID]:
			van.Reason = RoamingReasonDriverNotOnShift
		case van.PositionAt == nil:
			van.Reason = RoamingReasonPositionMissing
		case input.Now.Sub(*van.PositionAt) > gpsStale:
			van.Reason = RoamingReasonPositionStale
		case van.BatteryAt == nil:
			van.Reason = RoamingReasonBatteryMissing
		case input.Now.Sub(*van.BatteryAt) > cowpricing.RoamingBatteryFreshFor:
			van.Reason = RoamingReasonBatteryStale
		case chargerReason != "":
			van.Reason = chargerReason
		case !connectorMatches(input.CarConnectorTypes, connectors[unit.ChargerID]):
			van.Reason = RoamingReasonConnector
		case busy[unit.ID]:
			van.Reason = RoamingReasonBusy
		case van.SpareWh < input.Settings.SpareFloorWh:
			van.Reason = RoamingReasonSpareBelowFloor
		default:
			van.Eligible = true
		}
		vans = append(vans, van)
	}
	return vans, nil
}

// connectorMatches: one of the car's labels equals one of the charger's
// connector types (case and surrounding spaces ignored).
func connectorMatches(car []string, connectors []ChargerConnector) bool {
	for _, connector := range connectors {
		for _, label := range car {
			if strings.EqualFold(strings.TrimSpace(label), strings.TrimSpace(connector.ConnectorType)) {
				return true
			}
		}
	}
	return false
}
