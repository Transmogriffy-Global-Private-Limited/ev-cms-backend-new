package roaming

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// One booking whose update always fails must not keep the bookings behind it,
// or the later steps of the same pass, from being handled.
func TestBrokenBookingDoesNotBlockOthersPostgres(t *testing.T) {
	f := newFixture(t)
	a := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)
	b := f.van(f.zone.ID, zoneLat+0.013, zoneLng, 40)
	c := f.van(f.zone.ID, zoneLat+0.014, zoneLng, 40)
	service := f.bookingService()
	book := func(van testVan) (testCustomer, uuid.UUID) {
		customer := f.customer("2000")
		list := search(t, service, customer, nil)
		booking, _, err := service.CreateBooking(bg, customer.principal, uuid.NewString(), BookingRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{van.unitID}})
		if err != nil {
			t.Fatal(err)
		}
		return customer, booking.ID
	}
	brokenCustomer, broken := book(a)
	healthyCustomer, healthy := book(b)
	acceptedCustomer, accepted := book(c)
	offer, err := service.GetDriverCurrent(bg, driverOf(f, c))
	f.must(err)
	_, err = service.AcceptOffer(bg, driverOf(f, c), offer.Offer.OfferID)
	f.must(err)
	f.exec(`UPDATE cow_driver_duty_sessions SET ended_at = now(), end_reason = 'DRIVER' WHERE driver_id = ?`, c.driverID)

	name := "break_booking_" + strings.ReplaceAll(broken.String(), "-", "")
	drop := func() {
		f.exec(fmt.Sprintf(`DROP TRIGGER IF EXISTS %[1]s ON cow_roaming_bookings`, name))
		f.exec(fmt.Sprintf(`DROP FUNCTION IF EXISTS %[1]s()`, name))
	}
	f.exec(fmt.Sprintf(`CREATE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'broken booking'; END $$`, name))
	defer drop()
	f.exec(fmt.Sprintf(`CREATE TRIGGER %[1]s BEFORE UPDATE ON cow_roaming_bookings FOR EACH ROW WHEN (OLD.id = '%[2]s') EXECUTE FUNCTION %[1]s()`, name, broken))
	// It was offered first, so it is the first in the queue.

	base := time.Now().UTC()
	service.now = func() time.Time { return base.Add(2*time.Minute + time.Second) }
	if _, err := service.Sweep(bg); err == nil || !strings.Contains(err.Error(), broken.String()) {
		t.Fatalf("sweep error=%v, want the broken booking named", err)
	}
	if view, err := service.GetBooking(bg, healthyCustomer.principal, healthy); err != nil || view.Status != StatusPicking {
		t.Fatalf("booking behind the broken one = %s %v, want back at the van list", view.Status, err)
	}
	if view, err := service.GetBooking(bg, acceptedCustomer.principal, accepted); err != nil || view.Status != StatusPicking || view.LastOutcome == nil || *view.LastOutcome != OutcomeDriverOffShift {
		t.Fatalf("later step skipped: %+v %v", view, err)
	}
	if view, err := service.GetBooking(bg, brokenCustomer.principal, broken); err != nil || view.Status != StatusOffered {
		t.Fatalf("broken booking = %s %v, want untouched", view.Status, err)
	}
	// Repaired, the next pass handles it too.
	drop()
	if _, err := service.Sweep(bg); err != nil {
		t.Fatal(err)
	}
	if view, err := service.GetBooking(bg, brokenCustomer.principal, broken); err != nil || view.Status != StatusPicking {
		t.Fatalf("repaired booking = %s %v", view.Status, err)
	}
}
