package maps

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/maps/mapstest"
)

func TestDummyProviderIsDeterministicStraightLineTimesFactor(t *testing.T) {
	t.Parallel()
	provider, err := DefaultRegistry().New(DummyProviderName, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if provider.Name() != "dummy" || !provider.MayStoreDistance() || provider.MaxOrigins() < 10 {
		t.Fatalf("dummy properties: %s %v %d", provider.Name(), provider.MayStoreDistance(), provider.MaxOrigins())
	}
	straight := StraightLineMeters(TestCallFrom, TestCallTo)
	if straight < 8000 || straight > 9000 {
		t.Fatalf("straight line Esplanade to Sector V = %.0f m, want about 8.5 km", straight)
	}
	leg, err := provider.Route(context.Background(), TestCallFrom, TestCallTo)
	if err != nil {
		t.Fatal(err)
	}
	wantMeters := int(math.Round(straight * 1.4))
	wantSeconds := int(math.Round(float64(wantMeters) / (20000.0 / 3600)))
	if !leg.Found || leg.DistanceMeters != wantMeters || leg.DurationSeconds != wantSeconds {
		t.Fatalf("dummy leg = %+v, want %d m %d s", leg, wantMeters, wantSeconds)
	}
	legs, err := provider.Matrix(context.Background(), []Point{TestCallFrom, TestCallTo, TestCallFrom}, TestCallTo)
	if err != nil {
		t.Fatal(err)
	}
	if len(legs) != 3 || legs[0] != leg || legs[2] != leg || legs[1].DistanceMeters != 0 || !legs[1].Found {
		t.Fatalf("dummy matrix = %+v", legs)
	}
	// A road distance is never shorter than the straight line (prefilter).
	if float64(leg.DistanceMeters) < straight {
		t.Fatal("dummy road distance is shorter than the straight line")
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := provider.Route(cancelled, TestCallFrom, TestCallTo); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("cancelled route: %v", err)
	}
}

func TestPointValid(t *testing.T) {
	t.Parallel()
	for _, point := range []Point{{0, 0}, {90, 180}, {-90, -180}, {22.5, 88.3}} {
		if !point.Valid() {
			t.Fatalf("%+v should be valid", point)
		}
	}
	for _, point := range []Point{{91, 0}, {0, 181}, {math.NaN(), 0}, {0, math.Inf(1)}} {
		if point.Valid() {
			t.Fatalf("%+v should be invalid", point)
		}
	}
}

func TestRegistry(t *testing.T) {
	t.Parallel()
	registry := DefaultRegistry()
	if names := registry.Names(); len(names) != 1 || names[0] != DummyProviderName {
		t.Fatalf("built-in providers = %v, want only dummy until a company is chosen", names)
	}
	if _, err := registry.New("acme", nil, nil); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("unknown provider: %v", err)
	}
	registry.Register("liar", func(Options) (Provider, error) { return dummyProvider{}, nil })
	if _, err := registry.New("liar", nil, nil); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("adapter with another name: %v", err)
	}
	var gotKey string
	registry.Register("keyed", func(options Options) (Provider, error) {
		gotKey = options.APIKey
		if options.APIKey == "" {
			return nil, ErrNotConfigured
		}
		return &fakeProvider{name: "keyed"}, nil
	})
	if _, err := registry.New("keyed", map[string]string{}, nil); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("missing key: %v", err)
	}
	if _, err := registry.New("keyed", map[string]string{"keyed": "k-1", "other": "k-2"}, nil); err != nil || gotKey != "k-1" {
		t.Fatalf("key slot: %v %q", err, gotKey)
	}
	for _, bad := range []string{"", "a", "Acme", "1acme", "ac-me", strings.Repeat("a", 41)} {
		func() {
			defer func() {
				if recover() == nil {
					t.Fatalf("Register(%q) did not panic", bad)
				}
			}()
			registry.Register(bad, newDummyProvider)
		}()
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("duplicate Register did not panic")
			}
		}()
		registry.Register(DummyProviderName, newDummyProvider)
	}()
}

func TestHTTPClientMapsErrorsWithoutLeakingURLOrKey(t *testing.T) {
	t.Parallel()
	server := mapstest.New(t)
	client := NewHTTPClient(300 * time.Millisecond)
	url := server.URL + "/matrix?key=SECRET-KEY-123"
	ctx := context.Background()

	server.Enqueue(mapstest.JSON(`{"rows":[{"m":1234}]}`))
	var out struct {
		Rows []struct {
			M int `json:"m"`
		} `json:"rows"`
	}
	if err := client.PostJSON(ctx, url, http.Header{"X-Goog-Api-Key": {"SECRET-KEY-123"}}, map[string]int{"n": 1}, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Rows) != 1 || out.Rows[0].M != 1234 {
		t.Fatalf("decoded %+v", out)
	}
	requests := server.Requests()
	if len(requests) != 1 || requests[0].Method != http.MethodPost || requests[0].Path != "/matrix" ||
		requests[0].Header.Get("X-Goog-Api-Key") != "SECRET-KEY-123" || requests[0].Header.Get("Content-Type") != "application/json" ||
		string(requests[0].Body) != `{"n":1}` {
		t.Fatalf("request seen by fake: %+v", requests)
	}

	cases := []struct {
		response mapstest.Response
		want     error
	}{
		{mapstest.Status(http.StatusUnauthorized), ErrKey},
		{mapstest.Status(http.StatusForbidden), ErrKey},
		{mapstest.Status(http.StatusTooManyRequests), ErrQuota},
		{mapstest.Status(http.StatusInternalServerError), ErrUnavailable},
		{mapstest.Status(http.StatusServiceUnavailable), ErrUnavailable},
		{mapstest.Status(http.StatusBadRequest), ErrRejected},
		{mapstest.JSON(`not json`), ErrUnavailable},
		{mapstest.JSON(`{"big":"` + strings.Repeat("x", maxResponseBytes) + `"}`), ErrUnavailable},
		{mapstest.Response{Status: http.StatusOK, Body: `{}`, Delay: 2 * time.Second}, ErrUnavailable},
	}
	for i, tc := range cases {
		server.Enqueue(tc.response)
		err := client.GetJSON(ctx, url, nil, &out)
		if !errors.Is(err, tc.want) {
			t.Fatalf("case %d: got %v, want %v", i, err, tc.want)
		}
		if strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), server.URL) || strings.Contains(err.Error(), "fake") {
			t.Fatalf("case %d: error leaks request details: %v", i, err)
		}
	}
	if err := client.GetJSON(ctx, "http://127.0.0.1:1/?key=SECRET", nil, &out); !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("connection refused: %v", err)
	}
}

func TestStatusError(t *testing.T) {
	t.Parallel()
	if statusError(200) != nil || statusError(204) != nil {
		t.Fatal("2xx must not be an error")
	}
	if !errors.Is(statusError(404), ErrRejected) || !errors.Is(statusError(502), ErrUnavailable) {
		t.Fatal("status mapping")
	}
}
