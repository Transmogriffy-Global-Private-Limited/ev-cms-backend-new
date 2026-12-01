package customerauth

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestEstablishedHALCommandIdentityConflicts(t *testing.T) {
	authoritative := uuid.New()
	different := uuid.New()
	zero := uuid.Nil
	for _, test := range []struct {
		name     string
		recorded *uuid.UUID
		want     bool
	}{
		{name: "unknown nil", recorded: nil, want: false},
		{name: "invalid historical zero", recorded: &zero, want: false},
		{name: "same nonzero", recorded: &authoritative, want: false},
		{name: "different nonzero", recorded: &different, want: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := establishedHALCommandIdentityConflicts(test.recorded, authoritative); got != test.want {
				t.Fatalf("conflict=%v, want %v", got, test.want)
			}
		})
	}
}

// The wire and database may carry only six fractional second digits even if
// incoming HAL evidence contains nine. This test uses deliberate nanoseconds
// so that replay safety never depends on operating-system clock granularity.
func TestSamePostgresStartInstant(t *testing.T) {
	stored := time.Date(2026, 12, 1, 11, 47, 58, 123456000, time.UTC)
	for _, tc := range []struct {
		name     string
		reported time.Time
		want     bool
	}{
		{name: "exact", reported: stored, want: true},
		{name: "same instant different offset", reported: stored.In(time.FixedZone("IST", 5*3600+30*60)), want: true},
		{name: "positive submicrosecond", reported: stored.Add(999 * time.Nanosecond), want: true},
		{name: "negative submicrosecond", reported: stored.Add(-999 * time.Nanosecond), want: true},
		{name: "exact positive microsecond conflict", reported: stored.Add(time.Microsecond), want: false},
		{name: "exact negative microsecond conflict", reported: stored.Add(-time.Microsecond), want: false},
		{name: "different instant", reported: stored.Add(time.Second), want: false},
		{name: "unknown instant", reported: time.Time{}, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := samePostgresStartInstant(stored, tc.reported); got != tc.want {
				t.Fatalf("samePostgresStartInstant=%v, want %v", got, tc.want)
			}
		})
	}
	if samePostgresStartInstant(time.Time{}, stored) {
		t.Fatal("missing stored time was treated as a valid replay")
	}
}
