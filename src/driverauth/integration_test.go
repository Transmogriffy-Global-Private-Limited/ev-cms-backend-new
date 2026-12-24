package driverauth

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const testAudience = "driver-test-api"

type driverFixture struct {
	t        *testing.T
	database *gorm.DB
	box      *security.SecretBox
	service  *Service
	base     *security.TokenManager
	ip       string
}

func newDriverFixture(t *testing.T, rateLimitMax int) *driverFixture {
	t.Helper()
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
	box, err := security.NewSecretBox("driver-test", []byte(strings.Repeat("m", 32)))
	if err != nil {
		t.Fatal(err)
	}
	signing, encryption := []byte(strings.Repeat("s", 32)), []byte(strings.Repeat("e", 32))
	driverTokens, err := security.NewTokenManager("driver-test", testAudience+AudienceSuffix, 15*time.Minute, signing, encryption)
	if err != nil {
		t.Fatal(err)
	}
	baseTokens, err := security.NewTokenManager("driver-test", testAudience, 15*time.Minute, signing, encryption)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Auth{
		OTPExpiry: 10 * time.Minute, OTPResendCooldown: time.Millisecond, OTPHMACKey: []byte(strings.Repeat("o", 32)),
		RateLimitWindow: time.Minute, RateLimitMax: rateLimitMax, SessionTTL: 24 * time.Hour,
		LoginMaxAttempts: 3, LoginLockDuration: time.Minute,
	}
	service, err := NewService(gormDB, cfg, true, cmsmail.NewOutbox(box), driverTokens)
	if err != nil {
		t.Fatal(err)
	}
	// A unique client address per fixture keeps rate-limit buckets isolated.
	return &driverFixture{t: t, database: gormDB, box: box, service: service, base: baseTokens, ip: randomTestIP()}
}

func randomTestIP() string {
	id := uuid.New()
	return fmt.Sprintf("10.%d.%d.%d", id[0], id[1], id[2]%254+1)
}

func (f *driverFixture) meta() RequestMetadata {
	ip := f.ip
	return RequestMetadata{IPAddress: &ip, UserAgent: "driver-integration-test"}
}

func (f *driverFixture) createCPO(cowEnabled bool) models.CPO {
	f.t.Helper()
	now := time.Now().UTC()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")
	cpo := models.CPO{
		ID: uuid.New(), Slug: "driver-" + suffix, BusinessName: "Driver Test CPO",
		CompanyType: constants.CPOCompanyTypeCompany, Status: constants.CPOStatusActive,
		GSTIN: testsupport.ValidGSTIN("19"), Address: "1 Test Road", City: "Kolkata",
		State: "West Bengal", Pincode: "700001", StatusReason: "Driver authentication fixture", StatusChangedAt: now,
		AppID: "cpo_dummy_" + suffix, AppIDMode: constants.CPOAppIDModeDummy, AppIDUpdatedAt: now, CreatedAt: now, UpdatedAt: now,
	}
	if err := f.database.Create(&cpo).Error; err != nil {
		f.t.Fatalf("create CPO: %v", err)
	}
	if cowEnabled {
		actor := models.User{ID: uuid.New(), Email: uuid.NewString() + "@example.com", PasswordHash: "not-used", FullName: "Driver Test Actor", IsActive: true, IsVerified: true, PasswordChangedAt: now, CreatedAt: now, UpdatedAt: now}
		if err := f.database.Create(&actor).Error; err != nil {
			f.t.Fatal(err)
		}
		if err := f.database.Exec(`INSERT INTO cpo_module_entitlements (cpo_id,module_key,enabled,version,reason,changed_by_user_id,changed_at)
            VALUES (?, 'cow', true, 1, 'Driver integration test', ?, ?)`, cpo.ID, actor.ID, now).Error; err != nil {
			f.t.Fatal(err)
		}
	}
	return cpo
}

func (f *driverFixture) setCow(cpoID uuid.UUID, enabled bool) {
	f.t.Helper()
	if err := f.database.Exec(`UPDATE cpo_module_entitlements SET enabled = ? WHERE cpo_id = ? AND module_key = 'cow'`, enabled, cpoID).Error; err != nil {
		f.t.Fatal(err)
	}
}

func (f *driverFixture) mail(template, email string) cmsmail.MessagePayload {
	f.t.Helper()
	var job models.MailOutbox
	if err := f.database.Where("to_email = ? AND template = ?", email, template).Order("created_at DESC").First(&job).Error; err != nil {
		f.t.Fatalf("load %s mail: %v", template, err)
	}
	plaintext, err := f.box.Open(job.PayloadCiphertext, []byte("ev-cms-mail:"+template+":"+email))
	if err != nil {
		f.t.Fatalf("decrypt %s mail: %v", template, err)
	}
	var payload cmsmail.MessagePayload
	if err := json.Unmarshal(plaintext, &payload); err != nil {
		f.t.Fatal(err)
	}
	return payload
}

type provisioned struct {
	DriverID uuid.UUID
	CPOID    uuid.UUID
}

// provision creates the account the way CPO staff do (CreateAccountTx) and
// sets its password the way the Driver does on first sign-in: forgot, then
// reset with the code and recovery ID from the mail.
func (f *driverFixture) provision(appID, email, password string) provisioned {
	f.t.Helper()
	ctx := context.Background()
	var cpo models.CPO
	if err := f.database.Where("app_id = ?", appID).Take(&cpo).Error; err != nil {
		f.t.Fatalf("find CPO: %v", err)
	}
	now := time.Now().UTC()
	staff := models.User{ID: uuid.New(), Email: uuid.NewString() + "@example.com", PasswordHash: "not-used", FullName: "Provisioning Staff",
		IsActive: true, IsVerified: true, PasswordChangedAt: now, CreatedAt: now, UpdatedAt: now}
	if err := f.database.Create(&staff).Error; err != nil {
		f.t.Fatal(err)
	}
	input, err := NormalizeNewAccount(NewAccount{Email: email, FullName: "Test Driver"})
	if err != nil {
		f.t.Fatal(err)
	}
	var driverID uuid.UUID
	if err := f.database.Transaction(func(tx *gorm.DB) error {
		driverID, err = CreateAccountTx(tx, cpo.ID, staff.ID, input, now)
		return err
	}); err != nil {
		f.t.Fatalf("create account: %v", err)
	}
	if err := f.service.ForgotPassword(ctx, appID, ForgotPasswordRequest{Email: email}, f.meta()); err != nil {
		f.t.Fatalf("forgot password: %v", err)
	}
	reset := f.mail(resetMailTemplate, input.Email)
	challengeID, err := uuid.Parse(reset.ChallengeID)
	if err != nil {
		f.t.Fatalf("reset mail recovery ID: %v", err)
	}
	if err := f.service.ResetPassword(ctx, appID, ResetPasswordRequest{ChallengeID: challengeID, Code: reset.Code, NewPassword: password}, f.meta()); err != nil {
		f.t.Fatalf("reset password: %v", err)
	}
	return provisioned{DriverID: driverID, CPOID: cpo.ID}
}

func (f *driverFixture) login(appID, email, password string) TokenResponse {
	f.t.Helper()
	ctx := context.Background()
	challenge, err := f.service.Login(ctx, appID, LoginRequest{Email: email, Password: password}, f.meta())
	if err != nil {
		f.t.Fatalf("login: %v", err)
	}
	tokens, err := f.service.VerifyLogin(ctx, appID, VerifyLoginRequest{ChallengeID: challenge.ChallengeID, Code: f.mail(loginMailTemplate, email).Code}, f.meta())
	if err != nil {
		f.t.Fatalf("verify login: %v", err)
	}
	return tokens
}

// extraSession adds a second live session next to the current one, as logins
// before the one-device rule left behind.
func (f *driverFixture) extraSession(cpo models.CPO, driverID uuid.UUID) TokenResponse {
	f.t.Helper()
	var tokens TokenResponse
	if err := f.database.Transaction(func(tx *gorm.DB) error {
		account, err := lockAccount(tx, driverID, cpo.ID)
		if err != nil {
			return err
		}
		tokens, err = f.service.createSession(tx, tenant{ID: cpo.ID, AppID: cpo.AppID, BusinessName: cpo.BusinessName}, account, f.meta(), f.service.now())
		return err
	}); err != nil {
		f.t.Fatalf("extra session: %v", err)
	}
	return tokens
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	apiErr, ok := asAPIError(err)
	if !ok || apiErr.Code != code {
		t.Fatalf("error = %v, want %s", err, code)
	}
}

func TestDriverAuthLifecyclePostgres(t *testing.T) {
	f := newDriverFixture(t, 1000)
	ctx := context.Background()
	cpoA, cpoB, noCow := f.createCPO(true), f.createCPO(true), f.createCPO(false)
	email := "driver-" + uuid.NewString() + "@example.com"
	password := "DriverPassword!123"

	// CoW gate: disabled grant and unknown app are indistinguishable.
	_, err := f.service.Login(ctx, noCow.AppID, LoginRequest{Email: email, Password: password}, f.meta())
	wantCode(t, err, "cow_driver_unavailable")
	_, err = f.service.Login(ctx, "cpo_dummy_unknown_"+uuid.NewString(), LoginRequest{Email: email, Password: password}, f.meta())
	wantCode(t, err, "cow_driver_unavailable")
	_, err = f.service.Login(ctx, "", LoginRequest{Email: email, Password: password}, f.meta())
	wantCode(t, err, "missing_cpo_app_id")

	// Accounts come from CPO staff; the same email at another CPO is an
	// independent account.
	accountA := f.provision(cpoA.AppID, email, password)
	accountB := f.provision(cpoB.AppID, email, password+"B")
	if accountB.DriverID == accountA.DriverID || accountA.CPOID != cpoA.ID || accountB.CPOID != cpoB.ID {
		t.Fatalf("cross-CPO accounts = %+v %+v", accountA, accountB)
	}

	// Login and cross-CPO challenge isolation.
	_, err = f.service.Login(ctx, cpoA.AppID, LoginRequest{Email: email, Password: password + "B"}, f.meta())
	wantCode(t, err, "invalid_credentials")
	loginChallenge, err := f.service.Login(ctx, cpoA.AppID, LoginRequest{Email: email, Password: password}, f.meta())
	if err != nil {
		t.Fatal(err)
	}
	code := f.mail(loginMailTemplate, email).Code
	_, err = f.service.VerifyLogin(ctx, cpoB.AppID, VerifyLoginRequest{ChallengeID: loginChallenge.ChallengeID, Code: code}, f.meta())
	wantCode(t, err, "invalid_challenge")
	tokens, err := f.service.VerifyLogin(ctx, cpoA.AppID, VerifyLoginRequest{ChallengeID: loginChallenge.ChallengeID, Code: code}, f.meta())
	if err != nil || tokens.DriverID != accountA.DriverID || tokens.CPOAppID != cpoA.AppID {
		t.Fatalf("verify login = %+v, %v", tokens, err)
	}
	principal, err := f.service.ValidateAccess(ctx, tokens.AccessToken)
	if err != nil || principal.DriverID != accountA.DriverID || principal.CPOID != cpoA.ID || principal.Driver.Email != email {
		t.Fatalf("validate access = %+v, %v", principal, err)
	}

	// Plane isolation: a Driver token does not parse on the CMS audience, and a
	// customer-shaped token from the CMS audience does not authenticate a Driver.
	if _, err := f.base.Parse(tokens.AccessToken, time.Now().UTC()); err == nil {
		t.Fatal("driver token parsed with the CMS audience")
	}
	cpoID := cpoA.ID
	foreign, _, err := f.base.Issue(time.Now().UTC(), accountA.DriverID, principal.SessionID, constants.AuthScopeCustomer, &cpoID, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.service.ValidateAccess(ctx, foreign)
	wantCode(t, err, "unauthorized")

	// Refresh rotation, then reuse of the spent token revokes the session.
	rotated, err := f.service.Refresh(ctx, cpoA.AppID, RefreshRequest{RefreshToken: tokens.RefreshToken}, f.meta())
	if err != nil || rotated.RefreshToken == tokens.RefreshToken {
		t.Fatalf("refresh = %+v, %v", rotated, err)
	}
	_, err = f.service.Refresh(ctx, cpoB.AppID, RefreshRequest{RefreshToken: rotated.RefreshToken}, f.meta())
	wantCode(t, err, "invalid_refresh_token")
	_, err = f.service.Refresh(ctx, cpoA.AppID, RefreshRequest{RefreshToken: tokens.RefreshToken}, f.meta())
	wantCode(t, err, "invalid_refresh_token")
	_, err = f.service.ValidateAccess(ctx, rotated.AccessToken)
	wantCode(t, err, "unauthorized")
	_, err = f.service.Refresh(ctx, cpoA.AppID, RefreshRequest{RefreshToken: rotated.RefreshToken}, f.meta())
	wantCode(t, err, "invalid_refresh_token")

	// Disabling CoW: no new login, strict reads refused, refresh revokes,
	// termination (logout) still works.
	first := f.login(cpoA.AppID, email, password)
	second := f.extraSession(cpoA, accountA.DriverID)
	f.setCow(cpoA.ID, false)
	_, err = f.service.Login(ctx, cpoA.AppID, LoginRequest{Email: email, Password: password}, f.meta())
	wantCode(t, err, "cow_driver_unavailable")
	_, err = f.service.ValidateAccess(ctx, first.AccessToken)
	wantCode(t, err, "cow_driver_unavailable")
	_, err = f.service.Refresh(ctx, cpoA.AppID, RefreshRequest{RefreshToken: second.RefreshToken}, f.meta())
	wantCode(t, err, "invalid_refresh_token")
	terminal, err := f.service.validateAccess(ctx, first.AccessToken, false)
	if err != nil {
		t.Fatalf("termination auth after CoW disable: %v", err)
	}
	if err := f.service.Logout(ctx, terminal); err != nil {
		t.Fatal(err)
	}
	f.setCow(cpoA.ID, true)
	_, err = f.service.ValidateAccess(ctx, first.AccessToken)
	wantCode(t, err, "unauthorized")
	_, err = f.service.ValidateAccess(ctx, second.AccessToken)
	wantCode(t, err, "unauthorized")

	// OTP attempt cap.
	capped, err := f.service.Login(ctx, cpoA.AppID, LoginRequest{Email: email, Password: password}, f.meta())
	if err != nil {
		t.Fatal(err)
	}
	cappedCode := f.mail(loginMailTemplate, email).Code
	bad := "000000"
	if cappedCode == bad {
		bad = "111111"
	}
	for range maxChallengeAttempts {
		_, err = f.service.VerifyLogin(ctx, cpoA.AppID, VerifyLoginRequest{ChallengeID: capped.ChallengeID, Code: bad}, f.meta())
		wantCode(t, err, "invalid_challenge")
	}
	_, err = f.service.VerifyLogin(ctx, cpoA.AppID, VerifyLoginRequest{ChallengeID: capped.ChallengeID, Code: cappedCode}, f.meta())
	wantCode(t, err, "invalid_challenge")

	// Resend replaces the login challenge; the old one cannot complete.
	original, err := f.service.Login(ctx, cpoA.AppID, LoginRequest{Email: email, Password: password}, f.meta())
	if err != nil {
		t.Fatal(err)
	}
	originalCode := f.mail(loginMailTemplate, email).Code
	time.Sleep(5 * time.Millisecond)
	resent, err := f.service.ResendLogin(ctx, cpoA.AppID, ResendRequest{ChallengeID: original.ChallengeID}, f.meta())
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.service.VerifyLogin(ctx, cpoA.AppID, VerifyLoginRequest{ChallengeID: original.ChallengeID, Code: originalCode}, f.meta())
	wantCode(t, err, "invalid_challenge")
	if _, err := f.service.VerifyLogin(ctx, cpoA.AppID, VerifyLoginRequest{ChallengeID: resent.ChallengeID, Code: f.mail(loginMailTemplate, email).Code}, f.meta()); err != nil {
		t.Fatalf("verify resent login: %v", err)
	}

	// Password reset revokes every session; old password stops working.
	live := f.login(cpoA.AppID, email, password)
	if err := f.service.ForgotPassword(ctx, cpoA.AppID, ForgotPasswordRequest{Email: "nobody-" + uuid.NewString() + "@example.com"}, f.meta()); err != nil {
		t.Fatalf("forgot unknown account: %v", err)
	}
	if err := f.service.ForgotPassword(ctx, cpoA.AppID, ForgotPasswordRequest{Email: email}, f.meta()); err != nil {
		t.Fatal(err)
	}
	reset := f.mail(resetMailTemplate, email)
	resetID, err := uuid.Parse(reset.ChallengeID)
	if err != nil {
		t.Fatalf("reset mail lacks challenge id: %v", err)
	}
	newPassword := "DriverPassword!456"
	if err := f.service.ResetPassword(ctx, cpoA.AppID, ResetPasswordRequest{ChallengeID: resetID, Code: reset.Code, NewPassword: newPassword}, f.meta()); err != nil {
		t.Fatal(err)
	}
	_, err = f.service.ValidateAccess(ctx, live.AccessToken)
	wantCode(t, err, "unauthorized")
	_, err = f.service.Login(ctx, cpoA.AppID, LoginRequest{Email: email, Password: password}, f.meta())
	wantCode(t, err, "invalid_credentials")
	afterReset := f.login(cpoA.AppID, email, newPassword)

	// Sessions list, revoke, change password, logout-all.
	other := f.extraSession(cpoA, accountA.DriverID)
	current, err := f.service.ValidateAccess(ctx, afterReset.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := f.service.ListSessions(ctx, current)
	if err != nil || len(sessions) != 2 {
		t.Fatalf("sessions = %d, %v", len(sessions), err)
	}
	otherPrincipal, err := f.service.ValidateAccess(ctx, other.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	wantCode(t, f.service.RevokeSession(ctx, current, uuid.New()), "session_not_found")
	if err := f.service.RevokeSession(ctx, current, otherPrincipal.SessionID); err != nil {
		t.Fatal(err)
	}
	_, err = f.service.ValidateAccess(ctx, other.AccessToken)
	wantCode(t, err, "unauthorized")
	wantCode(t, f.service.ChangePassword(ctx, current, ChangePasswordRequest{CurrentPassword: "WrongPassword!1", NewPassword: "DriverPassword!789"}), "invalid_current_password")
	if err := f.service.ChangePassword(ctx, current, ChangePasswordRequest{CurrentPassword: newPassword, NewPassword: "DriverPassword!789"}); err != nil {
		t.Fatal(err)
	}
	_, err = f.service.ValidateAccess(ctx, afterReset.AccessToken)
	wantCode(t, err, "unauthorized")
	final := f.login(cpoA.AppID, email, "DriverPassword!789")
	finalPrincipal, err := f.service.ValidateAccess(ctx, final.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.service.LogoutAll(ctx, finalPrincipal); err != nil {
		t.Fatal(err)
	}
	_, err = f.service.ValidateAccess(ctx, final.AccessToken)
	wantCode(t, err, "unauthorized")

	// Account B at the other CPO was never affected.
	f.login(cpoB.AppID, email, password+"B")

	// Lockout after LoginMaxAttempts wrong passwords.
	for range 3 {
		_, err = f.service.Login(ctx, cpoB.AppID, LoginRequest{Email: email, Password: "WrongPassword!1"}, f.meta())
		wantCode(t, err, "invalid_credentials")
	}
	_, err = f.service.Login(ctx, cpoB.AppID, LoginRequest{Email: email, Password: password + "B"}, f.meta())
	wantCode(t, err, "invalid_credentials")

	// Driver actions audit the Driver actor and no user_id.
	var audits int64
	if err := f.database.Model(&models.AuditLog{}).Where("cpo_id = ? AND action = ? AND user_id IS NULL AND details->>'actor_driver_id' = ?",
		cpoA.ID, "COW_DRIVER_PASSWORD_RESET", accountA.DriverID.String()).Count(&audits).Error; err != nil || audits < 1 {
		t.Fatalf("password reset audit rows = %d, %v", audits, err)
	}

	// Migration DOWN refuses while Driver data exists.
	down, err := os.ReadFile("../../db/migrations/000084_cow_driver_auth.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	tx := f.database.Begin()
	downErr := tx.Exec(string(down)).Error
	tx.Rollback()
	if downErr == nil || !strings.Contains(downErr.Error(), "cannot roll back migration 84") {
		t.Fatalf("migration 84 down guard = %v", downErr)
	}
}

func TestDriverAuthConcurrentLoginKeepsOneOpenChallengePostgres(t *testing.T) {
	f := newDriverFixture(t, 1000)
	ctx := context.Background()
	cpo := f.createCPO(true)
	email := "driver-race-" + uuid.NewString() + "@example.com"
	password := "DriverPassword!123"
	account := f.provision(cpo.AppID, email, password)
	start := make(chan struct{})
	errs := make(chan error, 4)
	var group sync.WaitGroup
	for range 4 {
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			_, err := f.service.Login(ctx, cpo.AppID, LoginRequest{Email: email, Password: password}, f.meta())
			errs <- err
		}()
	}
	close(start)
	group.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent login: %v", err)
		}
	}
	var open int64
	if err := f.database.Model(&driverAuthChallenge{}).Where("driver_id = ? AND purpose = ? AND consumed_at IS NULL AND invalidated_at IS NULL",
		account.DriverID, purposeLogin).Count(&open).Error; err != nil || open != 1 {
		t.Fatalf("open login challenges = %d, %v", open, err)
	}
}

func TestDriverAuthRateLimitPostgres(t *testing.T) {
	f := newDriverFixture(t, 2)
	ctx := context.Background()
	cpo := f.createCPO(true)
	request := LoginRequest{Email: "nobody-" + uuid.NewString() + "@example.com", Password: "WrongPassword!1"}
	for range 2 {
		_, err := f.service.Login(ctx, cpo.AppID, request, f.meta())
		wantCode(t, err, "invalid_credentials")
	}
	_, err := f.service.Login(ctx, cpo.AppID, request, f.meta())
	wantCode(t, err, "rate_limited")
}

func TestDriverRoutesBindAppIDAndTerminationPostgres(t *testing.T) {
	gin.SetMode(gin.TestMode)
	f := newDriverFixture(t, 1000)
	cpoA, cpoB := f.createCPO(true), f.createCPO(true)
	email := "driver-http-" + uuid.NewString() + "@example.com"
	f.provision(cpoA.AppID, email, "DriverPassword!123")
	tokens := f.login(cpoA.AppID, email, "DriverPassword!123")
	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/driver"), f.service)
	call := func(method, path, appID string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(method, path, nil)
		request.Header.Set("Authorization", "Bearer "+tokens.AccessToken)
		if appID != "" {
			request.Header.Set(CPOAppIDHeader, appID)
		}
		router.ServeHTTP(recorder, request)
		return recorder
	}
	if got := call(http.MethodGet, "/api/v1/driver/me", cpoA.AppID); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), email) || got.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("GET /me = %d %s", got.Code, got.Body.String())
	}
	if got := call(http.MethodGet, "/api/v1/driver/me", cpoB.AppID); got.Code != http.StatusForbidden || !strings.Contains(got.Body.String(), "cpo_app_id_mismatch") {
		t.Fatalf("GET /me other app = %d %s", got.Code, got.Body.String())
	}
	if got := call(http.MethodGet, "/api/v1/driver/me", ""); got.Code != http.StatusBadRequest {
		t.Fatalf("GET /me no app = %d", got.Code)
	}
	f.setCow(cpoA.ID, false)
	if got := call(http.MethodGet, "/api/v1/driver/auth/sessions", cpoA.AppID); got.Code != http.StatusForbidden || !strings.Contains(got.Body.String(), "cow_driver_unavailable") {
		t.Fatalf("GET sessions with CoW off = %d %s", got.Code, got.Body.String())
	}
	if got := call(http.MethodPost, "/api/v1/driver/auth/logout", cpoA.AppID); got.Code != http.StatusNoContent {
		t.Fatalf("logout with CoW off = %d %s", got.Code, got.Body.String())
	}
	if got := call(http.MethodPost, "/api/v1/driver/auth/logout", cpoA.AppID); got.Code != http.StatusUnauthorized {
		t.Fatalf("logout after logout = %d", got.Code)
	}
}
