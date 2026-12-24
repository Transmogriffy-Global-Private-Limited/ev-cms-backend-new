package cowfleet

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowpricing"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Legacy copies of the on-shift checks as they were before the one shared
// definition (on_shift.go). The equivalence test runs both over every shift
// state and requires the same answers.

// message is the API error's message ("" for other errors).
func message(err error) string {
	var apiErr *auth.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Message
	}
	return ""
}

func legacyFixedChargingDriverOnDuty(tx *gorm.DB, cpoID, driverID uuid.UUID, now time.Time, share string) (bool, error) {
	var accounts []string
	if err := tx.Raw(`SELECT status FROM cow_driver_accounts WHERE cpo_id = ? AND id = ?`+share, cpoID, driverID).Scan(&accounts).Error; err != nil {
		return false, err
	}
	if len(accounts) != 1 || accounts[0] != "ACTIVE" {
		return false, nil
	}
	var roster []string
	if err := tx.Raw(`SELECT status FROM cow_driver_workforce WHERE cpo_id = ? AND driver_id = ?`+share, cpoID, driverID).Scan(&roster).Error; err != nil {
		return false, err
	}
	if len(roster) != 1 || roster[0] != "ACTIVE" {
		return false, nil
	}
	var shifts []uuid.UUID
	if err := tx.Raw(`SELECT id FROM cow_driver_duty_sessions WHERE cpo_id = ? AND driver_id = ? AND ended_at IS NULL AND max_end_at > ?`+share,
		cpoID, driverID, now).Scan(&shifts).Error; err != nil {
		return false, err
	}
	return len(shifts) == 1, nil
}

func legacyLockDriverOnDuty(tx *gorm.DB, cpoID, driverID uuid.UUID, now time.Time) error {
	ok, err := lockCowCPO(tx, cpoID)
	if err != nil {
		return err
	}
	if !ok {
		return errDriverTelemetryUnavailable
	}
	var accounts []string
	if err := tx.Raw(`SELECT status FROM cow_driver_accounts WHERE cpo_id = ? AND id = ? FOR SHARE`, cpoID, driverID).Scan(&accounts).Error; err != nil {
		return err
	}
	if len(accounts) != 1 || accounts[0] != StatusActive {
		return errDriverTelemetryUnavailable
	}
	var roster []string
	if err := tx.Raw(`SELECT status FROM cow_driver_workforce WHERE cpo_id = ? AND driver_id = ? FOR SHARE`, cpoID, driverID).Scan(&roster).Error; err != nil {
		return err
	}
	if len(roster) != 1 || roster[0] != StatusActive {
		return errDriverNotOnDuty
	}
	var sessions []uuid.UUID
	if err := tx.Raw(`SELECT id FROM cow_driver_duty_sessions WHERE cpo_id = ? AND driver_id = ? AND ended_at IS NULL AND max_end_at > ? FOR SHARE`,
		cpoID, driverID, now).Scan(&sessions).Error; err != nil {
		return err
	}
	if len(sessions) != 1 {
		return errDriverNotOnDuty
	}
	return nil
}

func legacyOpenShiftID(tx *gorm.DB, cpoID, driverID uuid.UUID, now time.Time) (uuid.UUID, bool, error) {
	var ids []uuid.UUID
	if err := tx.Raw(`SELECT id FROM cow_driver_duty_sessions WHERE cpo_id = ? AND driver_id = ? AND ended_at IS NULL AND max_end_at > ?`,
		cpoID, driverID, now).Scan(&ids).Error; err != nil {
		return uuid.Nil, false, err
	}
	if len(ids) != 1 {
		return uuid.Nil, false, nil
	}
	return ids[0], true, nil
}

// TestOnShiftMatchesLegacyChecksPostgres: the shared on-shift parts give
// every old caller the same answer, error and shift over all shift states
// (ADR 0018 rule 6; R3 must not change live behaviour).
func TestOnShiftMatchesLegacyChecksPostgres(t *testing.T) {
	f := newFixture(t)
	tn := f.tenant(true)
	driver, shift := f.onDutyDriver(tn)
	id := driver.DriverID
	now := f.now()

	// The SQL-fragment callers (mode-switch hint, FIXED duty view, FIXED
	// spots) keep their exact text.
	for alias, want := range map[string]string{"": "ended_at IS NULL AND max_end_at > ?", "s.": "s.ended_at IS NULL AND s.max_end_at > ?", "d.": "d.ended_at IS NULL AND d.max_end_at > ?"} {
		if got := openShiftSQL(alias); got != want {
			t.Fatalf("openShiftSQL(%q) = %q, want %q", alias, got, want)
		}
	}

	exec := func(sql string, args ...any) {
		t.Helper()
		if err := f.database.Exec(sql, args...).Error; err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	shiftStates := map[string]func(){
		"open": func() {
			exec(`UPDATE cow_driver_duty_sessions SET ended_at = NULL, end_reason = NULL, started_at = ?, max_end_at = ? WHERE id = ?`, now.Add(-time.Hour), now.Add(4*time.Hour), shift)
		},
		"expired": func() {
			exec(`UPDATE cow_driver_duty_sessions SET ended_at = NULL, end_reason = NULL, started_at = ?, max_end_at = ? WHERE id = ?`, now.Add(-2*time.Hour), now.Add(-time.Minute), shift)
		},
		"ended": func() {
			exec(`UPDATE cow_driver_duty_sessions SET started_at = ?, ended_at = ?, max_end_at = ?, end_reason = 'DRIVER' WHERE id = ?`, now.Add(-time.Hour), now.Add(-time.Minute), now.Add(4*time.Hour), shift)
		},
	}
	compare := func(stage string, driverID uuid.UUID) {
		t.Helper()
		for _, share := range []string{"", " FOR SHARE"} {
			err := f.database.Transaction(func(tx *gorm.DB) error {
				oldOK, oldErr := legacyFixedChargingDriverOnDuty(tx, tn.cpo.ID, driverID, now, share)
				newOK, newErr := fixedChargingDriverOnDuty(tx, tn.cpo.ID, driverID, now, share)
				if oldErr != nil || newErr != nil || oldOK != newOK {
					return fmt.Errorf("FIXED gate%s: legacy %v %v, new %v %v", share, oldOK, oldErr, newOK, newErr)
				}
				duty, err := loadDriverDuty(tx, tn.cpo.ID, driverID, now, share != "")
				if err != nil || duty.onShift() != oldOK {
					return fmt.Errorf("loadDriverDuty%s: %+v %v, want onShift %v", share, duty, err, oldOK)
				}
				stranger := uuid.New()
				batch, err := onShiftByDriver(tx, tn.cpo.ID, []uuid.UUID{driverID, stranger}, now)
				if err != nil || batch[driverID] != oldOK || batch[stranger] {
					return fmt.Errorf("onShiftByDriver: %v %v, want %v", batch, err, oldOK)
				}
				oldID, oldOpen, oldErr := legacyOpenShiftID(tx, tn.cpo.ID, driverID, now)
				newID, newOpen, newErr := openShiftID(tx, tn.cpo.ID, driverID, now)
				if oldErr != nil || newErr != nil || oldID != newID || oldOpen != newOpen {
					return fmt.Errorf("openShiftID: legacy %v %v %v, new %v %v %v", oldID, oldOpen, oldErr, newID, newOpen, newErr)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("%s: %v", stage, err)
			}
		}
		var oldCode, newCode string
		_ = f.database.Transaction(func(tx *gorm.DB) error {
			oldCode = code(legacyLockDriverOnDuty(tx, tn.cpo.ID, driverID, now))
			return nil
		})
		_ = f.database.Transaction(func(tx *gorm.DB) error {
			newCode = code(lockDriverOnDuty(tx, tn.cpo.ID, driverID, now))
			return nil
		})
		if oldCode != newCode {
			t.Fatalf("%s: lockDriverOnDuty code legacy %q, new %q", stage, oldCode, newCode)
		}
	}

	seenOnShift, seenOff := false, false
	for _, account := range []string{"ACTIVE", "SUSPENDED", "CLOSED"} {
		for _, roster := range []string{"ACTIVE", "SUSPENDED"} {
			for name, set := range shiftStates {
				exec(`UPDATE cow_driver_accounts SET status = ? WHERE id = ?`, account, id)
				if roster == "ACTIVE" {
					exec(`UPDATE cow_driver_workforce SET status = 'ACTIVE', suspended_at = NULL, suspended_by_user_id = NULL, suspension_reason = NULL WHERE driver_id = ?`, id)
				} else {
					exec(`UPDATE cow_driver_workforce SET status = 'SUSPENDED', suspended_at = ?, suspended_by_user_id = ?, suspension_reason = 'Test' WHERE driver_id = ?`, now, tn.owner.UserID, id)
				}
				set()
				stage := account + "/" + roster + "/" + name
				compare(stage, id)
				on, _ := legacyFixedChargingDriverOnDuty(f.database, tn.cpo.ID, id, now, "")
				seenOnShift, seenOff = seenOnShift || on, seenOff || !on
			}
		}
	}
	if !seenOnShift || !seenOff {
		t.Fatal("the state grid must include on-shift and off-shift Drivers")
	}
	// A Driver with no roster row, an unknown Driver and another CPO's Driver.
	noRoster := uuid.New()
	exec(`INSERT INTO cow_driver_accounts (id, cpo_id, email, password_hash, full_name, status, password_changed_at, created_at, updated_at)
        VALUES (?, ?, ?, 'not-used', 'No roster', 'ACTIVE', ?, ?, ?)`, noRoster, tn.cpo.ID, "noroster-"+noRoster.String()+"@example.com", now, now, now)
	compare("no roster row", noRoster)
	compare("unknown driver", uuid.New())
	other := f.tenant(true)
	foreign, _ := f.onDutyDriver(other)
	compare("another CPO's on-duty driver", foreign.DriverID)
	// CPO without CoW: the Driver checks give the same answer.
	exec(`UPDATE cpo_module_entitlements SET enabled = false WHERE cpo_id = ?`, tn.cpo.ID)
	shiftStates["open"]()
	exec(`UPDATE cow_driver_accounts SET status = 'ACTIVE' WHERE id = ?`, id)
	exec(`UPDATE cow_driver_workforce SET status = 'ACTIVE', suspended_at = NULL, suspended_by_user_id = NULL, suspension_reason = NULL WHERE driver_id = ?`, id)
	compare("CoW off", id)
}

// TestOpenBookingMakesUnitBusyPostgres covers the booking part of ADR 0018
// rule 2: while the Unit has a live van row (OFFERED or ACCEPTED) every Unit
// change answers 409 unit_busy with the booking message, the views say busy,
// and the Driver's mode-switch hint says unit_busy. A charger session wins
// the message. Ended van rows never block.
func TestOpenBookingMakesUnitBusyPostgres(t *testing.T) {
	f := newFixture(t)
	w := f.roamingWorld("OB-" + strings.ToUpper(uuid.NewString()[:6]))
	f.priceZone(w.tn, w.zone.ID, ModeFixed)
	idleActions := "UPDATE,SET_MAINTENANCE,RETIRE,ASSIGN_ZONE,UNASSIGN_ZONE"

	wantBusy := func(stage string, busy bool, text string) {
		t.Helper()
		var row unitRow
		if err := f.database.Where("id = ?", w.unit.ID).First(&row).Error; err != nil {
			t.Fatal(err)
		}
		err := requireUnitIdle(f.database, row)
		if busy != (code(err) == ErrCodeUnitBusy) {
			t.Fatalf("%s: requireUnitIdle = %v, want busy %v", stage, err, busy)
		}
		if busy && !strings.Contains(message(err), text) {
			t.Fatalf("%s: message %q, want it to contain %q", stage, message(err), text)
		}
		batch, err := busyUnitIDs(f.database, w.tn.cpo.ID, []unitRow{row})
		if err != nil || batch[w.unit.ID] != busy {
			t.Fatalf("%s: busyUnitIDs = %v %v, want %v: the single and batched checks disagree", stage, batch, err, busy)
		}
		actions := idleActions
		if busy {
			actions = ""
		}
		f.wantUnitBusyViewNoChargerCheck(stage, w.tn, w.unit.ID, busy, actions)
		hint := must(f.service.GetDriverUnit(ctx, w.driver))(t).ModeSwitch
		if hint == nil {
			t.Fatalf("%s: no mode-switch hint", stage)
		}
		blocked := hint.BlockedReason != nil && *hint.BlockedReason == ErrCodeUnitBusy
		if blocked != busy || hint.CanSwitchNow == busy {
			t.Fatalf("%s: hint = %+v, want busy %v", stage, hint, busy)
		}
	}

	wantBusy("no booking", false, "")
	booking, err := f.insertBooking(w, w.customer, w.wallet, "OFFERED")
	mustOK(t, "booking", err)
	wantBusy("booking without a van", false, "")
	van, err := f.insertBookingVan(w, booking, w.unit.ID)
	mustOK(t, "van row", err)
	const bookingMessage = "open ROAMING booking"
	wantBusy("van OFFERED", true, bookingMessage)

	// Every Unit change is refused and writes nothing.
	version, history := f.unitVersionAndHistory(w.unit.ID)
	vehicle := w.unit.Vehicle.ID
	refused := map[string]func() error{
		"edit": func() error {
			_, err := f.service.UpdateUnit(ctx, w.tn.owner, w.unit.ID, UnitRequest{Code: "OB-NEW", VehicleID: &vehicle, ChargerID: &w.charger, BatteryCapacityKWH: ptr(60.0), ExpectedVersion: &version})
			return err
		},
		"mode": func() error {
			_, err := f.service.AssignUnitZone(ctx, w.tn.owner, w.unit.ID, UnitZoneRequest{ZoneID: &w.zone.ID, OperatingMode: ModeFixed, ExpectedVersion: &version})
			return err
		},
		"unassign zone": func() error {
			_, err := f.service.UnassignUnitZone(ctx, w.tn.owner, w.unit.ID, StatusRequest{ExpectedVersion: &version})
			return err
		},
		"maintenance": func() error {
			_, err := f.service.SetUnitStatus(ctx, w.tn.owner, w.unit.ID, StatusRequest{Status: StatusMaintenance, Reason: "Tyre", ExpectedVersion: &version})
			return err
		},
		"retire": func() error {
			_, err := f.service.RetireUnit(ctx, w.tn.owner, w.unit.ID, StatusRequest{Reason: "Sold", ExpectedVersion: &version})
			return err
		},
		"driver mode switch": func() error {
			_, err := f.service.SetDriverUnitMode(ctx, w.driver, DriverModeRequest{OperatingMode: ModeFixed})
			return err
		},
	}
	for name, call := range refused {
		err := call()
		if code(err) != ErrCodeUnitBusy || !strings.Contains(message(err), bookingMessage) {
			t.Fatalf("%s while booked: %v, want unit_busy (booking)", name, err)
		}
	}
	if v, h := f.unitVersionAndHistory(w.unit.ID); v != version || h != history {
		t.Fatalf("refused changes wrote: version %d->%d, history %d->%d", version, v, history, h)
	}

	f.setBookingVanState(van, "ACCEPTED")
	wantBusy("van ACCEPTED", true, bookingMessage)
	// A charger session as well: its message wins.
	busy := f.startCharging(w.tn, w.unit.ID, w.zone.ID, w.charger)
	busy.setSession("ACTIVE")
	wantBusy("van ACCEPTED and charging", true, "unfinished charging session")
	busy.setSession("COMPLETED")
	wantBusy("charging finished, van still ACCEPTED", true, bookingMessage)
	for _, state := range []string{"DECLINED", "EXPIRED", "CANCELLED", "ENDED"} {
		f.setBookingVanState(van, state)
		wantBusy("van "+state, false, "")
		f.setBookingVanState(van, "OFFERED")
		wantBusy("van OFFERED again after "+state, true, bookingMessage)
	}
	f.setBookingVanState(van, "ENDED")
	wantBusy("van ENDED", false, "")
	// A change now works.
	must(f.service.SetUnitStatus(ctx, w.tn.owner, w.unit.ID, StatusRequest{Status: StatusMaintenance, Reason: "Tyre", ExpectedVersion: &version}))(t)

	// Another CPO's booking on its own Unit never makes this CPO's Unit busy,
	// and the batched check reports only the asked Units.
	other := f.roamingWorld("OB2-" + strings.ToUpper(uuid.NewString()[:6]))
	otherBooking, err := f.insertBooking(other, other.customer, other.wallet, "OFFERED")
	mustOK(t, "other booking", err)
	_, err = f.insertBookingVan(other, otherBooking, other.unit.ID)
	mustOK(t, "other van", err)
	var row unitRow
	if err := f.database.Where("id = ?", w.unit.ID).First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if batch, err := busyUnitIDs(f.database, w.tn.cpo.ID, []unitRow{row}); err != nil || len(batch) != 0 {
		t.Fatalf("other CPO's booking leaked: %v %v", batch, err)
	}
}

// wantUnitBusyViewNoChargerCheck is wantUnitBusyView without its charger
// query cross-check (a booked Unit's charger is idle).
func (f *fixture) wantUnitBusyViewNoChargerCheck(stage string, tn tenant, unitID uuid.UUID, wantBusy bool, wantActions string) {
	f.t.Helper()
	view := must(f.service.GetUnit(ctx, tn.owner, unitID))(f.t)
	page := must(f.service.ListUnits(ctx, tn.owner, UnitFilter{Limit: 100}))(f.t)
	var listed *UnitView
	for i := range page.Items {
		if page.Items[i].ID == unitID {
			listed = &page.Items[i]
		}
	}
	if listed == nil {
		f.t.Fatalf("%s: unit missing from list", stage)
	}
	for source, got := range map[string]UnitView{"get": view, "list": *listed} {
		if got.Busy != wantBusy || strings.Join(got.AllowedActions, ",") != wantActions || got.AllowedActions == nil {
			f.t.Fatalf("%s (%s): busy=%v actions=%v, want busy=%v actions=%q", stage, source, got.Busy, got.AllowedActions, wantBusy, wantActions)
		}
	}
}

// TestRoamingEligibilityPostgres covers the one ROAMING eligibility function
// (ADR 0018 rule 6, slot seam S6): which Units are listed, each failing check
// in its order, the Spare math and the per-Zone settings.
func TestRoamingEligibilityPostgres(t *testing.T) {
	f := newFixture(t)
	w := f.roamingWorld("EL-A" + strings.ToUpper(uuid.NewString()[:4]))
	f.priceZone(w.tn, w.zone.ID, ModeFixed)
	now := f.now()
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := f.database.Exec(sql, args...).Error; err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	position := func(unitID uuid.UUID, age time.Duration) {
		t.Helper()
		exec(`INSERT INTO cow_unit_telemetry (id, cpo_id, unit_id, observed_at, recorded_at, source, recorded_by_user_id, latitude, longitude)
            VALUES (?, ?, ?, ?, ?, 'MANUAL_OPERATOR', ?, 22.58, 88.41)`, uuid.New(), w.tn.cpo.ID, unitID, now.Add(-age), now, w.tn.owner.UserID)
	}
	battery := func(unitID uuid.UUID, kwh float64, age time.Duration) {
		t.Helper()
		exec(`INSERT INTO cow_unit_telemetry (id, cpo_id, unit_id, observed_at, recorded_at, source, recorded_by_user_id, battery_percent, battery_kwh, battery_capacity_kwh)
            VALUES (?, ?, ?, ?, ?, 'MANUAL_OPERATOR', ?, ?, ?, 60)`, uuid.New(), w.tn.cpo.ID, unitID, now.Add(-age), now, w.tn.owner.UserID, kwh*100/60, kwh)
	}
	clearTelemetry := func(unitID uuid.UUID) { exec(`DELETE FROM cow_unit_telemetry WHERE unit_id = ?`, unitID) }
	settings := func() cowpricing.RoamingSettings {
		t.Helper()
		loaded, err := cowpricing.LoadRoamingSettings(f.database, w.tn.cpo.ID, w.zone.ID)
		if err != nil {
			t.Fatal(err)
		}
		return loaded
	}
	vans := func(car ...string) []RoamingVan {
		t.Helper()
		if len(car) == 0 {
			car = []string{"CCS2"}
		}
		got, err := RoamingVans(f.database, RoamingEligibilityInput{CPOID: w.tn.cpo.ID, ZoneID: w.zone.ID, CarConnectorTypes: car, Settings: settings(), Now: now})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	want := func(stage string, got []RoamingVan, reason string) RoamingVan {
		t.Helper()
		if len(got) != 1 || got[0].UnitID != w.unit.ID {
			t.Fatalf("%s: listed %+v, want only the world's Unit", stage, got)
		}
		van := got[0]
		if van.Eligible != (reason == "") || van.Reason != reason {
			t.Fatalf("%s: eligible=%v reason=%q, want reason %q", stage, van.Eligible, van.Reason, reason)
		}
		return van
	}

	// Fresh position and battery: eligible, with what the quote needs.
	position(w.unit.ID, time.Minute)
	battery(w.unit.ID, 30, time.Minute)
	van := want("all fresh", vans(), "")
	if van.SpareWh != 27000 || van.UnitCode != w.unit.Code || van.ChargerID != w.charger || van.DriverID == nil || *van.DriverID != w.driver.DriverID ||
		van.Latitude == nil || *van.Latitude != 22.58 || van.BatteryKWH == nil || *van.BatteryKWH != 30 || !van.PositionAt.Equal(now.Add(-time.Minute)) {
		t.Fatalf("eligible van = %+v", van)
	}
	// Connector labels ignore case and spaces; no match is refused.
	want("car label lower case", vans(" ccs2 "), "")
	want("car with two labels", vans("TYPE2", "CCS2"), "")
	want("other connector", vans("CHADEMO"), RoamingReasonConnector)
	want("no car label", vans(""), RoamingReasonConnector)

	// Spare = kWh x (100 - loss)%, whole Wh rounded down, against the floor.
	battery(w.unit.ID, 11, 30*time.Second)
	van = want("spare 9,900 Wh under the 10,000 Wh floor", vans(), RoamingReasonSpareBelowFloor)
	if van.SpareWh != 9900 {
		t.Fatalf("spare = %d, want 9900", van.SpareWh)
	}
	// Readings keep two decimals of kWh (10 Wh steps).
	battery(w.unit.ID, 12.35, 20*time.Second)
	if van = want("12.35 kWh", vans(), ""); van.SpareWh != 11115 {
		t.Fatalf("spare = %d, want 11115", van.SpareWh)
	}
	// The Zone's own settings win over the CPO-wide ones.
	exec(`INSERT INTO cow_roaming_settings (id, cpo_id, zone_id, spare_floor_wh, version, created_by_user_id, updated_by_user_id, created_at, updated_at) VALUES (?, ?, NULL, 12000, 1, ?, ?, ?, ?)`,
		uuid.New(), w.tn.cpo.ID, w.tn.owner.UserID, w.tn.owner.UserID, now, now)
	want("CPO-wide floor 12,000 Wh", vans(), RoamingReasonSpareBelowFloor)
	exec(`INSERT INTO cow_roaming_settings (id, cpo_id, zone_id, loss_percent, version, created_by_user_id, updated_by_user_id, created_at, updated_at) VALUES (?, ?, ?, 0, 1, ?, ?, ?, ?)`,
		uuid.New(), w.tn.cpo.ID, w.zone.ID, w.tn.owner.UserID, w.tn.owner.UserID, now, now)
	if van = want("Zone loss 0%", vans(), ""); van.SpareWh != 12350 {
		t.Fatalf("spare = %d, want 12350", van.SpareWh)
	}
	exec(`UPDATE cow_roaming_settings SET loss_percent = 7 WHERE zone_id = ?`, w.zone.ID)
	if van = want("Zone loss 7% under the CPO-wide 12,000 Wh floor", vans(), RoamingReasonSpareBelowFloor); van.SpareWh != 11485 {
		t.Fatalf("spare = %d, want 11485 (12,350 Wh x 93%% = 11,485.5 rounded down)", van.SpareWh)
	}
	exec(`DELETE FROM cow_roaming_settings WHERE cpo_id = ?`, w.tn.cpo.ID)
	battery(w.unit.ID, 30, 10*time.Second)
	want("back to fresh", vans(), "")

	// A live booking van row: busy. Busy comes before the Spare check.
	booking, err := f.insertBooking(w, w.customer, w.wallet, "OFFERED")
	mustOK(t, "booking", err)
	bookedVan, err := f.insertBookingVan(w, booking, w.unit.ID)
	mustOK(t, "van row", err)
	want("offered to a booking", vans(), RoamingReasonBusy)
	battery(w.unit.ID, 5, 5*time.Second)
	want("busy and low", vans(), RoamingReasonBusy)
	want("connector before busy", vans("CHADEMO"), RoamingReasonConnector)
	f.setBookingVanState(bookedVan, "DECLINED")
	want("declined: free again, low", vans(), RoamingReasonSpareBelowFloor)
	battery(w.unit.ID, 30, 4*time.Second)

	// Battery: older than 30 minutes is stale; exactly 30 minutes is fresh.
	clearTelemetry(w.unit.ID)
	position(w.unit.ID, time.Minute)
	want("no battery", vans(), RoamingReasonBatteryMissing)
	battery(w.unit.ID, 30, 30*time.Minute)
	want("battery 30 min old", vans(), "")
	clearTelemetry(w.unit.ID)
	position(w.unit.ID, time.Minute)
	battery(w.unit.ID, 30, 30*time.Minute+time.Second)
	want("battery 30 min 1 s old", vans(), RoamingReasonBatteryStale)
	want("battery check before connector", vans("CHADEMO"), RoamingReasonBatteryStale)

	// Position: older than the GPS stale time (default 300 s) is stale.
	clearTelemetry(w.unit.ID)
	battery(w.unit.ID, 30, time.Minute)
	want("no position", vans(), RoamingReasonPositionMissing)
	position(w.unit.ID, 301*time.Second)
	want("position 301 s old", vans(), RoamingReasonPositionStale)
	exec(`INSERT INTO cow_roaming_settings (id, cpo_id, zone_id, gps_stale_seconds, version, created_by_user_id, updated_by_user_id, created_at, updated_at) VALUES (?, ?, ?, 600, 1, ?, ?, ?, ?)`,
		uuid.New(), w.tn.cpo.ID, w.zone.ID, w.tn.owner.UserID, w.tn.owner.UserID, now, now)
	want("Zone GPS stale 600 s", vans(), "")
	exec(`DELETE FROM cow_roaming_settings WHERE cpo_id = ?`, w.tn.cpo.ID)
	position(w.unit.ID, 300*time.Second)
	want("position 300 s old", vans(), "")
	position(w.unit.ID, time.Minute)

	// Charger connection: 5 minutes without one hides the van, a shorter gap
	// does not. The time counts from the last ONLINE report, across an UNKNOWN
	// when the gateway restarts, and an old ONLINE report never hides a van.
	clearLinks := func() {
		exec(`DELETE FROM charger_connection_history WHERE charger_id = ?`, w.charger)
		exec(`DELETE FROM hal_charger_runtime WHERE cms_charger_id = ?`, w.charger)
	}
	clearLinks()
	want("charger never connected", vans(), RoamingReasonChargerOffline)
	want("offline before connector", vans("CHADEMO"), RoamingReasonChargerOffline)
	f.link(w.tn, w.charger, "ONLINE", now.Add(-48*time.Hour))
	want("old online report", vans(), "")
	f.link(w.tn, w.charger, "OFFLINE", now.Add(-5*time.Minute+time.Second))
	want("offline 4 min 59 s", vans(), "")
	f.link(w.tn, w.charger, "UNKNOWN", now.Add(-time.Minute))
	want("gateway restarted, still under 5 min", vans(), "")
	clearLinks()
	f.link(w.tn, w.charger, "ONLINE", now.Add(-time.Hour))
	f.link(w.tn, w.charger, "OFFLINE", now.Add(-5*time.Minute))
	want("offline 5 min", vans(), RoamingReasonChargerOffline)
	f.link(w.tn, w.charger, "UNKNOWN", now.Add(-time.Minute))
	want("offline 5 min across a gateway restart", vans(), RoamingReasonChargerOffline)
	if lost, err := OfflineChargers(f.database, w.tn.cpo.ID, []uuid.UUID{w.charger}, now); err != nil || lost[w.charger] == nil || !lost[w.charger].Equal(now.Add(-5*time.Minute)) {
		t.Fatalf("lost since %v, %v", lost, err)
	}
	f.link(w.tn, w.charger, "ONLINE", now)
	want("back online", vans(), "")

	// Driver off shift, then the Unit, then the Zone.
	exec(`UPDATE cow_driver_duty_sessions SET ended_at = ?, end_reason = 'DRIVER' WHERE id = ?`, now, w.shift)
	want("shift ended", vans(), RoamingReasonDriverNotOnShift)
	exec(`UPDATE cow_units SET status = 'MAINTENANCE', status_reason = 'Tyre' WHERE id = ?`, w.unit.ID)
	want("unit in maintenance", vans(), RoamingReasonUnitNotActive)
	exec(`UPDATE cow_units SET status = 'ACTIVE', status_reason = NULL WHERE id = ?`, w.unit.ID)
	exec(`UPDATE cow_zones SET status = 'INACTIVE', status_reason = 'Flood' WHERE id = ?`, w.zone.ID)
	want("zone inactive", vans(), RoamingReasonZoneNotActive)
	exec(`UPDATE cow_units SET status = 'MAINTENANCE', status_reason = 'Tyre' WHERE id = ?`, w.unit.ID)
	want("unit check comes first", vans(), RoamingReasonUnitNotActive)
	exec(`UPDATE cow_units SET status = 'ACTIVE', status_reason = NULL WHERE id = ?`, w.unit.ID)
	exec(`UPDATE cow_zones SET status = 'ACTIVE', status_reason = NULL WHERE id = ?`, w.zone.ID)

	// A second ROAMING Unit without a Driver is listed (by code) as
	// no_driver_assigned; a FIXED Unit in the Zone, a Unit of another Zone
	// and another CPO's Units are not listed.
	second, _ := f.unit(w.tn, "ZZ-"+strings.ToUpper(uuid.NewString()[:4]))
	must(f.service.AssignUnitZone(ctx, w.tn.owner, second.ID, UnitZoneRequest{ExpectedVersion: &second.Version, ZoneID: &w.zone.ID, OperatingMode: ModeRoaming}))(t)
	fixed, _ := f.unit(w.tn, "AA-"+strings.ToUpper(uuid.NewString()[:4]))
	must(f.service.AssignUnitZone(ctx, w.tn.owner, fixed.ID, UnitZoneRequest{ExpectedVersion: &fixed.Version, ZoneID: &w.zone.ID, OperatingMode: ModeFixed}))(t)
	other := f.roamingWorld("EL-B" + strings.ToUpper(uuid.NewString()[:4]))
	got := vans()
	if len(got) != 2 || got[0].UnitID != w.unit.ID || got[1].UnitID != second.ID {
		t.Fatalf("listed %+v, want the world's Unit then the second ROAMING Unit", got)
	}
	if got[0].Reason != RoamingReasonDriverNotOnShift || got[1].Reason != RoamingReasonNoDriver || got[1].DriverID != nil || got[1].SpareWh != 0 {
		t.Fatalf("reasons %q / %q, second van %+v", got[0].Reason, got[1].Reason, got[1])
	}
	// The other CPO's Zone asked with this CPO's id lists nothing.
	if leak, err := RoamingVans(f.database, RoamingEligibilityInput{CPOID: w.tn.cpo.ID, ZoneID: other.zone.ID, CarConnectorTypes: []string{"CCS2"}, Settings: settings(), Now: now}); err != nil || len(leak) != 0 {
		t.Fatalf("other CPO's Zone = %+v %v", leak, err)
	}
}
