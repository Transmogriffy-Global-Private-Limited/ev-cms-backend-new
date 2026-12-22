package cpoanalytics

import (
	"context"
	"fmt"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// CountedMoney is a number of rows and what they add up to.
type CountedMoney struct {
	Count  int64  `json:"count"`
	Amount string `json:"amount"`
}

// OfficeAction is the office credits or corrections of one reason. Given
// went to wallets, Taken came out of them.
type OfficeAction struct {
	Action      string `json:"action"`
	Reason      string `json:"reason"`
	ReasonLabel string `json:"reason_label"`
	Count       int64  `json:"count"`
	Given       string `json:"given"`
	Taken       string `json:"taken"`
}

// WalletsNow is customers' money now. InWallets is what they have, Held the
// part of it set aside for running charges and van bookings.
type WalletsNow struct {
	InWallets string `json:"in_wallets"`
	Held      string `json:"held"`
	Owing     Owing  `json:"owing"`
}

// GSTMonth is one Indian month, cut to the range, by the date on the paper.
// Total is Taxable plus GST, of invoices only. The debit notes for money
// taken after the invoice and the credit notes for money given back stand
// beside them. LateExtraGST is GST in late meter readings whose debit note is
// not made yet, on the day it was taken. The month's GST is GST + DebitNoteGST
// + LateExtraGST - CreditNoteGST, nothing counted twice.
type GSTMonth struct {
	Month        string `json:"month"`
	Invoices     int64  `json:"invoices"`
	Total        string `json:"total"`
	Taxable      string `json:"taxable"`
	GST          string `json:"gst"`
	LateExtraGST string `json:"late_extra_gst"`

	DebitNotes       int64  `json:"debit_notes"`
	DebitNoteTotal   string `json:"debit_note_total"`
	DebitNoteTaxable string `json:"debit_note_taxable"`
	DebitNoteGST     string `json:"debit_note_gst"`

	CreditNotes       int64  `json:"credit_notes"`
	CreditNoteTotal   string `json:"credit_note_total"`
	CreditNoteTaxable string `json:"credit_note_taxable"`
	CreditNoteGST     string `json:"credit_note_gst"`
}

// MoneyView is the money view. Earned is money used for charges and
// bookings; office actions stand beside it and are not taken off. WalletIn
// and WalletOut are everything that moved, so TopUps and the rest can be
// checked against them. GSTInvoiced is GST on papers made in the range,
// invoices and debit notes; GSTGivenBack is GST on its credit notes, not taken
// off GSTInvoiced; LateExtraGST is all late extras taken in it.
type MoneyView struct {
	Period         Period         `json:"period"`
	Previous       Period         `json:"previous"`
	Earned         Money          `json:"earned"`
	EarnedBefore   Money          `json:"earned_before"`
	TopUps         CountedMoney   `json:"top_ups"`
	TopUpsBefore   CountedMoney   `json:"top_ups_before"`
	OfficeGiven    string         `json:"office_given"`
	OfficeTaken    string         `json:"office_taken"`
	OfficeActions  []OfficeAction `json:"office_actions"`
	WalletIn       string         `json:"wallet_in"`
	WalletOut      string         `json:"wallet_out"`
	WalletsNow     WalletsNow     `json:"wallets_now"`
	GSTByMonth     []GSTMonth     `json:"gst_by_month"`
	GSTInvoiced    string         `json:"gst_invoiced"`
	GSTGivenBack   string         `json:"gst_given_back"`
	LateExtraGST   string         `json:"late_extra_gst"`
	BillsNoInvoice int64          `json:"bills_without_invoice"`
}

// Money answers what came in, what was used and what is left.
func (service *Service) Money(ctx context.Context, principal auth.Principal, query Query) (MoneyView, error) {
	who, err := service.authorize(ctx, principal)
	if err != nil {
		return MoneyView{}, err
	}
	period, previous, err := query.resolve(service.now())
	if err != nil {
		return MoneyView{}, err
	}
	database := service.database.WithContext(ctx)
	result := MoneyView{Period: period, Previous: previous}
	earned, err := LoadTotals(database, who.cpoID, period.Start, period.End, Filter{})
	if err != nil {
		return MoneyView{}, err
	}
	before, err := LoadTotals(database, who.cpoID, previous.Start, previous.End, Filter{})
	if err != nil {
		return MoneyView{}, err
	}
	result.Earned, result.EarnedBefore, result.LateExtraGST = earned.money(), before.money(), money(earned.LateExtraGST)
	if result.TopUps, err = loadTopUps(database, who.cpoID, period); err != nil {
		return MoneyView{}, err
	}
	if result.TopUpsBefore, err = loadTopUps(database, who.cpoID, previous); err != nil {
		return MoneyView{}, err
	}
	var moved struct{ WalletIn, WalletOut decimal.Decimal }
	if err := database.Raw(`SELECT COALESCE(SUM(amount) FILTER (WHERE transaction_type = 'CREDIT'), 0) AS wallet_in,
            COALESCE(SUM(amount) FILTER (WHERE transaction_type = 'DEBIT'), 0) AS wallet_out
        FROM wallet_transactions WHERE cpo_id = ? AND status = 'COMPLETED' AND created_at >= ? AND created_at < ?`, who.cpoID, period.Start, period.End).
		Scan(&moved).Error; err != nil {
		return MoneyView{}, fmt.Errorf("add up wallet moves: %w", err)
	}
	result.WalletIn, result.WalletOut = money(moved.WalletIn), money(moved.WalletOut)
	if err := loadOffice(database, who.cpoID, period, &result); err != nil {
		return MoneyView{}, err
	}
	var now struct{ InWallets, Held decimal.Decimal }
	if err := database.Raw(`SELECT (SELECT COALESCE(SUM(balance), 0) FROM wallets WHERE cpo_id = ? AND balance > 0) AS in_wallets,
            (SELECT COALESCE(SUM(amount), 0) FROM wallet_holds WHERE cpo_id = ? AND status IN ?)
            + (SELECT COALESCE(SUM(amount), 0) FROM cow_roaming_booking_holds WHERE cpo_id = ? AND status = 'HELD') AS held`,
		who.cpoID, who.cpoID, []constants.WalletHoldStatus{constants.WalletHoldStatusHeld, constants.WalletHoldStatusReconciling}, who.cpoID).Scan(&now).Error; err != nil {
		return MoneyView{}, fmt.Errorf("add up wallets: %w", err)
	}
	result.WalletsNow = WalletsNow{InWallets: money(now.InWallets), Held: money(now.Held)}
	if result.WalletsNow.Owing, err = loadOwing(database, who.cpoID); err != nil {
		return MoneyView{}, err
	}
	if err := loadGST(database, who.cpoID, period, &result); err != nil {
		return MoneyView{}, err
	}
	return result, nil
}

func loadTopUps(database *gorm.DB, cpoID uuid.UUID, period Period) (CountedMoney, error) {
	var row struct {
		Count  int64
		Amount decimal.Decimal
	}
	if err := database.Raw(`SELECT COUNT(*) AS count, COALESCE(SUM(amount), 0) AS amount FROM wallet_transactions
        WHERE cpo_id = ? AND status = 'COMPLETED' AND transaction_type = 'CREDIT' AND recharge_order_id IS NOT NULL AND created_at >= ? AND created_at < ?`,
		cpoID, period.Start, period.End).Scan(&row).Error; err != nil {
		return CountedMoney{}, fmt.Errorf("add up top-ups: %w", err)
	}
	return CountedMoney{Count: row.Count, Amount: money(row.Amount)}, nil
}

func loadOffice(database *gorm.DB, cpoID uuid.UUID, period Period, result *MoneyView) error {
	var rows []struct {
		Action string
		Reason string
		Count  int64
		Given  decimal.Decimal
		Taken  decimal.Decimal
	}
	if err := database.Raw(`SELECT a.action, a.reason_category AS reason, COUNT(*) AS count, COALESCE(SUM(a.amount) FILTER (WHERE a.direction = 'CREDIT'), 0) AS given,
            COALESCE(SUM(a.amount) FILTER (WHERE a.direction = 'DEBIT'), 0) AS taken
        FROM wallet_adjustments a WHERE a.cpo_id = ? AND a.created_at >= ? AND a.created_at < ? GROUP BY 1, 2 ORDER BY SUM(a.amount) DESC, 1, 2`,
		cpoID, period.Start, period.End).Scan(&rows).Error; err != nil {
		return fmt.Errorf("add up office actions: %w", err)
	}
	result.OfficeActions = []OfficeAction{}
	given, taken := decimal.Zero, decimal.Zero
	for _, row := range rows {
		given, taken = given.Add(row.Given), taken.Add(row.Taken)
		result.OfficeActions = append(result.OfficeActions, OfficeAction{Action: row.Action, Reason: row.Reason, ReasonLabel: constants.WalletAdjustmentReasonLabel(row.Reason),
			Count: row.Count, Given: money(row.Given), Taken: money(row.Taken)})
	}
	result.OfficeGiven, result.OfficeTaken = money(given), money(taken)
	return nil
}

// invoicesSQL is every invoice of a range with the GST it shows: a charge's
// split as commercial.SplitGST does, a booking's as recorded. Arguments: cpo
// id, start, end, twice.
var invoicesSQL = `invoice_rows AS (
    SELECT v.issued_at, t.total, ROUND(b.base * r.cgst / 100, 2) + ROUND(b.base * r.sgst / 100, 2) + ROUND(b.base * r.igst / 100, 2) AS gst
    FROM charging_session_invoices v
    CROSS JOIN LATERAL (SELECT (v.snapshot->'commercial'->>'TotalAmount')::numeric AS total) t
    CROSS JOIN LATERAL (SELECT ` + rateSQL("v.snapshot->'commercial'->'Tax'", "cgst_rate") + ` AS cgst, ` + rateSQL("v.snapshot->'commercial'->'Tax'", "sgst_rate") + ` AS sgst,
        ` + rateSQL("v.snapshot->'commercial'->'Tax'", "igst_rate") + ` AS igst) r
    CROSS JOIN LATERAL (SELECT t.total / (1 + (r.cgst + r.sgst + r.igst) / 100) AS base) b
    WHERE v.cpo_id = ? AND v.issued_at >= ? AND v.issued_at < ?
    UNION ALL
    SELECT v.issued_at, (v.snapshot->>'total')::numeric, (v.snapshot->>'gst')::numeric
    FROM cow_roaming_booking_invoices v WHERE v.cpo_id = ? AND v.issued_at >= ? AND v.issued_at < ?)`

func loadGST(database *gorm.DB, cpoID uuid.UUID, period Period, result *MoneyView) error {
	type month struct {
		invoices, notes, credits int64
		total, gst, extra        decimal.Decimal
		noteTotal, noteGST       decimal.Decimal
		creditTotal, creditGST   decimal.Decimal
	}
	months := map[string]*month{}
	result.GSTByMonth = []GSTMonth{}
	keys := []string{}
	for at := BucketMonth.start(period.Start); at.Before(period.End); at = BucketMonth.next(at) {
		key := at.Format("2006-01")
		months[key], keys = &month{}, append(keys, key)
	}
	var rows []struct {
		Month    string
		Invoices int64
		Total    decimal.Decimal
		GST      decimal.Decimal
		Extra    decimal.Decimal

		Notes     int64
		NoteTotal decimal.Decimal
		NoteGST   decimal.Decimal

		Credits     int64
		CreditTotal decimal.Decimal
		CreditGST   decimal.Decimal
	}
	if err := database.Raw(`WITH `+moneySQL+`, `+invoicesSQL+`
        SELECT to_char(issued_at AT TIME ZONE 'Asia/Kolkata', 'YYYY-MM') AS month, COUNT(*) AS invoices, SUM(total) AS total, SUM(gst) AS gst, 0 AS extra, 0 AS notes, 0 AS note_total, 0 AS note_gst, 0 AS credits, 0 AS credit_total, 0 AS credit_gst FROM invoice_rows GROUP BY 1
        UNION ALL SELECT to_char(created_at AT TIME ZONE 'Asia/Kolkata', 'YYYY-MM'), 0, 0, 0, SUM(gst), 0, 0, 0, 0, 0, 0 FROM money_rows m
            WHERE late_extra AND NOT EXISTS (SELECT 1 FROM debit_notes n WHERE n.wallet_transaction_id = m.id) GROUP BY 1
        UNION ALL SELECT to_char(issued_at AT TIME ZONE 'Asia/Kolkata', 'YYYY-MM'), 0, 0, 0, 0, COUNT(*), SUM(total), SUM(gst), 0, 0, 0 FROM debit_notes
            WHERE cpo_id = ? AND issued_at >= ? AND issued_at < ? GROUP BY 1
        UNION ALL SELECT to_char(issued_at AT TIME ZONE 'Asia/Kolkata', 'YYYY-MM'), 0, 0, 0, 0, 0, 0, 0, COUNT(*), SUM(total), SUM(gst) FROM credit_notes
            WHERE cpo_id = ? AND issued_at >= ? AND issued_at < ? GROUP BY 1`,
		cpoID, period.Start, period.End, cpoID, period.Start, period.End, cpoID, period.Start, period.End, cpoID, period.Start, period.End, cpoID, period.Start, period.End).Scan(&rows).Error; err != nil {
		return fmt.Errorf("add up gst: %w", err)
	}
	all, back := decimal.Zero, decimal.Zero
	for _, row := range rows {
		sum := months[row.Month]
		sum.invoices += row.Invoices
		sum.total, sum.gst, sum.extra = sum.total.Add(row.Total), sum.gst.Add(row.GST), sum.extra.Add(row.Extra)
		sum.notes += row.Notes
		sum.noteTotal, sum.noteGST = sum.noteTotal.Add(row.NoteTotal), sum.noteGST.Add(row.NoteGST)
		sum.credits += row.Credits
		sum.creditTotal, sum.creditGST = sum.creditTotal.Add(row.CreditTotal), sum.creditGST.Add(row.CreditGST)
		all, back = all.Add(row.GST).Add(row.NoteGST), back.Add(row.CreditGST)
	}
	for _, key := range keys {
		sum := months[key]
		result.GSTByMonth = append(result.GSTByMonth, GSTMonth{Month: key, Invoices: sum.invoices, Total: money(sum.total), Taxable: money(sum.total.Sub(sum.gst)),
			GST: money(sum.gst), LateExtraGST: money(sum.extra),
			DebitNotes: sum.notes, DebitNoteTotal: money(sum.noteTotal), DebitNoteTaxable: money(sum.noteTotal.Sub(sum.noteGST)), DebitNoteGST: money(sum.noteGST),
			CreditNotes: sum.credits, CreditNoteTotal: money(sum.creditTotal), CreditNoteTaxable: money(sum.creditTotal.Sub(sum.creditGST)), CreditNoteGST: money(sum.creditGST)})
	}
	result.GSTInvoiced, result.GSTGivenBack = money(all), money(back)
	// Bills of the range whose invoice is not made yet: why GST invoiced can
	// be less than GST earned.
	if err := database.Raw(`WITH `+moneySQL+` SELECT COUNT(*) FROM money_rows m WHERE NOT m.late_extra
            AND NOT EXISTS (SELECT 1 FROM charging_session_invoices v WHERE v.session_id = m.session_id)
            AND NOT EXISTS (SELECT 1 FROM cow_roaming_booking_invoices v WHERE v.cpo_id = ? AND v.booking_id = m.booking_id)`,
		cpoID, period.Start, period.End, cpoID).Row().Scan(&result.BillsNoInvoice); err != nil {
		return fmt.Errorf("count bills without an invoice: %w", err)
	}
	return nil
}
