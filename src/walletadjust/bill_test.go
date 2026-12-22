package walletadjust

import (
	"testing"
	"time"
)

func TestCreditNoteDeadline(t *testing.T) {
	for _, c := range []struct{ billed, end string }{
		{"2027-01-10T10:00:00+05:30", "2027-12-01T00:00:00+05:30"},
		{"2027-03-31T23:59:59+05:30", "2027-12-01T00:00:00+05:30"},
		{"2027-03-31T18:30:00Z", "2028-12-01T00:00:00+05:30"}, // 1 April in India
		{"2026-12-22T10:00:00+05:30", "2027-12-01T00:00:00+05:30"},
	} {
		billed, _ := time.Parse(time.RFC3339, c.billed)
		if got := creditNoteDeadline(billed).Format(time.RFC3339); got != c.end {
			t.Errorf("billed %s: %s, want %s", c.billed, got, c.end)
		}
	}
}
