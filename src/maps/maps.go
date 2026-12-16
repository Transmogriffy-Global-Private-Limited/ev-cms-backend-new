// Package maps is the server-side road-distance plug for CoW ROAMING (ADR
// 0018 rules 5, 11 and 28). The rest of the backend never talks to a maps
// company directly: it asks this package for a matrix (vans to the
// customer's pin) or a single route (en-route cancel), and gets road metres
// and minutes plus the name of the provider that answered.
//
// Which provider answers is the backend-only maps_provider_setting row,
// changed with cmd/maps-provider and re-read by the running server every 30
// seconds (Service.RunRefresh). Each provider is an adapter behind Provider;
// the dummy adapter (straight line x 1.4 at 20 km/h) needs no account and is
// the starting provider. A real company's adapter only maps its request and
// response onto Provider; caching, caps, usage counters, the 80% quota alert,
// key slots and HTTP error mapping live here and are shared.
//
// A distance is never guessed: when the provider is unusable or fails, the
// caller gets an error and must show no quote (rule 5).
package maps

import (
	"context"
	"errors"
	"fmt"
	"math"
)

// Point is a WGS84 position in decimal degrees.
type Point struct {
	Latitude  float64
	Longitude float64
}

// Valid reports whether the point is a finite latitude/longitude pair.
func (point Point) Valid() bool {
	return !math.IsNaN(point.Latitude) && !math.IsNaN(point.Longitude) &&
		!math.IsInf(point.Latitude, 0) && !math.IsInf(point.Longitude, 0) &&
		point.Latitude >= -90 && point.Latitude <= 90 &&
		point.Longitude >= -180 && point.Longitude <= 180
}

// Leg is one road answer. Found is false when the provider found no road
// route between the two points; the distance and duration are then zero.
type Leg struct {
	DistanceMeters  int
	DurationSeconds int
	Found           bool
}

// Provider is one maps company's adapter. Implementations must be safe for
// concurrent use, must honour ctx, and must return the errors below (wrapped
// is fine) so the shared code can count and report them. They must never put
// an API key, a position or a response body into an error message.
type Provider interface {
	// Name is the lower-case provider name stored in maps_provider_setting.
	Name() string
	// MayStoreDistance reports whether the provider's terms allow keeping a
	// returned distance beyond the short reuse window (rule 11: a booking
	// freezes the km only when this is true; slab and price always).
	MayStoreDistance() bool
	// MaxOrigins is the most origins one Matrix call may carry.
	MaxOrigins() int
	// Matrix returns one Leg per origin, in order, from that origin to the
	// destination (vans to the customer's pin).
	Matrix(ctx context.Context, origins []Point, destination Point) ([]Leg, error)
	// Route returns the road leg from one point to another.
	Route(ctx context.Context, from, to Point) (Leg, error)
}

// Errors every caller and adapter shares. Callers show no quote on any of
// them; the cause is for logs and the provider change command.
var (
	// ErrUnavailable: the provider could not be reached, timed out, failed on
	// its side or answered with something that could not be read.
	ErrUnavailable = errors.New("maps provider unavailable")
	// ErrQuota: the provider refused because a quota or rate limit was hit.
	ErrQuota = errors.New("maps provider quota exceeded")
	// ErrKey: the provider refused the API key (missing, wrong or not
	// allowed for this call).
	ErrKey = errors.New("maps provider rejected the API key")
	// ErrRejected: the provider refused the request itself.
	ErrRejected = errors.New("maps provider rejected the request")
	// ErrNotConfigured: the selected provider is unknown to this build or
	// has no API key in MAPS_<PROVIDER>_API_KEY.
	ErrNotConfigured = errors.New("maps provider not configured")
	// ErrLookupLimit: the customer used up their fresh lookups for the
	// current window (rule 28 cap); cached answers still work.
	ErrLookupLimit = errors.New("maps lookup limit reached for this customer")
	// ErrInvalidRequest: a point is not a valid position, or there are no
	// or too many origins.
	ErrInvalidRequest = errors.New("invalid maps request")
)

func invalidRequest(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidRequest, fmt.Sprintf(format, args...))
}

// earthRadiusMeters matches cowfleet.DistanceKM (Zone circle, FIXED nearby
// list), so the straight-line prefilter and the dummy agree with them.
const earthRadiusMeters = 6371008.8

// StraightLineMeters is the great-circle distance between two points. A road
// distance is never shorter, so it is the prefilter of rule 28.
func StraightLineMeters(a, b Point) float64 {
	toRad := math.Pi / 180
	dLat := (b.Latitude - a.Latitude) * toRad
	dLon := (b.Longitude - a.Longitude) * toRad
	h := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(a.Latitude*toRad)*math.Cos(b.Latitude*toRad)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * earthRadiusMeters * math.Asin(math.Min(1, math.Sqrt(h)))
}
