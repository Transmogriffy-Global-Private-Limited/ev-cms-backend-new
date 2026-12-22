package cpoanalytics

import (
	"fmt"
	"time"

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

// AttentionItem names one of them. ID is the id of a charger, charge, ticket
// or customer (see EntityType). Name is a charger's name, or a customer's
// for staff who may view customers.
type AttentionItem struct {
	EntityType string     `json:"entity_type"`
	ID         *uuid.UUID `json:"id"`
	Name       string     `json:"name"`
	Amount     *string    `json:"amount"`
	Since      *time.Time `json:"since"`
}

const attentionItems = 5

// waitingForBill is an ended charge whose bill could not be taken (its meter
// reading is more than the charger could deliver).
const waitingForBill = `(s.roaming_booking_id IS NULL AND s.status = 'RECONCILIATION_REQUIRED' AND s.end_time IS NOT NULL AND s.settled_at IS NULL)`

type attentionKind struct {
	kind, title, customer, nextStep, entity string
	// query answers id, name, amount, since for :cpo at :now.
	query string
}

var attentionKinds = []attentionKind{
	{
		kind: "BILL_WAITING", entity: "CHARGING_SESSION", title: "Charges that ended but could not be billed",
		customer: "Nothing was taken, but the money held for the charge stays held and can't be used.",
		nextStep: "Compare the energy with the charger's own meter. The reading is more than the charger could give, so it is not billed by itself: raise a support ticket to the platform with the charge id to get it settled.",
		query: `SELECT s.id, c.charger_name AS name, s.total_amount AS amount, s.end_time AS since
            FROM charging_sessions s JOIN chargers c ON c.cpo_id = s.cpo_id AND c.id = s.charger_id
            WHERE s.cpo_id = @cpo AND ` + waitingForBill,
	},
	{
		kind: "START_NOT_CONFIRMED", entity: "CHARGER", title: "Starts we could not confirm",
		customer: "Their money stays held and they can't start another charge.",
		nextStep: "These close by themselves once our link to the chargers answers. If they are still here after an hour, raise a support ticket to the platform.",
		query: `SELECT c.id, c.charger_name AS name, NULL::numeric AS amount, i.created_at AS since
            FROM charging_start_intents i JOIN chargers c ON c.cpo_id = i.cpo_id AND c.id = i.charger_id
            WHERE i.cpo_id = @cpo AND i.materialized_session_id IS NULL AND i.status NOT IN ('REJECTED', 'EXPIRED', 'ACTUALLY_STARTED')
                AND i.command_expires_at < CAST(@now AS timestamptz) - interval '10 minutes'`,
	},
	{
		kind: "CHARGER_OFFLINE", entity: "CHARGER", title: "Chargers offline",
		customer: "They can't start a charge here.",
		nextStep: "Check the charger's power and internet. If it will stay off, set it to Under maintenance until it is fixed.",
		query: `SELECT c.id, c.charger_name AS name, NULL::numeric AS amount, COALESCE(h.observed_at, r.observed_at) AS since
            FROM chargers c JOIN hal_charger_runtime r ON r.cpo_id = c.cpo_id AND r.cms_charger_id = c.id
            LEFT JOIN LATERAL (SELECT h.observed_at FROM charger_connection_history h WHERE h.charger_id = c.id ORDER BY h.observed_at DESC, h.id DESC LIMIT 1) h ON true
            WHERE c.cpo_id = @cpo AND c.status = 'ACTIVE' AND c.deployment_mode <> 'MOBILE' AND r.connection_state = 'OFFLINE'
                AND COALESCE(h.observed_at, r.observed_at) < CAST(@now AS timestamptz) - interval '15 minutes'`,
	},
	{
		kind: "CONNECTOR_FAULTED", entity: "CHARGER", title: "Connectors reporting a fault",
		customer: "They can't charge on this connector.",
		nextStep: "Reset the charger from Operations. If the fault comes back, send a technician.",
		query: `SELECT c.id, c.charger_name || ' / ' || n.connector_number AS name, NULL::numeric AS amount, COALESCE(h.observed_at, r.observed_at) AS since
            FROM connectors n JOIN chargers c ON c.cpo_id = n.cpo_id AND c.id = n.charger_id
            JOIN hal_charger_runtime l ON l.cpo_id = c.cpo_id AND l.cms_charger_id = c.id AND l.connection_state = 'ONLINE'
            JOIN hal_connector_runtime r ON r.cpo_id = n.cpo_id AND r.cms_connector_id = n.id
            LEFT JOIN LATERAL (SELECT h.observed_at FROM connector_status_history h WHERE h.connector_id = n.id ORDER BY h.observed_at DESC, h.id DESC LIMIT 1) h ON true
            WHERE n.cpo_id = @cpo AND c.status = 'ACTIVE' AND r.ocpp_connector_status = 'Faulted'
                AND COALESCE(h.observed_at, r.observed_at) < CAST(@now AS timestamptz) - interval '15 minutes'`,
	},
	{
		kind: "REPEATED_FAILED_STARTS", entity: "CHARGER", title: "Chargers where starts keep failing",
		customer: "They were not charged and were told to try again or use another connector.",
		nextStep: "Three or more starts failed in the last 24 hours with none working since. Reset the charger from Operations and try a charge yourself; if it fails again, set it to Under maintenance.",
		query: `SELECT c.id, c.charger_name AS name, NULL::numeric AS amount, f.since FROM (
                SELECT i.charger_id, COUNT(*) AS failed, MIN(i.created_at) AS since FROM charging_start_intents i
                WHERE i.cpo_id = @cpo AND i.created_at >= CAST(@now AS timestamptz) - interval '24 hours' AND i.created_at <= CAST(@now AS timestamptz) AND ` + failedStart + `
                    AND NOT EXISTS (SELECT 1 FROM charging_start_intents ok WHERE ok.cpo_id = i.cpo_id AND ok.charger_id = i.charger_id
                        AND ok.materialized_session_id IS NOT NULL AND ok.created_at > i.created_at)
                GROUP BY 1 HAVING COUNT(*) >= 3) f
            JOIN chargers c ON c.id = f.charger_id AND c.cpo_id = @cpo WHERE c.status = 'ACTIVE'`,
	},
	{
		kind: "DISPUTE_WAITING", entity: "SUPPORT_TICKET", title: "Disputes with no reply for a day",
		customer: "They see their dispute as open with no answer.",
		nextStep: "Open the dispute, check the bill and reply. If the customer is right, credit their wallet.",
		query: `SELECT t.id, t.dispute_reason AS name, NULL::numeric AS amount, t.created_at AS since FROM support_tickets t
            WHERE t.cpo_id = @cpo AND t.channel = 'CUSTOMER_CPO' AND t.dispute_reason IS NOT NULL AND t.status IN ('OPEN', 'IN_PROGRESS')
                AND t.created_at < CAST(@now AS timestamptz) - interval '24 hours'
                AND NOT EXISTS (SELECT 1 FROM support_ticket_messages m WHERE m.ticket_id = t.id AND m.author_scope = 'CPO')`,
	},
	{
		kind: "CUSTOMER_OWES", entity: "CUSTOMER", title: "Customers who owe money",
		customer: "They can't start a new charge until they top up.",
		nextStep: "Their last charge cost more than the wallet had. The next top-up clears it. If the amount is wrong, correct the wallet.",
		query: `SELECT w.customer_id AS id, u.full_name AS name, -w.balance AS amount, d.at AS since
            FROM wallets w JOIN customers u ON u.cpo_id = w.cpo_id AND u.id = w.customer_id
            LEFT JOIN LATERAL (SELECT MAX(t.created_at) AS at FROM wallet_transactions t WHERE t.cpo_id = w.cpo_id AND t.wallet_id = w.id AND t.transaction_type = 'DEBIT' AND t.status = 'COMPLETED') d ON true
            WHERE w.cpo_id = @cpo AND w.balance < 0`,
	},
}

// loadAttention answers only the kinds that have something open.
func loadAttention(database *gorm.DB, who viewer, now time.Time) ([]Attention, error) {
	result := []Attention{}
	for _, kind := range attentionKinds {
		var rows []struct {
			ID     uuid.UUID
			Name   string
			Amount *decimal.Decimal
			Since  *time.Time
			Total  int64
		}
		if err := database.Raw(`SELECT q.*, COUNT(*) OVER () AS total FROM (`+kind.query+`) q ORDER BY q.since NULLS LAST, q.id LIMIT @limit`,
			map[string]any{"cpo": who.cpoID, "now": now, "limit": attentionItems}).Scan(&rows).Error; err != nil {
			return nil, fmt.Errorf("load attention %s: %w", kind.kind, err)
		}
		if len(rows) == 0 {
			continue
		}
		entry := Attention{Kind: kind.kind, Title: kind.title, Customer: kind.customer, NextStep: kind.nextStep, Count: rows[0].Total, Since: utc(rows[0].Since), Items: []AttentionItem{}}
		for _, row := range rows {
			id := row.ID
			item := AttentionItem{EntityType: kind.entity, ID: &id, Name: row.Name, Since: utc(row.Since)}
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
