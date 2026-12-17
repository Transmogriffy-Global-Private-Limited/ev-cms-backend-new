package roaming

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowpricing"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/maps"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Bill reasons (cow_roaming_bookings.bill_reason).
const (
	BillEnRouteCancel = "EN_ROUTE_CANCEL"
	BillDoorCancel    = "DOOR_CANCEL"
	BillNoShow        = "NO_SHOW"
	BillCannotCharge  = "CANNOT_CHARGE"
	BillFree          = "FREE"
)

// Bill statuses (cow_roaming_bookings.bill_status).
const (
	BillPending = "PENDING"
	BillBilled  = "BILLED"
	BillNone    = "FREE"
)

// How long the close keeps trying the road distance of an en-route cancel
// before it bills the first slab and tells the office (decision Q6).
const (
	RouteRetryFor   = 10 * time.Minute
	RouteRetryEvery = time.Minute
)

// terms are the van's frozen money and policy values a fee uses.
type terms struct {
	visitFees     decimal.Decimal
	minimum       decimal.Decimal
	pricePerKWh   decimal.Decimal
	gstPercent    decimal.Decimal
	cgst          *decimal.Decimal
	sgst          *decimal.Decimal
	igst          *decimal.Decimal
	slabs         []cowpricing.ResolvedSlab
	waitMinutes   int
	geofence      int
	enRouteVisit  bool
	noShowVisit   bool
	bookedMeters  *int
	slabOrdinal   int
	slabToMeters  *int
	slabFromMeter int
}

func snapshotDecimal(snapshot map[string]any, key string) (decimal.Decimal, bool) {
	text, ok := snapshot[key].(string)
	if !ok {
		return decimal.Zero, false
	}
	value, err := decimal.NewFromString(text)
	return value, err == nil
}

func snapshotInt(snapshot map[string]any, key string) (int, bool) {
	switch value := snapshot[key].(type) {
	case float64:
		return int(value), value == float64(int(value))
	case int:
		return value, true
	case int64:
		return int(value), true
	}
	return 0, false
}

// vanTerms reads the frozen terms of a van row. Bookings made before the
// trip step froze no policy or slab list: those come from the live Roaming
// policy and the price sheet version the van was priced with.
func vanTerms(tx *gorm.DB, booking bookingRow, van vanRow) (terms, error) {
	snapshot := map[string]any(van.QuoteSnapshot)
	result := terms{visitFees: van.VisitFees, minimum: van.MinimumCharge, pricePerKWh: van.PricePerKWh,
		bookedMeters: van.RoadDistanceMeters, slabOrdinal: van.SlabOrdinal}
	result.gstPercent, _ = snapshotDecimal(snapshot, "gst_percent")
	for key, target := range map[string]**decimal.Decimal{"cgst_rate": &result.cgst, "sgst_rate": &result.sgst, "igst_rate": &result.igst} {
		if value, ok := snapshotDecimal(snapshot, key); ok {
			v := value
			*target = &v
		}
	}
	result.slabFromMeter, _ = snapshotInt(snapshot, "slab_from_meters")
	if to, ok := snapshotInt(snapshot, "slab_to_meters"); ok {
		result.slabToMeters = &to
	}
	if raw, ok := snapshot["slabs"].([]any); ok {
		for _, item := range raw {
			entry, ok := item.(map[string]any)
			if !ok {
				continue
			}
			from, _ := snapshotInt(entry, "from_meters")
			minimum, ok := snapshotDecimal(entry, "minimum_charge")
			if !ok {
				continue
			}
			slab := cowpricing.ResolvedSlab{FromMeters: from, MinimumCharge: minimum}
			if to, ok := snapshotInt(entry, "to_meters"); ok {
				slab.ToMeters = &to
			}
			result.slabs = append(result.slabs, slab)
		}
	} else {
		var rows []struct {
			FromMeters    int             `gorm:"column:from_meters"`
			ToMeters      *int            `gorm:"column:to_meters"`
			MinimumCharge decimal.Decimal `gorm:"column:minimum_charge"`
		}
		if err := tx.Raw(`SELECT from_meters, to_meters, minimum_charge FROM cow_zone_price_slabs
            WHERE cpo_id = ? AND sheet_id = ? AND price_version = ? ORDER BY ordinal`, van.CPOID, van.CowPriceSheetID, van.CowPriceVersion).Scan(&rows).Error; err != nil {
			return result, fmt.Errorf("load booked slabs: %w", err)
		}
		for _, row := range rows {
			result.slabs = append(result.slabs, cowpricing.ResolvedSlab{FromMeters: row.FromMeters, ToMeters: row.ToMeters, MinimumCharge: row.MinimumCharge})
		}
	}
	sort.SliceStable(result.slabs, func(i, j int) bool { return result.slabs[i].FromMeters < result.slabs[j].FromMeters })
	wait, okWait := snapshotInt(snapshot, "no_show_wait_minutes")
	geofence, okFence := snapshotInt(snapshot, "arrival_geofence_meters")
	enRoute, okEnRoute := snapshot["en_route_cancel_charges_visit_fees"].(bool)
	noShow, okNoShow := snapshot["no_show_charges_visit_fees"].(bool)
	if okWait && okFence && okEnRoute && okNoShow {
		result.waitMinutes, result.geofence, result.enRouteVisit, result.noShowVisit = wait, geofence, enRoute, noShow
		return result, nil
	}
	policy, ok, err := cowpricing.ResolveRoamingPolicy(tx, booking.CPOID, booking.ZoneID)
	if err != nil {
		return result, err
	}
	if !ok {
		return result, errors.New("roaming: no Roaming policy for the booking's Zone")
	}
	result.waitMinutes, result.geofence = policy.NoShowWaitMinutes, policy.ArrivalGeofenceMeters
	result.enRouteVisit, result.noShowVisit = policy.EnRouteCancelChargesVisitFees, policy.NoShowChargesVisitFees
	return result, nil
}

// doorBase is the fee at the door: no-show, a customer cancel after the van
// arrived, or "cannot charge" for a customer reason (rule 13).
func (t terms) doorBase() decimal.Decimal {
	if t.noShowVisit {
		return money(t.minimum.Add(t.visitFees))
	}
	return money(t.minimum)
}

// enRouteMaxBase is the most a cancel on the way can cost: the booked slab
// minimum (+ F when the Zone's en-route flag is on). The bill may be lower.
func (t terms) enRouteMaxBase() decimal.Decimal {
	if t.enRouteVisit {
		return money(t.minimum.Add(t.visitFees))
	}
	return money(t.minimum)
}

// enRouteBase is the fee for a cancel on the way after meters of road (rule
// 11): the minimum of the slab those meters fall in, never above the booked
// M, + F when the en-route flag is on. It returns the slab used.
func (t terms) enRouteBase(meters int) (decimal.Decimal, int) {
	ordinal, minimum := t.slabOrdinal, t.minimum
	if number, slab, ok := slabFor(t.slabs, meters); ok { // slabFor counts from 1
		ordinal, minimum = number, slab.MinimumCharge
	} else if len(t.slabs) > 0 && meters < t.slabs[0].FromMeters {
		ordinal, minimum = 1, t.slabs[0].MinimumCharge
	}
	if minimum.GreaterThan(t.minimum) {
		minimum, ordinal = t.minimum, t.slabOrdinal
	}
	if t.enRouteVisit {
		return money(minimum.Add(t.visitFees)), ordinal
	}
	return money(minimum), ordinal
}

// firstSlabBase is the en-route fee when the distance cannot be proven: 0 km
// (the customer-friendly answer, decision Q6).
func (t terms) firstSlabBase() (decimal.Decimal, int) { return t.enRouteBase(0) }

// total is base + GST at the frozen rate (rule 20).
func (t terms) total(base decimal.Decimal) decimal.Decimal {
	return money(base.Add(gstOf(base, t.gstPercent)))
}

// routeAnswer is the road distance driven since set off, looked up outside
// the booking transaction (a maps call must not run under the CPO lock).
type routeAnswer struct {
	vanID      string
	meters     int
	mayStore   bool
	ok         bool
	lookedUpAt time.Time
}

// drivenMeters is the road distance from the frozen set-off point to the
// van's latest reading since set off (rule 11), capped at the booked road
// distance. No reading since set off, or one within a metre, is 0 m and
// needs no maps call. Readings after until (the cancel) do not count. ok is
// false when the maps call failed.
func (service *Service) drivenMeters(ctx context.Context, tx *gorm.DB, van vanRow, until *time.Time) (routeAnswer, error) {
	answer := routeAnswer{vanID: van.ID.String(), ok: true, mayStore: van.MapsMayStoreDistance}
	if van.DispatchedAt == nil || van.DispatchLatitude == nil || van.DispatchLongitude == nil {
		return answer, nil
	}
	from := maps.Point{Latitude: *van.DispatchLatitude, Longitude: *van.DispatchLongitude}
	var rows []struct {
		Latitude  float64 `gorm:"column:latitude"`
		Longitude float64 `gorm:"column:longitude"`
	}
	query := tx.Table("cow_unit_telemetry").Select("latitude, longitude").
		Where("cpo_id = ? AND unit_id = ? AND latitude IS NOT NULL AND observed_at >= ?", van.CPOID, van.UnitID, *van.DispatchedAt)
	if until != nil {
		query = query.Where("observed_at <= ?", *until)
	}
	if err := query.Order("observed_at DESC, id DESC").Limit(1).Scan(&rows).Error; err != nil {
		return answer, fmt.Errorf("load van reading since set off: %w", err)
	}
	if len(rows) == 0 {
		return answer, nil
	}
	to := maps.Point{Latitude: rows[0].Latitude, Longitude: rows[0].Longitude}
	if maps.StraightLineMeters(from, to) < 1 {
		return answer, nil
	}
	result, err := service.maps.Route(ctx, from, to)
	if err != nil || !result.Leg.Found {
		answer.ok = false
		return answer, nil
	}
	answer.meters, answer.mayStore, answer.lookedUpAt = result.Leg.DistanceMeters, result.Answer.MayStoreDistance, result.LookedUpAt
	if van.RoadDistanceMeters != nil && answer.meters > *van.RoadDistanceMeters {
		answer.meters = *van.RoadDistanceMeters
	}
	return answer, nil
}
