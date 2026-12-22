package roaming

import (
	"encoding/json"
	"regexp"
	"testing"
)

var clockOffset = regexp.MustCompile(`"\w+":"\d{4}-\d\d-\d\dT[^"]*[+-]\d\d:\d\d"`)

// wantUTC checks that every time in an answer is in UTC (ends in Z). The
// database gives times in the server's zone, so the check bites wherever that
// is not UTC, as on CI and on the live server.
func wantUTC(t *testing.T, answer any) {
	t.Helper()
	raw, err := json.Marshal(answer)
	if err != nil {
		t.Fatal(err)
	}
	if local := clockOffset.FindAllString(string(raw), -1); len(local) > 0 {
		t.Errorf("times not in UTC: %v", local)
	}
}
