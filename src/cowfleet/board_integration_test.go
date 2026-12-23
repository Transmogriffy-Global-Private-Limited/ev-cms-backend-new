package cowfleet

import (
	"testing"
	"time"
)

// The van board reads the FIXED start gate's checks in bulk. This walks a van
// through every reason and holds the two answers together.
func TestBoardVansAgreeWithFixedGatePostgres(t *testing.T) {
	f := newFixture(t)
	w := f.spotWorld("BRD-A")
	check := func(stage, want string, now time.Time) {
		t.Helper()
		vans := must(f.service.BoardVans(ctx, w.tn.cpo.ID, now))(t)
		if len(vans) != 1 {
			t.Fatalf("%s: %d vans", stage, len(vans))
		}
		site, found, err := FixedChargingSiteForCharger(f.database, w.tn.cpo.ID, w.charger, now, false)
		if err != nil || !found {
			t.Fatalf("%s: gate %v %v", stage, found, err)
		}
		if vans[0].Ready != site.Ready || vans[0].Reason != fixedBoardReasons[site.Reason] || vans[0].Reason != want {
			t.Fatalf("%s: board %v %q, gate %v %q, want %q", stage, vans[0].Ready, vans[0].Reason, site.Ready, site.Reason, want)
		}
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := f.database.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	now := f.now()
	must(f.service.RecordUnitTelemetry(ctx, w.tn.owner, w.unit.ID, TelemetryRequest{ObservedAt: &now, Latitude: ptrFloat(22.55), Longitude: ptrFloat(88.35)}))(t)
	check("ready", "", now)
	exec(`UPDATE cow_unit_telemetry SET latitude = 23.9 WHERE unit_id = ?`, w.unit.ID)
	check("outside", BoardReasonOutsideZone, now)
	check("old position", RoamingReasonPositionStale, now.Add(StaleAfter+time.Minute))
	exec(`DELETE FROM cow_unit_fixed_spots WHERE unit_id = ?`, w.unit.ID)
	exec(`DELETE FROM cow_unit_telemetry WHERE unit_id = ?`, w.unit.ID)
	check("no position", RoamingReasonPositionMissing, now)
	exec(`UPDATE cow_driver_accounts SET status = 'SUSPENDED' WHERE id = ?`, w.driver.DriverID)
	check("account not active", RoamingReasonDriverNotOnShift, now)
	exec(`UPDATE cow_driver_accounts SET status = 'ACTIVE' WHERE id = ?`, w.driver.DriverID)
	check("shift past its end", RoamingReasonDriverNotOnShift, now.Add(25*time.Hour))
	exec(`DELETE FROM cow_unit_driver_assignments WHERE unit_id = ?`, w.unit.ID)
	check("no driver", RoamingReasonNoDriver, now)
	exec(`UPDATE cow_zones SET status = 'INACTIVE', status_reason = 'Closed' WHERE id = ?`, w.zone.ID)
	check("zone closed", RoamingReasonZoneNotActive, now)
	exec(`UPDATE cow_units SET status = 'MAINTENANCE', status_reason = 'Tyres' WHERE id = ?`, w.unit.ID)
	check("maintenance", RoamingReasonUnitNotActive, now)

	other := f.tenant(true)
	if vans := must(f.service.BoardVans(ctx, other.cpo.ID, now))(t); len(vans) != 0 {
		t.Fatalf("another CPO sees %d vans", len(vans))
	}
}

func ptrFloat(value float64) *float64 { return &value }
