package cpoanalytics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	cmsmiddleware "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/middleware"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The office alerts a CPO may change (migration 000117). A limit only decides
// when the office is shown an alert. Nothing here ever blocks, delays or
// refuses a charger, however often it reconnects.

// AlertSettings are the five alerts with their limits. In a request every
// field must be there, so that nobody turns an alert off by leaving it out.
type AlertSettings struct {
	ChargerSwitching SwitchingAlert   `json:"charger_switching"`
	ChargerOffline   MinutesAlert     `json:"charger_offline"`
	ConnectorFault   MinutesAlert     `json:"connector_fault"`
	FailedStarts     FailedStartAlert `json:"failed_starts"`
	DisputeWaiting   HoursAlert       `json:"dispute_waiting"`
}

type SwitchingAlert struct {
	Enabled       *bool `json:"enabled"`
	Count         *int  `json:"count"`
	WithinMinutes *int  `json:"within_minutes"`
}

type MinutesAlert struct {
	Enabled      *bool `json:"enabled"`
	AfterMinutes *int  `json:"after_minutes"`
}

type FailedStartAlert struct {
	Enabled     *bool `json:"enabled"`
	Count       *int  `json:"count"`
	WithinHours *int  `json:"within_hours"`
}

type HoursAlert struct {
	Enabled    *bool `json:"enabled"`
	AfterHours *int  `json:"after_hours"`
}

// AlertSettingsView answers both routes. UpdatedAt is null while the CPO has
// never changed anything.
type AlertSettingsView struct {
	Settings  AlertSettings `json:"settings"`
	Defaults  AlertSettings `json:"defaults"`
	UpdatedAt *time.Time    `json:"updated_at"`
}

func defaultAlertSettings() models.CPOAlertSettings {
	return models.CPOAlertSettings{
		ChargerSwitchingEnabled: true, ChargerSwitchingCount: 3, ChargerSwitchingWithinMinutes: 10,
		ChargerOfflineEnabled: true, ChargerOfflineAfterMinutes: 15,
		ConnectorFaultEnabled: true, ConnectorFaultAfterMinutes: 15,
		FailedStartsEnabled: true, FailedStartsCount: 3, FailedStartsWithinHours: 24,
		DisputeWaitingEnabled: true, DisputeWaitingAfterHours: 24,
	}
}

func alertView(row models.CPOAlertSettings) AlertSettings {
	return AlertSettings{
		ChargerSwitching: SwitchingAlert{&row.ChargerSwitchingEnabled, &row.ChargerSwitchingCount, &row.ChargerSwitchingWithinMinutes},
		ChargerOffline:   MinutesAlert{&row.ChargerOfflineEnabled, &row.ChargerOfflineAfterMinutes},
		ConnectorFault:   MinutesAlert{&row.ConnectorFaultEnabled, &row.ConnectorFaultAfterMinutes},
		FailedStarts:     FailedStartAlert{&row.FailedStartsEnabled, &row.FailedStartsCount, &row.FailedStartsWithinHours},
		DisputeWaiting:   HoursAlert{&row.DisputeWaitingEnabled, &row.DisputeWaitingAfterHours},
	}
}

func invalidAlertSettings(format string, arguments ...any) error {
	return apiError(http.StatusBadRequest, "invalid_alert_settings", fmt.Sprintf(format, arguments...))
}

// alertRow checks a request against the ranges the database enforces too
// (chk_cpo_alert_settings_limits).
func alertRow(request AlertSettings) (models.CPOAlertSettings, error) {
	var row models.CPOAlertSettings
	for _, flag := range []struct {
		name string
		from *bool
		to   *bool
	}{
		{"charger_switching", request.ChargerSwitching.Enabled, &row.ChargerSwitchingEnabled},
		{"charger_offline", request.ChargerOffline.Enabled, &row.ChargerOfflineEnabled},
		{"connector_fault", request.ConnectorFault.Enabled, &row.ConnectorFaultEnabled},
		{"failed_starts", request.FailedStarts.Enabled, &row.FailedStartsEnabled},
		{"dispute_waiting", request.DisputeWaiting.Enabled, &row.DisputeWaitingEnabled},
	} {
		if flag.from == nil {
			return row, invalidAlertSettings("%s.enabled must be true or false.", flag.name)
		}
		*flag.to = *flag.from
	}
	for _, limit := range []struct {
		name     string
		from     *int
		to       *int
		min, max int
	}{
		{"charger_switching.count", request.ChargerSwitching.Count, &row.ChargerSwitchingCount, 2, 20},
		{"charger_switching.within_minutes", request.ChargerSwitching.WithinMinutes, &row.ChargerSwitchingWithinMinutes, 5, 60},
		{"charger_offline.after_minutes", request.ChargerOffline.AfterMinutes, &row.ChargerOfflineAfterMinutes, 5, 240},
		{"connector_fault.after_minutes", request.ConnectorFault.AfterMinutes, &row.ConnectorFaultAfterMinutes, 5, 240},
		{"failed_starts.count", request.FailedStarts.Count, &row.FailedStartsCount, 2, 20},
		{"failed_starts.within_hours", request.FailedStarts.WithinHours, &row.FailedStartsWithinHours, 1, 72},
		{"dispute_waiting.after_hours", request.DisputeWaiting.AfterHours, &row.DisputeWaitingAfterHours, 1, 168},
	} {
		if limit.from == nil || *limit.from < limit.min || *limit.from > limit.max {
			return row, invalidAlertSettings("%s must be a whole number from %d to %d.", limit.name, limit.min, limit.max)
		}
		*limit.to = *limit.from
	}
	return row, nil
}

// loadAlertSettings reads a CPO's limits; saved is false when it uses the
// defaults.
func loadAlertSettings(database *gorm.DB, cpoID uuid.UUID) (row models.CPOAlertSettings, saved bool, err error) {
	var rows []models.CPOAlertSettings
	if err := database.Where("cpo_id = ?", cpoID).Limit(1).Find(&rows).Error; err != nil {
		return row, false, fmt.Errorf("load alert settings: %w", err)
	}
	if len(rows) == 0 {
		return defaultAlertSettings(), false, nil
	}
	return rows[0], true, nil
}

// AlertSettings answers the CPO's limits beside the defaults.
func (service *Service) AlertSettings(ctx context.Context, principal auth.Principal) (AlertSettingsView, error) {
	who, err := service.authorizeFor(ctx, principal, cpopermissions.SettingsRead,
		apiError(http.StatusForbidden, "cpo_permission_denied", "You do not have permission to view settings."))
	if err != nil {
		return AlertSettingsView{}, err
	}
	row, saved, err := loadAlertSettings(service.database.WithContext(ctx), who.cpoID)
	if err != nil {
		return AlertSettingsView{}, err
	}
	view := AlertSettingsView{Settings: alertView(row), Defaults: alertView(defaultAlertSettings())}
	if saved {
		view.UpdatedAt = utc(&row.UpdatedAt)
	}
	return view, nil
}

// SaveAlertSettings replaces all five. It counts from the next look at the
// list. A save that changes nothing is not logged.
func (service *Service) SaveAlertSettings(ctx context.Context, principal auth.Principal, request AlertSettings) (AlertSettingsView, error) {
	who, err := service.authorizeFor(ctx, principal, cpopermissions.SettingsManage,
		apiError(http.StatusForbidden, "cpo_permission_denied", "You do not have permission to change settings."))
	if err != nil {
		return AlertSettingsView{}, err
	}
	row, err := alertRow(request)
	if err != nil {
		return AlertSettingsView{}, err
	}
	now := service.now()
	row.CPOID, row.CreatedAt, row.UpdatedAt = who.cpoID, now, now
	err = service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// The CPO's row is the lock: the first save has no settings row yet.
		if err := tx.Exec(`SELECT 1 FROM cpos WHERE id = ? FOR NO KEY UPDATE`, who.cpoID).Error; err != nil {
			return fmt.Errorf("lock alert settings: %w", err)
		}
		before, saved, err := loadAlertSettings(tx, who.cpoID)
		if err != nil {
			return err
		}
		if saved {
			row.CreatedAt = before.CreatedAt
		}
		if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&row).Error; err != nil {
			return fmt.Errorf("save alert settings: %w", err)
		}
		changed, previous := changedAlerts(before, row)
		if len(changed) == 0 {
			return nil
		}
		if err := tx.Create(&models.AuditLog{ID: uuid.New(), CPOID: &who.cpoID, UserID: &principal.UserID, Action: "CPO_ALERT_SETTINGS_UPDATED",
			Entity: "CPO", EntityID: &who.cpoID, Details: models.JSONB{"changed_fields": changed, "previous_fields": previous}, CreatedAt: now}).Error; err != nil {
			return fmt.Errorf("audit alert settings: %w", err)
		}
		return nil
	})
	if err != nil {
		return AlertSettingsView{}, err
	}
	return AlertSettingsView{Settings: alertView(row), Defaults: alertView(defaultAlertSettings()), UpdatedAt: utc(&row.UpdatedAt)}, nil
}

func alertValues(row models.CPOAlertSettings) map[string]any {
	return map[string]any{
		"charger_switching_enabled": row.ChargerSwitchingEnabled, "charger_switching_count": row.ChargerSwitchingCount,
		"charger_switching_within_minutes": row.ChargerSwitchingWithinMinutes,
		"charger_offline_enabled":          row.ChargerOfflineEnabled, "charger_offline_after_minutes": row.ChargerOfflineAfterMinutes,
		"connector_fault_enabled": row.ConnectorFaultEnabled, "connector_fault_after_minutes": row.ConnectorFaultAfterMinutes,
		"failed_starts_enabled": row.FailedStartsEnabled, "failed_starts_count": row.FailedStartsCount, "failed_starts_within_hours": row.FailedStartsWithinHours,
		"dispute_waiting_enabled": row.DisputeWaitingEnabled, "dispute_waiting_after_hours": row.DisputeWaitingAfterHours,
	}
}

func changedAlerts(before, after models.CPOAlertSettings) (changed, previous map[string]any) {
	changed, previous = map[string]any{}, map[string]any{}
	old := alertValues(before)
	for field, value := range alertValues(after) {
		if old[field] != value {
			changed[field], previous[field] = value, old[field]
		}
	}
	return changed, previous
}

// RegisterAlertSettingsRoutes mounts the two alert settings routes on group
// (normally /api/v1/cpo/alert-settings).
func RegisterAlertSettingsRoutes(group *gin.RouterGroup, authService *auth.Service, service *Service) {
	if group == nil || authService == nil || service == nil {
		return
	}
	group.Use(cmsmiddleware.NoStore, authService.Authenticate(), auth.RequireCPOAppID())

	group.GET("", auth.RequireCPOPermission(service.database, cpopermissions.SettingsRead), func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		body, err := service.AlertSettings(ctx.Request.Context(), principal)
		respond(ctx, body, err)
	})

	group.PUT("", auth.RequireCPOPermission(service.database, cpopermissions.SettingsManage), func(ctx *gin.Context) {
		principal, ok := requirePrincipal(ctx)
		if !ok {
			return
		}
		var request AlertSettings
		decoder := json.NewDecoder(http.MaxBytesReader(ctx.Writer, ctx.Request.Body, 32*1024))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil {
			writeError(ctx, apiError(http.StatusBadRequest, "invalid_request", "The request body is invalid."))
			return
		}
		if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
			writeError(ctx, apiError(http.StatusBadRequest, "invalid_request", "The request body must be one JSON object."))
			return
		}
		body, err := service.SaveAlertSettings(ctx.Request.Context(), principal, request)
		respond(ctx, body, err)
	})
}
