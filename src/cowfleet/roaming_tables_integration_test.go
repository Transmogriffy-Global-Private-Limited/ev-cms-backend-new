package cowfleet

import (
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// roamingWorld is one ROAMING Unit in a ROAMING-priced Zone with an on-duty
// Driver, and one customer with a wallet. Zone "Salt Lake" is centred at
// 22.58, 88.41 with a 5 km radius.
type roamingWorld struct {
	tn       tenant
	zone     ZoneView
	unit     UnitView
	charger  uuid.UUID
	driver   driverauth.Principal
	shift    uuid.UUID
	customer uuid.UUID
	wallet   uuid.UUID
	sheet    uuid.UUID
}

func (f *fixture) roamingWorld(code string) roamingWorld {
	f.t.Helper()
	tn := f.tenant(true)
	zone := must(f.service.CreateZone(ctx, tn.owner, zoneRequest("Salt Lake "+code, 22.58, 88.41, 5, tn.gst)))(f.t)
	unit, charger := f.unit(tn, code)
	f.priceZone(tn, zone.ID, ModeRoaming)
	unit = must(f.service.AssignUnitZone(ctx, tn.owner, unit.ID, UnitZoneRequest{ExpectedVersion: &unit.Version, ZoneID: &zone.ID, OperatingMode: ModeRoaming}))(f.t)
	driver, shift := f.onDutyDriver(tn)
	f.assign(tn, unit.ID, driver.DriverID)
	f.link(tn, charger, "ONLINE", time.Now().UTC())
	customer, wallet := f.customer(tn)
	var sheets []uuid.UUID
	if err := f.database.Raw(`SELECT id FROM cow_zone_price_sheets WHERE cpo_id = ? AND zone_id = ? AND channel = 'ROAMING' AND user_group_id IS NULL`,
		tn.cpo.ID, zone.ID).Scan(&sheets).Error; err != nil || len(sheets) != 1 {
		f.t.Fatalf("load ROAMING sheet: %v", err)
	}
	return roamingWorld{tn: tn, zone: zone, unit: unit, charger: charger, driver: driver, shift: shift, customer: customer, wallet: wallet, sheet: sheets[0]}
}

// link reports a charger's connection the way the gateway's facts are saved:
// the newest state, and one history row for the change.
func (f *fixture) link(tn tenant, charger uuid.UUID, state string, at time.Time) {
	f.t.Helper()
	for _, sql := range []string{
		`INSERT INTO hal_charger_runtime (cms_charger_id, cpo_id, connection_state, connection_generation, connection_sequence, observed_at) VALUES (@charger, @cpo, @state, 1, 1, @at)
            ON CONFLICT (cms_charger_id) DO UPDATE SET connection_state = excluded.connection_state, connection_sequence = hal_charger_runtime.connection_sequence + 1, observed_at = excluded.observed_at`,
		`INSERT INTO charger_connection_history (cpo_id, charger_id, connection_state, connection_generation, connection_sequence, observed_at, recorded_at)
            SELECT cpo_id, cms_charger_id, connection_state, 1, connection_sequence, observed_at, observed_at FROM hal_charger_runtime WHERE cms_charger_id = @charger`,
	} {
		if err := f.database.Exec(sql, map[string]any{"charger": charger, "cpo": tn.cpo.ID, "state": state, "at": at}).Error; err != nil {
			f.t.Fatalf("charger link: %v", err)
		}
	}
}

func (f *fixture) customer(tn tenant) (uuid.UUID, uuid.UUID) {
	f.t.Helper()
	now := time.Now().UTC()
	customer := models.Customer{ID: uuid.New(), CPOID: tn.cpo.ID, Email: "roaming-" + uuid.NewString() + "@example.com", PasswordHash: "not-used",
		FullName: "Roaming customer", IsVerified: true, PasswordChangedAt: now, Status: "ACTIVE", CreatedAt: now, UpdatedAt: now}
	if err := f.database.Create(&customer).Error; err != nil {
		f.t.Fatalf("create customer: %v", err)
	}
	wallet := models.Wallet{ID: uuid.New(), CPOID: tn.cpo.ID, CustomerID: customer.ID, Balance: decimal.RequireFromString("1000.00"), Currency: "INR", CreatedAt: now, UpdatedAt: now}
	if err := f.database.Create(&wallet).Error; err != nil {
		f.t.Fatalf("create wallet: %v", err)
	}
	return customer.ID, wallet.ID
}

// insertBooking writes an open booking row in the given status for the
// world's customer (no van row).
func (f *fixture) insertBooking(w roamingWorld, customerID, walletID uuid.UUID, status string) (uuid.UUID, error) {
	id, now := uuid.New(), time.Now().UTC()
	err := f.database.Exec(`INSERT INTO cow_roaming_bookings (id, cpo_id, customer_id, wallet_id, zone_id, kind, status, status_changed_at,
            vehicle_snapshot, address_snapshot, service_latitude, service_longitude, version, created_at, updated_at)
        VALUES (?, ?, ?, ?, ?, 'NOW', ?, ?, '{"battery_capacity_wh": 40000}', '{"line1": "1 Test Road"}', 22.58, 88.41, 1, ?, ?)`,
		id, w.tn.cpo.ID, customerID, walletID, w.zone.ID, status, now, now, now).Error
	return id, err
}

// insertBookingVan writes a van row (state OFFERED unless changed) for the
// booking on the world's Unit and Driver.
func (f *fixture) insertBookingVan(w roamingWorld, bookingID, unitID uuid.UUID) (uuid.UUID, error) {
	id, now := uuid.New(), time.Now().UTC()
	err := f.database.Exec(`INSERT INTO cow_roaming_booking_vans (id, cpo_id, booking_id, unit_id, driver_id, given_by, state, offered_at, offer_expires_at,
            maps_provider, maps_setting_version, maps_may_store_distance, road_distance_meters, road_duration_seconds,
            cow_price_sheet_id, cow_price_version, slab_ordinal, minimum_charge, visit_fees, price_per_kwh, currency, spare_wh, hold_amount,
            quote_snapshot, created_at, updated_at)
        VALUES (?, ?, ?, ?, ?, 'CUSTOMER', 'OFFERED', ?, ?, 'dummy', 1, true, 4200, 756, ?, 1, 1, 0, 125, 20, 'INR', 27000, 826, '{}', ?, ?)`,
		id, w.tn.cpo.ID, bookingID, unitID, w.driver.DriverID, now, now.Add(2*time.Minute), w.sheet, now, now).Error
	return id, err
}

func (f *fixture) setBookingVanState(vanID uuid.UUID, state string) {
	f.t.Helper()
	now := time.Now().UTC()
	var err error
	switch state {
	case "OFFERED":
		err = f.database.Exec(`UPDATE cow_roaming_booking_vans SET state = 'OFFERED', responded_at = NULL, ended_at = NULL, end_reason = NULL WHERE id = ?`, vanID).Error
	case "ACCEPTED":
		err = f.database.Exec(`UPDATE cow_roaming_booking_vans SET state = 'ACCEPTED', responded_at = ?, ended_at = NULL, end_reason = NULL WHERE id = ?`, now, vanID).Error
	default:
		err = f.database.Exec(`UPDATE cow_roaming_booking_vans SET state = ?, ended_at = ?, end_reason = 'test', responded_at = CASE WHEN ? = 'DECLINED' THEN ? ELSE responded_at END WHERE id = ?`,
			state, now, state, now, vanID).Error
	}
	if err != nil {
		f.t.Fatalf("set van state %s: %v", state, err)
	}
}

func mustFail(t *testing.T, what string, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: accepted, want a constraint error", what)
	}
}

func mustOK(t *testing.T, what string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

func TestRoamingBookingTablesPostgres(t *testing.T) {
	f := newFixture(t)
	w := f.roamingWorld("RB-" + strings.ToUpper(uuid.NewString()[:6]))

	// One open booking per customer; a closed one does not count.
	booking, err := f.insertBooking(w, w.customer, w.wallet, "PICKING")
	mustOK(t, "first booking", err)
	_, err = f.insertBooking(w, w.customer, w.wallet, "PICKING")
	mustFail(t, "second open booking for the customer", err)
	mustFail(t, "closed without a reason", f.database.Exec(`UPDATE cow_roaming_bookings SET status = 'CANCELLED', closed_at = now() WHERE id = ?`, booking).Error)
	mustFail(t, "open with a closed_at", f.database.Exec(`UPDATE cow_roaming_bookings SET closed_at = now() WHERE id = ?`, booking).Error)
	mustFail(t, "unknown status", f.database.Exec(`UPDATE cow_roaming_bookings SET status = 'WAITING' WHERE id = ?`, booking).Error)
	mustFail(t, "closed with something due", f.database.Exec(`UPDATE cow_roaming_bookings SET status = 'CANCELLED', closed_at = now(), close_reason = 'x', due_at = now() WHERE id = ?`, booking).Error)
	mustOK(t, "close", f.database.Exec(`UPDATE cow_roaming_bookings SET status = 'CANCELLED', closed_at = now(), close_reason = 'customer_cancelled' WHERE id = ?`, booking).Error)
	booking, err = f.insertBooking(w, w.customer, w.wallet, "PICKING")
	mustOK(t, "new booking after the close", err)

	// Only bookings for now; no window (slot seam S4).
	mustFail(t, "kind SLOT", f.database.Exec(`UPDATE cow_roaming_bookings SET kind = 'SLOT' WHERE id = ?`, booking).Error)
	mustFail(t, "window on a NOW booking", f.database.Exec(`UPDATE cow_roaming_bookings SET window_starts_at = now(), window_ends_at = now() + interval '1 hour' WHERE id = ?`, booking).Error)

	// The wallet must be the customer's own.
	otherCustomer, otherWallet := f.customer(w.tn)
	_, err = f.insertBooking(w, w.customer, otherWallet, "PICKING")
	mustFail(t, "another customer's wallet", err)

	// A live van row locks the van: one per Unit. A booking may offer
	// several vans at once (000104) but have only one accepted.
	van, err := f.insertBookingVan(w, booking, w.unit.ID)
	mustOK(t, "van row", err)
	otherBooking, err := f.insertBooking(w, otherCustomer, otherWallet, "PICKING")
	mustOK(t, "other customer's booking", err)
	_, err = f.insertBookingVan(w, otherBooking, w.unit.ID)
	mustFail(t, "the same van in a second booking", err)
	secondUnit, _ := f.unit(w.tn, "RB2-"+strings.ToUpper(uuid.NewString()[:6]))
	van2, err := f.insertBookingVan(w, booking, secondUnit.ID)
	mustOK(t, "a second offered van for the booking", err)
	mustOK(t, "first van accepted", f.database.Exec(`UPDATE cow_roaming_booking_vans SET state = 'ACCEPTED', responded_at = now() WHERE id = ?`, van).Error)
	mustFail(t, "a second accepted van for the booking", f.database.Exec(`UPDATE cow_roaming_booking_vans SET state = 'ACCEPTED', responded_at = now() WHERE id = ?`, van2).Error)
	f.setBookingVanState(van, "DECLINED")
	_, err = f.insertBookingVan(w, otherBooking, w.unit.ID)
	mustOK(t, "van free again after a decline", err)

	// Van row rules: decline reason only on DECLINED, ended rows have a
	// reason, office rows name the staff user, km only when storable.
	mustFail(t, "decline reason on an offer", f.database.Exec(`UPDATE cow_roaming_booking_vans SET decline_reason = 'busy' WHERE id = ?`, van2).Error)
	mustFail(t, "ended without a reason", f.database.Exec(`UPDATE cow_roaming_booking_vans SET state = 'EXPIRED', ended_at = now() WHERE id = ?`, van2).Error)
	mustFail(t, "office without a user", f.database.Exec(`UPDATE cow_roaming_booking_vans SET given_by = 'OFFICE' WHERE id = ?`, van2).Error)
	mustOK(t, "office with a user", f.database.Exec(`UPDATE cow_roaming_booking_vans SET given_by = 'OFFICE', given_by_user_id = ? WHERE id = ?`, w.tn.owner.UserID, van2).Error)
	mustFail(t, "km kept when the provider forbids it", f.database.Exec(`UPDATE cow_roaming_booking_vans SET maps_may_store_distance = false WHERE id = ?`, van2).Error)
	mustOK(t, "slab and price only", f.database.Exec(`UPDATE cow_roaming_booking_vans SET maps_may_store_distance = false, road_distance_meters = NULL, road_duration_seconds = NULL WHERE id = ?`, van2).Error)
	mustFail(t, "arrived before setting off", f.database.Exec(`UPDATE cow_roaming_booking_vans SET arrived_at = now() WHERE id = ?`, van2).Error)
	mustFail(t, "set off without a position", f.database.Exec(`UPDATE cow_roaming_booking_vans SET dispatched_at = now() WHERE id = ?`, van2).Error)

	// Booking hold: one per booking, released means zero.
	now := time.Now().UTC()
	hold := uuid.New()
	mustOK(t, "hold", f.database.Exec(`INSERT INTO cow_roaming_booking_holds (id, cpo_id, customer_id, booking_id, wallet_id, amount, currency, status, version, created_at, updated_at)
        VALUES (?, ?, ?, ?, ?, 826, 'INR', 'HELD', 1, ?, ?)`, hold, w.tn.cpo.ID, w.customer, booking, w.wallet, now, now).Error)
	mustFail(t, "second hold for the booking", f.database.Exec(`INSERT INTO cow_roaming_booking_holds (id, cpo_id, customer_id, booking_id, wallet_id, amount, currency, status, version, created_at, updated_at)
        VALUES (?, ?, ?, ?, ?, 1, 'INR', 'HELD', 1, ?, ?)`, uuid.New(), w.tn.cpo.ID, w.customer, booking, w.wallet, now, now).Error)
	mustFail(t, "hold on another customer's booking", f.database.Exec(`INSERT INTO cow_roaming_booking_holds (id, cpo_id, customer_id, booking_id, wallet_id, amount, currency, status, version, created_at, updated_at)
        VALUES (?, ?, ?, ?, ?, 1, 'INR', 'HELD', 1, ?, ?)`, uuid.New(), w.tn.cpo.ID, w.customer, otherBooking, w.wallet, now, now).Error)
	mustFail(t, "released hold with money", f.database.Exec(`UPDATE cow_roaming_booking_holds SET status = 'RELEASED' WHERE id = ?`, hold).Error)
	mustOK(t, "release", f.database.Exec(`UPDATE cow_roaming_booking_holds SET status = 'RELEASED', amount = 0, version = 2 WHERE id = ?`, hold).Error)
	mustOK(t, "hold change", f.database.Exec(`INSERT INTO cow_roaming_booking_hold_changes (cpo_id, hold_id, hold_version, change, old_amount, new_amount, booking_van_id, reason, changed_at)
        VALUES (?, ?, 2, 'RELEASED', 826, 0, ?, 'driver declined', ?)`, w.tn.cpo.ID, hold, van2, now).Error)

	// A session may belong only to a booking of the same customer.
	f.priceZone(w.tn, w.zone.ID, ModeFixed) // startCharging prices a FIXED start
	busy := f.startCharging(w.tn, w.unit.ID, w.zone.ID, w.charger)
	mustFail(t, "start intent on another customer's booking", f.database.Exec(`UPDATE charging_start_intents SET roaming_booking_id = ? WHERE id = ?`, booking, busy.intentID).Error)
	var intent struct {
		CustomerID uuid.UUID `gorm:"column:customer_id"`
		WalletID   uuid.UUID `gorm:"column:wallet_id"`
	}
	if err := f.database.Raw(`SELECT customer_id, wallet_id FROM charging_start_intents WHERE id = ?`, busy.intentID).Scan(&intent).Error; err != nil {
		t.Fatal(err)
	}
	ownBooking, err := f.insertBooking(w, intent.CustomerID, intent.WalletID, "CHARGING")
	mustOK(t, "booking of the intent's customer", err)
	mustOK(t, "start intent on its customer's booking", f.database.Exec(`UPDATE charging_start_intents SET roaming_booking_id = ? WHERE id = ?`, ownBooking, busy.intentID).Error)
	busy.setSession("ACTIVE")
	mustFail(t, "session on another customer's booking", f.database.Exec(`UPDATE charging_sessions SET roaming_booking_id = ? WHERE id = ?`, booking, busy.sessionID).Error)
	mustOK(t, "session on its customer's booking", f.database.Exec(`UPDATE charging_sessions SET roaming_booking_id = ? WHERE id = ?`, ownBooking, busy.sessionID).Error)
}
