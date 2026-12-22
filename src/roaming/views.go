package roaming

import (
	"context"
	"fmt"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/invoice"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerauth"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Customer actions a booking allows now.
const (
	ActionPick   = "pick"
	ActionCancel = "cancel"
)

// OfferQuote is a van's frozen price.
type OfferQuote struct {
	SlabOrdinal   int    `json:"slab_ordinal"`
	VisitFees     string `json:"visit_fees"`
	MinimumCharge string `json:"minimum_charge"`
	PricePerKWh   string `json:"price_per_kwh"`
	GSTPercent    string `json:"gst_percent"`
	MinimumTotal  Amount `json:"minimum_total"`
	HoldAmount    string `json:"hold_amount"`
}

// BookingOffer is one van the request is waiting on.
type BookingOffer struct {
	OfferID     uuid.UUID  `json:"offer_id"`
	UnitID      uuid.UUID  `json:"unit_id"`
	UnitCode    string     `json:"unit_code"`
	OfferedAt   time.Time  `json:"offered_at"`
	ExpiresAt   time.Time  `json:"expires_at"`
	RoadKM      *string    `json:"road_km"`
	MinutesAway *int       `json:"minutes_away"`
	Quote       OfferQuote `json:"quote"`
}

// Position is a van's latest reported place.
type Position struct {
	Latitude   float64   `json:"latitude"`
	Longitude  float64   `json:"longitude"`
	ObservedAt time.Time `json:"observed_at"`
}

// PersonRef is a first name and phone shown to the other side of a booking.
type PersonRef struct {
	FirstName string  `json:"first_name"`
	Phone     *string `json:"phone"`
}

// BookingVan is the van that accepted.
type BookingVan struct {
	OfferID     uuid.UUID  `json:"offer_id"`
	UnitID      uuid.UUID  `json:"unit_id"`
	UnitCode    string     `json:"unit_code"`
	AcceptedAt  time.Time  `json:"accepted_at"`
	Driver      PersonRef  `json:"driver"`
	RoadKM      *string    `json:"road_km"`
	MinutesAway *int       `json:"minutes_away"`
	Quote       OfferQuote `json:"quote"`
	// Position is the van's latest place, until it arrives.
	Position     *Position  `json:"position"`
	DispatchedAt *time.Time `json:"dispatched_at"`
	ArrivedAt    *time.Time `json:"arrived_at"`
}

// BillView is what a closed booking billed (rules 17 to 20).
type BillView struct {
	// Status: PENDING (the fee of a cancel on the way is still being worked
	// out), BILLED (paid from the wallet) or FREE (nothing to pay).
	Status string `json:"status"`
	// Reason: EN_ROUTE_CANCEL, DOOR_CANCEL, NO_SHOW, CANNOT_CHARGE or FREE.
	Reason   string     `json:"reason"`
	Amount   *Amount    `json:"amount"`
	BilledAt *time.Time `json:"billed_at"`
	// RoadKM is the road the van drove before an en-route cancel, when the
	// maps company allows keeping it.
	RoadKM *string `json:"road_km"`
	// WithoutMaps: the road distance could not be looked up, so the first
	// slab was billed (0 km proven).
	WithoutMaps bool `json:"without_maps"`
	// Invoice: READY (download it), PREPARING or UNAVAILABLE; null when
	// nothing was paid.
	Invoice *InvoiceRef `json:"invoice"`
	// DebitNotes: papers for money taken after the invoice (a late final
	// charger reading); empty for almost every booking.
	DebitNotes []invoice.NoteSummary `json:"debit_notes"`
	// CreditNotes: papers for money the operator gave back for this booking.
	CreditNotes []invoice.NoteSummary `json:"credit_notes"`
}

// InvoiceRef is the booking's invoice state.
type InvoiceRef struct {
	Status string  `json:"status"`
	Number *string `json:"number"`
}

// CarRef is what the booking copied of the car.
type CarRef struct {
	VehicleNumber     string   `json:"vehicle_number"`
	BatteryCapacityWh *int64   `json:"battery_capacity_wh"`
	ConnectorTypes    []string `json:"connector_types"`
}

// PlaceRef is what the booking copied of the address.
type PlaceRef struct {
	Label      string  `json:"label"`
	Line1      string  `json:"line1"`
	Line2      string  `json:"line2"`
	Locality   string  `json:"locality"`
	Landmark   string  `json:"landmark"`
	City       string  `json:"city"`
	PostalCode string  `json:"postal_code"`
	Latitude   float64 `json:"latitude"`
	Longitude  float64 `json:"longitude"`
}

// HoldView is the booking's wallet hold.
type HoldView struct {
	Amount string `json:"amount"`
	Status string `json:"status"`
}

// BookingView is the whole booking screen (A13: the app rebuilds from it).
type BookingView struct {
	ID              uuid.UUID      `json:"id"`
	Status          string         `json:"status"`
	Version         int64          `json:"version"`
	CreatedAt       time.Time      `json:"created_at"`
	StatusChangedAt time.Time      `json:"status_changed_at"`
	ClosedAt        *time.Time     `json:"closed_at"`
	CloseReason     *string        `json:"close_reason"`
	LastOutcome     *string        `json:"last_outcome"`
	Zone            ZoneRef        `json:"zone"`
	Car             CarRef         `json:"car"`
	Place           PlaceRef       `json:"place"`
	Offers          []BookingOffer `json:"offers"`
	Van             *BookingVan    `json:"van"`
	Code            *string        `json:"code"`
	Hold            HoldView       `json:"hold"`
	PickBy          *time.Time     `json:"pick_by"`
	AllowedActions  []string       `json:"allowed_actions"`
	// CancelFee is what a cancel costs now, GST included. On the way it is
	// the most it can cost (CancelFeeIsMax); the bill may be lower.
	CancelFee      string `json:"cancel_fee"`
	CancelFeeIsMax bool   `json:"cancel_fee_is_max"`
	// WaitEndsAt: at the door, when the Driver may mark a no-show.
	WaitEndsAt         *time.Time `json:"wait_ends_at"`
	CannotChargeReason *string    `json:"cannot_charge_reason"`
	Bill               *BillView  `json:"bill"`
	// Charging (3b Stop B): the charges under the booking, from the first
	// start at the door; stop a running charge with the app's charging stop
	// route and charging.running.session_id.
	Charging *ChargingView `json:"charging"`
}

// CurrentBookingView is GET .../bookings/current.
type CurrentBookingView struct {
	Booking *BookingView `json:"booking"`
}

func snapshotText(snapshot map[string]any, key string) string {
	if value, ok := snapshot[key].(string); ok {
		return value
	}
	return ""
}

func offerQuote(van vanRow) OfferQuote {
	percent := decimal.Zero
	if text := snapshotText(van.QuoteSnapshot, "gst_percent"); text != "" {
		percent, _ = decimal.NewFromString(text)
	}
	base := van.VisitFees.Add(van.MinimumCharge)
	return OfferQuote{SlabOrdinal: van.SlabOrdinal, VisitFees: fixed(van.VisitFees, 2), MinimumCharge: fixed(van.MinimumCharge, 2),
		PricePerKWh: fixed(van.PricePerKWh, 2), GSTPercent: fixed(percent, 2), MinimumTotal: amountView(base, gstOf(base, percent), percent),
		HoldAmount: fixed(van.HoldAmount, 2)}
}

func roadOf(van vanRow) (*string, *int) {
	if van.RoadDistanceMeters == nil {
		return nil, nil
	}
	km := kmText(*van.RoadDistanceMeters)
	var mins *int
	if van.RoadDurationSeconds != nil {
		value := minutes(*van.RoadDurationSeconds)
		mins = &value
	}
	return &km, mins
}

func firstName(full string) string {
	fields := strings.Fields(full)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func unitCodes(tx *gorm.DB, cpoID uuid.UUID, vans []vanRow) (map[uuid.UUID]string, error) {
	codes := map[uuid.UUID]string{}
	if len(vans) == 0 {
		return codes, nil
	}
	ids := make([]uuid.UUID, 0, len(vans))
	for _, van := range vans {
		ids = append(ids, van.UnitID)
	}
	var rows []struct {
		ID   uuid.UUID `gorm:"column:id"`
		Code string    `gorm:"column:code"`
	}
	if err := tx.Raw(`SELECT id, code FROM cow_units WHERE cpo_id = ? AND id IN ?`, cpoID, ids).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load unit codes: %w", err)
	}
	for _, row := range rows {
		codes[row.ID] = row.Code
	}
	return codes, nil
}

func driverRef(tx *gorm.DB, cpoID, driverID uuid.UUID) (PersonRef, error) {
	var rows []struct {
		FullName string  `gorm:"column:full_name"`
		Phone    *string `gorm:"column:phone"`
	}
	if err := tx.Raw(`SELECT a.full_name, COALESCE(NULLIF(btrim(a.phone), ''), app.phone) AS phone
        FROM cow_driver_accounts a
        LEFT JOIN LATERAL (SELECT phone FROM cow_driver_applications
            WHERE cpo_id = a.cpo_id AND driver_id = a.id ORDER BY attempt_no DESC LIMIT 1) app ON true
        WHERE a.cpo_id = ? AND a.id = ?`, cpoID, driverID).Scan(&rows).Error; err != nil {
		return PersonRef{}, fmt.Errorf("load driver: %w", err)
	}
	if len(rows) != 1 {
		return PersonRef{}, nil
	}
	return PersonRef{FirstName: firstName(rows[0].FullName), Phone: rows[0].Phone}, nil
}

func vanPosition(tx *gorm.DB, cpoID, unitID uuid.UUID) (*Position, error) {
	var rows []struct {
		Latitude   float64   `gorm:"column:latitude"`
		Longitude  float64   `gorm:"column:longitude"`
		ObservedAt time.Time `gorm:"column:observed_at"`
	}
	if err := tx.Raw(`SELECT latitude, longitude, observed_at FROM cow_unit_telemetry
        WHERE cpo_id = ? AND unit_id = ? AND latitude IS NOT NULL ORDER BY observed_at DESC, id DESC LIMIT 1`, cpoID, unitID).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load van position: %w", err)
	}
	if len(rows) != 1 {
		return nil, nil
	}
	return &Position{Latitude: rows[0].Latitude, Longitude: rows[0].Longitude, ObservedAt: rows[0].ObservedAt.UTC()}, nil
}

// openCode opens the sealed 6-digit code (customer only).
func (service *Service) openCode(booking bookingRow) (*string, error) {
	if booking.CodeCiphertext == nil || booking.CodeKeyID == nil || service.codes == nil {
		return nil, nil
	}
	if *booking.CodeKeyID != service.codes.KeyID() {
		return nil, fmt.Errorf("booking code sealed with another key")
	}
	plain, err := service.codes.Open(booking.CodeCiphertext, codeAAD(booking))
	if err != nil {
		return nil, fmt.Errorf("open booking code: %w", err)
	}
	code := string(plain)
	return &code, nil
}

func codeAAD(booking bookingRow) []byte {
	return []byte("cow-roaming-booking-code:" + booking.CPOID.String() + ":" + booking.ID.String())
}

func (service *Service) bookingView(tx *gorm.DB, booking bookingRow) (BookingView, error) {
	return service.bookingViewFor(tx, booking, true)
}

// bookingViewFor builds the booking screen; withCode false never opens the
// customer's 6-digit code (the office view).
func (service *Service) bookingViewFor(tx *gorm.DB, booking bookingRow, withCode bool) (BookingView, error) {
	view := BookingView{ID: booking.ID, Status: booking.Status, Version: booking.Version, CreatedAt: booking.CreatedAt.UTC(),
		StatusChangedAt: booking.StatusChangedAt.UTC(), ClosedAt: utcPointer(booking.ClosedAt), CloseReason: booking.CloseReason,
		LastOutcome: booking.LastOutcome, Offers: []BookingOffer{}, AllowedActions: []string{}, CancelFee: "0.00"}
	var names []string
	if err := tx.Raw(`SELECT name FROM cow_zones WHERE cpo_id = ? AND id = ?`, booking.CPOID, booking.ZoneID).Scan(&names).Error; err != nil {
		return view, err
	}
	view.Zone = ZoneRef{ID: booking.ZoneID}
	if len(names) == 1 {
		view.Zone.Name = names[0]
	}
	snapshot, err := booking.serviceContext()
	if err != nil {
		return view, err
	}
	view.Car = CarRef{VehicleNumber: snapshot.Vehicle.VehicleNumber, BatteryCapacityWh: snapshot.Vehicle.BatteryCapacityWh, ConnectorTypes: []string{}}
	if snapshot.Vehicle.ConnectorTypes != nil {
		view.Car.ConnectorTypes = *snapshot.Vehicle.ConnectorTypes
	}
	address := snapshot.Address
	view.Place = PlaceRef{Label: address.Label, Line1: address.Line1, Line2: address.Line2, Locality: address.Locality, Landmark: address.Landmark,
		City: address.City, PostalCode: address.PostalCode, Latitude: booking.ServiceLatitude, Longitude: booking.ServiceLongitude}

	vans, err := loadVans(tx, booking.CPOID, booking.ID, []string{VanOffered, VanAccepted}, false)
	if err != nil {
		return view, err
	}
	codes, err := unitCodes(tx, booking.CPOID, vans)
	if err != nil {
		return view, err
	}
	for _, van := range vans {
		km, mins := roadOf(van)
		if van.State == VanOffered {
			view.Offers = append(view.Offers, BookingOffer{OfferID: van.ID, UnitID: van.UnitID, UnitCode: codes[van.UnitID], OfferedAt: van.OfferedAt.UTC(),
				ExpiresAt: van.OfferExpiresAt.UTC(), RoadKM: km, MinutesAway: mins, Quote: offerQuote(van)})
			continue
		}
		accepted := BookingVan{OfferID: van.ID, UnitID: van.UnitID, UnitCode: codes[van.UnitID], RoadKM: km, MinutesAway: mins, Quote: offerQuote(van)}
		if van.RespondedAt != nil {
			accepted.AcceptedAt = van.RespondedAt.UTC()
		}
		if accepted.Driver, err = driverRef(tx, booking.CPOID, van.DriverID); err != nil {
			return view, err
		}
		accepted.DispatchedAt, accepted.ArrivedAt = utcPointer(van.DispatchedAt), utcPointer(van.ArrivedAt)
		if van.ArrivedAt == nil {
			if accepted.Position, err = vanPosition(tx, booking.CPOID, van.UnitID); err != nil {
				return view, err
			}
		}
		if booking.Status == StatusArrived && van.ArrivedAt != nil {
			t, err := vanTerms(tx, booking, van)
			if err != nil {
				return view, err
			}
			ends := van.ArrivedAt.Add(time.Duration(t.waitMinutes) * time.Minute).UTC()
			view.WaitEndsAt = &ends
		}
		view.Van = &accepted
		if van.State == VanAccepted || booking.ClosedAt != nil {
			if view.Charging, _, err = chargingView(tx, booking, van); err != nil {
				return view, err
			}
		}
	}
	if view.Van == nil && booking.ClosedAt != nil && booking.BillReason != nil &&
		(*booking.BillReason == BillCharged || *booking.BillReason == BillChargedFault || booking.Status == StatusFailed) {
		ended, err := loadVans(tx, booking.CPOID, booking.ID, []string{VanEnded}, false)
		if err != nil {
			return view, err
		}
		for _, van := range ended {
			if van.RespondedAt == nil {
				continue
			}
			if view.Charging, _, err = chargingView(tx, booking, van); err != nil {
				return view, err
			}
			break
		}
	}
	if withCode && booking.open() && codeShown(booking.Status) {
		if view.Code, err = service.openCode(booking); err != nil {
			return view, err
		}
	}
	hold, ok, err := loadHold(tx, booking.CPOID, booking.ID, false)
	if err != nil {
		return view, err
	}
	view.Hold = HoldView{Amount: "0.00", Status: HoldReleased}
	if ok {
		view.Hold = HoldView{Amount: fixed(hold.Amount, 2), Status: hold.Status}
	}
	if booking.open() {
		if booking.Status == StatusPicking {
			view.PickBy = utcPointer(booking.DueAt)
			view.AllowedActions = append(view.AllowedActions, ActionPick)
		}
		busy := view.Charging != nil && (view.Charging.Running != nil || view.Charging.Starting)
		if view.Charging != nil && view.Charging.Running != nil {
			view.AllowedActions = append(view.AllowedActions, ActionStopCharge)
		}
		if cancellable(booking.Status) && !busy {
			view.AllowedActions = append(view.AllowedActions, ActionCancel)
		}
		fee, err := cancelFee(tx, booking)
		if err != nil {
			return view, err
		}
		view.CancelFee, view.CancelFeeIsMax = fixed(fee, 2), booking.Status == StatusEnRoute
	}
	view.CannotChargeReason = booking.CannotChargeReason
	if view.Bill, err = billView(tx, booking); err != nil {
		return view, err
	}
	return view, nil
}

// codeShown: the customer sees the 6-digit code from accept until charging
// ends (the Driver asks for it at the van).
func codeShown(status string) bool {
	return status == StatusAccepted || status == StatusEnRoute || status == StatusArrived || status == StatusCharging
}

func billView(tx *gorm.DB, booking bookingRow) (*BillView, error) {
	if booking.BillStatus == nil {
		return nil, nil
	}
	view := &BillView{Status: *booking.BillStatus, BilledAt: utcPointer(booking.BilledAt), WithoutMaps: booking.FeeWithoutMaps, DebitNotes: []invoice.NoteSummary{}, CreditNotes: []invoice.NoteSummary{}}
	if booking.BillReason != nil {
		view.Reason = *booking.BillReason
	}
	if booking.BillTotal != nil && booking.BillBase != nil && booking.BillGST != nil && booking.BillGSTPercent != nil {
		amount := amountView(*booking.BillBase, *booking.BillGST, *booking.BillGSTPercent)
		view.Amount = &amount
	}
	if booking.FeeRoadMeters != nil {
		km := kmText(*booking.FeeRoadMeters)
		view.RoadKM = &km
	}
	if *booking.BillStatus != BillBilled {
		return view, nil
	}
	var rows []struct {
		Status string `gorm:"column:generation_status"`
		Number string `gorm:"column:invoice_number"`
	}
	if err := tx.Raw(`SELECT generation_status, invoice_number FROM cow_roaming_booking_invoices WHERE cpo_id = ? AND booking_id = ?`,
		booking.CPOID, booking.ID).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load booking invoice: %w", err)
	}
	view.Invoice = &InvoiceRef{Status: InvoicePreparing}
	if len(rows) == 1 {
		number := rows[0].Number
		view.Invoice.Number = &number
		switch rows[0].Status {
		case "READY":
			view.Invoice.Status = InvoiceReady
		case "FAILED", "CORRUPT":
			view.Invoice.Status = InvoiceUnavailable
		}
	}
	notes, err := invoice.ListDebitNotes(tx, booking.CPOID, []uuid.UUID{booking.ID})
	if err != nil {
		return nil, err
	}
	view.DebitNotes = append(view.DebitNotes, notes[booking.ID]...)
	credits, err := invoice.ListCreditNotes(tx, booking.CPOID, []uuid.UUID{booking.ID})
	if err != nil {
		return nil, err
	}
	view.CreditNotes = append(view.CreditNotes, credits[booking.ID]...)
	return view, nil
}

// Booking invoice states shown to the customer.
const (
	InvoiceReady       = "READY"
	InvoicePreparing   = "PREPARING"
	InvoiceUnavailable = "UNAVAILABLE"
)

// GetBooking is one of the customer's bookings, open or closed.
func (service *Service) GetBooking(ctx context.Context, principal customerauth.Principal, bookingID uuid.UUID) (BookingView, error) {
	ctx = requireContext(ctx)
	database := service.database.WithContext(ctx)
	if err := service.customers.RequireCowCustomer(ctx, database, principal, false); err != nil {
		return BookingView{}, err
	}
	booking, err := service.loadCustomerBooking(database, principal, bookingID, false)
	if err != nil {
		return BookingView{}, err
	}
	return service.bookingView(database, booking)
}

// GetCurrentBooking is the customer's open booking, or none.
func (service *Service) GetCurrentBooking(ctx context.Context, principal customerauth.Principal) (CurrentBookingView, error) {
	ctx = requireContext(ctx)
	database := service.database.WithContext(ctx)
	if err := service.customers.RequireCowCustomer(ctx, database, principal, false); err != nil {
		return CurrentBookingView{}, err
	}
	var rows []bookingRow
	if err := database.Where("cpo_id = ? AND customer_id = ? AND closed_at IS NULL", principal.CPOID, principal.CustomerID).Find(&rows).Error; err != nil {
		return CurrentBookingView{}, fmt.Errorf("load open booking: %w", err)
	}
	if len(rows) == 0 {
		return CurrentBookingView{}, nil
	}
	view, err := service.bookingView(database, rows[0])
	if err != nil {
		return CurrentBookingView{}, err
	}
	return CurrentBookingView{Booking: &view}, nil
}
