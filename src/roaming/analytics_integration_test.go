package roaming

import (
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpo"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpoanalytics"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Money the real booking code billed (fees, minimum charge, a fault bill
// and a late extra) must reach analytics to the paisa, apart by kind.
func TestAnalyticsReadsBookingMoneyPostgres(t *testing.T) {
	f := newFixture(t)
	van := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)
	customer := f.customer("3000")
	service, c, _ := f.chargingService(van)
	driver, connector := driverOf(f, van), f.connectorOf(van)
	from := time.Now().UTC().Add(-time.Hour)

	charge := func(wh int64) uuid.UUID {
		t.Helper()
		booking := atDoor(t, service, f, customer, van)
		if _, err := service.StartCharge(bg, driver, booking.ID, StartRequest{ConnectorID: connector, Code: booking.Code}, uuid.NewString()); err != nil {
			t.Fatal(err)
		}
		session := f.materialize(booking.ID, time.Now().UTC().Add(-time.Hour))
		f.endCharge(session, wh, "", time.Now().UTC())
		f.exec(`UPDATE charging_sessions SET total_kwh = ?::numeric / 1000, closed_by = 'CPO_STAFF', closed_at = now(), close_reason = 'office', closed_by_actor_id = ? WHERE id = ?`, wh, f.owner.UserID, session)
		sweep(t, service)
		return session
	}
	// Visit fee 100 + 3 kWh at 20, then 2 kWh more read late.
	session := charge(3000)
	f.exec(`UPDATE charging_sessions SET late_status = 'RECONCILIATION_REQUIRED', late_meter_stop_wh = 1000 + 5000, late_completed_at = now() WHERE id = ?`, session)
	sweep(t, service)
	var bookings []uuid.UUID
	f.must(f.database.Raw(`SELECT roaming_booking_id FROM charging_sessions WHERE id = ?`, session).Scan(&bookings).Error)
	if _, err := service.CableStowed(bg, driver, bookings[0], TripRequest{}); err != nil {
		t.Fatal(err)
	}
	// Cancelled while the van is on its way: a fee and no charge.
	c.add(time.Second)
	onWay := acceptedBooking(t, service, f, customer, van)
	if _, err := service.SetOff(bg, driver, onWay.ID, TripRequest{}); err != nil {
		t.Fatal(err)
	}
	view, err := service.GetBooking(bg, customer.principal, onWay.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.CancelBooking(bg, customer.principal, onWay.ID, CancelRequest{Version: view.Version, AcceptFee: &view.CancelFee}); err != nil {
		t.Fatal(err)
	}
	c.add(10 * time.Minute)
	sweep(t, service)

	to := time.Now().UTC().Add(48 * time.Hour)
	got, err := cpoanalytics.LoadTotals(f.database, f.cpo.ID, from, to, cpoanalytics.Filter{Site: "COW_ROAMING"})
	if err != nil {
		t.Fatal(err)
	}
	var debits decimal.Decimal
	f.must(f.database.Raw(`SELECT SUM(amount) FROM wallet_transactions WHERE cpo_id = ? AND transaction_type = 'DEBIT' AND status = 'COMPLETED'`, f.cpo.ID).Row().Scan(&debits))
	if !got.Total.Equal(debits) || !got.Charging.Add(got.VisitFees).Add(got.CancelFees).Add(got.GST).Equal(debits) {
		t.Errorf("analytics %+v, wallet debits %s", got, debits)
	}
	if got.Charging.StringFixed(2) != "100.00" || got.VisitFees.StringFixed(2) != "100.00" || !got.CancelFees.IsPositive() ||
		got.LateExtraGST.StringFixed(2) != "7.20" || got.Charges != 1 || got.KWh.StringFixed(1) != "3.0" {
		t.Errorf("parts = %+v", got)
	}

	// Add a charge at a van parked at a spot and one at a hub, 118 each. The
	// lists filter by place exactly as they tag, and the older totals agree.
	hub, hubCharger, hubPlug := uuid.New(), uuid.New(), uuid.New()
	f.exec(`INSERT INTO hubs (id, cpo_id, name, address, latitude, longitude, state) VALUES (?, ?, 'North hub', 'x', 22, 88, 'West Bengal')`, hub, f.cpo.ID)
	f.exec(`INSERT INTO chargers (id, cpo_id, hub_id, charger_id, ocpp_identity, status, charger_name) VALUES (?, ?, ?, ?, ?, 'ACTIVE', 'Hub charger')`, hubCharger, f.cpo.ID, hub, testsupport.ChargerPublicID(), "OCPP-"+hubCharger.String())
	f.exec(`INSERT INTO connectors (id, cpo_id, charger_id, connector_number, connector_type) VALUES (?, ?, ?, 1, 'CCS2')`, hubPlug, f.cpo.ID, hubCharger)
	tariff, spotStart := uuid.New(), uuid.New()
	f.exec(`INSERT INTO tariffs (id, cpo_id, price_per_unit, assigned_to, hub_id) VALUES (?, ?, 20, 'hub', ?)`, tariff, f.cpo.ID, hub)
	f.exec(`INSERT INTO charging_start_intents (id, cpo_id, customer_id, charger_id, connector_id, wallet_id, status, credential_hash, credential_expires_at, command_expires_at,
            energy_limit_wh, max_duration_seconds, tariff_snapshot, tax_snapshot, charging_site_kind, cow_unit_id, cow_zone_id, cow_zone_version, cow_price_sheet_id, cow_price_version, service_location_snapshot)
        SELECT ?, cpo_id, customer_id, charger_id, connector_id, wallet_id, 'ACTUALLY_STARTED', md5(random()::text), now(), now(), 0, 0, tariff_snapshot, tax_snapshot,
            charging_site_kind, cow_unit_id, cow_zone_id, cow_zone_version, cow_price_sheet_id, cow_price_version, service_location_snapshot
        FROM charging_start_intents WHERE roaming_booking_id = ? LIMIT 1`, spotStart, bookings[0])
	for index, start := range []*uuid.UUID{&spotStart, nil} {
		id, charger, plug := uuid.New(), van.charger, connector
		var price *uuid.UUID
		if start == nil {
			charger, plug, price = hubCharger, hubPlug, &tariff
		}
		f.exec(`INSERT INTO charging_sessions (id, cpo_id, start_intent_id, tariff_id, transaction_id, customer_id, charger_id, connector_id, start_time, end_time, meter_start_wh, total_kwh, total_amount, tax_snapshot, status, settlement_status, settled_at)
            VALUES (?, ?, ?, ?, ?, ?, ?, ?, now(), now(), 0, 5, 118, '{"cgst_rate":"9","sgst_rate":"9","igst_rate":"0"}', 'COMPLETED', 'SETTLED', now())`,
			id, f.cpo.ID, start, price, time.Now().UnixNano()+int64(index), customer.principal.CustomerID, charger, plug)
		f.exec(`INSERT INTO wallet_transactions (cpo_id, wallet_id, session_id, amount, transaction_type, status) VALUES (?, ?, ?, 118, 'DEBIT', 'COMPLETED')`, f.cpo.ID, customer.principal.Wallet.ID, id)
	}
	office := cpo.NewService(f.database, nil, false, "")
	for kind, want := range map[string][2]int{"HUB": {1, 1}, "COW_FIXED": {1, 1}, "COW_ROAMING": {1, 3}} {
		sessions, err := office.ListChargingSessions(bg, f.owner, cpo.ChargingSessionListQuery{SiteKind: kind})
		if err != nil {
			t.Fatal(err)
		}
		rows, err := office.ListWalletTransactions(bg, f.owner, cpo.WalletTransactionListQuery{SiteKind: kind})
		if err != nil {
			t.Fatal(err)
		}
		if len(sessions.Sessions) != want[0] || len(rows.Transactions) != want[1] {
			t.Errorf("%s: %d charges and %d wallet rows, want %v", kind, len(sessions.Sessions), len(rows.Transactions), want)
		}
		for _, session := range sessions.Sessions {
			if session.Site == nil || session.Site.Kind != kind {
				t.Errorf("%s charge is tagged %+v", kind, session.Site)
			}
		}
		for _, row := range rows.Transactions {
			if row.Site == nil || row.Site.Kind != kind {
				t.Errorf("%s wallet row is tagged %+v", kind, row.Site)
			}
		}
	}
	if _, err := office.ListChargingSessions(bg, f.owner, cpo.ChargingSessionListQuery{SiteKind: "MOON"}); err == nil {
		t.Error("an unknown place was accepted")
	}
	f.must(f.database.Raw(`SELECT SUM(amount) FROM wallet_transactions WHERE cpo_id = ? AND transaction_type = 'DEBIT' AND status = 'COMPLETED'`, f.cpo.ID).Row().Scan(&debits))
	whole, err := office.GetAnalytics(bg, f.owner, cpo.AnalyticsQuery{})
	if err != nil || !whole.TotalRevenue.Equal(debits) || whole.TotalSessions != 3 || whole.TotalUsage.StringFixed(1) != "13.0" {
		t.Errorf("today's totals = %+v, %v; wallet debits %s", whole, err, debits)
	}
	one, err := office.GetHubAnalytics(bg, f.owner, hub, cpo.AnalyticsQuery{})
	if err != nil || one.Analytics.TotalRevenue.StringFixed(2) != "118.00" || one.Analytics.TotalSessions != 1 {
		t.Errorf("hub totals = %+v, %v", one.Analytics, err)
	}
}
