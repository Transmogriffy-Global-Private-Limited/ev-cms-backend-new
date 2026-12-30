package roaming

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

var (
	errCancelFeeChanged = apiError(http.StatusConflict, "cancel_fee_changed",
		"Cancelling now costs a different amount. Read the booking again for the fee and confirm it.")
	errAcceptFee = apiError(http.StatusBadRequest, "invalid_request", "accept_fee must be an amount like 94.40.")
)

// acceptedVan is the booking's ACCEPTED van row, if any.
func acceptedVan(tx *gorm.DB, booking bookingRow, lock bool) (vanRow, bool, error) {
	vans, err := loadVans(tx, booking.CPOID, booking.ID, []string{VanAccepted}, lock)
	if err != nil || len(vans) != 1 {
		return vanRow{}, false, err
	}
	return vans[0], true, nil
}

// cancelFee is what a customer cancel would cost now, GST included: ₹0
// before set off, the most it can cost on the way (the bill may be lower),
// the door fee after arrival.
func cancelFee(tx *gorm.DB, booking bookingRow) (decimal.Decimal, error) {
	if !booking.open() || (booking.Status != StatusEnRoute && booking.Status != StatusArrived && booking.Status != StatusCharging) {
		return decimal.Zero, nil
	}
	van, ok, err := acceptedVan(tx, booking, false)
	if err != nil || !ok {
		return decimal.Zero, err
	}
	t, err := vanTerms(tx, booking, van)
	if err != nil {
		return decimal.Zero, err
	}
	if booking.Status == StatusCharging {
		// Between charges (restart window): the normal close after charging
		// (decision 7, owner 2026-12-17).
		facts, err := loadChargeFacts(tx, booking)
		if err != nil {
			return decimal.Zero, err
		}
		return t.total(chargedBill(t, facts.deliveredWh, true).base), nil
	}
	if booking.Status == StatusEnRoute {
		return t.total(t.enRouteMaxBase()), nil
	}
	return t.total(t.doorBase()), nil
}

// CancelBooking is the customer's cancel. Before set off it is free; on the
// way it bills the slab of the road really driven (rule 11); at the door it
// bills the door fee (rule 13). When it costs money the request must carry
// the fee the app showed.
func (service *Service) CancelBooking(ctx context.Context, principal customerauth.Principal, bookingID uuid.UUID, request CancelRequest) (BookingView, error) {
	ctx = requireContext(ctx)
	if request.Version <= 0 {
		return BookingView{}, errVersionRequired
	}
	var accept *decimal.Decimal
	if request.AcceptFee != nil {
		value, err := decimal.NewFromString(*request.AcceptFee)
		if err != nil || value.IsNegative() {
			return BookingView{}, errAcceptFee
		}
		accept = &value
	}
	database := service.database.WithContext(ctx)
	// The road distance of a cancel on the way is looked up before the
	// transaction: a maps call must never run under the CPO lock.
	var route *routeAnswer
	if before, err := service.loadCustomerBooking(database, principal, bookingID, false); err == nil && before.open() && before.Status == StatusEnRoute {
		if van, ok, err := acceptedVan(database, before, false); err == nil && ok {
			answer, err := service.drivenMeters(ctx, database, van, nil)
			if err != nil {
				return BookingView{}, err
			}
			route = &answer
		}
	}
	now := service.now()
	err := database.Transaction(func(tx *gorm.DB) error {
		if err := lockCPO(tx, principal.CPOID); err != nil {
			return err
		}
		booking, err := service.loadCustomerBooking(tx, principal, bookingID, true)
		if err != nil {
			return err
		}
		if booking.Status == StatusCancelled && booking.CloseReason != nil && *booking.CloseReason == CloseCustomerCancelled {
			return nil // a repeat
		}
		if booking.Version != request.Version {
			return errBookingChanged
		}
		if !booking.open() || !cancellable(booking.Status) {
			return errActionNotAllowed
		}
		if booking.Status == StatusCharging {
			// Refused while a charge runs or starts: the customer uses Stop.
			facts, err := loadChargeFacts(tx, booking)
			if err != nil {
				return err
			}
			if facts.busy() {
				return errChargeRunning
			}
		}
		fee, err := cancelFee(tx, booking)
		if err != nil {
			return err
		}
		if fee.IsPositive() && (accept == nil || !accept.Equal(fee)) {
			return errCancelFeeChanged
		}
		switch booking.Status {
		case StatusCharging:
			van, ok, err := acceptedVan(tx, booking, true)
			if err != nil {
				return err
			}
			if !ok {
				return errActionNotAllowed
			}
			if booking.StoppedBy == nil {
				by := StoppedByCustomer
				booking.StoppedBy = &by
			}
			return service.closeAfterCharging(tx, &booking, van, true, CloseCustomerCancelled, now)
		case StatusEnRoute, StatusArrived:
			return service.cancelWithFee(tx, &booking, route, now)
		default:
			return service.cancelFree(tx, &booking, now)
		}
	})
	if err != nil {
		return BookingView{}, err
	}
	return service.GetBooking(ctx, principal, bookingID)
}

// cancelFree is the cancel before set off (live since 3a, unchanged).
func (service *Service) cancelFree(tx *gorm.DB, booking *bookingRow, now time.Time) error {
	vans, err := loadVans(tx, booking.CPOID, booking.ID, cowfleet.LiveBookingVanStates, true)
	if err != nil {
		return err
	}
	for _, van := range vans {
		eventType := notify.DriverRoamingOfferWithdrawn
		if van.State == VanAccepted {
			eventType = notify.DriverBookingCancelled
		}
		if err := endVan(tx, van, VanCancelled, CloseCustomerCancelled, now); err != nil {
			return err
		}
		if err := service.tellDriver(tx, *booking, van.DriverID, eventType, van.ID); err != nil {
			return err
		}
	}
	if err := releaseHold(tx, booking.CPOID, booking.ID, "Customer cancelled", now); err != nil {
		return err
	}
	reason := CloseCustomerCancelled
	setStatus(booking, StatusCancelled, now)
	booking.ClosedAt, booking.CloseReason, booking.DueAt = &now, &reason, nil
	booking.CodeCiphertext, booking.CodeKeyID = nil, nil
	if err := saveBooking(tx, booking, now); err != nil {
		return err
	}
	if err := service.tellCustomer(tx, *booking, notify.CustomerBookingChanged); err != nil {
		return err
	}
	return service.tellOffice(tx, *booking, notify.OfficeBookingOfferChanged)
}

// cancelWithFee is the cancel on the way or at the door.
func (service *Service) cancelWithFee(tx *gorm.DB, booking *bookingRow, route *routeAnswer, now time.Time) error {
	van, ok, err := acceptedVan(tx, *booking, true)
	if err != nil {
		return err
	}
	if !ok {
		return errActionNotAllowed
	}
	t, err := vanTerms(tx, *booking, van)
	if err != nil {
		return err
	}
	bill := billing{reason: BillDoorCancel, base: t.doorBase(), gstPercent: t.gstPercent}
	if booking.Status == StatusEnRoute {
		bill = enRouteBill(t, route, van)
	}
	if err := service.closeBooking(tx, booking, StatusCancelled, CloseCustomerCancelled, bill, now); err != nil {
		return err
	}
	return service.tellClosed(tx, *booking, &van.DriverID)
}

// enRouteBill bills the road the van really drove; with no answer for this
// van it stays pending for the worker.
func enRouteBill(t terms, route *routeAnswer, van vanRow) billing {
	if route == nil || route.vanID != van.ID.String() || !route.ok {
		return billing{reason: BillEnRouteCancel, gstPercent: t.gstPercent, pending: true}
	}
	base, ordinal := t.enRouteBase(route.meters)
	bill := billing{reason: BillEnRouteCancel, base: base, gstPercent: t.gstPercent, slab: &ordinal}
	if route.mayStore {
		meters := route.meters
		bill.roadMeters = &meters
	}
	return bill
}

// servedVan is the van row that was on the booking when it closed.
func servedVan(tx *gorm.DB, booking bookingRow) (vanRow, bool, error) {
	var vans []vanRow
	if err := tx.Where("cpo_id = ? AND booking_id = ? AND state = ? AND responded_at IS NOT NULL AND dispatched_at IS NOT NULL",
		booking.CPOID, booking.ID, VanEnded).Order("dispatched_at DESC, id DESC").Limit(1).Find(&vans).Error; err != nil {
		return vanRow{}, false, fmt.Errorf("load served van: %w", err)
	}
	if len(vans) != 1 {
		return vanRow{}, false, nil
	}
	return vans[0], true, nil
}

// sweepPendingBills bills en-route cancels whose road distance was not known
// at the cancel: one maps try a minute for 10 minutes, then the first slab
// (0 km proven) and the office is told (decision Q6).
func (service *Service) sweepPendingBills(ctx context.Context, database *gorm.DB, now time.Time) (int, error) {
	var due []dueBooking
	if err := database.Raw(`SELECT id, cpo_id FROM cow_roaming_bookings WHERE bill_status = ? AND bill_next_try_at <= ? ORDER BY bill_next_try_at LIMIT ?`,
		BillPending, now, sweepBatch).Scan(&due).Error; err != nil {
		return 0, fmt.Errorf("load pending bills: %w", err)
	}
	changed := 0
	var failures []error
	for _, row := range due {
		booking, ok, err := loadBooking(database, row.CPOID, row.ID, false)
		if err != nil {
			failures = append(failures, fmt.Errorf("pending bill of booking %s: %w", row.ID, err))
			continue
		}
		if !ok {
			continue
		}
		van, ok, err := servedVan(database, booking)
		if err != nil {
			failures = append(failures, fmt.Errorf("pending bill of booking %s: %w", row.ID, err))
			continue
		}
		var route *routeAnswer
		if ok {
			answer, err := service.drivenMeters(ctx, database, van, booking.ClosedAt)
			if err != nil {
				failures = append(failures, fmt.Errorf("pending bill of booking %s: %w", row.ID, err))
				continue
			}
			route = &answer
		}
		err = database.Transaction(func(tx *gorm.DB) error {
			if err := lockCPO(tx, row.CPOID); err != nil {
				return err
			}
			booking, ok, err := loadBooking(tx, row.CPOID, row.ID, true)
			if err != nil || !ok || booking.BillStatus == nil || *booking.BillStatus != BillPending {
				return err
			}
			van, found, err := servedVan(tx, booking)
			if err != nil {
				return err
			}
			if !found {
				// No van with a set-off point: nothing proven, nothing billed.
				t := terms{}
				if booking.BillGSTPercent != nil {
					t.gstPercent = *booking.BillGSTPercent
				}
				if err := service.settleBill(tx, &booking, freeBill(t), now); err != nil {
					return err
				}
				changed++
				if err := saveBooking(tx, &booking, now); err != nil {
					return err
				}
				return service.tellOffice(tx, booking, notify.OfficeBookingProblem)
			}
			t, err := vanTerms(tx, booking, van)
			if err != nil {
				return err
			}
			bill := enRouteBill(t, route, van)
			problem := false
			if bill.pending {
				if now.Before(*booking.BillRetryUntil) {
					next := now.Add(RouteRetryEvery)
					booking.BillNextTryAt = &next
					return saveBooking(tx, &booking, now)
				}
				base, ordinal := t.firstSlabBase()
				bill = billing{reason: BillEnRouteCancel, base: base, gstPercent: t.gstPercent, slab: &ordinal, withoutMaps: true}
				problem = true
			}
			if err := service.settleBill(tx, &booking, bill, now); err != nil {
				return err
			}
			if err := saveBooking(tx, &booking, now); err != nil {
				return err
			}
			changed++
			if problem {
				if err := service.tellOffice(tx, booking, notify.OfficeBookingProblem); err != nil {
					return err
				}
			}
			eventType := notify.CustomerBookingChanged
			if *booking.BillStatus == BillBilled {
				eventType = notify.CustomerBookingClosed
			}
			return service.tellCustomer(tx, booking, eventType)
		})
		if err != nil {
			failures = append(failures, fmt.Errorf("pending bill of booking %s: %w", row.ID, err))
			continue
		}
	}
	return changed, errors.Join(failures...)
}
