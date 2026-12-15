package customerauth

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowpricing"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Chargeability reasons that exist only for a CoW Fixed site. The Unit
// reasons are the cowfleet FixedReason* codes.
const chargeabilityZoneGSTUnavailable = "ZONE_GST_UNAVAILABLE"

// CustomerCowUnitView names the CoW Unit a charger belongs to.
type CustomerCowUnitView struct {
	Code string `json:"code"`
}

// CustomerCowZoneView is the Zone the Unit stands in for FIXED charging.
type CustomerCowZoneView struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	State string    `json:"state"`
}

// CustomerCowPositionView is the Unit's latest GPS reading.
type CustomerCowPositionView struct {
	Latitude   float64   `json:"latitude"`
	Longitude  float64   `json:"longitude"`
	ObservedAt time.Time `json:"observed_at"`
	Stale      bool      `json:"stale"`
	InsideZone bool      `json:"inside_zone"`
}

// CustomerCowChargerView is what the customer app shows after scanning the
// QR on a CoW Unit's charger: the charger and connectors with the same
// chargeability fields as a hub charger, the Unit, its Zone, the Unit's last
// position, its FIXED spot, and the Zone FIXED price this customer would pay.
type CustomerCowChargerView struct {
	ID                    uuid.UUID                `json:"id"`
	ChargerID             string                   `json:"charger_id"`
	ChargerName           string                   `json:"charger_name,omitempty"`
	Vendor                *string                  `json:"vendor,omitempty"`
	Model                 *string                  `json:"model,omitempty"`
	MaxPowerKW            float64                  `json:"max_power_kw"`
	OCPPVersion           string                   `json:"ocpp_version"`
	Status                string                   `json:"status"`
	ChargerType           string                   `json:"charger_type,omitempty"`
	Availability          string                   `json:"availability"`
	AvailabilityFreshness string                   `json:"availability_freshness"`
	CanCharge             bool                     `json:"can_charge"`
	ChargeabilityReason   string                   `json:"chargeability_reason"`
	Connectors            []CustomerConnectorView  `json:"connectors"`
	Unit                  CustomerCowUnitView      `json:"unit"`
	Zone                  *CustomerCowZoneView     `json:"zone"`
	Position              *CustomerCowPositionView `json:"position"`
	// Spot is the van's current FIXED spot (slice 11b), null when none.
	Spot *CustomerCowSpotView `json:"spot"`
	// Charge is the van's latest battery reading, null when it has none;
	// a stale one has no numbers.
	Charge *CustomerCowChargeView `json:"charge"`
	Price  CustomerPriceResponse  `json:"price"`
}

// GetCustomerCowCharger answers 404 charger_not_found when the charger is not
// a CoW charger in a live Unit of this CPO or CoW is off for the customer, so
// it never reveals CoW inventory to a customer who cannot use CoW.
func (service *Service) GetCustomerCowCharger(ctx context.Context, principal Principal, publicChargerID string) (CustomerCowChargerView, error) {
	publicChargerID = normalizeCustomerChargerID(publicChargerID)
	if !customerChargerIDPattern.MatchString(publicChargerID) {
		return CustomerCowChargerView{}, &APIError{http.StatusBadRequest, "invalid_charger_id", "The charger ID is invalid."}
	}
	charger, fixed, found, err := service.loadCowFixedCharger(ctx, principal, publicChargerID)
	if err != nil {
		return CustomerCowChargerView{}, err
	}
	if !found {
		return CustomerCowChargerView{}, customerNetworkNotFound(gorm.ErrRecordNotFound, "charger")
	}
	if err := service.database.WithContext(ctx).Where("cpo_id = ? AND charger_id = ?", principal.CPOID, charger.ID).
		Order("connector_number ASC").Find(&charger.Connectors).Error; err != nil {
		return CustomerCowChargerView{}, err
	}
	now := service.now()
	view := customerChargerView(charger, false)
	view.cowSite = &fixed
	views := []CustomerChargerView{view}
	if err := service.enrichCustomerChargerChargeability(ctx, principal, views); err != nil {
		return CustomerCowChargerView{}, err
	}
	view = views[0]
	response := CustomerCowChargerView{
		ID: view.ID, ChargerID: view.ChargerID, ChargerName: view.ChargerName, Vendor: view.Vendor, Model: view.Model,
		MaxPowerKW: view.MaxPowerKW, OCPPVersion: view.OCPPVersion, Status: string(view.Status), ChargerType: view.ChargerType,
		Availability: view.Availability, AvailabilityFreshness: view.AvailabilityFreshness, CanCharge: view.CanCharge,
		ChargeabilityReason: view.ChargeabilityReason, Connectors: view.Connectors, Unit: CustomerCowUnitView{Code: fixed.UnitCode},
		Price: CustomerPriceResponse{Status: customerPriceUnavailable, EffectiveAt: now, UnavailableReason: "no_eligible_tariff"},
	}
	if fixed.ZoneID != nil && fixed.ZoneName != "" {
		response.Zone = &CustomerCowZoneView{ID: *fixed.ZoneID, Name: fixed.ZoneName, State: fixed.ZoneState}
		price, err := service.customerCowZonePrice(ctx, principal, *fixed.ZoneID, now)
		if err != nil {
			return CustomerCowChargerView{}, err
		}
		response.Price = price
	}
	spots, err := cowfleet.CurrentFixedSpots(service.database.WithContext(ctx), principal.CPOID, []uuid.UUID{fixed.UnitID}, now)
	if err != nil {
		return CustomerCowChargerView{}, err
	}
	if spot, ok := spots[fixed.UnitID]; ok {
		response.Spot = customerCowSpot(&spot)
	}
	charges, err := cowfleet.LatestVanCharges(service.database.WithContext(ctx), principal.CPOID, []uuid.UUID{fixed.UnitID}, now)
	if err != nil {
		return CustomerCowChargerView{}, err
	}
	if charge, ok := charges[fixed.UnitID]; ok {
		view := customerCowCharge(charge)
		response.Charge = &view
	}
	if fixed.Position != nil {
		response.Position = &CustomerCowPositionView{Latitude: fixed.Position.Latitude, Longitude: fixed.Position.Longitude,
			ObservedAt: fixed.Position.ObservedAt, Stale: fixed.Position.Stale, InsideZone: fixed.Position.InsideZone != nil && *fixed.Position.InsideZone}
	}
	return response, nil
}

// customerCowZonePrice is the Zone FIXED price this customer would pay now,
// in the same shape as the hub charger price.
func (service *Service) customerCowZonePrice(ctx context.Context, principal Principal, zoneID uuid.UUID, at time.Time) (CustomerPriceResponse, error) {
	response := CustomerPriceResponse{Status: customerPriceUnavailable, EffectiveAt: at, UnavailableReason: "no_eligible_tariff"}
	price, reason, err := cowpricing.ResolveZonePrice(service.database.WithContext(ctx), principal.CPOID, zoneID, cowpricing.ChannelFixed, principal.Customer.UserGroupID, at)
	if err != nil {
		return CustomerPriceResponse{}, err
	}
	if reason == cowpricing.ReasonZoneGSTUnavailable {
		response.UnavailableReason = "zone_gst_unavailable"
		return response, nil
	}
	if reason != "" {
		return response, nil
	}
	pricing, err := tariffPricingFromZonePrice(price)
	if err != nil {
		response.UnavailableReason = "unsupported_tariff_pricing"
		return response, nil
	}
	response.Status, response.UnavailableReason = customerPriceAvailable, ""
	response.Currency = price.Currency
	response.PricePerUnit = price.PricePerUnit.StringFixed(4)
	response.TariffType, response.PriceType = string(pricing.tariffType), string(pricing.priceType)
	if pricing.units != nil {
		units := string(*pricing.units)
		response.Units = &units
	}
	response.GST = &CustomerGSTView{SGSTRate: price.GST.SGSTRate.StringFixed(2), CGSTRate: price.GST.CGSTRate.StringFixed(2), IGSTRate: price.GST.IGSTRate.StringFixed(2)}
	return response, nil
}

// cowFixedChargeabilityCommercial is the CoW Fixed site step of the shared,
// read-only chargeability evaluation. reason is empty when the Unit is ready
// and the Zone prices it.
func (service *Service) cowFixedChargeabilityCommercial(ctx context.Context, principal Principal, fixed cowfleet.FixedChargingSite, at time.Time) (tariffPricing, models.GST, string, error) {
	if !fixed.Ready {
		return tariffPricing{}, models.GST{}, fixed.Reason, nil
	}
	price, reason, err := cowpricing.ResolveZonePrice(service.database.WithContext(ctx), principal.CPOID, *fixed.ZoneID, cowpricing.ChannelFixed, principal.Customer.UserGroupID, at)
	if err != nil {
		return tariffPricing{}, models.GST{}, "", err
	}
	switch reason {
	case "":
	case cowpricing.ReasonZoneGSTUnavailable:
		return tariffPricing{}, models.GST{}, chargeabilityZoneGSTUnavailable, nil
	default:
		return tariffPricing{}, models.GST{}, chargeabilityNoEligibleTariff, nil
	}
	pricing, err := tariffPricingFromZonePrice(price)
	if err != nil {
		return tariffPricing{}, models.GST{}, chargeabilityUnsupportedTariffPricing, nil
	}
	return pricing, zoneGSTModel(principal.CPOID, price.GST), "", nil
}

func (handler *Handler) getCowCharger(ctx *gin.Context) {
	principal, ok := CurrentPrincipal(ctx)
	if !ok {
		writeError(ctx, errUnauthorized)
		return
	}
	response, err := handler.service.GetCustomerCowCharger(ctx.Request.Context(), principal, strings.TrimSpace(ctx.Param("charger_id")))
	if err != nil {
		writeError(ctx, err)
		return
	}
	ctx.JSON(http.StatusOK, response)
}
