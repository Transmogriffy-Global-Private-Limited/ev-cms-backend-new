package roaming

import (
	"context"
	"sort"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/maps"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// MaxSearchVans caps the vans one search prices (decision 2026-12-16): the
// nearest by straight line after the prefilter. A Zone rarely has more.
const MaxSearchVans = maps.MaxMatrixVans

// MapsPlug is the part of the maps service the engine uses.
type MapsPlug interface {
	Matrix(ctx context.Context, request maps.MatrixRequest) (maps.MatrixResult, error)
	// Route is one road leg: the distance driven before an en-route cancel.
	Route(ctx context.Context, from, to maps.Point) (maps.RouteResult, error)
}

// Car is what the quote needs from the customer's car.
type Car struct {
	CapacityWh     int64
	ConnectorTypes []string
}

// PricedVan is one van with its road answer and quote.
type PricedVan struct {
	Van   cowfleet.RoamingVan
	Leg   maps.VanLeg
	Quote Quote
}

// PriceRequest asks for the priced vans of one Zone for one customer.
type PriceRequest struct {
	CPOID      uuid.UUID
	CustomerID uuid.UUID
	Zone       ServiceZone
	Pin        maps.Point
	Car        Car
	// Exclude hides vans (already tried in this booking).
	Exclude map[uuid.UUID]bool
	// Only limits the result to these vans (the tap's re-check); nil = all.
	Only map[uuid.UUID]bool
	// Fresh is the tap's one fresh lookup (rule 28).
	Fresh bool
	// Office: an office assign's lookup, outside the customer's limit.
	Office bool
	Now    time.Time
}

// PriceResult is the priced vans, nearest by road first, and the provider
// that answered (empty when no van needed a lookup).
type PriceResult struct {
	Answer maps.Answer
	Vans   []PricedVan
	// Hidden counts why eligible vans were left out, for logs and tests.
	Hidden map[string]int
}

// PriceVans runs rule 6, the straight-line prefilter and one matrix lookup
// (rule 28), and prices every van that is left (rule 14). It reads without
// locks; a tap checks again under the CPO lock. A maps failure is returned
// as is: the caller shows no quote (rule 5).
func PriceVans(ctx context.Context, database *gorm.DB, plug MapsPlug, request PriceRequest) (PriceResult, error) {
	result := PriceResult{Hidden: map[string]int{}}
	vans, err := cowfleet.RoamingVans(database, cowfleet.RoamingEligibilityInput{
		CPOID: request.CPOID, ZoneID: request.Zone.ID, CarConnectorTypes: request.Car.ConnectorTypes,
		Settings: request.Zone.Settings, Now: request.Now,
	})
	if err != nil {
		return result, err
	}
	// Road km is never shorter than the straight line, so a van whose
	// straight line is already past the last bounded slab cannot be priced.
	var limit *int
	if slabs := request.Zone.Price.Slabs; len(slabs) > 0 {
		limit = slabs[len(slabs)-1].ToMeters
	}
	type near struct {
		van      cowfleet.RoamingVan
		straight float64
	}
	var candidates []near
	for _, van := range vans {
		if !van.Eligible || request.Exclude[van.UnitID] || (request.Only != nil && !request.Only[van.UnitID]) {
			continue
		}
		straight := maps.StraightLineMeters(maps.Point{Latitude: *van.Latitude, Longitude: *van.Longitude}, request.Pin)
		if limit != nil && straight >= float64(*limit) {
			result.Hidden[HiddenPastLastSlab]++
			continue
		}
		candidates = append(candidates, near{van: van, straight: straight})
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].straight < candidates[j].straight })
	if len(candidates) > MaxSearchVans {
		candidates = candidates[:MaxSearchVans]
	}
	if len(candidates) == 0 {
		return result, nil
	}
	origins := make([]maps.Van, len(candidates))
	for i, candidate := range candidates {
		origins[i] = maps.Van{UnitID: candidate.van.UnitID, Point: maps.Point{Latitude: *candidate.van.Latitude, Longitude: *candidate.van.Longitude}}
	}
	matrix, err := plug.Matrix(ctx, maps.MatrixRequest{
		CPOID: request.CPOID, CustomerID: request.CustomerID, Destination: request.Pin, Vans: origins,
		Fresh: request.Fresh, Office: request.Office, Limits: request.Zone.Settings.MapsLimits(),
	})
	if err != nil {
		return result, err
	}
	result.Answer = matrix.Answer
	for i, candidate := range candidates {
		leg := matrix.Legs[i]
		if !leg.Found {
			result.Hidden[HiddenNoRoute]++
			continue
		}
		quote, hidden := QuoteVan(QuoteInput{
			Price: request.Zone.Price, Policy: request.Zone.Policy, Settings: request.Zone.Settings,
			RoadMeters: leg.DistanceMeters, SpareWh: candidate.van.SpareWh, CarCapacityWh: request.Car.CapacityWh,
		})
		if hidden != "" {
			result.Hidden[hidden]++
			continue
		}
		result.Vans = append(result.Vans, PricedVan{Van: candidate.van, Leg: leg, Quote: quote})
	}
	sort.SliceStable(result.Vans, func(i, j int) bool {
		if result.Vans[i].Leg.DistanceMeters != result.Vans[j].Leg.DistanceMeters {
			return result.Vans[i].Leg.DistanceMeters < result.Vans[j].Leg.DistanceMeters
		}
		return result.Vans[i].Van.UnitCode < result.Vans[j].Van.UnitCode
	})
	return result, nil
}
