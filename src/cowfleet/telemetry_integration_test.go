package cowfleet

import (
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/google/uuid"
	"gorm.io/gorm/clause"
)

func (f *fixture) advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clock = f.clock.Add(d)
}

func (f *fixture) now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.clock
}

func position(lat, lon float64) TelemetryRequest {
	return TelemetryRequest{Latitude: &lat, Longitude: &lon}
}

func TestUnitTelemetryRecordAndLatestPostgres(t *testing.T) {
	f := newFixture(t)
	tn := f.tenant(true)
	big := must(f.service.CreateZone(ctx, tn.owner, zoneRequest("Kolkata", 22.57, 88.36, 20, tn.gst)))(t)
	small := must(f.service.CreateZone(ctx, tn.owner, zoneRequest("Salt Lake", 22.58, 88.41, 3, tn.gst)))(t)
	unit, _ := f.unit(tn, "COW-GPS")
	f.priceZone(tn, big.ID, ModeRoaming)
	unit = must(f.service.AssignUnitZone(ctx, tn.owner, unit.ID, UnitZoneRequest{ExpectedVersion: &unit.Version, ZoneID: &big.ID, OperatingMode: ModeRoaming}))(t)
	f.advance(3 * time.Hour) // room for a back-dated reading after the Unit was created

	// Nothing recorded yet.
	empty := must(f.service.GetUnitTelemetry(ctx, tn.owner, unit.ID))(t)
	if empty.Position != nil || empty.Battery != nil || !empty.NeedsUpdate || empty.AssignedZone == nil || empty.AssignedZone.OperatingMode != ModeRoaming ||
		empty.StaleAfterSeconds != 1800 || empty.LowBatteryPercent != 20 {
		t.Fatalf("empty view = %+v", empty)
	}

	// Position + battery percent in one reading; the point is inside both Zones, the smaller wins.
	request := position(22.581, 88.412)
	request.AccuracyMeters, request.BatteryPercent, request.Note = ptr(15.0), ptr(80.0), " At Sector V depot "
	first := must(f.service.RecordUnitTelemetry(ctx, tn.owner, unit.ID, request))(t)
	if first.Source != SourceManualOperator || first.RecordedByUserID == nil || *first.RecordedByUserID != tn.owner.UserID || first.RecordedByDriverID != nil ||
		first.Position == nil || first.Position.Zone == nil || first.Position.Zone.ID != small.ID || first.Position.Zone.Name != "Salt Lake" || first.Position.Zone.Version != 1 ||
		*first.Position.AccuracyMeters != 15 || first.Battery == nil || first.Battery.KWH != 48 || first.Battery.CapacityKWH != 60 ||
		first.Note == nil || *first.Note != "At Sector V depot" || !first.ObservedAt.Equal(first.RecordedAt) {
		t.Fatalf("first reading = %+v pos=%+v bat=%+v", first, first.Position, first.Battery)
	}

	// Battery only, as kWh.
	second := must(f.service.RecordUnitTelemetry(ctx, tn.owner, unit.ID, TelemetryRequest{BatteryKWH: ptr(9.0)}))(t)
	if second.Position != nil || second.Battery.Percent != 15 || second.Battery.KWH != 9 {
		t.Fatalf("second reading = %+v", second.Battery)
	}

	// Back-dated position far away: kept in history, never the latest.
	old := f.now().Add(-2 * time.Hour)
	back := position(22.9, 88.9)
	back.ObservedAt = &old
	backdated := must(f.service.RecordUnitTelemetry(ctx, tn.owner, unit.ID, back))(t)
	if backdated.Position.Zone != nil || !backdated.ObservedAt.Equal(old.UTC().Truncate(time.Microsecond)) {
		t.Fatalf("backdated = %+v", backdated.Position)
	}

	latest := must(f.service.GetUnitTelemetry(ctx, tn.owner, unit.ID))(t)
	if latest.Position == nil || latest.Position.ReadingID != first.ID || latest.Position.Stale || latest.Position.InsideAssignedZone == nil ||
		!*latest.Position.InsideAssignedZone || latest.Position.AssignedZoneDistanceKM == nil || *latest.Position.AssignedZoneDistanceKM <= 0 {
		t.Fatalf("latest position = %+v", latest.Position)
	}
	if latest.Battery == nil || latest.Battery.ReadingID != second.ID || !latest.Battery.Low || latest.Battery.Stale || latest.NeedsUpdate {
		t.Fatalf("latest battery = %+v needs=%v", latest.Battery, latest.NeedsUpdate)
	}

	// Move the Unit to a Zone the position is outside of.
	far := must(f.service.CreateZone(ctx, tn.owner, zoneRequest("Howrah North", 22.70, 88.20, 2, tn.gst)))(t)
	f.priceZone(tn, far.ID, ModeFixed)
	unit = must(f.service.GetUnit(ctx, tn.owner, unit.ID))(t)
	unit = must(f.service.AssignUnitZone(ctx, tn.owner, unit.ID, UnitZoneRequest{ExpectedVersion: &unit.Version, ZoneID: &far.ID, OperatingMode: ModeFixed}))(t)
	latest = must(f.service.GetUnitTelemetry(ctx, tn.owner, unit.ID))(t)
	if *latest.Position.InsideAssignedZone || latest.AssignedZone.ID != far.ID {
		t.Fatalf("outside assigned zone = %+v", latest.Position)
	}

	// Zone renamed later: the reading keeps the name of the version it fell in.
	renamed := zoneRequest("Salt Lake Sector V", 22.58, 88.41, 3, tn.gst)
	renamed.ExpectedVersion = &small.Version
	must(f.service.UpdateZone(ctx, tn.owner, small.ID, renamed))(t)
	history := must(f.service.ListUnitTelemetryHistory(ctx, tn.owner, unit.ID, TelemetryHistoryFilter{Kind: KindPosition}))(t)
	if len(history.Items) != 2 || history.Items[0].ID != first.ID || history.Items[0].Position.Zone.Name != "Salt Lake" || history.Items[1].ID != backdated.ID {
		t.Fatalf("position history = %+v", history.Items)
	}

	// Stale after 30 minutes.
	f.advance(31 * time.Minute)
	stale := must(f.service.GetUnitTelemetry(ctx, tn.owner, unit.ID))(t)
	if !stale.Position.Stale || !stale.Battery.Stale || !stale.NeedsUpdate || stale.Position.AgeSeconds < 31*60 {
		t.Fatalf("stale view = %+v %+v", stale.Position, stale.Battery)
	}

	// Audit: one row per reading, no coordinates in it.
	var audits []struct{ Details string }
	if err := f.database.Raw(`SELECT details::text AS details FROM audit_logs WHERE cpo_id = ? AND action = 'COW_UNIT_TELEMETRY_RECORDED' AND entity_id = ?`, tn.cpo.ID, unit.ID).
		Scan(&audits).Error; err != nil {
		t.Fatal(err)
	}
	if len(audits) != 3 || strings.Contains(audits[0].Details+audits[1].Details+audits[2].Details, "88.41") {
		t.Fatalf("audits = %+v", audits)
	}
}

func TestUnitTelemetryRulesPostgres(t *testing.T) {
	f := newFixture(t)
	tn := f.tenant(true)
	unit, _ := f.unit(tn, "COW-RULES")

	_, err := f.service.RecordUnitTelemetry(ctx, tn.owner, unit.ID, TelemetryRequest{BatteryKWH: ptr(60.01)})
	wantCode(t, err, "battery_above_capacity")
	full := must(f.service.RecordUnitTelemetry(ctx, tn.owner, unit.ID, TelemetryRequest{BatteryKWH: ptr(60.0)}))(t)
	if full.Battery.Percent != 100 {
		t.Fatalf("full battery = %+v", full.Battery)
	}
	before := unit.CreatedAt.Add(-time.Minute)
	_, err = f.service.RecordUnitTelemetry(ctx, tn.owner, unit.ID, TelemetryRequest{BatteryPercent: ptr(50.0), ObservedAt: &before})
	wantCode(t, err, "observed_before_unit")
	ahead := f.now().Add(10 * time.Minute)
	_, err = f.service.RecordUnitTelemetry(ctx, tn.owner, unit.ID, TelemetryRequest{BatteryPercent: ptr(50.0), ObservedAt: &ahead})
	wantCode(t, err, "invalid_observed_at")
	_, err = f.service.RecordUnitTelemetry(ctx, tn.owner, uuid.New(), position(22.5, 88.3))
	wantCode(t, err, "unit_not_found")

	// Battery capacity changes later; the old reading keeps its own capacity.
	unit = must(f.service.UpdateUnit(ctx, tn.owner, unit.ID, UnitRequest{ExpectedVersion: &unit.Version, Code: unit.Code, VehicleID: &unit.Vehicle.ID,
		ChargerID: &unit.Charger.ID, BatteryCapacityKWH: ptr(80.0)}))(t)
	half := must(f.service.RecordUnitTelemetry(ctx, tn.owner, unit.ID, TelemetryRequest{BatteryPercent: ptr(50.0)}))(t)
	if half.Battery.KWH != 40 || half.Battery.CapacityKWH != 80 {
		t.Fatalf("after capacity change = %+v", half.Battery)
	}
	page := must(f.service.ListUnitTelemetryHistory(ctx, tn.owner, unit.ID, TelemetryHistoryFilter{Kind: KindBattery}))(t)
	if len(page.Items) != 2 || page.Items[1].Battery.CapacityKWH != 60 {
		t.Fatalf("battery history = %+v", page.Items)
	}

	// MAINTENANCE may record; RETIRED may not, but stays readable.
	unit = must(f.service.SetUnitStatus(ctx, tn.owner, unit.ID, StatusRequest{ExpectedVersion: &unit.Version, Status: StatusMaintenance, Reason: "Workshop"}))(t)
	must(f.service.RecordUnitTelemetry(ctx, tn.owner, unit.ID, position(22.55, 88.35)))(t)
	unit = must(f.service.RetireUnit(ctx, tn.owner, unit.ID, StatusRequest{ExpectedVersion: &unit.Version, Reason: "Sold"}))(t)
	_, err = f.service.RecordUnitTelemetry(ctx, tn.owner, unit.ID, position(22.55, 88.35))
	wantCode(t, err, "unit_retired")
	retired := must(f.service.GetUnitTelemetry(ctx, tn.owner, unit.ID))(t)
	if retired.UnitStatus != StatusRetired || retired.Position == nil || retired.AssignedZone != nil || retired.Position.InsideAssignedZone != nil {
		t.Fatalf("retired view = %+v", retired)
	}

	// History filters and paging.
	other, _ := f.unit(tn, "COW-PAGE")
	start := f.now()
	for i := 0; i < 5; i++ {
		must(f.service.RecordUnitTelemetry(ctx, tn.owner, other.ID, TelemetryRequest{BatteryPercent: ptr(float64(90 - i))}))(t)
	}
	first := must(f.service.ListUnitTelemetryHistory(ctx, tn.owner, other.ID, TelemetryHistoryFilter{Limit: 2}))(t)
	if len(first.Items) != 2 || first.NextCursor == nil || first.Items[0].Battery.Percent != 86 {
		t.Fatalf("page 1 = %+v", first)
	}
	seen := 2
	cursor := first.NextCursor
	for cursor != nil {
		next := must(f.service.ListUnitTelemetryHistory(ctx, tn.owner, other.ID, TelemetryHistoryFilter{Limit: 2, Cursor: *cursor}))(t)
		seen += len(next.Items)
		cursor = next.NextCursor
	}
	if seen != 5 {
		t.Fatalf("paged %d readings, want 5", seen)
	}
	to := start.Add(3 * time.Millisecond)
	window := must(f.service.ListUnitTelemetryHistory(ctx, tn.owner, other.ID, TelemetryHistoryFilter{From: &start, To: &to}))(t)
	if len(window.Items) == 0 || len(window.Items) >= 5 {
		t.Fatalf("window = %d items", len(window.Items))
	}
	_, err = f.service.ListUnitTelemetryHistory(ctx, tn.owner, other.ID, TelemetryHistoryFilter{From: &to, To: &start})
	wantCode(t, err, "invalid_time_range")
	_, err = f.service.ListUnitTelemetryHistory(ctx, tn.owner, other.ID, TelemetryHistoryFilter{Kind: "SPEED"})
	wantCode(t, err, "invalid_kind")
	_, err = f.service.ListUnitTelemetryHistory(ctx, tn.owner, other.ID, TelemetryHistoryFilter{Cursor: "!!"})
	wantCode(t, err, "invalid_cursor")
}

func TestFleetTelemetryBoardPostgres(t *testing.T) {
	f := newFixture(t)
	tn := f.tenant(true)
	zone := must(f.service.CreateZone(ctx, tn.owner, zoneRequest("Board", 22.5, 88.3, 10, tn.gst)))(t)
	fresh, _ := f.unit(tn, "COW-A1")
	low, _ := f.unit(tn, "COW-B2")
	f.unit(tn, "COW-C3")
	gone, _ := f.unit(tn, "COW-D4")
	f.priceZone(tn, zone.ID, ModeFixed)
	fresh = must(f.service.AssignUnitZone(ctx, tn.owner, fresh.ID, UnitZoneRequest{ExpectedVersion: &fresh.Version, ZoneID: &zone.ID, OperatingMode: ModeFixed}))(t)
	must(f.service.RetireUnit(ctx, tn.owner, gone.ID, StatusRequest{ExpectedVersion: &gone.Version, Reason: "Scrapped"}))(t)

	good := position(22.51, 88.31)
	good.BatteryPercent = ptr(70.0)
	must(f.service.RecordUnitTelemetry(ctx, tn.owner, fresh.ID, good))(t)
	weak := position(22.52, 88.32)
	weak.BatteryPercent = ptr(12.5)
	must(f.service.RecordUnitTelemetry(ctx, tn.owner, low.ID, weak))(t)

	codes := func(page FleetTelemetryPage) string {
		var out []string
		for _, item := range page.Items {
			out = append(out, item.UnitCode)
		}
		return strings.Join(out, ",")
	}
	if got := codes(must(f.service.ListFleetTelemetry(ctx, tn.owner, FleetTelemetryFilter{}))(t)); got != "COW-A1,COW-B2,COW-C3" {
		t.Fatalf("board = %s", got)
	}
	if got := codes(must(f.service.ListFleetTelemetry(ctx, tn.owner, FleetTelemetryFilter{Statuses: []string{StatusRetired}}))(t)); got != "COW-D4" {
		t.Fatalf("retired board = %s", got)
	}
	if got := codes(must(f.service.ListFleetTelemetry(ctx, tn.owner, FleetTelemetryFilter{LowBattery: ptr(true)}))(t)); got != "COW-B2" {
		t.Fatalf("low battery = %s", got)
	}
	if got := codes(must(f.service.ListFleetTelemetry(ctx, tn.owner, FleetTelemetryFilter{LowBattery: ptr(false)}))(t)); got != "COW-A1,COW-C3" {
		t.Fatalf("not low battery = %s", got)
	}
	if got := codes(must(f.service.ListFleetTelemetry(ctx, tn.owner, FleetTelemetryFilter{NeedsUpdate: ptr(true)}))(t)); got != "COW-C3" {
		t.Fatalf("needs update = %s", got)
	}
	if got := codes(must(f.service.ListFleetTelemetry(ctx, tn.owner, FleetTelemetryFilter{ZoneID: &zone.ID}))(t)); got != "COW-A1" {
		t.Fatalf("zone board = %s", got)
	}
	if got := codes(must(f.service.ListFleetTelemetry(ctx, tn.owner, FleetTelemetryFilter{Query: "cow-b"}))(t)); got != "COW-B2" {
		t.Fatalf("q board = %s", got)
	}
	page := must(f.service.ListFleetTelemetry(ctx, tn.owner, FleetTelemetryFilter{Limit: 2}))(t)
	if codes(page) != "COW-A1,COW-B2" || page.NextCursor == nil || page.Items[0].Position == nil || page.Items[0].AssignedZone == nil || !*page.Items[0].Position.InsideAssignedZone {
		t.Fatalf("page 1 = %s %+v", codes(page), page.Items)
	}
	rest := must(f.service.ListFleetTelemetry(ctx, tn.owner, FleetTelemetryFilter{Limit: 2, Cursor: *page.NextCursor}))(t)
	if codes(rest) != "COW-C3" || rest.NextCursor != nil || rest.Items[0].Position != nil {
		t.Fatalf("page 2 = %s", codes(rest))
	}
	f.advance(31 * time.Minute)
	if got := codes(must(f.service.ListFleetTelemetry(ctx, tn.owner, FleetTelemetryFilter{NeedsUpdate: ptr(true)}))(t)); got != "COW-A1,COW-B2,COW-C3" {
		t.Fatalf("needs update after 31 min = %s", got)
	}
	if got := codes(must(f.service.ListFleetTelemetry(ctx, tn.owner, FleetTelemetryFilter{NeedsUpdate: ptr(false)}))(t)); got != "" {
		t.Fatalf("up to date after 31 min = %s", got)
	}
	_, err := f.service.ListFleetTelemetry(ctx, tn.owner, FleetTelemetryFilter{Statuses: []string{"LOST"}})
	wantCode(t, err, "invalid_status")
	_, err = f.service.ListFleetTelemetry(ctx, tn.owner, FleetTelemetryFilter{Cursor: *encodeCursor(time.Now(), uuid.New())})
	wantCode(t, err, "invalid_cursor")
}

func TestUnitTelemetryPermissionsAndTenancyPostgres(t *testing.T) {
	f := newFixture(t)
	tn := f.tenant(true)
	unit, _ := f.unit(tn, "COW-PERM")
	viewer := f.staff(tn.cpo.ID, constants.CPORoleViewer)
	operator := f.staff(tn.cpo.ID, constants.CPORoleOperator)
	noMaintenance := f.staff(tn.cpo.ID, constants.CPORoleAdmin, cpopermissions.CowFleetMaintenance)
	noRead := f.staff(tn.cpo.ID, constants.CPORoleAdmin, cpopermissions.CowFleetRead)

	must(f.service.RecordUnitTelemetry(ctx, operator, unit.ID, position(22.5, 88.3)))(t)
	_, err := f.service.RecordUnitTelemetry(ctx, viewer, unit.ID, position(22.5, 88.3))
	wantCode(t, err, "forbidden")
	_, err = f.service.RecordUnitTelemetry(ctx, noMaintenance, unit.ID, position(22.5, 88.3))
	wantCode(t, err, "forbidden")
	must(f.service.GetUnitTelemetry(ctx, viewer, unit.ID))(t)
	must(f.service.ListUnitTelemetryHistory(ctx, viewer, unit.ID, TelemetryHistoryFilter{}))(t)
	must(f.service.ListFleetTelemetry(ctx, viewer, FleetTelemetryFilter{}))(t)
	_, err = f.service.GetUnitTelemetry(ctx, noRead, unit.ID)
	wantCode(t, err, "forbidden")
	_, err = f.service.ListFleetTelemetry(ctx, noRead, FleetTelemetryFilter{})
	wantCode(t, err, "forbidden")

	// Another CPO sees a 404 and its board does not list this Unit.
	other := f.tenant(true)
	_, err = f.service.RecordUnitTelemetry(ctx, other.owner, unit.ID, position(22.5, 88.3))
	wantCode(t, err, "unit_not_found")
	_, err = f.service.GetUnitTelemetry(ctx, other.owner, unit.ID)
	wantCode(t, err, "unit_not_found")
	_, err = f.service.ListUnitTelemetryHistory(ctx, other.owner, unit.ID, TelemetryHistoryFilter{})
	wantCode(t, err, "unit_not_found")
	if board := must(f.service.ListFleetTelemetry(ctx, other.owner, FleetTelemetryFilter{}))(t); len(board.Items) != 0 {
		t.Fatalf("other CPO board = %+v", board.Items)
	}

	// CoW switched off for the CPO: everything is forbidden.
	if err := f.database.Exec(`UPDATE cpo_module_entitlements SET enabled = false WHERE cpo_id = ? AND module_key = 'cow'`, tn.cpo.ID).Error; err != nil {
		t.Fatal(err)
	}
	_, err = f.service.RecordUnitTelemetry(ctx, tn.owner, unit.ID, position(22.5, 88.3))
	wantCode(t, err, "forbidden")
	_, err = f.service.GetUnitTelemetry(ctx, tn.owner, unit.ID)
	wantCode(t, err, "forbidden")
}

func TestConcurrentTelemetryAndRetirePostgres(t *testing.T) {
	f := newFixture(t)
	tn := f.tenant(true)

	// A reading in flight (FOR SHARE on the Unit) holds a retire back until it commits.
	held, _ := f.unit(tn, "COW-HOLD-R")
	reading := f.database.Begin()
	var locked []unitRow
	if err := reading.Clauses(clause.Locking{Strength: "SHARE"}).Where("id = ?", held.ID).Find(&locked).Error; err != nil || len(locked) != 1 {
		reading.Rollback()
		t.Fatalf("share lock: %v %d", err, len(locked))
	}
	retired := make(chan error, 1)
	go func() {
		_, err := f.service.RetireUnit(ctx, tn.owner, held.ID, StatusRequest{ExpectedVersion: &held.Version, Reason: "Race test"})
		retired <- err
	}()
	select {
	case err := <-retired:
		reading.Rollback()
		t.Fatalf("retire did not wait for the in-flight reading: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := reading.Commit().Error; err != nil {
		t.Fatal(err)
	}
	if err := <-retired; err != nil {
		t.Fatalf("retire: %v", err)
	}
	_, err := f.service.RecordUnitTelemetry(ctx, tn.owner, held.ID, position(22.5, 88.3))
	wantCode(t, err, "unit_retired")

	// A retire in flight (FOR UPDATE on the Unit) holds a reading back, and the reading
	// then sees RETIRED and is refused.
	held2, _ := f.unit(tn, "COW-HOLD-W")
	retire := f.database.Begin()
	if err := retire.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", held2.ID).Find(&locked).Error; err != nil || len(locked) != 1 {
		retire.Rollback()
		t.Fatalf("update lock: %v %d", err, len(locked))
	}
	recorded := make(chan error, 1)
	go func() {
		_, err := f.service.RecordUnitTelemetry(ctx, tn.owner, held2.ID, TelemetryRequest{BatteryPercent: ptr(50.0)})
		recorded <- err
	}()
	select {
	case err := <-recorded:
		retire.Rollback()
		t.Fatalf("reading did not wait for the in-flight retire: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := retire.Exec(`UPDATE cow_units SET status = 'RETIRED', status_reason = 'Race test', retired_at = now(), zone_id = NULL, operating_mode = NULL, zone_assigned_at = NULL, zone_assigned_by_user_id = NULL WHERE id = ?`, held2.ID).Error; err != nil {
		retire.Rollback()
		t.Fatal(err)
	}
	if err := retire.Commit().Error; err != nil {
		t.Fatal(err)
	}
	wantCode(t, <-recorded, "unit_retired")

	// Many readings racing one retire: only unit_retired refusals, and every
	// reading that succeeded is stored.
	unit, _ := f.unit(tn, "COW-RACE")
	var wg sync.WaitGroup
	var stored atomic.Int64
	errs := make(chan error, 21)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := f.service.RecordUnitTelemetry(ctx, tn.owner, unit.ID, TelemetryRequest{BatteryPercent: ptr(float64(i))})
			switch {
			case err == nil:
				stored.Add(1)
			case code(err) != "unit_retired":
				errs <- err
			}
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		if _, err := f.service.RetireUnit(ctx, tn.owner, unit.ID, StatusRequest{ExpectedVersion: &unit.Version, Reason: "Race test"}); err != nil {
			errs <- err
		}
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("unexpected error: %v", err)
	}
	var rows int64
	if err := f.database.Raw(`SELECT count(*) FROM cow_unit_telemetry WHERE unit_id = ?`, unit.ID).Scan(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if rows != stored.Load() {
		t.Fatalf("stored %d readings, %d calls succeeded", rows, stored.Load())
	}
	_, err = f.service.RecordUnitTelemetry(ctx, tn.owner, unit.ID, TelemetryRequest{BatteryPercent: ptr(1.0)})
	wantCode(t, err, "unit_retired")
}

func TestTelemetryMigrationChecksAndDownGuardPostgres(t *testing.T) {
	f := newFixture(t)
	tn := f.tenant(true)
	unit, _ := f.unit(tn, "COW-CHK")
	now := f.now()
	insert := func(extra string, args ...any) error {
		return f.database.Exec(`INSERT INTO cow_unit_telemetry (id, cpo_id, unit_id, observed_at, recorded_at, `+extra, append([]any{uuid.New(), tn.cpo.ID, unit.ID, now, now}, args...)...).Error
	}
	cases := []struct {
		name  string
		extra string
		args  []any
	}{
		{"manual without user", `source, latitude, longitude) VALUES (?, ?, ?, ?, ?, 'MANUAL_OPERATOR', 22.5, 88.3)`, nil},
		{"driver without driver", `source, latitude, longitude) VALUES (?, ?, ?, ?, ?, 'DRIVER_APP', 22.5, 88.3)`, nil},
		{"unknown source", `source, recorded_by_user_id, latitude, longitude) VALUES (?, ?, ?, ?, ?, 'GUESS', ?, 22.5, 88.3)`, []any{tn.owner.UserID}},
		{"empty", `source, recorded_by_user_id) VALUES (?, ?, ?, ?, ?, 'MANUAL_OPERATOR', ?)`, []any{tn.owner.UserID}},
		{"half position", `source, recorded_by_user_id, latitude) VALUES (?, ?, ?, ?, ?, 'MANUAL_OPERATOR', ?, 22.5)`, []any{tn.owner.UserID}},
		{"null island", `source, recorded_by_user_id, latitude, longitude) VALUES (?, ?, ?, ?, ?, 'MANUAL_OPERATOR', ?, 0, 0)`, []any{tn.owner.UserID}},
		{"kwh over capacity", `source, recorded_by_user_id, battery_percent, battery_kwh, battery_capacity_kwh) VALUES (?, ?, ?, ?, ?, 'MANUAL_OPERATOR', ?, 50, 61, 60)`, []any{tn.owner.UserID}},
		{"half battery", `source, recorded_by_user_id, battery_percent) VALUES (?, ?, ?, ?, ?, 'MANUAL_OPERATOR', ?, 50)`, []any{tn.owner.UserID}},
		{"kwh without percent", `source, recorded_by_user_id, latitude, longitude, battery_kwh) VALUES (?, ?, ?, ?, ?, 'MANUAL_OPERATOR', ?, 22.5, 88.3, 5)`, []any{tn.owner.UserID}},
		{"accuracy without position", `source, recorded_by_user_id, battery_percent, battery_kwh, battery_capacity_kwh, accuracy_meters) VALUES (?, ?, ?, ?, ?, 'MANUAL_OPERATOR', ?, 50, 30, 60, 5)`, []any{tn.owner.UserID}},
	}
	for _, tc := range cases {
		if err := insert(tc.extra, tc.args...); err == nil {
			t.Fatalf("%s accepted", tc.name)
		}
	}
	future := now.Add(time.Hour)
	if err := f.database.Exec(`INSERT INTO cow_unit_telemetry (id, cpo_id, unit_id, observed_at, recorded_at, source, recorded_by_user_id, latitude, longitude)
        VALUES (?, ?, ?, ?, ?, 'MANUAL_OPERATOR', ?, 22.5, 88.3)`, uuid.New(), tn.cpo.ID, unit.ID, future, now, tn.owner.UserID).Error; err == nil {
		t.Fatal("observed far after recorded accepted")
	}
	// A valid row from the service, then the DOWN guard refuses.
	must(f.service.RecordUnitTelemetry(ctx, tn.owner, unit.ID, position(22.5, 88.3)))(t)
	down, err := os.ReadFile("../../db/migrations/000089_cow_unit_telemetry.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	tx := f.database.Begin()
	downErr := tx.Exec(string(down)).Error
	tx.Rollback()
	if downErr == nil || !strings.Contains(downErr.Error(), "000089 down refused") {
		t.Fatalf("down guard = %v", downErr)
	}
}
