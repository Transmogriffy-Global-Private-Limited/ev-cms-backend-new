package cowfleet

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowpricing"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// Where the CPO lets chargers go offline, the Driver's answer decides about a
// van the backend cannot see, for as long as the CPO set and only in the shift
// and assignment it was given in.
func TestDriverChargerCheckPostgres(t *testing.T) {
	f := newFixture(t)
	w := f.roamingWorld("CHK-" + strings.ToUpper(uuid.NewString()[:4]))
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := f.database.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	reading := func(working *bool) DriverTelemetryRequest {
		request := DriverTelemetryRequest{TelemetryRequest: position(22.58, 88.41), ChargerWorking: working}
		request.BatteryPercent = ptr(80.0)
		return request
	}
	send := func(working *bool) *DriverChargerCheck {
		t.Helper()
		f.advance(time.Second)
		return must(f.service.RecordDriverUnitTelemetry(ctx, w.driver, reading(working)))(t).ChargerCheck
	}
	want := func(stage, reason string) {
		t.Helper()
		settings, err := cowpricing.LoadRoamingSettings(f.database, w.tn.cpo.ID, w.zone.ID)
		if err != nil {
			t.Fatal(err)
		}
		vans, err := RoamingVans(f.database, RoamingEligibilityInput{CPOID: w.tn.cpo.ID, ZoneID: w.zone.ID, CarConnectorTypes: []string{"CCS2"}, Settings: settings, Now: f.now()})
		if err != nil || len(vans) != 1 || vans[0].Reason != reason || vans[0].Eligible != (reason == "") {
			t.Fatalf("%s: %+v %v, want reason %q", stage, vans, err, reason)
		}
		check := must(f.service.GetDriverUnit(ctx, w.driver))(t).ChargerCheck
		if settings.ChargersCanGoOffline != (check != nil) || (check != nil && check.Needed != (reason != "")) {
			t.Fatalf("%s: Driver sees %+v, want reason %q", stage, check, reason)
		}
	}
	yes, no := ptr(true), ptr(false)

	// Chargers stay connected (the default): the answer changes nothing.
	f.link(w.tn, w.charger, "OFFLINE", f.now().Add(-time.Hour))
	if check := send(yes); check != nil {
		t.Fatalf("asked although chargers stay connected: %+v", check)
	}
	want("switch off", RoamingReasonChargerOffline)

	exec(`DELETE FROM cow_unit_telemetry WHERE unit_id = ?`, w.unit.ID)
	exec(`INSERT INTO cow_roaming_settings (id, cpo_id, chargers_can_go_offline, charger_check_minutes, version, created_by_user_id, updated_by_user_id, created_at, updated_at)
        VALUES (?, ?, true, 5, 1, ?, ?, now(), now())`, uuid.New(), w.tn.cpo.ID, w.tn.owner.UserID, w.tn.owner.UserID)
	if check := send(nil); check == nil || !check.Needed || check.ChargerOnline || check.Working != nil || check.EveryMinutes != 5 {
		t.Fatalf("unanswered check = %+v", check)
	}
	want("offline, no answer", RoamingReasonChargerCheckNeeded)

	// The answer needs the position and the battery in the same reading.
	for name, change := range map[string]func(*DriverTelemetryRequest){
		"no battery":  func(r *DriverTelemetryRequest) { r.BatteryPercent = nil },
		"no position": func(r *DriverTelemetryRequest) { r.Latitude, r.Longitude, r.AccuracyMeters = nil, nil, nil },
	} {
		request := reading(yes)
		change(&request)
		if _, err := f.service.RecordDriverUnitTelemetry(ctx, w.driver, request); err == nil {
			t.Fatalf("%s: accepted", name)
		} else {
			wantCode(t, err, "charger_answer_needs_reading")
		}
	}

	check := send(yes)
	if check == nil || check.Needed || check.Working == nil || !*check.Working || check.ValidUntil == nil || !check.ValidUntil.Equal(check.AnsweredAt.Add(5*time.Minute)) {
		t.Fatalf("answered check = %+v", check)
	}
	want("works", "")
	f.advance(3 * time.Minute)
	send(nil)
	want("a plain reading keeps the answer", "")
	f.advance(2 * time.Minute)
	send(nil)
	want("answer ran out", RoamingReasonChargerCheckNeeded)
	send(yes)
	want("answered again", "")
	if check := send(no); check == nil || !check.Needed || check.ValidUntil != nil {
		t.Fatalf("not working check = %+v", check)
	}
	want("does not work", RoamingReasonChargerNotWorking)

	// "Does not work" also counts for a connected charger and does not run out.
	f.link(w.tn, w.charger, "ONLINE", f.now())
	f.advance(6 * time.Minute)
	send(nil)
	want("connected but not working", RoamingReasonChargerNotWorking)
	send(yes)
	want("works again", "")
	f.advance(6 * time.Minute)
	send(nil)
	want("a connected charger needs no new answer", "")

	// An answer from before this assignment does not count.
	f.link(w.tn, w.charger, "OFFLINE", f.now().Add(-time.Hour))
	exec(`DELETE FROM charger_connection_history WHERE charger_id = ? AND connection_state = 'ONLINE'`, w.charger)
	send(yes)
	want("works, offline", "")
	exec(`UPDATE cow_unit_driver_assignments SET assigned_at = ? WHERE unit_id = ? AND ended_at IS NULL`, f.now().Add(time.Second), w.unit.ID)
	want("new assignment", RoamingReasonChargerCheckNeeded)
	send(yes)
	want("answered in the new assignment", "")
	exec(`UPDATE cow_driver_duty_sessions SET started_at = ? WHERE id = ?`, f.now().Add(time.Second), w.shift)
	want("new shift", RoamingReasonChargerCheckNeeded)

	// A FIXED van is never asked.
	exec(`UPDATE cow_units SET operating_mode = 'FIXED' WHERE id = ?`, w.unit.ID)
	if check := must(f.service.GetDriverUnit(ctx, w.driver))(t).ChargerCheck; check != nil {
		t.Fatalf("FIXED van asked: %+v", check)
	}
}

// Only a Driver answers for the charger: the staff body has no such field.
func TestChargerWorkingIsDriverOnly(t *testing.T) {
	body := `{"latitude":22.5,"longitude":88.3,"battery_percent":50,"charger_working":true}`
	decode := func(target any) bool {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		return DecodeJSON(c, target)
	}
	var driver DriverTelemetryRequest
	if !decode(&driver) || driver.ChargerWorking == nil || !*driver.ChargerWorking || driver.BatteryPercent == nil {
		t.Fatalf("Driver body = %+v", driver)
	}
	if decode(&TelemetryRequest{}) {
		t.Fatal("staff body accepted charger_working")
	}
}
