package roaming

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// WorkerName is the booking timer worker (platform worker list).
const WorkerName = "roaming-booking-due"

// WorkerEvery is how often the worker runs.
const WorkerEvery = 5 * time.Second

const sweepBatch = 100

// WorkerObserver records worker heartbeats.
type WorkerObserver interface {
	Heartbeat(ctx context.Context, workerName, instanceKey string) error
}

// RunWorker ends offers past their 2 minutes, abandons bookings idle at the
// van list for 10 minutes, gives back accepted bookings whose Driver is no
// longer on shift (A14), tells the customer and then the office when the
// no-show wait is over, bills en-route cancels whose road distance was not
// known yet, and warns when the charger of a van on its way goes offline. It runs until ctx ends.
func (service *Service) RunWorker(ctx context.Context, interval time.Duration, observer WorkerObserver, instanceKey string) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if observer != nil {
			_ = observer.Heartbeat(ctx, WorkerName, instanceKey)
		}
		if _, err := service.Sweep(ctx); err != nil && ctx.Err() == nil {
			log.Printf("cow roaming booking sweep failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type dueBooking struct {
	ID    uuid.UUID `gorm:"column:id"`
	CPOID uuid.UUID `gorm:"column:cpo_id"`
}

// Sweep runs one pass and returns how many bookings it changed.
func (service *Service) Sweep(ctx context.Context) (int, error) {
	ctx = requireContext(ctx)
	database := service.database.WithContext(ctx)
	now := service.now()
	changed := 0
	var due []dueBooking
	if err := database.Raw(`SELECT id, cpo_id FROM cow_roaming_bookings WHERE due_at <= ? AND closed_at IS NULL ORDER BY due_at LIMIT ?`,
		now, sweepBatch).Scan(&due).Error; err != nil {
		return 0, fmt.Errorf("load due bookings: %w", err)
	}
	// Errors are collected: one broken booking must not stop the bookings and
	// the steps after it on every pass.
	var failures []error
	for _, row := range due {
		done, err := service.sweepDue(database, row, now)
		if err != nil {
			failures = append(failures, fmt.Errorf("due booking %s: %w", row.ID, err))
			continue
		}
		if done {
			changed++
		}
	}
	released, err := service.sweepOffShift(database, now)
	failures = append(failures, err)
	billed, err := service.sweepPendingBills(ctx, database, now)
	failures = append(failures, err)
	changed += released + billed
	// Charging under a booking (3b Stop B).
	for _, sweep := range []func(*gorm.DB, time.Time) (int, error){
		service.sweepCharging, service.sweepStowed, service.sweepMovedEarly, service.sweepLateExtras, service.sweepChargerOffline,
	} {
		done, err := sweep(database, now)
		changed += done
		failures = append(failures, err)
	}
	return changed, errors.Join(failures...)
}

func (service *Service) sweepDue(database *gorm.DB, row dueBooking, now time.Time) (bool, error) {
	changed := false
	err := database.Transaction(func(tx *gorm.DB) error {
		if err := lockCPO(tx, row.CPOID); err != nil {
			return err
		}
		booking, ok, err := loadBooking(tx, row.CPOID, row.ID, true)
		if err != nil || !ok || !booking.open() || booking.DueAt == nil || booking.DueAt.After(now) {
			return err
		}
		switch booking.Status {
		case StatusOffered:
			vans, err := loadVans(tx, booking.CPOID, booking.ID, []string{VanOffered}, true)
			if err != nil {
				return err
			}
			for _, van := range vans {
				if van.OfferExpiresAt.After(now) {
					continue
				}
				if err := endVan(tx, van, VanExpired, EndOfferExpired, now); err != nil {
					return err
				}
				if err := service.tellDriver(tx, booking, van.DriverID, notify.DriverRoamingOfferWithdrawn, van.ID); err != nil {
					return err
				}
			}
			changed = true
			return service.afterOfferEnded(tx, &booking, OutcomeExpired, now)
		case StatusPicking:
			if err := releaseHold(tx, booking.CPOID, booking.ID, "Idle at the van list", now); err != nil {
				return err
			}
			reason := CloseIdle
			setStatus(&booking, StatusAbandoned, now)
			booking.ClosedAt, booking.CloseReason, booking.DueAt = &now, &reason, nil
			if err := saveBooking(tx, &booking, now); err != nil {
				return err
			}
			changed = true
			if err := service.tellCustomer(tx, booking, notify.CustomerBookingChanged); err != nil {
				return err
			}
			return service.tellOffice(tx, booking, notify.OfficeBookingAbandoned)
		case StatusArrived:
			// The no-show wait ended: tell the customer the Driver is
			// waiting; 30 minutes later with no Driver tap, tell the office.
			// Nothing closes by itself (decision Q3).
			changed = true
			if booking.WaitingToldAt == nil {
				next := now.Add(StuckAfterWait)
				booking.WaitingToldAt, booking.DueAt = &now, &next
				if err := saveBooking(tx, &booking, now); err != nil {
					return err
				}
				return service.tellCustomer(tx, booking, notify.CustomerBookingWaiting)
			}
			booking.StuckToldAt, booking.DueAt = &now, nil
			if err := saveBooking(tx, &booking, now); err != nil {
				return err
			}
			return service.tellOffice(tx, booking, notify.OfficeBookingProblem)
		default:
			// Nothing timed in this state yet: clear the stale timer.
			booking.DueAt = nil
			return saveBooking(tx, &booking, now)
		}
	})
	return changed, err
}

func (service *Service) sweepOffShift(database *gorm.DB, now time.Time) (int, error) {
	var rows []struct {
		BookingID uuid.UUID `gorm:"column:booking_id"`
		CPOID     uuid.UUID `gorm:"column:cpo_id"`
		DriverID  uuid.UUID `gorm:"column:driver_id"`
	}
	if err := database.Raw(`SELECT b.id AS booking_id, b.cpo_id, v.driver_id FROM cow_roaming_bookings b
        JOIN cow_roaming_booking_vans v ON v.cpo_id = b.cpo_id AND v.booking_id = b.id AND v.state = 'ACCEPTED'
        WHERE b.status = ? AND b.closed_at IS NULL`, StatusAccepted).Scan(&rows).Error; err != nil {
		return 0, fmt.Errorf("load accepted bookings: %w", err)
	}
	byCPO := map[uuid.UUID][]uuid.UUID{}
	for _, row := range rows {
		byCPO[row.CPOID] = append(byCPO[row.CPOID], row.DriverID)
	}
	var failures []error
	onShift := map[uuid.UUID]map[uuid.UUID]bool{}
	for cpoID, drivers := range byCPO {
		shift, err := cowfleet.DriversOnShift(database, cpoID, drivers, now)
		if err != nil {
			failures = append(failures, fmt.Errorf("drivers on shift of CPO %s: %w", cpoID, err))
			continue
		}
		onShift[cpoID] = shift
	}
	released := 0
	for _, row := range rows {
		// A CPO whose shifts could not be read is left alone this pass.
		if shift, known := onShift[row.CPOID]; !known || shift[row.DriverID] {
			continue
		}
		err := database.Transaction(func(tx *gorm.DB) error {
			if err := lockCPO(tx, row.CPOID); err != nil {
				return err
			}
			still, err := cowfleet.DriverOnShift(tx, row.CPOID, row.DriverID, now, true)
			if err != nil || still {
				return err
			}
			booking, ok, err := loadBooking(tx, row.CPOID, row.BookingID, true)
			if err != nil || !ok || !booking.open() || booking.Status != StatusAccepted {
				return err
			}
			vans, err := loadVans(tx, booking.CPOID, booking.ID, []string{VanAccepted}, true)
			if err != nil || len(vans) != 1 || vans[0].DriverID != row.DriverID {
				return err
			}
			released++
			return service.releaseAccepted(tx, &booking, vans[0], OutcomeDriverOffShift, now)
		})
		if err != nil {
			failures = append(failures, fmt.Errorf("off-shift booking %s: %w", row.BookingID, err))
		}
	}
	return released, errors.Join(failures...)
}
