package cowpricing

import (
	"fmt"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/maps"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// ROAMING settings (ADR 0018 rules 6, 8, 14, 28 to 30): CPO settings with
// code defaults, stored in cow_roaming_settings. A CPO-wide row (zone_id
// NULL) and per-Zone rows are optional; a NULL column is "not set here", so
// a Zone falls back to the CPO-wide value and that to the default below.
// CPO staff read and change them through roaming_settings_write.go (the
// office service); no HTTP route serves it yet.

// Defaults of the CPO settings.
var (
	DefaultRoamingLossPercent         = decimal.NewFromInt(10)
	DefaultRoamingMinimumChargeMargin = decimal.Zero
)

const (
	DefaultRoamingSpareFloorWh                = 10000
	DefaultRoamingMinimumChargeCheck          = true
	DefaultRoamingOfferSeconds                = 120
	DefaultRoamingGPSIntervalSeconds          = 60
	DefaultRoamingGPSStaleSeconds             = 300
	DefaultRoamingShiftStartBatteryPercent    = 80
	DefaultRoamingSameAnswerSeconds           = 60
	DefaultRoamingCustomerLookups             = 10
	DefaultRoamingCustomerLookupWindowMinutes = 10
	// DefaultRoamingMultiOfferMaxVans: one booking request may name up to 5
	// vans, all offered at once (owner, 2026-12-16).
	DefaultRoamingMultiOfferMaxVans = 5
	// DefaultRoamingChargersCanGoOffline: van chargers are expected to stay
	// connected, so an offline one hides its van (owner, 2026-12-24).
	DefaultRoamingChargersCanGoOffline = false
	// DefaultRoamingChargerCheckMinutes: how long a Driver's "the charger
	// works" keeps a van with an offline charger on the list.
	DefaultRoamingChargerCheckMinutes = 30
)

// Fixed ROAMING rules that are not CPO settings (owner decisions).
const (
	// RoamingAnswerReuse and RoamingAnswerMovedMeters: a van's road answer is
	// reused for 5 minutes unless the van moved more than 200 m (rule 28).
	RoamingAnswerReuse       = 5 * time.Minute
	RoamingAnswerMovedMeters = 200
	// RoamingBatteryFreshFor: a van is listed only with a battery reading at
	// most 30 minutes old (rule 6).
	RoamingBatteryFreshFor = 30 * time.Minute
)

// RoamingSettings are the effective settings for one Zone.
type RoamingSettings struct {
	LossPercent                 decimal.Decimal
	SpareFloorWh                int64
	MinimumChargeCheck          bool
	MinimumChargeMarginPercent  decimal.Decimal
	OfferSeconds                int
	GPSIntervalSeconds          int
	GPSStaleSeconds             int
	ShiftStartBatteryPercent    int
	SameAnswerSeconds           int
	CustomerLookups             int
	CustomerLookupWindowMinutes int
	MultiOfferMaxVans           int
	ChargersCanGoOffline        bool
	ChargerCheckMinutes         int
	// Versions of the rows used (nil = no row): pinned in a booking's quote.
	CPOSettingsVersion  *int64
	ZoneSettingsVersion *int64
}

// DefaultRoamingSettings are the settings with no row at all.
func DefaultRoamingSettings() RoamingSettings {
	return RoamingSettings{
		LossPercent:                 DefaultRoamingLossPercent,
		SpareFloorWh:                DefaultRoamingSpareFloorWh,
		MinimumChargeCheck:          DefaultRoamingMinimumChargeCheck,
		MinimumChargeMarginPercent:  DefaultRoamingMinimumChargeMargin,
		OfferSeconds:                DefaultRoamingOfferSeconds,
		GPSIntervalSeconds:          DefaultRoamingGPSIntervalSeconds,
		GPSStaleSeconds:             DefaultRoamingGPSStaleSeconds,
		ShiftStartBatteryPercent:    DefaultRoamingShiftStartBatteryPercent,
		SameAnswerSeconds:           DefaultRoamingSameAnswerSeconds,
		CustomerLookups:             DefaultRoamingCustomerLookups,
		CustomerLookupWindowMinutes: DefaultRoamingCustomerLookupWindowMinutes,
		MultiOfferMaxVans:           DefaultRoamingMultiOfferMaxVans,
		ChargersCanGoOffline:        DefaultRoamingChargersCanGoOffline,
		ChargerCheckMinutes:         DefaultRoamingChargerCheckMinutes,
	}
}

// MapsLimits are the rule 28 economy limits for the maps plug.
func (settings RoamingSettings) MapsLimits() maps.Limits {
	return maps.Limits{
		ReuseFor:        RoamingAnswerReuse,
		MovedMeters:     RoamingAnswerMovedMeters,
		SameResultFor:   time.Duration(settings.SameAnswerSeconds) * time.Second,
		CustomerLookups: settings.CustomerLookups,
		CustomerWindow:  time.Duration(settings.CustomerLookupWindowMinutes) * time.Minute,
	}
}

// roamingSettingsRow is one cow_roaming_settings row; NULL = not set here.
type roamingSettingsRow struct {
	ZoneID                      *uuid.UUID       `gorm:"column:zone_id"`
	LossPercent                 *decimal.Decimal `gorm:"column:loss_percent"`
	SpareFloorWh                *int64           `gorm:"column:spare_floor_wh"`
	MinimumChargeCheck          *bool            `gorm:"column:minimum_charge_check"`
	MinimumChargeMarginPercent  *decimal.Decimal `gorm:"column:minimum_charge_margin_percent"`
	OfferSeconds                *int             `gorm:"column:offer_seconds"`
	GPSIntervalSeconds          *int             `gorm:"column:gps_interval_seconds"`
	GPSStaleSeconds             *int             `gorm:"column:gps_stale_seconds"`
	ShiftStartBatteryPercent    *int             `gorm:"column:shift_start_battery_percent"`
	SameAnswerSeconds           *int             `gorm:"column:same_answer_seconds"`
	CustomerLookups             *int             `gorm:"column:customer_lookups"`
	CustomerLookupWindowMinutes *int             `gorm:"column:customer_lookup_window_minutes"`
	MultiOfferMaxVans           *int             `gorm:"column:multi_offer_max_vans"`
	ChargersCanGoOffline        *bool            `gorm:"column:chargers_can_go_offline"`
	ChargerCheckMinutes         *int             `gorm:"column:charger_check_minutes"`
	Version                     int64            `gorm:"column:version"`
}

// LoadRoamingSettings returns the effective ROAMING settings of a Zone: the
// Zone row over the CPO-wide row over the code defaults. The Zone must be
// the CPO's (callers pass a server-derived CPO and a Zone they loaded for
// it); a Zone row of another CPO is never read.
func LoadRoamingSettings(database *gorm.DB, cpoID, zoneID uuid.UUID) (RoamingSettings, error) {
	var rows []roamingSettingsRow
	if err := database.Raw(`SELECT zone_id, loss_percent, spare_floor_wh, minimum_charge_check, minimum_charge_margin_percent,
            offer_seconds, gps_interval_seconds, gps_stale_seconds, shift_start_battery_percent,
            same_answer_seconds, customer_lookups, customer_lookup_window_minutes, multi_offer_max_vans,
            chargers_can_go_offline, charger_check_minutes, version
        FROM cow_roaming_settings WHERE cpo_id = ? AND (zone_id IS NULL OR zone_id = ?)
        ORDER BY zone_id NULLS FIRST`, cpoID, zoneID).Scan(&rows).Error; err != nil {
		return RoamingSettings{}, fmt.Errorf("load roaming settings: %w", err)
	}
	settings := DefaultRoamingSettings()
	for _, row := range rows { // CPO-wide first, then the Zone row
		version := row.Version
		if row.ZoneID == nil {
			settings.CPOSettingsVersion = &version
		} else {
			settings.ZoneSettingsVersion = &version
		}
		overlay(&settings.LossPercent, row.LossPercent)
		overlay(&settings.SpareFloorWh, row.SpareFloorWh)
		overlay(&settings.MinimumChargeCheck, row.MinimumChargeCheck)
		overlay(&settings.MinimumChargeMarginPercent, row.MinimumChargeMarginPercent)
		overlay(&settings.OfferSeconds, row.OfferSeconds)
		overlay(&settings.GPSIntervalSeconds, row.GPSIntervalSeconds)
		overlay(&settings.GPSStaleSeconds, row.GPSStaleSeconds)
		overlay(&settings.ShiftStartBatteryPercent, row.ShiftStartBatteryPercent)
		overlay(&settings.SameAnswerSeconds, row.SameAnswerSeconds)
		overlay(&settings.CustomerLookups, row.CustomerLookups)
		overlay(&settings.CustomerLookupWindowMinutes, row.CustomerLookupWindowMinutes)
		overlay(&settings.MultiOfferMaxVans, row.MultiOfferMaxVans)
		overlay(&settings.ChargersCanGoOffline, row.ChargersCanGoOffline)
		overlay(&settings.ChargerCheckMinutes, row.ChargerCheckMinutes)
	}
	return settings, nil
}

func overlay[T any](target *T, value *T) {
	if value != nil {
		*target = *value
	}
}
