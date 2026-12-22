package roaming

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowpricing"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/maps"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/google/uuid"
)

// staff adds a CPO staff member with a role.
func (f *fixture) staff(role constants.CPORole) auth.Principal {
	f.t.Helper()
	now := time.Now().UTC()
	user := models.User{ID: uuid.New(), Email: uuid.NewString() + "@example.com", PasswordHash: "not-used", FullName: "Office " + string(role),
		IsActive: true, IsVerified: true, PasswordChangedAt: now, CreatedAt: now, UpdatedAt: now}
	f.must(f.database.Create(&user).Error)
	f.must(f.database.Create(&models.CPOMembership{ID: uuid.New(), CPOID: f.cpo.ID, UserID: user.ID, Role: role,
		Status: constants.MembershipStatusActive, CreatedAt: now, UpdatedAt: now}).Error)
	cpoID := f.cpo.ID
	return auth.Principal{UserID: user.ID, Scope: constants.AuthScopeCPO, CPOID: &cpoID, Role: &role}
}

func wantStaffError(t *testing.T, err error, status int, code string) {
	t.Helper()
	var apiErr *auth.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != status || apiErr.Code != code {
		t.Fatalf("error = %#v (%v), want %d %s", err, err, status, code)
	}
}

func (f *fixture) auditCount(bookingID uuid.UUID, action string) int {
	f.t.Helper()
	var count int64
	f.must(f.database.Model(&models.AuditLog{}).Where("entity_id = ? AND action = ?", bookingID, action).Count(&count).Error)
	return int(count)
}

func TestOfficeAssignReassignAndCancelPostgres(t *testing.T) {
	f := newFixture(t)
	vanA := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)
	vanB := f.van(f.zone.ID, zoneLat+0.02, zoneLng, 50)
	customer := f.customer("3000")
	service, clock := f.tripService()
	owner := f.owner
	viewer := f.staff(constants.CPORoleViewer)
	operator := f.staff(constants.CPORoleOperator)

	// The customer books van A; A's Driver declines: back at the van list.
	list := search(t, service, customer, nil)
	booking, _, err := service.CreateBooking(bg, customer.principal, "o1", BookingRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{vanA.unitID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.DeclineOffer(bg, driverOf(f, vanA), booking.Offers[0].OfferID, DeclineRequest{}); err != nil {
		t.Fatal(err)
	}
	detail, err := service.OfficeBooking(bg, viewer, booking.ID)
	if err != nil || detail.Status != StatusPicking || strings.Join(detail.AllowedActions, ",") != "assign,cancel" ||
		detail.Customer.Name != "Asha Sen" || detail.Customer.Phone == nil || detail.CustomerWalletBalance != "3000.00" {
		t.Fatalf("detail at van list = %+v %v", detail, err)
	}

	// Van choices: no maps call; A (declined) is listed and may be given.
	choices, err := service.OfficeVanChoices(bg, viewer, booking.ID)
	if err != nil || len(choices.Vans) != 2 || !choices.Vans[0].Eligible || choices.Vans[0].UnitID != vanA.unitID ||
		choices.Vans[0].OnThisBooking == nil || *choices.Vans[0].OnThisBooking != VanDeclined || choices.Vans[1].OnThisBooking != nil ||
		choices.Vans[0].StraightMeters == nil || *choices.Vans[0].StraightMeters > *choices.Vans[1].StraightMeters {
		t.Fatalf("choices = %+v %v", choices, err)
	}

	// Assign needs cow.dispatch.override (Owner/Admin by default).
	_, err = service.OfficeAssign(bg, viewer, booking.ID, OfficeAssignRequest{Version: detail.Version, UnitID: vanA.unitID})
	wantStaffError(t, err, http.StatusForbidden, "forbidden")
	_, err = service.OfficeAssign(bg, operator, booking.ID, OfficeAssignRequest{Version: detail.Version, UnitID: vanA.unitID})
	wantStaffError(t, err, http.StatusForbidden, "forbidden")
	_, err = service.OfficeAssign(bg, owner, booking.ID, OfficeAssignRequest{Version: detail.Version + 9, UnitID: vanA.unitID})
	wantStaffError(t, err, http.StatusConflict, "booking_changed")
	_, err = service.OfficeAssign(bg, owner, booking.ID, OfficeAssignRequest{Version: detail.Version, UnitID: uuid.New()})
	wantStaffError(t, err, http.StatusConflict, "van_not_available")
	clock.add(time.Second)
	assigned, err := service.OfficeAssign(bg, owner, booking.ID, OfficeAssignRequest{Version: detail.Version, UnitID: vanA.unitID})
	if err != nil || assigned.Status != StatusOffered || assigned.OpenOffers != 1 || assigned.Hold.Status != HoldHeld || assigned.Hold.Amount != "1017.60" {
		t.Fatalf("assign = %+v %v", assigned, err)
	}
	offer := assigned.Vans[len(assigned.Vans)-1]
	if offer.GivenBy != GivenByOffice || offer.GivenByUserID == nil || *offer.GivenByUserID != owner.UserID || offer.State != VanOffered ||
		offer.Quote.MinimumTotal.Total != "236.00" {
		t.Fatalf("office offer = %+v", offer)
	}
	// A repeat while the offer runs answers the same booking, no new row.
	again, err := service.OfficeAssign(bg, owner, booking.ID, OfficeAssignRequest{Version: detail.Version, UnitID: vanA.unitID})
	if err != nil || len(again.Vans) != len(assigned.Vans) || f.auditCount(booking.ID, "COW_ROAMING_BOOKING_OFFICE_ASSIGNED") != 1 {
		t.Fatalf("repeat assign = %d vans %v", len(again.Vans), err)
	}

	// A accepts; the office moves the booking to B before A arrives.
	if _, err := service.AcceptOffer(bg, driverOf(f, vanA), offer.OfferID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SetOff(bg, driverOf(f, vanA), booking.ID, TripRequest{}); err != nil {
		t.Fatal(err)
	}
	before, _ := service.GetBooking(bg, customer.principal, booking.ID)
	if before.Status != StatusEnRoute || before.Code == nil {
		t.Fatalf("before reassign = %+v", before)
	}
	_, err = service.OfficeReassign(bg, viewer, booking.ID, OfficeReassignRequest{Version: before.Version, UnitID: vanB.unitID})
	wantStaffError(t, err, http.StatusForbidden, "forbidden")
	_, err = service.OfficeReassign(bg, operator, booking.ID, OfficeReassignRequest{Version: before.Version, UnitID: vanA.unitID})
	wantStaffError(t, err, http.StatusConflict, "same_van")
	reason := "Flat tyre"
	clock.add(time.Second)
	moved, err := service.OfficeReassign(bg, operator, booking.ID, OfficeReassignRequest{Version: before.Version, UnitID: vanB.unitID, Reason: &reason})
	if err != nil || moved.Status != StatusOffered || moved.Hold.Amount != "1017.60" || moved.Hold.Status != HoldHeld {
		t.Fatalf("reassign = %+v %v", moved, err)
	}
	old, fresh := moved.Vans[len(moved.Vans)-2], moved.Vans[len(moved.Vans)-1]
	if old.State != VanEnded || old.EndReason == nil || *old.EndReason != EndOfficeReassigned || fresh.UnitID != vanB.unitID ||
		fresh.GivenBy != GivenByOffice || fresh.Quote != old.Quote || fresh.SpareWh != 45000 || fresh.DispatchedAt != nil {
		t.Fatalf("vans after reassign = %+v / %+v", old, fresh)
	}
	if view, _ := service.GetBooking(bg, customer.principal, booking.ID); view.Code != nil || len(view.Offers) != 1 {
		t.Fatalf("customer after reassign = %+v", view)
	}
	events := f.events(booking.ID)
	if countType(events, notify.DriverBookingAssignment) != 1 || countType(events, notify.DriverRoamingOffer) != 3 {
		t.Fatalf("events = %+v", events)
	}
	// A repeat is harmless.
	if _, err := service.OfficeReassign(bg, operator, booking.ID, OfficeReassignRequest{Version: before.Version, UnitID: vanB.unitID}); err != nil {
		t.Fatal(err)
	}
	if f.auditCount(booking.ID, "COW_ROAMING_BOOKING_OFFICE_REASSIGNED") != 1 {
		t.Fatal("repeat reassign audited twice")
	}
	// B accepts at the frozen price; a new code is made.
	if _, err := service.AcceptOffer(bg, driverOf(f, vanB), fresh.OfferID); err != nil {
		t.Fatal(err)
	}
	accepted, _ := service.GetBooking(bg, customer.principal, booking.ID)
	if accepted.Status != StatusAccepted || accepted.Code == nil || accepted.Van.UnitID != vanB.unitID {
		t.Fatalf("after B accepts = %+v", accepted)
	}

	// The office detail never carries the code.
	detail, err = service.OfficeBooking(bg, viewer, booking.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantUTC(t, detail)
	raw, _ := json.Marshal(detail)
	if strings.Contains(string(raw), *accepted.Code) || strings.Contains(string(raw), `"code"`) {
		t.Fatalf("office detail shows the code: %s", raw)
	}
	if len(detail.Vans) != 3 || len(detail.HoldChanges) < 3 || strings.Join(detail.AllowedActions, ",") != "reassign,cancel" {
		t.Fatalf("detail = %d vans %d changes %v", len(detail.Vans), len(detail.HoldChanges), detail.AllowedActions)
	}

	// Cancel: jobs.cancel (not the Operator by default), reason required, ₹0.
	_, err = service.OfficeCancel(bg, operator, booking.ID, OfficeCancelRequest{Version: accepted.Version, Reason: "x"})
	wantStaffError(t, err, http.StatusForbidden, "forbidden")
	_, err = service.OfficeCancel(bg, owner, booking.ID, OfficeCancelRequest{Version: accepted.Version, Reason: "  "})
	wantStaffError(t, err, http.StatusBadRequest, "invalid_reason")
	cancelled, err := service.OfficeCancel(bg, owner, booking.ID, OfficeCancelRequest{Version: accepted.Version, Reason: "Customer phoned"})
	if err != nil || cancelled.Status != StatusCancelled || cancelled.CloseReason == nil || *cancelled.CloseReason != CloseOfficeCancelled ||
		cancelled.Bill == nil || cancelled.Bill.Status != BillNone || cancelled.Hold.Status != HoldReleased || len(cancelled.AllowedActions) != 0 {
		t.Fatalf("cancel = %+v %v", cancelled, err)
	}
	if len(f.debits(booking.ID)) != 0 || f.walletBalance(customer) != "3000.00" {
		t.Fatal("office cancel took money")
	}
	if again, err := service.OfficeCancel(bg, owner, booking.ID, OfficeCancelRequest{Version: accepted.Version, Reason: "again"}); err != nil || again.Status != StatusCancelled {
		t.Fatalf("repeat cancel = %v", err)
	}
	events = f.events(booking.ID)
	if countType(events, notify.CustomerBookingOfficeCancelled) != 1 || f.auditCount(booking.ID, "COW_ROAMING_BOOKING_OFFICE_CANCELLED") != 1 {
		t.Fatalf("cancel events = %+v", events)
	}
	if state, reason := f.vanState(booking.ID); state != VanEnded || reason != CloseOfficeCancelled {
		t.Fatalf("van B = %s %s", state, reason)
	}

	// Board: filters and the Driver's bookings; problems list is empty.
	page, err := service.OfficeBoard(bg, viewer, OfficeBoardQuery{Status: BoardOpen})
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("open board = %+v %v", page, err)
	}
	page, err = service.OfficeBoard(bg, viewer, OfficeBoardQuery{Status: "closed", DriverID: &vanA.driverID})
	wantUTC(t, page)
	if err != nil || len(page.Items) != 1 || page.Items[0].Van == nil || page.Items[0].Van.UnitID != vanB.unitID || page.Items[0].Bill.Status != BillNone {
		t.Fatalf("closed board = %+v %v", page, err)
	}
	_, err = service.OfficeBoard(bg, viewer, OfficeBoardQuery{Status: "LOST"})
	wantStaffError(t, err, http.StatusBadRequest, "invalid_query")

	// Offer counts: A declined once and accepted once; B accepted once.
	from, to := time.Now().UTC().Add(-time.Hour), time.Now().UTC().Add(time.Hour)
	counts, err := service.OfficeDriverOfferCounts(bg, viewer, OfficeOfferCountsQuery{From: &from, To: &to})
	if err != nil || len(counts.Items) != 2 {
		t.Fatalf("counts = %+v %v", counts, err)
	}
	for _, item := range counts.Items {
		want := [5]int{1, 1, 0, 0, 0} // offers accepted declined missed withdrawn: B
		if item.Driver.ID == vanA.driverID {
			want = [5]int{2, 1, 1, 0, 0}
		}
		if got := [5]int{item.Offers, item.Accepted, item.Declined, item.Missed, item.Withdrawn}; got != want || item.Driver.Name != "Ravi Kumar" {
			t.Fatalf("driver %s counts = %v want %v", item.Driver.ID, got, want)
		}
	}
	_, err = service.OfficeDriverOfferCounts(bg, viewer, OfficeOfferCountsQuery{From: &from})
	wantStaffError(t, err, http.StatusBadRequest, "invalid_query")

	// Another CPO's staff never sees the booking.
	other := newFixture(t)
	_, err = service.OfficeBooking(bg, other.owner, booking.ID)
	wantStaffError(t, err, http.StatusNotFound, "booking_not_found")
}

func TestOfficeReassignLostOfferGoesBackToListPostgres(t *testing.T) {
	f := newFixture(t)
	vanA := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)
	vanB := f.van(f.zone.ID, zoneLat+0.02, zoneLng, 50)
	customer := f.customer("3000")
	service, clock := f.tripService()
	booking := acceptedBooking(t, service, f, customer, vanA)
	moved, err := service.OfficeReassign(bg, f.owner, booking.ID, OfficeReassignRequest{Version: booking.Version, UnitID: vanB.unitID})
	if err != nil {
		t.Fatal(err)
	}
	var offerB uuid.UUID
	for _, van := range moved.Vans {
		if van.UnitID == vanB.unitID {
			offerB = van.OfferID
		}
	}
	if _, err := service.DeclineOffer(bg, driverOf(f, vanB), offerB, DeclineRequest{}); err != nil {
		t.Fatal(err)
	}
	view, _ := service.GetBooking(bg, customer.principal, booking.ID)
	if view.Status != StatusPicking || view.Hold.Status != HoldReleased || view.LastOutcome == nil || *view.LastOutcome != OutcomeDeclined {
		t.Fatalf("after lost reassign = %+v", view)
	}
	if countType(f.events(booking.ID), notify.CustomerBookingDeclined) != 1 {
		t.Fatal("customer not told")
	}
	// Nothing to reassign at the van list (the office assigns instead).
	clock.add(time.Second)
	_, err = service.OfficeReassign(bg, f.owner, booking.ID, OfficeReassignRequest{Version: view.Version, UnitID: vanA.unitID})
	wantStaffError(t, err, http.StatusConflict, "booking_action_not_allowed")
}

func TestOfficeCancelRefusedOnceChargingStartedPostgres(t *testing.T) {
	f := newFixture(t)
	van := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)
	customer := f.customer("3000")
	service, _, _ := f.chargingService(van)
	booking := atDoor(t, service, f, customer, van)
	detail, err := service.OfficeBooking(bg, f.owner, booking.ID)
	if err != nil || strings.Join(detail.AllowedActions, ",") != "cancel" {
		t.Fatalf("at door actions = %v %v", detail.AllowedActions, err)
	}
	if _, err := service.StartCharge(bg, driverOf(f, van), booking.ID, StartRequest{ConnectorID: f.connectorOf(van), Code: booking.Code}, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	current, _ := service.GetBooking(bg, customer.principal, booking.ID)
	_, err = service.OfficeCancel(bg, f.owner, booking.ID, OfficeCancelRequest{Version: current.Version, Reason: "test"})
	wantStaffError(t, err, http.StatusConflict, "booking_charge_started")
	f.materialize(booking.ID, time.Now().UTC().Add(-time.Minute))
	detail, _ = service.OfficeBooking(bg, f.owner, booking.ID)
	if strings.Join(detail.AllowedActions, ",") != OfficeActionStopCharge || len(detail.Charges) != 1 {
		t.Fatalf("charging actions = %v charges %d", detail.AllowedActions, len(detail.Charges))
	}
	_, err = service.OfficeReassign(bg, f.owner, booking.ID, OfficeReassignRequest{Version: detail.Version, UnitID: van.unitID})
	wantStaffError(t, err, http.StatusConflict, "booking_action_not_allowed")
}

func TestOfficeProblemsListPostgres(t *testing.T) {
	f := newFixture(t)
	van := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)
	van2 := f.van(f.zone.ID, zoneLat+0.02, zoneLng, 40)
	customer := f.customer("3000")
	service, c, _ := f.chargingService(van)
	f.chargingService(van2)
	service.now = c.now
	driver := driverOf(f, van)
	connector := f.connectorOf(van)

	// Office close, then a late reading billed as an extra: the office close
	// is not a fault problem; the late extra is listed.
	first := atDoor(t, service, f, customer, van)
	if _, err := service.StartCharge(bg, driver, first.ID, StartRequest{ConnectorID: connector, Code: first.Code}, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	session := f.materialize(first.ID, time.Now().UTC().Add(-time.Hour))
	f.endCharge(session, 3000, "", time.Now().UTC())
	f.exec(`UPDATE charging_sessions SET closed_by = 'CPO_STAFF', closed_at = now(), close_reason = 'office', closed_by_actor_id = ? WHERE id = ?`, f.owner.UserID, session)
	sweep(t, service)
	f.exec(`UPDATE charging_sessions SET late_status = 'RECONCILIATION_REQUIRED', late_meter_stop_wh = 1000 + 5000, late_completed_at = now() WHERE id = ?`, session)
	sweep(t, service)

	// A silent close (van 2) is a fault; its energy is past the meter check.
	c.add(time.Second)
	second := atDoor(t, service, f, customer, van2)
	if _, err := service.StartCharge(bg, driverOf(f, van2), second.ID, StartRequest{ConnectorID: f.connectorOf(van2), Code: second.Code}, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	session2 := f.materialize(second.ID, time.Now().UTC().Add(-time.Minute))
	f.endCharge(session2, 100000, "", time.Now().UTC())
	f.exec(`UPDATE charging_sessions SET closed_by = 'AUTO_STUCK', closed_at = now(), close_reason = 'silent', close_timeout_minutes = 30 WHERE id = ?`, session2)
	sweep(t, service)
	c.add(RestartWindow + time.Second)
	sweep(t, service)
	// Neither van was stowed: both are freed after the wait and listed.
	c.add(StowWait + time.Second)
	sweep(t, service)

	viewer := f.staff(constants.CPORoleViewer)
	page, err := service.OfficeProblems(bg, viewer, OfficeProblemsQuery{})
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("problems = %+v %v", page, err)
	}
	kinds := map[uuid.UUID]string{}
	for _, item := range page.Items {
		names := []string{}
		for _, problem := range item.Problems {
			names = append(names, problem.Kind)
		}
		kinds[item.ID] = strings.Join(names, ",")
	}
	if !strings.Contains(kinds[first.ID], ProblemLateExtraBilled) || !strings.Contains(kinds[first.ID], ProblemVanNotStowed) ||
		strings.Contains(kinds[first.ID], ProblemFaultClosed) || strings.Contains(kinds[first.ID], ProblemEnergyCapped) {
		t.Fatalf("first booking problems = %s", kinds[first.ID])
	}
	if !strings.Contains(kinds[second.ID], ProblemFaultClosed) || !strings.Contains(kinds[second.ID], ProblemEnergyCapped) {
		t.Fatalf("second booking problems = %s", kinds[second.ID])
	}
	only, err := service.OfficeProblems(bg, viewer, OfficeProblemsQuery{Kind: ProblemEnergyCapped, Limit: 1})
	if err != nil || len(only.Items) != 1 || only.Items[0].ID != second.ID || only.HasMore {
		t.Fatalf("kind filter = %+v %v", only, err)
	}
	old := time.Now().UTC().Add(-30 * 24 * time.Hour)
	older := old.Add(time.Hour)
	if none, err := service.OfficeProblems(bg, viewer, OfficeProblemsQuery{From: &old, To: &older}); err != nil || len(none.Items) != 0 {
		t.Fatalf("old range = %+v %v", none, err)
	}
	_, err = service.OfficeProblems(bg, viewer, OfficeProblemsQuery{Kind: "NOPE"})
	wantStaffError(t, err, http.StatusBadRequest, "invalid_query")
	board, err := service.OfficeBoard(bg, viewer, OfficeBoardQuery{Limit: 1})
	if err != nil || len(board.Items) != 1 || !board.HasMore || board.Items[0].ID != second.ID || len(board.Items[0].Problems) == 0 {
		t.Fatalf("board page 1 = %+v %v", board, err)
	}
	next, err := service.OfficeBoard(bg, viewer, OfficeBoardQuery{Limit: 1, Before: board.NextBefore, BeforeID: board.NextBeforeID})
	if err != nil || len(next.Items) != 1 || next.Items[0].ID != first.ID || next.HasMore {
		t.Fatalf("board page 2 = %+v %v", next, err)
	}
}

func TestOfficeMapsLookupOutsideCustomerLimitPostgres(t *testing.T) {
	f := newFixture(t)
	van := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)
	limits := cowpricing.DefaultRoamingSettings()
	limits.CustomerLookups = 1
	customerID := uuid.New()
	request := func(lat float64, office bool) error {
		_, err := f.maps.Matrix(bg, maps.MatrixRequest{CPOID: f.cpo.ID, CustomerID: customerID, Destination: maps.Point{Latitude: lat, Longitude: zoneLng},
			Vans: []maps.Van{{UnitID: van.unitID, Point: maps.Point{Latitude: zoneLat, Longitude: zoneLng}}}, Fresh: true, Office: office, Limits: limits.MapsLimits()})
		return err
	}
	if err := request(zoneLat+0.001, false); err != nil {
		t.Fatal(err)
	}
	if err := request(zoneLat+0.002, false); !errors.Is(err, maps.ErrLookupLimit) {
		t.Fatalf("second customer lookup = %v", err)
	}
	if err := request(zoneLat+0.003, true); err != nil {
		t.Fatalf("office lookup = %v", err)
	}
}
