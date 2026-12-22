package cpoanalytics

import (
	"testing"

	"github.com/shopspring/decimal"
)

func TestChargersAndHubsWithPostgreSQL(t *testing.T) {
	database := openDatabase(t)
	f, other := newFixture(t, database), newFixture(t, database)
	var north, south testCharger
	for index, one := range []*fixture{f, other} {
		a, b := one.charger("North 1", one.hub("North"), "FIXED"), one.charger("South 1", one.hub("South"), "FIXED")
		old := one.charger("Old", nil, "FIXED")
		one.exec(`UPDATE chargers SET status = 'DECOMMISSIONED' WHERE id = ?`, old.id)
		if index == 0 {
			north, south = a, b
		}
		c := one.customer("Asha", "10", ist(11, 1, 9, 0))
		// Runs over midnight into the range: only its hours after midnight and
		// its bill count.
		one.charge(c, a, ist(11, 30, 22, 0), ist(12, 1, 2, 0), ist(12, 1, 2, 0), "10", "118.00")
		silent := one.charge(c, a, ist(12, 2, 9, 0), ist(12, 2, 11, 0), ist(12, 2, 11, 0), "5", "59.00")
		one.exec(`UPDATE charging_sessions SET closed_by = 'AUTO_STUCK', closed_at = end_time, close_reason = 'x', close_timeout_minutes = 30 WHERE id = ?`, silent)
		limit := one.charge(c, b, ist(12, 2, 9, 0), ist(12, 2, 10, 0), ist(12, 2, 10, 0), "1", "11.80")
		one.exec(`UPDATE charging_sessions SET requested_stop_initiator = 'ENERGY_LIMIT', ocpp_stop_reason = 'Remote' WHERE id = ?`, limit)
		one.exec(`INSERT INTO customer_ratings (cpo_id, customer_id, charger_id, hub_id, session_id, overall_rating, created_at) VALUES (?, ?, ?, ?, ?, 4, ?), (?, ?, ?, ?, ?, 1, ?)`,
			one.cpo, c.id, a.id, a.hub, silent, ist(12, 2, 12, 0), one.cpo, c.id, a.id, a.hub, nil, ist(11, 2, 12, 0))
		for _, failure := range []string{"start_refused", "start_refused", "start_accepted_not_begun", "start_not_sent"} {
			one.start(c, a, ist(12, 3, 9, 0), "EXPIRED", failure)
		}
	}
	query := RowsQuery{Query: Query{From: "2026-12-01", To: "2026-12-02"}}
	list, err := f.service.Chargers(bg, f.owner, query)
	if err != nil {
		t.Fatal(err)
	}
	if list.Total != 2 || len(list.Items) != 2 || list.Items[0].ID != north.id || list.Items[1].ID != south.id {
		t.Fatalf("chargers = %+v", list.Items)
	}
	first := list.Items[0]
	equal(t, "money", first.Money+" "+first.GST+" "+first.KWh, "177.00 27.00 15.000")
	equal(t, "hours in use", first.HoursInUse, "4.0")
	equal(t, "use", *first.UsePercent, "8.3") // 4 of 48 hours
	equal(t, "endings", first.Endings[EndUnplugged]*10+first.Endings[EndNoWord], int64(11))
	equal(t, "limit ending", list.Items[1].Endings[EndLimit], int64(1))
	equal(t, "rating", *first.Rating, "4.0")
	if list.Items[1].Rating != nil {
		t.Error("a charger with no ratings has a rating")
	}
	query.Query = Query{} // this month so far, failed starts included
	query.Sort = "failed"
	month, err := f.service.Chargers(bg, f.owner, query)
	if err != nil {
		t.Fatal(err)
	}
	starts := month.Items[0]
	equal(t, "failed", starts.Starts.Failed, int64(4))
	equal(t, "reasons", [3]int64{starts.Failures[FailureRefused], starts.Failures[FailureNotBegun], starts.Failures[FailureNoAnswer]}, [3]int64{2, 1, 1})

	hubs, err := f.service.Hubs(bg, f.owner, RowsQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if hubs.Total != 2 || hubs.Items[0].Name != "North" || hubs.Items[0].Chargers != 1 || hubs.Items[0].Connectors != 1 {
		t.Fatalf("hubs = %+v", hubs.Items)
	}
	equal(t, "hub money", hubs.Items[0].Money, "177.00")
	equal(t, "hub failed starts", hubs.Items[0].Starts.Failed, int64(4))
	equal(t, "hub rating", *hubs.Items[0].Rating, "4.0")
	// Chargers and hubs add up to the overview.
	overview, err := f.service.Overview(bg, f.owner, Query{})
	if err != nil {
		t.Fatal(err)
	}
	byCharger, byHub := decimal.Zero, decimal.Zero
	for index := range month.Items {
		byCharger = byCharger.Add(decimal.RequireFromString(month.Items[index].Money))
		byHub = byHub.Add(decimal.RequireFromString(hubs.Items[index].Money))
	}
	equal(t, "chargers add up", money(byCharger), overview.Current.Money.Total)
	equal(t, "hubs add up", money(byHub), overview.Current.Money.Total)
	// Paging, one hub, and bad input.
	if two, err := f.service.Chargers(bg, f.owner, RowsQuery{Limit: 1, Offset: 1}); err != nil || two.Total != 2 || len(two.Items) != 1 || two.Items[0].ID != south.id {
		t.Errorf("second page = %+v, %v", two, err)
	}
	if one, err := f.service.Chargers(bg, f.owner, RowsQuery{HubID: south.hub}); err != nil || one.Total != 1 || one.Items[0].ID != south.id {
		t.Errorf("one hub = %+v, %v", one, err)
	}
	if _, err := f.service.Hubs(bg, f.owner, RowsQuery{Sort: "luck"}); err == nil {
		t.Error("a bad sort was accepted")
	}
}

func TestBusiestHoursWithPostgreSQL(t *testing.T) {
	database := openDatabase(t)
	f, other := newFixture(t, database), newFixture(t, database)
	var hub testCharger
	for index, one := range []*fixture{f, other} {
		a, b := one.charger("A", one.hub("North"), "FIXED"), one.charger("B", one.hub("South"), "FIXED")
		if index == 0 {
			hub = a
		}
		c := one.customer("Asha", "10", ist(11, 1, 9, 0))
		// Monday 7 December: A 09:30-11:00, B 09:00-10:00. Monday 14: nothing.
		one.charge(c, a, ist(12, 7, 9, 30), ist(12, 7, 11, 0), ist(12, 7, 11, 0), "1", "11.80")
		one.charge(c, b, ist(12, 7, 9, 0), ist(12, 7, 10, 0), ist(12, 7, 10, 0), "1", "11.80")
	}
	query := HoursQuery{Query: Query{From: "2026-12-07", To: "2026-12-20"}}
	got, err := f.service.BusiestHours(bg, f.owner, query)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "cells", len(got.Cells), 168)
	equal(t, "Monday 09:00", got.Cells[9], HourCell{Weekday: 1, Hour: 9, Started: 2, AverageInUse: "0.75"}) // 1.5 h over two Mondays
	equal(t, "Monday 10:00", got.Cells[10], HourCell{Weekday: 1, Hour: 10, AverageInUse: "0.50"})
	equal(t, "Monday 11:00", got.Cells[11], HourCell{Weekday: 1, Hour: 11, AverageInUse: "0.00"})
	equal(t, "busiest", got.Busiest.Hour, 9)
	query.HubID = hub.hub
	if one, err := f.service.BusiestHours(bg, f.owner, query); err != nil || one.Cells[9].AverageInUse != "0.25" || one.Cells[9].Started != 1 {
		t.Errorf("one hub = %+v, %v", one.Cells[9], err)
	}
	query = HoursQuery{ChargerID: &hub.id, Query: Query{From: "2026-11-01", To: "2026-11-02"}}
	if none, err := f.service.BusiestHours(bg, f.owner, query); err != nil || none.Busiest != nil {
		t.Errorf("quiet range = %+v, %v", none.Busiest, err)
	}
}
