package security

import "net/netip"

// ClientAddressKey returns the value used to count attempts from one client
// network address. IPv4 is counted per address. IPv6 is counted per /64,
// because one connection normally owns a whole /64 and could otherwise use a
// new address for every attempt.
func ClientAddressKey(address *string) string {
	if address == nil || *address == "" {
		return "unknown"
	}
	parsed, err := netip.ParseAddr(*address)
	if err != nil {
		return *address
	}
	parsed = parsed.Unmap().WithZone("")
	if parsed.Is4() {
		return parsed.String()
	}
	prefix, err := parsed.Prefix(64)
	if err != nil {
		return parsed.String()
	}
	return prefix.String()
}
