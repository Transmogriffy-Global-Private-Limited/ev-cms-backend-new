package roaming

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/maps"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Van search (ADR 0018 rules 5, 6, 25 to 28). One route: the backend decides
// whether the same customer's last result (same car, same pin, same booking)
// is still young enough to reuse (COW_ROAMING_SEARCH_REUSE_SECONDS) or
// whether to look up again. Sort, filters and page are applied to the whole
// result every time, so a filter always covers every van of the search.
const (
	SearchPageSize = 10
	// SearchTapValidFor is how long a search may be tapped: a tap names the
	// search whose prices the customer saw (the tap re-checks them fresh).
	SearchTapValidFor = 2 * time.Minute
	searchStoreMax    = 10000
)

// Sorts (rule 25).
const (
	SortNearest        = "nearest"
	SortSoonest        = "soonest"
	SortMostCharge     = "most_charge"
	SortFastestCharger = "fastest_charger"
)

// Reasons for an empty van list.
const (
	ReasonOutsideServiceArea = "outside_service_area"
	ReasonNoVanAvailable     = "no_van_available"
)

// Range is a filter range; an empty side is open (rule 26).
type Range struct {
	Min *decimal.Decimal `json:"min,omitempty"`
	Max *decimal.Decimal `json:"max,omitempty"`
}

func (r *Range) holds(value decimal.Decimal) bool {
	if r == nil {
		return true
	}
	return (r.Min == nil || !value.LessThan(*r.Min)) && (r.Max == nil || !value.GreaterThan(*r.Max))
}

func (r *Range) valid() bool {
	if r == nil {
		return true
	}
	if (r.Min != nil && r.Min.IsNegative()) || (r.Max != nil && r.Max.IsNegative()) {
		return false
	}
	return r.Min == nil || r.Max == nil || !r.Min.GreaterThan(*r.Max)
}

// SearchFilters are the list-only filters of rule 26.
type SearchFilters struct {
	KM         *Range `json:"km,omitempty"`
	Total      *Range `json:"total,omitempty"`
	SpareKWh   *Range `json:"spare_kwh,omitempty"`
	CarPercent *Range `json:"car_percent,omitempty"`
	PowerKW    *Range `json:"power_kw,omitempty"`
}

// SearchRequest is POST /api/v1/app/cow/roaming/searches.
type SearchRequest struct {
	BookingID        *uuid.UUID                         `json:"booking_id,omitempty"`
	SavedVehicleID   *uuid.UUID                         `json:"saved_vehicle_id,omitempty"`
	TemporaryVehicle *customerauth.CreateVehicleRequest `json:"temporary_vehicle,omitempty"`
	SavedAddressID   *uuid.UUID                         `json:"saved_address_id,omitempty"`
	TemporaryAddress *customerauth.CowAddressFields     `json:"temporary_address,omitempty"`
	Sort             string                             `json:"sort,omitempty"`
	Filters          *SearchFilters                     `json:"filters,omitempty"`
	Page             int                                `json:"page,omitempty"`
}

// Views.

type ZoneRef struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

// Amount is "X total (Y + Z% GST)".
type Amount struct {
	Total      string `json:"total"`
	Base       string `json:"base"`
	GST        string `json:"gst"`
	GSTPercent string `json:"gst_percent"`
}

type SlabView struct {
	Ordinal       int     `json:"ordinal"`
	Label         string  `json:"label"`
	MinimumCharge string  `json:"minimum_charge"`
	FromKM        string  `json:"from_km"`
	ToKM          *string `json:"to_km"`
}

type QuoteView struct {
	VisitFees     string `json:"visit_fees"`
	MinimumCharge string `json:"minimum_charge"`
	PricePerKWh   string `json:"price_per_kwh"`
	GSTPercent    string `json:"gst_percent"`
	GroupPrice    bool   `json:"group_price"`
	MinimumTotal  Amount `json:"minimum_total"`
	MinimumBuys   struct {
		KWh              string  `json:"kwh"`
		PercentOfBattery *string `json:"percent_of_battery"`
	} `json:"minimum_buys"`
	Slab SlabView `json:"slab"`
}

// VanCard is one van of the list (rule 27).
type VanCard struct {
	UnitID      uuid.UUID `json:"unit_id"`
	UnitCode    string    `json:"unit_code"`
	RoadKM      string    `json:"road_km"`
	MinutesAway int       `json:"minutes_away"`
	SpareKWh    string    `json:"spare_kwh"`
	MaxPowerKW  string    `json:"max_power_kw"`
	CarPercent  string    `json:"car_percent"`
	Quote       QuoteView `json:"quote"`
	TopUpNeeded bool      `json:"top_up_needed"`
}

// SearchView is the answer of the search route.
type SearchView struct {
	SearchID   uuid.UUID  `json:"search_id"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	Reused     bool       `json:"reused"`
	BookingID  *uuid.UUID `json:"booking_id"`
	Zone       *ZoneRef   `json:"zone"`
	Reason     *string    `json:"reason"`
	Sort       string     `json:"sort"`
	Page       int        `json:"page"`
	PageSize   int        `json:"page_size"`
	TotalItems int        `json:"total_items"`
	TotalPages int        `json:"total_pages"`
	MaxVans    int        `json:"max_vans_per_request"`
	Items      []VanCard  `json:"items"`
}

type searchOwner struct {
	cpoID      uuid.UUID
	customerID uuid.UUID
}

// searchResult is one customer's latest search, kept in server memory.
type searchResult struct {
	id        uuid.UUID
	key       string
	createdAt time.Time
	bookingID *uuid.UUID
	context   customerauth.CowServiceContextSnapshot
	pin       maps.Point
	car       Car
	zone      *ServiceZone
	answer    maps.Answer
	reason    string
	vans      []PricedVan
}

func (result *searchResult) find(unitID uuid.UUID) (PricedVan, bool) {
	for _, van := range result.vans {
		if van.Van.UnitID == unitID {
			return van, true
		}
	}
	return PricedVan{}, false
}

func fixed(value decimal.Decimal, places int32) string { return value.StringFixed(places) }

func amountView(base, gst, percent decimal.Decimal) Amount {
	return Amount{Total: fixed(base.Add(gst), 2), Base: fixed(base, 2), GST: fixed(gst, 2), GSTPercent: fixed(percent, 2)}
}

func kmText(meters int) string {
	return decimal.NewFromInt(int64(meters)).Div(thousand).StringFixed(1)
}

func quoteView(quote Quote) QuoteView {
	view := QuoteView{
		VisitFees: fixed(quote.VisitFees, 2), MinimumCharge: fixed(quote.MinimumCharge, 2), PricePerKWh: fixed(quote.PricePerKWh, 2),
		GSTPercent: fixed(quote.GSTPercent, 2), GroupPrice: quote.GroupPrice,
		MinimumTotal: amountView(quote.MinimumBase, quote.MinimumGST, quote.GSTPercent),
		Slab: SlabView{Ordinal: quote.SlabOrdinal, Label: fmt.Sprintf("Slab %d, min ₹%s", quote.SlabOrdinal, fixed(quote.MinimumCharge, 2)),
			MinimumCharge: fixed(quote.MinimumCharge, 2), FromKM: kmText(quote.SlabFromMeters)},
	}
	if quote.SlabToMeters != nil {
		to := kmText(*quote.SlabToMeters)
		view.Slab.ToKM = &to
	}
	view.MinimumBuys.KWh = decimal.NewFromInt(quote.MinimumBuysWh).Div(thousand).StringFixed(1)
	if quote.MinimumBuysWh > 0 && !quote.MinimumBuysPercent.IsZero() {
		percent := fixed(quote.MinimumBuysPercent, 0)
		view.MinimumBuys.PercentOfBattery = &percent
	}
	return view
}

func carPercent(spareWh, capacityWh int64) decimal.Decimal {
	if capacityWh <= 0 {
		return decimal.Zero
	}
	return decimal.NewFromInt(spareWh).Mul(hundred).Div(decimal.NewFromInt(capacityWh)).Round(0)
}

func minutes(seconds int) int { return int(math.Ceil(float64(seconds) / 60)) }

func (service *Service) card(van PricedVan, car Car, money decimal.Decimal) VanCard {
	return VanCard{
		UnitID: van.Van.UnitID, UnitCode: van.Van.UnitCode, RoadKM: kmText(van.Leg.DistanceMeters), MinutesAway: minutes(van.Leg.DurationSeconds),
		SpareKWh: decimal.NewFromInt(van.Van.SpareWh).Div(thousand).StringFixed(1), MaxPowerKW: decimal.NewFromFloat(van.Van.MaxPowerKW).StringFixed(1),
		CarPercent: fixed(carPercent(van.Van.SpareWh, car.CapacityWh), 0), Quote: quoteView(van.Quote),
		TopUpNeeded: money.LessThan(van.Quote.MinimumTotal),
	}
}

func validSort(value string) bool {
	switch value {
	case SortNearest, SortSoonest, SortMostCharge, SortFastestCharger:
		return true
	}
	return false
}

// carFromSnapshot checks the car has what ROAMING needs (rule 5).
func carFromSnapshot(snapshot customerauth.CowVehicleSnapshot) (Car, error) {
	if snapshot.BatteryCapacityWh == nil || *snapshot.BatteryCapacityWh <= 0 || snapshot.ConnectorTypes == nil || len(*snapshot.ConnectorTypes) == 0 {
		return Car{}, errVehicleDetails
	}
	return Car{CapacityWh: *snapshot.BatteryCapacityWh, ConnectorTypes: append([]string{}, *snapshot.ConnectorTypes...)}, nil
}

func pinFromSnapshot(snapshot customerauth.CowAddressSnapshot) (maps.Point, error) {
	if snapshot.Latitude == nil || snapshot.Longitude == nil {
		return maps.Point{}, errAddressPin
	}
	pin := maps.Point{Latitude: *snapshot.Latitude, Longitude: *snapshot.Longitude}
	if !pin.Valid() {
		return maps.Point{}, errAddressPin
	}
	return pin, nil
}

func searchKey(bookingID *uuid.UUID, car Car, pin maps.Point, groupID *uuid.UUID) string {
	booking, group := "", ""
	if bookingID != nil {
		booking = bookingID.String()
	}
	if groupID != nil {
		group = groupID.String()
	}
	connectors := append([]string{}, car.ConnectorTypes...)
	sort.Strings(connectors)
	return fmt.Sprintf("%s|%s|%d|%s|%.6f|%.6f", booking, group, car.CapacityWh, strings.ToUpper(strings.Join(connectors, ",")), pin.Latitude, pin.Longitude)
}

// Search answers the van list.
func (service *Service) Search(ctx context.Context, principal customerauth.Principal, request SearchRequest) (SearchView, error) {
	ctx = requireContext(ctx)
	sortBy := strings.TrimSpace(request.Sort)
	if sortBy == "" {
		sortBy = SortNearest
	}
	if !validSort(sortBy) {
		return SearchView{}, apiError(http.StatusBadRequest, "invalid_sort", "sort must be nearest, soonest, most_charge or fastest_charger.")
	}
	page := request.Page
	if page == 0 {
		page = 1
	}
	if page < 1 || page > 1000 {
		return SearchView{}, apiError(http.StatusBadRequest, "invalid_page", "page must be 1 or more.")
	}
	if filters := request.Filters; filters != nil {
		for _, r := range []*Range{filters.KM, filters.Total, filters.SpareKWh, filters.CarPercent, filters.PowerKW} {
			if !r.valid() {
				return SearchView{}, apiError(http.StatusBadRequest, "invalid_filter", "A filter value is negative or its min is above its max.")
			}
		}
	}
	if err := service.customers.RequireCowCustomer(ctx, service.database.WithContext(ctx), principal, false); err != nil {
		return SearchView{}, err
	}

	var snapshot customerauth.CowServiceContextSnapshot
	if request.BookingID != nil {
		if request.SavedVehicleID != nil || request.TemporaryVehicle != nil || request.SavedAddressID != nil || request.TemporaryAddress != nil {
			return SearchView{}, apiError(http.StatusBadRequest, "invalid_service_context", "Send either booking_id or the car and address, not both.")
		}
		booking, err := service.loadCustomerBooking(service.database.WithContext(ctx), principal, *request.BookingID, false)
		if err != nil {
			return SearchView{}, err
		}
		if booking.ClosedAt != nil {
			return SearchView{}, errBookingNotOpen
		}
		if snapshot, err = booking.serviceContext(); err != nil {
			return SearchView{}, err
		}
	} else {
		var err error
		snapshot, err = service.customers.BuildCowServiceContext(ctx, principal, customerauth.CowServiceContextInput{
			SavedVehicleID: request.SavedVehicleID, TemporaryVehicle: request.TemporaryVehicle,
			SavedAddressID: request.SavedAddressID, TemporaryAddress: request.TemporaryAddress,
		})
		if err != nil {
			return SearchView{}, err
		}
	}
	car, err := carFromSnapshot(snapshot.Vehicle)
	if err != nil {
		return SearchView{}, err
	}
	pin, err := pinFromSnapshot(snapshot.Address)
	if err != nil {
		return SearchView{}, err
	}

	owner := searchOwner{cpoID: principal.CPOID, customerID: principal.CustomerID}
	key := searchKey(request.BookingID, car, pin, principal.Customer.UserGroupID)
	now := service.now()
	result, reused := service.reusableSearch(owner, key, now)
	if !reused {
		result, err = service.runSearch(ctx, principal, request.BookingID, snapshot, car, pin, now)
		if err != nil {
			return SearchView{}, err
		}
		result.key = key
		service.keepSearch(owner, result, now)
	}
	money, err := customerauth.BookingMoney(service.database.WithContext(ctx), principal.CPOID, principal.CustomerID, principal.Wallet.ID, false)
	if err != nil {
		return SearchView{}, err
	}
	return service.searchView(result, reused, sortBy, request.Filters, page, money, now), nil
}

func (service *Service) reusableSearch(owner searchOwner, key string, now time.Time) (*searchResult, bool) {
	service.mu.Lock()
	defer service.mu.Unlock()
	last, ok := service.searches[owner]
	if !ok || last.key != key || service.searchReuse <= 0 || now.Sub(last.createdAt) >= service.searchReuse {
		return nil, false
	}
	return last, true
}

func (service *Service) keepSearch(owner searchOwner, result *searchResult, now time.Time) {
	service.mu.Lock()
	defer service.mu.Unlock()
	if len(service.searches) >= searchStoreMax {
		for other, kept := range service.searches {
			if now.Sub(kept.createdAt) >= SearchTapValidFor {
				delete(service.searches, other)
			}
		}
	}
	service.searches[owner] = result
}

// tappableSearch returns the customer's search named by id, if it is the
// latest one and young enough to tap.
func (service *Service) tappableSearch(principal customerauth.Principal, searchID uuid.UUID, now time.Time) (*searchResult, error) {
	service.mu.Lock()
	defer service.mu.Unlock()
	last, ok := service.searches[searchOwner{cpoID: principal.CPOID, customerID: principal.CustomerID}]
	if !ok || last.id != searchID || now.Sub(last.createdAt) >= SearchTapValidFor {
		return nil, errSearchExpired
	}
	return last, nil
}

func (service *Service) runSearch(ctx context.Context, principal customerauth.Principal, bookingID *uuid.UUID, snapshot customerauth.CowServiceContextSnapshot, car Car, pin maps.Point, now time.Time) (*searchResult, error) {
	result := &searchResult{id: uuid.New(), createdAt: now, bookingID: bookingID, context: snapshot, pin: pin, car: car}
	database := service.database.WithContext(ctx)
	var zone ServiceZone
	var ok bool
	var err error
	if bookingID != nil {
		// A booking keeps its Zone.
		var zoneIDs []uuid.UUID
		if err := database.Raw(`SELECT zone_id FROM cow_roaming_bookings WHERE cpo_id = ? AND id = ?`, principal.CPOID, *bookingID).Scan(&zoneIDs).Error; err != nil {
			return nil, err
		}
		if len(zoneIDs) == 1 {
			zone, ok, err = LoadServiceZone(database, principal.CPOID, zoneIDs[0], principal.Customer.UserGroupID, now)
		}
	} else {
		zone, ok, err = ZoneForPin(database, principal.CPOID, pin, principal.Customer.UserGroupID, now)
	}
	if err != nil {
		return nil, err
	}
	if !ok {
		result.reason = ReasonOutsideServiceArea
		return result, nil
	}
	result.zone = &zone
	exclude := map[uuid.UUID]bool{}
	if bookingID != nil {
		var tried []uuid.UUID
		if err := database.Raw(`SELECT DISTINCT unit_id FROM cow_roaming_booking_vans WHERE cpo_id = ? AND booking_id = ?`, principal.CPOID, *bookingID).Scan(&tried).Error; err != nil {
			return nil, err
		}
		for _, id := range tried {
			exclude[id] = true
		}
	}
	priced, err := PriceVans(ctx, database, service.maps, PriceRequest{CPOID: principal.CPOID, CustomerID: principal.CustomerID, Zone: zone, Pin: pin, Car: car, Exclude: exclude, Now: now})
	if err != nil {
		return nil, mapsError(err)
	}
	result.answer, result.vans = priced.Answer, priced.Vans
	if len(result.vans) == 0 {
		result.reason = ReasonNoVanAvailable
	}
	return result, nil
}

func (service *Service) searchView(result *searchResult, reused bool, sortBy string, filters *SearchFilters, page int, money decimal.Decimal, now time.Time) SearchView {
	view := SearchView{SearchID: result.id, CreatedAt: result.createdAt, ExpiresAt: result.createdAt.Add(SearchTapValidFor), Reused: reused,
		BookingID: result.bookingID, Sort: sortBy, Page: page, PageSize: SearchPageSize, Items: []VanCard{}, MaxVans: 1}
	if result.zone != nil {
		view.Zone = &ZoneRef{ID: result.zone.ID, Name: result.zone.Name}
		view.MaxVans = result.zone.Settings.MultiOfferMaxVans
	}
	if result.reason != "" {
		reason := result.reason
		view.Reason = &reason
	}
	kept := make([]PricedVan, 0, len(result.vans))
	for _, van := range result.vans {
		if filters != nil {
			km := decimal.NewFromInt(int64(van.Leg.DistanceMeters)).Div(thousand)
			spare := decimal.NewFromInt(van.Van.SpareWh).Div(thousand)
			if !filters.KM.holds(km) || !filters.Total.holds(van.Quote.MinimumTotal) || !filters.SpareKWh.holds(spare) ||
				!filters.CarPercent.holds(carPercent(van.Van.SpareWh, result.car.CapacityWh)) || !filters.PowerKW.holds(decimal.NewFromFloat(van.Van.MaxPowerKW)) {
				continue
			}
		}
		kept = append(kept, van)
	}
	sort.SliceStable(kept, func(i, j int) bool {
		a, b := kept[i], kept[j]
		switch sortBy {
		case SortSoonest:
			if a.Leg.DurationSeconds != b.Leg.DurationSeconds {
				return a.Leg.DurationSeconds < b.Leg.DurationSeconds
			}
		case SortMostCharge:
			if a.Van.SpareWh != b.Van.SpareWh {
				return a.Van.SpareWh > b.Van.SpareWh
			}
		case SortFastestCharger:
			if a.Van.MaxPowerKW != b.Van.MaxPowerKW {
				return a.Van.MaxPowerKW > b.Van.MaxPowerKW
			}
		}
		if a.Leg.DistanceMeters != b.Leg.DistanceMeters {
			return a.Leg.DistanceMeters < b.Leg.DistanceMeters
		}
		return a.Van.UnitCode < b.Van.UnitCode
	})
	view.TotalItems = len(kept)
	view.TotalPages = (len(kept) + SearchPageSize - 1) / SearchPageSize
	start := (page - 1) * SearchPageSize
	for i := start; i < len(kept) && i < start+SearchPageSize; i++ {
		view.Items = append(view.Items, service.card(kept[i], result.car, money))
	}
	return view
}

// decodeStrict decodes one JSON object with no unknown fields.
func decodeStrict(body []byte, target any) error {
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if decoder.More() {
		return fmt.Errorf("more than one JSON value")
	}
	return nil
}
