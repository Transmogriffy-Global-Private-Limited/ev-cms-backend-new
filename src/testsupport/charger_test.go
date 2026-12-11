package testsupport

import (
	"regexp"
	"testing"
)

func TestChargerPublicIDMatchesConstraint(t *testing.T) {
	valid := regexp.MustCompile(`^[a-z0-9]{6}$`)
	beyondHex := regexp.MustCompile(`[g-z]`)
	seen := make(map[string]struct{}, 10000)
	nonHex := false
	for range 10000 {
		id := ChargerPublicID()
		if !valid.MatchString(id) {
			t.Fatalf("ChargerPublicID() = %q, want ^[a-z0-9]{6}$", id)
		}
		if beyondHex.MatchString(id) {
			nonHex = true
		}
		seen[id] = struct{}{}
	}
	if !nonHex {
		t.Fatal("ChargerPublicID never used a letter above f; alphabet is not base 36")
	}
	if len(seen) < 9990 {
		t.Fatalf("only %d distinct IDs in 10000 draws", len(seen))
	}
}
