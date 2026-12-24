package driverauth

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

// Renewals are counted per signed-in session: Drivers behind one address never
// use up each other's, one session over the limit is stopped alone, and
// unknown tokens are counted per address.
func TestDriverRefreshLimitIsPerSessionPostgres(t *testing.T) {
	f := newDriverFixture(t, 4)
	ctx := context.Background()
	cpo := f.createCPO(true)
	var tokens []TokenResponse
	for range 3 {
		email := uuid.NewString() + "@example.com"
		f.provision(cpo.AppID, email, "DriverPassword!123")
		tokens = append(tokens, f.login(cpo.AppID, email, "DriverPassword!123"))
	}
	renew := func(index int) error {
		next, err := f.service.Refresh(ctx, cpo.AppID, RefreshRequest{RefreshToken: tokens[index].RefreshToken}, f.meta())
		if err == nil {
			tokens[index] = next
		}
		return err
	}
	for range 4 {
		if err := renew(0); err != nil {
			t.Fatalf("first Driver within the limit: %v", err)
		}
	}
	wantCode(t, renew(0), "rate_limited")
	for range 2 {
		for index := 1; index < 3; index++ {
			if err := renew(index); err != nil {
				t.Fatalf("Driver %d sharing the address was stopped: %v", index, err)
			}
		}
	}
	unknown := func(ip string) error {
		_, err := f.service.Refresh(ctx, cpo.AppID, RefreshRequest{RefreshToken: uuid.NewString()}, RequestMetadata{IPAddress: &ip})
		return err
	}
	for range 4 {
		wantCode(t, unknown(f.ip), "invalid_refresh_token")
	}
	wantCode(t, unknown(f.ip), "rate_limited")
	wantCode(t, unknown(randomTestIP()), "invalid_refresh_token")
	if err := renew(1); err != nil {
		t.Fatalf("unknown tokens stopped a signed-in Driver: %v", err)
	}
}
