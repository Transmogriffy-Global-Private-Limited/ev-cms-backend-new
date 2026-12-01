package subscriptions

import "testing"

func TestCowAddonChangeValidation(t *testing.T) {
	v0 := int64(0)
	cases := []struct {
		name   string
		input  CowAddonChange
		accept bool
	}{
		{"included", CowAddonChange{Mode: "INCLUDED", PriceMinor: 0, ExpectedVersion: &v0, Reason: "Included by plan"}, true},
		{"paid", CowAddonChange{Mode: "PAID_ADDON", PriceMinor: 12000, ExpectedVersion: &v0, Reason: "Offered separately"}, true},
		{"off", CowAddonChange{Mode: "NOT_OFFERED", ExpectedVersion: &v0, Reason: "Not currently offered"}, true},
		{"unknown mode", CowAddonChange{Mode: "UNKNOWN", ExpectedVersion: &v0, Reason: "Reject unsupported"}, false},
		{"paid missing price", CowAddonChange{Mode: "PAID_ADDON", ExpectedVersion: &v0, Reason: "No amount given"}, false},
		{"included nonzero price", CowAddonChange{Mode: "INCLUDED", PriceMinor: 1, ExpectedVersion: &v0, Reason: "Mismatch in price"}, false},
		{"off nonzero price", CowAddonChange{Mode: "NOT_OFFERED", PriceMinor: 1, ExpectedVersion: &v0, Reason: "Mismatch in price"}, false},
		{"missing CAS", CowAddonChange{Mode: "INCLUDED", Reason: "No version"}, false},
		{"short reason", CowAddonChange{Mode: "INCLUDED", ExpectedVersion: &v0, Reason: " a "}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := validateCowAddonChange(tc.input) == nil
			if got != tc.accept {
				t.Fatalf("validation accepted=%v, want %v", got, tc.accept)
			}
		})
	}
}
