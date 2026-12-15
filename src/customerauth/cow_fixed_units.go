package customerauth

import (
	"context"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// Nearby CoW FIXED Units (slice 11b): GET /api/v1/app/cow/fixed-units.
const (
	cowFixedUnitsDefaultRadiusKM = 10.0
	cowFixedUnitsMaxRadiusKM     = 50.0
	cowFixedUnitsDefaultLimit    = 20
	cowFixedUnitsMaxLimit        = 50
)

// CustomerCowSpotView is a FIXED van's spot as customers see it. Away is
// true when the van's fresh GPS is more than 150 m from the spot.
type CustomerCowSpotView struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	Label     string  `json:"label"`
	Away      bool    `json:"away"`
}

func customerCowSpot(spot *cowfleet.FixedSpot) *CustomerCowSpotView {
	if spot == nil {
		return nil
	}
	return &CustomerCowSpotView{Latitude: spot.Latitude, Longitude: spot.Longitude, Label: spot.Label, Away: spot.Away}
}

// CustomerCowLocationView is the point a FIXED van is shown at: its spot
// (source SPOT) or, without a spot or when away from it, its latest GPS
// reading (source GPS).
type CustomerCowLocationView struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	Source    string  `json:"source"`
}

// CustomerCowChargeView is a van's latest battery reading as customers see
// it: usable kWh after the charging loss (cowfleet.ChargeLossFactor), the
// battery percent, and when it was read. A stale reading (older than
// cowfleet.StaleAfter) carries stale true and no numbers.
type CustomerCowChargeView struct {
	UsableKWH  *float64  `json:"usable_kwh"`
	Percent    *float64  `json:"percent"`
	ObservedAt time.Time `json:"observed_at"`
	Stale      bool      `json:"stale"`
}

func customerCowCharge(charge cowfleet.VanCharge) CustomerCowChargeView {
	view := CustomerCowChargeView{ObservedAt: charge.ObservedAt, Stale: charge.Stale}
	if !charge.Stale {
		usable, percent := charge.UsableKWH, charge.Percent
		view.UsableKWH, view.Percent = &usable, &percent
	}
	return view
}

// CustomerCowFixedChargerView is the charger of a nearby FIXED van with the
// same availability and chargeability fields as the QR view.
type CustomerCowFixedChargerView struct {
	ID                    uuid.UUID               `json:"id"`
	ChargerID             string                  `json:"charger_id"`
	ChargerName           string                  `json:"charger_name,omitempty"`
	MaxPowerKW            float64                 `json:"max_power_kw"`
	Availability          string                  `json:"availability"`
	AvailabilityFreshness string                  `json:"availability_freshness"`
	CanCharge             bool                    `json:"can_charge"`
	ChargeabilityReason   string                  `json:"chargeability_reason"`
	Connectors            []CustomerConnectorView `json:"connectors"`
}

// CustomerCowFixedUnitView is one sellable FIXED van near the customer.
type CustomerCowFixedUnitView struct {
	Unit       CustomerCowUnitView         `json:"unit"`
	Zone       CustomerCowZoneView         `json:"zone"`
	Location   CustomerCowLocationView     `json:"location"`
	Spot       *CustomerCowSpotView        `json:"spot"`
	LastSeenAt time.Time                   `json:"last_seen_at"`
	DistanceKM float64                     `json:"distance_km"`
	Charge     CustomerCowChargeView       `json:"charge"`
	Price      CustomerPriceResponse       `json:"price"`
	Charger    CustomerCowFixedChargerView `json:"charger"`
}

// CustomerCowFixedUnitsResponse lists nearby sellable FIXED vans, nearest
// first.
type CustomerCowFixedUnitsResponse struct {
	Items    []CustomerCowFixedUnitView `json:"items"`
	RadiusKM float64                    `json:"radius_km"`
}

// CustomerCowFixedUnitsQuery: lat and lng are required; radius_km defaults
// to 10 (above 0, at most 50); limit defaults to 20 (1 to 50).
type CustomerCowFixedUnitsQuery struct {
	Latitude  *float64
	Longitude *float64
	RadiusKM  *float64
	Limit     *int
}

func validCoordinate(value *float64, limit float64) bool {
	return value != nil && !math.IsNaN(*value) && !math.IsInf(*value, 0) && *value >= -limit && *value <= limit
}

// ListCustomerCowFixedUnits lists the CPO's FIXED vans near the customer that
// can sell now: they pass the FIXED start gate, have a battery reading at
// most cowfleet.StaleAfter old, and the Zone has a FIXED price for the
// customer's group. CoW off for the customer answers 404
// cow_not_available, so CoW inventory is never shown to a customer who cannot
// use it.
func (service *Service) ListCustomerCowFixedUnits(ctx context.Context, principal Principal, query CustomerCowFixedUnitsQuery) (CustomerCowFixedUnitsResponse, error) {
	if !validCoordinate(query.Latitude, 90) {
		return CustomerCowFixedUnitsResponse{}, &APIError{http.StatusBadRequest, "invalid_latitude", "lat is required and must be -90 to 90."}
	}
	if !validCoordinate(query.Longitude, 180) {
		return CustomerCowFixedUnitsResponse{}, &APIError{http.StatusBadRequest, "invalid_longitude", "lng is required and must be -180 to 180."}
	}
	radius := cowFixedUnitsDefaultRadiusKM
	if query.RadiusKM != nil {
		radius = *query.RadiusKM
		if math.IsNaN(radius) || radius <= 0 || radius > cowFixedUnitsMaxRadiusKM {
			return CustomerCowFixedUnitsResponse{}, &APIError{http.StatusBadRequest, "invalid_radius_km", "radius_km must be above 0 and at most 50."}
		}
	}
	limit := cowFixedUnitsDefaultLimit
	if query.Limit != nil {
		limit = *query.Limit
		if limit < 1 || limit > cowFixedUnitsMaxLimit {
			return CustomerCowFixedUnitsResponse{}, &APIError{http.StatusBadRequest, "invalid_limit", "limit must be 1 to 50."}
		}
	}
	database := service.database.WithContext(ctx)
	available, err := service.cowCustomerAvailable(ctx, database, principal, false)
	if err != nil {
		return CustomerCowFixedUnitsResponse{}, err
	}
	if !available {
		return CustomerCowFixedUnitsResponse{}, &APIError{http.StatusNotFound, "cow_not_available", "CoW is not available to this customer."}
	}
	now := service.now()
	nearby, err := cowfleet.FixedUnitsNear(database, principal.CPOID, *query.Latitude, *query.Longitude, radius, now)
	if err != nil {
		return CustomerCowFixedUnitsResponse{}, err
	}
	response := CustomerCowFixedUnitsResponse{Items: []CustomerCowFixedUnitView{}, RadiusKM: radius}
	prices := map[uuid.UUID]CustomerPriceResponse{}
	chosen := []cowfleet.NearbyFixedUnit{}
	for _, unit := range nearby {
		if len(chosen) == limit {
			break
		}
		zoneID := *unit.Site.ZoneID
		price, ok := prices[zoneID]
		if !ok {
			price, err = service.customerCowZonePrice(ctx, principal, zoneID, now)
			if err != nil {
				return CustomerCowFixedUnitsResponse{}, err
			}
			prices[zoneID] = price
		}
		if price.Status != customerPriceAvailable {
			continue
		}
		chosen = append(chosen, unit)
	}
	if len(chosen) == 0 {
		return response, nil
	}
	chargerIDs := make([]uuid.UUID, 0, len(chosen))
	for _, unit := range chosen {
		chargerIDs = append(chargerIDs, unit.Site.ChargerID)
	}
	var chargers []models.Charger
	if err := database.Where("cpo_id = ? AND id IN ?", principal.CPOID, chargerIDs).Find(&chargers).Error; err != nil {
		return CustomerCowFixedUnitsResponse{}, err
	}
	var connectors []models.Connector
	if err := database.Where("cpo_id = ? AND charger_id IN ?", principal.CPOID, chargerIDs).Order("connector_number ASC").Find(&connectors).Error; err != nil {
		return CustomerCowFixedUnitsResponse{}, err
	}
	for index := range chargers {
		for _, connector := range connectors {
			if connector.ChargerID == chargers[index].ID {
				chargers[index].Connectors = append(chargers[index].Connectors, connector)
			}
		}
	}
	byID := make(map[uuid.UUID]models.Charger, len(chargers))
	for _, charger := range chargers {
		byID[charger.ID] = charger
	}
	views := make([]CustomerChargerView, 0, len(chosen))
	units := make([]cowfleet.NearbyFixedUnit, 0, len(chosen))
	for _, unit := range chosen {
		charger, ok := byID[unit.Site.ChargerID]
		if !ok {
			continue
		}
		view := customerChargerView(charger, false)
		site := unit.Site
		view.cowSite = &site
		views = append(views, view)
		units = append(units, unit)
	}
	if err := service.enrichCustomerChargerChargeability(ctx, principal, views); err != nil {
		return CustomerCowFixedUnitsResponse{}, err
	}
	for index, unit := range units {
		view := views[index]
		source := "GPS"
		if unit.FromSpot {
			source = "SPOT"
		}
		response.Items = append(response.Items, CustomerCowFixedUnitView{
			Unit:       CustomerCowUnitView{Code: unit.Site.UnitCode},
			Zone:       CustomerCowZoneView{ID: *unit.Site.ZoneID, Name: unit.Site.ZoneName, State: unit.Site.ZoneState},
			Location:   CustomerCowLocationView{Latitude: unit.Latitude, Longitude: unit.Longitude, Source: source},
			Spot:       customerCowSpot(unit.Spot),
			LastSeenAt: unit.LastSeenAt,
			DistanceKM: unit.DistanceKM,
			Charge:     customerCowCharge(unit.Charge),
			Price:      prices[*unit.Site.ZoneID],
			Charger: CustomerCowFixedChargerView{ID: view.ID, ChargerID: view.ChargerID, ChargerName: view.ChargerName, MaxPowerKW: view.MaxPowerKW,
				Availability: view.Availability, AvailabilityFreshness: view.AvailabilityFreshness, CanCharge: view.CanCharge,
				ChargeabilityReason: view.ChargeabilityReason, Connectors: view.Connectors},
		})
	}
	return response, nil
}

func parseCowFixedUnitsQuery(ctx *gin.Context) (CustomerCowFixedUnitsQuery, error) {
	var query CustomerCowFixedUnitsQuery
	float := func(name, code, message string) (*float64, error) {
		raw := strings.TrimSpace(ctx.Query(name))
		if raw == "" {
			return nil, nil
		}
		value, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return nil, &APIError{http.StatusBadRequest, code, message}
		}
		return &value, nil
	}
	var err error
	if query.Latitude, err = float("lat", "invalid_latitude", "lat is required and must be -90 to 90."); err != nil {
		return query, err
	}
	if query.Longitude, err = float("lng", "invalid_longitude", "lng is required and must be -180 to 180."); err != nil {
		return query, err
	}
	if query.RadiusKM, err = float("radius_km", "invalid_radius_km", "radius_km must be above 0 and at most 50."); err != nil {
		return query, err
	}
	if raw := strings.TrimSpace(ctx.Query("limit")); raw != "" {
		value, parseErr := strconv.Atoi(raw)
		if parseErr != nil {
			return query, &APIError{http.StatusBadRequest, "invalid_limit", "limit must be 1 to 50."}
		}
		query.Limit = &value
	}
	return query, nil
}

func (handler *Handler) listCowFixedUnits(ctx *gin.Context) {
	principal, ok := CurrentPrincipal(ctx)
	if !ok {
		writeError(ctx, errUnauthorized)
		return
	}
	query, err := parseCowFixedUnitsQuery(ctx)
	if err != nil {
		writeError(ctx, err)
		return
	}
	response, err := handler.service.ListCustomerCowFixedUnits(ctx.Request.Context(), principal, query)
	if err != nil {
		writeError(ctx, err)
		return
	}
	ctx.JSON(http.StatusOK, response)
}
