package cpoanalytics

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
)

// alerts are the default limits with one change.
func alerts(change func(*models.CPOAlertSettings)) AlertSettings {
	row := defaultAlertSettings()
	if change != nil {
		change(&row)
	}
	return alertView(row)
}

func (f *fixture) saveAlerts(change func(*models.CPOAlertSettings)) {
	f.t.Helper()
	if _, err := f.service.SaveAlertSettings(bg, f.owner, alerts(change)); err != nil {
		f.t.Fatalf("save alerts: %v", err)
	}
}

func (f *fixture) alertEntry(kind string) *Attention {
	f.t.Helper()
	got, err := f.service.Overview(bg, f.owner, Query{})
	if err != nil {
		f.t.Fatal(err)
	}
	return attention(got.NeedsAttention, kind)
}

// switched saves connections that each took over from one still open.
func (f *fixture) switched(charger testCharger, first int, at ...time.Time) {
	f.t.Helper()
	for index, moment := range at {
		f.exec(`INSERT INTO charger_connection_history (cpo_id, charger_id, connection_state, connection_generation, connection_sequence, replaced_open_connection, observed_at, recorded_at) VALUES (?, ?, 'ONLINE', ?, ?, true, ?, ?)`,
			f.cpo, charger.id, first+index, first+index, moment, moment)
	}
}

func TestAlertSettingsWithPostgreSQL(t *testing.T) {
	database := openDatabase(t)
	f, other := newFixture(t, database), newFixture(t, database)

	view, err := f.service.AlertSettings(bg, f.owner)
	if err != nil || view.UpdatedAt != nil || !reflect.DeepEqual(view.Settings, alerts(nil)) || !reflect.DeepEqual(view.Defaults, alerts(nil)) {
		t.Fatalf("before any change = %+v, %v", view, err)
	}
	change := func(row *models.CPOAlertSettings) {
		row.ChargerSwitchingCount, row.ChargerOfflineEnabled, row.DisputeWaitingAfterHours = 5, false, 48
	}
	f.saveAlerts(change)
	f.saveAlerts(change) // nothing new: not logged again
	view, err = f.service.AlertSettings(bg, f.owner)
	if err != nil || view.UpdatedAt == nil || !reflect.DeepEqual(view.Settings, alerts(change)) || !reflect.DeepEqual(view.Defaults, alerts(nil)) {
		t.Fatalf("after a change = %+v, %v", view, err)
	}
	var audits []models.AuditLog
	f.must(database.Where("cpo_id = ? AND action = 'CPO_ALERT_SETTINGS_UPDATED'", f.cpo).Find(&audits).Error)
	if len(audits) != 1 || fmt.Sprint(audits[0].Details["changed_fields"]) != "map[charger_offline_enabled:false charger_switching_count:5 dispute_waiting_after_hours:48]" ||
		fmt.Sprint(audits[0].Details["previous_fields"]) != "map[charger_offline_enabled:true charger_switching_count:3 dispute_waiting_after_hours:24]" {
		t.Fatalf("activity log = %+v", audits)
	}
	if view, err = other.service.AlertSettings(bg, other.owner); err != nil || view.UpdatedAt != nil || !reflect.DeepEqual(view.Settings, alerts(nil)) {
		t.Fatalf("another CPO sees %+v, %v", view, err)
	}

	// Both ends of every range are taken, one past them is not.
	for name, limit := range map[string]struct {
		field    func(*models.CPOAlertSettings) *int
		min, max int
	}{
		"charger_switching.count":          {func(r *models.CPOAlertSettings) *int { return &r.ChargerSwitchingCount }, 2, 20},
		"charger_switching.within_minutes": {func(r *models.CPOAlertSettings) *int { return &r.ChargerSwitchingWithinMinutes }, 5, 60},
		"charger_offline.after_minutes":    {func(r *models.CPOAlertSettings) *int { return &r.ChargerOfflineAfterMinutes }, 5, 240},
		"connector_fault.after_minutes":    {func(r *models.CPOAlertSettings) *int { return &r.ConnectorFaultAfterMinutes }, 5, 240},
		"failed_starts.count":              {func(r *models.CPOAlertSettings) *int { return &r.FailedStartsCount }, 2, 20},
		"failed_starts.within_hours":       {func(r *models.CPOAlertSettings) *int { return &r.FailedStartsWithinHours }, 1, 72},
		"dispute_waiting.after_hours":      {func(r *models.CPOAlertSettings) *int { return &r.DisputeWaitingAfterHours }, 1, 168},
	} {
		for value, taken := range map[int]bool{limit.min: true, limit.max: true, limit.min - 1: false, limit.max + 1: false} {
			_, err := other.service.SaveAlertSettings(bg, other.owner, alerts(func(row *models.CPOAlertSettings) { *limit.field(row) = value }))
			var refused *auth.APIError
			if taken && err != nil || !taken && (!errors.As(err, &refused) || refused.Code != "invalid_alert_settings" || !strings.HasPrefix(refused.Message, name+" ")) {
				t.Errorf("%s = %d: %v", name, value, err)
			}
			row := defaultAlertSettings()
			row.CPOID = f.cpo
			*limit.field(&row) = value
			if err := database.Save(&row).Error; (err == nil) != taken {
				t.Errorf("database %s = %d: %v", name, value, err)
			}
		}
	}

	// Reading and changing are two permissions.
	reader := f.staff(constants.CPORoleOwner)
	f.deny(reader, cpopermissions.SettingsManage)
	if _, err := f.service.AlertSettings(bg, reader); err != nil {
		t.Errorf("reader: %v", err)
	}
	if _, err := f.service.SaveAlertSettings(bg, reader, alerts(nil)); err == nil {
		t.Error("staff without settings.manage changed the alerts")
	}
	f.deny(reader, cpopermissions.SettingsRead)
	if _, err := f.service.AlertSettings(bg, reader); err == nil {
		t.Error("staff without settings.read saw the alerts")
	}
}

func TestSwitchingAlertWithPostgreSQL(t *testing.T) {
	const kind = "CHARGER_SWITCHING"
	database := openDatabase(t)
	f, other := newFixture(t, database), newFixture(t, database)
	ago := func(minutes int) time.Time { return testNow.Add(-time.Duration(minutes) * time.Minute) }
	hub := f.hub("Hub")
	flaky, slow, over := f.charger("Flaky", hub, "FIXED"), f.charger("Slow", hub, "FIXED"), f.charger("Over", hub, "FIXED")
	plain := f.charger("Plain", hub, "FIXED")
	for _, charger := range []testCharger{flaky, slow, over, plain} {
		f.runtime(charger, "ONLINE", "Available", ago(1))
	}
	f.switched(flaky, 1, ago(50), ago(45), ago(40)) // exactly 3 in 10 minutes
	f.switched(slow, 1, ago(50), ago(39), ago(28))  // 3, but never within 10 minutes
	f.switched(over, 1, ago(70), ago(66), ago(61))  // the last one is over an hour old
	for index := 0; index < 6; index++ {            // ordinary reconnects never count
		f.link(plain, index+1, []string{"ONLINE", "OFFLINE"}[index%2], ago(20-index))
	}

	entry := f.alertEntry(kind)
	if entry == nil || entry.Count != 1 || *entry.Items[0].ID != flaky.id || !entry.Since.Equal(ago(50)) || *entry.Items[0].Detail != "3 reconnects in the last hour" ||
		!strings.Contains(entry.NextStep, "3 or more times within 10 minutes") || !strings.Contains(entry.NextStep, "not blocked") {
		t.Fatalf("default limits: %+v", entry)
	}
	if entry := other.alertEntry(kind); entry != nil {
		t.Fatalf("another CPO sees %+v", entry)
	}

	f.saveAlerts(func(row *models.CPOAlertSettings) { row.ChargerSwitchingWithinMinutes = 22 })
	if entry := f.alertEntry(kind); entry == nil || entry.Count != 2 {
		t.Fatalf("22 minutes: %+v", entry)
	}
	f.saveAlerts(func(row *models.CPOAlertSettings) { row.ChargerSwitchingCount = 4 })
	if entry := f.alertEntry(kind); entry != nil {
		t.Fatalf("4 times: %+v", entry)
	}
	f.saveAlerts(func(row *models.CPOAlertSettings) { row.ChargerSwitchingCount = 2 })
	if entry := f.alertEntry(kind); entry == nil || entry.Count != 1 {
		t.Fatalf("2 times: %+v", entry)
	}
	f.saveAlerts(func(row *models.CPOAlertSettings) { row.ChargerSwitchingEnabled = false })
	if entry := f.alertEntry(kind); entry != nil {
		t.Fatalf("turned off: %+v", entry)
	}

	// The alert never changes the charger itself.
	var status string
	f.must(database.Raw(`SELECT status FROM chargers WHERE id = ?`, flaky.id).Scan(&status).Error)
	equal(t, "status", status, "ACTIVE")
}

// The four older alerts follow the CPO's limits and can be turned off.
func TestOlderAlertsFollowTheLimitsWithPostgreSQL(t *testing.T) {
	database := openDatabase(t)
	f := newFixture(t, database)
	hub := f.hub("Hub")
	ago := func(minutes int) time.Time { return testNow.Add(-time.Duration(minutes) * time.Minute) }
	away, broken, failing := f.charger("Away", hub, "FIXED"), f.charger("Broken", hub, "FIXED"), f.charger("Failing", hub, "FIXED")
	f.runtime(away, "OFFLINE", "Available", ago(20))
	f.link(away, 1, "OFFLINE", ago(20))
	f.runtime(broken, "ONLINE", "Faulted", ago(20))
	f.plug(broken, 1, "Faulted", ago(20))
	asha := f.customer("Asha", "100", ist(11, 1, 9, 0))
	for index := 0; index < 3; index++ {
		f.start(asha, failing, ago(120+index), "REJECTED", "REJECTED")
	}
	reason := "WRONG_AMOUNT"
	session := f.charge(asha, f.charger("Billed", hub, "FIXED"), ist(12, 20, 9, 0), ist(12, 20, 10, 0), ist(12, 20, 10, 0), "1", "11.80")
	f.ticket(asha, &reason, &session, ago(26*60), 0)

	for _, tc := range []struct {
		kind            string
		raise, lower    func(*models.CPOAlertSettings)
		off             func(*models.CPOAlertSettings)
		title, nextStep string
	}{
		{"CHARGER_OFFLINE", func(r *models.CPOAlertSettings) { r.ChargerOfflineAfterMinutes = 21 }, func(r *models.CPOAlertSettings) { r.ChargerOfflineAfterMinutes = 19 },
			func(r *models.CPOAlertSettings) { r.ChargerOfflineEnabled = false }, "", ""},
		{"CONNECTOR_FAULTED", func(r *models.CPOAlertSettings) { r.ConnectorFaultAfterMinutes = 21 }, func(r *models.CPOAlertSettings) { r.ConnectorFaultAfterMinutes = 19 },
			func(r *models.CPOAlertSettings) { r.ConnectorFaultEnabled = false }, "", ""},
		{"REPEATED_FAILED_STARTS", func(r *models.CPOAlertSettings) { r.FailedStartsWithinHours = 1 }, func(r *models.CPOAlertSettings) { r.FailedStartsCount, r.FailedStartsWithinHours = 2, 3 },
			func(r *models.CPOAlertSettings) { r.FailedStartsEnabled = false }, "", "2 or more starts failed in the last 3 hours"},
		{"DISPUTE_WAITING", func(r *models.CPOAlertSettings) { r.DisputeWaitingAfterHours = 48 }, func(r *models.CPOAlertSettings) { r.DisputeWaitingAfterHours = 25 },
			func(r *models.CPOAlertSettings) { r.DisputeWaitingEnabled = false }, "Disputes with no reply for 25 hours", ""},
	} {
		f.saveAlerts(nil)
		if f.alertEntry(tc.kind) == nil {
			t.Errorf("%s is missing with the defaults", tc.kind)
		}
		f.saveAlerts(tc.raise)
		if f.alertEntry(tc.kind) != nil {
			t.Errorf("%s ignores a higher limit", tc.kind)
		}
		f.saveAlerts(tc.lower)
		if entry := f.alertEntry(tc.kind); entry == nil || !strings.Contains(entry.Title, tc.title) || !strings.Contains(entry.NextStep, tc.nextStep) {
			t.Errorf("%s with a lower limit = %+v", tc.kind, entry)
		}
		f.saveAlerts(tc.off)
		if f.alertEntry(tc.kind) != nil {
			t.Errorf("%s is shown though it is off", tc.kind)
		}
	}
}

// checkAlertRoutes runs inside the analytics route test, which has the logins.
func checkAlertRoutes(t *testing.T, router http.Handler, appID, otherAppID, owner, denied string) {
	t.Helper()
	call := func(method, app, bearer, body string) (int, string) {
		request := httptest.NewRequest(method, "/api/v1/cpo/alert-settings", strings.NewReader(body))
		request.Header.Set("X-CPO-App-ID", app)
		if bearer != "" {
			request.Header.Set("Authorization", "Bearer "+bearer)
		}
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		return recorder.Code, recorder.Body.String()
	}
	const good = `{"charger_switching":{"enabled":true,"count":4,"within_minutes":15},"charger_offline":{"enabled":true,"after_minutes":30},"connector_fault":{"enabled":false,"after_minutes":15},"failed_starts":{"enabled":true,"count":3,"within_hours":24},"dispute_waiting":{"enabled":true,"after_hours":24}}`
	const defaults = `{"charger_switching":{"enabled":true,"count":3,"within_minutes":10},"charger_offline":{"enabled":true,"after_minutes":15},"connector_fault":{"enabled":true,"after_minutes":15},"failed_starts":{"enabled":true,"count":3,"within_hours":24},"dispute_waiting":{"enabled":true,"after_hours":24}}`
	for _, tc := range []struct {
		name, method, app, bearer, body string
		status                          int
		want                            string
	}{
		{"defaults", "GET", appID, owner, "", 200, `{"settings":` + defaults + `,"defaults":` + defaults + `,"updated_at":null}`},
		{"no login", "GET", appID, "", "", 401, "unauthorized"},
		{"another company's app", "GET", otherAppID, owner, "", 403, "error"},
		{"no permission to read", "GET", appID, denied, "", 403, "forbidden"},
		{"no permission to change", "PUT", appID, denied, good, 403, "forbidden"},
		{"change", "PUT", appID, owner, good, 200, `{"settings":` + good + `,"defaults":` + defaults},
		{"read back", "GET", appID, owner, "", 200, `{"settings":` + good},
		{"left out", "PUT", appID, owner, strings.Replace(good, `"enabled":false,`, "", 1), 400, "connector_fault.enabled must be true or false."},
		{"alert left out", "PUT", appID, owner, `{}`, 400, "invalid_alert_settings"},
		{"too high", "PUT", appID, owner, strings.Replace(good, `"count":4`, `"count":21`, 1), 400, "charger_switching.count must be a whole number from 2 to 20."},
		{"not whole", "PUT", appID, owner, strings.Replace(good, `"count":4`, `"count":2.5`, 1), 400, "invalid_request"},
		{"unknown field", "PUT", appID, owner, `{"lockout":true}`, 400, "invalid_request"},
		{"two objects", "PUT", appID, owner, good + good, 400, "invalid_request"},
		{"still as saved", "GET", appID, owner, "", 200, `{"settings":` + good},
	} {
		if status, body := call(tc.method, tc.app, tc.bearer, tc.body); status != tc.status || !strings.Contains(body, tc.want) {
			t.Errorf("%s: %d %s", tc.name, status, body)
		}
	}
}
