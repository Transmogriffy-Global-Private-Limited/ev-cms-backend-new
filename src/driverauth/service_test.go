package driverauth

import (
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/google/uuid"
)

func TestDriverScopeIsTokenOnly(t *testing.T) {
	if constants.AuthScopeDriver.Valid() {
		t.Fatal("DRIVER must not be an accepted staff/customer login scope")
	}
	if !constants.AuthScopeDriver.ValidAccessToken() || !constants.AuthScopeCustomer.ValidAccessToken() {
		t.Fatal("ValidAccessToken must accept DRIVER and the existing scopes")
	}
}

func TestOTPHashBindsChallengeAndPurpose(t *testing.T) {
	service := &Service{}
	service.config.OTPHMACKey = []byte(strings.Repeat("k", 32))
	id := uuid.New()
	stored := service.otpHash(id, purposeLogin, "123456")
	if !service.otpMatches(id, purposeLogin, "123456", stored) {
		t.Fatal("matching OTP rejected")
	}
	if service.otpMatches(id, purposeReset, "123456", stored) || service.otpMatches(uuid.New(), purposeLogin, "123456", stored) || service.otpMatches(id, purposeLogin, "123457", stored) {
		t.Fatal("OTP accepted across purpose, challenge or code")
	}
}

func TestInputHelpers(t *testing.T) {
	for _, code := range []string{"12345", "1234567", "12a456", ""} {
		if validOTP(code) {
			t.Fatalf("validOTP(%q) = true", code)
		}
	}
	if !validOTP("000123") || !validEmail("driver@example.com") || validEmail("Driver <driver@example.com>") {
		t.Fatal("helper validation mismatch")
	}
	if got := normalizeEmail("  Driver@Example.COM "); got != "driver@example.com" {
		t.Fatalf("normalizeEmail = %q", got)
	}
	if len(boundedUserAgent(strings.Repeat("a", 600))) != 512 {
		t.Fatal("user agent not bounded")
	}
	now := time.Now()
	future := now.Add(time.Minute)
	if accountUsable(driverAccount{Status: statusActive, LockedUntil: &future}, now) || accountUsable(driverAccount{Status: "SUSPENDED"}, now) || !accountUsable(driverAccount{Status: statusActive}, now) {
		t.Fatal("accountUsable mismatch")
	}
}
