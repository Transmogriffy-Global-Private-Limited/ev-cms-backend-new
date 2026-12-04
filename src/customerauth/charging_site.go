package customerauth

import (
	"fmt"
	"net/http"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// chargingSiteKind names where a customer charging start takes place. It is
// the single seam between "which charger" and "whose commercial rules": the
// site decides the tariff targets, the GST profile and the tax snapshot that
// are frozen on the start intent. Everything after admission (HAL command,
// facts, live cost, settlement, invoice) runs off those frozen snapshots.
//
// Today only HUB exists and behaviour is exactly the pre-seam behaviour. A
// CoW Zone site is added beside it later; it must never be faked as a hub.
type chargingSiteKind string

const chargingSiteHub chargingSiteKind = "HUB"

type chargingSite struct {
	Kind      chargingSiteKind
	ChargerID uuid.UUID
	HubID     uuid.UUID
}

// resolveChargingSite maps a published, customer-visible charger to its
// charging site. A charger with no site cannot take a new session.
func resolveChargingSite(charger models.Charger) (chargingSite, error) {
	if charger.HubID != nil {
		return chargingSite{Kind: chargingSiteHub, ChargerID: charger.ID, HubID: *charger.HubID}, nil
	}
	return chargingSite{}, &APIError{http.StatusConflict, "charger_not_available", "The charger is not available for a new session."}
}

// resolveTariff applies the existing temporal tariff precedence for the site.
func (site chargingSite) resolveTariff(tx *gorm.DB, principal Principal, at time.Time) (models.Tariff, bool, error) {
	switch site.Kind {
	case chargingSiteHub:
		chargerID, hubID := site.ChargerID, site.HubID
		return resolveEffectiveTariff(tx, principal.CPOID, principal.Customer.UserGroupID, &chargerID, &hubID, at)
	default:
		return models.Tariff{}, false, fmt.Errorf("unsupported charging site kind %q", site.Kind)
	}
}

// resolveGST returns the site's usable GST profile, or the site-specific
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

// taxSnapshot is the frozen tax evidence stored on the start intent.
func (site chargingSite) taxSnapshot(gst models.GST) models.JSONB {
	return taxSnapshot(site.HubID, gst)
}
