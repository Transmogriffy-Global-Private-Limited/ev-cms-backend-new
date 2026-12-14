package driverduty

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
	"github.com/google/uuid"
)

func (f *fixture) driverEvents(driverID uuid.UUID) []models.OperationalEvent {
	f.t.Helper()
	var events []models.OperationalEvent
	if err := f.database.Where("driver_id = ?", driverID).Order("id").Find(&events).Error; err != nil {
		f.t.Fatal(err)
	}
	return events
}

func eventTypes(events []models.OperationalEvent) string {
	names := make([]string, 0, len(events))
	for _, event := range events {
		names = append(names, event.EventType)
	}
	return strings.Join(names, ",")
}

// Staff, Driver and worker actions publish their messages in the same
// transaction; customers of the same CPO never see them.
func TestDriverAndOfficeMessagesPostgres(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	events := operationalrealtime.New(f.database, config.Platform{EventRetention: time.Hour})
	tenant := f.tenant()
	driver := f.driver(tenant)
	f.activate(tenant, driver)
	fleet := cowfleet.NewService(f.database).WithNotifier(notify.New(events))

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
	unit := must(fleet.CreateUnit(ctx, tenant.owner, cowfleet.UnitRequest{Code: "COW-NOTE", VehicleID: &vehicle.ID, ChargerID: &charger, BatteryCapacityKWH: &capacity}))(t)
	must(fleet.AssignUnitDriver(ctx, tenant.owner, unit.ID, cowfleet.AssignDriverRequest{DriverID: &driver.DriverID}))(t)
	unit = must(fleet.SetUnitStatus(ctx, tenant.owner, unit.ID, cowfleet.StatusRequest{ExpectedVersion: &unit.Version, Status: cowfleet.StatusMaintenance, Reason: "Tyre check"}))(t)

	shift := must(f.service.StartOwnDuty(ctx, driver))(t)
	must(f.service.EndDriverDuty(ctx, tenant.owner, driver.DriverID, StaffActionRequest{ExpectedVersion: version(2), Reason: "Private note"}))(t)
	detail := must(f.service.SetDriverModeSwitch(ctx, tenant.owner, driver.DriverID, ModeSwitchRequest{ExpectedVersion: version(3), Allowed: new(bool), Reason: "Office decides"}))(t)
	detail = must(f.service.SuspendDriver(ctx, tenant.owner, driver.DriverID, StaffActionRequest{ExpectedVersion: version(detail.Version), Reason: "Late documents"}))(t)
	must(f.service.ReinstateDriver(ctx, tenant.owner, driver.DriverID, StaffActionRequest{ExpectedVersion: version(detail.Version)}))(t)
	second := must(f.service.StartOwnDuty(ctx, driver))(t)
	f.advance(9 * time.Hour)
	if ended, err := f.service.SweepDuty(ctx); err != nil || ended < 1 { // the shared test database may hold other open shifts
		t.Fatalf("sweep = %d, %v", ended, err)
	}

	got := f.driverEvents(driver.DriverID)
	want := "driver.unit_assigned,driver.unit_changed,cow.driver_duty_changed,driver.duty_ended,driver.mode_switch_changed," +
		"driver.account_suspended,driver.account_reinstated,cow.driver_duty_changed,driver.duty_ended"
	if eventTypes(got) != want {
		t.Fatalf("events = %s", eventTypes(got))
	}
	for _, event := range got {
		if event.CPOID != tenant.cpo.ID || event.CustomerID != nil || event.Data["driver_id"] != driver.DriverID.String() {
			t.Fatalf("scope = %+v", event)
		}
		for _, value := range event.Data {
			if text, ok := value.(string); ok && (strings.Contains(text, "Private note") || strings.Contains(text, "Late documents") || strings.Contains(text, "Tyre check")) {
				t.Fatalf("staff text leaked into %s: %+v", event.EventType, event.Data)
			}
		}
	}
	if got[1].Data["change"] != cowfleet.UnitChangeStatus || got[1].Data["status"] != cowfleet.StatusMaintenance || got[1].ResourceID != unit.ID.String() {
		t.Fatalf("unit changed = %+v", got[1])
	}
	if got[2].Data["state"] != "STARTED" || got[2].ResourceID != shift.Duty.ID.String() {
		t.Fatalf("duty started = %+v", got[2])
	}
	if got[3].Data["end_reason"] != EndStaff || got[3].ResourceType != notify.ResourceDutySession {
		t.Fatalf("staff end = %+v", got[3])
	}
	if got[4].Data["mode_switch_allowed"] != false {
		t.Fatalf("mode switch = %+v", got[4])
	}
	if got[5].Data["shift_ended"] != false || got[5].Data["unit_removed"] != true {
		t.Fatalf("suspended = %+v", got[5])
	}
	if got[8].Data["end_reason"] != EndMaxDuration || got[8].ResourceID != second.Duty.ID.String() {
		t.Fatalf("worker end = %+v", got[8])
	}
	if push, ok := notify.StreamPush(got[8]); !ok || push.Body != "Your shift reached its time limit." {
		t.Fatalf("push copy = %+v", push)
	}

	// Customers of the same CPO see none of it.
	page, err := events.ListCustomer(ctx, tenant.cpo.ID, uuid.New(), 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range page.Events {
		if strings.HasPrefix(event.EventType, "driver.") || strings.HasPrefix(event.EventType, "cow.") {
			t.Fatalf("customer feed got %s", event.EventType)
		}
	}
	// The office feed sees every one of them.
	office, err := events.ListCPO(ctx, tenant.cpo.ID, 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	if len(office.Events) != len(got) {
		t.Fatalf("office feed = %d events, want %d", len(office.Events), len(got))
	}
}
