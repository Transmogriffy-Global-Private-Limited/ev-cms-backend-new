package cpoanalytics

import (
	"slices"
	"testing"

	"github.com/google/uuid"
)

// Every money problem the office must know of is listed with what it is and
// what to do, and leaves the list once it is over.
func TestMoneyAttentionWithPostgreSQL(t *testing.T) {
	database := openDatabase(t)
	f, other := newFixture(t, database), newFixture(t, database)
	charges := map[string]uuid.UUID{}
	for _, one := range []*fixture{other, f} {
		hub := one.hub("Hub")
		charger, away := one.charger("A", hub, "FIXED"), one.charger("Away", hub, "FIXED")
		busy := func(name string) testCharger { // one open charge per connector
			busy := one.charger(name, hub, "FIXED")
			one.runtime(busy, "ONLINE", "Charging", ist(12, 22, 9, 0))
			return busy
		}
		one.runtime(away, "ONLINE", "Available", ist(12, 22, 9, 0))
		asha := one.customer("Asha", "300", ist(11, 1, 9, 0))
		charge := func(name string, at testCharger, day int, sql string, arguments ...any) {
			id := one.charge(asha, at, ist(12, day, 9, 0), ist(12, day, 10, 0), ist(12, day, 10, 0), "7", "82.60")
			one.exec(`UPDATE charging_sessions SET meter_start_wh = 1000, meter_stop_wh = 8000 WHERE id = ?`, id)
			one.exec(`UPDATE charging_sessions SET `+sql+` WHERE id = ?`, append(arguments, id)...)
			charges[name] = id
		}
		limited := `reported_meter_stop_wh = 5001000, reported_end_time = end_time, bill_limited_reason = 'IMPOSSIBLE_READING', bill_limited_at = ?`
		charge("safe", charger, 20, limited, ist(12, 20, 10, 0))
		charge("safe, long ago", charger, 10, limited, ist(12, 10, 10, 0))
		late := `closed_by = 'AUTO_STUCK', closed_at = end_time, close_reason = 'x', late_status = 'RECONCILIATION_REQUIRED', late_meter_stop_wh = 901000, late_amount = 9000, late_completed_at = ?, updated_at = ?`
		charge("late", charger, 21, late, ist(12, 21, 12, 0), ist(12, 21, 12, 0))
		open := `status = 'ACTIVE', settlement_status = 'PENDING', settled_at = NULL, end_time = NULL, total_amount = 0, hal_transaction_id = gen_random_uuid(), last_hal_fact_at = ?`
		charge("not billed", away, 22, open, ist(12, 22, 9, 0))
		charge("running", busy("B"), 22, open, ist(12, 22, 9, 0))
		asked := `, close_requested_at = ?, close_requested_by = ?, close_request_reason = 'x'`
		charge("remembered", busy("C"), 22, open+asked, ist(12, 22, 9, 0), ist(12, 22, 9, 30), one.owner.UserID)
		charge("dropped", busy("D"), 22, open+asked+`, close_request_dropped_at = ?`, ist(12, 22, 9, 0), ist(12, 22, 9, 30), one.owner.UserID, ist(12, 22, 9, 40))
		t.Cleanup(func() {
			one.exec(`UPDATE charging_sessions SET status = 'COMPLETED', settlement_status = 'SETTLED', settled_at = now(), end_time = now(), late_status = NULL, late_meter_stop_wh = NULL, late_amount = NULL, late_completed_at = NULL WHERE cpo_id = ? AND (end_time IS NULL OR late_status IS NOT NULL)`, one.cpo)
		})
	}
	// Only the charge billed on a safe reading has no invoice, and the PDF of
	// the late one failed for good.
	f.invoiceAll(charges["safe"])
	f.exec(`UPDATE charging_session_invoices SET generation_status = 'FAILED' WHERE session_id = ?`, charges["late"])
	unrated := f.charger("Unrated", f.hub("Two"), "FIXED")
	f.exec(`UPDATE chargers SET max_power_kw = 0 WHERE id = ?`, unrated.id)
	f.exec(`UPDATE connectors SET connector_total_capacity = 0 WHERE charger_id = ?`, unrated.id)

	got, err := f.service.Overview(bg, f.owner, Query{})
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		kind, detail string
		id           uuid.UUID
	}{
		{"BILL_WAITING", "", charges["not billed"]},
		{"CLOSE_REMEMBERED", "", charges["remembered"]},
		{"CLOSE_DROPPED", "", charges["dropped"]},
		{"BILLED_ON_SAFE_READING", "Charger reported 5000.000 kWh, billed 7.000 kWh", charges["safe"]},
		{"LATE_EXTRA_NOT_TAKEN", "Late reading 900.000 kWh, billed 7.000 kWh", charges["late"]},
		{"PAPER_NOT_MADE", "", charges["safe"]},
		{"PAPER_FILE_FAILED", "", charges["late"]},
		{"CHARGER_WITHOUT_RATING", "", unrated.id},
	}
	kinds := []string{}
	for _, entry := range got.NeedsAttention {
		kinds = append(kinds, entry.Kind)
	}
	for _, one := range want {
		entry := attention(got.NeedsAttention, one.kind)
		if entry == nil || entry.Count != 1 || *entry.Items[0].ID != one.id || entry.Customer == "" || entry.NextStep == "" {
			t.Errorf("%s = %+v (all: %v)", one.kind, entry, kinds)
			continue
		}
		detail := ""
		if entry.Items[0].Detail != nil {
			detail = *entry.Items[0].Detail
		}
		equal(t, one.kind+" detail", detail, one.detail)
	}
	if !slices.Equal(kinds, []string{"BILL_WAITING", "CLOSE_REMEMBERED", "CLOSE_DROPPED", "BILLED_ON_SAFE_READING", "LATE_EXTRA_NOT_TAKEN", "PAPER_NOT_MADE", "PAPER_FILE_FAILED", "CHARGER_WITHOUT_RATING"}) {
		t.Errorf("kinds = %v", kinds)
	}
	equal(t, "waiting for a bill", got.ChargesWaitingBill, int64(1))
}
