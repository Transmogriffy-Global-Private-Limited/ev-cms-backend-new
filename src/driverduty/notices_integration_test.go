package driverduty

import (
	"context"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
	"github.com/google/uuid"
)

// The duty-limit worker warns 15 minutes before the shift limit (once) and
// reminds the Driver and the office about a van charge or location 30
// minutes old, every 30 minutes, counted from the later of the reading and
// the shift start.
func TestDutyNoticesPostgres(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	tenant := f.tenant()
	driver := f.driver(tenant)
	idle := f.driver(tenant)
	f.activate(tenant, driver)
	f.activate(tenant, idle)
	fleet := cowfleet.NewService(f.database)
	vehicle := must(fleet.CreateVehicle(ctx, tenant.owner, cowfleet.VehicleRequest{RegistrationNumber: "WB" + uuid.NewString()[:8], Make: "Tata", Model: "Ace EV"}))(t)
	charger := uuid.New()
	if err := f.database.Exec(`INSERT INTO chargers (id, cpo_id, charger_id, ocpp_identity, status, charger_name, max_power_kw) VALUES (?, ?, ?, ?, 'INACTIVE', 'Van charger', 30)`,
		charger, tenant.cpo.ID, testsupport.ChargerPublicID(), "OCPP-"+charger.String()).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.database.Exec(`INSERT INTO connectors (cpo_id, charger_id, connector_number, connector_type) VALUES (?, ?, 1, 'CCS2')`, tenant.cpo.ID, charger).Error; err != nil {
		t.Fatal(err)
	}
	capacity := 60.0
	unit := must(fleet.CreateUnit(ctx, tenant.owner, cowfleet.UnitRequest{Code: "COW-STALE", VehicleID: &vehicle.ID, ChargerID: &charger, BatteryCapacityKWH: &capacity}))(t)
	must(fleet.AssignUnitDriver(ctx, tenant.owner, unit.ID, cowfleet.AssignDriverRequest{DriverID: &driver.DriverID}))(t)
	before := len(f.driverEvents(driver.DriverID))
	shift := must(f.service.StartOwnDuty(ctx, driver))(t)
	must(f.service.StartOwnDuty(ctx, idle))(t) // on duty with no van: never reminded
	sweep := func() {
		t.Helper()
		if _, err := f.service.SweepNotices(ctx); err != nil {
			t.Fatal(err)
		}
	}
	since := func() []models.OperationalEvent {
		t.Helper()
		return f.driverEvents(driver.DriverID)[before+1:] // after the shift-start office message
	}

	f.advance(29 * time.Minute)
	sweep()
	if got := eventTypes(since()); got != "" {
		t.Fatalf("at 29 min = %s", got)
	}
	f.advance(2 * time.Minute) // 31
	sweep()
	sweep()
	want := "driver.charge_reminder,cow.unit_reading_stale,driver.location_reminder,cow.unit_reading_stale"
	got := since()
	if eventTypes(got) != want {
		t.Fatalf("at 31 min = %s", eventTypes(got))
	}
	if got[0].ResourceID != unit.ID.String() || got[0].Data["last_observed_at"] != nil || got[1].Data["reading"] != "BATTERY" || got[3].Data["reading"] != "POSITION" {
		t.Fatalf("reminders = %+v", got)
	}
	if events := f.driverEvents(idle.DriverID); len(events) != 1 || events[0].EventType != "cow.driver_duty_changed" {
		t.Fatalf("idle Driver got %s", eventTypes(events))
	}

	// A battery reading at 40 moves only the charge clock.
	f.advance(9 * time.Minute) // 40
	reading := f.now()
	if err := f.database.Exec(`INSERT INTO cow_unit_telemetry (id, cpo_id, unit_id, source, recorded_by_user_id, observed_at, recorded_at,
            battery_percent, battery_kwh, battery_capacity_kwh) VALUES (?, ?, ?, 'MANUAL_OPERATOR', ?, ?, ?, 80, 48, 60)`,
		uuid.New(), tenant.cpo.ID, unit.ID, tenant.owner.UserID, reading, reading).Error; err != nil {
		t.Fatal(err)
	}
	f.advance(21 * time.Minute) // 61
	sweep()
	if got := eventTypes(since()[4:]); got != "driver.location_reminder,cow.unit_reading_stale" {
		t.Fatalf("at 61 min = %s", got)
	}
	f.advance(10 * time.Minute) // 71
	sweep()
	got = since()[6:]
	if eventTypes(got) != "driver.charge_reminder,cow.unit_reading_stale" || got[0].Data["last_observed_at"] != reading.UTC().Format(time.RFC3339) {
		t.Fatalf("at 71 min = %+v", got)
	}

	// Shift-end warning once, 15 minutes before the limit; nothing after the end.
	if err := f.database.Exec(`UPDATE cow_driver_duty_sessions SET max_end_at = ? WHERE id = ?`, f.now().Add(14*time.Minute), shift.Duty.ID).Error; err != nil {
		t.Fatal(err)
	}
	sweep()
	sweep()
	got = since()[8:]
	if eventTypes(got) != "driver.duty_ending_soon" || got[0].ResourceID != shift.Duty.ID.String() {
		t.Fatalf("warning = %s", eventTypes(got))
	}
	if row := f.session(shift.Duty.ID); row.ID != shift.Duty.ID {
		t.Fatal("session")
	}
	f.advance(45 * time.Minute)
	if _, err := f.service.SweepDuty(ctx); err != nil {
		t.Fatal(err)
	}
	sweep()
	if got := eventTypes(since()[9:]); got != "driver.duty_ended" {
		t.Fatalf("after the end = %s", got)
	}

	// Without a notifier the pass sends nothing.
	if counts, err := NewService(f.database).SweepNotices(ctx); err != nil || counts != (NoticeCounts{}) {
		t.Fatalf("no notifier = %+v %v", counts, err)
	}
}
