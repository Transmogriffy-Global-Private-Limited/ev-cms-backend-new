package cpoanalytics

import (
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func (f *fixture) runtime(charger testCharger, state, connector string, at time.Time) {
	f.t.Helper()
	f.exec(`INSERT INTO hal_charger_runtime (cms_charger_id, cpo_id, connection_state, connection_generation, connection_sequence, observed_at) VALUES (?, ?, ?, 1, 1, ?)`, charger.id, f.cpo, state, at)
	f.exec(`INSERT INTO hal_connector_runtime (cms_connector_id, cms_charger_id, cpo_id, ocpp_connector_status, connector_status_sequence, observed_at) VALUES (?, ?, ?, ?, 1, ?)`, charger.connector, charger.id, f.cpo, connector, at)
}

func (f *fixture) ticket(c testCustomer, dispute *string, session *uuid.UUID, at time.Time, reply time.Duration) uuid.UUID {
	f.t.Helper()
	id := uuid.New()
	f.exec(`INSERT INTO support_tickets (id, cpo_id, subject, status, channel, customer_id, dispute_reason, charging_session_id, created_at) VALUES (?, ?, 'Help', 'OPEN', 'CUSTOMER_CPO', ?, ?, ?, ?)`, id, f.cpo, c.id, dispute, session, at)
	if reply > 0 {
		f.exec(`INSERT INTO support_ticket_messages (ticket_id, author_user_id, author_scope, body, created_at) VALUES (?, ?, 'CPO', 'Looking', ?)`, id, f.owner.UserID, at.Add(reply))
	}
	return id
}

func attention(list []Attention, kind string) *Attention {
	for index := range list {
		if list[index].Kind == kind {
			return &list[index]
		}
	}
	return nil
}

func TestOverviewWithPostgreSQL(t *testing.T) {
	database := openDatabase(t)
	f, other := newFixture(t, database), newFixture(t, database)
	for _, one := range []*fixture{f, other} {
		hub := one.hub("Hub")
		good, bad := one.charger("Good", hub, "FIXED"), one.charger("Bad", hub, "FIXED")
		van := one.charger("Van", nil, "MOBILE")
		one.exec(`UPDATE chargers SET status = 'ACTIVE' WHERE id = ?`, van.id)
		one.runtime(good, "ONLINE", "Faulted", ist(12, 22, 12, 0))
		one.runtime(bad, "OFFLINE", "Available", ist(12, 22, 9, 0))
		one.runtime(van, "OFFLINE", "Available", ist(12, 20, 9, 0))
		asha, ravi := one.customer("Asha", "-42.50", ist(11, 1, 9, 0)), one.customer("Ravi", "300", ist(11, 1, 9, 0))
		one.charge(asha, good, ist(12, 5, 9, 0), ist(12, 5, 10, 0), ist(12, 5, 10, 0), "10", "118.00")
		one.charge(ravi, good, ist(12, 6, 9, 0), ist(12, 6, 9, 30), ist(12, 6, 9, 30), "5", "59.00")
		session := one.charge(ravi, good, ist(12, 7, 9, 0), ist(12, 7, 9, 30), ist(12, 7, 9, 30), "5", "59.00")
		one.charge(ravi, good, ist(11, 10, 9, 0), ist(11, 10, 10, 0), ist(11, 10, 10, 0), "10", "118.00")
		one.charge(ravi, good, ist(11, 25, 9, 0), ist(11, 25, 10, 0), ist(11, 25, 10, 0), "99", "999.00") // after 22 November: not compared
		for index := range 3 {
			one.start(ravi, bad, ist(12, 22, 9+index, 0), "EXPIRED", "start_refused")
		}
		one.start(asha, bad, ist(12, 22, 12, 0), "RECONCILIATION_REQUIRED", "")
		one.ticket(asha, nil, nil, ist(12, 10, 9, 0), 30*time.Minute)
		reason := "WRONG_AMOUNT"
		one.ticket(ravi, &reason, &session, ist(12, 20, 9, 0), 0)
		// An impossible meter reading: ended, not billed.
		waiting := one.charge(asha, good, ist(12, 8, 9, 0), ist(12, 8, 9, 30), ist(12, 8, 9, 30), "900", "0")
		one.exec(`UPDATE charging_sessions SET status = 'RECONCILIATION_REQUIRED', settlement_status = 'RECONCILIATION_REQUIRED', settled_at = NULL, total_amount = 9000 WHERE id = ?`, waiting)
		// Every test package shares one database, and the recovery passes of
		// others read all CPOs: leave no charge or start that they would pick up.
		t.Cleanup(func() {
			one.exec(`UPDATE charging_sessions SET status = 'COMPLETED', settlement_status = 'SETTLED', settled_at = now() WHERE id = ?`, waiting)
			one.exec(`UPDATE charging_start_intents SET status = 'EXPIRED' WHERE cpo_id = ? AND status = 'RECONCILIATION_REQUIRED'`, one.cpo)
		})
	}
	f.invoiceAll()
	got, err := f.service.Overview(bg, f.owner, Query{})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "money", got.Current.Money, Money{Total: "236.00", Charging: "200.00", VisitFees: "0.00", CancelFees: "0.00", GST: "36.00"})
	equal(t, "previous money", got.Previous.Money.Total, "118.00")
	equal(t, "previous range", got.Previous.Period.To, "2026-11-22")
	equal(t, "change", *got.Change.Money+" "+*got.Change.KWh+" "+*got.Change.Charges+" "+*got.Change.Customers, "100.0 100.0 200.0 100.0")
	equal(t, "kwh", got.Current.KWh, "20.000")
	equal(t, "charges", got.Current.Charges, int64(3))
	equal(t, "customers", got.Current.Customers, int64(2))
	equal(t, "averages", *got.Current.AverageKWh+" "+*got.Current.AverageMinutes+" "+*got.Current.AverageCharging, "6.667 40 66.67")
	starts := got.Current.Starts
	equal(t, "starts", [4]int64{starts.Accepted, starts.Began, starts.Failed, starts.Open}, [4]int64{8, 4, 3, 1})
	equal(t, "failed share", *starts.FailedPercent, "42.9")
	equal(t, "chargers", got.Chargers, ChargersNow{InService: 2, Online: 1, Offline: 1})
	equal(t, "van chargers", got.VanChargers, ChargersNow{InService: 1, Offline: 1})
	equal(t, "open tickets", got.Support.OpenTickets, int64(1))
	equal(t, "open disputes", got.Support.OpenDisputes, int64(1))
	equal(t, "first reply", *got.Support.AverageFirstReplyMinutes, "30")
	equal(t, "waiting for a bill", got.ChargesWaitingBill, int64(1))

	kinds := []string{}
	for _, entry := range got.NeedsAttention {
		kinds = append(kinds, entry.Kind)
		if entry.Count != 1 || len(entry.Items) != 1 || entry.NextStep == "" || entry.Customer == "" {
			t.Errorf("attention = %+v", entry)
		}
	}
	if want := []string{"BILL_WAITING", "START_NOT_CONFIRMED", "CHARGER_OFFLINE", "CONNECTOR_FAULTED", "REPEATED_FAILED_STARTS", "DISPUTE_WAITING", "CUSTOMER_OWES"}; !slices.Equal(kinds, want) {
		t.Errorf("attention kinds = %v, want %v", kinds, want)
	}
	if owes := attention(got.NeedsAttention, "CUSTOMER_OWES"); owes.Items[0].Name != "Asha" || *owes.Items[0].Amount != "42.50" {
		t.Errorf("owes = %+v", owes.Items[0])
	}

	// Without customers.read the amount stays and the person goes.
	plain := f.staff(constants.CPORoleViewer)
	f.deny(plain, cpopermissions.CustomersRead)
	hidden, err := f.service.Overview(bg, plain, Query{})
	if err != nil {
		t.Fatal(err)
	}
	if owes := attention(hidden.NeedsAttention, "CUSTOMER_OWES"); owes.Items[0].Name != "" || owes.Items[0].ID != nil || *owes.Items[0].Amount != "42.50" {
		t.Errorf("owes without customers.read = %+v", owes.Items[0])
	}
	f.deny(plain, cpopermissions.AnalyticsRead)
	var refused *auth.APIError
	if _, err := f.service.Overview(bg, plain, Query{}); !errors.As(err, &refused) || refused.Status != http.StatusForbidden {
		t.Errorf("without analytics.read: %v", err)
	}
	// A start that worked after the failures clears the warning.
	var chargers []uuid.UUID
	f.must(database.Raw(`SELECT id FROM chargers WHERE cpo_id = ? AND charger_name = 'Bad'`, f.cpo).Scan(&chargers).Error)
	var connectors []uuid.UUID
	f.must(database.Raw(`SELECT id FROM connectors WHERE charger_id = ?`, chargers[0]).Scan(&connectors).Error)
	f.charge(f.customer("Mina", "10", ist(12, 1, 0, 0)), testCharger{id: chargers[0], connector: connectors[0]}, ist(12, 22, 13, 0), ist(12, 22, 14, 0), ist(12, 22, 14, 0), "1", "11.80")
	if got, _ := f.service.Overview(bg, f.owner, Query{}); attention(got.NeedsAttention, "REPEATED_FAILED_STARTS") != nil {
		t.Error("repeated failed starts still shown after a good start")
	}
	// A new CPO with nothing gets zeros and no averages.
	empty := newFixture(t, database)
	got, err = empty.service.Overview(bg, empty.owner, Query{})
	if err != nil || got.Current.Money.Total != "0.00" || got.Current.AverageKWh != nil || got.Change.Money != nil || got.Current.Starts.FailedPercent != nil || len(got.NeedsAttention) != 0 {
		t.Errorf("empty overview = %+v, %v", got, err)
	}
}

func TestTrendsWithPostgreSQL(t *testing.T) {
	database := openDatabase(t)
	f, other := newFixture(t, database), newFixture(t, database)
	var hubs []*uuid.UUID
	for _, one := range []*fixture{f, other} {
		north, south := one.hub("North"), one.hub("South")
		hubs = append(hubs, north)
		a, b, loose := one.charger("A", north, "FIXED"), one.charger("B", south, "FIXED"), one.charger("Loose", nil, "FIXED")
		c := one.customer("Asha", "10", ist(11, 1, 9, 0))
		one.charge(c, a, ist(12, 1, 0, 1), ist(12, 1, 0, 20), ist(12, 1, 0, 20), "1", "11.80") // Tuesday, 18:50 UTC the day before
		one.charge(c, b, ist(12, 6, 23, 0), ist(12, 6, 23, 50), ist(12, 6, 23, 59), "2", "23.60")
		one.charge(c, loose, ist(12, 7, 9, 0), ist(12, 7, 10, 0), ist(12, 7, 10, 0), "3", "35.40")
	}
	query := TrendsQuery{Query: Query{From: "2026-12-01", To: "2026-12-15"}}
	days, err := f.service.Trends(bg, f.owner, query)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "bucket", days.Bucket, BucketDay)
	equal(t, "points", len(days.Points), 15)
	equal(t, "first day", days.Points[0].Amounts, Amounts{Money: "11.80", GST: "1.80", KWh: "1.000", Charges: 1})
	equal(t, "empty day", days.Points[1].Amounts, Amounts{Money: "0.00", GST: "0.00", KWh: "0.000"})
	query.Bucket = BucketWeek
	weeks, err := f.service.Trends(bg, f.owner, query)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "weeks", len(weeks.Points), 3)
	equal(t, "first week", weeks.Points[0].From+" "+weeks.Points[0].To+" "+weeks.Points[0].Money, "2026-12-01 2026-12-06 35.40")
	equal(t, "last week", weeks.Points[2].From+" "+weeks.Points[2].To, "2026-12-14 2026-12-15")
	for _, trends := range []Trends{days, weeks} {
		equal(t, "total", trends.Total, Amounts{Money: "70.80", GST: "10.80", KWh: "6.000", Charges: 3})
		sum := decimal.Zero
		for _, point := range trends.Points {
			sum = sum.Add(decimal.RequireFromString(point.Money))
		}
		equal(t, "points add up to", money(sum), "70.80")
		equal(t, "places", len(trends.Sites), 4)
		equal(t, "hub", trends.Sites[0].Money, "35.40")
		equal(t, "place not recorded", trends.Sites[3].Money, "35.40")
	}
	query.HubID = hubs[0]
	if north, err := f.service.Trends(bg, f.owner, query); err != nil || north.Total.Money != "11.80" {
		t.Errorf("one hub = %+v, %v", north.Total, err)
	}
	query.HubID = hubs[1]
	if foreign, err := f.service.Trends(bg, f.owner, query); err != nil || foreign.Total.Charges != 0 {
		t.Errorf("another CPO's hub = %+v, %v", foreign.Total, err)
	}
	for _, bad := range []TrendsQuery{{Bucket: "hour"}, {Site: "MOON"}} {
		if _, err := f.service.Trends(bg, f.owner, bad); err == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}
}
