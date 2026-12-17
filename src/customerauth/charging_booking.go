package customerauth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// chargingSiteRoamingBooking is a start under a CoW ROAMING van booking: the
// Driver's start with the customer's 6-digit code (ADR 0018 rules 14, 15 and
// 24). It is a Go-only kind. The start intent is stored as COW_ZONE (the
// van's Unit, the booking's Zone, the frozen price sheet version and the
// service pin) plus roaming_booking_id, which is what marks it as a booking
// start. It is never reachable from the customer start route.
const chargingSiteRoamingBooking chargingSiteKind = "ROAMING_BOOKING"

// BookingGST is the Zone GST frozen on the booking's van quote.
type BookingGST struct {
	ID       uuid.UUID
	Name     string
	State    string
	CGSTRate decimal.Decimal
	SGSTRate decimal.Decimal
	IGSTRate decimal.Decimal
}

// BookingStart is everything a start under a van booking needs. The booking
// package works it out from the booking and its accepted van; this package
// owns the start itself (intent, zero hold, HAL command).
type BookingStart struct {
	CPOID       uuid.UUID
	CustomerID  uuid.UUID
	WalletID    uuid.UUID
	BookingID   uuid.UUID
	ChargerID   uuid.UUID
	ConnectorID uuid.UUID
	// The van's Unit and the booking's Zone with the frozen price sheet.
	UnitID       uuid.UUID
	ZoneID       uuid.UUID
	ZoneVersion  int64
	PriceSheetID uuid.UUID
	PriceVersion int64
	// PricePerKWh is the van's frozen per-kWh price (before GST).
	PricePerKWh decimal.Decimal
	Currency    string
	GST         BookingGST
	// EnergyLimitWh is what this start may deliver (rule 14): the energy the
	// booking hold covers without B, never above the van's Spare, minus the
	// Wh the booking already delivered. Sent to HAL as energy_limit_wh.
	EnergyLimitWh int64
	// ServiceLocation is frozen on the start where a hub start freezes its
	// hub (the invoice and views read it).
	ServiceLocation models.JSONB
	// Admit runs inside the start transaction, after the CPO, connector and
	// wallet locks: it locks the booking row and refuses the start unless the
	// booking may start a charge now. One active charge per booking.
	Admit func(tx *gorm.DB) error
}

var errInvalidBookingStart = errors.New("customerauth: invalid booking start")

// StartForBooking starts a charge under a van booking. The customer is the
// booking's customer, loaded server side; no customer session is involved.
// The start is admitted while the booking is open (the open-booking refusal
// is for every other start), with no usable-balance limit and a zero start
// hold: the booking hold pays (rule 14). An expired CPO subscription does not
// block it: the booking was admitted while the subscription was active
// (decision Q10).
func (service *Service) StartForBooking(ctx context.Context, start BookingStart, correlationID string) (ChargingStartResponse, error) {
	if start.CPOID == uuid.Nil || start.CustomerID == uuid.Nil || start.WalletID == uuid.Nil || start.BookingID == uuid.Nil ||
		start.ChargerID == uuid.Nil || start.ConnectorID == uuid.Nil || start.UnitID == uuid.Nil || start.ZoneID == uuid.Nil ||
		start.PriceSheetID == uuid.Nil || start.EnergyLimitWh <= 0 || start.PricePerKWh.IsNegative() ||
		strings.TrimSpace(start.Currency) == "" || start.Admit == nil || start.ServiceLocation == nil {
		return ChargingStartResponse{}, errInvalidBookingStart
	}
	var charger models.Charger
	if err := service.database.WithContext(ctx).First(&charger, "id = ? AND cpo_id = ?", start.ChargerID, start.CPOID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ChargingStartResponse{}, &APIError{http.StatusConflict, "charger_not_available", "The charger is not available for a new session."}
		}
		return ChargingStartResponse{}, fmt.Errorf("load booking charger: %w", err)
	}
	principal := Principal{UserID: start.CustomerID, CustomerID: start.CustomerID, CPOID: start.CPOID, Wallet: WalletView{ID: start.WalletID}}
	site := chargingSite{Kind: chargingSiteRoamingBooking, ChargerID: charger.ID, CowUnitID: start.UnitID, CowZoneID: start.ZoneID, booking: &start}
	return service.admitChargingStart(ctx, principal, ChargingStartRequest{ChargerID: charger.ChargerID, ConnectorID: start.ConnectorID}, charger, site, correlationID)
}

// resolveBookingPrice prices a booking start from the van's frozen quote: the
// per-kWh price and the Zone GST copied at the tap. Nothing is looked up
// again, so the customer pays what they were shown.
func (site chargingSite) resolveBookingPrice() (sitePrice, error) {
	start := site.booking
	if start == nil {
		return sitePrice{}, errInvalidBookingStart
	}
	units := constants.UnitKWh
	pricing := tariffPricing{pricePerUnit: start.PricePerKWh, tariffType: constants.TariffTypeFixed, priceType: constants.PriceTypeEnergy, units: &units}
	cgst, sgst, igst := start.GST.CGSTRate, start.GST.SGSTRate, start.GST.IGSTRate
	gst := models.GST{ID: start.GST.ID, CPOID: start.CPOID, Name: start.GST.Name, State: constants.IndianState(start.GST.State),
		CGSTRate: &cgst, SGSTRate: &sgst, IGSTRate: &igst, IsActive: true}
	snapshot := models.JSONB{
		"source":             "COW_ROAMING",
		"currency":           start.Currency,
		"price_per_unit":     pricing.pricePerUnit.String(),
		"tariff_type":        string(pricing.tariffType),
		"price_type":         string(pricing.priceType),
		"units":              string(units),
		"idle_fee_per_min":   "0",
		"cow_zone_id":        start.ZoneID.String(),
		"cow_zone_version":   start.ZoneVersion,
		"cow_channel":        "ROAMING",
		"cow_price_sheet_id": start.PriceSheetID.String(),
		"cow_price_version":  start.PriceVersion,
		"roaming_booking_id": start.BookingID.String(),
	}
	return sitePrice{
		currency: start.Currency, pricing: pricing, gst: gst,
		tariffSnapshot: snapshot,
		taxSnapshot:    cowZoneTaxSnapshot(start.ZoneID, gst),
		cow: &cowSiteEvidence{unitID: start.UnitID, zoneID: start.ZoneID, zoneVersion: start.ZoneVersion,
			priceSheetID: start.PriceSheetID, priceVersion: start.PriceVersion, location: start.ServiceLocation},
	}, nil
}

// bookingStartLimit is a booking start's limit: AUTO with the energy the
// booking may still deliver (recorded as the wallet bound, because the
// booking hold is wallet money) and a zero start hold.
func bookingStartLimit(start *BookingStart) effectiveChargingLimit {
	return effectiveChargingLimit{Type: constants.ChargingLimitTypeAuto, EnergyLimitWh: start.EnergyLimitWh,
		EnergyLimitSource: constants.ChargingLimitSourceWallet, DurationLimitSource: constants.ChargingLimitSourceNone, HoldAmount: decimal.Zero}
}

// StopForBooking is the Driver's stop of a charge under a van booking. It is
// the customer stop with the operator as HAL requester (HAL accepts only
// CUSTOMER or CPO) and the Driver's reason. The booking records who stopped
// and why before calling this.
func (service *Service) StopForBooking(ctx context.Context, cpoID, bookingID, sessionID uuid.UUID, reason, correlation string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return errInvalidBookingStart
	}
	var session models.ChargingSession
	if err := service.database.WithContext(ctx).First(&session, "id = ? AND cpo_id = ? AND roaming_booking_id = ?", sessionID, cpoID, bookingID).Error; err != nil {
		return customerNetworkNotFound(err, "charging session")
	}
	return service.stopSession(ctx, session, stopRequester{initiator: "CPO", reason: reason, actor: "DRIVER_APP"}, correlation)
}

// stampCustomerStopOnBooking records on the van booking that the customer
// stopped its charge (ADR 0018 rule 15: a customer stop ends the booking with
// no restart). Only the first stop counts. Entered only for a booking charge.
func stampCustomerStopOnBooking(tx *gorm.DB, session models.ChargingSession, now time.Time) error {
	if session.RoamingBookingID == nil {
		return nil
	}
	return tx.Exec(`UPDATE cow_roaming_bookings SET stopped_by = 'CUSTOMER', version = version + 1, updated_at = ?
        WHERE cpo_id = ? AND id = ? AND closed_at IS NULL AND stopped_by IS NULL`, now, session.CPOID, *session.RoamingBookingID).Error
}
