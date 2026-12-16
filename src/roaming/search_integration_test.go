package roaming

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerauth"
	"github.com/google/uuid"
)

func wantAPIError(t *testing.T, err error, status int, code string) {
	t.Helper()
	var apiErr *customerauth.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != status || apiErr.Code != code {
		t.Fatalf("want %d %s, got %v", status, code, err)
	}
}

func (f *fixture) service(reuse time.Duration) *Service {
	return NewService(f.database, f.maps, f.customers, config.Roaming{SearchReuse: reuse})
}

func savedSearch(c testCustomer) SearchRequest {
	return SearchRequest{SavedVehicleID: &c.vehicleID, SavedAddressID: &c.addressID}
}

func TestSearchListsFiltersSortsAndReusesPostgres(t *testing.T) {
	f := newFixture(t)
	near := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40) // ~0.3 km road from the pin
	mid := f.van(f.zone.ID, zoneLat+0.04, zoneLng, 80)   // ~4.2 km road
	f.van(f.zone.ID, zoneLat+0.012, zoneLng+0.001, 5)    // spare below the floor: hidden
	customer := f.customer("2000")
	service := f.service(time.Minute)

	first, err := service.Search(bg, customer.principal, savedSearch(customer))
	if err != nil {
		t.Fatal(err)
	}
	if first.Reused || first.Zone == nil || first.Zone.Name != "Central" || first.MaxVans != 5 || first.Reason != nil {
		t.Fatalf("first search = %+v", first)
	}
	if len(first.Items) != 2 || first.Items[0].UnitID != near.unitID || first.Items[1].UnitID != mid.unitID {
		t.Fatalf("items = %+v", first.Items)
	}
	if first.Items[0].Quote.Slab.Ordinal != 1 || first.Items[1].Quote.Slab.Ordinal != 2 || first.Items[1].Quote.MinimumTotal.Total != "295.00" {
		t.Fatalf("quotes = %+v / %+v", first.Items[0].Quote, first.Items[1].Quote)
	}
	if first.Items[0].TopUpNeeded || first.ExpiresAt.Sub(first.CreatedAt) != SearchTapValidFor {
		t.Fatalf("card or expiry wrong: %+v", first)
	}

	// Same car and pin inside the reuse window: no new lookup, same list,
	// filters and sort applied to all of it.
	request := savedSearch(customer)
	request.Sort = SortMostCharge
	again, err := service.Search(bg, customer.principal, request)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Reused || again.SearchID != first.SearchID || again.Items[0].UnitID != mid.unitID {
		t.Fatalf("reuse/sort = %+v", again)
	}
	request.Filters = &SearchFilters{KM: &Range{Max: amount("3")}}
	filtered, err := service.Search(bg, customer.principal, request)
	if err != nil {
		t.Fatal(err)
	}
	if filtered.TotalItems != 1 || filtered.Items[0].UnitID != near.unitID {
		t.Fatalf("filter = %+v", filtered)
	}
	request.Filters, request.Page = nil, 2
	page2, err := service.Search(bg, customer.principal, request)
	if err != nil {
		t.Fatal(err)
	}
	if len(page2.Items) != 0 || page2.TotalPages != 1 || page2.TotalItems != 2 {
		t.Fatalf("page 2 = %+v", page2)
	}

	// Window 0 = always a fresh lookup, new search id; the old id can no
	// longer be tapped.
	fresh := f.service(0)
	one, err := fresh.Search(bg, customer.principal, savedSearch(customer))
	if err != nil {
		t.Fatal(err)
	}
	two, err := fresh.Search(bg, customer.principal, savedSearch(customer))
	if err != nil {
		t.Fatal(err)
	}
	if one.Reused || two.Reused || one.SearchID == two.SearchID {
		t.Fatalf("fresh = %v %v", one.SearchID, two.SearchID)
	}
	if _, err := fresh.tappableSearch(customer.principal, one.SearchID, time.Now()); !errors.Is(err, errSearchExpired) {
		t.Fatalf("old search tappable: %v", err)
	}
	if _, err := fresh.tappableSearch(customer.principal, two.SearchID, time.Now()); err != nil {
		t.Fatalf("latest search not tappable: %v", err)
	}
	if _, err := fresh.tappableSearch(customer.principal, two.SearchID, time.Now().Add(SearchTapValidFor)); !errors.Is(err, errSearchExpired) {
		t.Fatalf("2-minute-old search tappable: %v", err)
	}

	// Low wallet: the card says a top-up is needed.
	poor := f.customer("100")
	low, err := service.Search(bg, poor.principal, savedSearch(poor))
	if err != nil {
		t.Fatal(err)
	}
	if !low.Items[0].TopUpNeeded {
		t.Fatalf("top-up flag not set: %+v", low.Items[0])
	}
}

func TestSearchRefusalsAndEmptyAnswersPostgres(t *testing.T) {
	f := newFixture(t)
	customer := f.customer("2000")
	service := f.service(time.Minute)

	// No van in the Zone.
	empty, err := service.Search(bg, customer.principal, savedSearch(customer))
	if err != nil {
		t.Fatal(err)
	}
	if empty.Reason == nil || *empty.Reason != ReasonNoVanAvailable || len(empty.Items) != 0 || empty.Zone == nil {
		t.Fatalf("empty = %+v", empty)
	}

	// Pin outside every Zone.
	far := customer.principal
	lat, lng := zoneLat+1, zoneLng
	outside, err := service.Search(bg, far, SearchRequest{SavedVehicleID: &customer.vehicleID, TemporaryAddress: &customerauth.CowAddressFields{
		Label: "Trip", Line1: "1 Far Road", City: "Asansol", State: "West Bengal", PostalCode: "713301", CountryCode: "IN", Latitude: &lat, Longitude: &lng}})
	if err != nil {
		t.Fatal(err)
	}
	if outside.Reason == nil || *outside.Reason != ReasonOutsideServiceArea || outside.Zone != nil || outside.MaxVans != 1 {
		t.Fatalf("outside = %+v", outside)
	}

	_, err = service.Search(bg, customer.principal, SearchRequest{SavedVehicleID: &customer.vehicleID, TemporaryAddress: &customerauth.CowAddressFields{
		Label: "Trip", Line1: "1 Road", City: "Kolkata", State: "West Bengal", PostalCode: "700001", CountryCode: "IN"}})
	wantAPIError(t, err, http.StatusUnprocessableEntity, "address_pin_required")

	request := savedSearch(customer)
	request.Sort = "cheapest"
	_, err = service.Search(bg, customer.principal, request)
	wantAPIError(t, err, http.StatusBadRequest, "invalid_sort")

	request = savedSearch(customer)
	request.Filters = &SearchFilters{Total: &Range{Min: amount("500"), Max: amount("100")}}
	_, err = service.Search(bg, customer.principal, request)
	wantAPIError(t, err, http.StatusBadRequest, "invalid_filter")

	missing := uuid.New()
	_, err = service.Search(bg, customer.principal, SearchRequest{BookingID: &missing})
	wantAPIError(t, err, http.StatusNotFound, "booking_not_found")
	_, err = service.Search(bg, customer.principal, SearchRequest{BookingID: &missing, SavedVehicleID: &customer.vehicleID})
	wantAPIError(t, err, http.StatusBadRequest, "invalid_service_context")

	// A car without battery size cannot be listed.
	f.exec(`UPDATE vehicles SET battery_capacity_wh = NULL WHERE id = ?`, customer.vehicleID)
	_, err = service.Search(bg, customer.principal, savedSearch(customer))
	wantAPIError(t, err, http.StatusUnprocessableEntity, "vehicle_details_required")
}
