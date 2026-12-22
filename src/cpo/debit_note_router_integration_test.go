package cpo_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpo"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/invoice"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func TestCPODebitNoteDownloadAndChargeDetailWithPostgreSQL(t *testing.T) {
	gin.SetMode(gin.TestMode)

	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	gormDB, sqlDB, err := db.Open(ctx, databaseURL)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.ApplyMigrations(ctx, sqlDB); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	now := time.Now().UTC()
	mkCPO := func(slug string) models.CPO {
		row := models.CPO{
			ID: uuid.New(), Slug: slug + "-" + uuid.NewString()[:8], BusinessName: "DN CPO",
			CompanyType: constants.CPOCompanyTypeCompany, GSTIN: testsupport.ValidGSTIN("19"),
			Address: "1 Test Road", City: "Kolkata", State: "West Bengal", Pincode: "700001",
			Status: constants.CPOStatusActive, StatusReason: "test", StatusChangedAt: now,
			AppID: "cpo_dummy_" + uuid.NewString(), AppIDMode: constants.CPOAppIDModeDummy, AppIDUpdatedAt: now,
			CreatedAt: now, UpdatedAt: now,
		}
		if err := gormDB.Create(&row).Error; err != nil {
			t.Fatalf("create CPO: %v", err)
		}
		return row
	}
	cpoA := mkCPO("dn-a")
	cpoB := mkCPO("dn-b")

	mkUser := func(cpoID uuid.UUID, role constants.CPORole) auth.Principal {
		u := models.User{
			ID: uuid.New(), Email: uuid.NewString() + "@example.test", PasswordHash: "hash",
			FullName: "Staff", IsActive: true, IsVerified: true, PasswordChangedAt: now,
			CreatedAt: now, UpdatedAt: now,
		}
		if err := gormDB.Create(&u).Error; err != nil {
			t.Fatalf("create user: %v", err)
		}
		if err := gormDB.Create(&models.CPOMembership{
			ID: uuid.New(), CPOID: cpoID, UserID: u.ID, Role: role,
			Status: constants.MembershipStatusActive, CreatedAt: now, UpdatedAt: now,
		}).Error; err != nil {
			t.Fatalf("create membership: %v", err)
		}
		return auth.Principal{UserID: u.ID, Scope: constants.AuthScopeCPO, CPOID: &cpoID, Role: &role}
	}
	ownerA := mkUser(cpoA.ID, constants.CPORoleOwner)
	noReadA := mkUser(cpoA.ID, constants.CPORoleViewer)
	if err := gormDB.Exec(
		`INSERT INTO cpo_permission_overrides (id, cpo_id, user_id, permission_key, effect, reason, created_at, updated_at)
		 VALUES (?, ?, ?, ?, 'DENY', 'test', ?, ?)`,
		uuid.New(), cpoA.ID, noReadA.UserID, cpopermissions.ChargingSessionsRead, now, now,
	).Error; err != nil {
		t.Fatalf("deny permission: %v", err)
	}
	ownerB := mkUser(cpoB.ID, constants.CPORoleOwner)

	hub := models.Hub{ID: uuid.New(), CPOID: cpoA.ID, Name: "Hub", Address: "1 St", CreatedAt: now, UpdatedAt: now}
	if err := gormDB.Create(&hub).Error; err != nil {
		t.Fatalf("create hub: %v", err)
	}
	charger := models.Charger{
		ID: uuid.New(), CPOID: cpoA.ID, HubID: &hub.ID, ChargerID: "d" + uuid.NewString()[:5],
		OCPPIdentity: "d" + uuid.NewString()[:5], ChargerName: "DN Charger",
		DeploymentMode: "FIXED", UsageScope: "HUB_ONLY", Status: constants.ChargerStatusActive,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := gormDB.Create(&charger).Error; err != nil {
		t.Fatalf("create charger: %v", err)
	}
	conn := models.Connector{
		ID: uuid.New(), CPOID: cpoA.ID, ChargerID: charger.ID, ConnectorNumber: 1,
		ConnectorType: "CCS2", Status: "ACTIVE", CreatedAt: now, UpdatedAt: now,
	}
	if err := gormDB.Create(&conn).Error; err != nil {
		t.Fatalf("create connector: %v", err)
	}
	cust := models.Customer{
		ID: uuid.New(), CPOID: cpoA.ID, Email: uuid.NewString() + "@example.com",
		PasswordHash: "hash", FullName: "Cust", IsVerified: true,
		PasswordChangedAt: now, Status: constants.CustomerStatusActive, CreatedAt: now, UpdatedAt: now,
	}
	if err := gormDB.Create(&cust).Error; err != nil {
		t.Fatalf("create customer: %v", err)
	}
	groupID := uuid.New()
	if err := gormDB.Exec(`INSERT INTO user_groups (id, cpo_id, name) VALUES (?, ?, 'G')`, groupID, cpoA.ID).Error; err != nil {
		t.Fatalf("create group: %v", err)
	}
	tariffID := uuid.New()
	if err := gormDB.Exec(`INSERT INTO tariffs (id, cpo_id, price_per_unit, assigned_to, user_group_id) VALUES (?, ?, 10, 'usergroup', ?)`, tariffID, cpoA.ID, groupID).Error; err != nil {
		t.Fatalf("create tariff: %v", err)
	}

	meterStop := int64(5000)
	sess1 := models.ChargingSession{
		ID: uuid.New(), CPOID: cpoA.ID, CustomerID: cust.ID, ChargerID: charger.ID, ConnectorID: conn.ID,
		TariffID: tariffID, TransactionID: time.Now().UnixNano(), Status: constants.SessionStatusCompleted,
		StartTime: now.Add(-time.Hour), EndTime: &now, MeterStartWh: 0, MeterStopWh: &meterStop,
		TotalAmount: decimal.NewFromInt(100), CreatedAt: now, UpdatedAt: now,
	}
	sess2 := models.ChargingSession{
		ID: uuid.New(), CPOID: cpoA.ID, CustomerID: cust.ID, ChargerID: charger.ID, ConnectorID: conn.ID,
		TariffID: tariffID, TransactionID: time.Now().UnixNano() + 1, Status: constants.SessionStatusCompleted,
		StartTime: now.Add(-2 * time.Hour), EndTime: &now, MeterStartWh: 0, MeterStopWh: &meterStop,
		TotalAmount: decimal.NewFromInt(100), CreatedAt: now, UpdatedAt: now,
	}
	if err := gormDB.Create(&sess1).Error; err != nil {
		t.Fatalf("create sess1: %v", err)
	}
	if err := gormDB.Create(&sess2).Error; err != nil {
		t.Fatalf("create sess2: %v", err)
	}

	storageRoot := t.TempDir()
	relPath := filepath.Join("notes", "dn1.pdf")
	fullPath := filepath.Join(storageRoot, relPath)
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(fullPath, []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\n%%EOF\n"), 0o644); err != nil {
		t.Fatalf("write pdf: %v", err)
	}
	noteID := uuid.New()
	if err := gormDB.Exec(
		`INSERT INTO debit_notes (id, cpo_id, customer_id, owner_kind, owner_id, invoice_number, debit_note_number, generation_status, taxable_amount, gst_amount, total_amount, file_path, issued_at, created_at, updated_at)
		 VALUES (?, ?, ?, 'CHARGING_SESSION', ?, 'INV/1', 'DN/1', 'READY', 10.00, 1.80, 11.80, ?, ?, ?, ?)`,
		noteID, cpoA.ID, cust.ID, sess1.ID, relPath, now, now, now,
	).Error; err != nil {
		t.Fatalf("insert debit note: %v", err)
	}

	loc, _ := time.LoadLocation("Asia/Kolkata")
	invService, err := invoice.NewService(gormDB, config.Invoice{StorageRoot: storageRoot, WorkerPoll: time.Second, BatchSize: 10}, loc)
	if err != nil {
		t.Fatalf("invoice service: %v", err)
	}

	tokens, err := security.NewTokenManager("dn-test", "dn-test-api", 15*time.Minute, []byte(strings.Repeat("s", 32)), []byte(strings.Repeat("e", 32)))
	if err != nil {
		t.Fatalf("token manager: %v", err)
	}
	authService, err := auth.NewService(gormDB, config.Auth{Issuer: "dn-test", Audience: "dn-test-api", AccessTTL: 15 * time.Minute, SessionTTL: time.Hour, RateLimitWindow: time.Minute, RateLimitMax: 100}, false, nil, tokens)
	if err != nil {
		t.Fatalf("auth service: %v", err)
	}
	issueToken := func(p auth.Principal) string {
		sid := uuid.New()
		if err := gormDB.Create(&models.AuthSession{ID: sid, UserID: p.UserID, Scope: constants.AuthScopeCPO, CPOID: p.CPOID, Role: p.Role, TokenVersion: 1, CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(time.Hour)}).Error; err != nil {
			t.Fatalf("session: %v", err)
		}
		tok, _, err := tokens.Issue(now, p.UserID, sid, constants.AuthScopeCPO, p.CPOID, p.Role, 1)
		if err != nil {
			t.Fatalf("issue: %v", err)
		}
		return tok
	}

	tokA := issueToken(ownerA)
	tokNoReadA := issueToken(noReadA)
	tokB := issueToken(ownerB)

	router := gin.New()
	cpoService := cpo.NewService(gormDB, nil, false, "").WithInvoices(invService)
	cpo.RegisterCPORoutes(router.Group("/api/v1/cpo"), authService, cpoService)

	call := func(path, appID, bearer string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+bearer)
		req.Header.Set("X-CPO-App-ID", appID)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Another company's staff get 404 for the note.
	if rec := call("/api/v1/cpo/charging-sessions/"+sess1.ID.String()+"/debit-notes/"+noteID.String(), cpoB.AppID, tokB); rec.Code != http.StatusNotFound {
		t.Fatalf("other CPO GET debit note = %d, want 404", rec.Code)
	}
	// 2. Staff without permission get 403.
	if rec := call("/api/v1/cpo/charging-sessions/"+sess1.ID.String()+"/debit-notes/"+noteID.String(), cpoA.AppID, tokNoReadA); rec.Code != http.StatusForbidden {
		t.Fatalf("no-perm GET debit note = %d, want 403", rec.Code)
	}
	// 3. A note id from a different charge gets 404.
	if rec := call("/api/v1/cpo/charging-sessions/"+sess2.ID.String()+"/debit-notes/"+noteID.String(), cpoA.AppID, tokA); rec.Code != http.StatusNotFound {
		t.Fatalf("different charge GET debit note = %d, want 404", rec.Code)
	}
	// 4. A ready note answers with a PDF.
	if rec := call("/api/v1/cpo/charging-sessions/"+sess1.ID.String()+"/debit-notes/"+noteID.String(), cpoA.AppID, tokA); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/pdf" || !strings.HasPrefix(rec.Body.String(), "%PDF-") {
		t.Fatalf("ready GET debit note = %d %q, want 200 application/pdf", rec.Code, rec.Header().Get("Content-Type"))
	}
	// 5. A charge without notes and with every new column null still opens.
	rec := call("/api/v1/cpo/charging-sessions/"+sess2.ID.String(), cpoA.AppID, tokA)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET session2 = %d %s, want 200", rec.Code, rec.Body.String())
	}
	var detail map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("unmarshal session2: %v", err)
	}
	if detail["id"] != sess2.ID.String() {
		t.Fatalf("session2 id = %v, want %s", detail["id"], sess2.ID)
	}
}
