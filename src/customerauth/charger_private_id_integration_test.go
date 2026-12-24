package customerauth

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
)

// Customers find a charger by the public ID on its QR code. The private ID it
// connects with finds nothing and is never shown to them.
func TestCustomerNeverSeesTheChargersPrivateIDWithPostgreSQL(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	database, sqlDB, err := db.Open(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	if err := db.ApplyMigrations(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	fixture := newChargingAdmissionFixture(t, database)
	private := testsupport.ChargerPublicID()
	if err := database.Model(&models.Charger{}).Where("id = ?", fixture.charger.ID).
		Updates(map[string]any{"customer_visibility": true, "ocpp_identity": private}).Error; err != nil {
		t.Fatal(err)
	}
	service, err := NewService(database, config.Auth{}, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	detail, err := service.GetCustomerCharger(ctx, fixture.firstPrincipal, fixture.charger.ChargerID)
	if err != nil || detail.ChargerID != fixture.charger.ChargerID {
		t.Fatalf("charger by its public ID = %+v, %v", detail, err)
	}
	if _, err := service.GetCustomerCharger(ctx, fixture.firstPrincipal, private); apiErrorCode(err) != "charger_not_found" {
		t.Fatalf("charger by its private ID = %v", err)
	}
	list, err := service.ListCustomerChargers(ctx, fixture.firstPrincipal, CustomerChargerListQuery{})
	if err != nil || len(list.Chargers) == 0 {
		t.Fatalf("charger list = %+v, %v", list, err)
	}
	for name, view := range map[string]any{"detail": detail, "list": list} {
		shown, err := json.Marshal(view)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(shown), `"`+private+`"`) {
			t.Fatalf("the %s shows the private ID %s: %s", name, private, shown)
		}
	}
}
