package cowfleet

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/google/uuid"
)

type historyActor struct {
	Change            string
	OperatingMode     *string
	ChangedByUserID   *uuid.UUID
	ChangedByDriverID *uuid.UUID
}

func (f *fixture) lastHistory(unitID uuid.UUID) historyActor {
	f.t.Helper()
	var row historyActor
	if err := f.database.Raw(`SELECT change, operating_mode, changed_by_user_id, changed_by_driver_id FROM cow_unit_history
        WHERE unit_id = ? ORDER BY version DESC LIMIT 1`, unitID).Scan(&row).Error; err != nil {
		f.t.Fatal(err)
	}
	return row
}

func (f *fixture) setModeSwitch(driverID uuid.UUID, allowed bool) {
	f.t.Helper()
	if err := f.database.Exec(`UPDATE cow_driver_workforce SET mode_switch_allowed = ? WHERE driver_id = ?`, allowed, driverID).Error; err != nil {
		f.t.Fatal(err)
	}
}

func wantModeSwitch(t *testing.T, stage string, view DriverUnitView, allowed, can bool, reason string) {
	t.Helper()
	got := ""
	if view.ModeSwitch == nil {
		t.Fatalf("%s: mode_switch is null", stage)
	}
	if view.ModeSwitch.BlockedReason != nil {
		got = *view.ModeSwitch.BlockedReason
	}
	if view.ModeSwitch.AllowedByOffice != allowed || view.ModeSwitch.CanSwitchNow != can || got != reason {
		t.Fatalf("%s: mode_switch = %+v (reason %q), want allowed %v can %v reason %q", stage, view.ModeSwitch, got, allowed, can, reason)
	}
}

func modeOf(view DriverUnitView) string {
	if view.Unit == nil || view.Unit.AssignedZone == nil {
		return ""
	}
	return view.Unit.AssignedZone.OperatingMode
}

// A Driver on duty switches FIXED -> ROAMING -> FIXED: the Unit and its
// history name the Driver, the FIXED spot ends, the van leaves and rejoins
// the FIXED view, a retry writes nothing, and a later staff write records
// the staff user again.
func TestDriverModeSwitchPostgres(t *testing.T) {
	f := newFixture(t)
	w := f.spotWorld("MODE-1")
	view := must(f.service.GetDriverUnit(ctx, w.driver))(t)
	wantModeSwitch(t, "start", view, true, true, "")

	_, err := f.service.SetDriverUnitMode(ctx, w.driver, DriverModeRequest{OperatingMode: "PARKED"})
	wantCode(t, err, "invalid_operating_mode")
	// The Zone is priced for FIXED only.
	_, err = f.service.SetDriverUnitMode(ctx, w.driver, DriverModeRequest{OperatingMode: ModeRoaming})
	wantCode(t, err, ErrCodeZoneModeNotReady)
	f.priceZone(w.tn, w.zone.ID, ModeRoaming)

	must(f.service.SetDriverFixedSpot(ctx, w.driver, spotRequest(22.551, 88.351, "Gate 2")))(t)
	if f.driverSpot(w) == nil {
		t.Fatal("spot not set")
	}
	version, history := f.unitVersionAndHistory(w.unit.ID)
	view = must(f.service.SetDriverUnitMode(ctx, w.driver, DriverModeRequest{OperatingMode: ModeRoaming}))(t)
	if modeOf(view) != ModeRoaming || view.FixedSpot != nil {
		t.Fatalf("after switch = %+v", view)
	}
	wantModeSwitch(t, "after switch", view, true, true, "")
	if v, h := f.unitVersionAndHistory(w.unit.ID); v != version+1 || h != history+1 {
		t.Fatalf("version %d history %d, want %d %d", v, h, version+1, history+1)
	}
	last := f.lastHistory(w.unit.ID)
	if last.Change != UnitChangeMode || *last.OperatingMode != ModeRoaming || last.ChangedByUserID != nil || *last.ChangedByDriverID != w.driver.DriverID {
		t.Fatalf("history = %+v", last)
	}
	var modeMessages []struct {
		ResourceID string
		Mode       string
	}
	if err := f.database.Raw(`SELECT resource_id, data->>'operating_mode' AS mode FROM operational_events
        WHERE driver_id = ? AND event_type = 'cow.driver_unit_mode_changed' ORDER BY id`, w.driver.DriverID).Scan(&modeMessages).Error; err != nil {
		t.Fatal(err)
	}
	if len(modeMessages) != 1 || modeMessages[0].ResourceID != w.unit.ID.String() || modeMessages[0].Mode != ModeRoaming {
		t.Fatalf("office mode messages = %+v", modeMessages)
	}
	unit := must(f.service.GetUnit(ctx, w.tn.owner, w.unit.ID))(t)
	if unit.UpdatedByUserID != nil || unit.UpdatedByDriverID == nil || *unit.UpdatedByDriverID != w.driver.DriverID ||
		*unit.ZoneAssignedByUserID != w.tn.owner.UserID || *unit.OperatingMode != ModeRoaming {
		t.Fatalf("unit view = %+v", unit)
	}
	page := must(f.service.ListUnitHistory(ctx, w.tn.owner, w.unit.ID, 1, ""))(t)
	if page.Items[0].Change != UnitChangeMode || page.Items[0].ChangedByUserID != nil || *page.Items[0].ChangedByDriverID != w.driver.DriverID {
		t.Fatalf("history view = %+v", page.Items[0])
	}
	var audit struct {
		UserID  *uuid.UUID
		Details string
	}
	f.database.Raw(`SELECT user_id, details::text AS details FROM audit_logs WHERE entity_id = ? AND action = 'COW_UNIT_MODE_CHANGED'`, w.unit.ID).Scan(&audit)
	if audit.UserID != nil || !strings.Contains(audit.Details, `"actor": "DRIVER"`) || !strings.Contains(audit.Details, w.driver.DriverID.String()) {
		t.Fatalf("audit = %+v", audit)
	}
	if fixed := must(f.service.ListFixedDutyUnits(ctx, w.tn.owner, FixedDutyFilter{}))(t); len(fixed.Items) != 0 {
		t.Fatalf("ROAMING van in FIXED view: %+v", fixed.Items)
	}

	// The same mode again writes nothing.
	must(f.service.SetDriverUnitMode(ctx, w.driver, DriverModeRequest{OperatingMode: ModeRoaming}))(t)
	if v, h := f.unitVersionAndHistory(w.unit.ID); v != version+1 || h != history+1 {
		t.Fatalf("retry wrote: version %d history %d", v, h)
	}

	// Back to FIXED: the van rejoins the FIXED view; the old spot stays ended.
	view = must(f.service.SetDriverUnitMode(ctx, w.driver, DriverModeRequest{OperatingMode: ModeFixed}))(t)
	if modeOf(view) != ModeFixed || view.FixedSpot != nil {
		t.Fatalf("back to FIXED = %+v", view)
	}
	if fixed := must(f.service.ListFixedDutyUnits(ctx, w.tn.owner, FixedDutyFilter{}))(t); len(fixed.Items) != 1 {
		t.Fatalf("FIXED view = %+v", fixed.Items)
	}

	// A staff write records the staff user and clears the Driver actor.
	unit = must(f.service.GetUnit(ctx, w.tn.owner, w.unit.ID))(t)
	unit = must(f.service.AssignUnitZone(ctx, w.tn.owner, w.unit.ID, UnitZoneRequest{ExpectedVersion: &unit.Version, ZoneID: &w.zone.ID, OperatingMode: ModeRoaming}))(t)
	if unit.UpdatedByUserID == nil || *unit.UpdatedByUserID != w.tn.owner.UserID || unit.UpdatedByDriverID != nil {
		t.Fatalf("staff write actor = %+v", unit)
	}
	if last = f.lastHistory(w.unit.ID); last.Change != UnitChangeZone || last.ChangedByDriverID != nil || *last.ChangedByUserID != w.tn.owner.UserID {
		t.Fatalf("staff history = %+v", last)
	}
}

// Every refusal, in check order, and the matching mode_switch hint.
func TestDriverModeSwitchRefusalsPostgres(t *testing.T) {
	f := newFixture(t)
	w := f.spotWorld("MODE-2")
	f.priceZone(w.tn, w.zone.ID, ModeRoaming)
	roaming := DriverModeRequest{OperatingMode: ModeRoaming}

	// Toggle off.
	f.setModeSwitch(w.driver.DriverID, false)
	_, err := f.service.SetDriverUnitMode(ctx, w.driver, roaming)
	wantCode(t, err, ErrCodeModeSwitchOff)
	wantModeSwitch(t, "toggle off", must(f.service.GetDriverUnit(ctx, w.driver))(t), false, false, ErrCodeModeSwitchOff)
	f.setModeSwitch(w.driver.DriverID, true)

	// Busy charger (rule 2).
	busy := f.startCharging(w.tn, w.unit.ID, w.zone.ID, w.charger)
	_, err = f.service.SetDriverUnitMode(ctx, w.driver, roaming)
	wantCode(t, err, ErrCodeUnitBusy)
	wantModeSwitch(t, "busy", must(f.service.GetDriverUnit(ctx, w.driver))(t), true, false, ErrCodeUnitBusy)
	// The same mode is still a no-write answer while busy.
	must(f.service.SetDriverUnitMode(ctx, w.driver, DriverModeRequest{OperatingMode: ModeFixed}))(t)
	busy.setSession("ACTIVE")
	busy.setSession("COMPLETED")

	// MAINTENANCE.
	unit := must(f.service.GetUnit(ctx, w.tn.owner, w.unit.ID))(t)
	unit = must(f.service.SetUnitStatus(ctx, w.tn.owner, w.unit.ID, StatusRequest{ExpectedVersion: &unit.Version, Status: StatusMaintenance, Reason: "Tyre change"}))(t)
	_, err = f.service.SetDriverUnitMode(ctx, w.driver, roaming)
	wantCode(t, err, "unit_not_active")
	wantModeSwitch(t, "maintenance", must(f.service.GetDriverUnit(ctx, w.driver))(t), true, false, "unit_not_active")
	unit = must(f.service.SetUnitStatus(ctx, w.tn.owner, w.unit.ID, StatusRequest{ExpectedVersion: &unit.Version, Status: StatusActive}))(t)

	// Not in a Zone.
	unit = must(f.service.UnassignUnitZone(ctx, w.tn.owner, w.unit.ID, StatusRequest{ExpectedVersion: &unit.Version}))(t)
	_, err = f.service.SetDriverUnitMode(ctx, w.driver, roaming)
	wantCode(t, err, "unit_not_in_zone")
	wantModeSwitch(t, "no zone", must(f.service.GetDriverUnit(ctx, w.driver))(t), true, false, "unit_not_in_zone")
	must(f.service.AssignUnitZone(ctx, w.tn.owner, w.unit.ID, UnitZoneRequest{ExpectedVersion: &unit.Version, ZoneID: &w.zone.ID, OperatingMode: ModeFixed}))(t)

	// Off duty.
	if err := f.database.Exec(`UPDATE cow_driver_duty_sessions SET ended_at = now(), end_reason = 'DRIVER' WHERE id = ?`, w.shift).Error; err != nil {
		t.Fatal(err)
	}
	_, err = f.service.SetDriverUnitMode(ctx, w.driver, roaming)
	wantCode(t, err, "duty_not_active")
	wantModeSwitch(t, "off duty", must(f.service.GetDriverUnit(ctx, w.driver))(t), true, false, "duty_not_active")

	// On duty without a Unit; another CPO's Driver.
	idle, _ := f.onDutyDriver(w.tn)
	_, err = f.service.SetDriverUnitMode(ctx, idle, roaming)
	wantCode(t, err, "no_unit_assigned")
	if view := must(f.service.GetDriverUnit(ctx, idle))(t); view.ModeSwitch != nil {
		t.Fatalf("no unit: mode_switch = %+v", view.ModeSwitch)
	}
	other := f.tenant(true)
	stranger := driverauth.Principal{DriverID: w.driver.DriverID, CPOID: other.cpo.ID, CPOAppID: other.cpo.AppID}
	_, err = f.service.SetDriverUnitMode(ctx, stranger, roaming)
	wantCode(t, err, "cow_driver_unavailable")
	_, err = f.service.SetDriverUnitMode(ctx, driverauth.Principal{}, roaming)
	wantCode(t, err, "cow_driver_unavailable")

	if last := f.lastHistory(w.unit.ID); last.Change == UnitChangeMode {
		t.Fatalf("a refused switch wrote history: %+v", last)
	}
}

// Switch races staff unassign and the toggle: every writer ends with an API
// answer (no deadlock, no internal error) and the DB checks hold.
func TestDriverModeSwitchConcurrentPostgres(t *testing.T) {
	f := newFixture(t)
	w := f.spotWorld("MODE-RACE")
	f.priceZone(w.tn, w.zone.ID, ModeRoaming)
	modes := []string{ModeRoaming, ModeFixed}
	for round := 0; round < 10; round++ {
		unit := must(f.service.GetUnit(ctx, w.tn.owner, w.unit.ID))(t)
		if unit.Zone == nil {
			unit = must(f.service.AssignUnitZone(ctx, w.tn.owner, w.unit.ID, UnitZoneRequest{ExpectedVersion: &unit.Version, ZoneID: &w.zone.ID, OperatingMode: ModeFixed}))(t)
		}
		f.setModeSwitch(w.driver.DriverID, true)
		var group sync.WaitGroup
		errs := make([]error, 3)
		group.Add(3)
		go func() {
			defer group.Done()
			_, errs[0] = f.service.SetDriverUnitMode(ctx, w.driver, DriverModeRequest{OperatingMode: modes[round%2]})
		}()
		go func() {
			defer group.Done()
			if round%3 == 0 {
				_, errs[1] = f.service.UnassignUnitZone(ctx, w.tn.owner, w.unit.ID, StatusRequest{ExpectedVersion: &unit.Version})
			}
		}()
		go func() {
			defer group.Done()
			errs[2] = f.database.Exec(`UPDATE cow_driver_workforce SET mode_switch_allowed = false WHERE driver_id = ?`, w.driver.DriverID).Error
		}()
		group.Wait()
		for i, err := range errs {
			if got := code(err); err != nil && (strings.HasPrefix(got, "non-api") || got == "internal_error") {
				t.Fatalf("round %d writer %d: %v", round, i, err)
			}
		}
	}
	var bad int64
	f.database.Raw(`SELECT count(*) FROM cow_unit_history WHERE unit_id = ? AND (changed_by_user_id IS NULL) = (changed_by_driver_id IS NULL)`, w.unit.ID).Scan(&bad)
	if bad != 0 {
		t.Fatalf("%d history rows with no single actor", bad)
	}
}

// Migration 000097: the actor CHECKs hold, and DOWN refuses once a Driver
// changed a Unit.
func TestDriverModeSwitchMigrationPostgres(t *testing.T) {
	f := newFixture(t)
	w := f.spotWorld("MODE-DOWN")
	f.priceZone(w.tn, w.zone.ID, ModeRoaming)
	if err := f.database.Exec(`UPDATE cow_units SET updated_by_driver_id = ? WHERE id = ?`, w.driver.DriverID, w.unit.ID).Error; err == nil {
		t.Fatal("two actors accepted")
	}
	if err := f.database.Exec(`UPDATE cow_units SET updated_by_user_id = NULL WHERE id = ?`, w.unit.ID).Error; err == nil {
		t.Fatal("no actor accepted")
	}
	down, err := os.ReadFile("../../db/migrations/000097_cow_driver_mode_switch.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	must(f.service.SetDriverUnitMode(ctx, w.driver, DriverModeRequest{OperatingMode: ModeRoaming}))(t)
	tx := f.database.Begin()
	downErr := tx.Exec(string(down)).Error
	tx.Rollback()
	if downErr == nil || !strings.Contains(downErr.Error(), "000097 down refused") {
		t.Fatalf("down guard = %v", downErr)
	}
	if err := f.database.Exec(`UPDATE cow_unit_history SET change = 'UPDATED' WHERE unit_id = ? AND change = 'MODE_CHANGED'`, w.unit.ID).Error; err == nil {
		t.Fatal("Driver row with a staff change accepted")
	}
}

func TestDriverModeSwitchRouteWithPostgreSQL(t *testing.T) {
	f := newFixture(t)
	w := f.spotWorld("MODE-HTTP")
	f.priceZone(w.tn, w.zone.ID, ModeRoaming)
	send := f.driverRouter(w.driver, w.driver.CPOAppID)
	decode := func(recorder *httptest.ResponseRecorder) map[string]any {
		var body map[string]any
		_ = json.Unmarshal(recorder.Body.Bytes(), &body)
		return body
	}

	got := send(http.MethodGet, "/api/v1/driver/unit", "")
	ms, _ := decode(got)["mode_switch"].(map[string]any)
	if got.Code != http.StatusOK || ms["allowed_by_office"] != true || ms["can_switch_now"] != true || ms["blocked_reason"] != nil {
		t.Fatalf("GET unit = %d %s", got.Code, got.Body)
	}
	got = send(http.MethodPut, "/api/v1/driver/unit/operating-mode", `{"operating_mode":"ROAMING"}`)
	unit, _ := decode(got)["unit"].(map[string]any)
	zone, _ := unit["assigned_zone"].(map[string]any)
	if got.Code != http.StatusOK || zone["operating_mode"] != ModeRoaming || got.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("PUT = %d %s", got.Code, got.Body)
	}
	if got = send(http.MethodPut, "/api/v1/driver/unit/operating-mode", `{"operating_mode":"roaming"}`); got.Code != http.StatusBadRequest {
		t.Fatalf("lower case = %d %s", got.Code, got.Body)
	}
	if got = send(http.MethodPut, "/api/v1/driver/unit/operating-mode", `{"operating_mode":"FIXED","zone_id":"x"}`); got.Code != http.StatusBadRequest {
		t.Fatalf("unknown field = %d %s", got.Code, got.Body)
	}
	f.setModeSwitch(w.driver.DriverID, false)
	if got = send(http.MethodPut, "/api/v1/driver/unit/operating-mode", `{"operating_mode":"FIXED"}`); got.Code != http.StatusConflict ||
		!strings.Contains(got.Body.String(), ErrCodeModeSwitchOff) {
		t.Fatalf("toggle off = %d %s", got.Code, got.Body)
	}
	if got = f.driverRouter(w.driver, "wrong-app")(http.MethodPut, "/api/v1/driver/unit/operating-mode", `{"operating_mode":"FIXED"}`); got.Code == http.StatusOK {
		t.Fatalf("wrong app id = %d", got.Code)
	}
}
