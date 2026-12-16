package maps

import (
	"context"
	"math"
)

// DummyProviderName is the provider that needs no account: road distance is
// the straight line times DummyRoadFactor, at DummySpeedKMH. The same points
// always give the same answer, so tests and demos repeat. It counts no quota.
const (
	DummyProviderName = "dummy"
	DummyRoadFactor   = 1.4
	DummySpeedKMH     = 20.0
	dummyMaxOrigins   = 100
)

type dummyProvider struct{}

func newDummyProvider(Options) (Provider, error) { return dummyProvider{}, nil }

func (dummyProvider) Name() string { return DummyProviderName }

// MayStoreDistance is true: the dummy's numbers are our own arithmetic.
func (dummyProvider) MayStoreDistance() bool { return true }

func (dummyProvider) MaxOrigins() int { return dummyMaxOrigins }

func (dummyProvider) Matrix(ctx context.Context, origins []Point, destination Point) ([]Leg, error) {
	if err := ctx.Err(); err != nil {
		return nil, ErrUnavailable
	}
	legs := make([]Leg, len(origins))
	for i, origin := range origins {
		legs[i] = dummyLeg(origin, destination)
	}
	return legs, nil
}

func (dummyProvider) Route(ctx context.Context, from, to Point) (Leg, error) {
	if err := ctx.Err(); err != nil {
		return Leg{}, ErrUnavailable
	}
	return dummyLeg(from, to), nil
}

// dummyLeg rounds to whole metres and seconds.
func dummyLeg(from, to Point) Leg {
	meters := math.Round(StraightLineMeters(from, to) * DummyRoadFactor)
	seconds := math.Round(meters / (DummySpeedKMH * 1000 / 3600))
	return Leg{DistanceMeters: int(meters), DurationSeconds: int(seconds), Found: true}
}
