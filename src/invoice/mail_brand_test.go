package invoice

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
	"github.com/google/uuid"
)

func testLogo(t *testing.T, width, height int) []byte {
	t.Helper()
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewNRGBA(image.Rect(0, 0, width, height))); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}

func TestShrinkLogoFitsMailAndNeverEnlarges(t *testing.T) {
	for _, test := range []struct{ width, height, wantWidth, wantHeight int }{
		{4000, 1000, 400, 100}, {1000, 1000, 112, 112}, {80, 40, 80, 40}, {4096, 1, 400, 1},
	} {
		small, err := shrinkLogo(testLogo(t, test.width, test.height))
		if err != nil {
			t.Fatal(err)
		}
		got, err := png.DecodeConfig(bytes.NewReader(small))
		if err != nil || got.Width != test.wantWidth || got.Height != test.wantHeight {
			t.Errorf("%dx%d became %dx%d (%v), want %dx%d", test.width, test.height, got.Width, got.Height, err, test.wantWidth, test.wantHeight)
		}
	}
}

func TestMailBrandsLoadWithPostgreSQL(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	gormDB, sqlDB, err := db.Open(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.ApplyMigrations(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	tx := gormDB.Begin()
	t.Cleanup(func() { tx.Rollback() })
	cpoID := uuid.New()
	if err := tx.Exec(`INSERT INTO cpos (id, slug, business_name, company_type, status, gstin, address, city, state, pincode, status_reason, status_changed_at, app_id, app_id_mode, app_id_updated_at)
		VALUES (?, ?, 'Sunrise Mobility', 'COMPANY', 'ACTIVE', ?, '1 Test Road', 'Kolkata', 'West Bengal', '700001', 'test', now(), ?, 'DUMMY', now())`,
		cpoID, "brand-"+cpoID.String(), testsupport.ValidGSTIN("19"), "cpo_dummy_"+strings.ReplaceAll(cpoID.String(), "-", "")).Error; err != nil {
		t.Fatal(err)
	}
	brands := NewMailBrands(tx)

	brand, err := brands.Load(ctx, cpoID)
	if err != nil || brand.Name != "Sunrise Mobility" || brand.LogoPNG != nil {
		t.Fatalf("CPO without settings: %#v, %v", brand, err)
	}
	path := filepath.Join("uploads", "invoice-logos", uuid.NewString()+".png")
	if err := tx.Exec(`INSERT INTO settings (cpo_id, invoice_logo) VALUES (?, ?)`, cpoID, path).Error; err != nil {
		t.Fatal(err)
	}
	if brand, err = brands.Load(ctx, cpoID); err == nil || brand.Name != "Sunrise Mobility" || brand.LogoPNG != nil {
		t.Fatalf("missing logo file: %#v, %v; want the name and an error", brand, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	for _, width := range []int{300, 200} { // the second file replaces the kept copy
		if err := os.WriteFile(path, testLogo(t, width, 50), 0o600); err != nil {
			t.Fatal(err)
		}
		brand, err = brands.Load(ctx, cpoID)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := png.DecodeConfig(bytes.NewReader(brand.LogoPNG)); err != nil || got.Width != width {
			t.Fatalf("logo width = %d (%v), want %d", got.Width, err, width)
		}
	}
}
