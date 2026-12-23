package cpo

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The CPO's stuck-session timeout (ADR 0018 rule 21): how many minutes a
// session may hear nothing from its offline charger before CMS closes it. The
// database enforces the same range (chk_settings_stuck_session_timeout).
const (
	StuckSessionTimeoutDefaultMinutes = 30
	StuckSessionTimeoutMinMinutes     = 10
	StuckSessionTimeoutMaxMinutes     = 240
)

// GetStuckSessionTimeout returns the CPO's stuck-session timeout in minutes.
// A CPO without a settings row uses the default.
func (service *Service) GetStuckSessionTimeout(ctx context.Context, principal auth.Principal) (int, error) {
	if err := requireCPOContext(principal); err != nil {
		return 0, err
	}
	var settings models.Settings
	err := service.database.WithContext(ctx).Select("stuck_session_timeout_minutes").Where("cpo_id = ?", *principal.CPOID).First(&settings).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return StuckSessionTimeoutDefaultMinutes, nil
	}
	if err != nil {
		return 0, fmt.Errorf("failed to get stuck-session timeout: %w", err)
	}
	return settings.StuckSessionTimeoutMinutes, nil
}

// SetStuckSessionTimeout stores the CPO's stuck-session timeout. It applies at
// once, also to sessions already running, because the stuck-session check
// reads it on every pass. Other settings are left unchanged.
func (service *Service) SetStuckSessionTimeout(ctx context.Context, principal auth.Principal, minutes int) (int, error) {
	if err := requireCPOContext(principal); err != nil {
		return 0, err
	}
	if minutes < StuckSessionTimeoutMinMinutes || minutes > StuckSessionTimeoutMaxMinutes {
		return 0, &auth.APIError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_stuck_session_timeout",
			Message: fmt.Sprintf("Stuck-session timeout must be a whole number of minutes from %d to %d.", StuckSessionTimeoutMinMinutes, StuckSessionTimeoutMaxMinutes),
		}
	}
	cpoID, now := *principal.CPOID, service.now()
	err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var rows []models.Settings
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("cpo_id = ?", cpoID).Find(&rows).Error; err != nil {
			return fmt.Errorf("failed to get stuck-session timeout: %w", err)
		}
		before := models.Settings{StuckSessionTimeoutMinutes: StuckSessionTimeoutDefaultMinutes}
		if len(rows) == 1 {
			before = rows[0]
		}
		row := models.Settings{CPOID: cpoID, StuckSessionTimeoutMinutes: minutes, CreatedAt: now, UpdatedAt: now}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "cpo_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"stuck_session_timeout_minutes", "updated_at"}),
		}).Create(&row).Error; err != nil {
			return fmt.Errorf("failed to save stuck-session timeout: %w", err)
		}
		after := before
		after.StuckSessionTimeoutMinutes = minutes
		if details := settingsAuditDetails(before, after); details != nil {
			return writeAudit(tx, principal.UserID, cpoID, "CPO_SETTINGS_UPDATED", details, now)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return minutes, nil
}
