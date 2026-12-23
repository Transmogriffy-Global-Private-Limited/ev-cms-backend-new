package roaming

import (
	"net/http"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/google/uuid"
)

func TestOfficeDriverOffersPostgres(t *testing.T) {
	f := newFixture(t)
	van := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)
	customer := f.customer("3000")
	service, c := f.tripService()
	driver := driverOf(f, van)
	book := func() BookingView {
		t.Helper()
		list := search(t, service, customer, nil)
		booking, _, err := service.CreateBooking(bg, customer.principal, uuid.NewString(), BookingRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{van.unitID}})
		if err != nil {
			t.Fatal(err)
		}
		return booking
	}
	cancel := func(id uuid.UUID) {
		t.Helper()
		if _, err := service.CancelBooking(bg, customer.principal, id, CancelRequest{Version: mustBooking(t, service, customer, id).Version}); err != nil {
			t.Fatal(err)
		}
	}

	declined := book()
	c.add(20 * time.Second)
	if _, err := service.DeclineOffer(bg, driver, declined.Offers[0].OfferID, DeclineRequest{}); err != nil {
		t.Fatal(err)
	}
	cancel(declined.ID)
	c.add(time.Second)
	withdrawn := book()
	cancel(withdrawn.ID)
	c.add(time.Second)
	accepted := book()
	c.add(5 * time.Second)
	if _, err := service.AcceptOffer(bg, driver, accepted.Offers[0].OfferID); err != nil {
		t.Fatal(err)
	}
	cancel(accepted.ID)
	c.add(time.Second)
	missed := book()
	c.at = missed.Offers[0].ExpiresAt.Add(time.Second)
	sweep(t, service)
	cancel(missed.ID)
	c.add(time.Second)
	waiting := book()
	c.add(time.Second)

	viewer := f.staff(constants.CPORoleViewer)
	page, err := service.OfficeDriverOffers(bg, viewer, van.driverID, OfficeOffersQuery{})
	if err != nil || len(page.Items) != 5 || page.HasMore {
		t.Fatalf("offers = %+v %v", page, err)
	}
	wantUTC(t, page)
	for index, want := range []struct {
		booking uuid.UUID
		outcome string
		seconds int64
	}{{waiting.ID, OfferOutcomeWaiting, -1}, {missed.ID, OfferOutcomeMissed, -1}, {accepted.ID, OfferOutcomeAccepted, 5}, {withdrawn.ID, OfferOutcomeWithdrawn, -1}, {declined.ID, OfferOutcomeDeclined, 20}} {
		item := page.Items[index]
		if item.BookingID != want.booking || item.Outcome != want.outcome || (item.ResponseSeconds == nil) != (want.seconds < 0) || item.ResponseSeconds != nil && *item.ResponseSeconds != want.seconds {
			t.Fatalf("offer %d = %+v, want %+v", index, item, want)
		}
		if item.Customer.Name != "Asha Sen" || item.Area == "" || item.Zone.Name != "Central" || item.Van.Name != van.code || item.GivenBy != "CUSTOMER" {
			t.Fatalf("offer %d names = %+v", index, item)
		}
		filtered, err := service.OfficeDriverOffers(bg, viewer, van.driverID, OfficeOffersQuery{Outcome: want.outcome})
		if err != nil || len(filtered.Items) != 1 || filtered.Items[0].OfferID != item.OfferID || filtered.Totals.Offers != page.Totals.Offers || filtered.Totals.Withdrawn != page.Totals.Withdrawn {
			t.Fatalf("%s = %+v %v", want.outcome, filtered, err)
		}
	}
	if job := page.Items[2]; job.EndReason == nil || *job.EndReason != CloseCustomerCancelled || job.BookingCloseReason == nil || job.EndedAt == nil {
		t.Fatalf("how the accepted job ended = %+v", job)
	}
	if got := [5]int{page.Totals.Offers, page.Totals.Accepted, page.Totals.Declined, page.Totals.Missed, page.Totals.Withdrawn}; got != [5]int{3, 1, 1, 1, 1} {
		t.Fatalf("totals = %v", got)
	}

	// Pages of two walk the same five offers once each.
	seen, query := []uuid.UUID{}, OfficeOffersQuery{Limit: 2}
	for {
		part, err := service.OfficeDriverOffers(bg, viewer, van.driverID, query)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range part.Items {
			seen = append(seen, item.BookingID)
		}
		if !part.HasMore {
			break
		}
		query.Before, query.BeforeID = part.NextBefore, part.NextBeforeID
	}
	if len(seen) != 5 || seen[0] != waiting.ID || seen[4] != declined.ID {
		t.Fatalf("paged = %v", seen)
	}

	old := c.now().Add(-100 * 24 * time.Hour)
	for _, bad := range []OfficeOffersQuery{{Outcome: "LOST"}, {From: &old}, {Limit: 101}, {Before: &old}} {
		_, err := service.OfficeDriverOffers(bg, viewer, van.driverID, bad)
		wantStaffError(t, err, http.StatusBadRequest, "invalid_query")
	}
	_, err = service.OfficeDriverOffers(bg, f.staffWithout(constants.CPORoleAdmin, cpopermissions.CowJobsRead), van.driverID, OfficeOffersQuery{})
	wantStaffError(t, err, http.StatusForbidden, "forbidden")
	other := newFixture(t)
	_, err = service.OfficeDriverOffers(bg, other.owner, van.driverID, OfficeOffersQuery{})
	wantStaffError(t, err, http.StatusNotFound, "driver_not_found")
}
