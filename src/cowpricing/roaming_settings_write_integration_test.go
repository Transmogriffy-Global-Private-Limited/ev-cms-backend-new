package cowpricing

import (
	"context"
	"testing"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func intPtr(value int) *int       { return &value }
func int64Ptr(value int64) *int64 { return &value }

func TestRoamingSettingsWritePostgres(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tn := f.tenant(true)
	zone := f.zone(tn, "Write A "+uuid.NewString()[:6], tn.gst)
	other := f.tenant(true)
	operator := f.staff(tn.cpo.ID, constants.CPORoleOperator)
	viewer := f.staff(tn.cpo.ID, constants.CPORoleViewer)
	service := f.service

	// Before any save: no rows, every value is the code default.
	view, err := service.GetCPORoamingSettings(ctx, viewer)
	if err != nil || view.CPODefault != nil || view.Override != nil {
		t.Fatalf("empty view = %+v %v", view, err)
	}
	if got := view.Effective["offer_seconds"]; got.Source != "DEFAULT" {
		t.Fatalf("default offer_seconds = %+v", got)
	}

	// Who may write: Operator and Viewer lack cow.system.settings.manage.
	request := RoamingSettingsRequest{RoamingSettingsValues: RoamingSettingsValues{OfferSeconds: intPtr(90), LossPercent: dec("12.5")}}
	if _, err := service.PutCPORoamingSettings(ctx, operator, request); code(err) == "" {
		t.Fatal("operator could write settings")
	}
	if _, err := service.PutCPORoamingSettings(ctx, viewer, request); code(err) == "" {
		t.Fatal("viewer could write settings")
	}

	// Range checks, one per kind of field.
	for name, bad := range map[string]RoamingSettingsValues{
		"offer too short":   {OfferSeconds: intPtr(29)},
		"loss too high":     {LossPercent: dec("30.01")},
		"loss 3 decimals":   {LossPercent: dec("1.234")},
		"negative spare":    {SpareFloorWh: int64Ptr(-1)},
		"too many vans":     {MultiOfferMaxVans: intPtr(11)},
		"zero lookups":      {CustomerLookups: intPtr(0)},
		"window too long":   {CustomerLookupWindowMinutes: intPtr(61)},
		"battery above 100": {ShiftStartBatteryPercent: intPtr(101)},
		"check too often":   {ChargerCheckMinutes: intPtr(4)},
		"check too seldom":  {ChargerCheckMinutes: intPtr(31)},
	} {
		if _, err := service.PutCPORoamingSettings(ctx, tn.owner, RoamingSettingsRequest{RoamingSettingsValues: bad}); code(err) != "invalid_roaming_settings" {
			t.Fatalf("%s: %v", name, err)
		}
	}

	// First save creates version 1 with no expected_version.
	view, err = service.PutCPORoamingSettings(ctx, tn.owner, request)
	if err != nil || view.CPODefault == nil || view.CPODefault.Version != 1 {
		t.Fatalf("create = %+v %v", view, err)
	}
	cpoRowID := view.CPODefault.ID
	if got := view.Effective["offer_seconds"]; got.Source != "CPO" || got.Value != 90 {
		t.Fatalf("cpo offer_seconds = %+v", got)
	}

	// Replacing needs the current version; a stale one is a conflict.
	if _, err := service.PutCPORoamingSettings(ctx, tn.owner, request); code(err) != "invalid_expected_version" {
		t.Fatalf("replace without version: %v", err)
	}
	stale := request
	stale.ExpectedVersion = int64Ptr(5)
	if _, err := service.PutCPORoamingSettings(ctx, tn.owner, stale); code(err) != "roaming_settings_version_conflict" {
		t.Fatalf("stale replace: %v", err)
	}
	replace := RoamingSettingsRequest{ExpectedVersion: int64Ptr(1), RoamingSettingsValues: RoamingSettingsValues{OfferSeconds: intPtr(100), SpareFloorWh: int64Ptr(12000)}}
	view, err = service.PutCPORoamingSettings(ctx, tn.owner, replace)
	if err != nil || view.CPODefault.Version != 2 {
		t.Fatalf("replace = %+v %v", view, err)
	}
	// Replace is whole-row: loss_percent left out goes back to the default.
	if got := view.Effective["loss_percent"]; got.Source != "DEFAULT" {
		t.Fatalf("loss_percent after replace = %+v", got)
	}

	// Zone override: only the fields set in the Zone row win there.
	zoneView, err := service.PutZoneRoamingSettings(ctx, tn.owner, zone.ID, RoamingSettingsRequest{RoamingSettingsValues: RoamingSettingsValues{OfferSeconds: intPtr(45)}})
	if err != nil || zoneView.Override == nil || zoneView.Override.Version != 1 || zoneView.CPODefault == nil {
		t.Fatalf("zone create = %+v %v", zoneView, err)
	}
	if got := zoneView.Effective["offer_seconds"]; got.Source != "ZONE" || got.Value != 45 {
		t.Fatalf("zone offer_seconds = %+v", got)
	}
	if got := zoneView.Effective["spare_floor_wh"]; got.Source != "CPO" {
		t.Fatalf("zone spare_floor_wh = %+v", got)
	}
	// The live loader agrees with the view.
	loaded, err := LoadRoamingSettings(f.database, tn.cpo.ID, zone.ID)
	if err != nil || loaded.OfferSeconds != 45 || loaded.SpareFloorWh != 12000 || !loaded.LossPercent.Equal(decimal.NewFromInt(10)) {
		t.Fatalf("loaded = %+v %v", loaded, err)
	}
	// The viewer can read the Zone view.
	if _, err := service.GetZoneRoamingSettings(ctx, viewer, zone.ID); err != nil {
		t.Fatal(err)
	}
	// Another CPO's Zone is not found, and another CPO's staff can't see the rows.
	if _, err := service.PutZoneRoamingSettings(ctx, other.owner, zone.ID, RoamingSettingsRequest{}); code(err) == "" {
		t.Fatal("other CPO wrote this Zone")
	}
	if _, err := service.ListRoamingSettingsVersions(ctx, other.owner, cpoRowID, 0, ""); code(err) != "roaming_settings_not_found" {
		t.Fatalf("other CPO versions: %v", err)
	}

	// Versions: newest first, paged.
	page, err := service.ListRoamingSettingsVersions(ctx, viewer, cpoRowID, 1, "")
	if err != nil || len(page.Items) != 1 || page.Items[0].Version != 2 || page.NextCursor == nil {
		t.Fatalf("versions page 1 = %+v %v", page, err)
	}
	page, err = service.ListRoamingSettingsVersions(ctx, viewer, cpoRowID, 1, *page.NextCursor)
	if err != nil || len(page.Items) != 1 || page.Items[0].Version != 1 || page.NextCursor != nil {
		t.Fatalf("versions page 2 = %+v %v", page, err)
	}

	// Audit: two CPO-wide writes and one Zone write.
	var audits int64
	f.database.Model(&models.AuditLog{}).Where("cpo_id = ? AND action IN ?", tn.cpo.ID,
		[]string{"COW_ROAMING_SETTINGS_CREATED", "COW_ROAMING_SETTINGS_UPDATED"}).Count(&audits)
	if audits != 3 {
		t.Fatalf("audits = %d", audits)
	}
}

// Van chargers are expected to stay connected unless the CPO says otherwise,
// for all its Zones or for one.
func TestChargersCanGoOfflineSettingPostgres(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tn := f.tenant(true)
	zone := f.zone(tn, "Offline "+uuid.NewString()[:6], tn.gst)
	view, err := f.service.GetZoneRoamingSettings(ctx, tn.owner, zone.ID)
	if err != nil || view.Effective["chargers_can_go_offline"] != (EffectiveSetting{false, "DEFAULT"}) || view.Effective["charger_check_minutes"] != (EffectiveSetting{30, "DEFAULT"}) {
		t.Fatalf("defaults = %+v %v", view.Effective, err)
	}
	yes, no := true, false
	var cpoVersion, zoneVersion *int64
	for _, step := range []struct {
		cpo, zone *bool
		want      bool
		source    string
	}{{&yes, nil, true, "CPO"}, {&yes, &no, false, "ZONE"}, {nil, &yes, true, "ZONE"}, {nil, nil, false, "DEFAULT"}} {
		saved, err := f.service.PutCPORoamingSettings(ctx, tn.owner, RoamingSettingsRequest{ExpectedVersion: cpoVersion, RoamingSettingsValues: RoamingSettingsValues{ChargersCanGoOffline: step.cpo}})
		if err != nil {
			t.Fatal(err)
		}
		view, err := f.service.PutZoneRoamingSettings(ctx, tn.owner, zone.ID, RoamingSettingsRequest{ExpectedVersion: zoneVersion,
			RoamingSettingsValues: RoamingSettingsValues{ChargersCanGoOffline: step.zone, ChargerCheckMinutes: intPtr(10)}})
		if err != nil {
			t.Fatal(err)
		}
		cpoVersion, zoneVersion = &saved.CPODefault.Version, &view.Override.Version
		loaded, err := LoadRoamingSettings(f.database, tn.cpo.ID, zone.ID)
		if err != nil || loaded.ChargersCanGoOffline != step.want || loaded.ChargerCheckMinutes != 10 ||
			view.Effective["chargers_can_go_offline"] != (EffectiveSetting{step.want, step.source}) {
			t.Fatalf("CPO %v, Zone %v: loaded %+v, shown %+v, %v", step.cpo, step.zone, loaded, view.Effective["chargers_can_go_offline"], err)
		}
	}
}
