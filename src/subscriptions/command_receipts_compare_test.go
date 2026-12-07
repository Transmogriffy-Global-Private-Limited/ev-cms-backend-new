package subscriptions

import (
	"bytes"
	"encoding/json"
	"testing"
)

// sameResponse reports whether two subscription command results are the same response, by
// comparing their JSON encodings, which is exactly what API clients receive.
//
// reflect.DeepEqual is not used for these results: a time.Time read from PostgreSQL carries
// time.Local, while the same instant decoded from a stored command receipt carries time.UTC
// when the process runs in UTC (Go maps a decoded offset to time.Local only when it matches the
// local zone, as it does under Asia/Kolkata). DeepEqual then reports a difference for identical
// responses, so these tests failed under TZ=UTC and passed under TZ=Asia/Kolkata.
func sameResponse(t *testing.T, want, got any) bool {
	t.Helper()
	wantJSON, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("encode expected response: %v", err)
	}
	gotJSON, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("encode actual response: %v", err)
	}
	if bytes.Equal(wantJSON, gotJSON) {
		return true
	}
	t.Logf("expected response: %s", wantJSON)
	t.Logf("actual response:   %s", gotJSON)
	return false
}
