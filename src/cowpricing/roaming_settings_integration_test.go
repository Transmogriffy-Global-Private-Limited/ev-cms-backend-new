package cowpricing

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func TestRoamingSettingsDefaultsAndOverridesPostgres(t *testing.T) {
	f := newFixture(t)
	tn := f.tenant(true)
	zoneA := f.zone(tn, "Settings A "+uuid.NewString()[:6], tn.gst)
	zoneB := f.zone(tn, "Settings B "+uuid.NewString()[:6], tn.gst)
	other := f.tenant(true)
	otherZone := f.zone(other, "Settings other "+uuid.NewString()[:6], other.gst)

	// No rows: every value is the code default (ADR 0018 rules 6, 8, 28-30).
	got, err := LoadRoamingSettings(f.database, tn.cpo.ID, zoneA.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := RoamingSettings{
		LossPercent: decimal.NewFromInt(10), SpareFloorWh: 10000, MinimumChargeCheck: true, MinimumChargeMarginPercent: decimal.Zero,
		OfferSeconds: 120, GPSIntervalSeconds: 60, GPSStaleSeconds: 300, ShiftStartBatteryPercent: 80,
		SameAnswerSeconds: 60, CustomerLookups: 10, CustomerLookupWindowMinutes: 10, MultiOfferMaxVans: 5, ChargerCheckMinutes: 30,
	}
	assertSettings(t, "defaults", got, want)
	limits := got.MapsLimits()
	if limits.ReuseFor != 5*time.Minute || limits.MovedMeters != 200 || limits.SameResultFor != time.Minute ||
		limits.CustomerLookups != 10 || limits.CustomerWindow != 10*time.Minute {
		t.Fatalf("maps limits = %+v", limits)
	}

	insert := func(cpoID uuid.UUID, zoneID *uuid.UUID, columns string, values ...any) {
		t.Helper()
		now := time.Now().UTC()
		owner := tn.owner.UserID
		if cpoID == other.cpo.ID {
			owner = other.owner.UserID
		}
		args := append([]any{uuid.New(), cpoID, zoneID}, values...)
		args = append(args, owner, owner, now, now)
		placeholders := ""
		for range values {
			placeholders += ", ?"
		}
		if err := f.database.Exec(`INSERT INTO cow_roaming_settings (id, cpo_id, zone_id, `+columns+`, version, created_by_user_id, updated_by_user_id, created_at, updated_at)
            VALUES (?, ?, ?`+placeholders+`, 3, ?, ?, ?, ?)`, args...).Error; err != nil {
			t.Fatalf("insert settings: %v", err)
		}
	}
	// CPO-wide row sets some values; Zone A overrides two of them and one more.
	insert(tn.cpo.ID, nil, "loss_percent, spare_floor_wh, offer_seconds, customer_lookups", "15.50", 12000, 90, 20)
	insert(tn.cpo.ID, &zoneA.ID, "spare_floor_wh, minimum_charge_check, minimum_charge_margin_percent, multi_offer_max_vans", 8000, false, "5", 3)
	// Another CPO's rows never apply.
	insert(other.cpo.ID, nil, "offer_seconds", 600)
	insert(other.cpo.ID, &otherZone.ID, "offer_seconds", 300)

	got, err = LoadRoamingSettings(f.database, tn.cpo.ID, zoneA.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantA := want
	wantA.LossPercent, wantA.SpareFloorWh, wantA.OfferSeconds, wantA.CustomerLookups = decimal.RequireFromString("15.5"), 8000, 90, 20
	wantA.MinimumChargeCheck, wantA.MinimumChargeMarginPercent, wantA.MultiOfferMaxVans = false, decimal.NewFromInt(5), 3
	assertSettings(t, "zone A", got, wantA)
	if got.CPOSettingsVersion == nil || *got.CPOSettingsVersion != 3 || got.ZoneSettingsVersion == nil {
		t.Fatalf("zone A versions: %v %v", got.CPOSettingsVersion, got.ZoneSettingsVersion)
	}

	got, err = LoadRoamingSettings(f.database, tn.cpo.ID, zoneB.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantB := want
	wantB.LossPercent, wantB.SpareFloorWh, wantB.OfferSeconds, wantB.CustomerLookups = decimal.RequireFromString("15.5"), 12000, 90, 20
	assertSettings(t, "zone B (CPO-wide only)", got, wantB)
	if got.ZoneSettingsVersion != nil {
		t.Fatal("zone B must not use a Zone row")
	}
	// Another CPO's Zone id with this CPO: only this CPO's CPO-wide row.
	got, err = LoadRoamingSettings(f.database, tn.cpo.ID, otherZone.ID)
	if err != nil || got.OfferSeconds != 90 || got.ZoneSettingsVersion != nil {
		t.Fatalf("foreign zone: %+v %v", got, err)
	}

	// Range checks and one row per scope are enforced by PostgreSQL.
	for _, bad := range []struct{ column, value string }{
		{"loss_percent", "31"}, {"offer_seconds", "29"}, {"gps_stale_seconds", "30"}, {"customer_lookups", "0"},
		{"same_answer_seconds", "301"}, {"shift_start_battery_percent", "101"}, {"spare_floor_wh", "-1"},
		{"multi_offer_max_vans", "0"}, {"multi_offer_max_vans", "11"},
	} {
		zone := f.zone(tn, "Bad "+uuid.NewString()[:8], tn.gst)
		now := time.Now().UTC()
		if err := f.database.Exec(`INSERT INTO cow_roaming_settings (id, cpo_id, zone_id, `+bad.column+`, version, created_by_user_id, updated_by_user_id, created_at, updated_at)
            VALUES (?, ?, ?, `+bad.value+`, 1, ?, ?, ?, ?)`, uuid.New(), tn.cpo.ID, zone.ID, tn.owner.UserID, tn.owner.UserID, now, now).Error; err == nil {
			t.Fatalf("accepted %s = %s", bad.column, bad.value)
		}
	}
	now := time.Now().UTC()
	if err := f.database.Exec(`INSERT INTO cow_roaming_settings (id, cpo_id, version, created_by_user_id, updated_by_user_id, created_at, updated_at)
        VALUES (?, ?, 1, ?, ?, ?, ?)`, uuid.New(), tn.cpo.ID, tn.owner.UserID, tn.owner.UserID, now, now).Error; err == nil {
		t.Fatal("a second CPO-wide settings row was accepted")
	}
}

func assertSettings(t *testing.T, stage string, got, want RoamingSettings) {
	t.Helper()
	got.CPOSettingsVersion, got.ZoneSettingsVersion = nil, nil
	if !got.LossPercent.Equal(want.LossPercent) || !got.MinimumChargeMarginPercent.Equal(want.MinimumChargeMarginPercent) {
		t.Fatalf("%s: percents %s %s, want %s %s", stage, got.LossPercent, got.MinimumChargeMarginPercent, want.LossPercent, want.MinimumChargeMarginPercent)
	}
	got.LossPercent, want.LossPercent = decimal.Zero, decimal.Zero
	got.MinimumChargeMarginPercent, want.MinimumChargeMarginPercent = decimal.Zero, decimal.Zero
	if got != want {
		t.Fatalf("%s: settings = %+v, want %+v", stage, got, want)
	}
}
