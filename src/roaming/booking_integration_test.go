package roaming

import (
	"bytes"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/google/uuid"
)

// bookingService is a service with messages and a code key, as in main.go.
func (f *fixture) bookingService() *Service {
	f.t.Helper()
	box, err := security.NewSecretBox("test-code-key", bytes.Repeat([]byte{7}, 32))
	f.must(err)
	events := operationalrealtime.New(f.database, config.Platform{EventRetention: time.Hour})
	f.fleet.WithNotifier(notify.New(events))
	return NewService(f.database, f.maps, f.customers, config.Roaming{SearchReuse: time.Minute}).WithNotifier(notify.New(events)).WithCodeBox(box)
}

func driverOf(f *fixture, van testVan) driverauth.Principal {
	return driverauth.Principal{DriverID: van.driverID, CPOID: f.cpo.ID}
}

type eventRow struct {
	EventType  string     `gorm:"column:event_type"`
	CustomerID *uuid.UUID `gorm:"column:customer_id"`
	DriverID   *uuid.UUID `gorm:"column:driver_id"`
	Data       string     `gorm:"column:data"`
}

func (f *fixture) events(resourceID uuid.UUID) []eventRow {
	f.t.Helper()
	var rows []eventRow
	f.must(f.database.Raw(`SELECT event_type, customer_id, driver_id, data::text AS data FROM operational_events WHERE cpo_id = ? AND resource_id = ? ORDER BY id`,
		f.cpo.ID, resourceID.String()).Scan(&rows).Error)
	return rows
}

func countType(rows []eventRow, eventType string) int {
	n := 0
	for _, row := range rows {
		if row.EventType == eventType {
			n++
		}
	}
	return n
}

func (f *fixture) holdAmount(bookingID uuid.UUID) (string, string) {
	f.t.Helper()
	var rows []holdRow
	f.must(f.database.Where("booking_id = ?", bookingID).Find(&rows).Error)
	if len(rows) != 1 {
		f.t.Fatalf("holds = %d", len(rows))
	}
	return rows[0].Amount.StringFixed(2), rows[0].Status
}

func search(t *testing.T, service *Service, c testCustomer, bookingID *uuid.UUID) SearchView {
	t.Helper()
	request := savedSearch(c)
	if bookingID != nil {
		request = SearchRequest{BookingID: bookingID}
	}
	view, err := service.Search(bg, c.principal, request)
	if err != nil {
		t.Fatal(err)
	}
	return view
}

var sixDigits = regexp.MustCompile(`^[0-9]{6}$`)

func TestOneVanBookingAcceptAndReleasePostgres(t *testing.T) {
	f := newFixture(t)
	near := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)
	customer := f.customer("2000")
	service := f.bookingService()
	list := search(t, service, customer, nil)

	_, _, err := service.CreateBooking(bg, customer.principal, "", BookingRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{near.unitID}})
	wantAPIError(t, err, http.StatusBadRequest, "idempotency_key_required")
	_, _, err = service.CreateBooking(bg, customer.principal, "k1", BookingRequest{SearchID: uuid.New(), UnitIDs: []uuid.UUID{near.unitID}})
	wantAPIError(t, err, http.StatusConflict, "search_expired")

	booking, created, err := service.CreateBooking(bg, customer.principal, "k1", BookingRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{near.unitID}})
	if err != nil || !created {
		t.Fatalf("create: %v %v", created, err)
	}
	if booking.Status != StatusOffered || len(booking.Offers) != 1 || booking.Van != nil || booking.Code != nil || booking.Version != 1 ||
		strings.Join(booking.AllowedActions, ",") != ActionCancel || booking.Zone.Name != "Central" {
		t.Fatalf("booking = %+v", booking)
	}
	// Slab 1: F 100 + M 100 = 200 + 18% = 236; hold = F + 20/kWh x 36 kWh
	// spare (40 x 0.9) = 100 + 720 = 820 + 18% = 967.60 + B 50 = 1017.60.
	if booking.Offers[0].Quote.MinimumTotal.Total != "236.00" || booking.Hold.Amount != "1017.60" || booking.Hold.Status != HoldHeld {
		t.Fatalf("money = %+v hold %+v", booking.Offers[0].Quote, booking.Hold)
	}

	again, created, err := service.CreateBooking(bg, customer.principal, "k1", BookingRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{near.unitID}})
	if err != nil || created || again.ID != booking.ID {
		t.Fatalf("repeat: %v %v %v", again.ID, created, err)
	}
	_, err = service.PickAgain(bg, customer.principal, booking.ID, "k1", PickRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{near.unitID}, Version: 1})
	wantAPIError(t, err, http.StatusConflict, "idempotency_key_reused")
	list = search(t, service, customer, nil)
	_, _, err = service.CreateBooking(bg, customer.principal, "k2", BookingRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{near.unitID}})
	wantAPIError(t, err, http.StatusConflict, "roaming_booking_open")
	current, err := service.GetCurrentBooking(bg, customer.principal)
	if err != nil || current.Booking == nil || current.Booking.ID != booking.ID {
		t.Fatalf("current = %+v %v", current, err)
	}

	// The van is hidden from every other customer while offered.
	other := f.customer("2000")
	if list := search(t, service, other, nil); len(list.Items) != 0 {
		t.Fatalf("offered van listed to another customer: %+v", list.Items)
	}

	driver := driverOf(f, near)
	offer, err := service.GetDriverCurrent(bg, driver)
	if err != nil || offer.Offer == nil || offer.Job != nil || offer.Offer.BookingID != booking.ID || offer.Offer.Area != "Kolkata" {
		t.Fatalf("driver current = %+v %v", offer, err)
	}
	_, err = service.AcceptOffer(bg, driverauth.Principal{DriverID: uuid.New(), CPOID: f.cpo.ID}, offer.Offer.OfferID)
	wantAPIError(t, err, http.StatusNotFound, "offer_not_found")

	accepted, err := service.AcceptOffer(bg, driver, offer.Offer.OfferID)
	if err != nil || accepted.Offer != nil || accepted.Job == nil || accepted.Job.Customer.FirstName != "Asha" || accepted.Job.Place.Line1 != "5 Lake Road" {
		t.Fatalf("accept = %+v %v", accepted, err)
	}
	if _, err := service.AcceptOffer(bg, driver, offer.Offer.OfferID); err != nil {
		t.Fatalf("repeat accept: %v", err)
	}
	view, err := service.GetBooking(bg, customer.principal, booking.ID)
	if err != nil {
		t.Fatal(err)
	}
	if view.Status != StatusAccepted || view.Code == nil || !sixDigits.MatchString(*view.Code) || view.Van == nil ||
		view.Van.Driver.FirstName != "Ravi" || view.Van.Position == nil || len(view.Offers) != 0 || view.Hold.Amount != "1017.60" {
		t.Fatalf("accepted view = %+v", view)
	}
	code := *view.Code
	var stored []byte
	f.must(f.database.Raw(`SELECT code_ciphertext FROM cow_roaming_bookings WHERE id = ?`, booking.ID).Row().Scan(&stored))
	if bytes.Contains(stored, []byte(code)) {
		t.Fatal("code stored in plain text")
	}

	// Location push: a Driver reading reaches only this customer.
	lat, lng := zoneLat+0.011, zoneLng
	if _, err := f.fleet.RecordDriverUnitTelemetry(bg, driver, cowfleet.DriverTelemetryRequest{TelemetryRequest: cowfleet.TelemetryRequest{Latitude: &lat, Longitude: &lng}}); err != nil {
		t.Fatal(err)
	}
	events := f.events(booking.ID)
	for _, row := range events {
		if strings.Contains(row.Data, code) {
			t.Fatalf("code in event %s", row.EventType)
		}
		switch row.EventType {
		case notify.DriverRoamingOffer:
			if row.DriverID == nil || *row.DriverID != near.driverID || row.CustomerID != nil {
				t.Fatalf("offer event scope: %+v", row)
			}
		case notify.CustomerBookingAccepted, notify.CustomerBookingChanged, notify.CustomerBookingVanLocation:
			if row.CustomerID == nil || *row.CustomerID != customer.principal.CustomerID || row.DriverID != nil {
				t.Fatalf("customer event scope: %+v", row)
			}
		}
	}
	if countType(events, notify.DriverRoamingOffer) != 1 || countType(events, notify.CustomerBookingAccepted) != 1 ||
		countType(events, notify.CustomerBookingVanLocation) != 1 || countType(events, notify.OfficeBookingOfferChanged) != 2 {
		t.Fatalf("events = %+v", events)
	}

	// Driver gives it back before setting off: free, back at the list.
	released, err := service.ReleaseBooking(bg, driver, booking.ID)
	if err != nil || released.Job != nil {
		t.Fatalf("release = %+v %v", released, err)
	}
	if _, err := service.ReleaseBooking(bg, driver, booking.ID); err != nil {
		t.Fatalf("repeat release: %v", err)
	}
	view, err = service.GetBooking(bg, customer.principal, booking.ID)
	if err != nil {
		t.Fatal(err)
	}
	if view.Status != StatusPicking || view.LastOutcome == nil || *view.LastOutcome != OutcomeDriverReleased || view.Code != nil ||
		view.Van != nil || view.PickBy == nil || view.Hold.Status != HoldReleased || strings.Join(view.AllowedActions, ",") != "pick,cancel" {
		t.Fatalf("released view = %+v", view)
	}
	if countType(f.events(booking.ID), notify.CustomerBookingDriverCancel) != 1 {
		t.Fatal("customer not told about the release")
	}

	// The released van is not offered again in this booking.
	again2 := search(t, service, customer, &booking.ID)
	if again2.TotalItems != 0 {
		t.Fatalf("tried van listed again: %+v", again2.Items)
	}

	// Cancel: stale version refused, then free; a repeat answers the same.
	_, err = service.CancelBooking(bg, customer.principal, booking.ID, CancelRequest{Version: 1})
	wantAPIError(t, err, http.StatusConflict, "booking_changed")
	cancelled, err := service.CancelBooking(bg, customer.principal, booking.ID, CancelRequest{Version: view.Version})
	if err != nil || cancelled.Status != StatusCancelled || cancelled.ClosedAt == nil || len(cancelled.AllowedActions) != 0 {
		t.Fatalf("cancel = %+v %v", cancelled, err)
	}
	if _, err := service.CancelBooking(bg, customer.principal, booking.ID, CancelRequest{Version: view.Version}); err != nil {
		t.Fatalf("repeat cancel: %v", err)
	}
	if current, _ := service.GetCurrentBooking(bg, customer.principal); current.Booking != nil {
		t.Fatal("cancelled booking still current")
	}
}

func TestSeveralVansFirstAcceptWinsPostgres(t *testing.T) {
	f := newFixture(t)
	a := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)
	b := f.van(f.zone.ID, zoneLat+0.013, zoneLng, 80)
	c := f.van(f.zone.ID, zoneLat+0.014, zoneLng, 20)
	customer := f.customer("5000")
	service := f.bookingService()
	list := search(t, service, customer, nil)
	booking, _, err := service.CreateBooking(bg, customer.principal, "multi", BookingRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{a.unitID, b.unitID, c.unitID}})
	if err != nil {
		t.Fatal(err)
	}
	if len(booking.Offers) != 3 {
		t.Fatalf("offers = %+v", booking.Offers)
	}
	// Hold = the largest: van b (80 x 0.9 = 72 kWh, capped by the 60 kWh car):
	// 100 + 20 x 60 = 1300 + 18% = 1534 + 50 = 1584.
	if amount, status := f.holdAmount(booking.ID); amount != "1584.00" || status != HoldHeld {
		t.Fatalf("hold = %s %s", amount, status)
	}

	// b declines: hold shrinks to the largest still offered (a: 36 kWh).
	offerB, _ := service.GetDriverCurrent(bg, driverOf(f, b))
	reason := "  Stuck in traffic "
	if _, err := service.DeclineOffer(bg, driverOf(f, b), offerB.Offer.OfferID, DeclineRequest{Reason: &reason}); err != nil {
		t.Fatal(err)
	}
	if amount, _ := f.holdAmount(booking.ID); amount != "1017.60" {
		t.Fatalf("hold after decline = %s", amount)
	}
	var stored string
	f.must(f.database.Raw(`SELECT decline_reason FROM cow_roaming_booking_vans WHERE id = ?`, offerB.Offer.OfferID).Row().Scan(&stored))
	if stored != "Stuck in traffic" {
		t.Fatalf("reason = %q", stored)
	}
	view, _ := service.GetBooking(bg, customer.principal, booking.ID)
	if view.Status != StatusOffered || len(view.Offers) != 2 {
		t.Fatalf("after one decline = %+v", view)
	}

	// c accepts: a is withdrawn, not counted as a miss for its Driver.
	offerC, _ := service.GetDriverCurrent(bg, driverOf(f, c))
	if _, err := service.AcceptOffer(bg, driverOf(f, c), offerC.Offer.OfferID); err != nil {
		t.Fatal(err)
	}
	offerA, _ := service.GetDriverCurrent(bg, driverOf(f, a))
	if offerA.Offer != nil || offerA.Job != nil {
		t.Fatalf("a still sees the request: %+v", offerA)
	}
	var endReason string
	f.must(f.database.Raw(`SELECT state || ':' || end_reason FROM cow_roaming_booking_vans WHERE booking_id = ? AND unit_id = ?`, booking.ID, a.unitID).Row().Scan(&endReason))
	if endReason != VanCancelled+":"+EndOtherVanAccepted {
		t.Fatalf("a row = %s", endReason)
	}
	events := f.events(booking.ID)
	withdrawn := 0
	for _, row := range events {
		if row.EventType == notify.DriverRoamingOfferWithdrawn {
			withdrawn++
			if *row.DriverID != a.driverID {
				t.Fatalf("withdrawn sent to %v", row.DriverID)
			}
		}
	}
	if withdrawn != 1 {
		t.Fatalf("withdrawn = %d", withdrawn)
	}
	// c's hold: 20 x 0.9 = 18 kWh: 100 + 360 = 460 + 18% = 542.80 + 50 = 592.80.
	if amount, _ := f.holdAmount(booking.ID); amount != "592.80" {
		t.Fatalf("hold after accept = %s", amount)
	}
	_, err = service.AcceptOffer(bg, driverOf(f, a), offerA2(t, f, booking.ID, a.unitID))
	wantAPIError(t, err, http.StatusConflict, "offer_expired")
}

func offerA2(t *testing.T, f *fixture, bookingID, unitID uuid.UUID) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	f.must(f.database.Raw(`SELECT id FROM cow_roaming_booking_vans WHERE booking_id = ? AND unit_id = ?`, bookingID, unitID).Row().Scan(&id))
	return id
}

func TestBookingRefusalsPostgres(t *testing.T) {
	f := newFixture(t)
	a := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)
	b := f.van(f.zone.ID, zoneLat+0.013, zoneLng, 80)
	service := f.bookingService()

	// The wallet must cover every picked van's minimum (236).
	poor := f.customer("200")
	list := search(t, service, poor, nil)
	_, _, err := service.CreateBooking(bg, poor.principal, "p1", BookingRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{a.unitID}})
	wantAPIError(t, err, http.StatusConflict, "wallet_top_up_needed")

	customer := f.customer("400")
	list = search(t, service, customer, nil)
	_, _, err = service.CreateBooking(bg, customer.principal, "x", BookingRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{a.unitID, a.unitID}})
	wantAPIError(t, err, http.StatusBadRequest, "invalid_unit_ids")
	_, _, err = service.CreateBooking(bg, customer.principal, "x", BookingRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{uuid.New()}})
	wantAPIError(t, err, http.StatusBadRequest, "van_not_in_search")

	// Cap of vans per request (ROAMING setting, here 1).
	f.exec(`INSERT INTO cow_roaming_settings (id, cpo_id, multi_offer_max_vans, version, created_by_user_id, updated_by_user_id, created_at, updated_at)
        VALUES (?, ?, 1, 1, ?, ?, now(), now())`, uuid.New(), f.cpo.ID, f.owner.UserID, f.owner.UserID)
	service = f.bookingService()
	list = search(t, service, customer, nil)
	if list.MaxVans != 1 {
		t.Fatalf("max vans = %d", list.MaxVans)
	}
	_, _, err = service.CreateBooking(bg, customer.principal, "x", BookingRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{a.unitID, b.unitID}})
	wantAPIError(t, err, http.StatusBadRequest, "too_many_vans")

	// A small wallet caps the hold at what it can spend (400 - 0 buffer).
	booking, _, err := service.CreateBooking(bg, customer.principal, "x", BookingRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{b.unitID}})
	if err != nil {
		t.Fatal(err)
	}
	if booking.Hold.Amount != "400.00" {
		t.Fatalf("capped hold = %s", booking.Hold.Amount)
	}

	// The price went up after the search: refused.
	other := f.customer("2000")
	list = search(t, service, other, nil)
	f.exec(`UPDATE cow_roaming_booking_vans SET state = 'CANCELLED', ended_at = now(), end_reason = 'TEST' WHERE booking_id = ?`, booking.ID)
	f.exec(`UPDATE cow_zone_price_slabs SET minimum_charge = minimum_charge + 50`)
	_, _, err = service.CreateBooking(bg, other.principal, "y", BookingRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{a.unitID}})
	wantAPIError(t, err, http.StatusConflict, "quote_changed")
	f.exec(`UPDATE cow_zone_price_slabs SET minimum_charge = minimum_charge - 50`)

	// A Driver whose shift ended cannot accept.
	list = search(t, service, other, nil)
	offered, _, err := service.CreateBooking(bg, other.principal, "z", BookingRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{a.unitID}})
	if err != nil {
		t.Fatal(err)
	}
	f.exec(`UPDATE cow_driver_duty_sessions SET ended_at = now(), end_reason = 'DRIVER' WHERE driver_id = ?`, a.driverID)
	_, err = service.AcceptOffer(bg, driverOf(f, a), offerA2(t, f, offered.ID, a.unitID))
	wantAPIError(t, err, http.StatusConflict, "duty_not_active")
}

func TestWorkerExpiresAbandonsAndReleasesPostgres(t *testing.T) {
	f := newFixture(t)
	a := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)
	b := f.van(f.zone.ID, zoneLat+0.013, zoneLng, 80)
	customer := f.customer("2000")
	service := f.bookingService()
	list := search(t, service, customer, nil)
	booking, _, err := service.CreateBooking(bg, customer.principal, "w1", BookingRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{a.unitID}})
	if err != nil {
		t.Fatal(err)
	}
	// Sweep is global (other tests' bookings share the database): assert on
	// this booking only.
	if _, err := service.Sweep(bg); err != nil {
		t.Fatal(err)
	}
	if early, _ := service.GetBooking(bg, customer.principal, booking.ID); early.Status != StatusOffered {
		t.Fatalf("early sweep changed the booking: %s", early.Status)
	}

	// 2 minutes pass: the offer expires, the customer is back at the list.
	base := time.Now().UTC()
	service.now = func() time.Time { return base.Add(2*time.Minute + time.Second) }
	if n, err := service.Sweep(bg); err != nil || n < 1 {
		t.Fatalf("expiry sweep = %d %v", n, err)
	}
	view, _ := service.GetBooking(bg, customer.principal, booking.ID)
	if view.Status != StatusPicking || *view.LastOutcome != OutcomeExpired || view.Hold.Status != HoldReleased {
		t.Fatalf("expired = %+v", view)
	}
	_, err = service.AcceptOffer(bg, driverOf(f, a), offerA2(t, f, booking.ID, a.unitID))
	wantAPIError(t, err, http.StatusConflict, "offer_expired")

	// Pick again from a search for this booking (a is not listed again).
	service.now = func() time.Time { return time.Now().UTC() }
	list = search(t, service, customer, &booking.ID)
	if list.TotalItems != 1 || list.Items[0].UnitID != b.unitID {
		t.Fatalf("pick-again list = %+v", list.Items)
	}
	_, err = service.PickAgain(bg, customer.principal, booking.ID, "w2", PickRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{b.unitID}, Version: 1})
	wantAPIError(t, err, http.StatusConflict, "booking_changed")
	picked, err := service.PickAgain(bg, customer.principal, booking.ID, "w2", PickRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{b.unitID}, Version: view.Version})
	if err != nil || picked.Status != StatusOffered || picked.LastOutcome != nil || picked.Hold.Status != HoldHeld {
		t.Fatalf("pick again = %+v %v", picked, err)
	}

	// b accepts, then its Driver's shift ends: given back by the worker.
	offer, _ := service.GetDriverCurrent(bg, driverOf(f, b))
	if _, err := service.AcceptOffer(bg, driverOf(f, b), offer.Offer.OfferID); err != nil {
		t.Fatal(err)
	}
	f.exec(`UPDATE cow_driver_duty_sessions SET ended_at = now(), end_reason = 'DRIVER' WHERE driver_id = ?`, b.driverID)
	if n, err := service.Sweep(bg); err != nil || n < 1 {
		t.Fatalf("off-shift sweep = %d %v", n, err)
	}
	view, _ = service.GetBooking(bg, customer.principal, booking.ID)
	if view.Status != StatusPicking || *view.LastOutcome != OutcomeDriverOffShift || view.Code != nil {
		t.Fatalf("off shift = %+v", view)
	}

	// 10 idle minutes at the list: abandoned, office told.
	service.now = func() time.Time { return time.Now().UTC().Add(AbandonAfter + time.Second) }
	if n, err := service.Sweep(bg); err != nil || n < 1 {
		t.Fatalf("abandon sweep = %d %v", n, err)
	}
	view, _ = service.GetBooking(bg, customer.principal, booking.ID)
	if view.Status != StatusAbandoned || view.ClosedAt == nil || *view.CloseReason != CloseIdle {
		t.Fatalf("abandoned = %+v", view)
	}
	if countType(f.events(booking.ID), notify.OfficeBookingAbandoned) != 1 {
		t.Fatal("office not told")
	}
}
