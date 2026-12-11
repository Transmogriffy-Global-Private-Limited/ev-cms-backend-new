package driverduty

import (
	"context"
	"testing"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
	"github.com/google/uuid"
)

// Suspending a Driver on the roster ends their Unit assignment as
// DRIVER_SUSPENDED in the same transaction; reinstating does not bring it back.
func TestSuspendEndsUnitAssignmentPostgres(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	tenant := f.tenant()
	driver := f.driver(tenant)
	f.activate(tenant, driver)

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
	unit := must(fleet.CreateUnit(ctx, tenant.owner, cowfleet.UnitRequest{Code: "COW-SUSP", VehicleID: &vehicle.ID, ChargerID: &charger, BatteryCapacityKWH: &capacity}))(t)
	assigned := must(fleet.AssignUnitDriver(ctx, tenant.owner, unit.ID, cowfleet.AssignDriverRequest{DriverID: &driver.DriverID}))(t)
	if assigned.Assignment == nil {
		t.Fatal("not assigned")
	}

	detail := must(f.service.SuspendDriver(ctx, tenant.owner, driver.DriverID, StaffActionRequest{ExpectedVersion: version(1), Reason: "Late documents"}))(t)
	if detail.Status != StatusSuspended {
		t.Fatalf("suspended = %+v", detail)
	}
	current := must(fleet.GetUnitDriver(ctx, tenant.owner, unit.ID))(t)
	if current.Assignment != nil {
		t.Fatalf("suspended driver still on the unit: %+v", current.Assignment)
	}
	history := must(fleet.ListUnitDriverHistory(ctx, tenant.owner, unit.ID, cowfleet.AssignmentHistoryFilter{}))(t)
	if len(history.Items) != 1 || history.Items[0].EndReason == nil || *history.Items[0].EndReason != cowfleet.EndDriverSuspended ||
		history.Items[0].EndedByUserID == nil || *history.Items[0].EndedByUserID != tenant.owner.UserID {
		t.Fatalf("history = %+v", history.Items)
	}
	must(f.service.ReinstateDriver(ctx, tenant.owner, driver.DriverID, StaffActionRequest{ExpectedVersion: version(detail.Version)}))(t)
	if again := must(fleet.GetUnitDriver(ctx, tenant.owner, unit.ID))(t); again.Assignment != nil {
		t.Fatalf("reinstate restored the assignment: %+v", again.Assignment)
	}
}
