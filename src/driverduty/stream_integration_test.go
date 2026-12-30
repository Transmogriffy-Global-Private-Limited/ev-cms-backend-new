package driverduty

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type sseFrame struct {
	ID    int64
	Event string
	Data  map[string]any
}

// openStream connects and returns frames as they arrive, the response status,
// and a stop function.
func openStream(t *testing.T, url, token, appID, lastEventID string) (<-chan sseFrame, int, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set(driverauth.CPOAppIDHeader, appID)
	if lastEventID != "" {
		request.Header.Set("Last-Event-ID", lastEventID)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	frames := make(chan sseFrame, 64)
	go func() {
		defer close(frames)
		defer response.Body.Close()
		reader := bufio.NewReader(response.Body)
		var frame sseFrame
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\n")
			switch {
			case line == "":
				if frame.Event != "" {
					frames <- frame
				}
				frame = sseFrame{}
			case strings.HasPrefix(line, "id: "):
				frame.ID, _ = strconv.ParseInt(strings.TrimPrefix(line, "id: "), 10, 64)
			case strings.HasPrefix(line, "event: "):
				frame.Event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &frame.Data)
			}
		}
	}()
	return frames, response.StatusCode, cancel
}

func next(t *testing.T, frames <-chan sseFrame) sseFrame {
	t.Helper()
	select {
	case frame, ok := <-frames:
		if !ok {
			t.Fatal("stream closed")
		}
		return frame
	case <-time.After(5 * time.Second):
		t.Fatal("no frame within 5 seconds")
	}
	return sseFrame{}
}

func quiet(t *testing.T, frames <-chan sseFrame, wait time.Duration) {
	t.Helper()
	select {
	case frame, ok := <-frames:
		if ok {
			t.Fatalf("unexpected frame %+v", frame)
		}
	case <-time.After(wait):
	}
}

func TestDriverLiveStreamPostgres(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	gin.SetMode(gin.TestMode)
	tenant := f.tenant()
	driver := f.driver(tenant)
	other := f.driver(tenant)
	f.activate(tenant, driver)
	f.activate(tenant, other)
	box, err := security.NewSecretBox("drvstream-test", []byte(strings.Repeat("m", 32)))
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := security.NewTokenManager("drvstream-test", "drvstream-test"+driverauth.AudienceSuffix, 15*time.Minute, []byte(strings.Repeat("s", 32)), []byte(strings.Repeat("e", 32)))
	if err != nil {
		t.Fatal(err)
	}
	authService, err := driverauth.NewService(f.database, config.Auth{OTPHMACKey: []byte(strings.Repeat("o", 32)), SessionTTL: time.Hour, RateLimitWindow: time.Minute, RateLimitMax: 100}, true, cmsmail.NewOutbox(box), tokens)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	sessionID := uuid.New()
	if err := f.database.Exec(`INSERT INTO cow_driver_auth_sessions (id, cpo_id, driver_id, token_version, created_at, last_seen_at, expires_at)
        VALUES (?, ?, ?, 1, ?, ?, ?)`, sessionID, tenant.cpo.ID, driver.DriverID, now, now, now.Add(time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	cpoID := tenant.cpo.ID
	token, _, err := tokens.Issue(now, driver.DriverID, sessionID, constants.AuthScopeDriver, &cpoID, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	feed := operationalrealtime.New(f.database, config.Platform{EventRetention: time.Hour, RealtimePoll: 20 * time.Millisecond, RealtimeHeartbeat: 300 * time.Millisecond})
	router := gin.New()
	RegisterDriverStream(router.Group("/api/v1/driver"), authService, feed, func(ctx context.Context, cpoID, driverID uuid.UUID) (map[notify.Topic]bool, error) {
		return notify.Muted(ctx, f.database, notify.AudienceDriver, cpoID, driverID)
	})
	server := httptest.NewServer(router)
	defer server.Close()
	url := server.URL + "/api/v1/driver/realtime/stream"

	// An older message is not replayed to a new connection without a cursor.
	must(f.service.StartOwnDuty(ctx, driver))(t)
	must(f.service.EndDriverDuty(ctx, tenant.owner, driver.DriverID, StaffActionRequest{ExpectedVersion: version(2), Reason: "Vehicle needed"}))(t)
	old := f.driverEvents(driver.DriverID)
	oldEnd := old[len(old)-1]

	frames, status, stop := openStream(t, url, token, tenant.cpo.AppID, "")
	defer stop()
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	quiet(t, frames, 150*time.Millisecond)

	// Office-only records about the Driver and another Driver's messages stay out.
	must(f.service.StartOwnDuty(ctx, driver))(t)
	must(f.service.SetDriverModeSwitch(ctx, tenant.owner, other.DriverID, ModeSwitchRequest{ExpectedVersion: version(1), Allowed: new(bool), Reason: "Office decides"}))(t)
	// The Driver's own message, then its push copy with the same id.
	detail := must(f.service.SetDriverModeSwitch(ctx, tenant.owner, driver.DriverID, ModeSwitchRequest{ExpectedVersion: version(4), Allowed: new(bool), Reason: "Office decides"}))(t)
	frame := next(t, frames)
	if frame.Event != "driver.mode_switch_changed" || frame.Data["type"] != "driver.mode_switch_changed" || frame.Data["data"].(map[string]any)["mode_switch_allowed"] != false {
		t.Fatalf("frame = %+v", frame)
	}
	must(f.service.SuspendDriver(ctx, tenant.owner, driver.DriverID, StaffActionRequest{ExpectedVersion: version(detail.Version), Reason: "Late documents"}))(t)
	suspended := next(t, frames)
	push := next(t, frames)
	if suspended.Event != "driver.account_suspended" || push.Event != "push" || push.ID != suspended.ID ||
		push.Data["title"] != "Account suspended" || push.Data["type"] != "driver.account_suspended" || push.Data["event_id"] != float64(suspended.ID) {
		t.Fatalf("suspended = %+v push = %+v", suspended, push)
	}
	// A suspended Driver keeps the stream (strict session is still valid).
	quiet(t, frames, 700*time.Millisecond)
	stop()

	// Resume replays from the cursor, push copies included.
	resumed, _, stopResumed := openStream(t, url, token, tenant.cpo.AppID, strconv.FormatInt(oldEnd.ID-1, 10))
	defer stopResumed()
	if frame := next(t, resumed); frame.Event != "driver.duty_ended" || frame.ID != oldEnd.ID {
		t.Fatalf("replay = %+v", frame)
	}
	if frame := next(t, resumed); frame.Event != "push" || frame.ID != oldEnd.ID || frame.Data["body"] != "The office ended your shift. Open the app for details." {
		t.Fatalf("replay push = %+v", frame)
	}
	if frame := next(t, resumed); frame.Event != "driver.mode_switch_changed" {
		t.Fatalf("replay 2 = %+v", frame)
	}
	if frame := next(t, resumed); frame.Event != "driver.account_suspended" {
		t.Fatalf("replay 3 = %+v", frame)
	}
	// A revoked session closes the stream at the next heartbeat.
	if err := f.database.Exec(`UPDATE cow_driver_auth_sessions SET revoked_at = ?, revoke_reason = 'LOGOUT' WHERE id = ?`, time.Now().UTC(), sessionID).Error; err != nil {
		t.Fatal(err)
	}
	select {
	case frame, ok := <-resumed:
		if ok {
			if frame.Event != "push" {
				t.Fatalf("after revoke = %+v", frame)
			}
			if _, ok := <-resumed; ok {
				t.Fatal("stream still open after revoke")
			}
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stream not closed after revoke")
	}

	// Bad cursor and wrong app ID are refused before streaming.
	bad := httptest.NewRequest(http.MethodGet, "/api/v1/driver/realtime/stream?after_id=x", nil)
	bad.Header.Set("Authorization", "Bearer "+token)
	bad.Header.Set(driverauth.CPOAppIDHeader, tenant.cpo.AppID)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, bad)
	if recorder.Code != http.StatusUnauthorized {
		// The session above is revoked; a fresh one checks the cursor.
		t.Fatalf("revoked session = %d", recorder.Code)
	}
	fresh := uuid.New()
	if err := f.database.Exec(`INSERT INTO cow_driver_auth_sessions (id, cpo_id, driver_id, token_version, created_at, last_seen_at, expires_at)
        VALUES (?, ?, ?, 1, ?, ?, ?)`, fresh, tenant.cpo.ID, driver.DriverID, now, now, now.Add(time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	freshToken, _, err := tokens.Issue(now, driver.DriverID, fresh, constants.AuthScopeDriver, &cpoID, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	bad.Header.Set("Authorization", "Bearer "+freshToken)
	recorder = httptest.NewRecorder()
	router.ServeHTTP(recorder, bad)
	if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), "invalid_event_query") {
		t.Fatalf("bad cursor = %d %s", recorder.Code, recorder.Body.String())
	}
	wrongApp := httptest.NewRequest(http.MethodGet, "/api/v1/driver/realtime/stream", nil)
	wrongApp.Header.Set("Authorization", "Bearer "+freshToken)
	wrongApp.Header.Set(driverauth.CPOAppIDHeader, "other-app")
	recorder = httptest.NewRecorder()
	router.ServeHTTP(recorder, wrongApp)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("wrong app = %d", recorder.Code)
	}
}
