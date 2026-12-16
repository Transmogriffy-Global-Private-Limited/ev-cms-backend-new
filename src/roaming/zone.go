package roaming

import (
	"fmt"
	"sort"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowpricing"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/maps"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ServiceZone is the Zone a booking belongs to, with everything its quote
// uses, resolved at one instant.
type ServiceZone struct {
	ID       uuid.UUID
	Name     string
	Price    cowpricing.ResolvedZonePrice
	Policy   cowpricing.ResolvedRoamingPolicy
	Settings cowpricing.RoamingSettings
}

type zoneCircle struct {
	ID              uuid.UUID `gorm:"column:id"`
	Name            string    `gorm:"column:name"`
	CenterLatitude  float64   `gorm:"column:center_latitude"`
	CenterLongitude float64   `gorm:"column:center_longitude"`
	RadiusMeters    int       `gorm:"column:radius_meters"`
}

// ZoneForPin finds the Zone that serves a pin (decision 2026-12-16): among
// the CPO's ACTIVE Zones whose circle holds the pin and that can sell
// ROAMING now (price for the customer's group, GST, Roaming policy), the one
// whose centre is nearest. ok is false when no such Zone exists.
func ZoneForPin(database *gorm.DB, cpoID uuid.UUID, pin maps.Point, userGroupID *uuid.UUID, at time.Time) (ServiceZone, bool, error) {
	var circles []zoneCircle
	if err := database.Raw(`SELECT id, name, center_latitude, center_longitude, radius_meters
        FROM cow_zones WHERE cpo_id = ? AND status = 'ACTIVE'`, cpoID).Scan(&circles).Error; err != nil {
		return ServiceZone{}, false, fmt.Errorf("load zones: %w", err)
	}
	type candidate struct {
		zone     zoneCircle
		distance float64
	}
	var inside []candidate
	for _, zone := range circles {
		distance := maps.StraightLineMeters(pin, maps.Point{Latitude: zone.CenterLatitude, Longitude: zone.CenterLongitude})
		if distance <= float64(zone.RadiusMeters) {
			inside = append(inside, candidate{zone: zone, distance: distance})
		}
	}
	sort.SliceStable(inside, func(i, j int) bool {
		if inside[i].distance != inside[j].distance {
			return inside[i].distance < inside[j].distance
		}
		return inside[i].zone.ID.String() < inside[j].zone.ID.String()
	})
	for _, item := range inside {
		zone, ok, err := LoadServiceZone(database, cpoID, item.zone.ID, userGroupID, at)
		if err != nil {
			return ServiceZone{}, false, err
		}
		if ok {
			return zone, true, nil
		}
	}
	return ServiceZone{}, false, nil
}

// LoadServiceZone resolves one Zone's ROAMING price, policy and settings.
// ok is false when the Zone cannot sell ROAMING now.
func LoadServiceZone(database *gorm.DB, cpoID, zoneID uuid.UUID, userGroupID *uuid.UUID, at time.Time) (ServiceZone, bool, error) {
	price, reason, err := cowpricing.ResolveZonePrice(database, cpoID, zoneID, cowpricing.ChannelRoaming, userGroupID, at)
	if err != nil {
		return ServiceZone{}, false, err
	}
	if reason != "" || len(price.Slabs) == 0 {
		return ServiceZone{}, false, nil
	}
	policy, ok, err := cowpricing.ResolveRoamingPolicy(database, cpoID, zoneID)
	if err != nil || !ok {
		return ServiceZone{}, false, err
	}
	settings, err := cowpricing.LoadRoamingSettings(database, cpoID, zoneID)
	if err != nil {
		return ServiceZone{}, false, err
	}
	var names []string
	if err := database.Raw(`SELECT name FROM cow_zones WHERE cpo_id = ? AND id = ?`, cpoID, zoneID).Scan(&names).Error; err != nil {
		return ServiceZone{}, false, fmt.Errorf("load zone name: %w", err)
	}
	if len(names) != 1 {
		return ServiceZone{}, false, nil
	}
	return ServiceZone{ID: zoneID, Name: names[0], Price: price, Policy: policy, Settings: settings}, true, nil
}
