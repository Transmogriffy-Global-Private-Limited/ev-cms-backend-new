package cpoanalytics

import (
	"testing"
	"time"
)

func TestPeriods(t *testing.T) {
	// 20:00 UTC on 21 December is already 22 December in India.
	now := time.Date(2026, 12, 21, 20, 0, 0, 0, time.UTC)
	for _, c := range []struct{ name, from, to, wantFrom, wantTo, previousFrom, previousTo string }{
		{"this month so far", "", "", "2026-12-01", "2026-12-22", "2026-11-01", "2026-11-22"},
		{"whole month", "2026-11-01", "2026-11-30", "2026-11-01", "2026-11-30", "2026-10-01", "2026-10-31"},
		{"30 days into a 28-day month", "2026-03-01", "2026-03-30", "2026-03-01", "2026-03-30", "2026-02-01", "2026-02-28"},
		{"any seven days", "2026-12-10", "2026-12-16", "2026-12-10", "2026-12-16", "2026-12-03", "2026-12-09"},
		{"one day", "2026-12-22", "2026-12-22", "2026-12-22", "2026-12-22", "2026-12-21", "2026-12-21"},
		{"two months", "2026-10-01", "2026-11-30", "2026-10-01", "2026-11-30", "2026-08-01", "2026-09-30"},
	} {
		period, previous, err := Query{From: c.from, To: c.to}.resolve(now)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if period.From != c.wantFrom || period.To != c.wantTo || previous.From != c.previousFrom || previous.To != c.previousTo {
			t.Errorf("%s: %s..%s against %s..%s", c.name, period.From, period.To, previous.From, previous.To)
		}
	}
	for _, bad := range []Query{{From: "2026-12-01"}, {From: "x", To: "2026-12-01"}, {From: "2026-12-02", To: "2026-12-01"}, {From: "2027-01-01", To: "2027-01-02"}, {From: "2025-01-01", To: "2026-01-02"}} {
		if _, _, err := bad.resolve(now); err == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}
	if _, _, err := (Query{From: "2025-01-01", To: "2026-01-01"}).resolve(now); err != nil {
		t.Errorf("366 days refused: %v", err)
	}
	sunday := time.Date(2026, 12, 20, 0, 0, 0, 0, India)
	if got := BucketWeek.start(sunday).Format(dateLayout); got != "2026-12-14" {
		t.Errorf("week of Sunday 20 December starts %s, want Monday 14", got)
	}
}
