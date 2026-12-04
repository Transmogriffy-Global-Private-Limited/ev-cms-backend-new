package invoice

import (
	"testing"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
)

func TestCowServiceLocation(t *testing.T) {
	name, address, state := cowServiceLocation(models.JSONB{"site_kind": "COW_ZONE", "unit_code": "COW-7", "zone_name": "Salt Lake",
		"zone_state": "West Bengal", "latitude": 22.5726, "longitude": 88.3639})
	if name != "CoW Unit COW-7" || address != "Zone Salt Lake (22.572600, 88.363900)" || state != "West Bengal" {
		t.Fatalf("full snapshot = %q / %q / %q", name, address, state)
	}
	name, address, state = cowServiceLocation(models.JSONB{"latitude": 22.5, "longitude": 88.3})
	if name != "" || address != "22.500000, 88.300000" || state != "" {
		t.Fatalf("position only = %q / %q / %q", name, address, state)
	}
	if name, address, state = cowServiceLocation(models.JSONB{}); name != "" || address != "" || state != "" {
		t.Fatalf("empty snapshot = %q / %q / %q", name, address, state)
	}
}
