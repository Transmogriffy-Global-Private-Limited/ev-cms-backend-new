package cpo

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// assertPrivateConnectionID checks that a new charger connects by its private
// ID only, in the address and in the record sent to the charger layer.
func assertPrivateConnectionID(t *testing.T, database *gorm.DB, charger ChargerResponse) {
	t.Helper()
	if !strings.HasSuffix(charger.ChargerConnectionURLWS, "/"+charger.OCPPIdentity) || !strings.HasSuffix(charger.ChargerConnectionURLWSS, "/"+charger.OCPPIdentity) ||
		strings.Contains(charger.ChargerConnectionURLWS+charger.ChargerConnectionURLWSS, charger.ChargerID) {
		t.Fatalf("connection addresses = %s %s, public ID %s, private ID %s", charger.ChargerConnectionURLWS, charger.ChargerConnectionURLWSS, charger.ChargerID, charger.OCPPIdentity)
	}
	var mapping models.HALChargerMapping
	if err := database.First(&mapping, "cms_charger_id = ?", charger.ID).Error; err != nil || mapping.ChargerOCPPIdentity != charger.OCPPIdentity {
		t.Fatalf("charger layer record = %+v, %v", mapping, err)
	}
}

func TestGeneratedChargerIDIsNeverInUseWithPostgreSQL(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	gormDB, sqlDB, err := db.Open(context.Background(), databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	if err := db.ApplyMigrations(context.Background(), sqlDB); err != nil {
		t.Fatal(err)
	}
	tx := gormDB.Begin()
	defer tx.Rollback()
	original := newChargerIDCandidate
	defer func() { newChargerIDCandidate = original }()
	// IDs with a letter outside 0-9a-f can never collide with other tests' rows.
	draw := func(ids ...string) {
		newChargerIDCandidate = func() (string, error) {
			id := ids[0]
			if len(ids) > 1 {
				ids = ids[1:]
			}
			return id, nil
		}
	}
	var cpoID uuid.UUID
	if err := tx.Raw(`INSERT INTO cpos (id, slug, business_name, company_type, status, gstin, address, city, state, pincode, status_reason, status_changed_at, app_id, app_id_mode, app_id_updated_at)
        VALUES (gen_random_uuid(), ?, 'ID Test CPO', 'COMPANY', 'ACTIVE', ?, '1 Test Road', 'Kolkata', 'West Bengal', '700001', 'test', now(), ?, 'DUMMY', now()) RETURNING id`,
		"idtest-"+uuid.NewString(), uniqueCPOGSTIN(), "cpo_dummy_"+strings.ReplaceAll(uuid.NewString(), "-", "")).Row().Scan(&cpoID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec(`INSERT INTO chargers (id, cpo_id, charger_id, ocpp_identity, status, charger_name, max_power_kw) VALUES (gen_random_uuid(), ?, 'zpub01', 'zprv01', 'INACTIVE', 'Used IDs', 30)`, cpoID).Error; err != nil {
		t.Fatal(err)
	}

	draw("zpub01", "zprv01", "zown01", "not-an-id", "zfree1")
	if id, err := generateUniqueChargerIDTx(tx, "zown01"); err != nil || id != "zfree1" {
		t.Fatalf("generated ID = %q, %v; want zfree1", id, err)
	}
	// It gives up instead of handing out a used ID.
	draw("zprv01")
	var apiErr *auth.APIError
	if id, err := generateUniqueChargerIDTx(tx, ""); !errors.As(err, &apiErr) || apiErr.Code != "charger_conflict" {
		t.Fatalf("generated ID = %q, %v; want charger_conflict", id, err)
	}
}
