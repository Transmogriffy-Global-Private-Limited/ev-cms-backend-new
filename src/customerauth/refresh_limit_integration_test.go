package customerauth

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func wantAPICode(t *testing.T, err error, code string) {
	t.Helper()
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != code {
		t.Fatalf("error = %v, want %s", err, code)
	}
}

// The live setting is 100 per 15 minutes: 105 phones behind one mobile network
// address must all stay signed in, one phone over the limit is stopped alone,
// and login attempts from one address do not stop another address.
func TestCustomerLimitsDoNotSpreadBetweenPeoplePostgres(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	database, sqlDB, err := db.Open(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.ApplyMigrations(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	tokens, err := security.NewTokenManager("limit-test", "limit-test-api", 15*time.Minute, []byte(strings.Repeat("s", 32)), []byte(strings.Repeat("e", 32)))
	if err != nil {
		t.Fatal(err)
	}
	const limit = 100
	service, err := NewService(database, config.Auth{SessionTTL: time.Hour, RateLimitWindow: 15 * time.Minute, RateLimitMax: limit,
		LoginMaxAttempts: 5, LoginLockDuration: time.Minute}, true, nil, tokens)
	if err != nil {
		t.Fatal(err)
	}
	cpo := createActiveTestCPO(t, database)
	now := time.Now().UTC()
	customer := models.Customer{ID: uuid.New(), CPOID: cpo.ID, Email: uuid.NewString() + "@example.com", PasswordHash: "not-used", FullName: "Limit Customer",
		IsVerified: true, Status: constants.CustomerStatusActive, PasswordChangedAt: now, CreatedAt: now, UpdatedAt: now}
	wallet := models.Wallet{ID: uuid.New(), CPOID: cpo.ID, CustomerID: customer.ID, Currency: "INR", CreatedAt: now, UpdatedAt: now}
	for _, row := range []any{&customer, &wallet} {
		if err := database.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	from := func(ip string) RequestMetadata { return RequestMetadata{IPAddress: &ip} }
	// Unique addresses, so a reused test database starts from zero.
	id := uuid.New()
	network := "2001:db8:" + id.String()[:4] + ":" + id.String()[4:8]
	shared, sameNetwork, elsewhere := network+"::1", network+":ffff::2", "2001:db8:"+id.String()[9:13]+":"+id.String()[14:18]+"::1"

	phones := make([]string, 105)
	for index := range phones {
		if err := database.Transaction(func(tx *gorm.DB) error {
			response, err := service.createCustomerSession(tx, customerContext{Customer: customer, CPO: cpo, Wallet: wallet}, from(shared), now)
			phones[index] = response.RefreshToken
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	renew := func(index int) error {
		response, err := service.Refresh(ctx, cpo.AppID, RefreshRequest{RefreshToken: phones[index]}, from(shared))
		if err == nil {
			phones[index] = response.RefreshToken
		}
		return err
	}
	for index := range phones {
		if err := renew(index); err != nil {
			t.Fatalf("phone %d of %d behind one address: %v", index+1, len(phones), err)
		}
	}
	for count := 1; count < limit; count++ {
		if err := renew(0); err != nil {
			t.Fatalf("renewal %d of one phone: %v", count+1, err)
		}
	}
	wantAPICode(t, renew(0), "rate_limited")
	if err := renew(1); err != nil {
		t.Fatalf("one phone over the limit stopped another: %v", err)
	}

	// An app ID that does not exist fails fast, after the attempt is counted.
	login := func(ip string) error {
		_, err := service.Login(ctx, "missing-"+uuid.NewString(), LoginRequest{Email: customer.Email, Password: "WrongPassword!1"}, from(ip))
		return err
	}
	var last error
	for range limit + 1 {
		last = login(shared)
	}
	wantAPICode(t, last, "rate_limited")
	wantAPICode(t, login(sameNetwork), "rate_limited")
	var apiErr *APIError
	if err := login(elsewhere); !errors.As(err, &apiErr) || apiErr.Code == "rate_limited" {
		t.Fatalf("another address was stopped too: %v", err)
	}
	if err := renew(2); err != nil {
		t.Fatalf("blocked logins stopped a signed-in phone: %v", err)
	}
}
