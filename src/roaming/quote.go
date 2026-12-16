// Package roaming is CoW ROAMING van booking (ADR 0018 rules 5 to 31): the
// quote engine, the van search, and pick, hold and offer. Trip, charging
// under a booking and the close come later.
package roaming

import (
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowpricing"
	"github.com/shopspring/decimal"
)

// Why a van that passed eligibility gets no quote (ADR 0018 rule 6).
const (
	// HiddenPastLastSlab: its road km is past the Zone's last bounded slab,
	// so it has no price.
	HiddenPastLastSlab = "past_last_slab"
	// HiddenMinimumCharge: MC1 is on and its Spare cannot deliver the kWh
	// its own M buys at the customer's price plus the margin.
	HiddenMinimumCharge = "minimum_charge_check"
	// HiddenNoRoute: the maps provider found no road route.
	HiddenNoRoute = "no_route"
)

var (
	hundred  = decimal.NewFromInt(100)
	thousand = decimal.NewFromInt(1000)
)

// QuoteInput is everything one van's quote needs.
type QuoteInput struct {
	Price    cowpricing.ResolvedZonePrice
	Policy   cowpricing.ResolvedRoamingPolicy
	Settings cowpricing.RoamingSettings
	// RoadMeters is the provider's road distance from the van to the pin.
	RoadMeters int
	SpareWh    int64
	// CarCapacityWh is the customer's car battery capacity.
	CarCapacityWh int64
}

// Quote is one van's price for one customer (ADR 0018 rules 6, 14, 27).
// Money is in rupees with two decimals; GST is the Zone's rate.
type Quote struct {
	SlabOrdinal    int
	SlabFromMeters int
	SlabToMeters   *int
	// VisitFees is F (transport fee + visit fee); MinimumCharge is M.
	VisitFees     decimal.Decimal
	MinimumCharge decimal.Decimal
	PricePerKWh   decimal.Decimal
	GSTPercent    decimal.Decimal
	// Minimum is F + M plus GST: what the customer pays at least once
	// charging happens. A van whose Minimum the wallet cannot cover cannot be
	// picked.
	MinimumBase  decimal.Decimal
	MinimumGST   decimal.Decimal
	MinimumTotal decimal.Decimal
	// EnergyWh is the smaller of the van's Spare and the car's capacity: the
	// most this booking can deliver.
	EnergyWh int64
	// Hold is rule 14 before the wallet cap: F + the larger of M and the
	// price of EnergyWh, plus GST, plus B.
	HoldBase     decimal.Decimal
	HoldGST      decimal.Decimal
	SafetyBuffer decimal.Decimal
	HoldAmount   decimal.Decimal
	// MinimumBuysWh is what M buys at the customer's price (0 when the price
	// is 0); MinimumBuysPercent is that as a share of the car's battery.
	MinimumBuysWh      int64
	MinimumBuysPercent decimal.Decimal
	// GroupPrice: a customer-group override price applies.
	GroupPrice bool
}

func money(value decimal.Decimal) decimal.Decimal { return value.Round(2) }

func gstOf(base, percent decimal.Decimal) decimal.Decimal {
	return money(base.Mul(percent).Div(hundred))
}

// slabFor returns the 1-based slab that holds a road distance. Slabs come
// ordered from the shortest; a distance past the last bounded slab has none.
func slabFor(slabs []cowpricing.ResolvedSlab, meters int) (int, cowpricing.ResolvedSlab, bool) {
	for index, slab := range slabs {
		if meters >= slab.FromMeters && (slab.ToMeters == nil || meters < *slab.ToMeters) {
			return index + 1, slab, true
		}
	}
	return 0, cowpricing.ResolvedSlab{}, false
}

// QuoteVan prices one van. It returns a Hidden* reason instead of a quote
// when the van must not be listed.
func QuoteVan(input QuoteInput) (Quote, string) {
	ordinal, slab, ok := slabFor(input.Price.Slabs, input.RoadMeters)
	if !ok {
		return Quote{}, HiddenPastLastSlab
	}
	gstPercent := input.Price.GST.SGSTRate.Add(input.Price.GST.CGSTRate).Add(input.Price.GST.IGSTRate)
	price := input.Price.PricePerUnit
	quote := Quote{
		SlabOrdinal: ordinal, SlabFromMeters: slab.FromMeters, SlabToMeters: slab.ToMeters,
		VisitFees: money(input.Price.VisitFees()), MinimumCharge: money(slab.MinimumCharge),
		PricePerKWh: price, GSTPercent: gstPercent, SafetyBuffer: money(input.Policy.SafetyBufferAmount),
		GroupPrice: input.Price.AppliedUserGroup != nil,
	}
	if price.IsPositive() {
		buys := quote.MinimumCharge.Div(price).Mul(thousand).Ceil()
		quote.MinimumBuysWh = buys.IntPart()
		if input.CarCapacityWh > 0 {
			quote.MinimumBuysPercent = buys.Mul(hundred).Div(decimal.NewFromInt(input.CarCapacityWh)).Round(0)
		}
		// MC1: Spare must cover what M buys, plus the margin.
		if input.Settings.MinimumChargeCheck {
			needed := buys.Mul(hundred.Add(input.Settings.MinimumChargeMarginPercent)).Div(hundred)
			if decimal.NewFromInt(input.SpareWh).LessThan(needed) {
				return Quote{}, HiddenMinimumCharge
			}
		}
	}
	quote.MinimumBase = quote.VisitFees.Add(quote.MinimumCharge)
	quote.MinimumGST = gstOf(quote.MinimumBase, gstPercent)
	quote.MinimumTotal = quote.MinimumBase.Add(quote.MinimumGST)

	quote.EnergyWh = min(input.SpareWh, input.CarCapacityWh)
	if quote.EnergyWh < 0 {
		quote.EnergyWh = 0
	}
	energyPrice := money(price.Mul(decimal.NewFromInt(quote.EnergyWh)).Div(thousand))
	quote.HoldBase = quote.VisitFees.Add(decimal.Max(quote.MinimumCharge, energyPrice))
	quote.HoldGST = gstOf(quote.HoldBase, gstPercent)
	quote.HoldAmount = quote.HoldBase.Add(quote.HoldGST).Add(quote.SafetyBuffer)
	return quote, ""
}
