package invoice

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"strings"
	"sync"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/google/uuid"
	"golang.org/x/image/draw"
	"gorm.io/gorm"
)

// The mail layout shows the logo at most 200 x 56; twice that stays sharp on
// phones and keeps every mail small, whatever the CPO uploaded.
const (
	mailLogoMaxWidth  = 400
	mailLogoMaxHeight = 112
)

// MailBrands gives customer and Driver mail the CPO's name and invoice logo.
type MailBrands struct {
	database *gorm.DB
	mutex    sync.Mutex
	logos    map[uuid.UUID]mailLogo
}

// mailLogo is the small copy of one logo file, kept until the file changes.
type mailLogo struct {
	source string
	png    []byte
}

func NewMailBrands(database *gorm.DB) *MailBrands {
	return &MailBrands{database: database, logos: make(map[uuid.UUID]mailLogo)}
}

// Load returns the CPO's name and logo. When only the logo can't be read it
// returns the name together with the error.
func (brands *MailBrands) Load(ctx context.Context, cpoID uuid.UUID) (mail.Brand, error) {
	var row struct {
		BusinessName string
		InvoiceLogo  *string
	}
	result := brands.database.WithContext(ctx).Raw(`
		SELECT cpos.business_name, settings.invoice_logo
		FROM cpos LEFT JOIN settings ON settings.cpo_id = cpos.id
		WHERE cpos.id = ?`, cpoID).Scan(&row)
	if result.Error != nil {
		return mail.Brand{}, fmt.Errorf("load CPO mail brand: %w", result.Error)
	}
	brand := mail.Brand{Name: strings.TrimSpace(row.BusinessName)}
	if row.InvoiceLogo == nil || strings.TrimSpace(*row.InvoiceLogo) == "" {
		return brand, nil
	}
	logo, err := brands.logo(cpoID, *row.InvoiceLogo)
	if err != nil {
		return brand, err
	}
	brand.LogoPNG = logo
	return brand, nil
}

func (brands *MailBrands) logo(cpoID uuid.UUID, storedPath string) ([]byte, error) {
	path, info, err := controlledLogoFile(storedPath)
	if err != nil {
		path, info, err = controlledLegacyLogoFile(storedPath)
	}
	if err != nil {
		return nil, fmt.Errorf("mail logo is unsafe or unavailable: %w", err)
	}
	source := fmt.Sprintf("%s|%d|%d", path, info.Size(), info.ModTime().UnixNano())
	brands.mutex.Lock()
	cached, ok := brands.logos[cpoID]
	brands.mutex.Unlock()
	if ok && cached.source == source {
		return cached.png, nil
	}
	asset, err := logoAssetFromFile(path, info)
	if err != nil {
		return nil, fmt.Errorf("mail logo is invalid: %w", err)
	}
	small, err := shrinkLogo(asset.content)
	if err != nil {
		return nil, err
	}
	brands.mutex.Lock()
	brands.logos[cpoID] = mailLogo{source: source, png: small}
	brands.mutex.Unlock()
	return small, nil
}

// shrinkLogo fits a logo into the mail size as PNG and never enlarges it.
func shrinkLogo(content []byte) ([]byte, error) {
	original, _, err := image.Decode(bytes.NewReader(content))
	if err != nil {
		return nil, fmt.Errorf("decode mail logo: %w", err)
	}
	width, height := original.Bounds().Dx(), original.Bounds().Dy()
	scale := min(1, float64(mailLogoMaxWidth)/float64(width), float64(mailLogoMaxHeight)/float64(height))
	small := image.NewNRGBA(image.Rect(0, 0, max(1, int(float64(width)*scale)), max(1, int(float64(height)*scale))))
	draw.CatmullRom.Scale(small, small.Bounds(), original, original.Bounds(), draw.Src, nil)
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, small); err != nil {
		return nil, fmt.Errorf("encode mail logo: %w", err)
	}
	return encoded.Bytes(), nil
}
