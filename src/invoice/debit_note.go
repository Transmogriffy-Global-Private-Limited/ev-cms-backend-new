package invoice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/commercial"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/workerobs"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/tdewolff/canvas"
	canvaspdf "github.com/tdewolff/canvas/renderers/pdf"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// GST debit notes: the paper for money taken after the invoice was made,
// because the charger sent its final reading late (ADR 0018 rules 17 and 22).
// One note per late wallet debit, of a charge or of a van booking. It names
// the first invoice, which never changes, and is numbered in its own series.

const (
	debitNoteSnapshotVersion = 1
	debitNoteRendererVersion = "canvas-noto-debit-note-v1"
)

type debitNoteRow struct {
	ID                  uuid.UUID       `gorm:"column:id;primaryKey"`
	CPOID               uuid.UUID       `gorm:"column:cpo_id"`
	CustomerID          uuid.UUID       `gorm:"column:customer_id"`
	WalletTransactionID uuid.UUID       `gorm:"column:wallet_transaction_id"`
	SessionInvoiceID    *uuid.UUID      `gorm:"column:session_invoice_id"`
	BookingInvoiceID    *uuid.UUID      `gorm:"column:booking_invoice_id"`
	NoteNumber          string          `gorm:"column:note_number"`
	FinancialYear       string          `gorm:"column:financial_year"`
	Serial              int64           `gorm:"column:serial"`
	IssuedAt            time.Time       `gorm:"column:issued_at"`
	Taxable             decimal.Decimal `gorm:"column:taxable"`
	GST                 decimal.Decimal `gorm:"column:gst"`
	Total               decimal.Decimal `gorm:"column:total"`
	SnapshotVersion     int             `gorm:"column:snapshot_version"`
	RendererVersion     string          `gorm:"column:renderer_version"`
	Snapshot            models.JSONB    `gorm:"column:snapshot;type:jsonb"`
	LogoSHA256          *string         `gorm:"column:logo_sha256"`
	GenerationStatus    string          `gorm:"column:generation_status"`
	GenerationAttempts  int             `gorm:"column:generation_attempts"`
	AvailableAt         time.Time       `gorm:"column:available_at"`
	GenerationLockedAt  *time.Time      `gorm:"column:generation_locked_at"`
	LastGenerationError *string         `gorm:"column:last_generation_error"`
	StoragePath         *string         `gorm:"column:storage_path"`
	MIMEType            *string         `gorm:"column:mime_type"`
	FileSize            *int64          `gorm:"column:file_size"`
	SHA256              *string         `gorm:"column:sha256"`
	ReadyAt             *time.Time      `gorm:"column:ready_at"`
	CreatedAt           time.Time       `gorm:"column:created_at"`
	UpdatedAt           time.Time       `gorm:"column:updated_at"`
}

func (debitNoteRow) TableName() string { return "debit_notes" }

type debitNoteDeliveryRow struct {
	ID          uuid.UUID  `gorm:"column:id;primaryKey"`
	DebitNoteID uuid.UUID  `gorm:"column:debit_note_id"`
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

func (debitNoteDeliveryRow) TableName() string { return "debit_note_deliveries" }

// debitNoteSnapshot is the immutable content of a debit note.
type debitNoteSnapshot struct {
	SchemaVersion   int                `json:"schema_version"`
	DebitNoteID     string             `json:"debit_note_id"`
	NoteNumber      string             `json:"note_number"`
	FinancialYear   string             `json:"financial_year"`
	IssuedAt        time.Time          `json:"issued_at"`
	InvoiceNumber   string             `json:"invoice_number"`
	InvoiceIssuedAt time.Time          `json:"invoice_issued_at"`
	InvoiceTotal    string             `json:"invoice_total"`
	Supplier        supplierSnapshot   `json:"supplier"`
	Customer        customerSnapshot   `json:"customer"`
	SessionID       string             `json:"session_id,omitempty"`
	BookingID       string             `json:"booking_id,omitempty"`
	Place           string             `json:"place,omitempty"`
	TakenAt         time.Time          `json:"taken_at"`
	Description     string             `json:"description"`
	Basis           string             `json:"basis"`
	Taxable         string             `json:"taxable"`
	GSTPercent      string             `json:"gst_percent"`
	GST             string             `json:"gst"`
	Total           string             `json:"total"`
	Currency        string             `json:"currency"`
	Tax             invoiceTaxSnapshot `json:"tax"`
	Taxes           []debitNoteTax     `json:"taxes"`
	InvoiceNote     string             `json:"invoice_note,omitempty"`
	LogoSHA256      string             `json:"logo_sha256,omitempty"`
}

type debitNoteTax struct {
	Name   string `json:"name"`
	Rate   string `json:"rate"`
	Amount string `json:"amount"`
}

func debitNoteNumber(year string, serial int64) string {
	return fmt.Sprintf("DN/%s/%06d", year, serial)
}

// ReconcileDebitNotes issues a note for every late debit without one, then
// renders a bounded number of pending notes. A late debit whose first invoice
// is not made yet waits for it: a note must name its invoice.
func (service *Service) ReconcileDebitNotes(ctx context.Context, limit int) error {
	if limit < 1 {
		limit = 20
	}
	var late []discoveredRow
	if err := service.database.WithContext(ctx).Raw(`SELECT w.id, w.created_at AS at FROM wallet_transactions w
        WHERE (w.idempotency_key LIKE 'charging-late-completion-%' OR w.idempotency_key LIKE 'roaming-booking-late-%')
          AND w.transaction_type = 'DEBIT' AND w.status = 'COMPLETED'
          AND NOT EXISTS (SELECT 1 FROM debit_notes n WHERE n.wallet_transaction_id = w.id)
          AND (EXISTS (SELECT 1 FROM charging_session_invoices i WHERE i.session_id = w.session_id)
            OR EXISTS (SELECT 1 FROM cow_roaming_booking_invoices i WHERE i.cpo_id = w.cpo_id AND i.booking_id = w.roaming_booking_id))
          AND (w.created_at, w.id) > (?, ?)
        ORDER BY w.created_at, w.id LIMIT ?`, service.debitNoteCursor.at, service.debitNoteCursor.id, limit).Scan(&late).Error; err != nil {
		return fmt.Errorf("discover late debits: %w", err)
	}
	var failures []error
	for _, id := range service.debitNoteCursor.next(late, limit) {
		if err := service.EnsureDebitNote(ctx, id); err != nil {
			failures = append(failures, workerobs.Item(fmt.Errorf("issue debit note for wallet transaction %s: %w", id, err)))
		}
	}
	for count := 0; count < limit; count++ {
		row, claimed, err := service.claimDebitNoteGeneration(ctx)
		if err != nil {
			return errors.Join(append(failures, err)...)
		}
		if !claimed {
			break
		}
		generated, err := service.generateDebitNote(ctx, row)
		if err != nil {
			return errors.Join(append(failures, err)...)
		}
		if generated {
			service.completed(ctx)
		}
	}
	return errors.Join(failures...)
}

// EnsureDebitNote allocates the number and freezes the note of one late debit
// (idempotent: an existing note is kept).
func (service *Service) EnsureDebitNote(ctx context.Context, transactionID uuid.UUID) error {
	return service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var debit models.WalletTransaction
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&debit, "id = ?", transactionID).Error; err != nil {
			return fmt.Errorf("load late debit: %w", err)
		}
		var existing int64
		if err := tx.Model(&debitNoteRow{}).Where("wallet_transaction_id = ?", debit.ID).Count(&existing).Error; err != nil {
			return err
		}
		if existing > 0 {
			return nil
		}
		row := debitNoteRow{ID: uuid.New(), CPOID: debit.CPOID, WalletTransactionID: debit.ID, SnapshotVersion: debitNoteSnapshotVersion, RendererVersion: debitNoteRendererVersion, GenerationStatus: "PENDING"}
		snapshot := debitNoteSnapshot{SchemaVersion: debitNoteSnapshotVersion, DebitNoteID: row.ID.String(), TakenAt: debit.CreatedAt, Total: debit.Amount.StringFixed(2)}
		var err error
		switch {
		case debit.SessionID != nil:
			err = fillSessionDebitNote(tx, debit, &row, &snapshot)
		case debit.RoamingBookingID != nil:
			err = fillBookingDebitNote(tx, debit, &row, &snapshot)
		default:
			err = errors.New("late debit belongs to no charge or booking")
		}
		if err != nil {
			return err
		}
		if err := splitDebitNote(debit.Amount, &row, &snapshot); err != nil {
			return err
		}
		// The number comes last, so a note that cannot be made uses none.
		row.IssuedAt = service.now()
		row.FinancialYear = indianFinancialYear(row.IssuedAt, service.displayZone)
		if row.Serial, err = allocateSerialIn(tx, "debit_note_number_sequences", row.CPOID, row.FinancialYear, row.IssuedAt); err != nil {
			return err
		}
		row.NoteNumber = debitNoteNumber(row.FinancialYear, row.Serial)
		row.AvailableAt, row.CreatedAt, row.UpdatedAt = row.IssuedAt, row.IssuedAt, row.IssuedAt
		snapshot.NoteNumber, snapshot.FinancialYear, snapshot.IssuedAt = row.NoteNumber, row.FinancialYear, row.IssuedAt
		if row.Snapshot, err = toJSONB(snapshot); err != nil {
			return err
		}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		// Today's address, not the invoice's: it may have changed since. A
		// deleted account has none.
		var customer models.Customer
		if err := tx.Select("id", "email", "deleted_at").First(&customer, "id = ? AND cpo_id = ?", row.CustomerID, row.CPOID).Error; err != nil {
			return fmt.Errorf("load debit note customer: %w", err)
		}
		if service.sender != nil && customer.DeletedAt == nil && strings.TrimSpace(customer.Email) != "" {
			return tx.Create(&debitNoteDeliveryRow{ID: uuid.New(), DebitNoteID: row.ID, Recipient: customer.Email, Status: "PENDING", MaxAttempts: 8,
				AvailableAt: row.IssuedAt, CreatedAt: row.IssuedAt, UpdatedAt: row.IssuedAt}).Error
		}
		return nil
	})
}

// fillSessionDebitNote copies what the note needs from the charge's first
// invoice, so both papers name the same supplier, customer and tax.
func fillSessionDebitNote(tx *gorm.DB, debit models.WalletTransaction, row *debitNoteRow, snapshot *debitNoteSnapshot) error {
	var first models.ChargingSessionInvoice
	if err := tx.First(&first, "session_id = ? AND cpo_id = ?", *debit.SessionID, debit.CPOID).Error; err != nil {
		return fmt.Errorf("load first invoice: %w", err)
	}
	invoice, err := decodeSnapshot(first.Snapshot)
	if err != nil {
		return err
	}
	var session models.ChargingSession
	if err := tx.First(&session, "id = ? AND cpo_id = ?", *debit.SessionID, debit.CPOID).Error; err != nil {
		return fmt.Errorf("load charge: %w", err)
	}
	row.SessionInvoiceID, row.CustomerID = &first.ID, first.CustomerID
	snapshot.InvoiceNumber, snapshot.InvoiceIssuedAt, snapshot.InvoiceTotal = first.InvoiceNumber, first.IssuedAt, invoice.Commercial.TotalAmount
	snapshot.Supplier, snapshot.Customer, snapshot.Tax, snapshot.Currency = invoice.Supplier, invoice.Customer, invoice.Commercial.Tax, invoice.Commercial.Currency
	snapshot.SessionID, snapshot.InvoiceNote = session.ID.String(), invoice.InvoiceNote
	snapshot.Place = joinInvoiceParts(" · ", invoice.Location.HubName, invoice.Location.ChargerName)
	snapshot.Description = "More energy than first billed"
	snapshot.Basis = "The charger's final reading came after the invoice"
	if session.LateMeterStopWh != nil && session.MeterStopWh != nil {
		kwh := func(wh int64) string {
			return decimal.NewFromInt(wh - session.MeterStartWh).Div(decimal.NewFromInt(1000)).StringFixed(3)
		}
		snapshot.Basis = kwh(*session.LateMeterStopWh) + " kWh delivered, " + kwh(*session.MeterStopWh) + " kWh billed before"
	}
	if invoice.LogoSHA256 != "" {
		row.LogoSHA256, snapshot.LogoSHA256 = &invoice.LogoSHA256, invoice.LogoSHA256
	}
	return nil
}

func fillBookingDebitNote(tx *gorm.DB, debit models.WalletTransaction, row *debitNoteRow, snapshot *debitNoteSnapshot) error {
	var first bookingInvoiceRow
	if err := tx.First(&first, "booking_id = ? AND cpo_id = ?", *debit.RoamingBookingID, debit.CPOID).Error; err != nil {
		return fmt.Errorf("load first booking invoice: %w", err)
	}
	invoice, err := decodeBookingSnapshot(first.Snapshot)
	if err != nil {
		return err
	}
	row.BookingInvoiceID, row.CustomerID, row.LogoSHA256 = &first.ID, first.CustomerID, first.LogoSHA256
	snapshot.InvoiceNumber, snapshot.InvoiceIssuedAt, snapshot.InvoiceTotal = first.InvoiceNumber, first.IssuedAt, invoice.Total
	snapshot.Supplier, snapshot.Customer, snapshot.Tax, snapshot.Currency = invoice.Supplier, invoice.Customer, invoice.Tax, invoice.Currency
	snapshot.BookingID, snapshot.InvoiceNote, snapshot.LogoSHA256, snapshot.GSTPercent = invoice.BookingID, invoice.InvoiceNote, invoice.LogoSHA256, invoice.GSTPercent
	snapshot.Place = joinInvoiceParts(" · ", invoice.ZoneName, invoice.UnitCode, invoice.Place)
	snapshot.Description = "More energy than first billed"
	snapshot.Basis = "The charger's final reading came after the invoice"
	return nil
}

// splitDebitNote takes the GST-inclusive amount apart with the invoice's
// rates. The taxable value is the total less the tax, so the note adds up.
func splitDebitNote(total decimal.Decimal, row *debitNoteRow, snapshot *debitNoteSnapshot) error {
	rate := func(value *string) decimal.Decimal {
		if value == nil {
			return decimal.Zero
		}
		parsed, err := decimal.NewFromString(strings.TrimSpace(*value))
		if err != nil {
			return decimal.Zero
		}
		return parsed
	}
	cgst, sgst, igst := rate(snapshot.Tax.CGSTRate), rate(snapshot.Tax.SGSTRate), rate(snapshot.Tax.IGSTRate)
	lines := func(cgstAmount, sgstAmount, igstAmount decimal.Decimal) {
		snapshot.Taxes = []debitNoteTax{}
		for _, tax := range []struct {
			name         string
			rate, amount decimal.Decimal
		}{{"CGST", cgst, cgstAmount}, {"SGST", sgst, sgstAmount}, {"IGST", igst, igstAmount}} {
			if tax.rate.IsPositive() {
				snapshot.Taxes = append(snapshot.Taxes, debitNoteTax{Name: tax.name, Rate: tax.rate.String(), Amount: tax.amount.StringFixed(2)})
			}
		}
	}
	if row.BookingInvoiceID != nil {
		// A booking froze one GST percent and is billed as base + GST; its
		// parts are shown only when they add up, like on its invoice.
		percent, err := decimal.NewFromString(snapshot.GSTPercent)
		if err != nil || percent.IsNegative() {
			return errors.New("first invoice has no usable GST percent")
		}
		hundred := decimal.NewFromInt(100)
		base := total.Div(decimal.NewFromInt(1).Add(percent.Div(hundred))).Round(2)
		gst := total.Sub(base)
		part := func(rate decimal.Decimal) decimal.Decimal { return base.Mul(rate).Div(hundred).Round(2) }
		if part(cgst).Add(part(sgst)).Add(part(igst)).Equal(gst) {
			lines(part(cgst), part(sgst), part(igst))
		} else {
			snapshot.Taxes = []debitNoteTax{{Name: "GST", Rate: percent.String(), Amount: gst.StringFixed(2)}}
		}
		setDebitNoteAmounts(total, gst, percent, row, snapshot)
		return nil
	}
	split, ok := commercial.SplitGST(total, cgst, sgst, igst)
	if !ok {
		return errors.New("first invoice has no usable GST rates")
	}
	lines(split.CGST, split.SGST, split.IGST)
	setDebitNoteAmounts(total, split.Tax(), cgst.Add(sgst).Add(igst), row, snapshot)
	return nil
}

func setDebitNoteAmounts(total, gst, percent decimal.Decimal, row *debitNoteRow, snapshot *debitNoteSnapshot) {
	row.Total, row.GST, row.Taxable = total, gst, total.Sub(gst)
	snapshot.GST, snapshot.Taxable, snapshot.GSTPercent = row.GST.StringFixed(2), row.Taxable.StringFixed(2), percent.String()
}

func (service *Service) claimDebitNoteGeneration(ctx context.Context) (debitNoteRow, bool, error) {
	database := service.database.WithContext(ctx)
	if err := database.Exec(`UPDATE debit_notes
        SET generation_status = 'FAILED', generation_locked_at = NULL,
            last_generation_error = COALESCE(last_generation_error, 'Generation attempt limit reached after stale claim.'),
            available_at = now(), updated_at = now()
        WHERE generation_status = 'GENERATING' AND generation_attempts >= ?
          AND generation_locked_at < now() - (? * interval '1 second')`, maxGenerationAttempts, invoiceGenerationLock.Seconds()).Error; err != nil {
		return debitNoteRow{}, false, err
	}
	var row debitNoteRow
	result := database.Raw(`UPDATE debit_notes SET generation_status = 'GENERATING', generation_locked_at = now(),
            generation_attempts = generation_attempts + 1, updated_at = now()
        WHERE id = (SELECT id FROM debit_notes WHERE `+generationDue+`
            ORDER BY available_at, created_at FOR UPDATE SKIP LOCKED LIMIT 1) RETURNING *`, maxGenerationAttempts, invoiceGenerationLock.Seconds()).Scan(&row)
	return row, result.Error == nil && result.RowsAffected == 1, result.Error
}

func decodeDebitNoteSnapshot(value models.JSONB) (debitNoteSnapshot, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return debitNoteSnapshot{}, err
	}
	var snapshot debitNoteSnapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return debitNoteSnapshot{}, err
	}
	if snapshot.SchemaVersion != debitNoteSnapshotVersion || snapshot.NoteNumber == "" || snapshot.InvoiceNumber == "" {
		return debitNoteSnapshot{}, errors.New("unsupported debit note snapshot")
	}
	return snapshot, nil
}

func (service *Service) generateDebitNote(ctx context.Context, row debitNoteRow) (bool, error) {
	database := service.database.WithContext(ctx)
	update := func(values map[string]any) error {
		values["generation_locked_at"], values["updated_at"] = nil, service.now()
		return database.Model(&debitNoteRow{}).Where("id = ? AND generation_status = 'GENERATING'", row.ID).Updates(values).Error
	}
	fail := func(cause error) (bool, error) {
		status, available := generationFailureStatus(row.GenerationAttempts), service.now()
		if status != "FAILED" {
			available = available.Add(retryDelay(row.GenerationAttempts))
		}
		return false, update(map[string]any{"generation_status": status, "available_at": available, "last_generation_error": boundedError(cause)})
	}
	snapshot, err := decodeDebitNoteSnapshot(row.Snapshot)
	if err != nil {
		return fail(err)
	}
	var logo image.Image
	if row.LogoSHA256 != nil {
		var asset models.InvoiceAsset
		if err := database.First(&asset, "sha256 = ?", *row.LogoSHA256).Error; err != nil {
			return fail(err)
		}
		logo, _, _ = image.Decode(bytes.NewReader(asset.Content))
	}
	pdf, err := renderDebitNotePDF(snapshot, logo, service.displayZone)
	if err != nil {
		return fail(err)
	}
	path, size, hash, err := service.publishObject(filepath.Join(row.CPOID.String(), row.FinancialYear, "debit-note-"+row.ID.String()+".pdf"), pdf)
	if err != nil {
		return fail(err)
	}
	if err := update(map[string]any{"generation_status": "READY", "last_generation_error": nil, "storage_path": path, "mime_type": "application/pdf",
		"file_size": size, "sha256": hash, "ready_at": service.now()}); err != nil {
		return false, fmt.Errorf("mark debit note ready: %w", err)
	}
	return true, requeueFailedDelivery(service.database.WithContext(ctx), "debit_note_deliveries", "debit_note_id", row.ID, service.now())
}

func debitNoteRows(snapshot debitNoteSnapshot) []invoiceChargeRow {
	rows := []invoiceChargeRow{{Description: snapshot.Description, Basis: snapshot.Basis, Amount: formatMoney(snapshot.Currency, snapshot.Taxable)}}
	for _, tax := range snapshot.Taxes {
		rows = append(rows, invoiceChargeRow{Description: tax.Name, Basis: tax.Rate + "% rate", Amount: formatMoney(snapshot.Currency, tax.Amount)})
	}
	return append(rows, invoiceChargeRow{Description: "Additional total", Basis: "Paid from wallet", Amount: formatMoney(snapshot.Currency, snapshot.Total), Total: true})
}

// renderDebitNotePDF draws one A4 page in the same style as the invoices.
func renderDebitNotePDF(snapshot debitNoteSnapshot, logo image.Image, zone *time.Location) ([]byte, error) {
	fonts, err := newInvoiceFonts()
	if err != nil {
		return nil, err
	}
	defer fonts.latin.Destroy()
	defer fonts.bengali.Destroy()
	defer fonts.devanagari.Destroy()
	document := canvas.New(210, 297)
	page := invoicePageLayout{context: canvas.NewContext(document), fonts: fonts}
	y := page.documentHeader(documentHeading{Title: "DEBIT NOTE", Subtitle: "For invoice " + snapshot.InvoiceNumber, Number: snapshot.NoteNumber, IssuedAt: snapshot.IssuedAt, Supplier: snapshot.Supplier}, logo, zone)
	y = page.debitNoteParties(snapshot, zone, y-7)
	y = page.chargeTable("Additional charge", debitNoteRows(snapshot), y-8)
	y -= 7
	y -= page.text("Why this note: after invoice "+snapshot.InvoiceNumber+" was made, the charger sent its final meter reading and it was higher. This note is only for the difference. The invoice itself does not change.", 15, y, 180, 8, false, invoiceMuted)
	if note := strings.TrimSpace(snapshot.InvoiceNote); note != "" {
		y = page.note(note, y-7)
	}
	height := maxFloat(297, -y+38)
	if height > 5080 {
		return nil, fmt.Errorf("debit note content exceeds supported single-page dimensions")
	}
	document.Transform(canvas.Identity.Translate(0, height-15))
	footer := invoicePageLayout{context: canvas.NewContext(document), fonts: fonts}
	footer.rule(15, 17, 180)
	footer.text("Debit Note", 15, 12, 90, 7.5, false, invoiceMuted)
	footer.textRight(snapshot.NoteNumber+"  ·  1 / 1", 195, 12, 85, 7.5, false, invoiceMuted)
	var output bytes.Buffer
	renderer := canvaspdf.New(&output, 210, height, &canvaspdf.Options{Compress: true, SubsetFonts: true, ImageEncoding: canvas.Lossless})
	renderer.SetInfo("Debit Note "+snapshot.NoteNumber, "Debit note", "charging,debit note", snapshot.Supplier.Name, debitNoteRendererVersion)
	document.RenderTo(renderer)
	if err := renderer.Close(); err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}

func (p invoicePageLayout) debitNoteParties(snapshot debitNoteSnapshot, zone *time.Location, top float64) float64 {
	left := top - p.text("BILLED TO", 15, top, 85, 7.5, true, invoiceTeal) - 2
	left -= p.text(snapshot.Customer.FullName, 15, left, 85, 10, true, invoiceInk) + 1
	left -= p.text(joinInvoiceParts("\n", snapshot.Customer.Email, optionalLine("Phone", snapshot.Customer.Phone)), 15, left, 85, 8, false, invoiceMuted)
	right := top - p.text("FIRST INVOICE", 110, top, 85, 7.5, true, invoiceTeal) - 2
	right -= p.text(snapshot.InvoiceNumber, 110, right, 85, 10, true, invoiceInk) + 1
	subject := "Charge " + shortID(snapshot.SessionID)
	if snapshot.BookingID != "" {
		subject = "Van booking " + shortID(snapshot.BookingID)
	}
	right -= p.text(joinInvoiceParts("\n", "Issued "+formatInvoiceTime(snapshot.InvoiceIssuedAt, zone), "Total "+formatMoney(snapshot.Currency, snapshot.InvoiceTotal), subject, snapshot.Place,
		"Additional amount taken "+formatInvoiceTime(snapshot.TakenAt, zone)), 110, right, 85, 8, false, invoiceMuted)
	return -maxFloat(-left, -right)
}

// DeliverPendingDebitNotes emails debit notes (same rules as invoices: a
// stale SENDING claim becomes AMBIGUOUS, never re-sent).
func (service *Service) DeliverPendingDebitNotes(ctx context.Context, limit int) error {
	for index := 0; index < limit; index++ {
		var delivery debitNoteDeliveryRow
		result := service.database.WithContext(ctx).Raw(`UPDATE debit_note_deliveries
            SET status = CASE WHEN status = 'SENDING' THEN 'AMBIGUOUS' ELSE 'SENDING' END, locked_at = now(),
                attempts = CASE WHEN status = 'SENDING' THEN attempts ELSE attempts + 1 END, updated_at = now(),
                last_error = CASE WHEN status = 'SENDING' THEN 'SMTP outcome became ambiguous after a stale delivery claim.' ELSE last_error END
            WHERE id = (SELECT id FROM debit_note_deliveries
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
		sent, err := service.deliverDebitNote(ctx, delivery)
		if err != nil {
			return err
		}
		if sent {
			service.completed(ctx)
		}
	}
	return nil
}

func (service *Service) deliverDebitNote(ctx context.Context, delivery debitNoteDeliveryRow) (bool, error) {
	database := service.database.WithContext(ctx)
	update := func(values map[string]any) error {
		values["locked_at"], values["updated_at"] = nil, service.now()
		return database.Model(&debitNoteDeliveryRow{}).Where("id = ? AND status = 'SENDING'", delivery.ID).Updates(values).Error
	}
	retry := func(cause error) (bool, error) {
		status, available := "PENDING", service.now().Add(retryDelay(delivery.Attempts))
		if delivery.Attempts >= delivery.MaxAttempts {
			status, available = "FAILED", service.now()
		}
		return false, update(map[string]any{"status": status, "available_at": available, "last_error": boundedError(cause)})
	}
	if service.sender == nil {
		return retry(errors.New("invoice SMTP sender unavailable"))
	}
	var row debitNoteRow
	if err := database.First(&row, "id = ?", delivery.DebitNoteID).Error; err != nil {
		return retry(err)
	}
	content, name, _, err := service.openDebitNoteFile(row)
	if err != nil {
		return retry(err)
	}
	data, err := io.ReadAll(content)
	content.Close()
	if err != nil {
		return retry(err)
	}
	snapshot, err := decodeDebitNoteSnapshot(row.Snapshot)
	if err != nil {
		return retry(err)
	}
	issuer := invoiceIssuerDisplayName(snapshot.Supplier)
	prepared, err := service.sender.PrepareInvoice(delivery.Recipient, strings.TrimSpace(issuer+" debit note "+snapshot.NoteNumber), debitNoteEmailText(snapshot), data, name, issuer)
	if err != nil {
		return retry(err)
	}
	sendCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := prepared(sendCtx); err != nil {
		return false, update(map[string]any{"status": "AMBIGUOUS", "last_error": boundedError(err)})
	}
	return true, update(map[string]any{"status": "SENT", "sent_at": service.now(), "last_error": nil})
}

func debitNoteEmailText(snapshot debitNoteSnapshot) string {
	greeting := "Hello,"
	if name := strings.TrimSpace(snapshot.Customer.FullName); name != "" {
		greeting = "Hello " + name + ","
	}
	subject := "your charge"
	if snapshot.BookingID != "" {
		subject = "your van booking"
	}
	return strings.Join([]string{greeting, "",
		"After invoice " + snapshot.InvoiceNumber + " for " + subject + " was made, the charger sent its final meter reading. It was higher than what you were billed for, so the difference was taken from your wallet.",
		"Additional amount: " + formatMoney(snapshot.Currency, snapshot.Total) + " (" + formatMoney(snapshot.Currency, snapshot.Taxable) + " + " + snapshot.GSTPercent + "% GST)",
		"", "Debit note " + snapshot.NoteNumber + " for this amount is attached. If it looks wrong, raise a dispute in the app."}, "\n")
}

func (service *Service) openDebitNoteFile(row debitNoteRow) (io.ReadSeekCloser, string, time.Time, error) {
	return service.openStored(storedDocument{status: row.GenerationStatus, path: row.StoragePath, size: row.FileSize, sha256: row.SHA256, number: row.NoteNumber}, func(reason string) {
		now := service.now()
		_ = service.database.Model(&debitNoteRow{}).Where("id = ? AND generation_status = 'READY'", row.ID).
			Updates(map[string]any{"generation_status": "CORRUPT", "available_at": now, "last_generation_error": reason, "updated_at": now}).Error
	})
}

// States of a debit note's PDF as the apps show them.
const (
	DebitNoteReady       = "READY"
	DebitNotePreparing   = "PREPARING"
	DebitNoteUnavailable = "UNAVAILABLE"
)

// DebitNoteSummary is one note as the apps show it. Status: READY (download
// it), PREPARING or UNAVAILABLE.
type DebitNoteSummary struct {
	ID            uuid.UUID `json:"id"`
	Status        string    `json:"status"`
	Number        string    `json:"number"`
	InvoiceNumber string    `json:"invoice_number"`
	IssuedAt      time.Time `json:"issued_at"`
	Taxable       string    `json:"taxable"`
	GST           string    `json:"gst"`
	Total         string    `json:"total"`
}

// ListDebitNotes lists the notes of the given charges or bookings, by charge
// or booking id, oldest first.
func ListDebitNotes(database *gorm.DB, cpoID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID][]DebitNoteSummary, error) {
	result := map[uuid.UUID][]DebitNoteSummary{}
	if len(ids) == 0 {
		return result, nil
	}
	var rows []struct {
		Note          debitNoteRow `gorm:"embedded"`
		OwnerID       uuid.UUID    `gorm:"column:owner_id"`
		InvoiceNumber string       `gorm:"column:invoice_number"`
	}
	if err := database.Raw(`SELECT n.*, i.session_id AS owner_id, i.invoice_number FROM charging_session_invoices i JOIN debit_notes n ON n.session_invoice_id = i.id
        WHERE i.cpo_id = @cpo AND i.session_id IN @ids
        UNION ALL SELECT n.*, i.booking_id, i.invoice_number FROM cow_roaming_booking_invoices i JOIN debit_notes n ON n.booking_invoice_id = i.id
        WHERE i.cpo_id = @cpo AND i.booking_id IN @ids ORDER BY issued_at, serial`, map[string]any{"cpo": cpoID, "ids": ids}).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("list debit notes: %w", err)
	}
	for _, row := range rows {
		note, status := row.Note, DebitNotePreparing
		switch note.GenerationStatus {
		case "READY":
			status = DebitNoteReady
		case "FAILED", "CORRUPT":
			status = DebitNoteUnavailable
		}
		result[row.OwnerID] = append(result[row.OwnerID], DebitNoteSummary{ID: note.ID, Status: status, Number: note.NoteNumber, InvoiceNumber: row.InvoiceNumber, IssuedAt: note.IssuedAt.UTC(),
			Taxable: note.Taxable.StringFixed(2), GST: note.GST.StringFixed(2), Total: note.Total.StringFixed(2)})
	}
	return result, nil
}

// OpenDebitNote opens the PDF of one note of a charge or booking. customerID
// limits it to that customer's own notes; nil is for the CPO's staff.
func (service *Service) OpenDebitNote(ctx context.Context, cpoID uuid.UUID, customerID *uuid.UUID, ownerID, noteID uuid.UUID) (io.ReadSeekCloser, string, time.Time, error) {
	query := service.database.WithContext(ctx).Table("debit_notes n").Select("n.*").
		Joins("LEFT JOIN charging_session_invoices s ON s.id = n.session_invoice_id").Joins("LEFT JOIN cow_roaming_booking_invoices b ON b.id = n.booking_invoice_id").
		Where("n.cpo_id = ? AND n.id = ? AND COALESCE(s.session_id, b.booking_id) = ?", cpoID, noteID, ownerID)
	if customerID != nil {
		query = query.Where("n.customer_id = ?", *customerID)
	}
	var rows []debitNoteRow
	if err := query.Limit(1).Scan(&rows).Error; err != nil {
		return nil, "", time.Time{}, fmt.Errorf("load debit note: %w", err)
	}
	if len(rows) != 1 {
		return nil, "", time.Time{}, os.ErrNotExist
	}
	return service.openDebitNoteFile(rows[0])
}
