package security

import "testing"

func TestClientAddressKey(t *testing.T) {
	text := func(value string) *string { return &value }
	for name, test := range map[string]struct {
		address *string
		want    string
	}{
		"missing":             {nil, "unknown"},
		"empty":               {text(""), "unknown"},
		"ipv4":                {text("203.0.113.7"), "203.0.113.7"},
		"ipv4 mapped to ipv6": {text("::ffff:203.0.113.7"), "203.0.113.7"},
		"ipv6":                {text("2001:db8:1:2:aaaa::1"), "2001:db8:1:2::/64"},
		"ipv6 same network":   {text("2001:db8:1:2:bbbb::9"), "2001:db8:1:2::/64"},
		"ipv6 other network":  {text("2001:db8:1:3::1"), "2001:db8:1:3::/64"},
		"not an address":      {text("not-an-address"), "not-an-address"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := ClientAddressKey(test.address); got != test.want {
				t.Fatalf("ClientAddressKey = %q, want %q", got, test.want)
			}
		})
	}
}
