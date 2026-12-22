package walletadjust_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/walletadjust"
	"github.com/google/uuid"
)

func (f *fixture) exec(sql string, arguments ...any) {
	f.t.Helper()
	if err := f.db.Exec(sql, arguments...).Error; err != nil {
		f.t.Fatal(err)
	}
}

// charge saves an ended hub charge at 18% GST that the customer paid; with a
// zero settled time it is not billed yet.
func (f *fixture) charge(customerID, walletID uuid.UUID, amount string, settled time.Time) uuid.UUID {
	f.t.Helper()
	hub, charger, connector, tariff, id := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	f.exec(`INSERT INTO hubs (id, cpo_id, name, address, latitude, longitude, state) VALUES (?, ?, 'Hub', '1 Test Road', 22.5, 88.3, 'West Bengal')`, hub, f.cpoID)
	f.exec(`INSERT INTO chargers (id, cpo_id, hub_id, charger_id, ocpp_identity, status, charger_name) VALUES (?, ?, ?, ?, ?, 'ACTIVE', 'A')`, charger, f.cpoID, hub, testsupport.ChargerPublicID(), "OCPP-"+charger.String())
	f.exec(`INSERT INTO connectors (id, cpo_id, charger_id, connector_number, connector_type) VALUES (?, ?, ?, 1, 'CCS2')`, connector, f.cpoID, charger)
	f.exec(`INSERT INTO tariffs (id, cpo_id, price_per_unit, assigned_to, charger_id) VALUES (?, ?, 20, 'charger', ?)`, tariff, f.cpoID, charger)
	ended := settled
	if settled.IsZero() {
		ended = time.Now().UTC()
	}
	f.exec(`INSERT INTO charging_sessions (id, cpo_id, transaction_id, customer_id, charger_id, connector_id, tariff_id, start_time, end_time, meter_start_wh, meter_stop_wh, total_kwh, total_amount,
            tariff_snapshot, tax_snapshot, status, settlement_status, settled_at)
        VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 5000, 5, ?, '{"price_per_unit":"20","billing_basis":"PER_KWH"}', '{"cgst_rate":"9","sgst_rate":"9","igst_rate":"0"}', 'COMPLETED', 'SETTLED', ?)`,
		id, f.cpoID, time.Now().UnixNano(), customerID, charger, connector, tariff, ended.Add(-time.Hour), ended, amount, ended)
	if settled.IsZero() {
		f.exec(`UPDATE charging_sessions SET status = 'RECONCILIATION_REQUIRED', settlement_status = 'RECONCILIATION_REQUIRED', settled_at = NULL WHERE id = ?`, id)
		f.t.Cleanup(func() {
			f.db.Exec(`UPDATE charging_sessions SET status = 'COMPLETED', settlement_status = 'SETTLED', settled_at = now() WHERE id = ?`, id)
		})
		return id
	}
	f.exec(`INSERT INTO wallet_transactions (cpo_id, wallet_id, session_id, amount, transaction_type, status, idempotency_key, created_at, updated_at)
        VALUES (?, ?, ?, ?, 'DEBIT', 'COMPLETED', ?, ?, ?)`, f.cpoID, walletID, id, amount, "charging-settlement-"+id.String(), settled, settled)
	return id
}

func (f *fixture) dispute(customerID uuid.UUID, column string, item uuid.UUID) *uuid.UUID {
	f.t.Helper()
	id, now := uuid.New(), time.Now().UTC()
	f.exec(`INSERT INTO support_tickets (id, cpo_id, channel, customer_id, subject, status, dispute_reason, `+column+`, created_at, updated_at)
        VALUES (?, ?, 'CUSTOMER_CPO', ?, 'Wrong amount', 'OPEN', 'WRONG_AMOUNT', ?, ?, ?)`, id, f.cpoID, customerID, item, now, now)
	return &id
}

func refund(amount string, session *uuid.UUID) walletadjust.Request {
	return walletadjust.Request{Action: "CREDIT_OFFICE", Amount: amount, ReasonCategory: "CHARGE_REFUND", Note: "Charger failed midway", ChargingSessionID: session}
}

func paper(result walletadjust.Result) string {
	if result.Adjustment.GSTPaper == nil {
		return ""
	}
	return *result.Adjustment.GSTPaper
}

// A refund names its bill, and together the refunds of a bill never exceed
// what was paid for it.
func TestRefundNamesItsBillWithPostgreSQL(t *testing.T) {
	f := newFixture(t)
	now := time.Now().UTC()
	adjust := func(request walletadjust.Request, key string) (walletadjust.Result, error) {
		return f.service.Adjust(f.ctx, f.admin, f.customer, request, key)
	}
	charge, waiting := f.charge(f.customer, f.wallet, "118.00", now), f.charge(f.customer, f.wallet, "50.00", time.Time{})
	other, otherWallet := f.newCustomer("0")
	theirs := f.charge(other, otherWallet, "118.00", now)

	missing := refund("10", nil)
	_, err := adjust(missing, "r1")
	wantError(t, "no bill", err, http.StatusBadRequest, "bill_required")
	mistake := missing
	mistake.ReasonCategory = "BILLING_MISTAKE"
	_, err = adjust(mistake, "r1")
	wantError(t, "mistake without a bill", err, http.StatusBadRequest, "bill_required")
	goodwill := credit("10", "Sorry for the wait")
	goodwill.ChargingSessionID = &charge
	_, err = adjust(goodwill, "r1")
	wantError(t, "goodwill with a bill", err, http.StatusBadRequest, "bill_not_allowed")
	_, err = adjust(refund("10", &theirs), "r1")
	wantError(t, "another customer's charge", err, http.StatusBadRequest, "invalid_bill")
	both := refund("10", &charge)
	both.RoamingBookingID = &charge
	_, err = adjust(both, "r1")
	wantError(t, "two bills", err, http.StatusBadRequest, "invalid_bill")
	_, err = adjust(refund("10", &waiting), "r1")
	wantError(t, "charge without a bill", err, http.StatusConflict, "bill_not_ready")
	_, err = adjust(refund("118.01", &charge), "r1")
	wantError(t, "more than paid", err, http.StatusConflict, "refund_exceeds_paid")
	if f.balance(f.wallet) != "100.00" {
		t.Fatalf("balance = %s after refusals", f.balance(f.wallet))
	}

	first, err := adjust(refund("100", &charge), "r1")
	if err != nil || paper(first) != "CREDIT_NOTE" || first.Adjustment.GSTMessage == "" || first.Adjustment.ChargingSessionID == nil || *first.Adjustment.ChargingSessionID != charge || first.WalletBalance != "200.00" {
		t.Fatalf("part refund = %+v %v", first, err)
	}
	if again, err := adjust(refund("100", &charge), "r1"); err != nil || !again.Replayed || again.Adjustment.ID != first.Adjustment.ID || paper(again) != "CREDIT_NOTE" {
		t.Fatalf("replay = %+v %v", again, err)
	}
	second := f.charge(f.customer, f.wallet, "118.00", now)
	_, err = adjust(refund("100", &second), "r1")
	wantError(t, "same key, another charge", err, http.StatusConflict, "idempotency_conflict")
	_, err = adjust(refund("18.01", &charge), "r2")
	wantError(t, "second refund over the limit", err, http.StatusConflict, "refund_exceeds_paid")
	var refused *auth.APIError
	if !errors.As(err, &refused) || !strings.Contains(refused.Message, "At most 18.00") {
		t.Fatalf("limit message = %+v", refused)
	}
	// Money taken for a billing mistake gets a debit note and can go back too.
	taken := walletadjust.Request{Action: "CORRECTION", Direction: "DEBIT", Amount: "20", ReasonCategory: "BILLING_MISTAKE", Note: "Refunded too much", ChargingSessionID: &charge}
	if result, err := adjust(taken, "r3"); err != nil || paper(result) != "DEBIT_NOTE" {
		t.Fatalf("correction = %+v %v", result, err)
	}
	if result, err := adjust(refund("38", &charge), "r4"); err != nil || paper(result) != "CREDIT_NOTE" || result.WalletBalance != "218.00" {
		t.Fatalf("rest = %+v %v", result, err)
	}
	// Goodwill has no limit and no paper.
	if result, err := adjust(credit("500", "Sorry for the wait"), "r5"); err != nil || paper(result) != "" || result.Adjustment.GSTMessage != "" {
		t.Fatalf("goodwill = %+v %v", result, err)
	}
}

// The linked dispute names the bill, so staff need not pick it again.
func TestRefundTakesTheBillOfItsDisputeWithPostgreSQL(t *testing.T) {
	f := newFixture(t)
	now := time.Now().UTC()
	first, second := f.charge(f.customer, f.wallet, "118.00", now), f.charge(f.customer, f.wallet, "118.00", now)
	var row uuid.UUID
	if err := f.db.Raw(`SELECT id FROM wallet_transactions WHERE session_id = ?`, second).Row().Scan(&row); err != nil {
		t.Fatal(err)
	}
	request := refund("10", nil)
	for _, c := range []struct {
		key    string
		ticket *uuid.UUID
		want   uuid.UUID
	}{{"charge", f.dispute(f.customer, "charging_session_id", first), first}, {"wallet row", f.dispute(f.customer, "wallet_transaction_id", row), second}} {
		request.SupportTicketID = c.ticket
		result, err := f.service.Adjust(f.ctx, f.admin, f.customer, request, c.key)
		if err != nil || result.Adjustment.ChargingSessionID == nil || *result.Adjustment.ChargingSessionID != c.want {
			t.Fatalf("dispute about a %s = %+v %v", c.key, result, err)
		}
		if again, err := f.service.Adjust(f.ctx, f.admin, f.customer, request, c.key); err != nil || !again.Replayed {
			t.Fatalf("replay = %+v %v", again, err)
		}
	}
	request.ChargingSessionID = &first // the last dispute is about the second charge
	_, err := f.service.Adjust(f.ctx, f.admin, f.customer, request, "other")
	wantError(t, "dispute about another charge", err, http.StatusBadRequest, "dispute_other_bill")

	goodwill, err := f.service.Adjust(f.ctx, f.admin, f.customer, credit("5", "Sorry for the wait"), "goodwill")
	if err != nil {
		t.Fatal(err)
	}
	request = refund("5", nil)
	request.SupportTicketID = f.dispute(f.customer, "wallet_transaction_id", goodwill.Adjustment.WalletTransactionID)
	_, err = f.service.Adjust(f.ctx, f.admin, f.customer, request, "no bill")
	wantError(t, "dispute about no bill", err, http.StatusBadRequest, "bill_required")
}

// After 30 November following the bill's financial year the money still goes
// back, without a credit note.
func TestLateRefundGetsNoCreditNoteWithPostgreSQL(t *testing.T) {
	f := newFixture(t)
	now := time.Now().UTC()
	old := f.charge(f.customer, f.wallet, "118.00", now.AddDate(-2, 0, 0))
	result, err := f.service.Adjust(f.ctx, f.admin, f.customer, refund("118", &old), "late")
	if err != nil || paper(result) != "TOO_LATE" || !strings.Contains(result.Adjustment.GSTMessage, "30 November") || result.WalletBalance != "218.00" {
		t.Fatalf("late refund = %+v %v", result, err)
	}
}
