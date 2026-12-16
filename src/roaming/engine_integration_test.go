package roaming

import (
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/maps"
	"github.com/google/uuid"
)

// TestZoneForPinAndPriceVansPostgres: the pin finds the nearest ROAMING
// Zone; eligible vans are priced nearest first; a van past the last slab, a
// van with a stale battery and an excluded van are left out.
func TestZoneForPinAndPriceVansPostgres(t *testing.T) {
	f := newFixture(t)
	now := time.Now().UTC()
	pin := maps.Point{Latitude: zoneLat + 0.01, Longitude: zoneLng}

	// A second, overlapping Zone without a ROAMING price never wins, and
	// one far away is not used.
	if _, ok, err := ZoneForPin(f.database, f.cpo.ID, maps.Point{Latitude: 25.0, Longitude: 85.0}, nil, now); err != nil || ok {
		t.Fatalf("far pin: ok %v err %v", ok, err)
	}
	zone, ok, err := ZoneForPin(f.database, f.cpo.ID, pin, nil, now)
	if err != nil || !ok || zone.ID != f.zone.ID || zone.Name != "Central" || len(zone.Price.Slabs) != 3 || !zone.Policy.SafetyBufferAmount.Equal(d("50")) {
		t.Fatalf("zone for pin: %+v %v %v", zone, ok, err)
	}

	near := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)  // ~0.2 km road
	mid := f.van(f.zone.ID, zoneLat-0.02, zoneLng, 50)    // ~3.3 km straight, x1.4 road
	far := f.van(f.zone.ID, zoneLat-0.1, zoneLng, 50)     // ~12.2 km straight: road past 15 km
	stale := f.van(f.zone.ID, zoneLat+0.011, zoneLng, 50) // reading too old
	f.exec(`UPDATE cow_unit_telemetry SET observed_at = observed_at - interval '31 minutes' WHERE unit_id = ?`, stale.unitID)

	car := Car{CapacityWh: 60000, ConnectorTypes: []string{"CCS2"}}
	result, err := PriceVans(bg, f.database, f.maps, PriceRequest{CPOID: f.cpo.ID, CustomerID: uuid.New(), Zone: zone, Pin: pin, Car: car, Now: time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
	if result.Answer.Provider != "dummy" || len(result.Vans) != 2 || result.Vans[0].Van.UnitID != near.unitID || result.Vans[1].Van.UnitID != mid.unitID {
		t.Fatalf("priced vans: %+v hidden %v", result.Vans, result.Hidden)
	}
	if result.Hidden[HiddenPastLastSlab] != 1 {
		t.Fatalf("hidden: %v (far van %s)", result.Hidden, far.code)
	}
	first := result.Vans[0]
	// 40 kWh x 0.9 = 36 kWh Spare; slab 1 (min 100); hold = 100 + max(100,
	// 36 x 20 = 720) = 820 + 18% = 967.60 + B 50 = 1017.60.
	if first.Van.SpareWh != 36000 || first.Quote.SlabOrdinal != 1 || !first.Quote.HoldAmount.Equal(d("1017.6")) || !first.Quote.MinimumTotal.Equal(d("236")) {
		t.Fatalf("first quote: spare %d %+v", first.Van.SpareWh, first.Quote)
	}
	if result.Vans[1].Quote.SlabOrdinal != 2 {
		t.Fatalf("mid slab %d", result.Vans[1].Quote.SlabOrdinal)
	}

	// Excluded and Only.
	result, err = PriceVans(bg, f.database, f.maps, PriceRequest{CPOID: f.cpo.ID, CustomerID: uuid.New(), Zone: zone, Pin: pin, Car: car,
		Exclude: map[uuid.UUID]bool{near.unitID: true}, Now: time.Now().UTC()})
	if err != nil || len(result.Vans) != 1 || result.Vans[0].Van.UnitID != mid.unitID {
		t.Fatalf("exclude: %+v %v", result.Vans, err)
	}
	result, err = PriceVans(bg, f.database, f.maps, PriceRequest{CPOID: f.cpo.ID, CustomerID: uuid.New(), Zone: zone, Pin: pin, Car: car,
		Only: map[uuid.UUID]bool{mid.unitID: true}, Fresh: true, Now: time.Now().UTC()})
	if err != nil || len(result.Vans) != 1 || result.Vans[0].Van.UnitID != mid.unitID {
		t.Fatalf("only: %+v %v", result.Vans, err)
	}
	// A car whose connector no van has sees nothing.
	result, err = PriceVans(bg, f.database, f.maps, PriceRequest{CPOID: f.cpo.ID, CustomerID: uuid.New(), Zone: zone, Pin: pin,
		Car: Car{CapacityWh: 60000, ConnectorTypes: []string{"TYPE2"}}, Now: time.Now().UTC()})
	if err != nil || len(result.Vans) != 0 {
		t.Fatalf("connector: %+v %v", result.Vans, err)
	}
}
