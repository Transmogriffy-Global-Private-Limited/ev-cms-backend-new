package auth

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Staff in one office share one address: their renewals are counted per
// signed-in session, and unknown tokens per address.
func TestAdministrativeRefreshLimitIsPerSessionPostgres(t *testing.T) {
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
	service, _ := newIntegrationAuthService(t, database)
	service.config.RateLimitMax = 3
	email := "refresh-limit-" + uuid.NewString() + "@example.com"
	if err := testsupport.CreateSuperadmin(ctx, database, testsupport.Superadmin{Email: email, Password: "InitialPassword!123", FullName: "Refresh Limit Admin"}); err != nil {
		t.Fatal(err)
	}
	var user models.User
	if err := database.Where("email = ?", email).First(&user).Error; err != nil {
		t.Fatal(err)
	}
	ip := "office-" + uuid.NewString()[:20]
	metadata := RequestMetadata{UserAgent: "refresh-limit-test"}
	tokens := make([]string, 5)
	for index := range tokens {
		if err := database.Transaction(func(tx *gorm.DB) error {
			response, err := service.createSession(tx, user, constants.AuthScopePlatform, nil, nil, metadata, time.Now().UTC())
			tokens[index] = response.RefreshToken
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	renew := func(index int) error {
		response, err := service.Refresh(ctx, RefreshRequest{RefreshToken: tokens[index]}, metadata)
		if err == nil {
			tokens[index] = response.RefreshToken
		}
		return err
	}
	for index := range tokens {
		if err := renew(index); err != nil {
			t.Fatalf("session %d behind one address: %v", index+1, err)
		}
	}
	for range 2 {
		if err := renew(0); err != nil {
			t.Fatal(err)
		}
	}
	if err := renew(0); !errors.Is(err, errRateLimited) {
		t.Fatalf("session over its limit: %v", err)
	}
	if err := renew(1); err != nil {
		t.Fatalf("one session over the limit stopped another: %v", err)
	}
	unknown := func() error {
		_, err := service.Refresh(ctx, RefreshRequest{RefreshToken: uuid.NewString()}, RequestMetadata{IPAddress: &ip})
		return err
	}
	for range 3 {
		if err := unknown(); !errors.Is(err, errInvalidRefresh) {
			t.Fatalf("unknown token: %v", err)
		}
	}
	if err := unknown(); !errors.Is(err, errRateLimited) {
		t.Fatalf("unknown tokens over the limit: %v", err)
	}
}
