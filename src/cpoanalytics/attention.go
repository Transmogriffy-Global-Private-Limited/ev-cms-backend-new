package cpoanalytics

import (
	"fmt"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/invoice"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Attention is one kind of problem open now. Customer says what the customer
// sees meanwhile, NextStep what the office does. Items are the oldest few;
// Count is all of them.
type Attention struct {
	Kind     string          `json:"kind"`
	Title    string          `json:"title"`
	Count    int64           `json:"count"`
	Since    *time.Time      `json:"since"`
	Customer string          `json:"customer_sees"`
	NextStep string          `json:"next_step"`
	Items    []AttentionItem `json:"items"`
}

// AttentionItem names one of them. ID is the id of a charger, charge, van
// booking, ticket or customer (see EntityType). Name is a charger's name, or a customer's
// for staff who may view customers. Detail is one line that explains it, for
// the kinds that need one.
type AttentionItem struct {
	EntityType string     `json:"entity_type"`
	ID         *uuid.UUID `json:"id"`
	Name       string     `json:"name"`
	Amount     *string    `json:"amount"`
	Since      *time.Time `json:"since"`
	Detail     *string    `json:"detail"`
}

const attentionItems = 5

// notBilledYet lists the charges (s, at charger c) of @cpo that are over but
// have no bill at @now: the end was recorded and the bill failed, or the
// charger shows no charge (or is away) for longer than the automatic close
// needs. Both are tried again by themselves every minute.
const notBilledYet = `charging_sessions s JOIN chargers c ON c.cpo_id = s.cpo_id AND c.id = s.charger_id
    LEFT JOIN hal_charger_runtime r ON r.cpo_id = s.cpo_id AND r.cms_charger_id = s.charger_id
    LEFT JOIN hal_connector_runtime k ON k.cpo_id = s.cpo_id AND k.cms_connector_id = s.connector_id
    LEFT JOIN settings st ON st.cpo_id = s.cpo_id
    WHERE s.cpo_id = @cpo AND s.settled_at IS NULL AND (
        (s.roaming_booking_id IS NULL AND s.status = 'RECONCILIATION_REQUIRED' AND s.end_time < CAST(@now AS timestamptz) - interval '10 minutes')
        OR (s.end_time IS NULL AND s.hal_transaction_id IS NOT NULL
            AND GREATEST(s.start_time, s.last_hal_fact_at, r.observed_at, k.observed_at) < CAST(@now AS timestamptz) - make_interval(mins => COALESCE(st.stuck_session_timeout_minutes, 30) + 15)
            AND (r.connection_state IS DISTINCT FROM 'ONLINE' OR COALESCE(k.ocpp_connector_status, '') NOT IN ('Charging', 'SuspendedEV', 'SuspendedEVSE', 'Preparing', ''))))`

// recentDays is how long something already settled but worth a look stays in
// the list.
const recentDays = `interval '7 days'`

type attentionKind struct {
	kind, title, customer, nextStep, entity string
	// query answers id, name, amount, since, detail for :cpo at :now, and
	// entity when its rows are not all of the kind's entity.
	query string
	// off: the CPO turned this alert off.
	off bool
}

// lastHours says "24 hours" or "hour" after "the last".
func lastHours(hours int) string {
	if hours == 1 {
		return "hour"
	}
	return fmt.Sprintf("%d hours", hours)
}

// noReplyFor names the wait of the dispute alert.
func noReplyFor(hours int) string {
	switch {
	case hours == 1:
		return "an hour"
	case hours == 24:
		return "a day"
	case hours%24 == 0:
		return fmt.Sprintf("%d days", hours/24)
	}
	return fmt.Sprintf("%d hours", hours)
}

// attentionKinds lists every alert, with the CPO's own limits in the five it
// may change (alert_settings.go).
func attentionKinds(limits models.CPOAlertSettings) []attentionKind {
	return []attentionKind{
		{
			kind: "BILL_WAITING", entity: "CHARGING_SESSION", title: "Billing failed, being retried",
			customer: "The money held for the charge stays held, and they can't start another charge.",
			nextStep: "The charge is over but its bill could not be made. It is tried again every minute, so do nothing in the first hour. If it is still here after that, close the charge yourself; if that fails too, raise a support ticket to the platform with the charge id.",
			query: `SELECT s.id, c.charger_name AS name, NULLIF(s.total_amount, 0) AS amount, COALESCE(s.end_time, s.last_hal_fact_at, s.start_time) AS since, NULL::text AS detail
            FROM ` + notBilledYet,
		},
		{
			kind: "CLOSE_REMEMBERED", entity: "CHARGING_SESSION", title: "Closes waiting for the charger",
			customer: "Their charge still shows as running and the money stays held.",
			nextStep: "Someone closed these charges while our link to the charger was down. The close is saved and finishes by itself, billed on the last good reading. Nothing to do.",
			query: `SELECT s.id, c.charger_name AS name, NULL::numeric AS amount, s.close_requested_at AS since, NULL::text AS detail
            FROM charging_sessions s JOIN chargers c ON c.cpo_id = s.cpo_id AND c.id = s.charger_id
            WHERE s.cpo_id = @cpo AND s.end_time IS NULL AND s.close_requested_at IS NOT NULL AND s.close_request_dropped_at IS NULL`,
		},
		{
			kind: "CLOSE_DROPPED", entity: "CHARGING_SESSION", title: "Still charging after a close",
			customer: "Their charge goes on as normal and is billed at its real end.",
			nextStep: "Someone closed these charges while our link to the charger was down, but the car was still charging when it came back, so it was not cut off. If it should stop, close it again.",
			query: `SELECT s.id, c.charger_name AS name, NULL::numeric AS amount, s.close_request_dropped_at AS since, NULL::text AS detail
            FROM charging_sessions s JOIN chargers c ON c.cpo_id = s.cpo_id AND c.id = s.charger_id
            WHERE s.cpo_id = @cpo AND s.end_time IS NULL AND s.close_request_dropped_at IS NOT NULL`,
		},
		{
			kind: "BILLED_ON_SAFE_READING", entity: "CHARGING_SESSION", title: "Billed on a safe reading",
			customer: "They were billed for the safe amount only, and the rest of the held money is free.",
			nextStep: "The charger reported more energy than it could give, so the bill uses its last believable reading. First check the charger's saved power rating: if it is too low, correct it, so the next charge is billed right. If the rating is right, have the meter checked. If the customer still paid too much, credit their wallet. A charge leaves this list after 7 days.",
			query: `SELECT s.id, c.charger_name AS name, s.total_amount AS amount, s.bill_limited_at AS since,
                'Charger reported ' || ROUND((s.reported_meter_stop_wh - s.meter_start_wh) / 1000.0, 3) || ' kWh, billed ' || ROUND((s.meter_stop_wh - s.meter_start_wh) / 1000.0, 3) || ' kWh' AS detail
            FROM charging_sessions s JOIN chargers c ON c.cpo_id = s.cpo_id AND c.id = s.charger_id
            WHERE s.cpo_id = @cpo AND s.bill_limited_at > CAST(@now AS timestamptz) - ` + recentDays,
		},
		{
			kind: "LATE_EXTRA_NOT_TAKEN", entity: "CHARGING_SESSION", title: "Late readings that were not billed",
			customer: "They paid the first bill only. Nothing more was taken.",
			nextStep: "After the bill was made, the charger sent a final reading that is more than it could give, so the extra shown here was not taken. Check the charger's saved power rating and its meter. If the customer really got the energy, correct their wallet. A charge leaves this list after 7 days.",
			query: `SELECT s.id, c.charger_name AS name, s.late_amount AS amount, s.late_completed_at AS since,
                'Late reading ' || ROUND((s.late_meter_stop_wh - s.meter_start_wh) / 1000.0, 3) || ' kWh, billed ' || ROUND((s.meter_stop_wh - s.meter_start_wh) / 1000.0, 3) || ' kWh' AS detail
            FROM charging_sessions s JOIN chargers c ON c.cpo_id = s.cpo_id AND c.id = s.charger_id
            WHERE s.cpo_id = @cpo AND s.roaming_booking_id IS NULL AND s.late_status = 'RECONCILIATION_REQUIRED' AND s.settled_at IS NOT NULL
                AND s.updated_at > CAST(@now AS timestamptz) - ` + recentDays,
		},
		{
			kind: "PAPER_NOT_MADE", entity: "CHARGING_SESSION", title: "Invoices that could not be made",
			customer: "They paid as normal. In the app their invoice shows as being prepared.",
			nextStep: "The bill is paid but its invoice or note could not be made. It is tried again by itself every few seconds. The usual cause is the invoice logo: upload it again in Settings. If this is still here an hour later, raise a support ticket to the platform with the id.",
			query: `SELECT s.id, c.charger_name AS name, s.total_amount AS amount, COALESCE(s.settled_at, s.end_time) AS since, NULL::text AS detail, 'CHARGING_SESSION' AS entity
            FROM charging_sessions s JOIN chargers c ON c.cpo_id = s.cpo_id AND c.id = s.charger_id
            WHERE s.cpo_id = @cpo AND s.status = 'COMPLETED' AND s.settlement_status = 'SETTLED' AND s.roaming_booking_id IS NULL
                AND COALESCE(s.settled_at, s.end_time) < CAST(@now AS timestamptz) - interval '10 minutes'
                AND NOT EXISTS (SELECT 1 FROM charging_session_invoices i WHERE i.session_id = s.id)
            UNION ALL SELECT b.id, z.name, b.bill_total, b.billed_at, NULL::text, 'VAN_BOOKING'
            FROM cow_roaming_bookings b JOIN cow_zones z ON z.cpo_id = b.cpo_id AND z.id = b.zone_id
            WHERE b.cpo_id = @cpo AND b.bill_status = 'BILLED' AND b.billed_at < CAST(@now AS timestamptz) - interval '10 minutes'
                AND NOT EXISTS (SELECT 1 FROM cow_roaming_booking_invoices i WHERE i.cpo_id = b.cpo_id AND i.booking_id = b.id)
            UNION ALL SELECT COALESCE(w.roaming_booking_id, w.session_id), 'Debit note', w.amount, w.created_at, NULL::text,
                CASE WHEN w.roaming_booking_id IS NULL THEN 'CHARGING_SESSION' ELSE 'VAN_BOOKING' END
            FROM (` + invoice.DebitNoteRowsSQL + `) w WHERE w.cpo_id = @cpo AND w.created_at < CAST(@now AS timestamptz) - interval '10 minutes'
                AND NOT EXISTS (SELECT 1 FROM debit_notes n WHERE n.wallet_transaction_id = w.id)
            UNION ALL SELECT COALESCE(w.roaming_booking_id, w.session_id), 'Credit note', w.amount, w.created_at, NULL::text,
                CASE WHEN w.roaming_booking_id IS NULL THEN 'CHARGING_SESSION' ELSE 'VAN_BOOKING' END
            FROM (` + invoice.CreditNoteRowsSQL + `) w WHERE w.cpo_id = @cpo AND w.created_at < CAST(@now AS timestamptz) - interval '10 minutes'
                AND NOT EXISTS (SELECT 1 FROM credit_notes n WHERE n.wallet_transaction_id = w.id)`,
		},
		{
			kind: "PAPER_FILE_FAILED", entity: "CHARGING_SESSION", title: "Invoice files that keep failing",
			customer: "They paid as normal, but their invoice shows as unavailable and was not emailed.",
			nextStep: "The invoice has its number, but its PDF failed 8 times. It is tried again once a day, and the email goes out when it works. If a customer needs it now, raise a support ticket to the platform with the number shown here.",
			query: `SELECT i.session_id AS id, i.invoice_number AS name, NULL::numeric AS amount, i.issued_at AS since, NULL::text AS detail, 'CHARGING_SESSION' AS entity
            FROM charging_session_invoices i WHERE i.cpo_id = @cpo AND i.generation_status = 'FAILED'
            UNION ALL SELECT i.booking_id, i.invoice_number, NULL::numeric, i.issued_at, NULL::text, 'VAN_BOOKING'
            FROM cow_roaming_booking_invoices i WHERE i.cpo_id = @cpo AND i.generation_status = 'FAILED'
            UNION ALL SELECT COALESCE(b.booking_id, i.session_id), n.note_number, NULL::numeric, n.issued_at, NULL::text,
                CASE WHEN b.id IS NULL THEN 'CHARGING_SESSION' ELSE 'VAN_BOOKING' END
            FROM debit_notes n LEFT JOIN charging_session_invoices i ON i.id = n.session_invoice_id
            LEFT JOIN cow_roaming_booking_invoices b ON b.id = n.booking_invoice_id
            WHERE n.cpo_id = @cpo AND n.generation_status = 'FAILED'
            UNION ALL SELECT COALESCE(b.booking_id, i.session_id), n.note_number, NULL::numeric, n.issued_at, NULL::text,
                CASE WHEN b.id IS NULL THEN 'CHARGING_SESSION' ELSE 'VAN_BOOKING' END
            FROM credit_notes n LEFT JOIN charging_session_invoices i ON i.id = n.session_invoice_id
            LEFT JOIN cow_roaming_booking_invoices b ON b.id = n.booking_invoice_id
            WHERE n.cpo_id = @cpo AND n.generation_status = 'FAILED'`,
		},
		{
			kind: "START_NOT_CONFIRMED", entity: "CHARGER", title: "Starts we could not confirm",
			customer: "Their money stays held and they can't start another charge.",
			nextStep: "These close by themselves once our link to the chargers answers. If they are still here after an hour, raise a support ticket to the platform.",
			query: `SELECT c.id, c.charger_name AS name, NULL::numeric AS amount, i.created_at AS since, NULL::text AS detail
            FROM charging_start_intents i JOIN chargers c ON c.cpo_id = i.cpo_id AND c.id = i.charger_id
            WHERE i.cpo_id = @cpo AND i.materialized_session_id IS NULL AND i.status NOT IN ('REJECTED', 'EXPIRED', 'ACTUALLY_STARTED')
                AND i.command_expires_at < CAST(@now AS timestamptz) - interval '10 minutes'`,
		},
		{
			kind: "CHARGER_OFFLINE", off: !limits.ChargerOfflineEnabled, entity: "CHARGER", title: "Chargers offline",
			customer: "They can't start a charge here.",
			nextStep: "Check the charger's power and internet. If it will stay off, set it to Under maintenance until it is fixed.",
			query: `SELECT c.id, c.charger_name AS name, NULL::numeric AS amount, COALESCE(h.observed_at, r.observed_at) AS since, NULL::text AS detail
            FROM chargers c JOIN hal_charger_runtime r ON r.cpo_id = c.cpo_id AND r.cms_charger_id = c.id
            LEFT JOIN LATERAL (SELECT h.observed_at FROM charger_connection_history h WHERE h.charger_id = c.id ORDER BY h.observed_at DESC, h.id DESC LIMIT 1) h ON true
            WHERE c.cpo_id = @cpo AND c.status = 'ACTIVE' AND c.deployment_mode <> 'MOBILE' AND r.connection_state = 'OFFLINE'
                AND COALESCE(h.observed_at, r.observed_at) < CAST(@now AS timestamptz) - make_interval(mins => @offline_minutes)`,
		},
		{
			// Shown for an hour after the last switch that reached the limit, so it
			// does not come and go. It only tells the office: the charger is let in
			// every time.
			kind: "CHARGER_SWITCHING", off: !limits.ChargerSwitchingEnabled, entity: "CHARGER", title: "Chargers that keep reconnecting",
			customer: "They can still charge here, but a start or stop may need a second try.",
			nextStep: fmt.Sprintf("These chargers connected again %d or more times within %d minutes while their older connection was still open. They are not blocked. First check that no other charger was given the same connection address; if one was, correct it there. If not, check this charger's SIM, router and signal. If the network is fine too, someone else may have the address: set this charger to Inactive, change its serial number and add it again, which gives it a new address.", limits.ChargerSwitchingCount, limits.ChargerSwitchingWithinMinutes),
			query: `SELECT c.id, c.charger_name AS name, NULL::numeric AS amount, w.since, w.switches || ' reconnects in the last hour' AS detail FROM (
                SELECT x.charger_id, MIN(x.first_at) FILTER (WHERE x.reached) AS since, COUNT(*) FILTER (WHERE x.at > CAST(@now AS timestamptz) - interval '1 hour') AS switches
                FROM (SELECT y.*, y.first_at >= y.at - make_interval(mins => @switching_minutes) AND y.at > CAST(@now AS timestamptz) - interval '1 hour' AS reached
                    FROM (SELECT h.charger_id, h.observed_at AS at, LAG(h.observed_at, @switching_count - 1) OVER (PARTITION BY h.charger_id ORDER BY h.observed_at, h.id) AS first_at
                        FROM charger_connection_history h WHERE h.cpo_id = @cpo AND h.replaced_open_connection
                            AND h.observed_at > CAST(@now AS timestamptz) - interval '1 hour' - make_interval(mins => @switching_minutes) AND h.observed_at <= CAST(@now AS timestamptz)) y) x
                GROUP BY 1 HAVING BOOL_OR(x.reached)) w
            JOIN chargers c ON c.id = w.charger_id AND c.cpo_id = @cpo WHERE c.status = 'ACTIVE'`,
		},
		{
			kind: "CONNECTOR_FAULTED", off: !limits.ConnectorFaultEnabled, entity: "CHARGER", title: "Connectors reporting a fault",
			customer: "They can't charge on this connector.",
			nextStep: "Reset the charger from Operations. If the fault comes back, send a technician.",
			query: `SELECT c.id, c.charger_name || ' / ' || n.connector_number AS name, NULL::numeric AS amount, COALESCE(h.observed_at, r.observed_at) AS since, NULL::text AS detail
            FROM connectors n JOIN chargers c ON c.cpo_id = n.cpo_id AND c.id = n.charger_id
            JOIN hal_charger_runtime l ON l.cpo_id = c.cpo_id AND l.cms_charger_id = c.id AND l.connection_state = 'ONLINE'
            JOIN hal_connector_runtime r ON r.cpo_id = n.cpo_id AND r.cms_connector_id = n.id
            LEFT JOIN LATERAL (SELECT h.observed_at FROM connector_status_history h WHERE h.connector_id = n.id ORDER BY h.observed_at DESC, h.id DESC LIMIT 1) h ON true
            WHERE n.cpo_id = @cpo AND c.status = 'ACTIVE' AND r.ocpp_connector_status = 'Faulted'
                AND COALESCE(h.observed_at, r.observed_at) < CAST(@now AS timestamptz) - make_interval(mins => @fault_minutes)`,
		},
		{
			kind: "REPEATED_FAILED_STARTS", off: !limits.FailedStartsEnabled, entity: "CHARGER", title: "Chargers where starts keep failing",
			customer: "They were not charged and were told to try again or use another connector.",
			nextStep: fmt.Sprintf("%d or more starts failed in the last %s with none working since. Reset the charger from Operations and try a charge yourself; if it fails again, set it to Under maintenance.", limits.FailedStartsCount, lastHours(limits.FailedStartsWithinHours)),
			query: `SELECT c.id, c.charger_name AS name, NULL::numeric AS amount, f.since, NULL::text AS detail FROM (
                SELECT i.charger_id, COUNT(*) AS failed, MIN(i.created_at) AS since FROM charging_start_intents i
                WHERE i.cpo_id = @cpo AND i.created_at >= CAST(@now AS timestamptz) - make_interval(hours => @failed_hours) AND i.created_at <= CAST(@now AS timestamptz) AND ` + failedStart + `
                    AND NOT EXISTS (SELECT 1 FROM charging_start_intents ok WHERE ok.cpo_id = i.cpo_id AND ok.charger_id = i.charger_id
                        AND ok.materialized_session_id IS NOT NULL AND ok.created_at > i.created_at)
                GROUP BY 1 HAVING COUNT(*) >= @failed_count) f
            JOIN chargers c ON c.id = f.charger_id AND c.cpo_id = @cpo WHERE c.status = 'ACTIVE'`,
		},
		{
			kind: "CHARGER_WITHOUT_RATING", entity: "CHARGER", title: "Chargers with no power rating",
			customer: "Nothing now. But if this charger ever sends a wrong meter reading, they are billed for it.",
			nextStep: "Fill in the charger's maximum power (kW), or its connectors'. Without it we can't tell a wrong meter reading from a real one.",
			query: `SELECT DISTINCT c.id, c.charger_name AS name, NULL::numeric AS amount, c.created_at AS since, NULL::text AS detail
            FROM chargers c JOIN connectors n ON n.cpo_id = c.cpo_id AND n.charger_id = c.id
            WHERE c.cpo_id = @cpo AND c.status = 'ACTIVE' AND c.max_power_kw <= 0 AND n.connector_total_capacity <= 0`,
		},
		{
			kind: "DISPUTE_WAITING", off: !limits.DisputeWaitingEnabled, entity: "SUPPORT_TICKET", title: "Disputes with no reply for " + noReplyFor(limits.DisputeWaitingAfterHours),
			customer: "They see their dispute as open with no answer.",
			nextStep: "Open the dispute, check the bill and reply. If the customer is right, credit their wallet.",
			query: `SELECT t.id, t.dispute_reason AS name, NULL::numeric AS amount, t.created_at AS since, NULL::text AS detail FROM support_tickets t
            WHERE t.cpo_id = @cpo AND t.channel = 'CUSTOMER_CPO' AND t.dispute_reason IS NOT NULL AND t.status IN ('OPEN', 'IN_PROGRESS')
                AND t.created_at < CAST(@now AS timestamptz) - make_interval(hours => @dispute_hours)
                AND NOT EXISTS (SELECT 1 FROM support_ticket_messages m WHERE m.ticket_id = t.id AND m.author_scope = 'CPO')`,
		},
		{
			kind: "CUSTOMER_OWES", entity: "CUSTOMER", title: "Customers who owe money",
			customer: "They can't start a new charge until they top up.",
			nextStep: "Their last charge cost more than the wallet had. The next top-up clears it. If the amount is wrong, correct the wallet.",
			query: `SELECT w.customer_id AS id, u.full_name AS name, -w.balance AS amount, d.at AS since, NULL::text AS detail
            FROM wallets w JOIN customers u ON u.cpo_id = w.cpo_id AND u.id = w.customer_id
            LEFT JOIN LATERAL (SELECT MAX(t.created_at) AS at FROM wallet_transactions t WHERE t.cpo_id = w.cpo_id AND t.wallet_id = w.id AND t.transaction_type = 'DEBIT' AND t.status = 'COMPLETED') d ON true
            WHERE w.cpo_id = @cpo AND w.balance < 0`,
		},
	}
}

// loadAttention answers only the kinds that are on and have something open.
func loadAttention(database *gorm.DB, who viewer, now time.Time) ([]Attention, error) {
	limits, _, err := loadAlertSettings(database, who.cpoID)
	if err != nil {
		return nil, err
	}
	values := attentionValues(who.cpoID, now, limits)
	result := []Attention{}
	for _, kind := range attentionKinds(limits) {
		if kind.off {
			continue
		}
		var rows []struct {
			ID     uuid.UUID
			Name   string
			Amount *decimal.Decimal
			Since  *time.Time
			Detail *string
			Entity string
			Total  int64
		}
		if err := database.Raw(`SELECT q.*, COUNT(*) OVER () AS total FROM (`+kind.query+`) q ORDER BY q.since NULLS LAST, q.id LIMIT @limit`,
			values).Scan(&rows).Error; err != nil {
			return nil, fmt.Errorf("load attention %s: %w", kind.kind, err)
		}
		if len(rows) == 0 {
			continue
		}
		entry := Attention{Kind: kind.kind, Title: kind.title, Customer: kind.customer, NextStep: kind.nextStep, Count: rows[0].Total, Since: utc(rows[0].Since), Items: []AttentionItem{}}
		for _, row := range rows {
			id := row.ID
			item := AttentionItem{EntityType: kind.entity, ID: &id, Name: row.Name, Since: utc(row.Since), Detail: row.Detail}
			if row.Entity != "" {
				item.EntityType = row.Entity
			}
			if kind.entity == "CUSTOMER" && !who.names {
				item.ID, item.Name = nil, ""
			}
			if row.Amount != nil {
				amount := money(*row.Amount)
				item.Amount = &amount
			}
			entry.Items = append(entry.Items, item)
		}
		result = append(result, entry)
	}
	return result, nil
}

// Problem is one kind of problem open now, with every record it has. The office
// checker (src/office) reads it; the attention list on the page shows only the
// oldest few.
type Problem struct {
	Kind, Title, NextStep string
	Items                 []ProblemItem
}

type ProblemItem struct {
	EntityType string
	ID         uuid.UUID
	Name       string
	Since      *time.Time
}

// OpenProblems lists every open problem of a CPO that its alert settings leave
// on. It checks no permission: the caller decides who is told.
func OpenProblems(database *gorm.DB, cpoID uuid.UUID, now time.Time) ([]Problem, error) {
	limits, _, err := loadAlertSettings(database, cpoID)
	if err != nil {
		return nil, err
	}
	values := attentionValues(cpoID, now, limits)
	problems := []Problem{}
	for _, kind := range attentionKinds(limits) {
		if kind.off {
			continue
		}
		var rows []struct {
			ID     uuid.UUID
			Name   string
			Since  *time.Time
			Entity string
		}
		if err := database.Raw(`SELECT q.* FROM (`+kind.query+`) q ORDER BY q.since NULLS LAST, q.id`, values).Scan(&rows).Error; err != nil {
			return nil, fmt.Errorf("load problems %s: %w", kind.kind, err)
		}
		if len(rows) == 0 {
			continue
		}
		problem := Problem{Kind: kind.kind, Title: kind.title, NextStep: kind.nextStep}
		for _, row := range rows {
			item := ProblemItem{EntityType: kind.entity, ID: row.ID, Name: row.Name, Since: row.Since}
			if row.Entity != "" {
				item.EntityType = row.Entity
			}
			problem.Items = append(problem.Items, item)
		}
		problems = append(problems, problem)
	}
	return problems, nil
}

func attentionValues(cpoID uuid.UUID, now time.Time, limits models.CPOAlertSettings) map[string]any {
	return map[string]any{"cpo": cpoID, "now": now, "limit": attentionItems,
		"switching_count": limits.ChargerSwitchingCount, "switching_minutes": limits.ChargerSwitchingWithinMinutes,
		"offline_minutes": limits.ChargerOfflineAfterMinutes, "fault_minutes": limits.ConnectorFaultAfterMinutes,
		"failed_count": limits.FailedStartsCount, "failed_hours": limits.FailedStartsWithinHours, "dispute_hours": limits.DisputeWaitingAfterHours}
}
