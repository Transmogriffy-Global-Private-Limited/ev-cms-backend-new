package cpo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// TestStuckSessionTimeoutSettingWithPostgreSQL pins the CPO stuck-session
// timeout (ADR 0018 rule 21): default 30 without a settings row, 10 to 240
// enforced by the service and the database, and the existing settings
// upsert never resets it.
func TestStuckSessionTimeoutSettingWithPostgreSQL(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	gormDB, sqlDB, err := db.Open(ctx, databaseURL)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	defer sqlDB.Close()
	if err := db.ApplyMigrations(ctx, sqlDB); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	now := time.Now().UTC()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")
	cpoRecord := models.CPO{
		ID: uuid.New(), Slug: "stuck-" + suffix, BusinessName: "Stuck Timeout CPO",
		CompanyType: constants.CPOCompanyTypeCompany, Status: constants.CPOStatusActive,
		GSTIN: testsupport.ValidGSTIN("19"), Address: "1 Test Road", City: "Kolkata",
		State: constants.WestBengal, Pincode: "700001", StatusReason: "Stuck timeout test",
		StatusChangedAt: now, AppID: "cpo_dummy_" + suffix, AppIDMode: constants.CPOAppIDModeDummy,
		AppIDUpdatedAt: now, CreatedAt: now, UpdatedAt: now,
	}
	if err := gormDB.Create(&cpoRecord).Error; err != nil {
		t.Fatalf("create CPO: %v", err)
	}
	box, err := security.NewSecretBox("stuck-box", bytes.Repeat([]byte{8}, 32))
	if err != nil {
		t.Fatalf("secret box: %v", err)
	}
	service := NewService(gormDB, cmsmail.NewOutbox(box), true, "dummy.connection.url")
	role := constants.CPORoleOwner
	staff := models.User{ID: uuid.New(), Email: suffix + "@example.test", PasswordHash: "unused-test-hash", FullName: "Settings Admin", IsActive: true, PasswordChangedAt: now, CreatedAt: now, UpdatedAt: now}
	if err := gormDB.Create(&staff).Error; err != nil {
		t.Fatalf("create staff: %v", err)
	}
	principal := auth.Principal{UserID: staff.ID, Scope: constants.AuthScopeCPO, CPOID: &cpoRecord.ID, Role: &role}

	if minutes, err := service.GetStuckSessionTimeout(ctx, principal); err != nil || minutes != 30 {
		t.Fatalf("timeout without settings row = %d, %v; want 30", minutes, err)
	}

	// The existing settings form creates a row without naming the timeout:
	// the database default (30) must apply, not Go's zero value.
	saveSettingsForm := func(fields map[string]string) {
		t.Helper()
		body := &bytes.Buffer{}
		writer := multipart.NewWriter(body)
		for key, value := range fields {
			if err := writer.WriteField(key, value); err != nil {
				t.Fatalf("write form field: %v", err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatalf("close form: %v", err)
		}
		gin.SetMode(gin.TestMode)
		ginCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ginCtx.Request = httptest.NewRequest(http.MethodPut, "/api/v1/cpo/settings", body)
		ginCtx.Request.Header.Set("Content-Type", writer.FormDataContentType())
		if _, err := service.CreateOrUpdateSettings(ginCtx, principal); err != nil {
			t.Fatalf("save settings form: %v", err)
		}
	}
	saveSettingsForm(map[string]string{"invoice_note": "Thanks", "wallet_min_balance": "50"})
	if minutes, err := service.GetStuckSessionTimeout(ctx, principal); err != nil || minutes != 30 {
		t.Fatalf("timeout after settings form create = %d, %v; want 30", minutes, err)
	}

	for _, bad := range []int{0, 9, 241, -30} {
		_, err := service.SetStuckSessionTimeout(ctx, principal, bad)
		var apiErr *auth.APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadRequest || apiErr.Code != "invalid_stuck_session_timeout" {
			t.Fatalf("SetStuckSessionTimeout(%d) err = %v, want 400 invalid_stuck_session_timeout", bad, err)
		}
	}
	for _, good := range []int{10, 240, 45} {
		if minutes, err := service.SetStuckSessionTimeout(ctx, principal, good); err != nil || minutes != good {
			t.Fatalf("SetStuckSessionTimeout(%d) = %d, %v", good, minutes, err)
		}
	}
	var settings models.Settings
	if err := gormDB.First(&settings, "cpo_id = ?", cpoRecord.ID).Error; err != nil {
		t.Fatalf("load settings: %v", err)
	}
	if settings.StuckSessionTimeoutMinutes != 45 || settings.WalletMinBalance != 50 || settings.InvoiceNote == nil || *settings.InvoiceNote != "Thanks" {
		t.Fatalf("settings after timeout change = %+v, want timeout 45 and other settings kept", settings)
	}

	// Saving the settings form again leaves the timeout alone.
	saveSettingsForm(map[string]string{"wallet_min_balance": "60"})
	if minutes, err := service.GetStuckSessionTimeout(ctx, principal); err != nil || minutes != 45 {
		t.Fatalf("timeout after settings form update = %d, %v; want 45", minutes, err)
	}

	// Each save that changed something is in the audit log once, with the old
	// and new figures; a save that changes nothing adds no row.
	saveSettingsForm(map[string]string{"wallet_min_balance": "60"})
	var audits []models.AuditLog
	if err := gormDB.Where("cpo_id = ? AND action = 'CPO_SETTINGS_UPDATED'", cpoRecord.ID).Order("created_at, id").Find(&audits).Error; err != nil || len(audits) != 5 {
		t.Fatalf("settings audit rows = %d %v, want 5", len(audits), err)
	}
	first, last := audits[0], audits[4]
	if first.UserID == nil || *first.UserID != staff.ID || first.Details["invoice_note_changed"] != true || strings.Contains(fmt.Sprint(first.Details), "Thanks") {
		t.Fatalf("first settings audit = %+v", first)
	}
	changed, previous := last.Details["changed_fields"].(map[string]any), last.Details["previous_fields"].(map[string]any)
	if len(changed) != 1 || changed["wallet_min_balance"] != float64(60) || previous["wallet_min_balance"] != float64(50) {
		t.Fatalf("last settings audit = %+v", last.Details)
	}

	// The database refuses an out-of-range value even past the service.
	for _, bad := range []int{9, 241} {
		if err := gormDB.Model(&models.Settings{}).Where("cpo_id = ?", cpoRecord.ID).Update("stuck_session_timeout_minutes", bad).Error; err == nil || !strings.Contains(err.Error(), "chk_settings_stuck_session_timeout") {
			t.Fatalf("direct update to %d err = %v, want chk_settings_stuck_session_timeout", bad, err)
		}
	}

	// A fresh CPO's settings row from a timeout-only save keeps other defaults.
	other := cpoRecord
	other.ID, other.Slug, other.GSTIN, other.AppID = uuid.New(), "stuck2-"+suffix, testsupport.ValidGSTIN("19"), "cpo_dummy2_"+suffix
	if err := gormDB.Create(&other).Error; err != nil {
		t.Fatalf("create second CPO: %v", err)
	}
	otherPrincipal := auth.Principal{UserID: staff.ID, Scope: constants.AuthScopeCPO, CPOID: &other.ID, Role: &role}
	if _, err := service.SetStuckSessionTimeout(ctx, otherPrincipal, 120); err != nil {
		t.Fatalf("timeout-only save: %v", err)
	}
	var otherSettings models.Settings
	if err := gormDB.First(&otherSettings, "cpo_id = ?", other.ID).Error; err != nil || otherSettings.StuckSessionTimeoutMinutes != 120 || otherSettings.WalletMinBalance != 0 || otherSettings.InvoiceNote != nil {
		t.Fatalf("second CPO settings = %+v err=%v", otherSettings, err)
	}
}
