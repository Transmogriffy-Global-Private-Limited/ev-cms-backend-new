package driverduty

import (
	"context"
	"strings"
	"testing"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
)

func boolPtr(v bool) *bool { return &v }

// The per-Driver mode-switch toggle (ADR 0018 rule 3): ON by default, staff
// turn it off and on with a version fence and a reason, every change audited.
func TestDriverModeSwitchTogglePostgres(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tenant := f.tenant()
	other := f.tenant()
	admin := f.staff(tenant.cpo.ID, constants.CPORoleAdmin)
	driver := f.driver(tenant)
	f.activate(tenant, driver)

	detail := must(f.service.GetRosterDriver(ctx, admin, driver.DriverID))(t)
	if !detail.ModeSwitchAllowed || detail.ModeSwitchChangedAt != nil || detail.ModeSwitchChangedByUserID != nil || detail.Version != 1 {
		t.Fatalf("default = %+v", detail)
	}
	if page := must(f.service.ListRoster(ctx, admin, RosterFilter{}))(t); len(page.Items) != 1 || !page.Items[0].ModeSwitchAllowed {
		t.Fatalf("roster default = %+v", page)
	}

	off := ModeSwitchRequest{ExpectedVersion: version(1), Allowed: boolPtr(false), Reason: "Keep the van FIXED this week"}
	_, err := f.service.SetDriverModeSwitch(ctx, admin, driver.DriverID, ModeSwitchRequest{ExpectedVersion: version(1), Reason: "No value"})
	wantCode(t, err, "invalid_allowed")
	_, err = f.service.SetDriverModeSwitch(ctx, admin, driver.DriverID, ModeSwitchRequest{ExpectedVersion: version(1), Allowed: boolPtr(false)})
	wantCode(t, err, "invalid_reason")
	_, err = f.service.SetDriverModeSwitch(ctx, admin, driver.DriverID, ModeSwitchRequest{ExpectedVersion: version(9), Allowed: boolPtr(false), Reason: "Stale"})
	wantCode(t, err, "driver_version_conflict")
	_, err = f.service.SetDriverModeSwitch(ctx, admin, driver.DriverID, ModeSwitchRequest{ExpectedVersion: version(1), Allowed: boolPtr(true), Reason: "Already on"})
	wantCode(t, err, "mode_switch_unchanged")

	detail = must(f.service.SetDriverModeSwitch(ctx, admin, driver.DriverID, off))(t)
	if detail.ModeSwitchAllowed || detail.Version != 2 || detail.ModeSwitchChangedAt == nil || *detail.ModeSwitchChangedByUserID != admin.UserID {
		t.Fatalf("off = %+v", detail)
	}

	// Suspend and reinstate keep the toggle as staff left it.
	detail = must(f.service.SuspendDriver(ctx, admin, driver.DriverID, StaffActionRequest{ExpectedVersion: version(2), Reason: "Paperwork"}))(t)
	detail = must(f.service.ReinstateDriver(ctx, admin, driver.DriverID, StaffActionRequest{ExpectedVersion: version(detail.Version)}))(t)
	if detail.ModeSwitchAllowed || detail.ModeSwitchChangedByUserID == nil {
		t.Fatalf("after suspend and reinstate = %+v", detail)
	}

	detail = must(f.service.SetDriverModeSwitch(ctx, admin, driver.DriverID,
		ModeSwitchRequest{ExpectedVersion: version(detail.Version), Allowed: boolPtr(true), Reason: "Back to normal"}))(t)
	if !detail.ModeSwitchAllowed || detail.Version != 5 {
		t.Fatalf("on again = %+v", detail)
	}

	// Permission cow.drivers.manage; other CPOs see nothing.
	viewer := f.staff(tenant.cpo.ID, constants.CPORoleViewer)
	_, err = f.service.SetDriverModeSwitch(ctx, viewer, driver.DriverID, ModeSwitchRequest{ExpectedVersion: version(5), Allowed: boolPtr(false), Reason: "Viewer try"})
	wantCode(t, err, "forbidden")
	denied := f.staff(tenant.cpo.ID, constants.CPORoleAdmin, cpopermissions.CowDriversManage)
	_, err = f.service.SetDriverModeSwitch(ctx, denied, driver.DriverID, ModeSwitchRequest{ExpectedVersion: version(5), Allowed: boolPtr(false), Reason: "Denied try"})
	wantCode(t, err, "forbidden")
	_, err = f.service.SetDriverModeSwitch(ctx, other.owner, driver.DriverID, ModeSwitchRequest{ExpectedVersion: version(5), Allowed: boolPtr(false), Reason: "Cross CPO"})
	wantCode(t, err, "driver_not_found")

	var audits []models.AuditLog
	f.database.Where("entity = ? AND entity_id = ? AND action = ?", auditRoster, driver.DriverID, "COW_DRIVER_MODE_SWITCH_CHANGED").
		Order("created_at").Find(&audits)
	if len(audits) != 2 || audits[0].Details["mode_switch_allowed"] != false || audits[0].Details["reason"] != "Keep the van FIXED this week" ||
		audits[1].Details["mode_switch_allowed"] != true || *audits[1].UserID != admin.UserID {
		var got []string
		for _, a := range audits {
			got = append(got, a.Action)
		}
		t.Fatalf("audits = %s %+v", strings.Join(got, ","), audits)
	}
}
