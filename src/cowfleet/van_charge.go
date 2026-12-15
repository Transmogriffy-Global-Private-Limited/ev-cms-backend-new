package cowfleet

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ChargeLossFactor is the share of a van's battery energy lost on the way
// into a customer's car (ADR 0018, Spare). It is fixed at 10% until the
// ROAMING slice makes it a CPO setting (range 0 to 30%).
const ChargeLossFactor = 0.10

// VanCharge is a Unit's latest battery reading as customers see it: the
// battery percent, its kWh, the usable kWh after ChargeLossFactor, when it
// was observed, and whether it is older than StaleAfter.
type VanCharge struct {
	Percent    float64
	KWH        float64
	UsableKWH  float64
	ObservedAt time.Time
	Stale      bool
}

func vanChargeFromRow(row telemetryRow, now time.Time) (VanCharge, bool) {
	battery := telemetryBattery(row)
	if battery == nil {
		return VanCharge{}, false
	}
	return VanCharge{
		Percent:    battery.Percent,
		KWH:        battery.KWH,
		UsableKWH:  roundTo(battery.KWH*(1-ChargeLossFactor), 2),
		ObservedAt: row.ObservedAt.UTC(),
		Stale:      isStale(row.ObservedAt, now),
	}, true
}

// LatestVanCharges returns, per Unit, its newest battery reading (Units
// with none are absent). It does no authorization of its own.
func LatestVanCharges(database *gorm.DB, cpoID uuid.UUID, unitIDs []uuid.UUID, now time.Time) (map[uuid.UUID]VanCharge, error) {
	result := map[uuid.UUID]VanCharge{}
	batteries, err := latestReadingsWith(database, cpoID, unitIDs, "battery_percent")
	if err != nil {
		return nil, err
	}
	for unitID, row := range batteries {
		if charge, ok := vanChargeFromRow(row, now); ok {
			result[unitID] = charge
		}
	}
	return result, nil
}
