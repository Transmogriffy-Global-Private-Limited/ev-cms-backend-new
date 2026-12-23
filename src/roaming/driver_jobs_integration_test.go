package roaming

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverduty"
	"github.com/google/uuid"
)

// Driver past jobs: only bookings the Driver accepted that are over for
// that Driver, newest first, with the charges made on the Driver's van and
// nothing about money or the customer.
func TestDriverPastJobsPostgres(t *testing.T) {
	f := newFixture(t)
	vanA := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)
	vanB := f.van(f.zone.ID, zoneLat-0.012, zoneLng, 40)
	service, c, _ := f.chargingService(vanA)
	driverA, driverB := driverOf(f, vanA), driverOf(f, vanB)

	empty, err := service.ListDriverJobs(bg, driverA, HistoryQuery{})
	if err != nil || len(empty.Items) != 0 || empty.HasMore || empty.NextBefore != nil {
		t.Fatalf("no jobs yet = %+v %v", empty, err)
	}

	// The open job is not a past job.
	second := f.customer("3000")
	booking2 := acceptedBooking(t, service, f, second, vanA)
	if jobs, _ := service.ListDriverJobs(bg, driverA, HistoryQuery{}); len(jobs.Items) != 0 {
		t.Fatalf("open job listed: %+v", jobs.Items)
	}
	// Job: the customer cancels after the accept.
	if _, err := service.CancelBooking(bg, second.principal, booking2.ID, CancelRequest{Version: booking2.Version}); err != nil {
		t.Fatal(err)
	}

	// A declined offer is not a job.
	c.add(time.Minute)
	third := f.customer("3000")
	list := search(t, service, third, nil)
	booking3, _, err := service.CreateBooking(bg, third.principal, uuid.NewString(), BookingRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{vanA.unitID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.DeclineOffer(bg, driverA, booking3.Offers[0].OfferID, DeclineRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.CancelBooking(bg, third.principal, booking3.ID, CancelRequest{Version: mustBooking(t, service, third, booking3.ID).Version}); err != nil {
		t.Fatal(err)
	}

	// Another Driver's job never shows for Driver A.
	c.add(time.Minute)
	fourth := f.customer("3000")
	booking4 := acceptedBooking(t, service, f, fourth, vanB)
	if _, err := service.CancelBooking(bg, fourth.principal, booking4.ID, CancelRequest{Version: booking4.Version}); err != nil {
		t.Fatal(err)
	}

	// Job: charged 10 kWh on van A, closed, cable stowed.
	c.add(time.Minute)
	first := f.customer("3000")
	booking1 := atDoor(t, service, f, first, vanA)
	connector := f.connectorOf(vanA)
	if _, err := service.StartCharge(bg, driverA, booking1.ID, StartRequest{ConnectorID: connector, Code: booking1.Code}, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	session := f.materialize(booking1.ID, time.Now().UTC().Add(-time.Hour))
	f.endCharge(session, 10000, "EVDisconnected", time.Now().UTC().Add(-30*time.Minute))
	sweep(t, service)
	c.add(RestartWindow + time.Second)
	sweep(t, service)
	if _, err := service.CableStowed(bg, driverA, booking1.ID, TripRequest{}); err != nil {
		t.Fatal(err)
	}

	jobs, err := service.ListDriverJobs(bg, driverA, HistoryQuery{})
	if err != nil || len(jobs.Items) != 2 || jobs.HasMore || jobs.NextBefore != nil {
		t.Fatalf("driver A jobs = %+v %v", jobs, err)
	}
	charged, cancelled := jobs.Items[0], jobs.Items[1]
	if cancelled.BookingID != booking2.ID || cancelled.EndReason != CloseCustomerCancelled || cancelled.BookingCloseReason == nil ||
		*cancelled.BookingCloseReason != CloseCustomerCancelled || cancelled.Charges != 0 || cancelled.EnergyWh != 0 || cancelled.SetOffAt != nil {
		t.Fatalf("cancelled job = %+v", cancelled)
	}
	if charged.BookingID != booking1.ID || charged.EndReason != EndCableStowed || charged.BookingCloseReason == nil || *charged.BookingCloseReason != CloseCharged ||
		charged.Charges != 1 || charged.EnergyWh != 10000 || charged.SetOffAt == nil || charged.ArrivedAt == nil || charged.EndedAt.IsZero() ||
		charged.AcceptedAt.Before(charged.OfferedAt) || charged.GivenBy != "CUSTOMER" {
		t.Fatalf("charged job = %+v", charged)
	}
	if charged.Zone.ID != f.zone.ID || charged.Zone.Name != "Central" || charged.Van.ID != vanA.unitID || charged.Van.Name != vanA.code {
		t.Fatalf("job places = %+v %+v", charged.Zone, charged.Van)
	}

	// The daily summary counts the same jobs, the charge and every offer.
	india := time.FixedZone("IST", 5*3600+30*60)
	work, err := driverduty.NewService(f.database).GetOwnSummary(bg, driverA, time.Now().In(india).AddDate(0, 0, -1).Format("2006-01-02"), time.Now().In(india).AddDate(0, 0, 1).Format("2006-01-02"))
	if err != nil || work.Total.Jobs != 2 || work.Total.Charges != 1 || work.Total.EnergyWh != 10000 ||
		work.Total.Offers != (driverduty.SummaryOffers{Accepted: 2, Declined: 1}) {
		t.Fatalf("driver A summary = %+v %v", work, err)
	}

	// Nothing about money or the customer in the reply.
	raw, err := json.Marshal(jobs)
	f.must(err)
	if strings.Contains(string(raw), first.principal.CustomerID.String()) {
		t.Fatalf("past jobs reply carries the customer's id: %s", raw)
	}
	// IDs are left out of the word search: they are random hex, so one can spell "fee".
	words := regexp.MustCompile(`[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}`).ReplaceAllString(string(raw), "id")
	for _, banned := range []string{"customer_", "phone", "email", "address", "amount", "total", "price", "fee", "code"} {
		if strings.Contains(words, banned) {
			t.Fatalf("past jobs reply carries %q: %s", banned, raw)
		}
	}

	// Pages: the cursor of the first item gives the rest; half a cursor is refused.
	after := charged.OfferedAt
	rest, err := service.ListDriverJobs(bg, driverA, HistoryQuery{Before: &after, BeforeID: &charged.JobID})
	if err != nil || len(rest.Items) != 1 || rest.Items[0].BookingID != booking2.ID {
		t.Fatalf("second page = %+v %v", rest, err)
	}
	_, err = service.ListDriverJobs(bg, driverA, HistoryQuery{Before: &after})
	wantAPIError(t, err, http.StatusBadRequest, "invalid_cursor")

	// Driver B sees only their own job; the same Driver id in another CPO sees nothing.
	jobsB, err := service.ListDriverJobs(bg, driverB, HistoryQuery{})
	if err != nil || len(jobsB.Items) != 1 || jobsB.Items[0].BookingID != booking4.ID {
		t.Fatalf("driver B jobs = %+v %v", jobsB, err)
	}
	foreign := driverA
	foreign.CPOID = uuid.New()
	if none, err := service.ListDriverJobs(bg, foreign, HistoryQuery{}); err != nil || len(none.Items) != 0 {
		t.Fatalf("other CPO jobs = %+v %v", none, err)
	}
}

func mustBooking(t *testing.T, service *Service, c testCustomer, id uuid.UUID) BookingView {
	t.Helper()
	view, err := service.GetBooking(bg, c.principal, id)
	if err != nil {
		t.Fatal(err)
	}
	return view
}
