package customerauth

import (
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func TestResolveChargingSiteHubAndHubless(t *testing.T) {
	hubID, chargerID := uuid.New(), uuid.New()
	site, err := resolveChargingSite(models.Charger{ID: chargerID, HubID: &hubID})
	if err != nil || site.Kind != chargingSiteHub || site.HubID != hubID || site.ChargerID != chargerID {
		t.Fatalf("hub charger site = %+v, %v", site, err)
	}
	igst, zero := decimal.RequireFromString("18"), decimal.Zero
	gst := models.GST{ID: uuid.New(), IGSTRate: &igst, CGSTRate: &zero, SGSTRate: &zero}
	if got, want := site.taxSnapshot(gst), taxSnapshot(hubID, gst); len(got) != len(want) || got["hub_id"] != want["hub_id"] || got["gst_id"] != want["gst_id"] || got["igst_rate"] != want["igst_rate"] {
		t.Fatalf("site tax snapshot %v, want pre-seam %v", got, want)
	}
	if _, err := resolveChargingSite(models.Charger{ID: chargerID}); apiErrorCode(err) != "charger_not_available" {
		t.Fatalf("hubless charger: %v, want charger_not_available", err)
	}
}

func TestChargingSiteUnknownKindFailsClosed(t *testing.T) {
	site := chargingSite{Kind: "ZONE", ChargerID: uuid.New()}
	if _, _, err := site.resolveTariff(nil, Principal{}, time.Time{}); err == nil {
		t.Fatal("unknown site kind resolved a tariff")
	}
	if _, err := site.resolveGST(nil, Principal{}); err == nil || apiErrorCode(err) != "" {
		t.Fatalf("unknown site kind GST: %v, want internal error", err)
	}
}
