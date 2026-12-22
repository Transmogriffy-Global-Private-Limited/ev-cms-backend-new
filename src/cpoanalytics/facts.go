package cpoanalytics

import (
	"fmt"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/walletsite"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// SiteUnknown marks old money or charges whose place was never recorded.
const SiteUnknown = "UNKNOWN"

// rateSQL reads one GST rate of a frozen tax record; 0 when it is not a
// number.
func rateSQL(record, key string) string {
	value := record + "->>'" + key + "'"
	return `CASE WHEN ` + value + ` ~ '^[0-9]{1,3}([.][0-9]+){0,1}$' THEN (` + value + `)::numeric ELSE 0 END`
}

// moneySQL is the one definition of money earned: every completed wallet
// debit for a charge or a van booking, on the day it was taken. Nothing else
// in this package adds money up from sessions or bookings. Each row is one
// debit taken apart into GST and what it paid for:
//
//   - a charge (or its late extra): charging;
//   - the bill of a van booking that charged: visit fee, and charging for
//     the rest (energy or the minimum charge);
//   - the bill of a van booking that did not charge: cancel fee (cancelled,
//     no-show or could not charge);
//   - the late extra of a van booking: charging.
//
// The charger of a booking is the one it charged on, else the van's.
//
// GST of a charge is split exactly as on its invoice (commercial.SplitGST);
// a booking uses the GST its bill recorded. MATERIALIZED and OFFSET 0 make
// PostgreSQL work the rates out once per row, not once per use (more than
// twice as fast). Arguments: cpo id, start, end.
var moneySQL = `money_rows AS MATERIALIZED (
    SELECT w.id, w.created_at, w.amount, wl.customer_id, w.session_id,
        COALESCE(s.charger_id, (SELECT bs.charger_id FROM charging_sessions bs WHERE bs.cpo_id = b.cpo_id AND bs.roaming_booking_id = b.id ORDER BY bs.start_time DESC LIMIT 1), v.charger_id) AS charger_id,
        COALESCE(w.roaming_booking_id, s.roaming_booking_id) AS booking_id,
        CASE WHEN w.roaming_booking_id IS NOT NULL THEN '` + walletsite.KindCowRoaming + `'
            ELSE COALESCE(` + walletsite.SessionKindSQL("s", "i", "c") + `, '` + SiteUnknown + `') END AS site,
        ` + walletsite.SessionHubSQL("s", "i", "c") + ` AS hub_id,
        CASE WHEN w.roaming_booking_id IS NULL
                THEN ROUND(g.base * g.cgst / 100, 2) + ROUND(g.base * g.sgst / 100, 2) + ROUND(g.base * g.igst / 100, 2)
            WHEN w.id = b.wallet_transaction_id THEN COALESCE(b.bill_gst, 0)
            ELSE w.amount - ROUND(w.amount / (1 + COALESCE(b.bill_gst_percent, 0) / 100), 2) END AS gst,
        CASE WHEN w.id = b.wallet_transaction_id AND b.bill_reason IN ('CHARGED', 'CHARGED_FAULT')
            THEN LEAST(COALESCE(v.visit_fees, 0), b.bill_base) ELSE 0 END AS visit_net,
        CASE WHEN w.id = b.wallet_transaction_id AND b.bill_reason NOT IN ('CHARGED', 'CHARGED_FAULT')
            THEN b.bill_base ELSE 0 END AS cancel_net,
        w.idempotency_key LIKE 'charging-late-completion-%' OR w.idempotency_key LIKE 'roaming-booking-late-%' AS late_extra
    FROM wallet_transactions w
    JOIN wallets wl ON wl.cpo_id = w.cpo_id AND wl.id = w.wallet_id
    LEFT JOIN charging_sessions s ON s.cpo_id = w.cpo_id AND s.id = w.session_id
    LEFT JOIN charging_start_intents i ON i.cpo_id = s.cpo_id AND i.id = s.start_intent_id
    LEFT JOIN chargers c ON c.cpo_id = s.cpo_id AND c.id = s.charger_id
    LEFT JOIN cow_roaming_bookings b ON b.cpo_id = w.cpo_id AND b.id = w.roaming_booking_id
    LEFT JOIN LATERAL (
        SELECT van.visit_fees, u.charger_id FROM cow_roaming_booking_vans van
        LEFT JOIN cow_units u ON u.cpo_id = van.cpo_id AND u.id = van.unit_id
        WHERE b.id IS NOT NULL AND van.cpo_id = b.cpo_id AND van.booking_id = b.id AND van.state IN ('ACCEPTED', 'ENDED') AND van.responded_at IS NOT NULL
        ORDER BY van.responded_at DESC, van.id DESC LIMIT 1) v ON true
    CROSS JOIN LATERAL (SELECT ` + rateSQL("s.tax_snapshot", "cgst_rate") + ` AS cgst, ` + rateSQL("s.tax_snapshot", "sgst_rate") + ` AS sgst, ` + rateSQL("s.tax_snapshot", "igst_rate") + ` AS igst OFFSET 0) r
    CROSS JOIN LATERAL (SELECT r.cgst, r.sgst, r.igst, w.amount / (1 + (r.cgst + r.sgst + r.igst) / 100) AS base OFFSET 0) g
    WHERE w.cpo_id = ? AND w.status = 'COMPLETED' AND w.transaction_type = 'DEBIT'
        AND (w.session_id IS NOT NULL OR w.roaming_booking_id IS NOT NULL)
        AND w.created_at >= ? AND w.created_at < ?)`

// chargesSQL is the one definition of a counted charge: an ended charge, on
// the day its bill was settled (a charge under a van booking: the day the
// booking was billed). Arguments: cpo id, then start and end twice.
var chargesSQL = `charge_rows AS (
    SELECT s.id, COALESCE(b.billed_at, s.settled_at) AS counted_at, s.total_kwh, s.customer_id, s.charger_id, s.connector_id, s.start_time, s.end_time,
        s.roaming_booking_id AS booking_id, COALESCE(` + walletsite.SessionKindSQL("s", "i", "c") + `, '` + SiteUnknown + `') AS site,
        ` + walletsite.SessionHubSQL("s", "i", "c") + ` AS hub_id
    FROM charging_sessions s
    LEFT JOIN charging_start_intents i ON i.cpo_id = s.cpo_id AND i.id = s.start_intent_id
    LEFT JOIN chargers c ON c.cpo_id = s.cpo_id AND c.id = s.charger_id
    LEFT JOIN cow_roaming_bookings b ON b.cpo_id = s.cpo_id AND b.id = s.roaming_booking_id
    WHERE s.cpo_id = ? AND s.status = 'COMPLETED' AND s.end_time IS NOT NULL
        AND ((s.roaming_booking_id IS NULL AND s.settled_at >= ? AND s.settled_at < ?)
            OR (s.roaming_booking_id IS NOT NULL AND b.billed_at >= ? AND b.billed_at < ?)))`

// Filter narrows money and charges. A hub filter keeps hub charges only.
type Filter struct {
	Site  string
	HubID *uuid.UUID
}

func (filter Filter) where() (string, []any) {
	conditions, arguments := []string{"true"}, []any{}
	if filter.Site != "" {
		conditions, arguments = append(conditions, "site = ?"), append(arguments, filter.Site)
	}
	if filter.HubID != nil {
		conditions, arguments = append(conditions, "site = '"+walletsite.KindHub+"' AND hub_id = ?"), append(arguments, *filter.HubID)
	}
	return strings.Join(conditions, " AND "), arguments
}

// Totals is money, energy and charges of one range. Money keeps every paisa
// as text; Total is what customers paid, GST included.
type Totals struct {
	Total        decimal.Decimal
	GST          decimal.Decimal
	Charging     decimal.Decimal
	VisitFees    decimal.Decimal
	CancelFees   decimal.Decimal
	LateExtraGST decimal.Decimal
	KWh          decimal.Decimal `gorm:"-"`
	Charges      int64           `gorm:"-"`
	MoneyRows    int64
}

const moneyColumns = `COALESCE(SUM(amount), 0) AS total, COALESCE(SUM(gst), 0) AS gst,
    COALESCE(SUM(amount - gst - visit_net - cancel_net), 0) AS charging, COALESCE(SUM(visit_net), 0) AS visit_fees,
    COALESCE(SUM(cancel_net), 0) AS cancel_fees, COALESCE(SUM(gst) FILTER (WHERE late_extra), 0) AS late_extra_gst, COUNT(*) AS money_rows`

// LoadTotals adds one CPO's money, energy and charges up over [start, end).
func LoadTotals(database *gorm.DB, cpoID uuid.UUID, start, end time.Time, filter Filter) (Totals, error) {
	where, arguments := filter.where()
	var totals Totals
	if err := database.Raw(`WITH `+moneySQL+` SELECT `+moneyColumns+` FROM money_rows WHERE `+where,
		append([]any{cpoID, start, end}, arguments...)...).Scan(&totals).Error; err != nil {
		return Totals{}, fmt.Errorf("add up money: %w", err)
	}
	var charges struct {
		KWh     decimal.Decimal `gorm:"column:kwh"`
		Charges int64
	}
	if err := database.Raw(`WITH `+chargesSQL+` SELECT COALESCE(SUM(total_kwh), 0) AS kwh, COUNT(*) AS charges FROM charge_rows WHERE `+where,
		append([]any{cpoID, start, end, start, end}, arguments...)...).Scan(&charges).Error; err != nil {
		return Totals{}, fmt.Errorf("add up charges: %w", err)
	}
	totals.KWh, totals.Charges = charges.KWh, charges.Charges
	return totals, nil
}
