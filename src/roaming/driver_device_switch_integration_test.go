package roaming

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverduty"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// A Driver whose phone dies in the middle of a job logs in on another phone:
// the shift, the van and the job carry on there, and the old phone's open live
// stream ends.
func TestDriverChangesPhoneDuringAJobPostgres(t *testing.T) {
	gin.SetMode(gin.TestMode)
	f := newFixture(t)
	van := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)
	service, _ := f.tripService()
	booking := acceptedBooking(t, service, f, f.customer("3000"), van)

	const password = "DriverPassword!123"
	hash, err := security.HashPassword(password)
	f.must(err)
	f.exec(`UPDATE cow_driver_accounts SET password_hash = ? WHERE id = ?`, hash, van.driverID)
	box, err := security.NewSecretBox("switch-test", []byte(strings.Repeat("m", 32)))
	f.must(err)
	tokens, err := security.NewTokenManager("switch-test", "switch-test"+driverauth.AudienceSuffix, 15*time.Minute, []byte(strings.Repeat("s", 32)), []byte(strings.Repeat("e", 32)))
	f.must(err)
	logins, err := driverauth.NewService(f.database, config.Auth{OTPExpiry: time.Minute, OTPHMACKey: []byte(strings.Repeat("o", 32)), SessionTTL: time.Hour,
		RateLimitWindow: time.Minute, RateLimitMax: 1000, LoginMaxAttempts: 5, LoginLockDuration: time.Minute}, true, cmsmail.NewOutbox(box), tokens)
	f.must(err)
	email := "drv-" + van.driverID.String() + "@example.com"
	login := func() driverauth.TokenResponse {
		t.Helper()
		challenge, err := logins.Login(bg, f.cpo.AppID, driverauth.LoginRequest{Email: email, Password: password}, driverauth.RequestMetadata{})
		f.must(err)
		var sealed []byte
		f.must(f.database.Raw(`SELECT payload_ciphertext FROM mail_outbox WHERE to_email = ? AND template = 'DRIVER_LOGIN_OTP' ORDER BY created_at DESC LIMIT 1`, email).Row().Scan(&sealed))
		plain, err := box.Open(sealed, []byte("ev-cms-mail:DRIVER_LOGIN_OTP:"+email))
		f.must(err)
		var mail cmsmail.MessagePayload
		f.must(json.Unmarshal(plain, &mail))
		yes := true
		session, err := logins.VerifyLogin(bg, f.cpo.AppID, driverauth.VerifyLoginRequest{ChallengeID: challenge.ChallengeID, Code: mail.Code, LogOutOtherDevices: &yes}, driverauth.RequestMetadata{})
		f.must(err)
		return session
	}
	state := func() string {
		t.Helper()
		var row string
		f.must(f.database.Raw(`SELECT jsonb_build_object(
            'shift', (SELECT jsonb_agg(to_jsonb(d)) FROM cow_driver_duty_sessions d WHERE d.driver_id = @driver),
            'work', (SELECT jsonb_agg(to_jsonb(w)) FROM cow_driver_workforce w WHERE w.driver_id = @driver),
            'van', (SELECT to_jsonb(u) FROM cow_units u WHERE u.id = @unit),
            'booking', (SELECT to_jsonb(b) FROM cow_roaming_bookings b WHERE b.id = @booking),
            'booking_vans', (SELECT jsonb_agg(to_jsonb(v)) FROM cow_roaming_booking_vans v WHERE v.booking_id = @booking))::text`,
			map[string]any{"driver": van.driverID, "unit": van.unitID, "booking": booking.ID}).Row().Scan(&row))
		return row
	}

	oldPhone := login()
	router := gin.New()
	driverduty.RegisterDriverStream(router.Group("/api/v1/driver"), logins,
		operationalrealtime.New(f.database, config.Platform{EventRetention: time.Hour, RealtimePoll: 20 * time.Millisecond, RealtimeHeartbeat: 100 * time.Millisecond}),
		func(context.Context, uuid.UUID, uuid.UUID) (map[notify.Topic]bool, error) { return nil, nil })
	server := httptest.NewServer(router)
	defer server.Close()
	ctx, cancel := context.WithTimeout(bg, 10*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/v1/driver/realtime/stream", nil)
	f.must(err)
	request.Header.Set("Authorization", "Bearer "+oldPhone.AccessToken)
	request.Header.Set(driverauth.CPOAppIDHeader, f.cpo.AppID)
	stream, err := http.DefaultClient.Do(request)
	f.must(err)
	defer stream.Body.Close()
	if stream.StatusCode != http.StatusOK {
		t.Fatalf("stream = %d", stream.StatusCode)
	}

	before := state()
	newPhone := login()
	if after := state(); after != before {
		t.Fatalf("changing phones changed the shift, van or job:\n%s\n%s", before, after)
	}
	lines := bufio.NewScanner(stream.Body)
	for lines.Scan() {
	}
	if ctx.Err() != nil {
		t.Fatal("the old phone's live stream stayed open")
	}
	if _, err := logins.ValidateAccess(bg, oldPhone.AccessToken); err == nil || err.Error() != "logged_in_elsewhere" {
		t.Fatalf("old phone = %v", err)
	}
	driver, err := logins.ValidateAccess(bg, newPhone.AccessToken)
	f.must(err)
	current, err := service.GetDriverCurrent(bg, driver)
	if err != nil || current.Job == nil || current.Job.BookingID != booking.ID {
		t.Fatalf("job on the new phone = %+v %v", current.Job, err)
	}
	if current, err = service.SetOff(bg, driver, booking.ID, TripRequest{}); err != nil || current.Job.Status != StatusEnRoute {
		t.Fatalf("set off on the new phone = %+v %v", current.Job, err)
	}
}
