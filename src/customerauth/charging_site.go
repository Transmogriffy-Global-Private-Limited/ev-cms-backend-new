package customerauth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowpricing"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// chargingSiteKind names where a customer charging start takes place. It is
// the single seam between "which charger" and "whose commercial rules": the
// site decides the price, the GST profile and the snapshots that are frozen
// on the start intent. Everything after admission (HAL command, facts, live
// cost, settlement, invoice) runs off those frozen snapshots.
//
// HUB is the normal network. COW_ZONE is a CoW Unit standing in its Zone in
// FIXED mode: the Zone prices it and gives the GST. A Zone is never faked as
// a hub.
type chargingSiteKind string

const (
	chargingSiteHub     chargingSiteKind = "HUB"
	chargingSiteCowZone chargingSiteKind = "COW_ZONE"
)

type chargingSite struct {
	Kind      chargingSiteKind
	ChargerID uuid.UUID
	HubID     uuid.UUID
	// COW_ZONE only: the live Unit and its Zone when the site was resolved.
	CowUnitID uuid.UUID
	CowZoneID uuid.UUID
	// ROAMING_BOOKING only: the booking start (charging_booking.go).
	booking *BookingStart
}

// sitePrice is the commercial decision a site makes for one start.
type sitePrice struct {
	tariffID       uuid.UUID // uuid.Nil for COW_ZONE (stored as NULL)
	currency       string
	pricing        tariffPricing
	gst            models.GST
	tariffSnapshot models.JSONB
	taxSnapshot    models.JSONB
	// COW_ZONE evidence stored on the start intent.
	cow *cowSiteEvidence
}

type cowSiteEvidence struct {
	unitID       uuid.UUID
	zoneID       uuid.UUID
	zoneVersion  int64
	priceSheetID uuid.UUID
	priceVersion int64
	location     models.JSONB
}

// resolveChargingSite maps a published, customer-visible hub charger to its
// charging site. A charger with no site cannot take a new session.
func resolveChargingSite(charger models.Charger) (chargingSite, error) {
	if charger.HubID != nil {
		return chargingSite{Kind: chargingSiteHub, ChargerID: charger.ID, HubID: *charger.HubID}, nil
	}
	return chargingSite{}, &APIError{http.StatusConflict, "charger_not_available", "The charger is not available for a new session."}
}

// resolveCustomerChargingTarget finds the charger and site for a customer
// start. A published hub charger is resolved exactly as before the CoW seam.
// Only when no published hub charger matches is a CoW Fixed charger tried;
// when that also does not exist (or CoW is off for this customer) the
// original not-found answer is returned unchanged.
func (service *Service) resolveCustomerChargingTarget(ctx context.Context, principal Principal, publicChargerID string) (models.Charger, chargingSite, error) {
	charger, err := service.loadPublishedCustomerCharger(ctx, principal, publicChargerID)
	if err == nil {
		site, siteErr := resolveChargingSite(charger)
		return charger, site, siteErr
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusNotFound {
		return models.Charger{}, chargingSite{}, err
	}
	cowCharger, cowSite, found, cowErr := service.resolveCowFixedChargingTarget(ctx, principal, normalizeCustomerChargerID(publicChargerID))
	if cowErr != nil {
		return models.Charger{}, chargingSite{}, cowErr
	}
	if !found {
		return models.Charger{}, chargingSite{}, err
	}
	return cowCharger, cowSite, nil
}

// loadCowFixedCharger loads a MOBILE charger by public id and its live CoW
// Fixed site, only when CoW is available to this customer. found is false
// when the charger is not a CoW charger in a live Unit or CoW is off.
func (service *Service) loadCowFixedCharger(ctx context.Context, principal Principal, publicChargerID string) (models.Charger, cowfleet.FixedChargingSite, bool, error) {
	database := service.database.WithContext(ctx)
	var chargers []models.Charger
	if err := database.Where("cpo_id = ? AND charger_id = ? AND deployment_mode = ?", principal.CPOID, publicChargerID, cowfleet.DeploymentMobile).
		Limit(1).Find(&chargers).Error; err != nil {
		return models.Charger{}, cowfleet.FixedChargingSite{}, false, fmt.Errorf("load CoW charger: %w", err)
	}
	if len(chargers) != 1 {
		return models.Charger{}, cowfleet.FixedChargingSite{}, false, nil
	}
	available, err := service.cowCustomerAvailable(ctx, database, principal, false)
	if err != nil {
		return models.Charger{}, cowfleet.FixedChargingSite{}, false, err
	}
	if !available {
		return models.Charger{}, cowfleet.FixedChargingSite{}, false, nil
	}
	site, found, err := cowfleet.FixedChargingSiteForCharger(database, principal.CPOID, chargers[0].ID, service.now(), false)
	if err != nil || !found {
		return models.Charger{}, cowfleet.FixedChargingSite{}, false, err
	}
	return chargers[0], site, true, nil
}

func (service *Service) resolveCowFixedChargingTarget(ctx context.Context, principal Principal, publicChargerID string) (models.Charger, chargingSite, bool, error) {
	charger, fixed, found, err := service.loadCowFixedCharger(ctx, principal, publicChargerID)
	if err != nil || !found {
		return models.Charger{}, chargingSite{}, false, err
	}
	if !fixed.Ready {
		return models.Charger{}, chargingSite{}, false, cowFixedNotReadyError(fixed.Reason)
	}
	return charger, chargingSite{Kind: chargingSiteCowZone, ChargerID: charger.ID, CowUnitID: fixed.UnitID, CowZoneID: *fixed.ZoneID}, true, nil
}

// cowFixedNotReadyError is the customer answer when a CoW Unit cannot take a
// new walk-up start; the reason is one of the cowfleet FixedReason* codes.
func cowFixedNotReadyError(reason string) error {
	return &APIError{http.StatusConflict, "cow_unit_not_available", "This CoW charger cannot start a new session right now (" + reason + ")."}
}

// resolvePrice makes the site's commercial decision inside the wallet-locked
// start transaction. For HUB it is exactly the pre-seam sequence: tariff,
// tariff semantics, hub GST, with the same error codes in the same order.
func (site chargingSite) resolvePrice(ctx context.Context, service *Service, tx *gorm.DB, principal Principal, at time.Time) (sitePrice, error) {
	switch site.Kind {
	case chargingSiteHub:
		tariff, tariffOK, err := site.resolveTariff(tx, principal, at)
		if err != nil {
			return sitePrice{}, startChargingTariffResolutionError(err)
		}
		if !tariffOK {
			return sitePrice{}, &APIError{http.StatusConflict, "no_eligible_tariff", "No tariff is available for this charger."}
		}
		pricing, err := tariffPricingFromTariff(tariff)
		if err != nil {
			return sitePrice{}, &APIError{http.StatusConflict, "unsupported_tariff_pricing", "The selected tariff does not have supported pricing semantics."}
		}
		gst, err := site.resolveGST(tx, principal)
		if err != nil {
			return sitePrice{}, err
		}
		return sitePrice{tariffID: tariff.ID, currency: tariff.Currency, pricing: pricing, gst: gst,
			tariffSnapshot: pricing.snapshot(tariff), taxSnapshot: site.taxSnapshot(gst)}, nil
	case chargingSiteCowZone:
		return site.resolveCowZonePrice(ctx, service, tx, principal, at)
	case chargingSiteRoamingBooking:
		return site.resolveBookingPrice()
	default:
		return sitePrice{}, fmt.Errorf("unsupported charging site kind %q", site.Kind)
	}
}

// resolveCowZonePrice re-proves, under SHARE locks, that CoW is still on for
// the customer and that the Unit is still ready for FIXED charging in the
// same Zone, then prices the start from the Zone's FIXED price sheet (group
// override first) with the Zone's GST.
func (site chargingSite) resolveCowZonePrice(ctx context.Context, service *Service, tx *gorm.DB, principal Principal, at time.Time) (sitePrice, error) {
	available, err := service.cowCustomerAvailable(ctx, tx, principal, true)
	if err != nil {
		return sitePrice{}, err
	}
	if !available {
		return sitePrice{}, &APIError{http.StatusNotFound, "charger_not_found", "The requested charging resource was not found."}
	}
	fixed, found, err := cowfleet.FixedChargingSiteForCharger(tx, principal.CPOID, site.ChargerID, at, true)
	if err != nil {
		return sitePrice{}, err
	}
	if !found || fixed.UnitID != site.CowUnitID || fixed.ZoneID == nil || *fixed.ZoneID != site.CowZoneID {
		return sitePrice{}, &APIError{http.StatusConflict, "charger_not_available", "The charger is not available for a new session."}
	}
	if !fixed.Ready {
		return sitePrice{}, cowFixedNotReadyError(fixed.Reason)
	}
	price, reason, err := cowpricing.ResolveZonePrice(tx, principal.CPOID, site.CowZoneID, cowpricing.ChannelFixed, principal.Customer.UserGroupID, at)
	if err != nil {
		return sitePrice{}, err
	}
	switch reason {
	case "":
	case cowpricing.ReasonZoneGSTUnavailable:
		return sitePrice{}, &APIError{http.StatusConflict, "zone_gst_unavailable", "An active GST profile is required on this CoW Zone."}
	case cowpricing.ReasonZoneNotFound:
		return sitePrice{}, &APIError{http.StatusConflict, "charger_not_available", "The charger is not available for a new session."}
	default:
		return sitePrice{}, &APIError{http.StatusConflict, "no_eligible_tariff", "No tariff is available for this charger."}
	}
	pricing, err := tariffPricingFromZonePrice(price)
	if err != nil {
		return sitePrice{}, &APIError{http.StatusConflict, "unsupported_tariff_pricing", "The selected tariff does not have supported pricing semantics."}
	}
	gst := zoneGSTModel(principal.CPOID, price.GST)
	location := cowServiceLocationSnapshot(fixed, price)
	return sitePrice{
		currency: price.Currency, pricing: pricing, gst: gst,
		tariffSnapshot: cowZoneTariffSnapshot(pricing, price),
		taxSnapshot:    cowZoneTaxSnapshot(site.CowZoneID, gst),
		cow: &cowSiteEvidence{unitID: fixed.UnitID, zoneID: site.CowZoneID, zoneVersion: price.ZoneVersion,
			priceSheetID: price.PriceSheetID, priceVersion: price.PriceVersion, location: location},
	}, nil
}

// resolveTariff applies the existing temporal tariff precedence for a HUB
// site. Other kinds price through their own path and fail closed here.
func (site chargingSite) resolveTariff(tx *gorm.DB, principal Principal, at time.Time) (models.Tariff, bool, error) {
	switch site.Kind {
	case chargingSiteHub:
		chargerID, hubID := site.ChargerID, site.HubID
		return resolveEffectiveTariff(tx, principal.CPOID, principal.Customer.UserGroupID, &chargerID, &hubID, at)
	default:
		return models.Tariff{}, false, fmt.Errorf("unsupported charging site kind %q", site.Kind)
	}
}

// resolveGST returns a HUB site's usable GST profile, or the hub-specific
// customer error when none is usable.
func (site chargingSite) resolveGST(tx *gorm.DB, principal Principal) (models.GST, error) {
	switch site.Kind {
	case chargingSiteHub:
		gst, ok, err := resolveActiveHubGST(tx, principal.CPOID, site.HubID)
		if err != nil {
			return models.GST{}, err
		}
		if !ok {
			return models.GST{}, &APIError{http.StatusConflict, "hub_gst_unavailable", "An active GST profile is required on this charger's hub."}
		}
		return gst, nil
	default:
		return models.GST{}, fmt.Errorf("unsupported charging site kind %q", site.Kind)
	}
}

// taxSnapshot is the frozen tax evidence stored on a HUB start intent.
func (site chargingSite) taxSnapshot(gst models.GST) models.JSONB {
	return taxSnapshot(site.HubID, gst)
}

func tariffPricingFromZonePrice(price cowpricing.ResolvedZonePrice) (tariffPricing, error) {
	tariffType := constants.TariffType(price.TariffType)
	priceType := constants.PriceType(price.PriceType)
	var units *constants.Unit
	if price.Units != nil {
		value := constants.Unit(*price.Units)
		units = &value
	}
	if !constants.SupportedChargingTariff(&tariffType, &priceType, units) {
		return tariffPricing{}, errUnsupportedTariffSemantics
	}
	return tariffPricing{pricePerUnit: price.PricePerUnit, tariffType: tariffType, priceType: priceType, units: units}, nil
}

func zoneGSTModel(cpoID uuid.UUID, gst cowpricing.ZoneGST) models.GST {
	sgst, cgst, igst := gst.SGSTRate, gst.CGSTRate, gst.IGSTRate
	return models.GST{ID: gst.ID, CPOID: cpoID, Name: gst.Name, State: constants.IndianState(gst.State), SGSTRate: &sgst, CGSTRate: &cgst, IGSTRate: &igst, IsActive: true}
}

// cowZoneTariffSnapshot has the same pricing keys as a hub tariff snapshot
// (so settlement, live cost and invoices read it unchanged) plus the exact
// Zone price sheet version that priced the start. There is no tariff_id.
func cowZoneTariffSnapshot(pricing tariffPricing, price cowpricing.ResolvedZonePrice) models.JSONB {
	snapshot := models.JSONB{
		"source":             string(chargingSiteCowZone),
		"currency":           price.Currency,
		"price_per_unit":     pricing.pricePerUnit.String(),
		"tariff_type":        string(pricing.tariffType),
		"price_type":         string(pricing.priceType),
		"idle_fee_per_min":   "0",
		"cow_zone_id":        price.ZoneID.String(),
		"cow_zone_version":   price.ZoneVersion,
		"cow_channel":        price.Channel,
		"cow_price_sheet_id": price.PriceSheetID.String(),
		"cow_price_version":  price.PriceVersion,
	}
	if pricing.units != nil {
		snapshot["units"] = string(*pricing.units)
	}
	if price.AppliedUserGroup != nil {
		snapshot["cow_applied_user_group_id"] = price.AppliedUserGroup.String()
	}
	return snapshot
}

func cowZoneTaxSnapshot(zoneID uuid.UUID, gst models.GST) models.JSONB {
	return models.JSONB{"gst_id": gst.ID.String(), "cow_zone_id": zoneID.String(), "state": string(gst.State), "igst_rate": gst.IGSTRate.String(), "cgst_rate": gst.CGSTRate.String(), "sgst_rate": gst.SGSTRate.String()}
}

// cowServiceLocationSnapshot freezes where the customer charged: the Unit,
// its Zone (name, state, version) and the Unit position the start relied on.
// The invoice prints it where a hub charger prints its hub.
func cowServiceLocationSnapshot(fixed cowfleet.FixedChargingSite, price cowpricing.ResolvedZonePrice) models.JSONB {
	snapshot := models.JSONB{
		"site_kind":    string(chargingSiteCowZone),
		"unit_id":      fixed.UnitID.String(),
		"unit_code":    fixed.UnitCode,
		"zone_id":      price.ZoneID.String(),
		"zone_name":    fixed.ZoneName,
		"zone_state":   fixed.ZoneState,
		"zone_version": price.ZoneVersion,
	}
	if fixed.Position != nil {
		snapshot["latitude"] = fixed.Position.Latitude
		snapshot["longitude"] = fixed.Position.Longitude
		snapshot["position_observed_at"] = fixed.Position.ObservedAt.UTC().Format(time.RFC3339)
		snapshot["position_reading_id"] = fixed.Position.ReadingID.String()
	}
	return snapshot
}
