package roaming

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/invoice"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/maps"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// The test Zone (fixture): F 100 (transport 60 + visit 40), slabs 0-3 km
// M 100, 3-8 km M 150, 8-15 km M 250, 20/kWh, GST 18%, both fee flags on,
// no-show wait 15 minutes, geofence 150 m.

// clock lets a test move the booking service's time.
type clock struct{ at time.Time }

func (c *clock) now() time.Time      { return c.at }
func (c *clock) add(d time.Duration) { c.at = c.at.Add(d) }

func (f *fixture) tripService() (*Service, *clock) {
	service := f.bookingService()
	c := &clock{at: time.Now().UTC()}
	service.now = c.now
	return service, c
}

// acceptedBooking books one van for the customer and has its Driver accept.
func acceptedBooking(t *testing.T, service *Service, f *fixture, c testCustomer, van testVan) BookingView {
	t.Helper()
	list := search(t, service, c, nil)
	booking, _, err := service.CreateBooking(bg, c.principal, uuid.NewString(), BookingRequest{SearchID: list.SearchID, UnitIDs: []uuid.UUID{van.unitID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.AcceptOffer(bg, driverOf(f, van), booking.Offers[0].OfferID); err != nil {
		t.Fatal(err)
	}
	view, err := service.GetBooking(bg, c.principal, booking.ID)
	if err != nil {
		t.Fatal(err)
	}
	return view
}

func (f *fixture) walletBalance(c testCustomer) string {
	f.t.Helper()
	var balances []decimal.Decimal
	f.must(f.database.Raw(`SELECT balance FROM wallets WHERE id = ?`, c.principal.Wallet.ID).Scan(&balances).Error)
	return balances[0].StringFixed(2)
}

type debitRow struct {
	Amount           decimal.Decimal `gorm:"column:amount"`
	TransactionType  string          `gorm:"column:transaction_type"`
	RoamingBookingID *uuid.UUID      `gorm:"column:roaming_booking_id"`
	SessionID        *uuid.UUID      `gorm:"column:session_id"`
}

func (f *fixture) debits(bookingID uuid.UUID) []debitRow {
	f.t.Helper()
	var rows []debitRow
	f.must(f.database.Raw(`SELECT amount, transaction_type, roaming_booking_id, session_id FROM wallet_transactions WHERE roaming_booking_id = ?`, bookingID).Scan(&rows).Error)
	return rows
}

func pos(lat, lng float64) *cowfleet.TapPosition {
	return &cowfleet.TapPosition{Latitude: lat, Longitude: lng}
}

func TestEnRouteCancelBillsDrivenSlabOnceWithInvoicePostgres(t *testing.T) {
	f := newFixture(t)
	mid := f.van(f.zone.ID, zoneLat+0.04, zoneLng, 80) // ~4.2 km road: slab 2, M 150
	customer := f.customer("2000")
	service, c := f.tripService()
	booking := acceptedBooking(t, service, f, customer, mid)
	driver := driverOf(f, mid)

	// Before set off the cancel is free and the Driver may set off or give back.
	if booking.CancelFee != "0.00" || booking.CancelFeeIsMax {
		t.Fatalf("fee before set off = %s", booking.CancelFee)
	}
	current, err := service.GetDriverCurrent(bg, driver)
	if err != nil || current.Job == nil || strings.Join(current.Job.AllowedActions, ",") != "set_off,release" {
		t.Fatalf("driver job = %+v %v", current.Job, err)
	}
	// Arrived and no-show need the right state.
	_, err = service.Arrived(bg, driver, booking.ID, TripRequest{})
	wantAPIError(t, err, http.StatusConflict, "booking_action_not_allowed")
	_, err = service.SetOff(bg, driver, booking.ID, TripRequest{Position: &cowfleet.TapPosition{Latitude: 91, Longitude: 0}})
	wantAPIError(t, err, http.StatusBadRequest, "invalid_position")

	c.add(time.Second)
	current, err = service.SetOff(bg, driver, booking.ID, TripRequest{})
	if err != nil || current.Job.Status != StatusEnRoute || current.Job.DispatchedAt == nil {
		t.Fatalf("set off = %+v %v", current.Job, err)
	}
	if _, err := service.SetOff(bg, driver, booking.ID, TripRequest{}); err != nil {
		t.Fatalf("repeat set off: %v", err)
	}
	view, err := service.GetBooking(bg, customer.principal, booking.ID)
	if err != nil {
		t.Fatal(err)
	}
	// On the way the most it can cost: (M 150 + F 100) + 18% = 295.00.
	if view.Status != StatusEnRoute || view.CancelFee != "295.00" || !view.CancelFeeIsMax || view.Code == nil || view.Van.DispatchedAt == nil {
		t.Fatalf("en route view = %+v", view)
	}
	// The van drove ~110 m (slab 1, M 100): the bill is lower than shown.
	c.add(time.Minute)
	f.reading(mid.unitID, zoneLat+0.039, zoneLng, 79, c.at)

	_, err = service.CancelBooking(bg, customer.principal, booking.ID, CancelRequest{Version: view.Version})
	wantAPIError(t, err, http.StatusConflict, "cancel_fee_changed")
	wrong := "236.00"
	_, err = service.CancelBooking(bg, customer.principal, booking.ID, CancelRequest{Version: view.Version, AcceptFee: &wrong})
	wantAPIError(t, err, http.StatusConflict, "cancel_fee_changed")
	shown := "295.00"
	closed, err := service.CancelBooking(bg, customer.principal, booking.ID, CancelRequest{Version: view.Version, AcceptFee: &shown})
	if err != nil {
		t.Fatal(err)
	}
	// Slab 1 M 100 + F 100 = 200 + 18% = 236.00 total.
	if closed.Status != StatusCancelled || closed.Bill == nil || closed.Bill.Status != BillBilled || closed.Bill.Reason != BillEnRouteCancel ||
		closed.Bill.Amount == nil || closed.Bill.Amount.Total != "236.00" || closed.Bill.Amount.Base != "200.00" || closed.Bill.Amount.GST != "36.00" ||
		closed.Code != nil || closed.Bill.Invoice == nil || closed.Bill.Invoice.Status != InvoicePreparing {
		t.Fatalf("closed = %+v bill %+v", closed, closed.Bill)
	}
	if f.walletBalance(customer) != "1764.00" {
		t.Fatalf("balance = %s", f.walletBalance(customer))
	}
	debits := f.debits(booking.ID)
	if len(debits) != 1 || !debits[0].Amount.Equal(decimal.RequireFromString("236")) || debits[0].TransactionType != "DEBIT" || debits[0].SessionID != nil {
		t.Fatalf("debits = %+v", debits)
	}
	if amount, status := f.holdAmount(booking.ID); status != HoldCaptured || amount != "236.00" {
		t.Fatalf("hold = %s %s", amount, status)
	}
	if slab := f.feeSlab(booking.ID); slab != 1 {
		t.Fatalf("fee slab = %d, want 1 (the slab of the road driven)", slab)
	}
	// A repeat cancel answers the closed booking and debits nothing more.
	if again, err := service.CancelBooking(bg, customer.principal, booking.ID, CancelRequest{Version: view.Version, AcceptFee: &shown}); err != nil || again.Status != StatusCancelled {
		t.Fatalf("repeat cancel: %v", err)
	}
	if len(f.debits(booking.ID)) != 1 {
		t.Fatal("repeat cancel debited again")
	}
	events := f.events(booking.ID)
	if countType(events, notify.CustomerBookingClosed) != 1 || countType(events, notify.DriverBookingCancelled) != 1 {
		t.Fatalf("events = %+v", events)
	}
	// The van is free again.
	var live int64
	f.must(f.database.Raw(`SELECT count(*) FROM cow_roaming_booking_vans WHERE unit_id = ? AND state IN ('OFFERED','ACCEPTED')`, mid.unitID).Scan(&live).Error)
	if live != 0 {
		t.Fatal("van still in a booking")
	}

	// Wallet list shows the booking on its debit.
	list, err := f.customers.ListCustomerWalletTransactions(bg, customer.principal, customerWalletQuery())
	if err != nil || len(list.Transactions) != 1 || list.Transactions[0].RoamingBookingID == nil || *list.Transactions[0].RoamingBookingID != booking.ID {
		t.Fatalf("wallet list = %+v %v", list.Transactions, err)
	}

	// Invoice: issued from the shared number series, rendered, downloadable.
	_, err = service.OpenInvoice(bg, customer.principal, booking.ID)
	wantAPIError(t, err, http.StatusConflict, "invoice_pending")
	zone, _ := time.LoadLocation("Asia/Kolkata")
	invoices, err := invoice.NewService(f.database, config.Invoice{StorageRoot: t.TempDir(), WorkerPoll: time.Second, BatchSize: 10}, zone)
	f.must(err)
	service.WithInvoices(invoices)
	f.must(invoices.ReconcileBookings(bg, 10))
	f.must(invoices.ReconcileBookings(bg, 10)) // idempotent
	var invoiceRows []struct {
		Number string `gorm:"column:invoice_number"`
		Status string `gorm:"column:generation_status"`
	}
	f.must(f.database.Raw(`SELECT invoice_number, generation_status FROM cow_roaming_booking_invoices WHERE booking_id = ?`, booking.ID).Scan(&invoiceRows).Error)
	if len(invoiceRows) != 1 || invoiceRows[0].Status != "READY" || !strings.HasPrefix(invoiceRows[0].Number, "INV/") || !strings.HasSuffix(invoiceRows[0].Number, "/000001") {
		t.Fatalf("invoice rows = %+v", invoiceRows)
	}
	file, err := service.OpenInvoice(bg, customer.principal, booking.ID)
	if err != nil {
		t.Fatal(err)
	}
	head := make([]byte, 5)
	_, _ = io.ReadFull(file.Content, head)
	file.Content.Close()
	if string(head) != "%PDF-" || !strings.HasSuffix(file.Name, ".pdf") {
		t.Fatalf("invoice file = %q %s", head, file.Name)
	}
	again, err := service.GetBooking(bg, customer.principal, booking.ID)
	if err != nil || again.Bill.Invoice.Status != InvoiceReady || again.Bill.Invoice.Number == nil {
		t.Fatalf("invoice ref = %+v %v", again.Bill, err)
	}
	// Another customer cannot see it.
	other := f.customer("100")
	_, err = service.OpenInvoice(bg, other.principal, booking.ID)
	wantAPIError(t, err, http.StatusNotFound, "booking_not_found")

	// History lists it with its bill.
	history, err := service.ListBookings(bg, customer.principal, HistoryQuery{})
	if err != nil || len(history.Items) != 1 || history.HasMore || history.Items[0].Bill == nil || history.Items[0].Bill.Amount.Total != "236.00" {
		t.Fatalf("history = %+v %v", history, err)
	}
}

func TestArrivalNoShowAndWaitTimersPostgres(t *testing.T) {
	f := newFixture(t)
	near := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)
	customer := f.customer("2000")
	service, c := f.tripService()
	booking := acceptedBooking(t, service, f, customer, near)
	driver := driverOf(f, near)
	if _, err := service.SetOff(bg, driver, booking.ID, TripRequest{}); err != nil {
		t.Fatal(err)
	}
	// Outside the 150 m geofence: refused. No position and no fresh
	// reading: refused.
	_, err := service.Arrived(bg, driver, booking.ID, TripRequest{Position: pos(zoneLat+0.02, zoneLng)})
	wantAPIError(t, err, http.StatusConflict, "not_at_place")
	c.add(3 * time.Minute)
	_, err = service.Arrived(bg, driver, booking.ID, TripRequest{})
	wantAPIError(t, err, http.StatusConflict, "van_location_needed")

	current, err := service.Arrived(bg, driver, booking.ID, TripRequest{Position: pos(customer.pin.Latitude, customer.pin.Longitude)})
	if err != nil || current.Job.Status != StatusArrived || current.Job.WaitEndsAt == nil ||
		strings.Join(current.Job.AllowedActions, ",") != "start,no_show,cannot_charge,release" {
		t.Fatalf("arrived = %+v %v", current.Job, err)
	}
	view, err := service.GetBooking(bg, customer.principal, booking.ID)
	// At the door: (M 100 + F 100) + 18% = 236.00, not a maximum.
	if err != nil || view.CancelFee != "236.00" || view.CancelFeeIsMax || view.WaitEndsAt == nil || view.Van.Position != nil || view.Van.ArrivedAt == nil {
		t.Fatalf("arrived view = %+v %v", view, err)
	}
	_, err = service.NoShow(bg, driver, booking.ID, TripRequest{Position: pos(customer.pin.Latitude, customer.pin.Longitude)})
	wantAPIError(t, err, http.StatusConflict, "wait_not_over")

	// Wait over: the customer is told the Driver is waiting; 30 minutes
	// later the office is told; nothing closes.
	c.add(16 * time.Minute)
	if _, err := service.Sweep(bg); err != nil {
		t.Fatal(err)
	}
	c.add(31 * time.Minute)
	if _, err := service.Sweep(bg); err != nil {
		t.Fatal(err)
	}
	events := f.events(booking.ID)
	if countType(events, notify.CustomerBookingWaiting) != 1 || countType(events, notify.OfficeBookingProblem) != 1 || countType(events, notify.CustomerBookingArrived) != 1 {
		t.Fatalf("events = %+v", events)
	}
	if view, _ := service.GetBooking(bg, customer.principal, booking.ID); view.Status != StatusArrived {
		t.Fatalf("booking closed by itself: %s", view.Status)
	}

	closed, err := service.NoShow(bg, driver, booking.ID, TripRequest{Position: pos(customer.pin.Latitude, customer.pin.Longitude)})
	if err != nil || closed.Job != nil {
		t.Fatalf("no-show = %+v %v", closed, err)
	}
	view, err = service.GetBooking(bg, customer.principal, booking.ID)
	if err != nil || view.Status != StatusNoShow || view.Bill == nil || view.Bill.Reason != BillNoShow || view.Bill.Amount.Total != "236.00" {
		t.Fatalf("no-show view = %+v %v", view, err)
	}
	if f.walletBalance(customer) != "1764.00" || len(f.debits(booking.ID)) != 1 {
		t.Fatalf("balance = %s", f.walletBalance(customer))
	}
	if _, err := service.NoShow(bg, driver, booking.ID, TripRequest{Position: pos(customer.pin.Latitude, customer.pin.Longitude)}); err != nil {
		t.Fatalf("repeat no-show: %v", err)
	}
	if len(f.debits(booking.ID)) != 1 {
		t.Fatal("repeat no-show debited again")
	}
}

func TestCannotChargeAndLateReleasePostgres(t *testing.T) {
	f := newFixture(t)
	near := f.van(f.zone.ID, zoneLat+0.012, zoneLng, 40)
	customer := f.customer("2000")
	service, c := f.tripService()
	driver := driverOf(f, near)

	// CPO reason: nothing to pay, hold released, office told.
	booking := acceptedBooking(t, service, f, customer, near)
	if _, err := service.SetOff(bg, driver, booking.ID, TripRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Arrived(bg, driver, booking.ID, TripRequest{Position: pos(customer.pin.Latitude, customer.pin.Longitude)}); err != nil {
		t.Fatal(err)
	}
	_, err := service.CannotCharge(bg, driver, booking.ID, CannotChargeRequest{Reason: "BROKEN"})
	wantAPIError(t, err, http.StatusBadRequest, "invalid_reason")
	if _, err := service.CannotCharge(bg, driver, booking.ID, CannotChargeRequest{Reason: CannotChargerFault}); err != nil {
		t.Fatal(err)
	}
	view, err := service.GetBooking(bg, customer.principal, booking.ID)
	if err != nil || view.Status != StatusFailed || view.Bill == nil || view.Bill.Status != BillNone || view.Bill.Invoice != nil ||
		view.CannotChargeReason == nil || *view.CannotChargeReason != CannotChargerFault {
		t.Fatalf("cannot charge view = %+v %v", view, err)
	}
	if amount, status := f.holdAmount(booking.ID); status != HoldReleased || amount != "0.00" {
		t.Fatalf("hold = %s %s", amount, status)
	}
	if f.walletBalance(customer) != "2000.00" || countType(f.events(booking.ID), notify.OfficeBookingProblem) != 1 {
		t.Fatal("CPO-side cannot charge billed or did not tell the office")
	}

	// Customer reason: the door fee.
	c.add(time.Second)
	second := acceptedBooking(t, service, f, customer, near)
	if _, err := service.SetOff(bg, driver, second.ID, TripRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Arrived(bg, driver, second.ID, TripRequest{Position: pos(customer.pin.Latitude, customer.pin.Longitude)}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.CannotCharge(bg, driver, second.ID, CannotChargeRequest{Reason: CannotWrongConnector}); err != nil {
		t.Fatal(err)
	}
	if view, _ := service.GetBooking(bg, customer.principal, second.ID); view.Bill == nil || view.Bill.Amount.Total != "236.00" {
		t.Fatalf("customer-side bill = %+v", view.Bill)
	}

	// The Driver gives a booking back at the door: free, back at the list.
	c.add(time.Second)
	third := acceptedBooking(t, service, f, customer, near)
	if _, err := service.SetOff(bg, driver, third.ID, TripRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.ReleaseBooking(bg, driver, third.ID); err != nil {
		t.Fatal(err)
	}
	view, err = service.GetBooking(bg, customer.principal, third.ID)
	if err != nil || view.Status != StatusPicking || view.LastOutcome == nil || *view.LastOutcome != OutcomeDriverReleased || view.Bill != nil || view.Code != nil {
		t.Fatalf("released view = %+v %v", view, err)
	}
	if _, status := f.holdAmount(third.ID); status != HoldReleased {
		t.Fatalf("hold after release = %s", status)
	}
	if countType(f.events(third.ID), notify.CustomerBookingDriverCancel) != 1 {
		t.Fatal("customer not told about the give-back")
	}
	history, err := service.ListBookings(bg, customer.principal, HistoryQuery{})
	if err != nil || len(history.Items) != 3 || history.Items[0].ID != third.ID {
		t.Fatalf("history = %d %v", len(history.Items), err)
	}
	_, err = service.ListBookings(bg, customer.principal, HistoryQuery{Before: &history.Items[0].CreatedAt})
	wantAPIError(t, err, http.StatusBadRequest, "invalid_cursor")
}

// downMaps fails every route call.
type downMaps struct{ *maps.Service }

func (downMaps) Route(context.Context, maps.Point, maps.Point) (maps.RouteResult, error) {
	return maps.RouteResult{}, errors.New("maps down")
}

func TestEnRouteCancelWithMapsDownBillsFirstSlabLaterPostgres(t *testing.T) {
	f := newFixture(t)
	mid := f.van(f.zone.ID, zoneLat+0.04, zoneLng, 80)
	customer := f.customer("2000")
	service, c := f.tripService()
	service.maps = downMaps{f.maps}
	booking := acceptedBooking(t, service, f, customer, mid)
	driver := driverOf(f, mid)
	if _, err := service.SetOff(bg, driver, booking.ID, TripRequest{}); err != nil {
		t.Fatal(err)
	}
	c.add(time.Minute)
	f.reading(mid.unitID, zoneLat+0.039, zoneLng, 79, c.at)
	view, _ := service.GetBooking(bg, customer.principal, booking.ID)
	shown := view.CancelFee
	closed, err := service.CancelBooking(bg, customer.principal, booking.ID, CancelRequest{Version: view.Version, AcceptFee: &shown})
	if err != nil || closed.Status != StatusCancelled || closed.Bill == nil || closed.Bill.Status != BillPending || closed.Bill.Amount != nil {
		t.Fatalf("pending = %+v %v", closed.Bill, err)
	}
	if _, status := f.holdAmount(booking.ID); status != HoldHeld {
		t.Fatal("hold released before the bill")
	}
	// Tried again each minute; still nothing after 2 minutes.
	c.add(2 * time.Minute)
	if _, err := service.Sweep(bg); err != nil {
		t.Fatal(err)
	}
	if view, _ := service.GetBooking(bg, customer.principal, booking.ID); view.Bill.Status != BillPending {
		t.Fatal("billed while still retrying")
	}
	// After 10 minutes: first slab (M 100 + F 100) + 18% = 236.00, office told.
	c.add(9 * time.Minute)
	if _, err := service.Sweep(bg); err != nil {
		t.Fatal(err)
	}
	view, err = service.GetBooking(bg, customer.principal, booking.ID)
	if err != nil || view.Bill.Status != BillBilled || !view.Bill.WithoutMaps || view.Bill.Amount.Total != "236.00" {
		t.Fatalf("late bill = %+v %v", view.Bill, err)
	}
	if countType(f.events(booking.ID), notify.OfficeBookingProblem) != 1 || len(f.debits(booking.ID)) != 1 || f.walletBalance(customer) != "1764.00" {
		t.Fatal("late bill side effects wrong")
	}
	if slab := f.feeSlab(booking.ID); slab != 1 {
		t.Fatalf("fee slab = %d, want 1 (first slab)", slab)
	}
}

// feeSlab is the slab number the bill used (0 when none).
func (f *fixture) feeSlab(bookingID uuid.UUID) int {
	var slab int
	f.must(f.database.Raw(`SELECT coalesce(fee_slab_ordinal, 0) FROM cow_roaming_bookings WHERE id = ?`, bookingID).Scan(&slab).Error)
	return slab
}

func customerWalletQuery() customerauth.CustomerWalletTransactionQuery {
	return customerauth.CustomerWalletTransactionQuery{}
}
