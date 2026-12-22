package cpoanalytics

import (
	"fmt"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/invoice"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// papersSQL is every GST paper of a range, one row each, with the amounts it
// shows. The register and the monthly summary both read it, so they always
// agree. Taxable is total less GST. A charge's GST is split as
// commercial.SplitGST does. A booking shows its parts, or one GST line when
// they do not add up to it; that line is put under IGST or halved into CGST and
// SGST, by its rates. The state is where the power was given: the hub's on the
// invoice, else the van booking's Zone. Arguments: @cpo, @start, @end.
var papersSQL = `first_papers AS (
    SELECT 1 AS kind, v.invoice_number AS number, v.serial, v.financial_year, v.issued_at, v.customer_id, v.session_id AS owner_id, v.invoice_number AS invoice_number, v.issued_at AS invoice_at,
        COALESCE(v.snapshot->'location'->>'HubState', '') AS state, r.cgst AS cgst_rate, r.sgst AS sgst_rate, r.igst AS igst_rate, r.cgst + r.sgst + r.igst AS rate, t.total,
        ROUND(b.base * r.cgst / 100, 2) AS cgst, ROUND(b.base * r.sgst / 100, 2) AS sgst, ROUND(b.base * r.igst / 100, 2) AS igst, 0::numeric AS gst_line
    FROM charging_session_invoices v
    CROSS JOIN LATERAL (SELECT v.snapshot->'commercial' AS money OFFSET 0) m
    CROSS JOIN LATERAL (SELECT (m.money->>'TotalAmount')::numeric AS total OFFSET 0) t
    CROSS JOIN LATERAL (SELECT ` + rateSQL("m.money->'Tax'", "cgst_rate") + ` AS cgst, ` + rateSQL("m.money->'Tax'", "sgst_rate") + ` AS sgst, ` + rateSQL("m.money->'Tax'", "igst_rate") + ` AS igst OFFSET 0) r
    CROSS JOIN LATERAL (SELECT t.total / (1 + (r.cgst + r.sgst + r.igst) / 100) AS base OFFSET 0) b
    WHERE v.cpo_id = @cpo AND v.issued_at >= @start AND v.issued_at < @end
    UNION ALL
    SELECT 1, v.invoice_number, v.serial, v.financial_year, v.issued_at, v.customer_id, v.booking_id, v.invoice_number, v.issued_at,
        COALESCE(z.state, ''), r.cgst, r.sgst, r.igst, (v.snapshot->>'gst_percent')::numeric, (v.snapshot->>'total')::numeric,
        CASE WHEN p.same THEN p.cgst ELSE 0 END, CASE WHEN p.same THEN p.sgst ELSE 0 END, CASE WHEN p.same THEN p.igst ELSE 0 END, CASE WHEN p.same THEN 0 ELSE t.gst END
    FROM cow_roaming_booking_invoices v
    JOIN cow_roaming_bookings k ON k.cpo_id = v.cpo_id AND k.id = v.booking_id
    LEFT JOIN cow_zones z ON z.cpo_id = k.cpo_id AND z.id = k.zone_id
    CROSS JOIN LATERAL (SELECT (v.snapshot->>'base')::numeric AS base, (v.snapshot->>'gst')::numeric AS gst OFFSET 0) t
    CROSS JOIN LATERAL (SELECT ` + rateSQL("v.snapshot->'tax'", "cgst_rate") + ` AS cgst, ` + rateSQL("v.snapshot->'tax'", "sgst_rate") + ` AS sgst, ` + rateSQL("v.snapshot->'tax'", "igst_rate") + ` AS igst OFFSET 0) r
    CROSS JOIN LATERAL (SELECT ROUND(t.base * r.cgst / 100, 2) AS cgst, ROUND(t.base * r.sgst / 100, 2) AS sgst, ROUND(t.base * r.igst / 100, 2) AS igst,
        ROUND(t.base * r.cgst / 100, 2) + ROUND(t.base * r.sgst / 100, 2) + ROUND(t.base * r.igst / 100, 2) = t.gst AS same OFFSET 0) p
    WHERE v.cpo_id = @cpo AND v.issued_at >= @start AND v.issued_at < @end
    UNION ALL ` + notesSQL(2, "debit_notes") + `
    UNION ALL ` + notesSQL(3, "credit_notes") + `),
papers AS (
    SELECT f.kind, f.number, f.serial, f.financial_year, f.issued_at, f.customer_id, f.owner_id, f.invoice_number, f.invoice_at, f.rate, f.total,
        CASE WHEN f.state = '' THEN 'Not recorded' ELSE f.state END AS state,
        f.cgst + CASE WHEN l.inter THEN 0 ELSE ROUND(f.gst_line / 2, 2) END AS cgst,
        f.sgst + CASE WHEN l.inter THEN 0 ELSE f.gst_line - ROUND(f.gst_line / 2, 2) END AS sgst,
        f.igst + CASE WHEN l.inter THEN f.gst_line ELSE 0 END AS igst
    FROM first_papers f CROSS JOIN LATERAL (SELECT f.igst_rate > 0 AND f.cgst_rate + f.sgst_rate = 0 AS inter) l)`

func notesSQL(kind int, table string) string {
	line := func(name string) string {
		return `COALESCE((SELECT SUM((x->>'amount')::numeric) FROM jsonb_array_elements(n.snapshot->'taxes') x WHERE x->>'name' = '` + name + `'), 0)`
	}
	return fmt.Sprintf(`SELECT %d, n.note_number, n.serial, n.financial_year, n.issued_at, n.customer_id, COALESCE(i.session_id, v.booking_id), COALESCE(i.invoice_number, v.invoice_number), COALESCE(i.issued_at, v.issued_at),
        COALESCE(CASE WHEN i.id IS NULL THEN z.state ELSE i.snapshot->'location'->>'HubState' END, ''), `, kind) +
		rateSQL("n.snapshot->'tax'", "cgst_rate") + `, ` + rateSQL("n.snapshot->'tax'", "sgst_rate") + `, ` + rateSQL("n.snapshot->'tax'", "igst_rate") + `,
        (n.snapshot->>'gst_percent')::numeric, n.total, ` + line("CGST") + `, ` + line("SGST") + `, ` + line("IGST") + `, ` + line("GST") + `
    FROM ` + table + ` n LEFT JOIN charging_session_invoices i ON i.id = n.session_invoice_id
    LEFT JOIN cow_roaming_booking_invoices v ON v.id = n.booking_invoice_id
    LEFT JOIN cow_roaming_bookings k ON k.cpo_id = v.cpo_id AND k.id = v.booking_id
    LEFT JOIN cow_zones z ON z.cpo_id = k.cpo_id AND z.id = k.zone_id
    WHERE n.cpo_id = @cpo AND n.issued_at >= @start AND n.issued_at < @end`
}

func (of scope) named() map[string]any {
	return map[string]any{"cpo": of.cpoID, "start": of.Start, "end": of.End}
}

var paperNames = map[int]string{1: "Invoice", 2: "Debit note", 3: "Credit note"}

var gstRegisterReport = report{
	columns: []string{"Date (IST)", "Document", "Number", "For invoice", "Invoice date (IST)", "Customer", "State", "GST rate %", "Taxable (INR)", "CGST (INR)", "SGST (INR)", "IGST (INR)", "Total (INR)", "Charge or booking ID"},
	fill: func(database *gorm.DB, of scope, write func(...any) error) error {
		type row struct {
			Kind          int
			Number        string
			IssuedAt      time.Time
			InvoiceNumber string
			InvoiceAt     time.Time
			OwnerID       uuid.UUID
			FullName      string
			State         string
			Rate          decimal.Decimal
			Total         decimal.Decimal
			CGST          decimal.Decimal `gorm:"column:cgst"`
			SGST          decimal.Decimal `gorm:"column:sgst"`
			IGST          decimal.Decimal `gorm:"column:igst"`
		}
		return each(database, func(paper row) error {
			name := notShown
			if of.names {
				name = paper.FullName
			}
			var invoiceNumber, invoiceAt any
			if paper.Kind != 1 {
				invoiceNumber, invoiceAt = paper.InvoiceNumber, paper.InvoiceAt
			}
			return write(paper.IssuedAt, paperNames[paper.Kind], paper.Number, invoiceNumber, invoiceAt, name, paper.State, paper.Rate.String(),
				paper.Total.Sub(paper.CGST).Sub(paper.SGST).Sub(paper.IGST), paper.CGST, paper.SGST, paper.IGST, paper.Total, paper.OwnerID)
		}, `WITH `+papersSQL+` SELECT p.*, c.full_name FROM papers p JOIN customers c ON c.cpo_id = @cpo AND c.id = p.customer_id ORDER BY p.issued_at, p.kind, p.serial`, of.named())
	},
}

const monthSQL = `to_char(%s AT TIME ZONE 'Asia/Kolkata', 'YYYY-MM')`

// missingSQL counts, by month, bills and wallet rows that should have a paper
// and have none yet.
var missingSQL = `WITH missing AS (
    SELECT s.settled_at AS at FROM charging_sessions s
    WHERE s.cpo_id = @cpo AND s.status = 'COMPLETED' AND s.settlement_status = 'SETTLED' AND s.roaming_booking_id IS NULL AND s.settled_at >= @start AND s.settled_at < @end
        AND NOT EXISTS (SELECT 1 FROM charging_session_invoices i WHERE i.session_id = s.id)
    UNION ALL SELECT b.billed_at FROM cow_roaming_bookings b
    WHERE b.cpo_id = @cpo AND b.bill_status = 'BILLED' AND b.billed_at >= @start AND b.billed_at < @end
        AND NOT EXISTS (SELECT 1 FROM cow_roaming_booking_invoices i WHERE i.cpo_id = b.cpo_id AND i.booking_id = b.id)
    UNION ALL SELECT w.created_at FROM (` + invoice.DebitNoteRowsSQL + `) w
    WHERE w.cpo_id = @cpo AND w.created_at >= @start AND w.created_at < @end AND NOT EXISTS (SELECT 1 FROM debit_notes n WHERE n.wallet_transaction_id = w.id)
    UNION ALL SELECT w.created_at FROM (` + invoice.CreditNoteRowsSQL + `) w
    WHERE w.cpo_id = @cpo AND w.created_at >= @start AND w.created_at < @end AND NOT EXISTS (SELECT 1 FROM credit_notes n WHERE n.wallet_transaction_id = w.id))
SELECT ` + fmt.Sprintf(monthSQL, "at") + ` AS month, COUNT(*) AS count FROM missing GROUP BY 1 ORDER BY 1`

var gstSummaryReport = report{
	columns: []string{"Month", "State", "GST rate %", "Invoices", "Invoice taxable (INR)", "Invoice GST (INR)", "Debit notes", "Debit note taxable (INR)", "Debit note GST (INR)",
		"Credit notes", "Credit note taxable (INR)", "Credit note GST (INR)", "Net taxable (INR)", "Net CGST (INR)", "Net SGST (INR)", "Net IGST (INR)", "Net GST (INR)", "Net total (INR)", "Papers not made yet"},
	fill: func(database *gorm.DB, of scope, write func(...any) error) error {
		type row struct {
			Month, State                          string
			Rate                                  decimal.Decimal
			Invoices, Debits, Credits             int64
			InvoiceTotal, DebitTotal, CreditTotal decimal.Decimal
			InvoiceGST, DebitGST, CreditGST       decimal.Decimal
			CGST                                  decimal.Decimal `gorm:"column:cgst"`
			SGST                                  decimal.Decimal `gorm:"column:sgst"`
			IGST                                  decimal.Decimal `gorm:"column:igst"`
		}
		if err := each(database, func(sum row) error {
			gst, total := sum.CGST.Add(sum.SGST).Add(sum.IGST), sum.InvoiceTotal.Add(sum.DebitTotal).Sub(sum.CreditTotal)
			return write(sum.Month, sum.State, sum.Rate.String(), sum.Invoices, sum.InvoiceTotal.Sub(sum.InvoiceGST), sum.InvoiceGST, sum.Debits, sum.DebitTotal.Sub(sum.DebitGST), sum.DebitGST,
				sum.Credits, sum.CreditTotal.Sub(sum.CreditGST), sum.CreditGST, total.Sub(gst), sum.CGST, sum.SGST, sum.IGST, gst, total, nil)
		}, `WITH `+papersSQL+` SELECT `+fmt.Sprintf(monthSQL, "issued_at")+` AS month, state, trim_scale(rate) AS rate,
                COUNT(*) FILTER (WHERE kind = 1) AS invoices, COALESCE(SUM(total) FILTER (WHERE kind = 1), 0) AS invoice_total, COALESCE(SUM(cgst + sgst + igst) FILTER (WHERE kind = 1), 0) AS invoice_gst,
                COUNT(*) FILTER (WHERE kind = 2) AS debits, COALESCE(SUM(total) FILTER (WHERE kind = 2), 0) AS debit_total, COALESCE(SUM(cgst + sgst + igst) FILTER (WHERE kind = 2), 0) AS debit_gst,
                COUNT(*) FILTER (WHERE kind = 3) AS credits, COALESCE(SUM(total) FILTER (WHERE kind = 3), 0) AS credit_total, COALESCE(SUM(cgst + sgst + igst) FILTER (WHERE kind = 3), 0) AS credit_gst,
                SUM(CASE WHEN kind = 3 THEN -cgst ELSE cgst END) AS cgst, SUM(CASE WHEN kind = 3 THEN -sgst ELSE sgst END) AS sgst, SUM(CASE WHEN kind = 3 THEN -igst ELSE igst END) AS igst
            FROM papers GROUP BY 1, 2, 3 ORDER BY 1, 2, 3`, of.named()); err != nil {
			return err
		}
		// Bills whose paper is not made yet, in the month they were taken: why
		// the month may still grow.
		type missing struct {
			Month string
			Count int64
		}
		return each(database, func(open missing) error {
			cells := make([]any, 19)
			cells[0], cells[1], cells[18] = open.Month, "All states", open.Count
			return write(cells...)
		}, missingSQL, of.named())
	},
}

var gstDocumentsReport = report{
	columns: []string{"Month", "Document", "First number", "Last number", "How many", "Numbers missing in between"},
	fill: func(database *gorm.DB, of scope, write func(...any) error) error {
		type row struct {
			Month       string
			Kind        int
			First, Last string
			Count, Span int64
		}
		return each(database, func(sum row) error {
			return write(sum.Month, paperNames[sum.Kind], sum.First, sum.Last, sum.Count, sum.Span-sum.Count)
		}, `WITH documents AS (
                SELECT 1 AS kind, invoice_number AS number, serial, financial_year, issued_at FROM charging_session_invoices WHERE cpo_id = @cpo AND issued_at >= @start AND issued_at < @end
                UNION ALL SELECT 1, invoice_number, serial, financial_year, issued_at FROM cow_roaming_booking_invoices WHERE cpo_id = @cpo AND issued_at >= @start AND issued_at < @end
                UNION ALL SELECT 2, note_number, serial, financial_year, issued_at FROM debit_notes WHERE cpo_id = @cpo AND issued_at >= @start AND issued_at < @end
                UNION ALL SELECT 3, note_number, serial, financial_year, issued_at FROM credit_notes WHERE cpo_id = @cpo AND issued_at >= @start AND issued_at < @end)
            SELECT `+fmt.Sprintf(monthSQL, "issued_at")+` AS month, kind, MIN(number) AS first, MAX(number) AS last, COUNT(*) AS count, MAX(serial) - MIN(serial) + 1 AS span
            FROM documents GROUP BY 1, 2, financial_year ORDER BY 1, 2, financial_year`, of.named())
	},
}
