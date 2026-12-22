package roaming

import (
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpoanalytics"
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
}
