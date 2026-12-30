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
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/workerobs"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/tdewolff/canvas"
	canvaspdf "github.com/tdewolff/canvas/renderers/pdf"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// GST notes: the paper for a bill that changed after its invoice was made. A
// debit note is for money taken: the charger sent its final reading late (ADR
// 0018 rules 17 and 22), or the office corrected a billing mistake. A credit
// note is for money the office gave back. One note per wallet row, of a charge
// or of a van booking. It names the first invoice, which never changes. Each
// kind is numbered in its own series and has its own tables of one shape.

const (
	noteSnapshotVersion       = 1
	debitNoteRendererVersion  = "canvas-noto-debit-note-v1"
	creditNoteRendererVersion = "canvas-noto-credit-note-v1"
)

type noteKind struct {
	name, title                              string
	table, deliveries, noteColumn, sequences string
	prefix, renderer                         string
	// rows answers the wallet rows that need such a note, with the bill each is
	// about: id, created_at, cpo_id, session_id, roaming_booking_id.
	rows string
}

var debitNotes = noteKind{name: "debit note", title: "Debit Note", table: "debit_notes", deliveries: "debit_note_deliveries", noteColumn: "debit_note_id",
	sequences: "debit_note_number_sequences", prefix: "DN", renderer: debitNoteRendererVersion, rows: DebitNoteRowsSQL}

var creditNotes = noteKind{name: "credit note", title: "Credit Note", table: "credit_notes", deliveries: "credit_note_deliveries", noteColumn: "credit_note_id",
	sequences: "credit_note_number_sequences", prefix: "CN", renderer: creditNoteRendererVersion, rows: CreditNoteRowsSQL}

// DebitNoteRowsSQL and CreditNoteRowsSQL are the wallet rows that get a GST
// note: id, created_at, cpo_id, session_id, roaming_booking_id, amount.
const (
	DebitNoteRowsSQL = `SELECT l.id, l.created_at, l.cpo_id, l.session_id, l.roaming_booking_id, l.amount FROM wallet_transactions l
        WHERE (l.idempotency_key LIKE 'charging-late-completion-%' OR l.idempotency_key LIKE 'roaming-booking-late-%')
            AND l.transaction_type = 'DEBIT' AND l.status = 'COMPLETED'
        UNION ALL SELECT a.wallet_transaction_id, a.created_at, a.cpo_id, a.charging_session_id, a.roaming_booking_id, a.amount
        FROM wallet_adjustments a WHERE a.gst_paper = 'DEBIT_NOTE'`
	CreditNoteRowsSQL = `SELECT a.wallet_transaction_id AS id, a.created_at, a.cpo_id, a.charging_session_id AS session_id, a.roaming_booking_id, a.amount
        FROM wallet_adjustments a WHERE a.gst_paper = 'CREDIT_NOTE'`
)

type noteRow struct {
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

type noteDeliveryRow struct {
	ID          uuid.UUID  `gorm:"column:id;primaryKey"`
	NoteID      uuid.UUID  `gorm:"column:note_id"`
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

// noteSnapshot is the immutable content of a note. Reason is empty for a late
// reading, else the office's reason category.
type noteSnapshot struct {
	SchemaVersion   int                `json:"schema_version"`
	DebitNoteID     string             `json:"debit_note_id,omitempty"`
	CreditNoteID    string             `json:"credit_note_id,omitempty"`
	Reason          string             `json:"reason,omitempty"`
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
	Taxes           []noteTax          `json:"taxes"`
	InvoiceNote     string             `json:"invoice_note,omitempty"`
	LogoSHA256      string             `json:"logo_sha256,omitempty"`
}

type noteTax struct {
	Name   string `json:"name"`
	Rate   string `json:"rate"`
	Amount string `json:"amount"`
}

// ReconcileDebitNotes issues a debit note for every late or corrected debit
// without one, then renders a bounded number of pending notes.
func (service *Service) ReconcileDebitNotes(ctx context.Context, limit int) error {
	return service.reconcileNotes(ctx, debitNotes, &service.debitNoteCursor, limit)
}

// ReconcileCreditNotes does the same for money the office gave back.
func (service *Service) ReconcileCreditNotes(ctx context.Context, limit int) error {
	return service.reconcileNotes(ctx, creditNotes, &service.creditNoteCursor, limit)
}

// A wallet row whose first invoice is not made yet waits for it: a note must
// name its invoice.
func (service *Service) reconcileNotes(ctx context.Context, kind noteKind, cursor *discoveryCursor, limit int) error {
	if limit < 1 {
		limit = 20
	}
	var due []discoveredRow
	if err := service.database.WithContext(ctx).Raw(`SELECT w.id, w.created_at AS at FROM (`+kind.rows+`) w
        WHERE NOT EXISTS (SELECT 1 FROM `+kind.table+` n WHERE n.wallet_transaction_id = w.id)
          AND (EXISTS (SELECT 1 FROM charging_session_invoices i WHERE i.session_id = w.session_id)
            OR EXISTS (SELECT 1 FROM cow_roaming_booking_invoices i WHERE i.cpo_id = w.cpo_id AND i.booking_id = w.roaming_booking_id))
          AND (w.created_at, w.id) > (?, ?)
        ORDER BY w.created_at, w.id LIMIT ?`, cursor.at, cursor.id, limit).Scan(&due).Error; err != nil {
		return fmt.Errorf("discover wallet rows without a %s: %w", kind.name, err)
	}
	var failures []error
	for _, id := range cursor.next(due, limit) {
		if err := service.ensureNote(ctx, kind, id); err != nil {
			failures = append(failures, workerobs.Item(fmt.Errorf("issue %s for wallet transaction %s: %w", kind.name, id, err)))
		}
	}
	for count := 0; count < limit; count++ {
		row, claimed, err := service.claimNoteGeneration(ctx, kind)
		if err != nil {
			return errors.Join(append(failures, err)...)
		}
		if !claimed {
			break
		}
		generated, err := service.generateNote(ctx, kind, row)
		if err != nil {
			return errors.Join(append(failures, err)...)
		}
		if generated {
			service.completed(ctx)
		}
	}
	return errors.Join(failures...)
}

// ensureNote allocates the number and freezes the note of one wallet row
// (idempotent: an existing note is kept).
func (service *Service) ensureNote(ctx context.Context, kind noteKind, transactionID uuid.UUID) error {
	return service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var money models.WalletTransaction
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&money, "id = ?", transactionID).Error; err != nil {
			return fmt.Errorf("load wallet row: %w", err)
		}
		var existing int64
		if err := tx.Table(kind.table).Where("wallet_transaction_id = ?", money.ID).Count(&existing).Error; err != nil {
			return err
		}
		if existing > 0 {
			return nil
		}
		row := noteRow{ID: uuid.New(), CPOID: money.CPOID, WalletTransactionID: money.ID, SnapshotVersion: noteSnapshotVersion, RendererVersion: kind.renderer, GenerationStatus: "PENDING"}
		snapshot := noteSnapshot{SchemaVersion: noteSnapshotVersion, TakenAt: money.CreatedAt, Total: money.Amount.StringFixed(2)}
		if kind.table == creditNotes.table {
			snapshot.CreditNoteID = row.ID.String()
		} else {
			snapshot.DebitNoteID = row.ID.String()
		}
		sessionID, bookingID := money.SessionID, money.RoamingBookingID
		if money.WalletAdjustmentID != nil {
			var office models.WalletAdjustment
			if err := tx.First(&office, "id = ? AND cpo_id = ?", *money.WalletAdjustmentID, money.CPOID).Error; err != nil {
				return fmt.Errorf("load office wallet action: %w", err)
			}
			sessionID, bookingID, snapshot.Reason = office.ChargingSessionID, office.RoamingBookingID, office.ReasonCategory
		}
		var err error
		switch {
		case bookingID != nil:
			err = fillBookingNote(tx, *bookingID, &row, &snapshot)
		case sessionID != nil:
			err = fillSessionNote(tx, *sessionID, &row, &snapshot)
		default:
			err = errors.New("wallet row belongs to no charge or booking")
		}
		if err != nil {
			return err
		}
		if err := splitNote(money.Amount, &row, &snapshot); err != nil {
			return err
		}
		if kind.table == creditNotes.table {
			if err := settleCreditNote(tx, &row, &snapshot); err != nil {
				return err
			}
		}
		// The number comes last, so a note that cannot be made uses none.
		row.IssuedAt = service.now()
		row.FinancialYear = indianFinancialYear(row.IssuedAt, service.displayZone)
		if row.Serial, err = allocateSerialIn(tx, kind.sequences, row.CPOID, row.FinancialYear, row.IssuedAt); err != nil {
			return err
		}
		row.NoteNumber = fmt.Sprintf("%s/%s/%06d", kind.prefix, row.FinancialYear, row.Serial)
		row.AvailableAt, row.CreatedAt, row.UpdatedAt = row.IssuedAt, row.IssuedAt, row.IssuedAt
		snapshot.NoteNumber, snapshot.FinancialYear, snapshot.IssuedAt = row.NoteNumber, row.FinancialYear, row.IssuedAt
		if row.Snapshot, err = toJSONB(snapshot); err != nil {
			return err
		}
		if err := tx.Table(kind.table).Create(&row).Error; err != nil {
			return err
		}
		// Today's address, not the invoice's: it may have changed since. A
		// deleted account has none.
		var customer models.Customer
		if err := tx.Select("id", "email", "deleted_at").First(&customer, "id = ? AND cpo_id = ?", row.CustomerID, row.CPOID).Error; err != nil {
			return fmt.Errorf("load %s customer: %w", kind.name, err)
		}
		if service.sender != nil && customer.DeletedAt == nil && strings.TrimSpace(customer.Email) != "" {
			return tx.Table(kind.deliveries).Create(map[string]any{"id": uuid.New(), kind.noteColumn: row.ID, "recipient": customer.Email, "status": "PENDING", "attempts": 0,
				"max_attempts": 8, "available_at": row.IssuedAt, "created_at": row.IssuedAt, "updated_at": row.IssuedAt}).Error
		}
		return nil
	})
}

// fillSessionNote copies what the note needs from the charge's first
// invoice, so both papers name the same supplier, customer and tax.
func fillSessionNote(tx *gorm.DB, sessionID uuid.UUID, row *noteRow, snapshot *noteSnapshot) error {
	var first models.ChargingSessionInvoice
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&first, "session_id = ? AND cpo_id = ?", sessionID, row.CPOID).Error; err != nil {
		return fmt.Errorf("load first invoice: %w", err)
	}
	invoice, err := decodeSnapshot(first.Snapshot)
	if err != nil {
		return err
	}
	var session models.ChargingSession
	if err := tx.First(&session, "id = ? AND cpo_id = ?", sessionID, row.CPOID).Error; err != nil {
		return fmt.Errorf("load charge: %w", err)
	}
	row.SessionInvoiceID, row.CustomerID = &first.ID, first.CustomerID
	snapshot.InvoiceNumber, snapshot.InvoiceIssuedAt, snapshot.InvoiceTotal = first.InvoiceNumber, first.IssuedAt, invoice.Commercial.TotalAmount
	snapshot.Supplier, snapshot.Customer, snapshot.Tax, snapshot.Currency = invoice.Supplier, invoice.Customer, invoice.Commercial.Tax, invoice.Commercial.Currency
	snapshot.SessionID, snapshot.InvoiceNote = session.ID.String(), invoice.InvoiceNote
	snapshot.Place = joinInvoiceParts(" · ", invoice.Location.HubName, invoice.Location.ChargerName)
	describeNote(snapshot)
	if snapshot.Reason == "" && session.LateMeterStopWh != nil && session.MeterStopWh != nil {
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

func fillBookingNote(tx *gorm.DB, bookingID uuid.UUID, row *noteRow, snapshot *noteSnapshot) error {
	var first bookingInvoiceRow
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&first, "booking_id = ? AND cpo_id = ?", bookingID, row.CPOID).Error; err != nil {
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
	describeNote(snapshot)
	return nil
}

// describeNote words the note's line for why the bill changed.
func describeNote(snapshot *noteSnapshot) {
	switch {
	case snapshot.Reason == "":
		snapshot.Description, snapshot.Basis = "More energy than first billed", "The charger's final reading came after the invoice"
	case snapshot.Reason == constants.WalletReasonBillingMistake:
		snapshot.Description, snapshot.Basis = "Correction of a billing mistake", "Checked by the operator"
	case snapshot.CreditNoteID != "":
		snapshot.Description, snapshot.Basis = "Refund", "Given back by the operator"
	default:
		snapshot.Description, snapshot.Basis = "Refund taken back", "Corrected by the operator"
	}
}

// splitNote takes the GST-inclusive amount apart with the invoice's rates. The
// taxable value is the total less the tax, so the note adds up.
func splitNote(total decimal.Decimal, row *noteRow, snapshot *noteSnapshot) error {
	if row.BookingInvoiceID != nil {
		// A booking froze one GST percent and is billed as base + GST.
		percent, err := decimal.NewFromString(snapshot.GSTPercent)
		if err != nil || percent.IsNegative() {
			return errors.New("first invoice has no usable GST percent")
		}
		base := total.Div(decimal.NewFromInt(1).Add(percent.Div(decimal.NewFromInt(100)))).Round(2)
		gst := total.Sub(base)
		snapshot.Taxes = bookingTaxLines(base, gst, percent.String(), snapshot.Tax)
		setNoteAmounts(total, gst, percent, row, snapshot)
		return nil
	}
	cgst, sgst, igst := parseRate(snapshot.Tax.CGSTRate), parseRate(snapshot.Tax.SGSTRate), parseRate(snapshot.Tax.IGSTRate)
	split, ok := commercial.SplitGST(total, cgst, sgst, igst)
	if !ok {
		return errors.New("first invoice has no usable GST rates")
	}
	snapshot.Taxes = taxLines(snapshot.Tax, split.CGST, split.SGST, split.IGST)
	setNoteAmounts(total, split.Tax(), cgst.Add(sgst).Add(igst), row, snapshot)
	return nil
}

// taxLines lists the GST parts whose rate is not zero.
func taxLines(rates invoiceTaxSnapshot, cgst, sgst, igst decimal.Decimal) []noteTax {
	lines := []noteTax{}
	for _, tax := range []struct {
		name   string
		rate   *string
		amount decimal.Decimal
	}{{"CGST", rates.CGSTRate, cgst}, {"SGST", rates.SGSTRate, sgst}, {"IGST", rates.IGSTRate, igst}} {
		if rate := parseRate(tax.rate); rate.IsPositive() {
			lines = append(lines, noteTax{Name: tax.name, Rate: rate.String(), Amount: tax.amount.StringFixed(2)})
		}
	}
	return lines
}

// bookingTaxLines shows the GST parts of a booking's amount only when they add
// up to its GST, like its invoice, else one line.
func bookingTaxLines(base, gst decimal.Decimal, percent string, rates invoiceTaxSnapshot) []noteTax {
	part := func(rate *string) decimal.Decimal {
		return base.Mul(parseRate(rate)).Div(decimal.NewFromInt(100)).Round(2)
	}
	cgst, sgst, igst := part(rates.CGSTRate), part(rates.SGSTRate), part(rates.IGSTRate)
	if cgst.Add(sgst).Add(igst).Equal(gst) {
		return taxLines(rates, cgst, sgst, igst)
	}
	return []noteTax{{Name: "GST", Rate: percent, Amount: gst.StringFixed(2)}}
}

// parseRate reads a frozen GST rate; an empty or broken one is 0.
func parseRate(value *string) decimal.Decimal {
	if value == nil {
		return decimal.Zero
	}
	parsed, err := decimal.NewFromString(strings.TrimSpace(*value))
	if err != nil {
		return decimal.Zero
	}
	return parsed
}

func setNoteAmounts(total, gst, percent decimal.Decimal, row *noteRow, snapshot *noteSnapshot) {
	row.Total, row.GST, row.Taxable = total, gst, total.Sub(gst)
	snapshot.GST, snapshot.Taxable, snapshot.GSTPercent = row.GST.StringFixed(2), row.Taxable.StringFixed(2), percent.String()
}

func (service *Service) claimNoteGeneration(ctx context.Context, kind noteKind) (noteRow, bool, error) {
	database := service.database.WithContext(ctx)
	if err := database.Exec(`UPDATE `+kind.table+`
        SET generation_status = 'FAILED', generation_locked_at = NULL,
            last_generation_error = COALESCE(last_generation_error, 'Generation attempt limit reached after stale claim.'),
            available_at = now(), updated_at = now()
        WHERE generation_status = 'GENERATING' AND generation_attempts >= ?
          AND generation_locked_at < now() - (? * interval '1 second')`, maxGenerationAttempts, invoiceGenerationLock.Seconds()).Error; err != nil {
		return noteRow{}, false, err
	}
	var row noteRow
	result := database.Raw(`UPDATE `+kind.table+` SET generation_status = 'GENERATING', generation_locked_at = now(),
            generation_attempts = generation_attempts + 1, updated_at = now()
        WHERE id = (SELECT id FROM `+kind.table+` WHERE `+generationDue+`
            ORDER BY available_at, created_at FOR UPDATE SKIP LOCKED LIMIT 1) RETURNING *`, maxGenerationAttempts, invoiceGenerationLock.Seconds()).Scan(&row)
	return row, result.Error == nil && result.RowsAffected == 1, result.Error
}

func decodeNoteSnapshot(value models.JSONB) (noteSnapshot, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return noteSnapshot{}, err
	}
	var snapshot noteSnapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return noteSnapshot{}, err
	}
	if snapshot.SchemaVersion != noteSnapshotVersion || snapshot.NoteNumber == "" || snapshot.InvoiceNumber == "" {
		return noteSnapshot{}, errors.New("unsupported GST note snapshot")
	}
	return snapshot, nil
}

func (service *Service) generateNote(ctx context.Context, kind noteKind, row noteRow) (bool, error) {
	database := service.database.WithContext(ctx)
	update := func(values map[string]any) error {
		values["generation_locked_at"], values["updated_at"] = nil, service.now()
		return database.Table(kind.table).Where("id = ? AND generation_status = 'GENERATING'", row.ID).Updates(values).Error
	}
	fail := func(cause error) (bool, error) {
		status, available := generationFailureStatus(row.GenerationAttempts), service.now()
		if status != "FAILED" {
			available = available.Add(retryDelay(row.GenerationAttempts))
		}
		return false, update(map[string]any{"generation_status": status, "available_at": available, "last_generation_error": boundedError(cause)})
	}
	snapshot, err := decodeNoteSnapshot(row.Snapshot)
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
	pdf, err := renderNotePDF(kind, snapshot, logo, service.displayZone)
	if err != nil {
		return fail(err)
	}
	path, size, hash, err := service.publishObject(filepath.Join(row.CPOID.String(), row.FinancialYear, strings.ReplaceAll(kind.name, " ", "-")+"-"+row.ID.String()+".pdf"), pdf)
	if err != nil {
		return fail(err)
	}
	if err := update(map[string]any{"generation_status": "READY", "last_generation_error": nil, "storage_path": path, "mime_type": "application/pdf",
		"file_size": size, "sha256": hash, "ready_at": service.now()}); err != nil {
		return false, fmt.Errorf("mark %s ready: %w", kind.name, err)
	}
	return true, requeueFailedDelivery(service.database.WithContext(ctx), kind.deliveries, kind.noteColumn, row.ID, service.now())
}

func noteRows(kind noteKind, snapshot noteSnapshot) []invoiceChargeRow {
	rows := []invoiceChargeRow{{Description: snapshot.Description, Basis: snapshot.Basis, Amount: formatMoney(snapshot.Currency, snapshot.Taxable)}}
	for _, tax := range snapshot.Taxes {
		rows = append(rows, invoiceChargeRow{Description: tax.Name, Basis: tax.Rate + "% rate", Amount: formatMoney(snapshot.Currency, tax.Amount)})
	}
	total, basis := "Additional total", "Paid from wallet"
	if kind.table == creditNotes.table {
		total, basis = "Total given back", "Added to wallet"
	}
	return append(rows, invoiceChargeRow{Description: total, Basis: basis, Amount: formatMoney(snapshot.Currency, snapshot.Total), Total: true})
}

// noteReason says in one paragraph why the note exists.
func noteReason(snapshot noteSnapshot) string {
	const unchanged = " The invoice itself does not change."
	switch {
	case snapshot.Reason == "":
		return "after invoice " + snapshot.InvoiceNumber + " was made, the charger sent its final meter reading and it was higher. This note is only for the difference." + unchanged
	case snapshot.CreditNoteID == "":
		return "after invoice " + snapshot.InvoiceNumber + " was made, the operator corrected the bill and took this amount from the wallet." + unchanged
	case snapshot.Reason == constants.WalletReasonBillingMistake:
		return "invoice " + snapshot.InvoiceNumber + " was too high. The operator corrected it and added this amount to the wallet." + unchanged
	}
	return "the operator gave back this amount of invoice " + snapshot.InvoiceNumber + " and added it to the wallet." + unchanged
}

// renderNotePDF draws one A4 page in the same style as the invoices.
func renderNotePDF(kind noteKind, snapshot noteSnapshot, logo image.Image, zone *time.Location) ([]byte, error) {
	fonts, err := newInvoiceFonts()
	if err != nil {
		return nil, err
	}
	defer fonts.latin.Destroy()
	defer fonts.bengali.Destroy()
	defer fonts.devanagari.Destroy()
	document := canvas.New(210, 297)
	page := invoicePageLayout{context: canvas.NewContext(document), fonts: fonts}
	heading, status := "Additional charge", ""
	if kind.table == creditNotes.table {
		heading, status = "Amount given back", "Added to wallet"
	}
	y := page.documentHeader(documentHeading{Title: strings.ToUpper(kind.title), Subtitle: "For invoice " + snapshot.InvoiceNumber, Status: status, Number: snapshot.NoteNumber, IssuedAt: snapshot.IssuedAt, Supplier: snapshot.Supplier}, logo, zone)
	y = page.noteParties(kind, snapshot, zone, y-7)
	y = page.chargeTable(heading, noteRows(kind, snapshot), y-8)
	y -= 7
	y -= page.text("Why this note: "+noteReason(snapshot), 15, y, 180, 8, false, invoiceMuted)
	if note := strings.TrimSpace(snapshot.InvoiceNote); note != "" {
		y = page.note(note, y-7)
	}
	height := maxFloat(297, -y+38)
	if height > 5080 {
		return nil, fmt.Errorf("%s content exceeds supported single-page dimensions", kind.name)
	}
	document.Transform(canvas.Identity.Translate(0, height-15))
	footer := invoicePageLayout{context: canvas.NewContext(document), fonts: fonts}
	footer.rule(15, 17, 180)
	footer.text(kind.title, 15, 12, 90, 7.5, false, invoiceMuted)
	footer.textRight(snapshot.NoteNumber+"  ·  1 / 1", 195, 12, 85, 7.5, false, invoiceMuted)
	var output bytes.Buffer
	renderer := canvaspdf.New(&output, 210, height, &canvaspdf.Options{Compress: true, SubsetFonts: true, ImageEncoding: canvas.Lossless})
	renderer.SetInfo(kind.title+" "+snapshot.NoteNumber, strings.ToUpper(kind.name[:1])+kind.name[1:], "charging,"+kind.name, snapshot.Supplier.Name, kind.renderer)
	document.RenderTo(renderer)
	if err := renderer.Close(); err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}

func (p invoicePageLayout) noteParties(kind noteKind, snapshot noteSnapshot, zone *time.Location, top float64) float64 {
	left := top - p.text("BILLED TO", 15, top, 85, 7.5, true, invoiceTeal) - 2
	left -= p.text(snapshot.Customer.FullName, 15, left, 85, 10, true, invoiceInk) + 1
	left -= p.text(joinInvoiceParts("\n", snapshot.Customer.Email, optionalLine("Phone", snapshot.Customer.Phone)), 15, left, 85, 8, false, invoiceMuted)
	right := top - p.text("FIRST INVOICE", 110, top, 85, 7.5, true, invoiceTeal) - 2
	right -= p.text(snapshot.InvoiceNumber, 110, right, 85, 10, true, invoiceInk) + 1
	subject := "Charge " + shortID(snapshot.SessionID)
	if snapshot.BookingID != "" {
		subject = "Van booking " + shortID(snapshot.BookingID)
	}
	moved := "Additional amount taken "
	if kind.table == creditNotes.table {
		moved = "Amount given back "
	}
	right -= p.text(joinInvoiceParts("\n", "Issued "+formatInvoiceTime(snapshot.InvoiceIssuedAt, zone), "Total "+formatMoney(snapshot.Currency, snapshot.InvoiceTotal), subject, snapshot.Place,
		moved+formatInvoiceTime(snapshot.TakenAt, zone)), 110, right, 85, 8, false, invoiceMuted)
	return -maxFloat(-left, -right)
}

// DeliverPendingDebitNotes emails debit notes (same rules as invoices: a
// stale SENDING claim becomes AMBIGUOUS, never re-sent).
func (service *Service) DeliverPendingDebitNotes(ctx context.Context, limit int) error {
	return service.deliverPendingNotes(ctx, debitNotes, limit)
}

// DeliverPendingCreditNotes emails credit notes under the same rules.
func (service *Service) DeliverPendingCreditNotes(ctx context.Context, limit int) error {
	return service.deliverPendingNotes(ctx, creditNotes, limit)
}

func (service *Service) deliverPendingNotes(ctx context.Context, kind noteKind, limit int) error {
	for index := 0; index < limit; index++ {
		var delivery noteDeliveryRow
		result := service.database.WithContext(ctx).Raw(`UPDATE `+kind.deliveries+`
            SET status = CASE WHEN status = 'SENDING' THEN 'AMBIGUOUS' ELSE 'SENDING' END, locked_at = now(),
                attempts = CASE WHEN status = 'SENDING' THEN attempts ELSE attempts + 1 END, updated_at = now(),
                last_error = CASE WHEN status = 'SENDING' THEN 'SMTP outcome became ambiguous after a stale delivery claim.' ELSE last_error END
            WHERE id = (SELECT id FROM `+kind.deliveries+`
                WHERE (status = 'PENDING' AND available_at <= now() AND attempts < max_attempts)
                   OR (status = 'SENDING' AND locked_at < now() - (? * interval '1 second'))
                ORDER BY available_at, created_at FOR UPDATE SKIP LOCKED LIMIT 1) RETURNING *, `+kind.noteColumn+` AS note_id`, invoiceDeliveryLock.Seconds()).Scan(&delivery)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return nil
		}
		if delivery.Status == "AMBIGUOUS" {
			continue
		}
		sent, err := service.deliverNote(ctx, kind, delivery)
		if err != nil {
			return err
		}
		if sent {
			service.completed(ctx)
		}
	}
	return nil
}

func (service *Service) deliverNote(ctx context.Context, kind noteKind, delivery noteDeliveryRow) (bool, error) {
	database := service.database.WithContext(ctx)
	update := func(values map[string]any) error {
		values["locked_at"], values["updated_at"] = nil, service.now()
		return database.Table(kind.deliveries).Where("id = ? AND status = 'SENDING'", delivery.ID).Updates(values).Error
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
	var row noteRow
	if err := database.Table(kind.table).First(&row, "id = ?", delivery.NoteID).Error; err != nil {
		return retry(err)
	}
	content, name, _, err := service.openNoteFile(kind, row)
	if err != nil {
		return retry(err)
	}
	data, err := io.ReadAll(content)
	content.Close()
	if err != nil {
		return retry(err)
	}
	snapshot, err := decodeNoteSnapshot(row.Snapshot)
	if err != nil {
		return retry(err)
	}
	issuer := invoiceIssuerDisplayName(snapshot.Supplier)
	prepared, err := service.sender.PrepareInvoice(row.CPOID, delivery.Recipient, strings.TrimSpace(issuer+" "+kind.name+" "+snapshot.NoteNumber), noteEmailText(snapshot), data, name, issuer)
	if err != nil {
		return retry(err)
	}
	sendCtx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	if err := prepared(sendCtx); err != nil {
		return false, update(map[string]any{"status": "AMBIGUOUS", "last_error": boundedError(err)})
	}
	return true, update(map[string]any{"status": "SENT", "sent_at": service.now(), "last_error": nil})
}

func noteEmailText(snapshot noteSnapshot) string {
	greeting := "Hello,"
	if name := strings.TrimSpace(snapshot.Customer.FullName); name != "" {
		greeting = "Hello " + name + ","
	}
	subject := "your charge"
	if snapshot.BookingID != "" {
		subject = "your van booking"
	}
	if snapshot.Reason != "" {
		return officeNoteEmailText(greeting, subject, snapshot)
	}
	return strings.Join([]string{greeting, "",
		"After invoice " + snapshot.InvoiceNumber + " for " + subject + " was made, the charger sent its final meter reading. It was higher than what you were billed for, so the difference was taken from your wallet.",
		"Additional amount: " + formatMoney(snapshot.Currency, snapshot.Total) + " (" + formatMoney(snapshot.Currency, snapshot.Taxable) + " + " + snapshot.GSTPercent + "% GST)",
		"", "Debit note " + snapshot.NoteNumber + " for this amount is attached. If it looks wrong, raise a dispute in the app."}, "\n")
}

// officeNoteEmailText is the email of a note the office caused.
func officeNoteEmailText(greeting, subject string, snapshot noteSnapshot) string {
	amount := formatMoney(snapshot.Currency, snapshot.Total) + " (" + formatMoney(snapshot.Currency, snapshot.Taxable) + " + " + snapshot.GSTPercent + "% GST)"
	if snapshot.CreditNoteID != "" {
		return strings.Join([]string{greeting, "",
			strings.TrimSpace(snapshot.Supplier.Name) + " gave back money for " + subject + ". It is already in your wallet in the app.",
			"Amount given back: " + amount,
			"", "Credit note " + snapshot.NoteNumber + " for this amount is attached. It belongs to invoice " + snapshot.InvoiceNumber + ", which does not change."}, "\n")
	}
	return strings.Join([]string{greeting, "",
		strings.TrimSpace(snapshot.Supplier.Name) + " corrected the bill for " + subject + " (invoice " + snapshot.InvoiceNumber + ") and took the difference from your wallet.",
		"Additional amount: " + amount,
		"", "Debit note " + snapshot.NoteNumber + " for this amount is attached. If it looks wrong, raise a dispute in the app."}, "\n")
}

func (service *Service) openNoteFile(kind noteKind, row noteRow) (io.ReadSeekCloser, string, time.Time, error) {
	return service.openStored(storedDocument{status: row.GenerationStatus, path: row.StoragePath, size: row.FileSize, sha256: row.SHA256, number: row.NoteNumber}, func(reason string) {
		now := service.now()
		_ = service.database.Table(kind.table).Where("id = ? AND generation_status = 'READY'", row.ID).
			Updates(map[string]any{"generation_status": "CORRUPT", "available_at": now, "last_generation_error": reason, "updated_at": now}).Error
	})
}

// States of a note's PDF as the apps show them.
const (
	NoteReady       = "READY"
	NotePreparing   = "PREPARING"
	NoteUnavailable = "UNAVAILABLE"
)

// NoteSummary is one debit or credit note as the apps show it. Status: READY
// (download it), PREPARING or UNAVAILABLE.
type NoteSummary struct {
	ID            uuid.UUID `json:"id"`
	Status        string    `json:"status"`
	Number        string    `json:"number"`
	InvoiceNumber string    `json:"invoice_number"`
	IssuedAt      time.Time `json:"issued_at"`
	Taxable       string    `json:"taxable"`
	GST           string    `json:"gst"`
	Total         string    `json:"total"`
}

// ListDebitNotes lists the debit notes of the given charges or bookings, by
// charge or booking id, oldest first.
func ListDebitNotes(database *gorm.DB, cpoID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID][]NoteSummary, error) {
	return listNotes(database, debitNotes, cpoID, ids)
}

// ListCreditNotes is the same for credit notes.
func ListCreditNotes(database *gorm.DB, cpoID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID][]NoteSummary, error) {
	return listNotes(database, creditNotes, cpoID, ids)
}

func listNotes(database *gorm.DB, kind noteKind, cpoID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID][]NoteSummary, error) {
	result := map[uuid.UUID][]NoteSummary{}
	if len(ids) == 0 {
		return result, nil
	}
	var rows []struct {
		Note          noteRow   `gorm:"embedded"`
		OwnerID       uuid.UUID `gorm:"column:owner_id"`
		InvoiceNumber string    `gorm:"column:invoice_number"`
	}
	if err := database.Raw(`SELECT n.*, i.session_id AS owner_id, i.invoice_number FROM charging_session_invoices i JOIN `+kind.table+` n ON n.session_invoice_id = i.id
        WHERE i.cpo_id = @cpo AND i.session_id IN @ids
        UNION ALL SELECT n.*, i.booking_id, i.invoice_number FROM cow_roaming_booking_invoices i JOIN `+kind.table+` n ON n.booking_invoice_id = i.id
        WHERE i.cpo_id = @cpo AND i.booking_id IN @ids ORDER BY issued_at, serial`, map[string]any{"cpo": cpoID, "ids": ids}).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("list %ss: %w", kind.name, err)
	}
	for _, row := range rows {
		note, status := row.Note, NotePreparing
		switch note.GenerationStatus {
		case "READY":
			status = NoteReady
		case "FAILED", "CORRUPT":
			status = NoteUnavailable
		}
		result[row.OwnerID] = append(result[row.OwnerID], NoteSummary{ID: note.ID, Status: status, Number: note.NoteNumber, InvoiceNumber: row.InvoiceNumber, IssuedAt: note.IssuedAt.UTC(),
			Taxable: note.Taxable.StringFixed(2), GST: note.GST.StringFixed(2), Total: note.Total.StringFixed(2)})
	}
	return result, nil
}

// OpenDebitNote opens the PDF of one debit note of a charge or booking.
// customerID limits it to that customer's own notes; nil is for the CPO's
// staff.
func (service *Service) OpenDebitNote(ctx context.Context, cpoID uuid.UUID, customerID *uuid.UUID, ownerID, noteID uuid.UUID) (io.ReadSeekCloser, string, time.Time, error) {
	return service.openNote(ctx, debitNotes, cpoID, customerID, ownerID, noteID)
}

// OpenCreditNote is the same for a credit note.
func (service *Service) OpenCreditNote(ctx context.Context, cpoID uuid.UUID, customerID *uuid.UUID, ownerID, noteID uuid.UUID) (io.ReadSeekCloser, string, time.Time, error) {
	return service.openNote(ctx, creditNotes, cpoID, customerID, ownerID, noteID)
}

func (service *Service) openNote(ctx context.Context, kind noteKind, cpoID uuid.UUID, customerID *uuid.UUID, ownerID, noteID uuid.UUID) (io.ReadSeekCloser, string, time.Time, error) {
	query := service.database.WithContext(ctx).Table(kind.table+" n").Select("n.*").
		Joins("LEFT JOIN charging_session_invoices s ON s.id = n.session_invoice_id").Joins("LEFT JOIN cow_roaming_booking_invoices b ON b.id = n.booking_invoice_id").
		Where("n.cpo_id = ? AND n.id = ? AND COALESCE(s.session_id, b.booking_id) = ?", cpoID, noteID, ownerID)
	if customerID != nil {
		query = query.Where("n.customer_id = ?", *customerID)
	}
	var rows []noteRow
	if err := query.Limit(1).Scan(&rows).Error; err != nil {
		return nil, "", time.Time{}, fmt.Errorf("load %s: %w", kind.name, err)
	}
	if len(rows) != 1 {
		return nil, "", time.Time{}, os.ErrNotExist
	}
	return service.openNoteFile(kind, rows[0])
}
