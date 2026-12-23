package roaming

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/invoice"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func TestCPORoamingOfficeRoutesWithPostgreSQL(t *testing.T) {
	gin.SetMode(gin.TestMode)

	f := newFixture(t)
	other := newFixture(t)
	vanA := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)
	vanB := f.van(f.zone.ID, zoneLat+0.02, zoneLng, 50)
	otherVan := other.van(other.zone.ID, zoneLat+0.012, zoneLng, 40)
	customer := f.customer("3000")
	otherCustomer := other.customer("3000")

	service, clock := f.tripService()
	otherService, _ := other.tripService()

	viewer := f.staff(constants.CPORoleViewer)

	tokens, err := security.NewTokenManager(
		"roaming-office-test",
		"roaming-office-test-api",
		15*time.Minute,
		[]byte(strings.Repeat("s", 32)),
		[]byte(strings.Repeat("e", 32)),
	)
	if err != nil {
		t.Fatalf("create token manager: %v", err)
	}
	authService, err := auth.NewService(
		f.database,
		config.Auth{
			Issuer:          "roaming-office-test",
			Audience:        "roaming-office-test-api",
			AccessTTL:       15 * time.Minute,
			SessionTTL:      time.Hour,
			RateLimitWindow: time.Minute,
			RateLimitMax:    100,
		},
		false,
		nil,
		tokens,
	)
	if err != nil {
		t.Fatalf("create auth service: %v", err)
	}

	issueToken := func(p auth.Principal) string {
		now := time.Now().UTC()
		sessionID := uuid.New()
		session := models.AuthSession{
			ID:           sessionID,
			UserID:       p.UserID,
			Scope:        constants.AuthScopeCPO,
			CPOID:        p.CPOID,
			Role:         p.Role,
			TokenVersion: 1,
			CreatedAt:    now,
			LastSeenAt:   now,
			ExpiresAt:    now.Add(time.Hour),
		}
		f.must(f.database.Create(&session).Error)
		tok, _, err := tokens.Issue(now, p.UserID, sessionID, constants.AuthScopeCPO, p.CPOID, p.Role, 1)
		if err != nil {
			t.Fatalf("issue staff token: %v", err)
		}
		return tok
	}

	ownerToken := issueToken(f.owner)
	viewerToken := issueToken(viewer)

	router := gin.New()
	RegisterCPORoutes(router.Group("/api/v1/cpo/cow/roaming"), authService, service)

	call := func(method, path, appID, bearer string, body any) (int, map[string]any) {
		var payload []byte
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				t.Fatalf("marshal request body: %v", err)
			}
			payload = b
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(payload))
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if appID != "" {
			req.Header.Set("X-CPO-App-ID", appID)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var decoded map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &decoded)
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s missing Cache-Control: no-store", method, path)
		}
		return rec.Code, decoded
	}
	errorCode := func(body map[string]any) string {
		if e, ok := body["error"].(map[string]any); ok {
			c, _ := e["code"].(string)
			return c
		}
		return ""
	}

	// Create a booking in this CPO and decline its first offer so it sits in PICKING.
	list := search(t, service, customer, nil)
	booking, _, err := service.CreateBooking(bg, customer.principal, "rt1", BookingRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{vanA.unitID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.DeclineOffer(bg, driverOf(f, vanA), booking.Offers[0].OfferID, DeclineRequest{}); err != nil {
		t.Fatal(err)
	}

	// Create a booking in another CPO to verify tenant isolation.
	otherList := search(t, otherService, otherCustomer, nil)
	otherBooking, _, err := otherService.CreateBooking(bg, otherCustomer.principal, "ot1", BookingRequest{SearchID: otherList.SearchID, UnitIDs: []uuid.UUID{otherVan.unitID}})
	if err != nil {
		t.Fatal(err)
	}

	app := f.cpo.AppID
	base := "/api/v1/cpo/cow/roaming"
	bookingPath := base + "/bookings/" + booking.ID.String()

	// 1. Board 200 and invalid status 400 invalid_query.
	if code, body := call(http.MethodGet, base+"/bookings", app, ownerToken, nil); code != http.StatusOK {
		t.Fatalf("GET /bookings = %d %v, want 200", code, body)
	} else if items, ok := body["items"].([]any); !ok || len(items) == 0 {
		t.Fatalf("GET /bookings missing items: %v", body)
	}
	if code, body := call(http.MethodGet, base+"/bookings?status=NOPE", app, ownerToken, nil); code != http.StatusBadRequest || errorCode(body) != "invalid_query" {
		t.Fatalf("GET /bookings?status=NOPE = %d %v, want 400 invalid_query", code, body)
	}

	// 2. Detail 200 and another CPO's booking -> 404 booking_not_found.
	code, detail := call(http.MethodGet, bookingPath, app, ownerToken, nil)
	if code != http.StatusOK || detail["status"] != StatusPicking {
		t.Fatalf("GET /bookings/{id} = %d %v, want 200 PICKING", code, detail)
	}
	pickingVersion := int64(detail["version"].(float64))
	if code, body := call(http.MethodGet, base+"/bookings/"+otherBooking.ID.String(), app, ownerToken, nil); code != http.StatusNotFound || errorCode(body) != "booking_not_found" {
		t.Fatalf("GET other CPO /bookings/{id} = %d %v, want 404 booking_not_found", code, body)
	}

	// 3. Van choices 200.
	if code, body := call(http.MethodGet, bookingPath+"/van-choices", app, ownerToken, nil); code != http.StatusOK {
		t.Fatalf("GET /van-choices = %d %v, want 200", code, body)
	} else if vans, ok := body["vans"].([]any); !ok || len(vans) != 2 {
		t.Fatalf("GET /van-choices expected 2 vans, got %v", body)
	}

	// 4. Assign on a PICKING booking 200, then repeat with old version -> 409 booking_changed.
	clock.add(time.Second)
	code, assigned := call(http.MethodPost, bookingPath+"/assign", app, ownerToken, map[string]any{
		"version": pickingVersion,
		"unit_id": vanA.unitID.String(),
	})
	if code != http.StatusOK || assigned["status"] != StatusOffered {
		t.Fatalf("POST /assign = %d %v, want 200 OFFERED", code, assigned)
	}
	if code, body := call(http.MethodPost, bookingPath+"/assign", app, ownerToken, map[string]any{
		"version": pickingVersion,
		"unit_id": vanB.unitID.String(),
	}); code != http.StatusConflict || errorCode(body) != "booking_changed" {
		t.Fatalf("stale POST /assign = %d %v, want 409 booking_changed", code, body)
	}

	// Driver accepts the office offer so reassign and cancel can be tested.
	vans := assigned["vans"].([]any)
	latestOffer := vans[len(vans)-1].(map[string]any)
	offerID, err := uuid.Parse(latestOffer["offer_id"].(string))
	if err != nil {
		t.Fatalf("parse offer_id: %v", err)
	}
	if _, err := service.AcceptOffer(bg, driverOf(f, vanA), offerID); err != nil {
		t.Fatal(err)
	}
	accepted, err := service.OfficeBooking(bg, f.owner, booking.ID)
	if err != nil {
		t.Fatal(err)
	}

	// 5. Reassign with same van -> 409 same_van.
	if code, body := call(http.MethodPost, bookingPath+"/reassign", app, ownerToken, map[string]any{
		"version": accepted.Version,
		"unit_id": vanA.unitID.String(),
	}); code != http.StatusConflict || errorCode(body) != "same_van" {
		t.Fatalf("POST /reassign same_van = %d %v, want 409 same_van", code, body)
	}

	// 6. Role without cow.jobs.cancel cancelling -> 403; owner cancelling -> 200 OFFICE_CANCELLED.
	if code, _ := call(http.MethodPost, bookingPath+"/cancel", app, viewerToken, map[string]any{
		"version": accepted.Version,
		"reason":  "Viewer attempt",
	}); code != http.StatusForbidden {
		t.Fatalf("viewer POST /cancel = %d, want 403", code)
	}
	code, cancelled := call(http.MethodPost, bookingPath+"/cancel", app, ownerToken, map[string]any{
		"version": accepted.Version,
		"reason":  "Customer requested cancellation",
	})
	if code != http.StatusOK || cancelled["close_reason"] != CloseOfficeCancelled {
		t.Fatalf("POST /cancel = %d %v, want 200 OFFICE_CANCELLED", code, cancelled)
	}

	// 7. Problems 200.
	if code, body := call(http.MethodGet, base+"/problems", app, ownerToken, nil); code != http.StatusOK {
		t.Fatalf("GET /problems = %d %v, want 200", code, body)
	} else if _, ok := body["items"].([]any); !ok {
		t.Fatalf("GET /problems missing items array: %v", body)
	}

	// 8. Driver offer counts without from/to -> 400 invalid_query; with from/to -> 200.
	if code, body := call(http.MethodGet, base+"/driver-offer-counts", app, ownerToken, nil); code != http.StatusBadRequest || errorCode(body) != "invalid_query" {
		t.Fatalf("GET /driver-offer-counts missing range = %d %v, want 400 invalid_query", code, body)
	}
	from := clock.now().Add(-24 * time.Hour).UTC().Format(time.RFC3339)
	to := clock.now().Add(time.Hour).UTC().Format(time.RFC3339)
	if code, body := call(http.MethodGet, base+"/driver-offer-counts?from="+from+"&to="+to, app, ownerToken, nil); code != http.StatusOK {
		t.Fatalf("GET /driver-offer-counts with range = %d %v, want 200", code, body)
	} else if _, ok := body["items"].([]any); !ok {
		t.Fatalf("GET /driver-offer-counts missing items array: %v", body)
	}
}

func TestCPORoamingDebitNoteDownloadPostgres(t *testing.T) {
	gin.SetMode(gin.TestMode)

	f := newFixture(t)
	other := newFixture(t)
	vanA := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)
	vanB := f.van(f.zone.ID, zoneLat+0.02, zoneLng, 40)
	customer := f.customer("3000")
	// A customer can have only one open booking, so the other booking needs its own.
	otherCustomer := f.customer("3000")
	service, _ := f.tripService()
	now := time.Now().UTC()

	list := search(t, service, customer, nil)
	booking1, _, err := service.CreateBooking(bg, customer.principal, "dn1", BookingRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{vanA.unitID}})
	if err != nil {
		t.Fatal(err)
	}
	otherList := search(t, service, otherCustomer, nil)
	booking2, _, err := service.CreateBooking(bg, otherCustomer.principal, "dn2", BookingRequest{SearchID: otherList.SearchID, UnitIDs: []uuid.UUID{vanB.unitID}})
	if err != nil {
		t.Fatal(err)
	}

	pdfBytes := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\n%%EOF\n")
	storageRoot := t.TempDir()
	relPath := filepath.Join("notes", "roaming-dn1.pdf")
	fullPath := filepath.Join(storageRoot, relPath)
	f.must(os.MkdirAll(filepath.Dir(fullPath), 0o755))
	f.must(os.WriteFile(fullPath, pdfBytes, 0o644))
	sum := sha256.Sum256(pdfBytes)
	pdfSHA := hex.EncodeToString(sum[:])

	var walletRow models.Wallet
	f.must(f.database.First(&walletRow, "cpo_id = ? AND customer_id = ?", f.cpo.ID, customer.principal.CustomerID).Error)
	walletTxID := uuid.New()
	f.must(f.database.Create(&models.WalletTransaction{
		ID: walletTxID, WalletID: walletRow.ID, CPOID: f.cpo.ID, RoamingBookingID: &booking1.ID,
		Amount: decimal.NewFromFloat(11.80), TransactionType: constants.WalletTransactionTypeDebit,
		Status: "COMPLETED", CreatedAt: now, UpdatedAt: now,
	}).Error)
	bookingInvoiceID := uuid.New()
	f.must(f.database.Exec(
		`INSERT INTO cow_roaming_booking_invoices (id, cpo_id, customer_id, booking_id, invoice_number, financial_year, serial, issued_at, snapshot_version, renderer_version, snapshot, generation_status, available_at, created_at, updated_at)
		 VALUES (?, ?, ?, ?, 'INV/26-27/000001', '26-27', 1, ?, 1, 'v1', '{}'::jsonb, 'PENDING', ?, ?, ?)`,
		bookingInvoiceID, f.cpo.ID, customer.principal.CustomerID, booking1.ID, now, now, now, now,
	).Error)
	noteID := uuid.New()
	f.must(f.database.Exec(
		`INSERT INTO debit_notes (id, cpo_id, customer_id, wallet_transaction_id, booking_invoice_id, note_number, financial_year, serial, issued_at, taxable, gst, total, snapshot_version, renderer_version, snapshot, generation_status, available_at, storage_path, mime_type, file_size, sha256, ready_at, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, 'DN/26-27/000001', '26-27', 1, ?, 10.00, 1.80, 11.80, 1, 'v1', '{}'::jsonb, 'READY', ?, ?, 'application/pdf', ?, ?, ?, ?, ?)`,
		noteID, f.cpo.ID, customer.principal.CustomerID, walletTxID, bookingInvoiceID, now, now, relPath, int64(len(pdfBytes)), pdfSHA, now, now, now,
	).Error)

	loc, _ := time.LoadLocation("Asia/Kolkata")
	invService, err := invoice.NewService(f.database, config.Invoice{StorageRoot: storageRoot, WorkerPoll: time.Second, BatchSize: 10}, loc)
	f.must(err)
	service.WithInvoices(invService)

	noJobsRead := f.staff(constants.CPORoleViewer)
	f.must(f.database.Exec(
		`INSERT INTO cpo_membership_permission_overrides (membership_id, permission, effect, created_by)
		 SELECT id, ?, 'DENY', user_id FROM cpo_memberships WHERE cpo_id = ? AND user_id = ?`,
		cpopermissions.CowJobsRead, f.cpo.ID, noJobsRead.UserID,
	).Error)

	tokens, err := security.NewTokenManager("roaming-dn-test", "roaming-dn-test-api", 15*time.Minute, []byte(strings.Repeat("s", 32)), []byte(strings.Repeat("e", 32)))
	f.must(err)
	authService, err := auth.NewService(f.database, config.Auth{Issuer: "roaming-dn-test", Audience: "roaming-dn-test-api", AccessTTL: 15 * time.Minute, SessionTTL: time.Hour, RateLimitWindow: time.Minute, RateLimitMax: 100}, false, nil, tokens)
	f.must(err)

	issueToken := func(p auth.Principal) string {
		sid := uuid.New()
		f.must(f.database.Create(&models.AuthSession{ID: sid, UserID: p.UserID, Scope: constants.AuthScopeCPO, CPOID: p.CPOID, Role: p.Role, TokenVersion: 1, CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(time.Hour)}).Error)
		tok, _, err := tokens.Issue(now, p.UserID, sid, constants.AuthScopeCPO, p.CPOID, p.Role, 1)
		f.must(err)
		return tok
	}

	ownerToken := issueToken(f.owner)
	noPermToken := issueToken(noJobsRead)
	otherToken := issueToken(other.owner)

	router := gin.New()
	RegisterCPORoutes(router.Group("/api/v1/cpo/cow/roaming"), authService, service)

	call := func(path, appID, bearer string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+bearer)
		req.Header.Set("X-CPO-App-ID", appID)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Ready note returns PDF for staff with cow.jobs.read.
	if rec := call("/api/v1/cpo/cow/roaming/bookings/"+booking1.ID.String()+"/debit-notes/"+noteID.String(), f.cpo.AppID, ownerToken); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/pdf" || !strings.HasPrefix(rec.Body.String(), "%PDF-") {
		t.Fatalf("ready GET booking debit note = %d %q, want 200 application/pdf", rec.Code, rec.Header().Get("Content-Type"))
	}
	// 2. Staff without cow.jobs.read gets 403.
	if rec := call("/api/v1/cpo/cow/roaming/bookings/"+booking1.ID.String()+"/debit-notes/"+noteID.String(), f.cpo.AppID, noPermToken); rec.Code != http.StatusForbidden {
		t.Fatalf("no-perm GET booking debit note = %d, want 403", rec.Code)
	}
	// 3. Another company gets 404.
	if rec := call("/api/v1/cpo/cow/roaming/bookings/"+booking1.ID.String()+"/debit-notes/"+noteID.String(), other.cpo.AppID, otherToken); rec.Code != http.StatusNotFound {
		t.Fatalf("other CPO GET booking debit note = %d, want 404", rec.Code)
	}
	// 4. Another booking's id gets 404.
	if rec := call("/api/v1/cpo/cow/roaming/bookings/"+booking2.ID.String()+"/debit-notes/"+noteID.String(), f.cpo.AppID, ownerToken); rec.Code != http.StatusNotFound {
		t.Fatalf("different booking GET booking debit note = %d, want 404", rec.Code)
	}
}

func TestCPORoamingCreditNoteDownloadPostgres(t *testing.T) {
	gin.SetMode(gin.TestMode)

	f := newFixture(t)
	other := newFixture(t)
	vanA := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)
	customer := f.customer("3000")
	service, _ := f.tripService()
	now := time.Now().UTC()

	list := search(t, service, customer, nil)
	booking1, _, err := service.CreateBooking(bg, customer.principal, "cn1", BookingRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{vanA.unitID}})
	if err != nil {
		t.Fatal(err)
	}
	booking2, _, err := service.CreateBooking(bg, customer.principal, "cn2", BookingRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{vanA.unitID}})
	if err != nil {
		t.Fatal(err)
	}

	pdfBytes := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\n%%EOF\n")
	storageRoot := t.TempDir()
	relPath := filepath.Join("notes", "roaming-cn1.pdf")
	fullPath := filepath.Join(storageRoot, relPath)
	f.must(os.MkdirAll(filepath.Dir(fullPath), 0o755))
	f.must(os.WriteFile(fullPath, pdfBytes, 0o644))
	sum := sha256.Sum256(pdfBytes)
	pdfSHA := hex.EncodeToString(sum[:])

	var walletRow models.Wallet
	f.must(f.database.First(&walletRow, "cpo_id = ? AND customer_id = ?", f.cpo.ID, customer.principal.CustomerID).Error)
	walletTxID := uuid.New()
	f.must(f.database.Create(&models.WalletTransaction{
		ID: walletTxID, WalletID: walletRow.ID, CPOID: f.cpo.ID, RoamingBookingID: &booking1.ID,
		Amount: decimal.NewFromFloat(11.80), TransactionType: constants.WalletTransactionTypeCredit,
		Status: "COMPLETED", CreatedAt: now, UpdatedAt: now,
	}).Error)
	bookingInvoiceID := uuid.New()
	f.must(f.database.Exec(
		`INSERT INTO cow_roaming_booking_invoices (id, cpo_id, customer_id, booking_id, invoice_number, financial_year, serial, issued_at, snapshot_version, renderer_version, snapshot, generation_status, available_at, created_at, updated_at)
		 VALUES (?, ?, ?, ?, 'INV/26-27/000001', '26-27', 1, ?, 1, 'v1', '{}'::jsonb, 'PENDING', ?, ?, ?)`,
		bookingInvoiceID, f.cpo.ID, customer.principal.CustomerID, booking1.ID, now, now, now, now,
	).Error)
	noteID := uuid.New()
	f.must(f.database.Exec(
		`INSERT INTO credit_notes (id, cpo_id, customer_id, wallet_transaction_id, booking_invoice_id, note_number, financial_year, serial, issued_at, taxable, gst, total, snapshot_version, renderer_version, snapshot, generation_status, available_at, storage_path, mime_type, file_size, sha256, ready_at, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, 'CN/26-27/000001', '26-27', 1, ?, 10.00, 1.80, 11.80, 1, 'v1', '{}'::jsonb, 'READY', ?, ?, 'application/pdf', ?, ?, ?, ?, ?)`,
		noteID, f.cpo.ID, customer.principal.CustomerID, walletTxID, bookingInvoiceID, now, now, relPath, int64(len(pdfBytes)), pdfSHA, now, now, now,
	).Error)

	loc, _ := time.LoadLocation("Asia/Kolkata")
	invService, err := invoice.NewService(f.database, config.Invoice{StorageRoot: storageRoot, WorkerPoll: time.Second, BatchSize: 10}, loc)
	f.must(err)
	service.WithInvoices(invService)

	noJobsRead := f.staff(constants.CPORoleViewer)
	f.must(f.database.Exec(
		`INSERT INTO cpo_membership_permission_overrides (membership_id, permission, effect, created_by)
		 SELECT id, ?, 'DENY', user_id FROM cpo_memberships WHERE cpo_id = ? AND user_id = ?`,
		cpopermissions.CowJobsRead, f.cpo.ID, noJobsRead.UserID,
	).Error)

	tokens, err := security.NewTokenManager("roaming-cn-test", "roaming-cn-test-api", 15*time.Minute, []byte(strings.Repeat("s", 32)), []byte(strings.Repeat("e", 32)))
	f.must(err)
	authService, err := auth.NewService(f.database, config.Auth{Issuer: "roaming-cn-test", Audience: "roaming-cn-test-api", AccessTTL: 15 * time.Minute, SessionTTL: time.Hour, RateLimitWindow: time.Minute, RateLimitMax: 100}, false, nil, tokens)
	f.must(err)

	issueToken := func(p auth.Principal) string {
		sid := uuid.New()
		f.must(f.database.Create(&models.AuthSession{ID: sid, UserID: p.UserID, Scope: constants.AuthScopeCPO, CPOID: p.CPOID, Role: p.Role, TokenVersion: 1, CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(time.Hour)}).Error)
		tok, _, err := tokens.Issue(now, p.UserID, sid, constants.AuthScopeCPO, p.CPOID, p.Role, 1)
		f.must(err)
		return tok
	}

	ownerToken := issueToken(f.owner)
	noPermToken := issueToken(noJobsRead)
	otherToken := issueToken(other.owner)

	router := gin.New()
	RegisterCPORoutes(router.Group("/api/v1/cpo/cow/roaming"), authService, service)

	call := func(path, appID, bearer string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+bearer)
		req.Header.Set("X-CPO-App-ID", appID)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Ready note returns PDF for staff with cow.jobs.read.
	if rec := call("/api/v1/cpo/cow/roaming/bookings/"+booking1.ID.String()+"/credit-notes/"+noteID.String(), f.cpo.AppID, ownerToken); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/pdf" || !strings.HasPrefix(rec.Body.String(), "%PDF-") {
		t.Fatalf("ready GET booking credit note = %d %q, want 200 application/pdf", rec.Code, rec.Header().Get("Content-Type"))
	}
	// 2. Staff without cow.jobs.read gets 403.
	if rec := call("/api/v1/cpo/cow/roaming/bookings/"+booking1.ID.String()+"/credit-notes/"+noteID.String(), f.cpo.AppID, noPermToken); rec.Code != http.StatusForbidden {
		t.Fatalf("no-perm GET booking credit note = %d, want 403", rec.Code)
	}
	// 3. Another company gets 404.
	if rec := call("/api/v1/cpo/cow/roaming/bookings/"+booking1.ID.String()+"/credit-notes/"+noteID.String(), other.cpo.AppID, otherToken); rec.Code != http.StatusNotFound {
		t.Fatalf("other CPO GET booking credit note = %d, want 404", rec.Code)
	}
	// 4. Another booking's id gets 404.
	if rec := call("/api/v1/cpo/cow/roaming/bookings/"+booking2.ID.String()+"/credit-notes/"+noteID.String(), f.cpo.AppID, ownerToken); rec.Code != http.StatusNotFound {
		t.Fatalf("different booking GET booking credit note = %d, want 404", rec.Code)
	}
}
