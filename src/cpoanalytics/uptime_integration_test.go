package cpoanalytics

import (
	"testing"
	"time"
)

func (f *fixture) link(charger testCharger, sequence int, state string, at time.Time) {
	f.t.Helper()
	f.exec(`INSERT INTO charger_connection_history (cpo_id, charger_id, connection_state, connection_generation, connection_sequence, observed_at, recorded_at) VALUES (?, ?, ?, 1, ?, ?, ?)`,
		f.cpo, charger.id, state, sequence, at, at)
}

func (f *fixture) plug(charger testCharger, sequence int, status string, at time.Time) {
	f.t.Helper()
	f.exec(`INSERT INTO connector_status_history (cpo_id, charger_id, connector_id, ocpp_connector_status, status_sequence, observed_at, recorded_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		f.cpo, charger.id, charger.connector, status, sequence, at, at)
}

func TestUptimeWithPostgreSQL(t *testing.T) {
	database := openDatabase(t)
	f, other := newFixture(t, database), newFixture(t, database)
	// Clock: a day after whenever this database began recording, so the test
	// does not depend on when its migrations ran.
	var recorded time.Time
	f.must(database.Raw(`SELECT applied_at FROM schema_migrations WHERE version = ?`, historyMigration).Row().Scan(&recorded))
	first := dayOf(recorded).AddDate(0, 0, 1)
	at := func(hour int) time.Time { return first.Add(time.Duration(hour) * time.Hour) }
	f.service.now = func() time.Time { return at(24) }
	day := first.Format(dateLayout)
	for _, one := range []*fixture{f, other} {
		hub := one.hub("Hub")
		flaky, steady, van := one.charger("Flaky", hub, "FIXED"), one.charger("Steady", hub, "FIXED"), one.charger("Van", nil, "MOBILE")
		one.charger("Silent", hub, "FIXED")
		late := one.charger("Late", hub, "FIXED")
		one.exec(`UPDATE chargers SET created_at = ? WHERE id = ?`, at(12), late.id)
		one.link(flaky, 1, "ONLINE", at(-1)) // before the range: how it begins
		one.link(flaky, 2, "OFFLINE", at(4))
		one.link(flaky, 3, "ONLINE", at(6))
		one.link(flaky, 4, "UNKNOWN", at(8))
		one.link(flaky, 5, "ONLINE", at(10))
		one.link(flaky, 6, "OFFLINE", at(20))
		one.runtime(flaky, "OFFLINE", "Available", at(20))
		one.plug(flaky, 1, "Faulted", at(3)) // an hour while online, then offline
		one.plug(flaky, 2, "Available", at(7))
		one.link(steady, 1, "ONLINE", at(-1))
		one.link(van, 1, "OFFLINE", at(-1))
		one.link(late, 1, "ONLINE", at(12))
	}
	got, err := f.service.Uptime(bg, f.owner, Query{From: day, To: day})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Chargers) != 4 || len(got.Vans) != 1 {
		t.Fatalf("uptime = %d chargers, %d vans", len(got.Chargers), len(got.Vans))
	}
	flaky := got.Chargers[0]
	equal(t, "worst first", flaky.Name, "Flaky")
	equal(t, "hours", flaky.Online+" "+flaky.Offline+" "+flaky.NotKnown+" "+flaky.Faulted, "16.0 6.0 2.0 2.0")
	equal(t, "uptime", *flaky.UptimePercent, "72.7")
	equal(t, "outages", flaky.Outages, 2)
	equal(t, "longest outage", flaky.LongestOutage.Hours, "4.0")
	equal(t, "ongoing", flaky.LongestOutage.Ongoing, true)
	equal(t, "offline since", flaky.OfflineSince.Equal(at(20)), true)
	equal(t, "added at noon", got.Chargers[1].Name+" "+got.Chargers[1].Online+" "+got.Chargers[1].NotKnown, "Late 12.0 0.0")
	equal(t, "steady", got.Chargers[2].Name+" "+*got.Chargers[2].UptimePercent, "Steady 100.0")
	equal(t, "never seen", got.Chargers[3].Name+" "+got.Chargers[3].NotKnown, "Silent 24.0")
	if got.Chargers[3].UptimePercent != nil {
		t.Error("a charger never seen has an uptime")
	}
	equal(t, "van", *got.Vans[0].UptimePercent, "0.0")
	// 16 + 24 + 12 online, 6 offline; the van is not in it.
	equal(t, "overall", got.Overall.Online+" "+got.Overall.Offline+" "+*got.Overall.UptimePercent, "52.0 6.0 89.6")
	before := first.AddDate(0, 0, -10).Format(dateLayout)
	early, err := f.service.Uptime(bg, f.owner, Query{From: before, To: before})
	if err != nil || early.Overall.UptimePercent != nil || early.Overall.NotKnown != "0.0" {
		t.Errorf("before recording = %+v, %v", early.Overall, err)
	}
}
