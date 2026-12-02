package driverduty

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func TestCursorRoundTripAndRejectsGarbage(t *testing.T) {
	at := time.Date(2026, 12, 2, 9, 30, 0, 123456000, time.UTC)
	id := uuid.New()
	gotAt, gotID, ok, err := decodeCursor(*encodeCursor(at, id))
	if err != nil || !ok || !gotAt.Equal(at) || gotID != id {
		t.Fatalf("round trip = %s %s %v %v", gotAt, gotID, ok, err)
	}
	if _, _, ok, err := decodeCursor(""); ok || err != nil {
		t.Fatalf("empty cursor = %v %v", ok, err)
	}
	for _, bad := range []string{"!!", "bm8tcGlwZQ", "MTIzfG5vdC1hLXV1aWQ", "eHx" + "4"} {
		if _, _, _, err := decodeCursor(bad); err != errCursor {
			t.Fatalf("cursor %q = %v", bad, err)
		}
	}
}

func TestPageLimitAndReason(t *testing.T) {
	if size, err := pageLimit(0); size != defaultPageSize || err != nil {
		t.Fatalf("default = %d %v", size, err)
	}
	for _, bad := range []int{-1, 101} {
		if _, err := pageLimit(bad); err != errLimit {
			t.Fatalf("limit %d = %v", bad, err)
		}
	}
	if value, err := normalizeReason("  ok!  ", true); err != nil || *value != "ok!" {
		t.Fatalf("reason = %v %v", value, err)
	}
	if value, err := normalizeReason(" ", false); value != nil || err != nil {
		t.Fatalf("optional empty = %v %v", value, err)
	}
	for _, bad := range []string{"", "ab", strings.Repeat("x", 1001), "ok\xff"} {
		if _, err := normalizeReason(bad, true); err == nil {
			t.Fatalf("reason %q accepted", bad)
		}
	}
	if _, err := expectedVersion(nil); err != errMissingVersion {
		t.Fatalf("nil version = %v", err)
	}
	negative := int64(-1)
	if _, err := expectedVersion(&negative); err != errMissingVersion {
		t.Fatalf("negative version = %v", err)
	}
}

func TestViewsNeverShowAnExpiredShiftAsOpen(t *testing.T) {
	start := time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)
	session := sessionRow{ID: uuid.New(), StartedAt: start, MaxEndAt: start.Add(8 * time.Hour)}
	open := sessionView(session, start.Add(90*time.Minute))
	if open.EndedAt != nil || open.DurationMinutes != 90 {
		t.Fatalf("open view = %+v", open)
	}
	late := sessionView(session, start.Add(9*time.Hour))
	if late.EndedAt == nil || !late.EndedAt.Equal(session.MaxEndAt) || *late.EndReason != EndMaxDuration || late.DurationMinutes != 480 {
		t.Fatalf("expired view = %+v", late)
	}
	roster := rosterRow{Status: StatusActive, Version: 3, ActivatedAt: start}
	if view := workView(&roster, &session, 480, start.Add(9*time.Hour)); view.Duty != nil || strings.Join(view.AllowedActions, ",") != ActionStartDuty {
		t.Fatalf("expired work view = %+v", view)
	}
	if view := workView(&roster, &session, 480, start.Add(time.Hour)); view.Duty == nil || strings.Join(view.AllowedActions, ",") != ActionEndDuty {
		t.Fatalf("open work view = %+v", view)
	}
	roster.Status = StatusSuspended
	if view := workView(&roster, nil, 480, start); len(view.AllowedActions) != 0 {
		t.Fatalf("suspended work view = %+v", view)
	}
	if view := workView(nil, nil, 480, start); view.WorkStatus != WorkStatusNotApproved || view.AllowedActions == nil {
		t.Fatalf("not approved view = %+v", view)
	}
	if got := strings.Join(staffActions(StatusActive, true), ","); got != "END_DUTY,SUSPEND" {
		t.Fatalf("staff actions = %s", got)
	}
}

func TestServiceWithoutDatabaseRefuses(t *testing.T) {
	service := NewService(nil)
	driver := driverauth.Principal{DriverID: uuid.New(), CPOID: uuid.New()}
	if _, err := service.GetOwnWork(context.Background(), driver); err != errForbidden {
		t.Fatalf("GetOwnWork = %v", err)
	}
	if _, err := service.StartOwnDuty(context.Background(), driver); err != errForbidden {
		t.Fatalf("StartOwnDuty = %v", err)
	}
	if _, err := service.ListRoster(context.Background(), auth.Principal{}, RosterFilter{}); err != errInternal {
		t.Fatalf("ListRoster = %v", err)
	}
}

func TestStaffRouteHelpers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	run := func(target, body string, handle func(*gin.Context)) *httptest.ResponseRecorder {
		router := gin.New()
		router.POST("/d/:driver_id", handle)
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest("POST", target, strings.NewReader(body)))
		return recorder
	}
	var filter RosterFilter
	recorder := run("/d/x?status=ACTIVE,SUSPENDED&status=ACTIVE&on_duty=true&q=ravi&limit=5&cursor=c", "", func(ctx *gin.Context) {
		filter, _ = ParseRosterFilter(ctx)
	})
	if recorder.Code != 200 || strings.Join(filter.Statuses, ",") != "ACTIVE,SUSPENDED,ACTIVE" || filter.OnDuty == nil || !*filter.OnDuty ||
		filter.Query != "ravi" || filter.Limit != 5 || filter.Cursor != "c" {
		t.Fatalf("filter = %+v", filter)
	}
	for _, bad := range []string{"/d/x?on_duty=1", "/d/x?on_duty=yes", "/d/x?limit=abc"} {
		if recorder := run(bad, "", func(ctx *gin.Context) { ParseRosterFilter(ctx) }); recorder.Code != 400 {
			t.Fatalf("%s = %d", bad, recorder.Code)
		}
	}
	if recorder := run("/d/not-a-uuid", "", func(ctx *gin.Context) { DriverIDParam(ctx) }); recorder.Code != 404 || !strings.Contains(recorder.Body.String(), "driver_not_found") {
		t.Fatalf("bad id = %d %s", recorder.Code, recorder.Body.String())
	}
	id := uuid.New()
	var got uuid.UUID
	run("/d/"+id.String(), "", func(ctx *gin.Context) { got, _ = DriverIDParam(ctx) })
	if got != id {
		t.Fatalf("id = %s", got)
	}
	var request StaffActionRequest
	if recorder := run("/d/x", `{"expected_version":3,"reason":"Vehicle needed"}`, func(ctx *gin.Context) { DecodeJSON(ctx, &request) }); recorder.Code != 200 || *request.ExpectedVersion != 3 {
		t.Fatalf("decode = %d %+v", recorder.Code, request)
	}
	for _, bad := range []string{`{"expected_version":3,"extra":1}`, `{"expected_version":3}{}`, `[]`, strings.Repeat(" ", 33<<10) + `{}`} {
		if recorder := run("/d/x", bad, func(ctx *gin.Context) { DecodeJSON(ctx, &StaffActionRequest{}) }); recorder.Code != 400 || !strings.Contains(recorder.Body.String(), "invalid_request") {
			t.Fatalf("decode %q = %d", bad[:min(len(bad), 30)], recorder.Code)
		}
	}
}
