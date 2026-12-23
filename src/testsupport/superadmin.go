package testsupport

import (
	"context"
	"fmt"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Superadmin is a platform administrator fixture with a password the test knows.
type Superadmin struct {
	Email    string
	Password string
	FullName string
}

// CreateSuperadmin stores an active platform administrator who has already
// replaced the temporary password. The real startup seed (db.SeedSuperadmin)
// emails a random password, so tests that log in use this instead.
func CreateSuperadmin(ctx context.Context, database *gorm.DB, admin Superadmin) error {
	hash, err := security.HashPassword(admin.Password)
	if err != nil {
		return fmt.Errorf("hash superadmin fixture password: %w", err)
	}
	now := time.Now().UTC()
	user := models.User{
		ID: uuid.New(), Email: admin.Email, PasswordHash: hash, FullName: admin.FullName,
		IsActive: true, IsVerified: true, MFAEnabled: true,
		PasswordChangedAt: now, CreatedAt: now, UpdatedAt: now,
	}
	return database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&user).Error; err != nil {
			return fmt.Errorf("create superadmin fixture: %w", err)
		}
		return tx.Create(&models.PlatformAdmin{
			UserID: user.ID, IsActive: true, StatusReason: "Test platform authority",
			StatusChangedAt: now, CreatedAt: now, UpdatedAt: now,
		}).Error
	})
}
