package invoice

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/workerobs"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/tdewolff/canvas"
	canvaspdf "github.com/tdewolff/canvas/renderers/pdf"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// CoW ROAMING booking invoices (ADR 0018 rule 17: one invoice per booking).
// A booking may have no charge at all (a no-show), so its invoice lives in
// its own tables; its number comes from the same per-CPO series as charge
// invoices (allocateSerial).

const (
	bookingSnapshotVersion = 1
	bookingRendererVersion = "canvas-noto-booking-v1"
)

type bookingInvoiceRow struct {
	ID                  uuid.UUID    `gorm:"column:id;primaryKey"`
	CPOID               uuid.UUID    `gorm:"column:cpo_id"`
	CustomerID          uuid.UUID    `gorm:"column:customer_id"`
	BookingID           uuid.UUID    `gorm:"column:booking_id"`
	InvoiceNumber       string       `gorm:"column:invoice_number"`
	FinancialYear       string       `gorm:"column:financial_year"`
	Serial              int64        `gorm:"column:serial"`
	IssuedAt            time.Time    `gorm:"column:issued_at"`
	SnapshotVersion     int          `gorm:"column:snapshot_version"`
	RendererVersion     string       `gorm:"column:renderer_version"`
	Snapshot            models.JSONB `gorm:"column:snapshot;type:jsonb"`
	LogoSHA256          *string      `gorm:"column:logo_sha256"`
	GenerationStatus    string       `gorm:"column:generation_status"`
	GenerationAttempts  int          `gorm:"column:generation_attempts"`
	AvailableAt         time.Time    `gorm:"column:available_at"`
	GenerationLockedAt  *time.Time   `gorm:"column:generation_locked_at"`
	LastGenerationError *string      `gorm:"column:last_generation_error"`
	StoragePath         *string      `gorm:"column:storage_path"`
	MIMEType            *string      `gorm:"column:mime_type"`
	FileSize            *int64       `gorm:"column:file_size"`
	SHA256              *string      `gorm:"column:sha256"`
	ReadyAt             *time.Time   `gorm:"column:ready_at"`
	CreatedAt           time.Time    `gorm:"column:created_at"`
	UpdatedAt           time.Time    `gorm:"column:updated_at"`
}

func (bookingInvoiceRow) TableName() string { return "cow_roaming_booking_invoices" }

type bookingDeliveryRow struct {
	ID          uuid.UUID  `gorm:"column:id;primaryKey"`
	InvoiceID   uuid.UUID  `gorm:"column:invoice_id"`
	Recipient   string     `gorm:"column:recipient"`
	Status      string     `gorm:"column:status"`
	Attempts    int        `gorm:"column:attempts"`
	MaxAttempts int        `gorm:"column:max_attempts"`
	AvailableAt time.Time  `gorm:"column:available_at"`
	LockedAt    *time.Time `gorm:"column:locked_at"`
	LastError   *string    `gorm:"column:last_error"`
	SentAt      *time.Time `gorm:"column:sent_at"`
	CreatedAt   time.Time  `gorm:"column:created_at"`
	UpdatedAt   time.Time  `gorm:"column:updated_at"`
}

func (bookingDeliveryRow) TableName() string { return "cow_roaming_booking_invoice_deliveries" }

// bookingSnapshot is the immutable content of a booking invoice.
type bookingSnapshot struct {
	SchemaVersion int                `json:"schema_version"`
	InvoiceID     string             `json:"invoice_id"`
	InvoiceNumber string             `json:"invoice_number"`
	FinancialYear string             `json:"financial_year"`
	IssuedAt      time.Time          `json:"issued_at"`
	Supplier      supplierSnapshot   `json:"supplier"`
	Customer      customerSnapshot   `json:"customer"`
	BookingID     string             `json:"booking_id"`
	ZoneName      string             `json:"zone_name"`
	UnitCode      string             `json:"unit_code"`
	VehicleNumber string             `json:"vehicle_number"`
	Place         string             `json:"place"`
	BookedAt      time.Time          `json:"booked_at"`
	ClosedAt      time.Time          `json:"closed_at"`
	Outcome       string             `json:"outcome"`
	Lines         []bookingLine      `json:"lines"`
	Base          string             `json:"base"`
	GSTPercent    string             `json:"gst_percent"`
	GST           string             `json:"gst"`
	Total         string             `json:"total"`
	Currency      string             `json:"currency"`
	Tax           invoiceTaxSnapshot `json:"tax"`
	RoadKM        *string            `json:"road_km,omitempty"`
	WithoutMaps   bool               `json:"without_maps,omitempty"`
	InvoiceNote   string             `json:"invoice_note,omitempty"`
	LogoSHA256    string             `json:"logo_sha256,omitempty"`
}

type bookingLine struct {
	Description string `json:"description"`
	Basis       string `json:"basis"`
	Amount      string `json:"amount"`
}

// bookingFacts is what the invoice reads of a billed booking.
type bookingFacts struct {
	ID              uuid.UUID        `gorm:"column:id"`
	CPOID           uuid.UUID        `gorm:"column:cpo_id"`
	CustomerID      uuid.UUID        `gorm:"column:customer_id"`
	ZoneID          uuid.UUID        `gorm:"column:zone_id"`
	CreatedAt       time.Time        `gorm:"column:created_at"`
	ClosedAt        *time.Time       `gorm:"column:closed_at"`
	BillStatus      *string          `gorm:"column:bill_status"`
	BillReason      *string          `gorm:"column:bill_reason"`
	BillBase        *decimal.Decimal `gorm:"column:bill_base"`
	BillGSTPercent  *decimal.Decimal `gorm:"column:bill_gst_percent"`
	BillGST         *decimal.Decimal `gorm:"column:bill_gst"`
	BillTotal       *decimal.Decimal `gorm:"column:bill_total"`
	BilledAt        *time.Time       `gorm:"column:billed_at"`
	FeeSlabOrdinal  *int             `gorm:"column:fee_slab_ordinal"`
	FeeRoadMeters   *int             `gorm:"column:fee_road_meters"`
	FeeWithoutMaps  bool             `gorm:"column:fee_without_maps"`
	BilledWh        *int64           `gorm:"column:billed_wh"`
	VehicleSnapshot models.JSONB     `gorm:"column:vehicle_snapshot;type:jsonb"`
	AddressSnapshot models.JSONB     `gorm:"column:address_snapshot;type:jsonb"`
}

type servedVanFacts struct {
	UnitID        uuid.UUID       `gorm:"column:unit_id"`
	VisitFees     decimal.Decimal `gorm:"column:visit_fees"`
	MinimumCharge decimal.Decimal `gorm:"column:minimum_charge"`
	PricePerKWh   decimal.Decimal `gorm:"column:price_per_kwh"`
	QuoteSnapshot models.JSONB    `gorm:"column:quote_snapshot;type:jsonb"`
}

// ReconcileBookings issues an invoice for every billed booking without one,
// then renders a bounded number of pending booking invoices. It runs after
// the charge pass and never blocks it.
func (service *Service) ReconcileBookings(ctx context.Context, limit int) error {
	if limit < 1 {
		limit = 20
	}
	var billed []discoveredRow
	if err := service.database.WithContext(ctx).Raw(`SELECT b.id, COALESCE(b.billed_at, b.created_at) AS at FROM cow_roaming_bookings b
        WHERE b.bill_status = 'BILLED'
          AND NOT EXISTS (SELECT 1 FROM cow_roaming_booking_invoices i WHERE i.cpo_id = b.cpo_id AND i.booking_id = b.id)
          AND (COALESCE(b.billed_at, b.created_at), b.id) > (?, ?)
        ORDER BY COALESCE(b.billed_at, b.created_at), b.id LIMIT ?`, service.bookingCursor.at, service.bookingCursor.id, limit).Scan(&billed).Error; err != nil {
		return fmt.Errorf("discover billed bookings: %w", err)
	}
	var failures []error
	for _, id := range service.bookingCursor.next(billed, limit) {
		if err := service.EnsureBookingInvoice(ctx, id); err != nil {
			failures = append(failures, workerobs.Item(fmt.Errorf("issue booking %s: %w", id, err)))
		}
	}
	for count := 0; count < limit; count++ {
		row, claimed, err := service.claimBookingGeneration(ctx)
		if err != nil {
			return errors.Join(append(failures, err)...)
		}
		if !claimed {
			break
		}
		generated, err := service.generateBooking(ctx, row)
		if err != nil {
			return errors.Join(append(failures, err)...)
		}
		if generated {
			service.completed(ctx)
		}
	}
	return errors.Join(failures...)
}

// EnsureBookingInvoice allocates the number and freezes the invoice of one
// billed booking (idempotent: an existing invoice is kept).
func (service *Service) EnsureBookingInvoice(ctx context.Context, bookingID uuid.UUID) error {
	return service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var facts []bookingFacts
		if err := tx.Raw(`SELECT id, cpo_id, customer_id, zone_id, created_at, closed_at, bill_status, bill_reason, bill_base, bill_gst_percent,
                bill_gst, bill_total, billed_at, fee_slab_ordinal, fee_road_meters, fee_without_maps, billed_wh, vehicle_snapshot, address_snapshot
            FROM cow_roaming_bookings WHERE id = ? FOR UPDATE`, bookingID).Scan(&facts).Error; err != nil {
			return err
		}
		if len(facts) != 1 {
			return nil
		}
		booking := facts[0]
		if booking.BillStatus == nil || *booking.BillStatus != "BILLED" || booking.BillTotal == nil || booking.BillBase == nil ||
			booking.BillGST == nil || booking.BillGSTPercent == nil || booking.BillReason == nil || booking.ClosedAt == nil {
			return nil
		}
		var existing int64
		if err := tx.Model(&bookingInvoiceRow{}).Where("cpo_id = ? AND booking_id = ?", booking.CPOID, booking.ID).Count(&existing).Error; err != nil {
			return err
		}
		if existing > 0 {
			return nil
		}
		var customer models.Customer
		if err := tx.First(&customer, "cpo_id = ? AND id = ?", booking.CPOID, booking.CustomerID).Error; err != nil {
			return fmt.Errorf("load booking customer: %w", err)
		}
		var cpo models.CPO
		if err := tx.First(&cpo, "id = ?", booking.CPOID).Error; err != nil {
			return fmt.Errorf("load booking CPO: %w", err)
		}
		var settings models.Settings
		if err := tx.Where("cpo_id = ?", booking.CPOID).First(&settings).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("load CPO settings: %w", err)
		}
		var vans []servedVanFacts
		if err := tx.Raw(`SELECT unit_id, visit_fees, minimum_charge, price_per_kwh, quote_snapshot FROM cow_roaming_booking_vans
            WHERE cpo_id = ? AND booking_id = ? AND responded_at IS NOT NULL AND state IN ('ACCEPTED', 'ENDED')
            ORDER BY responded_at DESC, id DESC LIMIT 1`, booking.CPOID, booking.ID).Scan(&vans).Error; err != nil {
			return fmt.Errorf("load served van: %w", err)
		}
		var names []string
		if err := tx.Raw(`SELECT name FROM cow_zones WHERE cpo_id = ? AND id = ?`, booking.CPOID, booking.ZoneID).Scan(&names).Error; err != nil {
			return fmt.Errorf("load zone: %w", err)
		}
		asset, hasLogo, migratedLogoPath, err := snapshotLogo(settings.InvoiceLogo)
		if err != nil {
			return fmt.Errorf("snapshot configured CPO invoice logo: %w", err)
		}
		if migratedLogoPath != nil {
			if err := tx.Model(&models.Settings{}).Where("cpo_id = ?", booking.CPOID).Update("invoice_logo", *migratedLogoPath).Error; err != nil {
				return fmt.Errorf("record imported legacy CPO invoice logo: %w", err)
			}
		}
		issuedAt := service.now()
		year := indianFinancialYear(issuedAt, service.displayZone)
		serial, err := allocateSerial(tx, booking.CPOID, year, issuedAt)
		if err != nil {
			return err
		}
		invoiceID := uuid.New()
		snapshot := buildBookingSnapshot(invoiceID, booking, customer, cpo, settings, vans, names, issuedAt, year, serial)
		if err := tx.Raw(`SELECT code FROM cow_units WHERE cpo_id = ? AND id = ?`, booking.CPOID, firstUnit(vans)).Scan(&snapshot.UnitCode).Error; err != nil {
			return fmt.Errorf("load unit code: %w", err)
		}
		var logo *string
		if hasLogo {
			snapshot.LogoSHA256 = asset.hash
			hash := asset.hash
			logo = &hash
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&models.InvoiceAsset{MIMEType: asset.mimeType, SHA256: asset.hash, Content: asset.content, CreatedAt: issuedAt}).Error; err != nil {
				return err
			}
		}
		snapshotJSON, err := toJSONB(snapshot)
		if err != nil {
			return err
		}
		row := bookingInvoiceRow{ID: invoiceID, CPOID: booking.CPOID, CustomerID: booking.CustomerID, BookingID: booking.ID, InvoiceNumber: snapshot.InvoiceNumber,
			FinancialYear: year, Serial: serial, IssuedAt: issuedAt, SnapshotVersion: bookingSnapshotVersion, RendererVersion: bookingRendererVersion,
			Snapshot: snapshotJSON, LogoSHA256: logo, GenerationStatus: "PENDING", AvailableAt: issuedAt, CreatedAt: issuedAt, UpdatedAt: issuedAt}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		var rollout models.InvoiceRollout
		if err := tx.First(&rollout, 1).Error; err != nil {
			return err
		}
		if service.sender != nil && booking.BilledAt != nil && !booking.BilledAt.Before(rollout.AutomaticEmailFrom) && strings.TrimSpace(customer.Email) != "" {
			return tx.Create(&bookingDeliveryRow{ID: uuid.New(), InvoiceID: invoiceID, Recipient: customer.Email, Status: "PENDING", MaxAttempts: 8,
				AvailableAt: issuedAt, CreatedAt: issuedAt, UpdatedAt: issuedAt}).Error
		}
		return nil
	})
}

func firstUnit(vans []servedVanFacts) uuid.UUID {
	if len(vans) == 0 {
		return uuid.Nil
	}
	return vans[0].UnitID
}

func snapshotText(snapshot models.JSONB, key string) string {
	value, _ := snapshot[key].(string)
	return strings.TrimSpace(value)
}

// bookingOutcome is the invoice's plain words for a bill reason.
func bookingOutcome(reason string) (title, basis string) {
	switch reason {
	case "EN_ROUTE_CANCEL":
		return "Cancellation after the van set off", "Distance slab minimum"
	case "DOOR_CANCEL":
		return "Cancellation after the van arrived", "Slab minimum charge"
	case "NO_SHOW":
		return "Customer not available at the van", "Slab minimum charge"
	case "CANNOT_CHARGE":
		return "Car could not be charged (customer side)", "Slab minimum charge"
	case "CHARGED":
		return "Charging at your place", "Energy delivered"
	case "CHARGED_FAULT":
		return "Charging at your place (ended on our side, minimum charge waived)", "Energy delivered"
	default:
		return "Van booking", "Charge"
	}
}

func buildBookingSnapshot(invoiceID uuid.UUID, booking bookingFacts, customer models.Customer, cpo models.CPO, settings models.Settings,
	vans []servedVanFacts, zoneNames []string, issuedAt time.Time, year string, serial int64) bookingSnapshot {
	title, basis := bookingOutcome(*booking.BillReason)
	snapshot := bookingSnapshot{SchemaVersion: bookingSnapshotVersion, InvoiceID: invoiceID.String(), InvoiceNumber: invoiceNumber(year, serial),
		FinancialYear: year, IssuedAt: issuedAt,
		Supplier:  supplierSnapshot{Name: cpo.BusinessName, CompanyType: string(cpo.CompanyType), GSTIN: cpo.GSTIN, Address: cpo.Address, City: cpo.City, State: string(cpo.State), Pincode: cpo.Pincode},
		Customer:  customerSnapshot{ID: customer.ID.String(), FullName: customer.FullName, Email: customer.Email, Phone: customer.Phone},
		BookingID: booking.ID.String(), VehicleNumber: snapshotText(booking.VehicleSnapshot, "vehicle_number"),
		Place:    joinInvoiceParts(", ", snapshotText(booking.AddressSnapshot, "line1"), snapshotText(booking.AddressSnapshot, "line2"), snapshotText(booking.AddressSnapshot, "locality"), snapshotText(booking.AddressSnapshot, "city"), snapshotText(booking.AddressSnapshot, "postal_code")),
		BookedAt: booking.CreatedAt, ClosedAt: *booking.ClosedAt, Outcome: title,
		Base: booking.BillBase.StringFixed(2), GSTPercent: booking.BillGSTPercent.StringFixed(2), GST: booking.BillGST.StringFixed(2),
		Total: booking.BillTotal.StringFixed(2), Currency: "INR", WithoutMaps: booking.FeeWithoutMaps}
	if len(zoneNames) == 1 {
		snapshot.ZoneName = zoneNames[0]
	}
	if settings.InvoiceNote != nil {
		snapshot.InvoiceNote = strings.TrimSpace(*settings.InvoiceNote)
	}
	if booking.FeeRoadMeters != nil {
		km := decimal.NewFromInt(int64(*booking.FeeRoadMeters)).Div(decimal.NewFromInt(1000)).StringFixed(1) + " km"
		snapshot.RoadKM = &km
	}
	base := *booking.BillBase
	visit := decimal.Zero
	if len(vans) == 1 {
		quote := vans[0].QuoteSnapshot
		flag := "no_show_charges_visit_fees"
		if *booking.BillReason == "EN_ROUTE_CANCEL" {
			flag = "en_route_cancel_charges_visit_fees"
		}
		if on, _ := quote[flag].(bool); on && vans[0].VisitFees.IsPositive() && !base.LessThan(vans[0].VisitFees) {
			visit = vans[0].VisitFees
		}
		for key, target := range map[string]**string{"cgst_rate": &snapshot.Tax.CGSTRate, "sgst_rate": &snapshot.Tax.SGSTRate, "igst_rate": &snapshot.Tax.IGSTRate} {
			if text := snapshotText(quote, key); text != "" {
				value := text
				*target = &value
			}
		}
	}
	if reason := *booking.BillReason; (reason == "CHARGED" || reason == "CHARGED_FAULT") && len(vans) == 1 {
		snapshot.Lines = chargedLines(reason, base, vans[0], booking.BilledWh)
		return snapshot
	}
	feeBasis := basis
	if booking.FeeSlabOrdinal != nil {
		feeBasis = fmt.Sprintf("%s, slab %d", basis, *booking.FeeSlabOrdinal)
	}
	if snapshot.RoadKM != nil {
		feeBasis += " · " + *snapshot.RoadKM + " driven"
	}
	if booking.FeeWithoutMaps {
		feeBasis += " · distance not available, first slab"
	}
	snapshot.Lines = append(snapshot.Lines, bookingLine{Description: title, Basis: feeBasis, Amount: base.Sub(visit).StringFixed(2)})
	if visit.IsPositive() {
		snapshot.Lines = append(snapshot.Lines, bookingLine{Description: "Visit fees", Basis: "Zone visit fees", Amount: visit.StringFixed(2)})
	}
	return snapshot
}

// chargedLines is a charged booking's lines (rules 15 and 17): the visit
// fees, then the energy at the frozen price; on the customer's side the slab
// minimum replaces the energy when it is larger.
func chargedLines(reason string, base decimal.Decimal, van servedVanFacts, billedWh *int64) []bookingLine {
	var wh int64
	if billedWh != nil {
		wh = *billedWh
	}
	kwh := decimal.NewFromInt(wh).Div(decimal.NewFromInt(1000))
	visit := decimal.Min(van.VisitFees, base)
	lines := []bookingLine{}
	if visit.IsPositive() {
		lines = append(lines, bookingLine{Description: "Visit fees", Basis: "Zone visit fees", Amount: visit.StringFixed(2)})
	}
	rest := base.Sub(visit)
	energy := van.PricePerKWh.Mul(kwh).Round(2)
	basis := fmt.Sprintf("%s kWh at %s per kWh", kwh.StringFixed(3), van.PricePerKWh.StringFixed(2))
	if reason == "CHARGED" && rest.GreaterThan(energy) {
		lines = append(lines, bookingLine{Description: "Minimum charge", Basis: "Slab minimum charge (energy " + basis + " came to less)", Amount: rest.StringFixed(2)})
		return lines
	}
	return append(lines, bookingLine{Description: "Energy delivered", Basis: basis, Amount: rest.StringFixed(2)})
}

// bookingChargeRows is the charges table: fee lines, the GST split and the
// total. A rate split that does not add up to the frozen GST shows one GST
// line instead of inventing components.
func bookingChargeRows(snapshot bookingSnapshot) []invoiceChargeRow {
	rows := []invoiceChargeRow{}
	for _, line := range snapshot.Lines {
		rows = append(rows, invoiceChargeRow{Description: line.Description, Basis: line.Basis, Amount: formatMoney(snapshot.Currency, line.Amount)})
	}
	base, _ := decimal.NewFromString(snapshot.Base)
	gst, _ := decimal.NewFromString(snapshot.GST)
	split := []invoiceChargeRow{}
	sum := decimal.Zero
	for _, tax := range []struct {
		name string
		rate *string
	}{{"CGST", snapshot.Tax.CGSTRate}, {"SGST", snapshot.Tax.SGSTRate}, {"IGST", snapshot.Tax.IGSTRate}} {
		if tax.rate == nil {
			continue
		}
		rate, err := decimal.NewFromString(*tax.rate)
		if err != nil || !rate.IsPositive() {
			continue
		}
		amount := base.Mul(rate).Div(decimal.NewFromInt(100)).Round(2)
		sum = sum.Add(amount)
		split = append(split, invoiceChargeRow{Description: tax.name, Basis: rate.String() + "% rate", Amount: formatMoney(snapshot.Currency, amount.StringFixed(2))})
	}
	if len(split) > 0 && sum.Equal(gst) {
		rows = append(rows, split...)
	} else {
		rows = append(rows, invoiceChargeRow{Description: "GST", Basis: snapshot.GSTPercent + "% rate", Amount: formatMoney(snapshot.Currency, snapshot.GST)})
	}
	return append(rows, invoiceChargeRow{Description: "Final total", Basis: "Paid from wallet", Amount: formatMoney(snapshot.Currency, snapshot.Total), Total: true})
}

func (service *Service) claimBookingGeneration(ctx context.Context) (bookingInvoiceRow, bool, error) {
	database := service.database.WithContext(ctx)
	if err := database.Exec(`UPDATE cow_roaming_booking_invoices
        SET generation_status = 'FAILED', generation_locked_at = NULL,
            last_generation_error = COALESCE(last_generation_error, 'Generation attempt limit reached after stale claim.'),
            available_at = now(), updated_at = now()
        WHERE generation_status = 'GENERATING' AND generation_attempts >= ?
          AND generation_locked_at < now() - (? * interval '1 second')`, maxGenerationAttempts, invoiceGenerationLock.Seconds()).Error; err != nil {
		return bookingInvoiceRow{}, false, err
	}
	var row bookingInvoiceRow
	result := database.Raw(`UPDATE cow_roaming_booking_invoices SET generation_status = 'GENERATING', generation_locked_at = now(),
            generation_attempts = generation_attempts + 1, updated_at = now()
        WHERE id = (SELECT id FROM cow_roaming_booking_invoices WHERE `+generationDue+`
            ORDER BY available_at, created_at FOR UPDATE SKIP LOCKED LIMIT 1) RETURNING *`, maxGenerationAttempts, invoiceGenerationLock.Seconds()).Scan(&row)
	if result.Error != nil {
		return row, false, result.Error
	}
	return row, result.RowsAffected == 1, nil
}

func decodeBookingSnapshot(value models.JSONB) (bookingSnapshot, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return bookingSnapshot{}, err
	}
	var snapshot bookingSnapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return bookingSnapshot{}, err
	}
	if snapshot.SchemaVersion != bookingSnapshotVersion || snapshot.InvoiceNumber == "" {
		return bookingSnapshot{}, errors.New("unsupported booking invoice snapshot")
	}
	return snapshot, nil
}

func (service *Service) generateBooking(ctx context.Context, row bookingInvoiceRow) (bool, error) {
	fail := func(cause error) (bool, error) {
		now := service.now()
		status := generationFailureStatus(row.GenerationAttempts)
		available := now.Add(retryDelay(row.GenerationAttempts))
		if status == "FAILED" {
			available = now
		}
		return false, service.database.WithContext(ctx).Model(&bookingInvoiceRow{}).Where("id = ? AND generation_status = 'GENERATING'", row.ID).
			Updates(map[string]any{"generation_status": status, "generation_locked_at": nil, "available_at": available, "last_generation_error": boundedError(cause), "updated_at": now}).Error
	}
	snapshot, err := decodeBookingSnapshot(row.Snapshot)
	if err != nil {
		return fail(err)
	}
	var logo image.Image
	if row.LogoSHA256 != nil {
		var asset models.InvoiceAsset
		if err := service.database.WithContext(ctx).First(&asset, "sha256 = ?", *row.LogoSHA256).Error; err != nil {
			return fail(err)
		}
		logo, _, _ = image.Decode(bytes.NewReader(asset.Content))
	}
	pdf, err := renderBookingPDF(snapshot, logo, service.displayZone)
	if err != nil {
		return fail(err)
	}
	path, size, hash, err := service.publishObject(filepath.Join(row.CPOID.String(), row.FinancialYear, "booking-"+row.ID.String()+".pdf"), pdf)
	if err != nil {
		return fail(err)
	}
	now := service.now()
	if err := service.database.WithContext(ctx).Model(&bookingInvoiceRow{}).Where("id = ? AND generation_status = 'GENERATING'", row.ID).Updates(map[string]any{
		"generation_status": "READY", "generation_locked_at": nil, "last_generation_error": nil, "storage_path": path, "mime_type": "application/pdf",
		"file_size": size, "sha256": hash, "ready_at": now, "updated_at": now}).Error; err != nil {
		return false, fmt.Errorf("mark booking invoice ready: %w", err)
	}
	return true, requeueFailedDelivery(service.database.WithContext(ctx), "cow_roaming_booking_invoice_deliveries", "invoice_id", row.ID, now)
}

// renderBookingPDF draws one A4 page in the same style as charge invoices.
func renderBookingPDF(snapshot bookingSnapshot, logo image.Image, zone *time.Location) ([]byte, error) {
	fonts, err := newInvoiceFonts()
	if err != nil {
		return nil, err
	}
	defer fonts.latin.Destroy()
	defer fonts.bengali.Destroy()
	defer fonts.devanagari.Destroy()
	document := canvas.New(210, 297)
	page := invoicePageLayout{context: canvas.NewContext(document), fonts: fonts}
	y := page.bookingHeader(snapshot, logo, zone)
	y = page.bookingParties(snapshot, y-7)
	y = page.bookingSummary(snapshot, zone, y-7)
	y = page.chargeTable("Booking charges", bookingChargeRows(snapshot), y-8)
	if note := strings.TrimSpace(snapshot.InvoiceNote); note != "" {
		y = page.note(note, y-7)
	}
	height := maxFloat(297, -y+38)
	if height > 5080 {
		return nil, fmt.Errorf("invoice content exceeds supported single-page dimensions")
	}
	document.Transform(canvas.Identity.Translate(0, height-15))
	footer := invoicePageLayout{context: canvas.NewContext(document), fonts: fonts}
	footer.rule(15, 17, 180)
	footer.text("Van Booking Invoice", 15, 12, 90, 7.5, false, invoiceMuted)
	footer.textRight(snapshot.InvoiceNumber+"  ·  1 / 1", 195, 12, 85, 7.5, false, invoiceMuted)
	var output bytes.Buffer
	renderer := canvaspdf.New(&output, 210, height, &canvaspdf.Options{Compress: true, SubsetFonts: true, ImageEncoding: canvas.Lossless})
	renderer.SetInfo("Van Booking Invoice "+snapshot.InvoiceNumber, "Van booking invoice", "charging,invoice", snapshot.Supplier.Name, bookingRendererVersion)
	document.RenderTo(renderer)
	if err := renderer.Close(); err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}

func (p invoicePageLayout) bookingHeader(snapshot bookingSnapshot, logo image.Image, zone *time.Location) float64 {
	return p.documentHeader(documentHeading{Title: "INVOICE", Subtitle: "EV charging van booking", Number: snapshot.InvoiceNumber, IssuedAt: snapshot.IssuedAt, Supplier: snapshot.Supplier}, logo, zone)
}

type documentHeading struct {
	Title, Subtitle, Number string
	Status                  string // "Paid · Wallet" when empty
	IssuedAt                time.Time
	Supplier                supplierSnapshot
}

func (p invoicePageLayout) documentHeader(heading documentHeading, logo image.Image, zone *time.Location) float64 {
	x, width := 15.0, 110.0
	if logo != nil {
		fillInvoiceRect(p.context, 15, -26, 30, 26, invoiceTint)
		p.context.FitImage(logo, invoiceV3LogoBounds(0), canvas.ImageContain)
		x, width = 50, 75
	}
	left := -p.text(heading.Supplier.Name, x, 0, width, 12, true, invoiceInk) - 2
	address := joinInvoiceParts("\n", heading.Supplier.Address, joinInvoiceParts(", ", heading.Supplier.City, heading.Supplier.State, heading.Supplier.Pincode))
	left -= p.text(address, x, left, width, 8, false, invoiceMuted) + 2
	left -= p.text(optionalTextLine("GSTIN", heading.Supplier.GSTIN), x, left, width, 8, false, invoiceInk)
	right := -p.textRight(heading.Title, 195, 0, 60, 22, true, invoiceInk) - 1.5
	right -= p.textRight(heading.Subtitle, 195, right, 60, 8, false, invoiceMuted) + 4
	right -= p.textRight(heading.Number, 195, right, 60, 9, true, invoiceInk) + 1.5
	right -= p.textRight("Issued "+formatInvoiceTime(heading.IssuedAt, zone), 195, right, 60, 7.5, false, invoiceMuted) + 2
	status := heading.Status
	if status == "" {
		status = "Paid · Wallet"
	}
	right -= p.textRight(status, 195, right, 60, 8, true, invoiceTeal)
	bottom := -maxFloat(32, maxFloat(-left, -right)) - 5
	p.rule(15, bottom, 180)
	return bottom
}

func (p invoicePageLayout) bookingParties(snapshot bookingSnapshot, top float64) float64 {
	left := top - p.text("BILLED TO", 15, top, 85, 7.5, true, invoiceTeal) - 2
	left -= p.text(snapshot.Customer.FullName, 15, left, 85, 10, true, invoiceInk) + 1
	left -= p.text(joinInvoiceParts("\n", snapshot.Customer.Email, optionalLine("Phone", snapshot.Customer.Phone)), 15, left, 85, 8, false, invoiceMuted)
	right := top - p.text("SERVICE PLACE", 110, top, 85, 7.5, true, invoiceTeal) - 2
	right -= p.text(joinInvoiceParts(" · ", optionalTextLine("Zone", snapshot.ZoneName), optionalTextLine("Van", snapshot.UnitCode)), 110, right, 85, 10, true, invoiceInk) + 1
	right -= p.text(joinInvoiceParts("\n", snapshot.Place, optionalTextLine("Vehicle", snapshot.VehicleNumber)), 110, right, 85, 8, false, invoiceMuted)
	return -maxFloat(-left, -right)
}

func (p invoicePageLayout) bookingSummary(snapshot bookingSnapshot, zone *time.Location, top float64) float64 {
	values := []invoiceSummaryValue{
		{Label: "BOOKED", Value: invoiceSummaryTime(snapshot.BookedAt, zone)},
		{Label: "CLOSED", Value: invoiceSummaryTime(snapshot.ClosedAt, zone)},
		{Label: "OUTCOME", Value: snapshot.Outcome},
		{Label: "BOOKING", Value: shortID(snapshot.BookingID)},
	}
	height := 0.0
	for _, value := range values {
		height = maxFloat(height, p.fonts.textBox(value.Value, 8.5, 37, true).Bounds().H()+13)
	}
	fillInvoiceRect(p.context, 15, top-height, 180, height, invoiceTint)
	for index, value := range values {
		x := 19 + float64(index)*45
		p.text(value.Label, x, top-4, 37, 7.5, true, invoiceMuted)
		p.text(value.Value, x, top-9, 37, 8.5, true, invoiceInk)
	}
	bottom := top - height - 3
	return bottom - p.text("Booking "+snapshot.BookingID, 15, bottom, 180, 7.5, false, invoiceMuted)
}

func shortID(id string) string {
	if len(id) >= 8 {
		return strings.ToUpper(id[:8])
	}
	return id
}

// chargeTable draws a titled charges table from ready rows.
func (p invoicePageLayout) chargeTable(title string, rows []invoiceChargeRow, top float64) float64 {
	top = p.heading(title, top)
	fillInvoiceRect(p.context, 15, top-8, 180, 8, invoiceInk)
	for index, label := range []string{"Description", "Basis", "Amount"} {
		text := p.fonts.textBoxColor(label, 8, 40, true, color.White)
		x := []float64{19, 92, 191 - text.Bounds().W()}[index]
		p.context.DrawText(x, invoiceTextTopCentered(top, 8, text), text)
	}
	top -= 8
	for _, row := range rows {
		size := 8.5
		if row.Total {
			size = 12
		}
		descriptionHeight := p.fonts.textBox(row.Description, size, 69, row.Total).Bounds().H()
		basisHeight := p.fonts.textBox(row.Basis, 8, 57, false).Bounds().H()
		amountHeight := p.fonts.textBox(row.Amount, size, 38, row.Total).Bounds().H()
		height := maxFloat(9, maxFloat(descriptionHeight, maxFloat(basisHeight, amountHeight))+6)
		if row.Total {
			top -= 2
			height = maxFloat(height, 15)
			fillInvoiceRect(p.context, 15, top-height, 180, height, invoiceTint)
		}
		p.text(row.Description, 19, top-(height-descriptionHeight)/2, 69, size, row.Total, invoiceInk)
		p.text(row.Basis, 92, top-(height-basisHeight)/2, 57, 8, false, invoiceMuted)
		p.textRight(row.Amount, 191, top-(height-amountHeight)/2, 38, size, row.Total, invoiceInk)
		top -= height
		if !row.Total {
			p.rule(15, top, 180)
		}
	}
	return top
}

// DeliverPendingBookings emails booking invoices (same rules as charge
// invoices: a stale SENDING claim becomes AMBIGUOUS, never re-sent).
func (service *Service) DeliverPendingBookings(ctx context.Context, limit int) error {
	for index := 0; index < limit; index++ {
		var delivery bookingDeliveryRow
		result := service.database.WithContext(ctx).Raw(`UPDATE cow_roaming_booking_invoice_deliveries
            SET status = CASE WHEN status = 'SENDING' THEN 'AMBIGUOUS' ELSE 'SENDING' END, locked_at = now(),
                attempts = CASE WHEN status = 'SENDING' THEN attempts ELSE attempts + 1 END, updated_at = now(),
                last_error = CASE WHEN status = 'SENDING' THEN 'SMTP outcome became ambiguous after a stale delivery claim.' ELSE last_error END
            WHERE id = (SELECT id FROM cow_roaming_booking_invoice_deliveries
                WHERE (status = 'PENDING' AND available_at <= now() AND attempts < max_attempts)
                   OR (status = 'SENDING' AND locked_at < now() - (? * interval '1 second'))
                ORDER BY available_at, created_at FOR UPDATE SKIP LOCKED LIMIT 1) RETURNING *`, invoiceDeliveryLock.Seconds()).Scan(&delivery)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return nil
		}
		if delivery.Status == "AMBIGUOUS" {
			continue
		}
		sent, err := service.deliverBooking(ctx, delivery)
		if err != nil {
			return err
		}
		if sent {
			service.completed(ctx)
		}
	}
	return nil
}

func (service *Service) deliverBooking(ctx context.Context, delivery bookingDeliveryRow) (bool, error) {
	database := service.database.WithContext(ctx)
	update := func(values map[string]any) error {
		values["updated_at"] = service.now()
		return database.Model(&bookingDeliveryRow{}).Where("id = ? AND status = 'SENDING'", delivery.ID).Updates(values).Error
	}
	retry := func(cause error) (bool, error) {
		status, available := "PENDING", service.now().Add(retryDelay(delivery.Attempts))
		if delivery.Attempts >= delivery.MaxAttempts {
			status, available = "FAILED", service.now()
		}
		return false, update(map[string]any{"status": status, "available_at": available, "locked_at": nil, "last_error": boundedError(cause)})
	}
	var row bookingInvoiceRow
	if err := database.First(&row, "id = ?", delivery.InvoiceID).Error; err != nil {
		return retry(err)
	}
	content, name, _, err := service.openBookingFile(row)
	if err != nil {
		return retry(err)
	}
	data, err := io.ReadAll(content)
	content.Close()
	if err != nil {
		return retry(err)
	}
	snapshot, err := decodeBookingSnapshot(row.Snapshot)
	if err != nil {
		return retry(err)
	}
	if service.sender == nil {
		return retry(errors.New("invoice SMTP sender unavailable"))
	}
	issuer := invoiceIssuerDisplayName(snapshot.Supplier)
	subject := "Van booking invoice " + snapshot.InvoiceNumber
	if issuer != "" {
		subject = issuer + " van booking invoice " + snapshot.InvoiceNumber
	}
	greeting := "Hello,"
	if strings.TrimSpace(snapshot.Customer.FullName) != "" {
		greeting = "Hello " + strings.TrimSpace(snapshot.Customer.FullName) + ","
	}
	body := strings.Join([]string{greeting, "", strings.TrimSpace(snapshot.Supplier.Name) + " has issued invoice " + snapshot.InvoiceNumber + " for your van booking.",
		"Amount: " + formatMoney(snapshot.Currency, snapshot.Total) + " (" + formatMoney(snapshot.Currency, snapshot.Base) + " + " + snapshot.GSTPercent + "% GST)",
		snapshot.Outcome, "", "Your invoice PDF is attached."}, "\n")
	prepared, err := service.sender.PrepareInvoice(row.CPOID, delivery.Recipient, subject, body, data, name, issuer)
	if err != nil {
		return retry(err)
	}
	sendCtx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	if err := prepared(sendCtx); err != nil {
		return false, update(map[string]any{"status": "AMBIGUOUS", "locked_at": nil, "last_error": boundedError(err)})
	}
	now := service.now()
	return true, update(map[string]any{"status": "SENT", "sent_at": now, "locked_at": nil, "last_error": nil})
}

// openBookingFile opens a READY booking invoice and checks its bytes.
func (service *Service) openBookingFile(row bookingInvoiceRow) (io.ReadSeekCloser, string, time.Time, error) {
	return service.openStored(storedDocument{status: row.GenerationStatus, path: row.StoragePath, size: row.FileSize, sha256: row.SHA256, number: row.InvoiceNumber},
		func(reason string) { service.markBookingCorrupt(row.ID, reason) })
}

// storedDocument is where a generated PDF lies and what its bytes must be.
type storedDocument struct {
	status string
	path   *string
	size   *int64
	sha256 *string
	number string
}

// openStored opens a READY document and checks its bytes; corrupt records a
// missing or changed file.
func (service *Service) openStored(document storedDocument, corrupt func(reason string)) (io.ReadSeekCloser, string, time.Time, error) {
	switch document.status {
	case "READY":
	case "FAILED", "CORRUPT":
		return nil, "", time.Time{}, ErrCorrupt
	default:
		return nil, "", time.Time{}, ErrNotReady
	}
	if document.path == nil || document.sha256 == nil || document.size == nil {
		return nil, "", time.Time{}, ErrNotReady
	}
	path, err := service.safePath(*document.path)
	if err != nil {
		return nil, "", time.Time{}, err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		corrupt("invoice file is unavailable")
		return nil, "", time.Time{}, ErrCorrupt
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, "", time.Time{}, err
	}
	digest := sha256.New()
	size, readErr := io.Copy(digest, file)
	if readErr != nil || size != *document.size || hex.EncodeToString(digest.Sum(nil)) != *document.sha256 {
		file.Close()
		corrupt("invoice file failed integrity validation")
		return nil, "", time.Time{}, ErrCorrupt
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		file.Close()
		return nil, "", time.Time{}, err
	}
	return file, downloadFilename(document.number), info.ModTime(), nil
}

func (service *Service) markBookingCorrupt(id uuid.UUID, reason string) {
	now := service.now()
	_ = service.database.Model(&bookingInvoiceRow{}).Where("id = ? AND generation_status = 'READY'", id).
		Updates(map[string]any{"generation_status": "CORRUPT", "available_at": now, "last_generation_error": reason, "updated_at": now}).Error
}

// OpenCustomerBooking opens the customer's own booking invoice PDF.
func (service *Service) OpenCustomerBooking(ctx context.Context, cpoID, customerID, bookingID uuid.UUID) (io.ReadSeekCloser, string, time.Time, error) {
	var row bookingInvoiceRow
	if err := service.database.WithContext(ctx).Where("cpo_id = ? AND customer_id = ? AND booking_id = ?", cpoID, customerID, bookingID).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, "", time.Time{}, os.ErrNotExist
		}
		return nil, "", time.Time{}, err
	}
	return service.openBookingFile(row)
}
