package roaming

import (
	"testing"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowpricing"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func d(value string) decimal.Decimal { return decimal.RequireFromString(value) }

func intPtr(value int) *int { return &value }

// planPrice is the money example of the ROAMING plan: F = 100 (60 + 40),
// slabs 0-3 km min 100, 3-8 km min 150, 8-15 km min 250, 20 per kWh, 18% GST.
func planPrice() cowpricing.ResolvedZonePrice {
	transport, visit := d("60"), d("40")
	return cowpricing.ResolvedZonePrice{
		GST:          cowpricing.ZoneGST{SGSTRate: d("9"), CGSTRate: d("9"), IGSTRate: d("0")},
		PricePerUnit: d("20"), TransportFee: &transport, VisitFee: &visit,
		Slabs: []cowpricing.ResolvedSlab{
			{FromMeters: 0, ToMeters: intPtr(3000), MinimumCharge: d("100")},
			{FromMeters: 3000, ToMeters: intPtr(8000), MinimumCharge: d("150")},
			{FromMeters: 8000, ToMeters: intPtr(15000), MinimumCharge: d("250")},
		},
	}
}

func planInput() QuoteInput {
	return QuoteInput{
		Price: planPrice(), Policy: cowpricing.ResolvedRoamingPolicy{SafetyBufferAmount: d("50")},
		Settings: cowpricing.DefaultRoamingSettings(), RoadMeters: 5000, SpareWh: 30000, CarCapacityWh: 40000,
	}
}

func TestQuoteVanMatchesThePlanExample(t *testing.T) {
	quote, hidden := QuoteVan(planInput())
	if hidden != "" {
		t.Fatalf("hidden %q", hidden)
	}
	checks := map[string][2]decimal.Decimal{
		"F": {quote.VisitFees, d("100")}, "M": {quote.MinimumCharge, d("150")}, "GST %": {quote.GSTPercent, d("18")},
		"minimum base": {quote.MinimumBase, d("250")}, "minimum GST": {quote.MinimumGST, d("45")}, "minimum total": {quote.MinimumTotal, d("295")},
		"hold base": {quote.HoldBase, d("700")}, "hold GST": {quote.HoldGST, d("126")}, "hold": {quote.HoldAmount, d("876")},
		"buys %": {quote.MinimumBuysPercent, d("19")},
	}
	for name, pair := range checks {
		if !pair[0].Equal(pair[1]) {
			t.Errorf("%s = %s, want %s", name, pair[0], pair[1])
		}
	}
	if quote.SlabOrdinal != 2 || quote.EnergyWh != 30000 || quote.MinimumBuysWh != 7500 || quote.GroupPrice {
		t.Fatalf("slab %d energy %d buys %d group %v", quote.SlabOrdinal, quote.EnergyWh, quote.MinimumBuysWh, quote.GroupPrice)
	}
}

func TestQuoteVanEdges(t *testing.T) {
	// A small car: the energy part is the car, and M can win over it.
	input := planInput()
	input.CarCapacityWh = 5000 // 5 kWh x 20 = 100 < M 150
	quote, _ := QuoteVan(input)
	if quote.EnergyWh != 5000 || !quote.HoldBase.Equal(d("250")) || !quote.HoldAmount.Equal(d("345")) {
		t.Fatalf("small car: energy %d hold base %s hold %s", quote.EnergyWh, quote.HoldBase, quote.HoldAmount)
	}
	// Slab edges: 3000 m is the second slab; 15000 m is past the last one.
	input = planInput()
	input.RoadMeters = 3000
	if quote, _ := QuoteVan(input); quote.SlabOrdinal != 2 {
		t.Fatalf("3000 m slab %d", quote.SlabOrdinal)
	}
	input.RoadMeters = 15000
	if _, hidden := QuoteVan(input); hidden != HiddenPastLastSlab {
		t.Fatalf("15000 m hidden %q", hidden)
	}
	// An open last slab prices any distance.
	input.Price.Slabs[2].ToMeters = nil
	if quote, hidden := QuoteVan(input); hidden != "" || quote.SlabOrdinal != 3 {
		t.Fatalf("open slab: %d %q", quote.SlabOrdinal, hidden)
	}
	// MC1: M 150 at 20/kWh buys 7.5 kWh; Spare 7.499 kWh fails, 7.5 passes;
	// a 10% margin needs 8.25 kWh; the check off lets it through.
	input = planInput()
	input.SpareWh = 7499
	if _, hidden := QuoteVan(input); hidden != HiddenMinimumCharge {
		t.Fatalf("MC1 7499: %q", hidden)
	}
	input.SpareWh = 7500
	if _, hidden := QuoteVan(input); hidden != "" {
		t.Fatalf("MC1 7500: %q", hidden)
	}
	input.Settings.MinimumChargeMarginPercent = d("10")
	input.SpareWh = 8249
	if _, hidden := QuoteVan(input); hidden != HiddenMinimumCharge {
		t.Fatalf("MC1 margin 8249: %q", hidden)
	}
	input.Settings.MinimumChargeCheck = false
	if _, hidden := QuoteVan(input); hidden != "" {
		t.Fatalf("MC1 off: %q", hidden)
	}
	// A zero price: M buys nothing measurable, MC1 cannot apply, hold = F + M.
	input = planInput()
	input.Price.PricePerUnit = decimal.Zero
	quote, hidden := QuoteVan(input)
	if hidden != "" || quote.MinimumBuysWh != 0 || !quote.HoldBase.Equal(d("250")) {
		t.Fatalf("zero price: %q buys %d hold base %s", hidden, quote.MinimumBuysWh, quote.HoldBase)
	}
	// A group price is tagged; B = 0 is allowed.
	input = planInput()
	group := uuid.New()
	input.Price.AppliedUserGroup = &group
	input.Policy.SafetyBufferAmount = decimal.Zero
	if quote, _ := QuoteVan(input); !quote.GroupPrice || !quote.HoldAmount.Equal(d("826")) {
		t.Fatalf("group: %v hold %s", quote.GroupPrice, quote.HoldAmount)
	}
	// Paise round half away from zero on GST: base 333.33 at 18% = 60.00.
	if got := gstOf(d("333.33"), d("18")); !got.Equal(d("60")) {
		t.Fatalf("gst rounding %s", got)
	}
}
