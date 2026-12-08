package cowfleet

import (
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// busyCharging is one CoW Zone start intent on a charger and, optionally, the
// session it became. Status changes go through setIntent / setSession.
type busyCharging struct {
	f         *fixture
	intentID  uuid.UUID
	sessionID uuid.UUID
}

// startCharging inserts an unmaterialised COW_ZONE start intent (REQUESTED)
// on the charger's connector for the Unit. The Unit's Zone must have a FIXED
// price sheet.
func (f *fixture) startCharging(tn tenant, unitID, zoneID, chargerID uuid.UUID) *busyCharging {
	f.t.Helper()
	now := time.Now().UTC()
	customer := models.Customer{ID: uuid.New(), CPOID: tn.cpo.ID, Email: "busy-" + uuid.NewString() + "@example.com", PasswordHash: "not-used",
		FullName: "Busy customer", IsVerified: true, PasswordChangedAt: now, Status: "ACTIVE", CreatedAt: now, UpdatedAt: now}
	if err := f.database.Create(&customer).Error; err != nil {
		f.t.Fatalf("create customer: %v", err)
	}
	wallet := models.Wallet{ID: uuid.New(), CPOID: tn.cpo.ID, CustomerID: customer.ID, Balance: decimal.RequireFromString("1000.00"), Currency: "INR", CreatedAt: now, UpdatedAt: now}
	if err := f.database.Create(&wallet).Error; err != nil {
		f.t.Fatalf("create wallet: %v", err)
	}
	var sheet struct {
		ID                 uuid.UUID
		LatestPriceVersion int64
	}
	if err := f.database.Raw(`SELECT id, latest_price_version FROM cow_zone_price_sheets WHERE cpo_id = ? AND zone_id = ? AND channel = 'FIXED' LIMIT 1`,
		tn.cpo.ID, zoneID).Scan(&sheet).Error; err != nil || sheet.ID == uuid.Nil {
		f.t.Fatalf("load FIXED price sheet: %v", err)
	}
	var connector struct{ ID uuid.UUID }
	if err := f.database.Raw(`SELECT id FROM connectors WHERE charger_id = ? ORDER BY connector_number LIMIT 1`, chargerID).Scan(&connector).Error; err != nil || connector.ID == uuid.Nil {
		f.t.Fatalf("load connector: %v", err)
	}
	connectorID := connector.ID
	busy := &busyCharging{f: f, intentID: uuid.New()}
	if err := f.database.Exec(`INSERT INTO charging_start_intents (id, cpo_id, customer_id, charger_id, connector_id, wallet_id, status,
            credential_hash, credential_expires_at, command_expires_at, energy_limit_wh, max_duration_seconds, tariff_snapshot, tax_snapshot, created_at, updated_at,
            charging_site_kind, cow_unit_id, cow_zone_id, cow_zone_version, cow_price_sheet_id, cow_price_version, service_location_snapshot)
        VALUES (?, ?, ?, ?, ?, ?, 'REQUESTED', ?, ?, ?, 0, 0, '{}', '{}', ?, ?, 'COW_ZONE', ?, ?, 1, ?, ?, '{}')`,
		busy.intentID, tn.cpo.ID, customer.ID, chargerID, connectorID, wallet.ID, uuid.NewString()+uuid.NewString()[:28],
		now.Add(time.Minute), now.Add(time.Minute), now, now, unitID, zoneID, sheet.ID, sheet.LatestPriceVersion).Error; err != nil {
		f.t.Fatalf("create start intent: %v", err)
	}
	busy.sessionID = uuid.New()
	return busy
}

func (b *busyCharging) setIntent(status string) {
	b.f.t.Helper()
	if err := b.f.database.Exec(`UPDATE charging_start_intents SET status = ? WHERE id = ?`, status, b.intentID).Error; err != nil {
		b.f.t.Fatalf("set intent %s: %v", status, err)
	}
}

// materialise turns the intent into a session with the given status (the
// intent becomes ACTUALLY_STARTED). Later calls only change the session.
func (b *busyCharging) setSession(status string) {
	b.f.t.Helper()
	var exists bool
	if err := b.f.database.Raw(`SELECT EXISTS (SELECT 1 FROM charging_sessions WHERE id = ?)`, b.sessionID).Scan(&exists).Error; err != nil {
		b.f.t.Fatal(err)
	}
	if !exists {
		now := time.Now().UTC()
		if err := b.f.database.Exec(`INSERT INTO charging_sessions (id, cpo_id, start_intent_id, transaction_id, customer_id, charger_id, connector_id,
                start_time, meter_start_wh, status, tariff_snapshot, tax_snapshot, created_at, updated_at)
            SELECT ?, cpo_id, id, ?, customer_id, charger_id, connector_id, ?, 0, ?, '{}', '{}', ?, ? FROM charging_start_intents WHERE id = ?`,
			b.sessionID, now.UnixNano(), now, status, now, now, b.intentID).Error; err != nil {
			b.f.t.Fatalf("create session: %v", err)
		}
		if err := b.f.database.Exec(`UPDATE charging_start_intents SET status = 'ACTUALLY_STARTED', materialized_session_id = ? WHERE id = ?`,
			b.sessionID, b.intentID).Error; err != nil {
			b.f.t.Fatalf("materialise intent: %v", err)
		}
		return
	}
	end := any(nil)
	if status == "COMPLETED" || status == "FAILED" {
		end = time.Now().UTC()
	}
	if err := b.f.database.Exec(`UPDATE charging_sessions SET status = ?, end_time = ? WHERE id = ?`, status, end, b.sessionID).Error; err != nil {
		b.f.t.Fatalf("set session %s: %v", status, err)
	}
}

func (f *fixture) unitVersionAndHistory(unitID uuid.UUID) (int64, int64) {
	f.t.Helper()
	var version, history int64
	if err := f.database.Raw(`SELECT version FROM cow_units WHERE id = ?`, unitID).Scan(&version).Error; err != nil {
		f.t.Fatal(err)
	}
	if err := f.database.Raw(`SELECT count(*) FROM cow_unit_history WHERE unit_id = ?`, unitID).Scan(&history).Error; err != nil {
		f.t.Fatal(err)
	}
	return version, history
}

// wantUnitBusyView checks that the single-charger guard (requireChargerIdle)
// and the batched view query (busyChargerIDs) agree on the charger, and that
// GetUnit and ListUnits show busy and allowed_actions to match.
func (f *fixture) wantUnitBusyView(stage string, tn tenant, unitID, chargerID uuid.UUID, wantBusy bool, wantActions string) {
	f.t.Helper()
	guardBusy := code(requireChargerIdle(f.database, tn.cpo.ID, chargerID)) == ErrCodeUnitBusy
	batch, err := busyChargerIDs(f.database, tn.cpo.ID, []uuid.UUID{chargerID, uuid.New()})
	if err != nil {
		f.t.Fatalf("%s: busyChargerIDs: %v", stage, err)
	}
	if guardBusy != batch[chargerID] {
		f.t.Fatalf("%s: guard busy=%v, batched busy=%v: the two queries disagree", stage, guardBusy, batch[chargerID])
	}
	if len(batch) > 1 {
		f.t.Fatalf("%s: batched query returned unknown chargers: %v", stage, batch)
	}
	view := must(f.service.GetUnit(ctx, tn.owner, unitID))(f.t)
	var listed *UnitView
	page := must(f.service.ListUnits(ctx, tn.owner, UnitFilter{Limit: 100}))(f.t)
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

// TestUnitBusyRefusesUnitChangesPostgres covers ADR 0018 rule 2: while the
// Unit's charger has an unfinished session every Unit edit, Zone or mode
// change, Zone unassignment, MAINTENANCE and retire answer 409 unit_busy and
// change nothing; MAINTENANCE -> ACTIVE still works; an idle on-duty Driver
// never blocks.
func TestUnitBusyRefusesUnitChangesPostgres(t *testing.T) {
	f := newFixture(t)
	tn := f.tenant(true)
	zoneA := must(f.service.CreateZone(ctx, tn.owner, zoneRequest("Busy A", 22.58, 88.41, 5, tn.gst)))(t)
	zoneB := must(f.service.CreateZone(ctx, tn.owner, zoneRequest("Busy B", 22.70, 88.50, 3, tn.gst)))(t)
	f.priceZone(tn, zoneA.ID, ModeFixed, ModeRoaming)
	f.priceZone(tn, zoneB.ID, ModeFixed)
	unit, charger := f.unit(tn, "BUSY-01")

	// Idle Unit with an assigned, on-duty Driver: every change works.
	driver, _ := f.onDutyDriver(tn)
	assignment := f.assign(tn, unit.ID, driver.DriverID)
	unit = must(f.service.AssignUnitZone(ctx, tn.owner, unit.ID, UnitZoneRequest{ZoneID: &zoneB.ID, OperatingMode: ModeFixed, ExpectedVersion: &unit.Version}))(t)
	unit = must(f.service.AssignUnitZone(ctx, tn.owner, unit.ID, UnitZoneRequest{ZoneID: &zoneA.ID, OperatingMode: ModeFixed, ExpectedVersion: &unit.Version}))(t)
	vehicle := unit.Vehicle.ID
	unit = must(f.service.UpdateUnit(ctx, tn.owner, unit.ID, UnitRequest{Code: "BUSY-02", VehicleID: &vehicle, ChargerID: &charger,
		BatteryCapacityKWH: ptr(60.0), ExpectedVersion: &unit.Version}))(t)

	f.wantUnitBusyView("idle", tn, unit.ID, charger, false, "UPDATE,SET_MAINTENANCE,RETIRE,ASSIGN_ZONE,UNASSIGN_ZONE")
	busy := f.startCharging(tn, unit.ID, zoneA.ID, charger)
	otherVehicle := f.vehicle(tn, "WBBUSY9")
	otherCharger := f.charger(tn.cpo.ID)
	version, history := f.unitVersionAndHistory(unit.ID)
	refused := map[string]func() error{
		"edit code": func() error {
			_, err := f.service.UpdateUnit(ctx, tn.owner, unit.ID, UnitRequest{Code: "BUSY-03", VehicleID: &vehicle, ChargerID: &charger, BatteryCapacityKWH: ptr(60.0), ExpectedVersion: &version})
			return err
		},
		"edit battery": func() error {
			_, err := f.service.UpdateUnit(ctx, tn.owner, unit.ID, UnitRequest{Code: "BUSY-02", VehicleID: &vehicle, ChargerID: &charger, BatteryCapacityKWH: ptr(70.0), ExpectedVersion: &version})
			return err
		},
		"swap van": func() error {
			_, err := f.service.UpdateUnit(ctx, tn.owner, unit.ID, UnitRequest{Code: "BUSY-02", VehicleID: &otherVehicle.ID, ChargerID: &charger, BatteryCapacityKWH: ptr(60.0), ExpectedVersion: &version})
			return err
		},
		"swap charger": func() error {
			_, err := f.service.UpdateUnit(ctx, tn.owner, unit.ID, UnitRequest{Code: "BUSY-02", VehicleID: &vehicle, ChargerID: &otherCharger, BatteryCapacityKWH: ptr(60.0), ExpectedVersion: &version})
			return err
		},
		"change zone": func() error {
			_, err := f.service.AssignUnitZone(ctx, tn.owner, unit.ID, UnitZoneRequest{ZoneID: &zoneB.ID, OperatingMode: ModeFixed, ExpectedVersion: &version})
			return err
		},
		"change mode": func() error {
			_, err := f.service.AssignUnitZone(ctx, tn.owner, unit.ID, UnitZoneRequest{ZoneID: &zoneA.ID, OperatingMode: ModeRoaming, ExpectedVersion: &version})
			return err
		},
		"unassign zone": func() error {
			_, err := f.service.UnassignUnitZone(ctx, tn.owner, unit.ID, StatusRequest{ExpectedVersion: &version})
			return err
		},
		"maintenance": func() error {
			_, err := f.service.SetUnitStatus(ctx, tn.owner, unit.ID, StatusRequest{Status: StatusMaintenance, Reason: "Tyre", ExpectedVersion: &version})
			return err
		},
		"retire": func() error {
			_, err := f.service.RetireUnit(ctx, tn.owner, unit.ID, StatusRequest{Reason: "Sold", ExpectedVersion: &version})
			return err
		},
	}
	check := func(stage string) {
		t.Helper()
		for name, call := range refused {
			if got := code(call()); got != ErrCodeUnitBusy {
				t.Fatalf("%s: %s error code = %q, want %q", stage, name, got, ErrCodeUnitBusy)
			}
		}
		if v, h := f.unitVersionAndHistory(unit.ID); v != version || h != history {
			t.Fatalf("%s: refused changes wrote: version %d->%d, history %d->%d", stage, version, v, history, h)
		}
		f.wantUnitBusyView(stage, tn, unit.ID, charger, true, "")
	}
	check("intent REQUESTED")
	for _, status := range []string{"ACCEPTED_FOR_DELIVERY", "PROTOCOL_ACKNOWLEDGED", "RECONCILIATION_REQUIRED"} {
		busy.setIntent(status)
		check("intent " + status)
	}
	busy.setIntent("REQUESTED")
	for _, status := range []string{"ACTIVE", "STOP_PENDING", "RECONCILIATION_REQUIRED", "START_PENDING"} {
		busy.setSession(status)
		check("session " + status)
	}
	if deploymentMode(t, f.database, charger) != DeploymentMobile || deploymentMode(t, f.database, otherCharger) != DeploymentFixed {
		t.Fatal("refused swap changed charger deployment modes")
	}

	// The Driver can still be unassigned and reassigned while busy (not rule 2).
	must(f.service.UnassignUnitDriver(ctx, tn.owner, unit.ID, UnassignDriverRequest{AssignmentID: &assignment.ID}))(t)
	f.assign(tn, unit.ID, driver.DriverID)
	version, history = f.unitVersionAndHistory(unit.ID)

	// Finished: COMPLETED frees the Unit.
	busy.setSession("COMPLETED")
	// An intent that already became a session never counts on its own, even
	// in a busy intent status: the session decides.
	busy.setIntent("RECONCILIATION_REQUIRED")
	f.wantUnitBusyView("materialised intent", tn, unit.ID, charger, false, "UPDATE,SET_MAINTENANCE,RETIRE,ASSIGN_ZONE,UNASSIGN_ZONE")
	busy.setIntent("ACTUALLY_STARTED")
	f.wantUnitBusyView("session COMPLETED", tn, unit.ID, charger, false, "UPDATE,SET_MAINTENANCE,RETIRE,ASSIGN_ZONE,UNASSIGN_ZONE")
	unit = must(f.service.SetUnitStatus(ctx, tn.owner, unit.ID, StatusRequest{Status: StatusMaintenance, Reason: "Tyre", ExpectedVersion: &version}))(t)
	if unit.Busy || strings.Join(unit.AllowedActions, ",") != "UPDATE,SET_ACTIVE,RETIRE,UNASSIGN_ZONE" {
		t.Fatalf("idle MAINTENANCE write response: busy=%v actions=%v", unit.Busy, unit.AllowedActions)
	}

	// MAINTENANCE -> ACTIVE is allowed while busy; the way back to MAINTENANCE is not.
	second := f.startCharging(tn, unit.ID, zoneA.ID, charger)
	second.setSession("ACTIVE")
	f.wantUnitBusyView("MAINTENANCE busy", tn, unit.ID, charger, true, "SET_ACTIVE")
	unit = must(f.service.SetUnitStatus(ctx, tn.owner, unit.ID, StatusRequest{Status: StatusActive, ExpectedVersion: &unit.Version}))(t)
	if !unit.Busy || len(unit.AllowedActions) != 0 {
		t.Fatalf("busy ACTIVE write response: busy=%v actions=%v", unit.Busy, unit.AllowedActions)
	}
	_, err := f.service.SetUnitStatus(ctx, tn.owner, unit.ID, StatusRequest{Status: StatusMaintenance, Reason: "Tyre", ExpectedVersion: &unit.Version})
	wantCode(t, err, ErrCodeUnitBusy)

	// FAILED is finished too: retire then works.
	second.setSession("FAILED")
	f.wantUnitBusyView("session FAILED", tn, unit.ID, charger, false, "UPDATE,SET_MAINTENANCE,RETIRE,ASSIGN_ZONE,UNASSIGN_ZONE")
	retired := must(f.service.RetireUnit(ctx, tn.owner, unit.ID, StatusRequest{Reason: "Sold", ExpectedVersion: &unit.Version}))(t)
	if retired.Status != StatusRetired || retired.Busy || len(retired.AllowedActions) != 0 {
		t.Fatalf("retired unit = %+v", retired)
	}

	// The charger moves to a new Unit and charges there: the new Unit is busy,
	// the retired one never is.
	van := f.vehicle(tn, "WBBUSYNEW")
	successor := must(f.service.CreateUnit(ctx, tn.owner, UnitRequest{Code: "BUSY-NEW", VehicleID: &van.ID, ChargerID: &charger, BatteryCapacityKWH: ptr(60.0)}))(t)
	f.startCharging(tn, successor.ID, zoneA.ID, charger).setSession("ACTIVE")
	f.wantUnitBusyView("successor busy", tn, successor.ID, charger, true, "")
	if view := must(f.service.GetUnit(ctx, tn.owner, unit.ID))(t); view.Busy || len(view.AllowedActions) != 0 {
		t.Fatalf("retired unit shows busy=%v actions=%v", view.Busy, view.AllowedActions)
	}
}

// TestUnitBusyChecksSwapTargetAndTenantPostgres: a swap to a charger that
// still has an unfinished session is refused, terminal intents do not count,
// and another CPO's sessions never make a Unit busy.
func TestUnitBusyChecksSwapTargetAndTenantPostgres(t *testing.T) {
	f := newFixture(t)
	tn := f.tenant(true)
	zone := must(f.service.CreateZone(ctx, tn.owner, zoneRequest("Swap", 22.58, 88.41, 5, tn.gst)))(t)
	f.priceZone(tn, zone.ID, ModeFixed)
	donor, donorCharger := f.unit(tn, "DONOR-1")
	donor = must(f.service.AssignUnitZone(ctx, tn.owner, donor.ID, UnitZoneRequest{ZoneID: &zone.ID, OperatingMode: ModeFixed, ExpectedVersion: &donor.Version}))(t)
	stuck := f.startCharging(tn, donor.ID, zone.ID, donorCharger)
	stuck.setSession("RECONCILIATION_REQUIRED")
	// Leave a stuck session on a charger that is no longer in any Unit (data
	// that predates this rule): finish it, swap the charger out of the donor,
	// then put the session back to RECONCILIATION_REQUIRED.
	stuck.setSession("COMPLETED")
	spare := f.charger(tn.cpo.ID)
	donor = must(f.service.UpdateUnit(ctx, tn.owner, donor.ID, UnitRequest{Code: "DONOR-1", VehicleID: &donor.Vehicle.ID, ChargerID: &spare,
		BatteryCapacityKWH: ptr(60.0), ExpectedVersion: &donor.Version}))(t)
	stuck.setSession("RECONCILIATION_REQUIRED")

	unit, charger := f.unit(tn, "TAKER-1")
	// A busy charger that is not the Unit's never marks the Unit busy (Q4:
	// UPDATE stays listed; the swap itself answers 409).
	f.wantUnitBusyView("swap target busy", tn, unit.ID, charger, false, "UPDATE,SET_MAINTENANCE,RETIRE,ASSIGN_ZONE")
	_, err := f.service.UpdateUnit(ctx, tn.owner, unit.ID, UnitRequest{Code: "TAKER-1", VehicleID: &unit.Vehicle.ID, ChargerID: &donorCharger,
		BatteryCapacityKWH: ptr(60.0), ExpectedVersion: &unit.Version})
	wantCode(t, err, ErrCodeUnitBusy)
	if deploymentMode(t, f.database, charger) != DeploymentMobile || deploymentMode(t, f.database, donorCharger) != DeploymentFixed {
		t.Fatal("refused swap changed charger deployment modes")
	}

	// Terminal intents (never became a session) do not count.
	unit = must(f.service.AssignUnitZone(ctx, tn.owner, unit.ID, UnitZoneRequest{ZoneID: &zone.ID, OperatingMode: ModeFixed, ExpectedVersion: &unit.Version}))(t)
	for _, status := range []string{"REJECTED", "EXPIRED"} {
		attempt := f.startCharging(tn, unit.ID, zone.ID, charger)
		attempt.setIntent(status)
	}
	f.wantUnitBusyView("terminal intents", tn, unit.ID, charger, false, "UPDATE,SET_MAINTENANCE,RETIRE,ASSIGN_ZONE,UNASSIGN_ZONE")
	unit = must(f.service.UnassignUnitZone(ctx, tn.owner, unit.ID, StatusRequest{ExpectedVersion: &unit.Version}))(t)

	// Another CPO's busy Unit never blocks this one, and the other way round.
	other := f.tenant(true)
	otherZone := must(f.service.CreateZone(ctx, other.owner, zoneRequest("Other", 22.58, 88.41, 5, other.gst)))(t)
	f.priceZone(other, otherZone.ID, ModeFixed)
	otherUnit, otherCharger := f.unit(other, "OTHER-1")
	otherUnit = must(f.service.AssignUnitZone(ctx, other.owner, otherUnit.ID, UnitZoneRequest{ZoneID: &otherZone.ID, OperatingMode: ModeFixed, ExpectedVersion: &otherUnit.Version}))(t)
	f.startCharging(other, otherUnit.ID, otherZone.ID, otherCharger).setSession("ACTIVE")
	f.wantUnitBusyView("other CPO busy", tn, unit.ID, charger, false, "UPDATE,SET_MAINTENANCE,RETIRE,ASSIGN_ZONE")
	f.wantUnitBusyView("own busy", other, otherUnit.ID, otherCharger, true, "")
	f.startCharging(other, otherUnit.ID, otherZone.ID, otherCharger) // an open intent too
	for name, cpoID := range map[string]uuid.UUID{"other": tn.cpo.ID, "own": other.cpo.ID} {
		batch, err := busyChargerIDs(f.database, cpoID, []uuid.UUID{otherCharger})
		if err != nil || batch[otherCharger] != (name == "own") || len(batch) > 1 {
			t.Fatalf("batched query, %s CPO: %v %v", name, batch, err)
		}
		if guard := code(requireChargerIdle(f.database, cpoID, otherCharger)) == ErrCodeUnitBusy; guard != (name == "own") {
			t.Fatalf("guard, %s CPO: busy=%v", name, guard)
		}
	}
	must(f.service.RetireUnit(ctx, tn.owner, unit.ID, StatusRequest{Reason: "Sold", ExpectedVersion: &unit.Version}))(t)
	_, err = f.service.RetireUnit(ctx, other.owner, otherUnit.ID, StatusRequest{Reason: "Sold", ExpectedVersion: &otherUnit.Version})
	wantCode(t, err, ErrCodeUnitBusy)
}
