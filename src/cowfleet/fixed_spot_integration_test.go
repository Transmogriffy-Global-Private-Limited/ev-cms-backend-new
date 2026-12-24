package cowfleet

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
)

// spotWorld is one FIXED Unit in a priced Zone with an on-duty Driver.
type spotWorld struct {
	tn      tenant
	zone    ZoneView
	unit    UnitView
	charger uuid.UUID
	driver  driverauth.Principal
	shift   uuid.UUID
}

// Zone "Park Street" is centred at 22.55, 88.35 with a 2 km radius.
func (f *fixture) spotWorld(code string) spotWorld {
	f.t.Helper()
	tn := f.tenant(true)
	zone := must(f.service.CreateZone(ctx, tn.owner, zoneRequest("Park Street "+code, 22.55, 88.35, 2, tn.gst)))(f.t)
	unit, charger := f.unit(tn, code)
	f.priceZone(tn, zone.ID, ModeFixed)
	unit = must(f.service.AssignUnitZone(ctx, tn.owner, unit.ID, UnitZoneRequest{ExpectedVersion: &unit.Version, ZoneID: &zone.ID, OperatingMode: ModeFixed}))(f.t)
	driver, shift := f.onDutyDriver(tn)
	f.assign(tn, unit.ID, driver.DriverID)
	return spotWorld{tn: tn, zone: zone, unit: unit, charger: charger, driver: driver, shift: shift}
}

func spotRequest(lat, lon float64, label string) FixedSpotRequest {
	return FixedSpotRequest{Latitude: &lat, Longitude: &lon, Label: label}
}

func (f *fixture) driverSpot(w spotWorld) *FixedSpot {
	f.t.Helper()
	return must(f.service.GetDriverUnit(ctx, w.driver))(f.t).FixedSpot
}

func (f *fixture) spotRows(unitID uuid.UUID) int64 {
	f.t.Helper()
	var count int64
	if err := f.database.Raw(`SELECT count(*) FROM cow_unit_fixed_spots WHERE unit_id = ?`, unitID).Scan(&count).Error; err != nil {
		f.t.Fatal(err)
	}
	return count
}

func (f *fixture) readings(unitID uuid.UUID) int64 {
	f.t.Helper()
	var count int64
	if err := f.database.Raw(`SELECT count(*) FROM cow_unit_telemetry WHERE unit_id = ?`, unitID).Scan(&count).Error; err != nil {
		f.t.Fatal(err)
	}
	return count
}

func TestDriverFixedSpotPostgres(t *testing.T) {
	f := newFixture(t)
	w := f.spotWorld("SPOT-D")

	if spot := f.driverSpot(w); spot != nil {
		t.Fatalf("spot before set = %+v", spot)
	}
	// Bad input writes nothing.
	for _, tc := range []struct {
		request FixedSpotRequest
		code    string
	}{
		{FixedSpotRequest{Label: "Gate 2"}, "invalid_position"},
		{spotRequest(0, 0, "Gate 2"), "invalid_position"},
		{spotRequest(22.55, 88.35, "ab"), "invalid_label"},
		{spotRequest(22.55, 88.35, "   "), "invalid_label"},
		{spotRequest(22.55, 88.35, string(make([]rune, 81))), "invalid_label"},
		{FixedSpotRequest{Latitude: ptr(22.55), Longitude: ptr(88.35), Label: "Gate 2", AccuracyMeters: ptr(-1.0)}, "invalid_accuracy"},
		{FixedSpotRequest{Latitude: ptr(22.55), Longitude: ptr(88.35), Label: "Gate 2", Reason: "office only"}, "invalid_reason"},
		// About 3.3 km north of the centre: outside the 2 km circle.
		{spotRequest(22.58, 88.35, "Gate 2"), "spot_outside_zone"},
	} {
		_, err := f.service.SetDriverFixedSpot(ctx, w.driver, tc.request)
		wantCode(t, err, tc.code)
	}
	if rows, readings := f.spotRows(w.unit.ID), f.readings(w.unit.ID); rows != 0 || readings != 0 {
		t.Fatalf("refused sets wrote %d spots and %d readings", rows, readings)
	}

	// A 3-character and an 80-character label (multi-byte) are fine.
	label80 := ""
	for i := 0; i < 80; i++ {
		label80 += "क"
	}
	must(f.service.SetDriverFixedSpot(ctx, w.driver, spotRequest(22.551, 88.351, label80)))(t)
	spot := must(f.service.SetDriverFixedSpot(ctx, w.driver, FixedSpotRequest{Latitude: ptr(22.5512), Longitude: ptr(88.3511), AccuracyMeters: ptr(8.0), Label: "  Gate 2  "}))(t)
	if spot.Label != "Gate 2" || spot.SetBy != SpotActorDriver || spot.Away || spot.Latitude != 22.5512 || spot.AccuracyMeters == nil || *spot.AccuracyMeters != 8 {
		t.Fatalf("spot = %+v", spot)
	}
	view := must(f.service.GetDriverUnit(ctx, w.driver))(t)
	if view.FixedSpot == nil || view.FixedSpot.Label != "Gate 2" || view.Unit.Position == nil || view.Unit.Position.Latitude != 22.5512 ||
		view.Unit.Position.Source != SourceDriverApp || view.Unit.Position.Stale {
		t.Fatalf("driver unit view = %+v / %+v", view.FixedSpot, view.Unit.Position)
	}
	// Each set is also one Driver GPS reading, linked from the spot.
	if readings := f.readings(w.unit.ID); readings != 2 {
		t.Fatalf("readings = %d, want 2", readings)
	}
	var linked int64
	f.database.Raw(`SELECT count(*) FROM cow_unit_fixed_spots s JOIN cow_unit_telemetry r ON r.id = s.reading_id
        WHERE s.unit_id = ? AND r.source = 'DRIVER_APP' AND r.recorded_by_driver_id = s.driver_id AND r.latitude = s.latitude`, w.unit.ID).Scan(&linked)
	if linked != 2 {
		t.Fatalf("linked readings = %d", linked)
	}

	// Away: a fresh GPS reading more than 150 m from the spot.
	must(f.service.RecordDriverUnitTelemetry(ctx, w.driver, DriverTelemetryRequest{TelemetryRequest: position(22.5512, 88.3524)}))(t) // about 134 m east
	if spot := f.driverSpot(w); spot == nil || spot.Away {
		t.Fatalf("134 m away flagged: %+v", spot)
	}
	must(f.service.RecordDriverUnitTelemetry(ctx, w.driver, DriverTelemetryRequest{TelemetryRequest: position(22.5512, 88.3527)}))(t) // about 165 m east
	if spot := f.driverSpot(w); spot == nil || !spot.Away {
		t.Fatalf("165 m not flagged: %+v", spot)
	}
	// A stale reading never flags away.
	f.advance(StaleAfter + time.Minute)
	if spot := f.driverSpot(w); spot == nil || spot.Away {
		t.Fatalf("stale reading flagged away: %+v", spot)
	}

	// Clear, then clear again (nothing to do).
	if cleared := must(f.service.ClearDriverFixedSpot(ctx, w.driver))(t); !cleared {
		t.Fatal("clear did nothing")
	}
	if spot := f.driverSpot(w); spot != nil {
		t.Fatalf("spot after clear = %+v", spot)
	}
	rows := f.spotRows(w.unit.ID)
	if cleared := must(f.service.ClearDriverFixedSpot(ctx, w.driver))(t); cleared || f.spotRows(w.unit.ID) != rows {
		t.Fatal("second clear wrote a row")
	}

	// Off duty, no Unit, not FIXED.
	other := f.spotWorld("SPOT-D2")
	if err := f.database.Exec(`UPDATE cow_driver_duty_sessions SET ended_at = started_at, end_reason = 'DRIVER' WHERE id = ?`, other.shift).Error; err != nil {
		t.Fatal(err)
	}
	_, err := f.service.SetDriverFixedSpot(ctx, other.driver, spotRequest(22.55, 88.35, "Gate 1"))
	wantCode(t, err, "duty_not_active")
	_, err = f.service.ClearDriverFixedSpot(ctx, other.driver)
	wantCode(t, err, "duty_not_active")
	lonely, _ := f.onDutyDriver(w.tn)
	_, err = f.service.SetDriverFixedSpot(ctx, lonely, spotRequest(22.55, 88.35, "Gate 1"))
	wantCode(t, err, "no_unit_assigned")
	roaming := f.spotWorld("SPOT-D3")
	f.priceZone(roaming.tn, roaming.zone.ID, ModeRoaming)
	must(f.service.AssignUnitZone(ctx, roaming.tn.owner, roaming.unit.ID, UnitZoneRequest{ExpectedVersion: &roaming.unit.Version, ZoneID: &roaming.zone.ID, OperatingMode: ModeRoaming}))(t)
	_, err = f.service.SetDriverFixedSpot(ctx, roaming.driver, spotRequest(22.55, 88.35, "Gate 1"))
	wantCode(t, err, "unit_not_fixed")
}

func TestOfficeFixedSpotPostgres(t *testing.T) {
	f := newFixture(t)
	w := f.spotWorld("SPOT-O")
	must(f.service.SetDriverFixedSpot(ctx, w.driver, spotRequest(22.551, 88.351, "Driver gate")))(t)

	// Reason and label rules; permission; tenancy.
	set := spotRequest(22.552, 88.352, "Office gate")
	_, err := f.service.SetUnitFixedSpotByStaff(ctx, w.tn.owner, w.unit.ID, set)
	wantCode(t, err, "invalid_reason")
	set.Reason = "Moved by the office"
	viewer := f.staff(w.tn.cpo.ID, constants.CPORoleViewer)
	_, err = f.service.SetUnitFixedSpotByStaff(ctx, viewer, w.unit.ID, set)
	wantCode(t, err, "forbidden")
	denied := f.staff(w.tn.cpo.ID, constants.CPORoleOperator, cpopermissions.CowFleetMaintenance)
	_, err = f.service.SetUnitFixedSpotByStaff(ctx, denied, w.unit.ID, set)
	wantCode(t, err, "forbidden")
	foreign := f.tenant(true)
	_, err = f.service.SetUnitFixedSpotByStaff(ctx, foreign.owner, w.unit.ID, set)
	wantCode(t, err, "unit_not_found")
	outside := set
	outside.Latitude = ptr(22.58)
	_, err = f.service.SetUnitFixedSpotByStaff(ctx, w.tn.owner, w.unit.ID, outside)
	wantCode(t, err, "spot_outside_zone")

	// The office replaces the Driver spot; no GPS reading is written.
	readings := f.readings(w.unit.ID)
	operator := f.staff(w.tn.cpo.ID, constants.CPORoleOperator)
	office := must(f.service.SetUnitFixedSpotByStaff(ctx, operator, w.unit.ID, set))(t)
	if office.Spot == nil || office.Spot.SetBy != SpotActorOffice || office.Spot.Label != "Office gate" || office.Spot.Reason == nil ||
		*office.Spot.Reason != "Moved by the office" || office.Spot.SetByUserID == nil || *office.Spot.SetByUserID != operator.UserID ||
		office.Spot.DriverReadingID != nil || office.UnitCode != "SPOT-O" {
		t.Fatalf("office spot = %+v", office.Spot)
	}
	if f.readings(w.unit.ID) != readings {
		t.Fatal("office spot wrote a GPS reading")
	}
	if spot := f.driverSpot(w); spot == nil || spot.SetBy != SpotActorOffice || spot.Label != "Office gate" {
		t.Fatalf("driver sees %+v", spot)
	}
	// The Driver can neither replace nor clear it.
	_, err = f.service.SetDriverFixedSpot(ctx, w.driver, spotRequest(22.551, 88.351, "Driver gate"))
	wantCode(t, err, "spot_set_by_office")
	_, err = f.service.ClearDriverFixedSpot(ctx, w.driver)
	wantCode(t, err, "spot_set_by_office")
	// The office can replace its own spot and clear it, with audit rows.
	set.Label = "Office gate 2"
	must(f.service.SetUnitFixedSpotByStaff(ctx, operator, w.unit.ID, set))(t)
	_, err = f.service.ClearUnitFixedSpotByStaff(ctx, operator, w.unit.ID, FixedSpotClearRequest{})
	wantCode(t, err, "invalid_reason")
	cleared := must(f.service.ClearUnitFixedSpotByStaff(ctx, operator, w.unit.ID, FixedSpotClearRequest{Reason: "Van left"}))(t)
	if cleared.Spot != nil {
		t.Fatalf("after clear = %+v", cleared)
	}
	rows := f.spotRows(w.unit.ID)
	must(f.service.ClearUnitFixedSpotByStaff(ctx, operator, w.unit.ID, FixedSpotClearRequest{Reason: "Again"}))(t)
	if f.spotRows(w.unit.ID) != rows {
		t.Fatal("clear without a spot wrote a row")
	}
	var audits []string
	f.database.Raw(`SELECT action FROM audit_logs WHERE entity_id = ? AND action LIKE 'COW_UNIT_FIXED_SPOT_%' ORDER BY created_at`, w.unit.ID).Scan(&audits)
	if len(audits) != 3 || audits[0] != auditFixedSpotSet || audits[1] != auditFixedSpotSet || audits[2] != auditFixedSpotCleared {
		t.Fatalf("audits = %v", audits)
	}
	// After an office clear the Driver may set again; the office may clear a
	// Driver spot.
	must(f.service.SetDriverFixedSpot(ctx, w.driver, spotRequest(22.551, 88.351, "Driver gate")))(t)
	must(f.service.ClearUnitFixedSpotByStaff(ctx, operator, w.unit.ID, FixedSpotClearRequest{Reason: "Wrong place"}))(t)
	if spot := f.driverSpot(w); spot != nil {
		t.Fatalf("office clear of driver spot left %+v", spot)
	}
	// Messages: the Driver hears about office spots, the office about
	// Driver spots; each names the Unit and the Driver, never staff text.
	var messages []models.OperationalEvent
	if err := f.database.Where("driver_id = ? AND event_type IN ?", w.driver.DriverID,
		[]string{"driver.fixed_spot_changed", "cow.driver_fixed_spot_changed"}).Order("id").Find(&messages).Error; err != nil {
		t.Fatal(err)
	}
	var trail []string
	for _, message := range messages {
		if message.ResourceID != w.unit.ID.String() || message.Data["unit_id"] != w.unit.ID.String() || message.Data["driver_id"] != w.driver.DriverID.String() || message.Data["reason"] != nil {
			t.Fatalf("message = %+v", message)
		}
		trail = append(trail, message.EventType+":"+message.Data["action"].(string))
	}
	if got := strings.Join(trail, ","); got != "cow.driver_fixed_spot_changed:SET,driver.fixed_spot_changed:SET,driver.fixed_spot_changed:SET,"+
		"driver.fixed_spot_changed:CLEAR,cow.driver_fixed_spot_changed:SET,driver.fixed_spot_changed:CLEAR" {
		t.Fatalf("spot messages = %s", got)
	}

	// The office needs an assigned Driver on duty.
	if err := f.database.Exec(`UPDATE cow_driver_duty_sessions SET ended_at = started_at, end_reason = 'DRIVER' WHERE id = ?`, w.shift).Error; err != nil {
		t.Fatal(err)
	}
	_, err = f.service.SetUnitFixedSpotByStaff(ctx, operator, w.unit.ID, set)
	wantCode(t, err, "driver_not_on_duty")
	bare, _ := f.unit(w.tn, "SPOT-O2")
	bare = must(f.service.AssignUnitZone(ctx, w.tn.owner, bare.ID, UnitZoneRequest{ExpectedVersion: &bare.Version, ZoneID: &w.zone.ID, OperatingMode: ModeFixed}))(t)
	_, err = f.service.SetUnitFixedSpotByStaff(ctx, operator, bare.ID, set)
	wantCode(t, err, "no_driver_assigned")
	plain, _ := f.unit(w.tn, "SPOT-O3")
	_, err = f.service.SetUnitFixedSpotByStaff(ctx, operator, plain.ID, set)
	wantCode(t, err, "unit_not_fixed")
}

// Every way a spot ends: duty end (any reason) or expiry, Driver unassign,
// Zone change, mode change, MAINTENANCE (also after it is back ACTIVE),
// retire, and a Zone edit that leaves the spot outside the circle. None of
// these writers touch the spot table.
func TestFixedSpotAutoClearPostgres(t *testing.T) {
	f := newFixture(t)
	setSpot := func(w spotWorld) {
		t.Helper()
		must(f.service.SetDriverFixedSpot(ctx, w.driver, spotRequest(22.551, 88.351, "Gate 2")))(t)
		if spots := must(CurrentFixedSpots(f.database, w.tn.cpo.ID, []uuid.UUID{w.unit.ID}, f.now()))(t); len(spots) != 1 {
			t.Fatal("spot not current after set")
		}
	}
	gone := func(stage string, w spotWorld) {
		t.Helper()
		if spots := must(CurrentFixedSpots(f.database, w.tn.cpo.ID, []uuid.UUID{w.unit.ID}, f.now()))(t); len(spots) != 0 {
			t.Fatalf("%s: spot still current: %+v", stage, spots)
		}
	}
	reload := func(w *spotWorld) { w.unit = must(f.service.GetUnit(ctx, w.tn.owner, w.unit.ID))(t) }

	// Harmless Unit edits keep the spot.
	w := f.spotWorld("AC-EDIT")
	setSpot(w)
	reload(&w)
	newCode := "AC-EDIT2"
	must(f.service.UpdateUnit(ctx, w.tn.owner, w.unit.ID, UnitRequest{ExpectedVersion: &w.unit.Version, Code: newCode,
		VehicleID: &w.unit.Vehicle.ID, ChargerID: &w.charger, BatteryCapacityKWH: ptr(60.0)}))(t)
	if spots := must(CurrentFixedSpots(f.database, w.tn.cpo.ID, []uuid.UUID{w.unit.ID}, f.now()))(t); len(spots) != 1 {
		t.Fatal("code edit cleared the spot")
	}

	w = f.spotWorld("AC-DUTY")
	setSpot(w)
	if err := f.database.Exec(`UPDATE cow_driver_duty_sessions SET ended_at = started_at, end_reason = 'STAFF', ended_by_user_id = ? WHERE id = ?`,
		w.tn.owner.UserID, w.shift).Error; err != nil {
		t.Fatal(err)
	}
	gone("duty ended", w)

	w = f.spotWorld("AC-EXPIRY")
	setSpot(w)
	f.advance(8*time.Hour + time.Minute)
	gone("duty past max end", w)

	w = f.spotWorld("AC-UNASSIGN")
	setSpot(w)
	live := must(f.service.GetUnitDriver(ctx, w.tn.owner, w.unit.ID))(t)
	must(f.service.UnassignUnitDriver(ctx, w.tn.owner, w.unit.ID, UnassignDriverRequest{AssignmentID: &live.Assignment.ID}))(t)
	f.assign(w.tn, w.unit.ID, w.driver.DriverID) // same Driver again: still a new assignment
	gone("driver unassigned", w)

	w = f.spotWorld("AC-ZONE")
	setSpot(w)
	reload(&w)
	near := must(f.service.CreateZone(ctx, w.tn.owner, zoneRequest("Near AC-ZONE", 22.551, 88.351, 1, w.tn.gst)))(t)
	f.priceZone(w.tn, near.ID, ModeFixed)
	w.unit = must(f.service.AssignUnitZone(ctx, w.tn.owner, w.unit.ID, UnitZoneRequest{ExpectedVersion: &w.unit.Version, ZoneID: &near.ID, OperatingMode: ModeFixed}))(t)
	gone("zone changed", w)
	must(f.service.AssignUnitZone(ctx, w.tn.owner, w.unit.ID, UnitZoneRequest{ExpectedVersion: &w.unit.Version, ZoneID: &w.zone.ID, OperatingMode: ModeFixed}))(t)
	gone("zone changed back", w)

	w = f.spotWorld("AC-MODE")
	setSpot(w)
	reload(&w)
	f.priceZone(w.tn, w.zone.ID, ModeRoaming)
	w.unit = must(f.service.AssignUnitZone(ctx, w.tn.owner, w.unit.ID, UnitZoneRequest{ExpectedVersion: &w.unit.Version, ZoneID: &w.zone.ID, OperatingMode: ModeRoaming}))(t)
	gone("mode ROAMING", w)
	must(f.service.AssignUnitZone(ctx, w.tn.owner, w.unit.ID, UnitZoneRequest{ExpectedVersion: &w.unit.Version, ZoneID: &w.zone.ID, OperatingMode: ModeFixed}))(t)
	gone("mode back to FIXED", w)

	w = f.spotWorld("AC-UNZONE")
	setSpot(w)
	reload(&w)
	w.unit = must(f.service.UnassignUnitZone(ctx, w.tn.owner, w.unit.ID, StatusRequest{ExpectedVersion: &w.unit.Version}))(t)
	gone("zone unassigned", w)
	must(f.service.AssignUnitZone(ctx, w.tn.owner, w.unit.ID, UnitZoneRequest{ExpectedVersion: &w.unit.Version, ZoneID: &w.zone.ID, OperatingMode: ModeFixed}))(t)
	gone("zone assigned again", w)

	w = f.spotWorld("AC-MAINT")
	setSpot(w)
	reload(&w)
	w.unit = must(f.service.SetUnitStatus(ctx, w.tn.owner, w.unit.ID, StatusRequest{ExpectedVersion: &w.unit.Version, Status: StatusMaintenance, Reason: "Tyres"}))(t)
	gone("maintenance", w)
	must(f.service.SetUnitStatus(ctx, w.tn.owner, w.unit.ID, StatusRequest{ExpectedVersion: &w.unit.Version, Status: StatusActive}))(t)
	gone("back to ACTIVE", w)

	w = f.spotWorld("AC-RETIRE")
	setSpot(w)
	reload(&w)
	must(f.service.RetireUnit(ctx, w.tn.owner, w.unit.ID, StatusRequest{ExpectedVersion: &w.unit.Version, Reason: "Sold"}))(t)
	gone("retired", w)

	w = f.spotWorld("AC-CIRCLE")
	setSpot(w)
	edit := zoneRequest(w.zone.Name, 22.60, 88.35, 2, w.tn.gst) // the circle moves about 5.5 km north
	edit.ExpectedVersion = &w.zone.Version
	must(f.service.UpdateZone(ctx, w.tn.owner, w.zone.ID, edit))(t)
	gone("zone circle moved away", w)

	// None of those writers wrote a spot row: each Unit has its one SET.
	var clears int64
	f.database.Raw(`SELECT count(*) FROM cow_unit_fixed_spots WHERE action = 'CLEAR' AND cpo_id = ANY (SELECT cpo_id FROM cow_units WHERE code LIKE 'AC-%')`).Scan(&clears)
	if clears != 0 {
		t.Fatalf("auto-clear wrote %d CLEAR rows", clears)
	}
}

func TestFixedSpotBusyPostgres(t *testing.T) {
	f := newFixture(t)
	w := f.spotWorld("SPOT-BUSY")
	must(f.service.SetDriverFixedSpot(ctx, w.driver, spotRequest(22.551, 88.351, "Gate 2")))(t)
	busy := f.startCharging(w.tn, w.unit.ID, w.zone.ID, w.charger)
	readings := f.readings(w.unit.ID)
	_, err := f.service.SetDriverFixedSpot(ctx, w.driver, spotRequest(22.552, 88.352, "Gate 3"))
	wantCode(t, err, ErrCodeUnitBusy)
	set := spotRequest(22.552, 88.352, "Office gate")
	set.Reason = "Office move"
	_, err = f.service.SetUnitFixedSpotByStaff(ctx, w.tn.owner, w.unit.ID, set)
	wantCode(t, err, ErrCodeUnitBusy)
	if f.readings(w.unit.ID) != readings {
		t.Fatal("refused set wrote a reading")
	}
	// Clear is allowed while busy.
	if cleared := must(f.service.ClearDriverFixedSpot(ctx, w.driver))(t); !cleared {
		t.Fatal("clear while busy did nothing")
	}
	busy.setSession("ACTIVE")
	_, err = f.service.SetDriverFixedSpot(ctx, w.driver, spotRequest(22.552, 88.352, "Gate 3"))
	wantCode(t, err, ErrCodeUnitBusy)
	busy.setSession("COMPLETED")
	must(f.service.SetDriverFixedSpot(ctx, w.driver, spotRequest(22.552, 88.352, "Gate 3")))(t)
}

// Each check of validFixedSpotsSQL, broken one at a time by direct SQL on a
// valid spot, must hide the spot.
func TestFixedSpotValidityChecksPostgres(t *testing.T) {
	f := newFixture(t)
	breakers := map[string]string{
		"newest row is a CLEAR": `INSERT INTO cow_unit_fixed_spots (id, cpo_id, unit_id, action, actor, driver_id, created_at)
            SELECT gen_random_uuid(), cpo_id, unit_id, 'CLEAR', 'DRIVER', driver_id, created_at + interval '1 second' FROM cow_unit_fixed_spots WHERE unit_id = $UNIT`,
		"shift ended":         `UPDATE cow_driver_duty_sessions SET ended_at = started_at, end_reason = 'DRIVER' WHERE id = $SHIFT`,
		"assignment ended":    `UPDATE cow_unit_driver_assignments SET ended_at = now() + interval '1 day', end_reason = 'DRIVER_SUSPENDED' WHERE unit_id = $UNIT`,
		"unit not ACTIVE now": `UPDATE cow_units SET status = 'MAINTENANCE', status_reason = 'x' WHERE id = $UNIT`,
		"later version left FIXED": `INSERT INTO cow_unit_history (unit_id, version, cpo_id, change, code, vehicle_id, charger_id, battery_capacity_kwh, status, zone_id, operating_mode, changed_by_user_id, changed_at)
            SELECT unit_id, version + 1, cpo_id, 'ZONE_ASSIGNED', code, vehicle_id, charger_id, battery_capacity_kwh, status, zone_id, 'ROAMING', changed_by_user_id, changed_at
            FROM cow_unit_history WHERE unit_id = $UNIT ORDER BY version DESC LIMIT 1`,
		"zone circle moved": `UPDATE cow_zones SET center_latitude = 22.60 WHERE id = $ZONE`,
	}
	for name, breaker := range breakers {
		w := f.spotWorld("SPOT-V" + randomPublicID())
		must(f.service.SetDriverFixedSpot(ctx, w.driver, spotRequest(22.551, 88.351, "Gate 2")))(t)
		sql := strings.NewReplacer("$UNIT", "'"+w.unit.ID.String()+"'", "$SHIFT", "'"+w.shift.String()+"'", "$ZONE", "'"+w.zone.ID.String()+"'").Replace(breaker)
		if err := f.database.Exec(sql).Error; err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if spots := must(CurrentFixedSpots(f.database, w.tn.cpo.ID, []uuid.UUID{w.unit.ID}, f.now()))(t); len(spots) != 0 {
			t.Fatalf("%s: spot still shown", name)
		}
	}
}

// Driver spot, office spot, Driver GPS and a Zone re-assignment racing on one
// Unit never deadlock or fail with a non-API error.
func TestFixedSpotConcurrentWritersPostgres(t *testing.T) {
	f := newFixture(t)
	w := f.spotWorld("SPOT-RACE")
	office := spotRequest(22.552, 88.352, "Office gate")
	office.Reason = "Office move"
	for round := 0; round < 10; round++ {
		var group sync.WaitGroup
		errs := make([]error, 4)
		group.Add(4)
		go func() {
			defer group.Done()
			_, errs[0] = f.service.SetDriverFixedSpot(ctx, w.driver, spotRequest(22.551, 88.351, "Gate 2"))
		}()
		go func() {
			defer group.Done()
			_, errs[1] = f.service.SetUnitFixedSpotByStaff(ctx, w.tn.owner, w.unit.ID, office)
		}()
		go func() {
			defer group.Done()
			_, errs[2] = f.service.RecordDriverUnitTelemetry(ctx, w.driver, DriverTelemetryRequest{TelemetryRequest: position(22.5511, 88.3511)})
		}()
		go func() {
			defer group.Done()
			_, errs[3] = f.service.ClearUnitFixedSpotByStaff(ctx, w.tn.owner, w.unit.ID, FixedSpotClearRequest{Reason: "Office clear"})
		}()
		group.Wait()
		for i, err := range errs {
			if got := code(err); err != nil && (strings.HasPrefix(got, "non-api") || got == "internal_error") {
				t.Fatalf("round %d writer %d: %v", round, i, err)
			}
		}
	}
}
