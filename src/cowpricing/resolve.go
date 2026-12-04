package cowpricing

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/commercial"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Reasons a Zone cannot be priced. They are stable codes for later slices
// and for the readiness view.
const (
	ReasonZoneNotFound         = "zone_not_found"
	ReasonZoneInactive         = "zone_inactive"
	ReasonZoneGSTUnavailable   = "zone_gst_unavailable"
	ReasonPriceMissing         = "price_missing"
	ReasonRoamingPolicyMissing = "roaming_policy_missing"
)

// ResolvedSlab is one distance band of the resolved ROAMING price.
type ResolvedSlab struct {
	FromMeters    int
	ToMeters      *int
	MinimumCharge decimal.Decimal
}

// ResolvedZonePrice is everything a later slice needs to price a CoW start
// or quote in one Zone and channel at one instant, with the exact versions
// it used so a booking can pin them.
type ResolvedZonePrice struct {
	ZoneID      uuid.UUID
	ZoneVersion int64
	// GST comes from the Zone (never from the customer's address).
	GST         ZoneGST
	Channel     string
	EffectiveAt time.Time

	// The sheet whose price_per_unit applies: the group override when one is
	// ACTIVE and in force, otherwise the Zone default.
	PriceSheetID         uuid.UUID
	PriceVersion         int64
	AppliedUserGroup     *uuid.UUID
	TariffType           string
	PriceType            string
	Units                *string
	PricePerUnit         decimal.Decimal
	Currency             string
	DefaultSheetID       uuid.UUID
	DefaultVersion       int64
	TransportFee         *decimal.Decimal // ROAMING only, from the Zone default
	VisitFee             *decimal.Decimal // ROAMING only, from the Zone default
	Slabs                []ResolvedSlab   // ROAMING only, from the Zone default
	DefaultEffectiveFrom time.Time
}

// SlabFor returns the band that holds a straight-line distance in km. A
// distance beyond the last bounded band is not served (false).
func (price ResolvedZonePrice) SlabFor(distanceKM float64) (ResolvedSlab, bool) {
	if math.IsNaN(distanceKM) || math.IsInf(distanceKM, 0) || distanceKM < 0 {
		return ResolvedSlab{}, false
	}
	meters := distanceKM * 1000
	for _, slab := range price.Slabs {
		if meters >= float64(slab.FromMeters) && (slab.ToMeters == nil || meters < float64(*slab.ToMeters)) {
			return slab, true
		}
	}
	return ResolvedSlab{}, false
}

// VisitFees is transport_fee + visit_fee (F), zero for FIXED.
func (price ResolvedZonePrice) VisitFees() decimal.Decimal {
	total := decimal.Zero
	if price.TransportFee != nil {
		total = total.Add(*price.TransportFee)
	}
	if price.VisitFee != nil {
		total = total.Add(*price.VisitFee)
	}
	return total
}

// versionInForce returns the version of a sheet in force at the instant:
// latest effective_from <= at, ties broken by the highest price_version.
func versionInForce(database *gorm.DB, cpoID, sheetID uuid.UUID, at time.Time) (versionRow, bool, error) {
	var rows []versionRow
	if err := database.Where("cpo_id = ? AND sheet_id = ? AND effective_from <= ?", cpoID, sheetID, at).
		Order("effective_from DESC, price_version DESC").Limit(1).Find(&rows).Error; err != nil {
		return versionRow{}, false, fmt.Errorf("load price version: %w", err)
	}
	if len(rows) == 0 {
		return versionRow{}, false, nil
	}
	return rows[0], true, nil
}

// ResolveZonePrice prices one Zone and channel at an instant for a customer
// (userGroupID may be nil). It is internal machinery (no permission check)
// for the CoW Fixed, quote and booking slices. When the Zone cannot be
// priced it returns a Reason* code. The Zone must be ACTIVE and its GST
// profile usable (active, the CPO's, same state, valid same-state rates).
func ResolveZonePrice(database *gorm.DB, cpoID, zoneID uuid.UUID, channel string, userGroupID *uuid.UUID, at time.Time) (ResolvedZonePrice, string, error) {
	if database == nil {
		return ResolvedZonePrice{}, "", errors.New("cowpricing: nil database")
	}
	if !validChannel(channel) {
		return ResolvedZonePrice{}, "", fmt.Errorf("cowpricing: invalid channel %q", channel)
	}
	at = at.UTC()
	var zones []zoneRef
	if err := database.Where("cpo_id = ? AND id = ?", cpoID, zoneID).Find(&zones).Error; err != nil {
		return ResolvedZonePrice{}, "", fmt.Errorf("load zone: %w", err)
	}
	if len(zones) != 1 {
		return ResolvedZonePrice{}, ReasonZoneNotFound, nil
	}
	zone := zones[0]
	if zone.Status != StatusActive {
		return ResolvedZonePrice{}, ReasonZoneInactive, nil
	}
	gst, gstOK, err := zoneGST(database, cpoID, zone)
	if err != nil {
		return ResolvedZonePrice{}, "", err
	}
	if !gstOK {
		return ResolvedZonePrice{}, ReasonZoneGSTUnavailable, nil
	}
	var defaults []sheetRow
	if err := database.Where("cpo_id = ? AND zone_id = ? AND channel = ? AND user_group_id IS NULL", cpoID, zoneID, channel).Find(&defaults).Error; err != nil {
		return ResolvedZonePrice{}, "", fmt.Errorf("load default price sheet: %w", err)
	}
	if len(defaults) != 1 {
		return ResolvedZonePrice{}, ReasonPriceMissing, nil
	}
	base, ok, err := versionInForce(database, cpoID, defaults[0].ID, at)
	if err != nil {
		return ResolvedZonePrice{}, "", err
	}
	if !ok {
		return ResolvedZonePrice{}, ReasonPriceMissing, nil
	}
	result := ResolvedZonePrice{
		ZoneID: zone.ID, ZoneVersion: zone.Version, GST: gst, Channel: channel, EffectiveAt: at,
		DefaultSheetID: base.SheetID, DefaultVersion: base.PriceVersion, TransportFee: base.TransportFee, VisitFee: base.VisitFee,
		DefaultEffectiveFrom: base.EffectiveFrom,
	}
	applied := base
	if userGroupID != nil {
		var overrides []sheetRow
		if err := database.Where("cpo_id = ? AND zone_id = ? AND channel = ? AND user_group_id = ? AND status = ?",
			cpoID, zoneID, channel, *userGroupID, StatusActive).Find(&overrides).Error; err != nil {
			return ResolvedZonePrice{}, "", fmt.Errorf("load group price sheet: %w", err)
		}
		if len(overrides) == 1 {
			override, ok, err := versionInForce(database, cpoID, overrides[0].ID, at)
			if err != nil {
				return ResolvedZonePrice{}, "", err
			}
			if ok {
				applied = override
				group := *userGroupID
				result.AppliedUserGroup = &group
			}
		}
	}
	result.PriceSheetID, result.PriceVersion = applied.SheetID, applied.PriceVersion
	result.TariffType, result.PriceType, result.Units = applied.TariffType, applied.PriceType, applied.Units
	result.PricePerUnit, result.Currency = applied.PricePerUnit, "INR"
	if channel == ChannelRoaming {
		slabs, err := loadSlabs(database, []versionRow{base})
		if err != nil {
			return ResolvedZonePrice{}, "", err
		}
		for _, slab := range slabs[versionKey{base.SheetID, base.PriceVersion}] {
			result.Slabs = append(result.Slabs, ResolvedSlab{FromMeters: slab.FromMeters, ToMeters: slab.ToMeters, MinimumCharge: slab.MinimumCharge})
		}
	}
	return result, "", nil
}

// ChannelReadiness says whether a channel can be sold in a Zone right now;
// Missing lists the Reason* codes when it cannot.
// AssignedUnits counts the live Units assigned to the Zone in that mode, so
// staff can see Units parked in a mode that cannot be sold yet.
type ChannelReadiness struct {
	Ready         bool     `json:"ready"`
	Missing       []string `json:"missing"`
	AssignedUnits int64    `json:"assigned_units"`
}

type ZoneReadiness struct {
	ZoneID     uuid.UUID        `json:"zone_id"`
	ZoneStatus string           `json:"zone_status"`
	GST        *ZoneGST         `json:"gst"`
	Fixed      ChannelReadiness `json:"fixed"`
	Roaming    ChannelReadiness `json:"roaming"`
	CheckedAt  time.Time        `json:"checked_at"`
}

// ZoneReadinessAt checks, without a permission check, whether a Zone can be
// sold for FIXED and ROAMING at an instant: Zone ACTIVE, its GST profile
// active and in the Zone's state, a Zone default price in force, and for
// ROAMING an effective Roaming policy. A mode is enabled in a Zone only when
// it is Ready: later slices refuse to sell FIXED or ROAMING otherwise, and
// cowfleet refuses to assign a Unit to a Zone in a mode that is not Ready.
func ZoneReadinessAt(database *gorm.DB, cpoID, zoneID uuid.UUID, at time.Time) (ZoneReadiness, error) {
	zone, err := loadZone(database, cpoID, zoneID)
	if err != nil {
		return ZoneReadiness{}, err
	}
	readiness := ZoneReadiness{ZoneID: zone.ID, ZoneStatus: zone.Status, CheckedAt: at.UTC(),
		Fixed: ChannelReadiness{Missing: []string{}}, Roaming: ChannelReadiness{Missing: []string{}}}
	var shared []string
	if zone.Status != StatusActive {
		shared = append(shared, ReasonZoneInactive)
	}
	gst, gstOK, err := zoneGST(database, cpoID, zone)
	if err != nil {
		return ZoneReadiness{}, err
	}
	if gstOK {
		readiness.GST = &gst
	} else {
		shared = append(shared, ReasonZoneGSTUnavailable)
	}
	for _, channel := range []string{ChannelFixed, ChannelRoaming} {
		missing := append([]string{}, shared...)
		var count int64
		if err := database.Raw(`SELECT count(*) FROM cow_zone_price_sheets s
            WHERE s.cpo_id = ? AND s.zone_id = ? AND s.channel = ? AND s.user_group_id IS NULL
              AND EXISTS (SELECT 1 FROM cow_zone_price_versions v WHERE v.sheet_id = s.id AND v.effective_from <= ?)`,
			cpoID, zoneID, channel, at.UTC()).Scan(&count).Error; err != nil {
			return ZoneReadiness{}, fmt.Errorf("check zone price: %w", err)
		}
		if count == 0 {
			missing = append(missing, ReasonPriceMissing)
		}
		var units int64
		if err := database.Raw(`SELECT count(*) FROM cow_units WHERE cpo_id = ? AND zone_id = ? AND operating_mode = ? AND status <> 'RETIRED'`,
			cpoID, zoneID, channel).Scan(&units).Error; err != nil {
			return ZoneReadiness{}, fmt.Errorf("count zone units: %w", err)
		}
		if channel == ChannelRoaming {
			_, ok, err := ResolveRoamingPolicy(database, cpoID, zoneID)
			if err != nil {
				return ZoneReadiness{}, err
			}
			if !ok {
				missing = append(missing, ReasonRoamingPolicyMissing)
			}
			readiness.Roaming = ChannelReadiness{Ready: len(missing) == 0, Missing: missing, AssignedUnits: units}
		} else {
			readiness.Fixed = ChannelReadiness{Ready: len(missing) == 0, Missing: missing, AssignedUnits: units}
		}
	}
	return readiness, nil
}

// ZoneGST is the Zone's GST profile as frozen into a price.
type ZoneGST struct {
	ID       uuid.UUID       `json:"id"`
	Name     string          `json:"name"`
	State    string          `json:"state"`
	SGSTRate decimal.Decimal `json:"sgst_rate"`
	CGSTRate decimal.Decimal `json:"cgst_rate"`
	IGSTRate decimal.Decimal `json:"igst_rate"`
}

// zoneGST uses the same rule as customer hub GST: the profile is the CPO's,
// active, in the Zone's state and structurally complete (same state means
// SGST + CGST and zero IGST).
func zoneGST(database *gorm.DB, cpoID uuid.UUID, zone zoneRef) (ZoneGST, bool, error) {
	var gsts []models.GST
	if err := database.Where("cpo_id = ? AND id = ? AND is_active = ?", cpoID, zone.GSTID, true).Find(&gsts).Error; err != nil {
		return ZoneGST{}, false, fmt.Errorf("load zone GST: %w", err)
	}
	if len(gsts) != 1 {
		return ZoneGST{}, false, nil
	}
	gst := gsts[0]
	zoneState := constants.IndianState(zone.State)
	if zoneState != gst.State || commercial.ValidateHubGST(zoneState, gst.State, gst.SGSTRate, gst.CGSTRate, gst.IGSTRate) != nil {
		return ZoneGST{}, false, nil
	}
	return ZoneGST{ID: gst.ID, Name: gst.Name, State: string(gst.State), SGSTRate: *gst.SGSTRate, CGSTRate: *gst.CGSTRate, IGSTRate: *gst.IGSTRate}, true, nil
}

// GetZoneReadiness is ZoneReadinessAt now for CPO staff (cow.pricing.read).
func (service *Service) GetZoneReadiness(ctx context.Context, principal auth.Principal, zoneID uuid.UUID) (ZoneReadiness, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowPricingRead)
	if err != nil {
		return ZoneReadiness{}, err
	}
	return ZoneReadinessAt(service.database.WithContext(ctx), cpoID, zoneID, service.now())
}
