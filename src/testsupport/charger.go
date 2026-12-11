package testsupport

import "crypto/rand"

const chargerPublicIDAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789"

// ChargerPublicID returns a random public charger ID that satisfies
// chk_chargers_public_id (^[a-z0-9]{6}$). It draws from all 36 allowed
// characters (36^6, about 2.2 billion values) instead of the 16 hex
// characters of a UUID prefix (16^6, about 16.8 million), because every test
// package shares the global uq_chargers_public_id index in one database and
// short hex prefixes collided there.
func ChargerPublicID() string {
	out := make([]byte, 0, 6)
	var buf [16]byte
	for len(out) < 6 {
		if _, err := rand.Read(buf[:]); err != nil {
			panic("read random charger public ID: " + err.Error())
		}
		for _, b := range buf {
			// 252 is the largest multiple of 36 not above 256; skipping
			// bytes at or above it keeps every character equally likely.
			if b < 252 && len(out) < 6 {
				out = append(out, chargerPublicIDAlphabet[b%36])
			}
		}
	}
	return string(out)
}
