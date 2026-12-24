package cowfleet

import (
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/google/uuid"
)

// onDutyDriver inserts an ACTIVE Driver account, an APPROVED application, an
// ACTIVE roster row and an open duty shift that ends 8 hours after the
// fixture clock.
func (f *fixture) onDutyDriver(tn tenant) (driverauth.Principal, uuid.UUID) {
	f.t.Helper()
	now := f.now()
	id, applicationID, sessionID := uuid.New(), uuid.New(), uuid.New()
	steps := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO cow_driver_accounts (id, cpo_id, email, password_hash, full_name, status, password_changed_at, created_at, updated_at)
            VALUES (?, ?, ?, 'not-used', 'Unit Driver', 'ACTIVE', ?, ?, ?)`, []any{id, tn.cpo.ID, "unit-" + id.String() + "@example.com", now, now, now}},
		{`INSERT INTO cow_driver_applications (id, cpo_id, driver_id, attempt_no, status, version, legal_name,
            date_of_birth, phone, address_line1, city, state, pincode, emergency_contact_name, emergency_contact_phone,
            driving_experience_years, submitted_at, review_started_at, reviewer_user_id, decided_at, decided_by_user_id, created_at, updated_at)
          VALUES (?, ?, ?, 1, 'APPROVED', 4, 'Ravi Kumar', '1994-05-17', '+919800000001', '12 Park Street', 'Kolkata', 'West Bengal',
            '700016', 'Sita Kumar', '+919800000002', 6, ?, ?, ?, ?, ?, ?, ?)`,
			[]any{applicationID, tn.cpo.ID, id, now, now, tn.owner.UserID, now, tn.owner.UserID, now, now}},
		{`INSERT INTO cow_driver_workforce (cpo_id, driver_id, application_id, status, version, activated_at, activated_by_user_id, created_at, updated_at)
            VALUES (?, ?, ?, 'ACTIVE', 1, ?, ?, ?, ?)`, []any{tn.cpo.ID, id, applicationID, now, tn.owner.UserID, now, now}},
		{`INSERT INTO cow_driver_duty_sessions (id, cpo_id, driver_id, started_at, max_end_at, created_at, updated_at)
            VALUES (?, ?, ?, ?, ?, ?, ?)`, []any{sessionID, tn.cpo.ID, id, now, now.Add(8 * time.Hour), now, now}},
	}
	for _, step := range steps {
		if err := f.database.Exec(step.sql, step.args...).Error; err != nil {
			f.t.Fatalf("on-duty driver: %v", err)
		}
	}
	return driverauth.Principal{DriverID: id, CPOID: tn.cpo.ID, CPOAppID: tn.cpo.AppID}, sessionID
}

func (f *fixture) assign(tn tenant, unitID uuid.UUID, driverID uuid.UUID) AssignmentView {
	f.t.Helper()
	view := must(f.service.AssignUnitDriver(ctx, tn.owner, unitID, AssignDriverRequest{DriverID: &driverID}))(f.t)
	return *view.Assignment
}

func TestUnitDriverAssignmentPostgres(t *testing.T) {
	f := newFixture(t)
	tn := f.tenant(true)
	unitA, _ := f.unit(tn, "COW-A")
	unitB, _ := f.unit(tn, "COW-B")
	driverA, _ := f.onDutyDriver(tn)
	driverB, _ := f.onDutyDriver(tn)

	// Nothing assigned yet.
	empty := must(f.service.GetUnitDriver(ctx, tn.owner, unitA.ID))(t)
	if empty.Assignment != nil || empty.UnitCode != "COW-A" {
		t.Fatalf("empty = %+v", empty)
	}
	// Assign A to Unit A, with a note.
	view := must(f.service.AssignUnitDriver(ctx, tn.owner, unitA.ID, AssignDriverRequest{DriverID: &driverA.DriverID, Note: " Day shift "}))(t)
	first := view.Assignment
	if first == nil || first.Driver.ID != driverA.DriverID || first.Driver.FullName != "Unit Driver" || first.Driver.Status != StatusActive ||
		first.UnitCode != "COW-A" || first.Note == nil || *first.Note != "Day shift" || first.EndedAt != nil || first.AssignedByUserID != tn.owner.UserID {
		t.Fatalf("assignment = %+v", first)
	}
	// Each side is taken: one Driver per Unit and one Unit per Driver.
	_, err := f.service.AssignUnitDriver(ctx, tn.owner, unitA.ID, AssignDriverRequest{DriverID: &driverB.DriverID})
	wantCode(t, err, "unit_already_has_driver")
	_, err = f.service.AssignUnitDriver(ctx, tn.owner, unitB.ID, AssignDriverRequest{DriverID: &driverA.DriverID})
	wantCode(t, err, "driver_already_assigned")
	// Bad input.
	_, err = f.service.AssignUnitDriver(ctx, tn.owner, unitB.ID, AssignDriverRequest{})
	wantCode(t, err, "invalid_driver_id")
	missing := uuid.New()
	_, err = f.service.AssignUnitDriver(ctx, tn.owner, unitB.ID, AssignDriverRequest{DriverID: &missing})
	wantCode(t, err, "driver_not_found")
	_, err = f.service.AssignUnitDriver(ctx, tn.owner, uuid.New(), AssignDriverRequest{DriverID: &driverB.DriverID})
	wantCode(t, err, "unit_not_found")

	// Unassign needs the live assignment id.
	other := uuid.New()
	_, err = f.service.UnassignUnitDriver(ctx, tn.owner, unitA.ID, UnassignDriverRequest{AssignmentID: &other})
	wantCode(t, err, "assignment_changed")
	_, err = f.service.UnassignUnitDriver(ctx, tn.owner, unitA.ID, UnassignDriverRequest{})
	wantCode(t, err, "invalid_assignment_id")
	after := must(f.service.UnassignUnitDriver(ctx, tn.owner, unitA.ID, UnassignDriverRequest{AssignmentID: &first.ID, Reason: "Shift over"}))(t)
	if after.Assignment != nil {
		t.Fatalf("after unassign = %+v", after)
	}
	_, err = f.service.UnassignUnitDriver(ctx, tn.owner, unitA.ID, UnassignDriverRequest{AssignmentID: &first.ID})
	wantCode(t, err, "unit_has_no_driver")

	// Now Driver A can take Unit B, and B can take Unit A.
	second := f.assign(tn, unitB.ID, driverA.DriverID)
	f.assign(tn, unitA.ID, driverB.DriverID)

	// MAINTENANCE keeps the Driver; only an ACTIVE Unit can get a new one.
	unitB = must(f.service.GetUnit(ctx, tn.owner, unitB.ID))(t)
	unitB = must(f.service.SetUnitStatus(ctx, tn.owner, unitB.ID, StatusRequest{ExpectedVersion: &unitB.Version, Status: StatusMaintenance, Reason: "Tyres"}))(t)
	if kept := must(f.service.GetUnitDriver(ctx, tn.owner, unitB.ID))(t); kept.Assignment == nil || kept.Assignment.ID != second.ID {
		t.Fatalf("maintenance dropped the driver: %+v", kept)
	}
	unitC, _ := f.unit(tn, "COW-C")
	unitC = must(f.service.SetUnitStatus(ctx, tn.owner, unitC.ID, StatusRequest{ExpectedVersion: &unitC.Version, Status: StatusMaintenance, Reason: "Tyres"}))(t)
	driverC, _ := f.onDutyDriver(tn)
	_, err = f.service.AssignUnitDriver(ctx, tn.owner, unitC.ID, AssignDriverRequest{DriverID: &driverC.DriverID})
	wantCode(t, err, "unit_not_active")

	// Retiring the Unit ends the assignment as UNIT_RETIRED.
	must(f.service.RetireUnit(ctx, tn.owner, unitB.ID, StatusRequest{ExpectedVersion: &unitB.Version, Reason: "Sold"}))(t)
	if gone := must(f.service.GetUnitDriver(ctx, tn.owner, unitB.ID))(t); gone.Assignment != nil || gone.UnitStatus != StatusRetired {
		t.Fatalf("retired unit still has a driver: %+v", gone)
	}
	_, err = f.service.AssignUnitDriver(ctx, tn.owner, unitB.ID, AssignDriverRequest{DriverID: &driverC.DriverID})
	wantCode(t, err, "unit_retired")

	// History, newest first, by Unit and by Driver; paging.
	history := must(f.service.ListDriverUnitHistory(ctx, tn.owner, driverA.DriverID, AssignmentHistoryFilter{Limit: 1}))(t)
	if len(history.Items) != 1 || history.Items[0].ID != second.ID || history.Items[0].EndReason == nil || *history.Items[0].EndReason != EndUnitRetired ||
		history.NextCursor == nil {
		t.Fatalf("driver history page 1 = %+v", history)
	}
	page2 := must(f.service.ListDriverUnitHistory(ctx, tn.owner, driverA.DriverID, AssignmentHistoryFilter{Limit: 1, Cursor: *history.NextCursor}))(t)
	if len(page2.Items) != 1 || page2.Items[0].ID != first.ID || *page2.Items[0].EndReason != EndUnassigned || page2.Items[0].EndNote == nil ||
		*page2.Items[0].EndNote != "Shift over" || page2.Items[0].EndedByUserID == nil || page2.NextCursor != nil {
		t.Fatalf("driver history page 2 = %+v", page2)
	}
	unitHistory := must(f.service.ListUnitDriverHistory(ctx, tn.owner, unitA.ID, AssignmentHistoryFilter{}))(t)
	if len(unitHistory.Items) != 2 || unitHistory.Items[0].Driver.ID != driverB.DriverID || unitHistory.Items[1].Driver.ID != driverA.DriverID {
		t.Fatalf("unit history = %+v", unitHistory)
	}

	// Audit rows for assign and unassign.
	var audits int64
	if err := f.database.Raw(`SELECT count(*) FROM audit_logs WHERE cpo_id = ? AND action IN (?, ?)`, tn.cpo.ID, auditAssigned, auditUnassigned).Scan(&audits).Error; err != nil || audits != 4 {
		t.Fatalf("audit rows = %d (%v)", audits, err)
	}

	// Permissions and tenancy: Viewer reads but cannot assign; another CPO sees 404s.
	viewer := f.staff(tn.cpo.ID, constants.CPORoleViewer)
	must(f.service.GetUnitDriver(ctx, viewer, unitA.ID))(t)
	_, err = f.service.AssignUnitDriver(ctx, viewer, unitC.ID, AssignDriverRequest{DriverID: &driverC.DriverID})
	wantCode(t, err, "forbidden")
	tn2 := f.tenant(true)
	_, err = f.service.GetUnitDriver(ctx, tn2.owner, unitA.ID)
	wantCode(t, err, "unit_not_found")
	_, err = f.service.ListDriverUnitHistory(ctx, tn2.owner, driverA.DriverID, AssignmentHistoryFilter{})
	wantCode(t, err, "driver_not_found")
	unitX, _ := f.unit(tn2, "COW-X")
	_, err = f.service.AssignUnitDriver(ctx, tn2.owner, unitX.ID, AssignDriverRequest{DriverID: &driverC.DriverID})
	wantCode(t, err, "driver_not_found")

	// A suspended roster Driver cannot be assigned.
	driverD, _ := f.onDutyDriver(tn)
	if err := f.database.Exec(`UPDATE cow_driver_workforce SET status = 'SUSPENDED', suspended_at = now(), suspended_by_user_id = ?, suspension_reason = 'Test' WHERE driver_id = ?`,
		tn.owner.UserID, driverD.DriverID).Error; err != nil {
		t.Fatal(err)
	}
	unitD, _ := f.unit(tn, "COW-D")
	_, err = f.service.AssignUnitDriver(ctx, tn.owner, unitD.ID, AssignDriverRequest{DriverID: &driverD.DriverID})
	wantCode(t, err, "driver_not_active")

	// The table refuses a second live row for the same Unit or Driver.
	if err := f.database.Exec(`INSERT INTO cow_unit_driver_assignments (id, cpo_id, unit_id, driver_id, assigned_at, assigned_by_user_id) VALUES (?, ?, ?, ?, now(), ?)`,
		uuid.New(), tn.cpo.ID, unitA.ID, driverC.DriverID, tn.owner.UserID).Error; err == nil {
		t.Fatal("second live assignment for a unit accepted")
	}
	if err := f.database.Exec(`UPDATE cow_unit_driver_assignments SET ended_at = now(), end_reason = 'UNASSIGNED' WHERE unit_id = ? AND ended_at IS NULL`, unitA.ID).Error; err == nil {
		t.Fatal("UNASSIGNED without a staff user accepted")
	}
	// The DOWN guard refuses once assignments exist.
	down, err := os.ReadFile("../../db/migrations/000090_cow_unit_driver_assignments.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	tx := f.database.Begin()
	downErr := tx.Exec(string(down)).Error
	tx.Rollback()
	if downErr == nil || !strings.Contains(downErr.Error(), "000090 down refused") {
		t.Fatalf("down guard = %v", downErr)
	}
}

func TestDriverUnitTelemetryPostgres(t *testing.T) {
	f := newFixture(t)
	tn := f.tenant(true)
	zone := must(f.service.CreateZone(ctx, tn.owner, zoneRequest("Salt Lake", 22.58, 88.41, 3, tn.gst)))(t)
	unit, _ := f.unit(tn, "COW-DRV")
	other, _ := f.unit(tn, "COW-DRV-2")
	driver, sessionID := f.onDutyDriver(tn)

	// No Unit assigned yet.
	view := must(f.service.GetDriverUnit(ctx, driver))(t)
	if view.Assignment != nil || view.Unit != nil {
		t.Fatalf("unassigned view = %+v", view)
	}
	_, err := f.service.RecordDriverUnitTelemetry(ctx, driver, DriverTelemetryRequest{TelemetryRequest: position(22.5, 88.3)})
	wantCode(t, err, "no_unit_assigned")

	assignment := f.assign(tn, unit.ID, driver.DriverID)

	// Position + battery from the Driver app go to the assigned Unit.
	request := position(22.581, 88.412)
	request.BatteryPercent = ptr(55.0)
	reading := must(f.service.RecordDriverUnitTelemetry(ctx, driver, DriverTelemetryRequest{TelemetryRequest: request}))(t)
	if reading.UnitID != unit.ID || reading.Source != SourceDriverApp || reading.RecordedByUserID != nil || reading.RecordedByDriverID == nil ||
		*reading.RecordedByDriverID != driver.DriverID || reading.Position == nil || reading.Position.Zone == nil || reading.Position.Zone.ID != zone.ID ||
		reading.Battery == nil || reading.Battery.KWH != 33 {
		t.Fatalf("driver reading = %+v pos=%+v bat=%+v", reading, reading.Position, reading.Battery)
	}
	view = must(f.service.GetDriverUnit(ctx, driver))(t)
	if view.Assignment == nil || view.Assignment.ID != assignment.ID || view.Unit == nil || view.Unit.UnitID != unit.ID ||
		view.Unit.Position == nil || view.Unit.Position.ReadingID != reading.ID || view.Unit.Position.Source != SourceDriverApp || view.Unit.Battery == nil {
		t.Fatalf("driver unit view = %+v", view)
	}
	latest := must(f.service.GetUnitTelemetry(ctx, tn.owner, unit.ID))(t)
	if latest.Position == nil || latest.Position.ReadingID != reading.ID {
		t.Fatalf("staff latest = %+v", latest)
	}
	// Nothing reached the other Unit, and no audit row for Driver readings.
	if board := must(f.service.GetUnitTelemetry(ctx, tn.owner, other.ID))(t); board.Position != nil || board.Battery != nil {
		t.Fatalf("other unit got a reading: %+v", board)
	}
	var audits int64
	if err := f.database.Raw(`SELECT count(*) FROM audit_logs WHERE cpo_id = ? AND action = ?`, tn.cpo.ID, auditTelemetry).Scan(&audits).Error; err != nil || audits != 0 {
		t.Fatalf("audit rows = %d (%v)", audits, err)
	}

	// Same validation as staff entry.
	_, err = f.service.RecordDriverUnitTelemetry(ctx, driver, DriverTelemetryRequest{TelemetryRequest: TelemetryRequest{}})
	wantCode(t, err, "empty_reading")
	_, err = f.service.RecordDriverUnitTelemetry(ctx, driver, DriverTelemetryRequest{TelemetryRequest: TelemetryRequest{BatteryKWH: ptr(61.0)}})
	wantCode(t, err, "battery_above_capacity")

	exec := func(sql string, args ...any) {
		t.Helper()
		if err := f.database.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	// Shift past its deadline, then ended: refused.
	f.advance(9 * time.Hour)
	_, err = f.service.RecordDriverUnitTelemetry(ctx, driver, DriverTelemetryRequest{TelemetryRequest: position(22.5, 88.3)})
	wantCode(t, err, "duty_not_active")
	now := f.now()
	exec(`UPDATE cow_driver_duty_sessions SET max_end_at = ?, ended_at = ?, end_reason = 'DRIVER' WHERE id = ?`, now.Add(time.Hour), now, sessionID)
	_, err = f.service.RecordDriverUnitTelemetry(ctx, driver, DriverTelemetryRequest{TelemetryRequest: position(22.5, 88.3)})
	wantCode(t, err, "duty_not_active")
	// GET still works off duty.
	if view := must(f.service.GetDriverUnit(ctx, driver))(t); view.Unit == nil {
		t.Fatal("off-duty driver lost the unit view")
	}

	// Unassigned: refused even on duty.
	driver2, _ := f.onDutyDriver(tn)
	second := f.assign(tn, other.ID, driver2.DriverID)
	must(f.service.RecordDriverUnitTelemetry(ctx, driver2, DriverTelemetryRequest{TelemetryRequest: TelemetryRequest{BatteryPercent: ptr(90.0)}}))(t)
	must(f.service.UnassignUnitDriver(ctx, tn.owner, other.ID, UnassignDriverRequest{AssignmentID: &second.ID}))(t)
	_, err = f.service.RecordDriverUnitTelemetry(ctx, driver2, DriverTelemetryRequest{TelemetryRequest: TelemetryRequest{BatteryPercent: ptr(80.0)}})
	wantCode(t, err, "no_unit_assigned")

	// Account suspended, then CoW off: unavailable.
	driver3, _ := f.onDutyDriver(tn)
	f.assign(tn, other.ID, driver3.DriverID)
	exec(`UPDATE cow_driver_accounts SET status = 'SUSPENDED' WHERE id = ?`, driver3.DriverID)
	_, err = f.service.RecordDriverUnitTelemetry(ctx, driver3, DriverTelemetryRequest{TelemetryRequest: position(22.5, 88.3)})
	wantCode(t, err, "cow_driver_unavailable")
	_, err = f.service.GetDriverUnit(ctx, driver3)
	wantCode(t, err, "cow_driver_unavailable")
	exec(`UPDATE cpo_module_entitlements SET enabled = false WHERE cpo_id = ? AND module_key = 'cow'`, tn.cpo.ID)
	_, err = f.service.RecordDriverUnitTelemetry(ctx, driver2, DriverTelemetryRequest{TelemetryRequest: position(22.5, 88.3)})
	wantCode(t, err, "cow_driver_unavailable")
	_, err = f.service.RecordDriverUnitTelemetry(ctx, driverauth.Principal{}, DriverTelemetryRequest{TelemetryRequest: position(22.5, 88.3)})
	wantCode(t, err, "cow_driver_unavailable")
}

// A Driver's readings racing a staff unassign and a Unit retire: only the
// expected refusals, and no reading lands after the assignment ended.
func TestDriverTelemetryRacesUnassignAndRetirePostgres(t *testing.T) {
	f := newFixture(t)
	tn := f.tenant(true)
	for round := 0; round < 2; round++ {
		unit, _ := f.unit(tn, "COW-RACE-"+string(rune('A'+round)))
		driver, _ := f.onDutyDriver(tn)
		assignment := f.assign(tn, unit.ID, driver.DriverID)
		var wg sync.WaitGroup
		var stored atomic.Int64
		errs := make(chan error, 21)
		for i := 0; i < 20; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				_, err := f.service.RecordDriverUnitTelemetry(ctx, driver, DriverTelemetryRequest{TelemetryRequest: TelemetryRequest{BatteryPercent: ptr(float64(i))}})
				switch {
				case err == nil:
					stored.Add(1)
				case code(err) != "no_unit_assigned" && code(err) != "unit_retired":
					errs <- err
				}
			}(i)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			var err error
			if round == 0 {
				_, err = f.service.UnassignUnitDriver(ctx, tn.owner, unit.ID, UnassignDriverRequest{AssignmentID: &assignment.ID})
			} else {
				_, err = f.service.RetireUnit(ctx, tn.owner, unit.ID, StatusRequest{ExpectedVersion: &unit.Version, Reason: "Race test"})
			}
			if err != nil {
				errs <- err
			}
		}()
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("round %d: unexpected error: %v", round, err)
		}
		var rows int64
		if err := f.database.Raw(`SELECT count(*) FROM cow_unit_telemetry WHERE unit_id = ?`, unit.ID).Scan(&rows).Error; err != nil || rows != stored.Load() {
			t.Fatalf("round %d: stored %d readings, %d calls succeeded (%v)", round, rows, stored.Load(), err)
		}
		_, err := f.service.RecordDriverUnitTelemetry(ctx, driver, DriverTelemetryRequest{TelemetryRequest: TelemetryRequest{BatteryPercent: ptr(1.0)}})
		wantCode(t, err, "no_unit_assigned")
	}
}
