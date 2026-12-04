package cowpricing

import (
	"errors"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/shopspring/decimal"
)

func code(err error) string {
	var apiErr *auth.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Code
	}
	if err != nil {
		return "unexpected: " + err.Error()
	}
	return ""
}

func dec(value string) *decimal.Decimal {
	parsed := decimal.RequireFromString(value)
	return &parsed
}

func km(value float64) *float64 { return &value }

func roamingRequest() PriceVersionRequest {
	return PriceVersionRequest{
		PriceType: "energy", PricePerUnit: dec("22.5"), TransportFee: dec("120"), VisitFee: dec("30"),
		Slabs: []SlabRequest{
			{FromKM: km(0), ToKM: km(3), MinimumCharge: dec("0")},
			{FromKM: km(3), ToKM: km(10.5), MinimumCharge: dec("150")},
			{FromKM: km(10.5), MinimumCharge: dec("200.50")},
		},
	}
}

func TestValidatePriceRequest(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	input, err := validatePriceRequest(roamingRequest(), ChannelRoaming, false, now)
	if err != nil {
		t.Fatalf("valid ROAMING request: %v", err)
	}
	if !input.effectiveFrom.Equal(now) || input.units == nil || *input.units != "kwh" || len(input.slabs) != 3 ||
		input.slabs[1].fromMeters != 3000 || *input.slabs[1].toMeters != 10500 || input.slabs[2].toMeters != nil {
		t.Fatalf("input = %+v", input)
	}
	fixed, err := validatePriceRequest(PriceVersionRequest{PriceType: "sessions", PricePerUnit: dec("99")}, ChannelFixed, false, now)
	if err != nil || fixed.units != nil {
		t.Fatalf("FIXED sessions = %+v, %v", fixed, err)
	}
	minutes, err := validatePriceRequest(PriceVersionRequest{PriceType: "time", PricePerUnit: dec("2.5")}, ChannelFixed, false, now)
	if err != nil || *minutes.units != "minutes" {
		t.Fatalf("FIXED time = %+v, %v", minutes, err)
	}

	cases := []struct {
		name    string
		mutate  func(*PriceVersionRequest)
		channel string
		group   bool
		want    string
	}{
		{"roaming time", func(r *PriceVersionRequest) { r.PriceType = "time" }, ChannelRoaming, false, "roaming_price_type_energy_only"},
		{"bad type", func(r *PriceVersionRequest) { r.PriceType = "kwh" }, ChannelRoaming, false, "invalid_price_type"},
		{"no price", func(r *PriceVersionRequest) { r.PricePerUnit = nil }, ChannelRoaming, false, "invalid_price_per_unit"},
		{"negative price", func(r *PriceVersionRequest) { r.PricePerUnit = dec("-1") }, ChannelRoaming, false, "invalid_price_per_unit"},
		{"price scale", func(r *PriceVersionRequest) { r.PricePerUnit = dec("1.23456") }, ChannelRoaming, false, "invalid_price_per_unit"},
		{"price cap", func(r *PriceVersionRequest) { r.PricePerUnit = dec("10000.0001") }, ChannelRoaming, false, "invalid_price_per_unit"},
		{"no transport", func(r *PriceVersionRequest) { r.TransportFee = nil }, ChannelRoaming, false, "invalid_transport_fee"},
		{"visit scale", func(r *PriceVersionRequest) { r.VisitFee = dec("1.001") }, ChannelRoaming, false, "invalid_visit_fee"},
		{"no slabs", func(r *PriceVersionRequest) { r.Slabs = nil }, ChannelRoaming, false, "invalid_slabs"},
		{"gap", func(r *PriceVersionRequest) { r.Slabs[1].FromKM = km(4) }, ChannelRoaming, false, "invalid_slabs"},
		{"not from zero", func(r *PriceVersionRequest) { r.Slabs[0].FromKM = km(1) }, ChannelRoaming, false, "invalid_slabs"},
		{"open middle", func(r *PriceVersionRequest) { r.Slabs[1].ToKM = nil }, ChannelRoaming, false, "invalid_slabs"},
		{"empty band", func(r *PriceVersionRequest) { r.Slabs[0].ToKM = km(0) }, ChannelRoaming, false, "invalid_slabs"},
		{"km scale", func(r *PriceVersionRequest) { r.Slabs[0].ToKM = km(3.0001) }, ChannelRoaming, false, "invalid_slabs"},
		{"slab minimum", func(r *PriceVersionRequest) { r.Slabs[2].MinimumCharge = nil }, ChannelRoaming, false, "invalid_slabs"},
		{"group fees", func(r *PriceVersionRequest) { r.Slabs = nil }, ChannelRoaming, true, "fees_not_allowed"},
		{"group slabs", func(r *PriceVersionRequest) { r.TransportFee, r.VisitFee = nil, nil }, ChannelRoaming, true, "slabs_not_allowed"},
		{"fixed fees", func(r *PriceVersionRequest) { r.Slabs = nil }, ChannelFixed, false, "fees_not_allowed"},
		{"past", func(r *PriceVersionRequest) { r.EffectiveFrom = ptr(now.Add(-time.Hour)) }, ChannelRoaming, false, "effective_from_in_past"},
		{"too far", func(r *PriceVersionRequest) { r.EffectiveFrom = ptr(now.Add(367 * 24 * time.Hour)) }, ChannelRoaming, false, "effective_from_too_far"},
		{"note", func(r *PriceVersionRequest) { r.Note = string(make([]byte, 501)) }, ChannelRoaming, false, "invalid_note"},
	}
	for _, tc := range cases {
		request := roamingRequest()
		request.Slabs = append([]SlabRequest{}, request.Slabs...)
		tc.mutate(&request)
		_, err := validatePriceRequest(request, tc.channel, tc.group, now)
		if got := code(err); got != tc.want {
			t.Errorf("%s: code = %q, want %q", tc.name, got, tc.want)
		}
	}

	// A slightly past effective_from (clock skew) starts now; a future one is kept.
	skewed := roamingRequest()
	skewed.EffectiveFrom = ptr(now.Add(-time.Minute))
	if input, err := validatePriceRequest(skewed, ChannelRoaming, false, now); err != nil || !input.effectiveFrom.Equal(now) {
		t.Fatalf("skewed = %v, %v", input.effectiveFrom, err)
	}
	later := roamingRequest()
	later.EffectiveFrom = ptr(now.Add(time.Hour).In(time.FixedZone("IST", 19800)))
	if input, err := validatePriceRequest(later, ChannelRoaming, false, now); err != nil || !input.effectiveFrom.Equal(now.Add(time.Hour)) {
		t.Fatalf("later = %v, %v", input.effectiveFrom, err)
	}
	group, err := validatePriceRequest(PriceVersionRequest{PriceType: "energy", PricePerUnit: dec("18")}, ChannelRoaming, true, now)
	if err != nil || group.transportFee != nil || len(group.slabs) != 0 {
		t.Fatalf("group override = %+v, %v", group, err)
	}
}

func TestSlabFor(t *testing.T) {
	to3, to10 := 3000, 10500
	price := ResolvedZonePrice{Slabs: []ResolvedSlab{
		{FromMeters: 0, ToMeters: &to3, MinimumCharge: decimal.Zero},
		{FromMeters: 3000, ToMeters: &to10, MinimumCharge: decimal.NewFromInt(150)},
	}}
	cases := []struct {
		km     float64
		ok     bool
		minimu int64
	}{{0, true, 0}, {2.999, true, 0}, {3, true, 150}, {10.499, true, 150}, {10.5, false, 0}, {-1, false, 0}}
	for _, tc := range cases {
		slab, ok := price.SlabFor(tc.km)
		if ok != tc.ok || (ok && !slab.MinimumCharge.Equal(decimal.NewFromInt(tc.minimu))) {
			t.Errorf("SlabFor(%v) = %+v, %v", tc.km, slab, ok)
		}
	}
	open := ResolvedZonePrice{Slabs: []ResolvedSlab{{FromMeters: 0, MinimumCharge: decimal.NewFromInt(50)}}}
	if _, ok := open.SlabFor(900); !ok {
		t.Fatal("open-ended slab must cover any distance")
	}
	fees := ResolvedZonePrice{TransportFee: dec("120"), VisitFee: dec("30.5")}
	if !fees.VisitFees().Equal(decimal.RequireFromString("150.5")) || !(ResolvedZonePrice{}).VisitFees().IsZero() {
		t.Fatal("VisitFees")
	}
}

func TestValidatePolicyRequest(t *testing.T) {
	wait, geofence, yes, no := 15, 150, true, false
	valid := RoamingPolicyRequest{NoShowWaitMinutes: &wait, ArrivalGeofenceMeters: &geofence, SafetyBufferAmount: dec("25"),
		EnRouteCancelChargesVisitFees: &yes, NoShowChargesVisitFees: &no}
	if input, err := validatePolicyRequest(valid); err != nil || input.wait != 15 || !input.enRouteF || input.noShowF {
		t.Fatalf("valid policy = %+v, %v", input, err)
	}
	zero, big := 0, 5001
	cases := []struct {
		mutate func(*RoamingPolicyRequest)
		want   string
	}{
		{func(r *RoamingPolicyRequest) { r.NoShowWaitMinutes = nil }, "invalid_no_show_wait_minutes"},
		{func(r *RoamingPolicyRequest) { r.NoShowWaitMinutes = &zero }, "invalid_no_show_wait_minutes"},
		{func(r *RoamingPolicyRequest) { r.ArrivalGeofenceMeters = &big }, "invalid_arrival_geofence_meters"},
		{func(r *RoamingPolicyRequest) { r.SafetyBufferAmount = nil }, "invalid_safety_buffer_amount"},
		{func(r *RoamingPolicyRequest) { r.SafetyBufferAmount = dec("-1") }, "invalid_safety_buffer_amount"},
		{func(r *RoamingPolicyRequest) { r.EnRouteCancelChargesVisitFees = nil }, "invalid_en_route_cancel_charges_visit_fees"},
		{func(r *RoamingPolicyRequest) { r.NoShowChargesVisitFees = nil }, "invalid_no_show_charges_visit_fees"},
	}
	for _, tc := range cases {
		request := valid
		tc.mutate(&request)
		if _, err := validatePolicyRequest(request); code(err) != tc.want {
			t.Errorf("code = %q, want %q", code(err), tc.want)
		}
	}
}

func TestVersionCursorRoundTrip(t *testing.T) {
	cursor := encodeVersionCursor(7)
	if version, ok, err := decodeVersionCursor(*cursor); err != nil || !ok || version != 7 {
		t.Fatalf("cursor = %v %v %v", version, ok, err)
	}
	if _, _, err := decodeVersionCursor("bad!"); code(err) != "invalid_cursor" {
		t.Fatal("bad cursor accepted")
	}
}
