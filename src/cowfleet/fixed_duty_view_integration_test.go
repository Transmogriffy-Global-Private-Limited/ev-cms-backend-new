package cowfleet

import (
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/liveops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
)

func TestFixedDutyViewPostgres(t *testing.T) {
	f := newFixture(t)
	f.service.SetLiveStatus(liveops.New(f.database, config.HAL{MeterStaleAfter: time.Minute, ConnectionStaleAfter: 15 * time.Minute}))
	// FIX-A: ready, with a Driver spot, live ONLINE Available connector.
	a := f.spotWorld("FIX-A")
	tn, zone := a.tn, a.zone
	must(f.service.SetDriverFixedSpot(ctx, a.driver, spotRequest(22.551, 88.351, "Gate 2")))(t)
	now := time.Now().UTC()
	if err := f.database.Save(&models.HALChargerRuntime{CMSChargerID: a.charger, CPOID: tn.cpo.ID, ConnectionState: "ONLINE", ConnectionGeneration: 1,
		ConnectionSequence: now.UnixNano(), ObservedAt: now, UpdatedAt: now}).Error; err != nil {
		t.Fatal(err)
	}
	var connectorID uuid.UUID
	if err := f.database.Raw(`SELECT id FROM connectors WHERE charger_id = ?`, a.charger).Row().Scan(&connectorID); err != nil {
		t.Fatal(err)
	}
	if err := f.database.Save(&models.HALConnectorRuntime{CMSConnectorID: connectorID, CMSChargerID: a.charger, CPOID: tn.cpo.ID, OCPPConnectorStatus: "Available",
		ConnectorStatusSequence: now.UnixNano(), ObservedAt: now, UpdatedAt: now}).Error; err != nil {
		t.Fatal(err)
	}
	// FIX-B: Driver assigned but off duty.
	b, _ := f.unit(tn, "FIX-B")
	b = must(f.service.AssignUnitZone(ctx, tn.owner, b.ID, UnitZoneRequest{ExpectedVersion: &b.Version, ZoneID: &zone.ID, OperatingMode: ModeFixed}))(t)
	driverB, shiftB := f.onDutyDriver(tn)
	f.assign(tn, b.ID, driverB.DriverID)
	if err := f.database.Exec(`UPDATE cow_driver_duty_sessions SET ended_at = started_at, end_reason = 'DRIVER' WHERE id = ?`, shiftB).Error; err != nil {
		t.Fatal(err)
	}
	// FIX-C: no Driver now (an earlier assignment has ended).
	c, _ := f.unit(tn, "FIX-C")
	must(f.service.AssignUnitZone(ctx, tn.owner, c.ID, UnitZoneRequest{ExpectedVersion: &c.Version, ZoneID: &zone.ID, OperatingMode: ModeFixed}))(t)
	driverC, _ := f.onDutyDriver(tn)
	ended := f.assign(tn, c.ID, driverC.DriverID)
	must(f.service.UnassignUnitDriver(ctx, tn.owner, c.ID, UnassignDriverRequest{AssignmentID: &ended.ID, Reason: "Shift swap"}))(t)
	// FIX-D: MAINTENANCE, its Driver on duty.
	d, _ := f.unit(tn, "FIX-D")
	d = must(f.service.AssignUnitZone(ctx, tn.owner, d.ID, UnitZoneRequest{ExpectedVersion: &d.Version, ZoneID: &zone.ID, OperatingMode: ModeFixed}))(t)
	driverD, _ := f.onDutyDriver(tn)
	f.assign(tn, d.ID, driverD.DriverID)
	must(f.service.SetUnitStatus(ctx, tn.owner, d.ID, StatusRequest{ExpectedVersion: &d.Version, Status: StatusMaintenance, Reason: "Tyres"}))(t)
	// Not listed: a ROAMING Unit, a retired FIXED Unit, a Unit without Zone.
	e, _ := f.unit(tn, "FIX-E")
	f.priceZone(tn, zone.ID, ModeRoaming)
	must(f.service.AssignUnitZone(ctx, tn.owner, e.ID, UnitZoneRequest{ExpectedVersion: &e.Version, ZoneID: &zone.ID, OperatingMode: ModeRoaming}))(t)
	r, _ := f.unit(tn, "FIX-R")
	r = must(f.service.AssignUnitZone(ctx, tn.owner, r.ID, UnitZoneRequest{ExpectedVersion: &r.Version, ZoneID: &zone.ID, OperatingMode: ModeFixed}))(t)
	must(f.service.RetireUnit(ctx, tn.owner, r.ID, StatusRequest{ExpectedVersion: &r.Version, Reason: "Sold"}))(t)
	f.unit(tn, "FIX-Z")

	list := func(filter FixedDutyFilter) []FixedDutyItem {
		t.Helper()
		return must(f.service.ListFixedDutyUnits(ctx, tn.owner, filter))(t).Items
	}
	codes := func(items []FixedDutyItem) string {
		out := []string{}
		for _, item := range items {
			out = append(out, item.Unit.Code)
		}
		return strings.Join(out, ",")
	}

	all := list(FixedDutyFilter{})
	if got := codes(all); got != "FIX-A,FIX-B,FIX-C,FIX-D" {
		t.Fatalf("listed %s", got)
	}
	itemA := all[0]
	if !itemA.Ready || itemA.Reason != nil || itemA.Zone == nil || itemA.Zone.ID != zone.ID || itemA.Zone.Status != StatusActive ||
		itemA.Driver == nil || itemA.Driver.ID != a.driver.DriverID || !itemA.Driver.OnDuty || itemA.Driver.OnDutySince == nil || itemA.Driver.FullName != "Unit Driver" ||
		itemA.Spot == nil || itemA.Spot.Label != "Gate 2" || itemA.Spot.SetBy != SpotActorDriver || itemA.Spot.SetByDriverID == nil ||
		itemA.Position == nil || itemA.Position.Stale || itemA.Position.InsideZone == nil || !*itemA.Position.InsideZone ||
		itemA.Charger.ID != a.charger || itemA.Charger.ConnectionState != "ONLINE" || len(itemA.Charger.Connectors) != 1 ||
		itemA.Charger.Connectors[0].Availability != "AVAILABLE" || itemA.CurrentSession != nil {
		t.Fatalf("FIX-A = %+v", itemA)
	}
	wantReason := func(item FixedDutyItem, reason string, onDuty *bool) {
		t.Helper()
		if item.Ready || item.Reason == nil || *item.Reason != reason {
			t.Fatalf("%s reason = %v, want %s", item.Unit.Code, item.Reason, reason)
		}
		if (onDuty == nil) != (item.Driver == nil) || (onDuty != nil && item.Driver.OnDuty != *onDuty) {
			t.Fatalf("%s driver = %+v", item.Unit.Code, item.Driver)
		}
	}
	yes, no := true, false
	wantReason(all[1], FixedReasonDriverNotOnDuty, &no)
	wantReason(all[2], FixedReasonNoDriverAssigned, nil)
	wantReason(all[3], FixedReasonUnitNotActive, &yes)
	if all[1].Driver.OnDutySince != nil || all[3].Unit.Status != StatusMaintenance || all[2].Charger.ConnectionState != "UNKNOWN" ||
		all[2].Charger.Connectors[0].Availability != "UNKNOWN" {
		t.Fatalf("B/C/D = %+v / %+v / %+v", all[1].Driver, all[2].Charger, all[3].Unit)
	}

	// Filters.
	if got := codes(list(FixedDutyFilter{Ready: &yes})); got != "FIX-A" {
		t.Fatalf("ready=true: %s", got)
	}
	if got := codes(list(FixedDutyFilter{Ready: &no})); got != "FIX-B,FIX-C,FIX-D" {
		t.Fatalf("ready=false: %s", got)
	}
	if got := codes(list(FixedDutyFilter{Reason: FixedReasonDriverNotOnDuty})); got != "FIX-B" {
		t.Fatalf("reason: %s", got)
	}
	if got := codes(list(FixedDutyFilter{OnDuty: &yes})); got != "FIX-A,FIX-D" {
		t.Fatalf("on_duty=true: %s", got)
	}
	if got := codes(list(FixedDutyFilter{OnDuty: &no})); got != "FIX-B,FIX-C" {
		t.Fatalf("on_duty=false: %s", got)
	}
	other := must(f.service.CreateZone(ctx, tn.owner, zoneRequest("Elsewhere", 23.0, 88.0, 1, tn.gst)))(t)
	if got := codes(list(FixedDutyFilter{ZoneID: &other.ID})); got != "" {
		t.Fatalf("other zone: %s", got)
	}
	if got := codes(list(FixedDutyFilter{ZoneID: &zone.ID, OnDuty: &yes, Ready: &no})); got != "FIX-D" {
		t.Fatalf("combined: %s", got)
	}
	// Paging by Unit code.
	first := must(f.service.ListFixedDutyUnits(ctx, tn.owner, FixedDutyFilter{Limit: 3}))(t)
	if codes(first.Items) != "FIX-A,FIX-B,FIX-C" || first.NextCursor == nil {
		t.Fatalf("page 1 = %s %v", codes(first.Items), first.NextCursor)
	}
	second := must(f.service.ListFixedDutyUnits(ctx, tn.owner, FixedDutyFilter{Limit: 3, Cursor: *first.NextCursor}))(t)
	if codes(second.Items) != "FIX-D" || second.NextCursor != nil {
		t.Fatalf("page 2 = %s %v", codes(second.Items), second.NextCursor)
	}
	exact := must(f.service.ListFixedDutyUnits(ctx, tn.owner, FixedDutyFilter{Limit: 4}))(t)
	if len(exact.Items) != 4 || exact.NextCursor != nil {
		t.Fatalf("exact page has cursor %v", exact.NextCursor)
	}
	// Bad input.
	_, err := f.service.ListFixedDutyUnits(ctx, tn.owner, FixedDutyFilter{Reason: "TIRED"})
	wantCode(t, err, "invalid_reason_filter")
	_, err = f.service.ListFixedDutyUnits(ctx, tn.owner, FixedDutyFilter{Limit: 101})
	wantCode(t, err, "invalid_limit")
	_, err = f.service.ListFixedDutyUnits(ctx, tn.owner, FixedDutyFilter{Cursor: "%%"})
	wantCode(t, err, "invalid_cursor")

	// A start waiting on FIX-A's charger shows as its current session, then
	// the session itself.
	busy := f.startCharging(tn, a.unit.ID, zone.ID, a.charger)
	itemA = list(FixedDutyFilter{})[0]
	if itemA.CurrentSession == nil || itemA.CurrentSession.ID != nil || itemA.CurrentSession.Status != "REQUESTED" {
		t.Fatalf("start = %+v", itemA.CurrentSession)
	}
	busy.setSession("ACTIVE")
	itemA = list(FixedDutyFilter{})[0]
	if itemA.CurrentSession == nil || itemA.CurrentSession.ID == nil || *itemA.CurrentSession.ID != busy.sessionID || itemA.CurrentSession.Status != "ACTIVE" {
		t.Fatalf("session = %+v", itemA.CurrentSession)
	}
	busy.setSession("COMPLETED")
	// A start already turned into a session never shows on its own, even
	// while its own status still reads as in flight.
	if err := f.database.Exec(`UPDATE charging_start_intents SET status = 'PROTOCOL_ACKNOWLEDGED' WHERE materialized_session_id = ?`, busy.sessionID).Error; err != nil {
		t.Fatal(err)
	}
	if itemA = list(FixedDutyFilter{})[0]; itemA.CurrentSession != nil {
		t.Fatalf("finished session shown: %+v", itemA.CurrentSession)
	}

	// Without live status every connection reads UNKNOWN.
	f.service.SetLiveStatus(nil)
	if itemA = list(FixedDutyFilter{})[0]; itemA.Charger.ConnectionState != "UNKNOWN" || itemA.Charger.Connectors[0].Availability != "UNKNOWN" {
		t.Fatalf("no live status = %+v", itemA.Charger)
	}

	// Permission and tenancy.
	viewer := f.staff(tn.cpo.ID, constants.CPORoleViewer)
	if got := codes(must(f.service.ListFixedDutyUnits(ctx, viewer, FixedDutyFilter{}))(t).Items); got != "FIX-A,FIX-B,FIX-C,FIX-D" {
		t.Fatalf("viewer sees %s", got)
	}
	denied := f.staff(tn.cpo.ID, constants.CPORoleViewer, cpopermissions.CowFleetRead)
	_, err = f.service.ListFixedDutyUnits(ctx, denied, FixedDutyFilter{})
	wantCode(t, err, "forbidden")
	foreign := f.tenant(true)
	if got := must(f.service.ListFixedDutyUnits(ctx, foreign.owner, FixedDutyFilter{}))(t).Items; len(got) != 0 {
		t.Fatalf("foreign tenant sees %d", len(got))
	}
}
