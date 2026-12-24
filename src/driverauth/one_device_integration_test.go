package driverauth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type oneDeviceFixture struct {
	*driverFixture
	cpo      models.CPO
	email    string
	password string
	driverID uuid.UUID
}

func newOneDeviceFixture(t *testing.T) *oneDeviceFixture {
	f := newDriverFixture(t, 1000)
	cpo := f.createCPO(true)
	email, password := "driver-device-"+uuid.NewString()+"@example.com", "DriverPassword!123"
	account := f.provision(cpo.AppID, email, password)
	return &oneDeviceFixture{driverFixture: f, cpo: cpo, email: email, password: password, driverID: account.DriverID}
}

// request passes the password step and returns the verify request.
func (f *oneDeviceFixture) request(logOutOthers *bool) VerifyLoginRequest {
	f.t.Helper()
	challenge, err := f.service.Login(context.Background(), f.cpo.AppID, LoginRequest{Email: f.email, Password: f.password}, f.meta())
	if err != nil {
		f.t.Fatal(err)
	}
	return VerifyLoginRequest{ChallengeID: challenge.ChallengeID, Code: f.mail(loginMailTemplate, f.email).Code, LogOutOtherDevices: logOutOthers}
}

func (f *oneDeviceFixture) verify(request VerifyLoginRequest) (TokenResponse, error) {
	return f.service.VerifyLogin(context.Background(), f.cpo.AppID, request, f.meta())
}

func (f *oneDeviceFixture) access(tokens TokenResponse) error {
	_, err := f.service.ValidateAccess(context.Background(), tokens.AccessToken)
	return err
}

func (f *oneDeviceFixture) count(query string, args ...any) int64 {
	f.t.Helper()
	var n int64
	if err := f.database.Raw(query, args...).Scan(&n).Error; err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *oneDeviceFixture) switches() int64 {
	return f.count(`SELECT count(*) FROM audit_logs WHERE cpo_id = ? AND action = 'COW_DRIVER_OTHER_DEVICES_LOGGED_OUT' AND entity_id = ?`, f.cpo.ID, f.driverID)
}

func (f *oneDeviceFixture) live() int64 {
	return f.count(`SELECT count(*) FROM cow_driver_auth_sessions WHERE driver_id = ? AND revoked_at IS NULL`, f.driverID)
}

func pointer(value bool) *bool { return &value }

func TestDriverNewDeviceAsksThenLogsOutOlderOnesPostgres(t *testing.T) {
	f := newOneDeviceFixture(t)
	ctx := context.Background()

	// Nobody is logged in: asking is not needed, whatever the app sends.
	first, err := f.verify(f.request(pointer(false)))
	if err != nil {
		t.Fatalf("first login: %v", err)
	}
	second := f.extraSession(f.cpo, f.driverID)
	seen := time.Now().UTC().Add(time.Minute).Truncate(time.Microsecond)
	if err := f.database.Exec(`UPDATE cow_driver_auth_sessions SET last_seen_at = ? WHERE id = (SELECT id FROM cow_driver_auth_sessions WHERE driver_id = ? ORDER BY created_at LIMIT 1)`, seen, f.driverID).Error; err != nil {
		t.Fatal(err)
	}
	if f.switches() != 0 {
		t.Fatal("a first login recorded a device switch")
	}

	// A wrong code says nothing about other devices.
	request := f.request(pointer(false))
	wrong := request
	wrong.Code = "000000"
	if request.Code == wrong.Code {
		wrong.Code = "111111"
	}
	for _, answer := range []*bool{pointer(false), pointer(true), nil} {
		wrong.LogOutOtherDevices = answer
		_, err = f.verify(wrong)
		wantCode(t, err, "invalid_challenge")
	}
	if f.access(first) != nil || f.access(second) != nil {
		t.Fatal("a wrong code logged a device out")
	}

	// Asking changes nothing and leaves the code usable, more than once.
	for range 2 {
		_, err = f.verify(request)
		wantCode(t, err, "other_device_active")
		var other *OtherDeviceActiveError
		if !errors.As(err, &other) || !other.LastActiveAt.Equal(seen) {
			t.Fatalf("question = %#v, want last active %s", other, seen)
		}
	}
	if f.access(first) != nil || f.access(second) != nil || f.live() != 2 || f.switches() != 0 {
		t.Fatal("asking changed the devices that are logged in")
	}

	// Continue: the same code logs in here and logs every older device out.
	request.LogOutOtherDevices = pointer(true)
	third, err := f.verify(request)
	if err != nil {
		t.Fatalf("continue here: %v", err)
	}
	if err := f.access(third); err != nil {
		t.Fatalf("new device: %v", err)
	}
	for _, old := range []TokenResponse{first, second} {
		wantCode(t, f.access(old), "logged_in_elsewhere")
		_, err = f.service.Refresh(ctx, f.cpo.AppID, RefreshRequest{RefreshToken: old.RefreshToken}, f.meta())
		wantCode(t, err, "logged_in_elsewhere")
	}
	if f.live() != 1 || f.switches() != 1 {
		t.Fatalf("live sessions = %d, switches = %d", f.live(), f.switches())
	}
	_, err = f.verify(request)
	wantCode(t, err, "invalid_challenge")
	if _, err := f.service.Refresh(ctx, f.cpo.AppID, RefreshRequest{RefreshToken: third.RefreshToken}, f.meta()); err != nil {
		t.Fatalf("old devices disturbed the new one: %v", err)
	}

	// An app that does not know the question logs the older device out.
	fourth, err := f.verify(f.request(nil))
	if err != nil {
		t.Fatalf("login without an answer: %v", err)
	}
	wantCode(t, f.access(third), "logged_in_elsewhere")
	if f.live() != 1 || f.switches() != 2 {
		t.Fatalf("live sessions = %d, switches = %d", f.live(), f.switches())
	}

	// After a logout, and after a session ran out, there is nothing to ask.
	principal, err := f.service.ValidateAccess(ctx, fourth.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.service.Logout(ctx, principal); err != nil {
		t.Fatal(err)
	}
	wantCode(t, f.access(fourth), "unauthorized")
	fifth, err := f.verify(f.request(pointer(false)))
	if err != nil {
		t.Fatalf("login after logout: %v", err)
	}
	if err := f.database.Exec(`UPDATE cow_driver_auth_sessions SET created_at = now() - interval '2 days', expires_at = now() - interval '1 day' WHERE driver_id = ? AND revoked_at IS NULL`, f.driverID).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := f.verify(f.request(pointer(false))); err != nil {
		t.Fatalf("login after the old session ran out: %v", err)
	}
	wantCode(t, f.access(fifth), "unauthorized")
	if f.switches() != 2 {
		t.Fatal("a login without another device recorded a switch")
	}
}

func TestDriverDeviceSwitchStaysInsideOneAccountPostgres(t *testing.T) {
	f := newOneDeviceFixture(t)
	mine := f.login(f.cpo.AppID, f.email, f.password)
	// Another Driver of the same CPO, and the same email at another CPO.
	colleague := "driver-device-" + uuid.NewString() + "@example.com"
	f.provision(f.cpo.AppID, colleague, f.password)
	otherCPO := f.createCPO(true)
	f.provision(otherCPO.AppID, f.email, f.password)
	kept := []TokenResponse{f.login(f.cpo.AppID, colleague, f.password), f.login(otherCPO.AppID, f.email, f.password)}
	if err := f.access(mine); err != nil {
		t.Fatalf("other accounts logged this Driver out: %v", err)
	}
	f.login(f.cpo.AppID, f.email, f.password)
	wantCode(t, f.access(mine), "logged_in_elsewhere")
	for _, tokens := range kept {
		if err := f.access(tokens); err != nil {
			t.Fatalf("another account was logged out: %v", err)
		}
	}
}

func TestDriverDevicesLoggingInTogetherLeaveOnePostgres(t *testing.T) {
	f := newOneDeviceFixture(t)
	// One known code, so that every device can finish its own login at once.
	f.service.newCode = func() (string, error) { return "246802", nil }
	for _, answer := range []*bool{pointer(true), nil} {
		start := make(chan struct{})
		var group sync.WaitGroup
		for range 8 {
			group.Add(1)
			go func() {
				defer group.Done()
				<-start
				challenge, err := f.service.Login(context.Background(), f.cpo.AppID, LoginRequest{Email: f.email, Password: f.password}, f.meta())
				if err != nil {
					t.Errorf("login: %v", err)
					return
				}
				// A newer login replaces an open code, so a refused code is fine.
				_, err = f.verify(VerifyLoginRequest{ChallengeID: challenge.ChallengeID, Code: "246802", LogOutOtherDevices: answer})
				if apiErr, ok := asAPIError(err); err != nil && (!ok || apiErr.Code != "invalid_challenge") {
					t.Errorf("verify: %v", err)
				}
			}()
		}
		close(start)
		group.Wait()
		if f.live() != 1 {
			t.Fatalf("live sessions = %d, want 1", f.live())
		}
	}

	// The same code sent several times at once logs in once.
	request := f.request(pointer(true))
	results := make(chan error, 6)
	for range 6 {
		go func() { _, err := f.verify(request); results <- err }()
	}
	won := 0
	for range 6 {
		if err := <-results; err == nil {
			won++
		} else {
			wantCode(t, err, "invalid_challenge")
		}
	}
	if won != 1 || f.live() != 1 {
		t.Fatalf("logins = %d, live sessions = %d", won, f.live())
	}
}

func TestDriverOneDeviceAnswersOverHTTPPostgres(t *testing.T) {
	gin.SetMode(gin.TestMode)
	f := newOneDeviceFixture(t)
	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/driver"), f.service)
	call := func(method, path, token string, body any) (int, string) {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(method, "/api/v1/driver"+path, strings.NewReader(string(raw)))
		request.Header.Set(CPOAppIDHeader, f.cpo.AppID)
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		router.ServeHTTP(recorder, request)
		return recorder.Code, recorder.Body.String()
	}
	old := f.login(f.cpo.AppID, f.email, f.password)
	request := f.request(nil)
	body := map[string]any{"challenge_id": request.ChallengeID, "code": request.Code, "log_out_other_devices": false}

	status, answer := call(http.MethodPost, "/auth/login/verify", "", body)
	var question struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		OtherDevice struct {
			LastActiveAt time.Time `json:"last_active_at"`
		} `json:"other_device"`
	}
	if err := json.Unmarshal([]byte(answer), &question); err != nil {
		t.Fatal(err)
	}
	if status != http.StatusConflict || question.Error.Code != "other_device_active" || question.Error.Message == "" ||
		time.Since(question.OtherDevice.LastActiveAt) > time.Minute || strings.Contains(answer, "access_token") {
		t.Fatalf("question = %d %s", status, answer)
	}
	if status, answer = call(http.MethodGet, "/me", old.AccessToken, nil); status != http.StatusOK {
		t.Fatalf("older device after the question = %d %s", status, answer)
	}

	body["log_out_other_devices"] = "yes"
	if status, answer = call(http.MethodPost, "/auth/login/verify", "", body); status != http.StatusBadRequest {
		t.Fatalf("answer that is not true or false = %d %s", status, answer)
	}
	body["log_out_other_devices"] = true
	if status, answer = call(http.MethodPost, "/auth/login/verify", "", body); status != http.StatusOK || !strings.Contains(answer, "access_token") {
		t.Fatalf("continue here = %d %s", status, answer)
	}
	for _, path := range []string{"/me", "/auth/sessions"} {
		if status, answer = call(http.MethodGet, path, old.AccessToken, nil); status != http.StatusUnauthorized || !strings.Contains(answer, `"logged_in_elsewhere"`) || strings.Contains(answer, "other_device\"") {
			t.Fatalf("GET %s on the older device = %d %s", path, status, answer)
		}
	}
	if status, answer = call(http.MethodPost, "/auth/refresh", "", map[string]any{"refresh_token": old.RefreshToken}); status != http.StatusUnauthorized || !strings.Contains(answer, `"logged_in_elsewhere"`) {
		t.Fatalf("refresh on the older device = %d %s", status, answer)
	}
	if status, answer = call(http.MethodPost, "/auth/logout", old.AccessToken, nil); status != http.StatusUnauthorized || !strings.Contains(answer, `"logged_in_elsewhere"`) {
		t.Fatalf("logout on the older device = %d %s", status, answer)
	}
}
