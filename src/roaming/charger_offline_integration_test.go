package roaming

import (
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/google/uuid"
)

// A booked van's charger that stays offline warns the Driver and the office
// once per loss, before the van arrives, and leaves the booking as it is.
func TestBookedVanChargerOfflinePostgres(t *testing.T) {
	f := newFixture(t)
	service, c := f.tripService()
	van := f.van(f.zone.ID, zoneLat, zoneLng, 40)
	driver := driverOf(f, van)
	customer := f.customer("3000")
	list := search(t, service, customer, nil)
	booking, _, err := service.CreateBooking(bg, customer.principal, uuid.NewString(), BookingRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{van.unitID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.AcceptOffer(bg, driver, booking.Offers[0].OfferID); err != nil {
		t.Fatal(err)
	}
	want := func(stage string, times int) {
		t.Helper()
		sweep(t, service)
		sweep(t, service)
		events := f.events(booking.ID)
		if d, o := countType(events, notify.DriverBookingChargerOffline), countType(events, notify.OfficeBookingChargerOffline); d != times || o != times {
			t.Fatalf("%s: Driver told %d times, office %d, want %d", stage, d, o, times)
		}
	}
	want("online", 0)
	f.link(van.charger, "OFFLINE", c.now())
	c.add(4 * time.Minute)
	want("offline 4 minutes", 0)
	c.add(time.Minute)
	want("offline 5 minutes", 1)
	c.add(20 * time.Minute)
	want("still the same loss", 1)
	if now := mustBooking(t, service, customer, booking.ID); now.Status != StatusAccepted {
		t.Fatalf("booking status = %s", now.Status)
	}
	f.link(van.charger, "ONLINE", c.now())
	c.add(time.Minute)
	want("back online", 1)
	if _, err := service.SetOff(bg, driver, booking.ID, TripRequest{Position: pos(zoneLat, zoneLng)}); err != nil {
		t.Fatal(err)
	}
	f.link(van.charger, "OFFLINE", c.now())
	c.add(5 * time.Minute)
	want("lost again on the way", 2)
	f.link(van.charger, "ONLINE", c.now())
	c.add(time.Minute)
	if _, err := service.Arrived(bg, driver, booking.ID, TripRequest{Position: pos(customer.pin.Latitude, customer.pin.Longitude)}); err != nil {
		t.Fatal(err)
	}
	f.link(van.charger, "OFFLINE", c.now())
	c.add(5 * time.Minute)
	want("after arrival the Driver is at the charger", 2)
}

// A van whose charger is offline is neither shown nor bookable, and comes back
// by itself.
func TestOfflineVanIsNotBookablePostgres(t *testing.T) {
	f := newFixture(t)
	service, c := f.tripService()
	fine := f.van(f.zone.ID, zoneLat, zoneLng, 40)
	lost := f.van(f.zone.ID, zoneLat, zoneLng, 40)
	customer := f.customer("3000")
	before := search(t, service, customer, nil)
	if len(before.Items) != 2 {
		t.Fatalf("vans = %+v", before.Items)
	}
	f.link(lost.charger, "OFFLINE", time.Now().UTC().Add(-6*time.Minute))
	if _, _, err := service.CreateBooking(bg, customer.principal, uuid.NewString(), BookingRequest{SearchID: before.SearchID, UnitIDs: []uuid.UUID{lost.unitID}}); err == nil {
		t.Fatal("a van that went offline after the search was booked")
	}
	c.add(61 * time.Second) // the same search is answered from memory for a minute
	if after := search(t, service, customer, nil); len(after.Items) != 1 || after.Items[0].UnitID != fine.unitID {
		t.Fatalf("vans = %+v", after.Items)
	}
	f.link(lost.charger, "ONLINE", time.Now().UTC())
	c.add(61 * time.Second)
	if again := search(t, service, customer, nil); len(again.Items) != 2 {
		t.Fatalf("vans = %+v", again.Items)
	}
}
