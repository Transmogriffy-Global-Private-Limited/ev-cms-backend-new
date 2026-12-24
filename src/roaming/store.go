package roaming

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Booking statuses (cow_roaming_bookings.status). 3a uses PICKING, OFFERED,
// ACCEPTED, CANCELLED and ABANDONED; the trip and charging ones come later.
const (
	StatusPicking   = "PICKING"
	StatusOffered   = "OFFERED"
	StatusAccepted  = "ACCEPTED"
	StatusEnRoute   = "EN_ROUTE"
	StatusArrived   = "ARRIVED"
	StatusCharging  = "CHARGING"
	StatusCompleted = "COMPLETED"
	StatusCancelled = "CANCELLED"
	StatusNoShow    = "NO_SHOW"
	StatusAbandoned = "ABANDONED"
	StatusFailed    = "FAILED"
)

// Van row states (cow_roaming_booking_vans.state).
const (
	VanOffered   = "OFFERED"
	VanAccepted  = "ACCEPTED"
	VanDeclined  = "DECLINED"
	VanExpired   = "EXPIRED"
	VanCancelled = "CANCELLED"
	VanEnded     = "ENDED"
)

// Why the customer is back at the van list (last_outcome).
const (
	OutcomeDeclined       = "DECLINED"
	OutcomeExpired        = "EXPIRED"
	OutcomeDriverReleased = "DRIVER_RELEASED"
	OutcomeDriverOffShift = "DRIVER_OFF_SHIFT"
)

// Close reasons.
const (
	CloseCustomerCancelled = "CUSTOMER_CANCELLED"
	CloseIdle              = "IDLE_AT_VAN_LIST"
)

// How long a booking may wait at the van list before it is abandoned
// (decision 2026-12-15, question 11).
const AbandonAfter = 10 * time.Minute

// Hold statuses.
const (
	HoldHeld     = "HELD"
	HoldReleased = "RELEASED"
	HoldCaptured = "CAPTURED"
)

type bookingRow struct {
	ID                 uuid.UUID    `gorm:"column:id;primaryKey"`
	CPOID              uuid.UUID    `gorm:"column:cpo_id"`
	CustomerID         uuid.UUID    `gorm:"column:customer_id"`
	WalletID           uuid.UUID    `gorm:"column:wallet_id"`
	ZoneID             uuid.UUID    `gorm:"column:zone_id"`
	Kind               string       `gorm:"column:kind"`
	Status             string       `gorm:"column:status"`
	StatusChangedAt    time.Time    `gorm:"column:status_changed_at"`
	VehicleID          *uuid.UUID   `gorm:"column:vehicle_id"`
	VehicleSnapshot    models.JSONB `gorm:"column:vehicle_snapshot;type:jsonb"`
	AddressID          *uuid.UUID   `gorm:"column:address_id"`
	AddressSnapshot    models.JSONB `gorm:"column:address_snapshot;type:jsonb"`
	ServiceLatitude    float64      `gorm:"column:service_latitude"`
	ServiceLongitude   float64      `gorm:"column:service_longitude"`
	DueAt              *time.Time   `gorm:"column:due_at"`
	ClosedAt           *time.Time   `gorm:"column:closed_at"`
	CloseReason        *string      `gorm:"column:close_reason"`
	LastOutcome        *string      `gorm:"column:last_outcome"`
	CodeCiphertext     []byte       `gorm:"column:code_ciphertext"`
	CodeKeyID          *string      `gorm:"column:code_key_id"`
	CodeFailedAttempts int          `gorm:"column:code_failed_attempts"`
	CodeLockedUntil    *time.Time   `gorm:"column:code_locked_until"`
	WaitingToldAt      *time.Time   `gorm:"column:waiting_told_at"`
	StuckToldAt        *time.Time   `gorm:"column:stuck_told_at"`
	CannotChargeReason *string      `gorm:"column:cannot_charge_reason"`
	// Charging under the booking (3b Stop B): the restart window end, start
	// tries that ended without a charge, who stopped and the Driver's reason.
	RestartUntil *time.Time `gorm:"column:restart_until"`
	FailedStarts int        `gorm:"column:failed_starts"`
	StoppedBy    *string    `gorm:"column:stopped_by"`
	StopReason   *string    `gorm:"column:stop_reason"`
	StopNote     *string    `gorm:"column:stop_note"`
	BookingBill  `gorm:"embedded"`
	Version      int64     `gorm:"column:version"`
	CreatedAt    time.Time `gorm:"column:created_at"`
	UpdatedAt    time.Time `gorm:"column:updated_at"`
}

func (bookingRow) TableName() string { return "cow_roaming_bookings" }

// BookingBill is what a closed booking was billed (000105).
type BookingBill struct {
	BillStatus          *string          `gorm:"column:bill_status"`
	BillReason          *string          `gorm:"column:bill_reason"`
	BillBase            *decimal.Decimal `gorm:"column:bill_base"`
	BillGSTPercent      *decimal.Decimal `gorm:"column:bill_gst_percent"`
	BillGST             *decimal.Decimal `gorm:"column:bill_gst"`
	BillTotal           *decimal.Decimal `gorm:"column:bill_total"`
	BilledWh            *int64           `gorm:"column:billed_wh"`
	BilledAt            *time.Time       `gorm:"column:billed_at"`
	FeeSlabOrdinal      *int             `gorm:"column:fee_slab_ordinal"`
	FeeRoadMeters       *int             `gorm:"column:fee_road_meters"`
	FeeWithoutMaps      bool             `gorm:"column:fee_without_maps"`
	BillNextTryAt       *time.Time       `gorm:"column:bill_next_try_at"`
	BillRetryUntil      *time.Time       `gorm:"column:bill_retry_until"`
	WalletTransactionID *uuid.UUID       `gorm:"column:wallet_transaction_id"`
}

func (booking bookingRow) open() bool { return booking.ClosedAt == nil }

// serviceContext returns the car and address copied at booking.
func (booking bookingRow) serviceContext() (customerauth.CowServiceContextSnapshot, error) {
	var snapshot customerauth.CowServiceContextSnapshot
	for target, source := range map[any]models.JSONB{&snapshot.Vehicle: booking.VehicleSnapshot, &snapshot.Address: booking.AddressSnapshot} {
		raw, err := json.Marshal(source)
		if err != nil {
			return snapshot, err
		}
		if err := json.Unmarshal(raw, target); err != nil {
			return snapshot, fmt.Errorf("read booking snapshot: %w", err)
		}
	}
	return snapshot, nil
}

type vanRow struct {
	ID                uuid.UUID  `gorm:"column:id;primaryKey"`
	CPOID             uuid.UUID  `gorm:"column:cpo_id"`
	BookingID         uuid.UUID  `gorm:"column:booking_id"`
	UnitID            uuid.UUID  `gorm:"column:unit_id"`
	DriverID          uuid.UUID  `gorm:"column:driver_id"`
	GivenBy           string     `gorm:"column:given_by"`
	GivenByUserID     *uuid.UUID `gorm:"column:given_by_user_id"`
	State             string     `gorm:"column:state"`
	OfferedAt         time.Time  `gorm:"column:offered_at"`
	OfferExpiresAt    time.Time  `gorm:"column:offer_expires_at"`
	RespondedAt       *time.Time `gorm:"column:responded_at"`
	DeclineReason     *string    `gorm:"column:decline_reason"`
	DispatchedAt      *time.Time `gorm:"column:dispatched_at"`
	DispatchLatitude  *float64   `gorm:"column:dispatch_latitude"`
	DispatchLongitude *float64   `gorm:"column:dispatch_longitude"`
	ArrivedAt         *time.Time `gorm:"column:arrived_at"`
	CableStowedAt     *time.Time `gorm:"column:cable_stowed_at"`
	MovedEarlyAt      *time.Time `gorm:"column:moved_early_at"`
	EndedAt           *time.Time `gorm:"column:ended_at"`
	EndReason         *string    `gorm:"column:end_reason"`
	// ChargerOfflineToldSince: the loss of connection the Driver and the
	// office were already warned about.
	ChargerOfflineToldSince *time.Time      `gorm:"column:charger_offline_told_since"`
	MapsProvider            string          `gorm:"column:maps_provider"`
	MapsSettingVersion      int64           `gorm:"column:maps_setting_version"`
	MapsMayStoreDistance    bool            `gorm:"column:maps_may_store_distance"`
	RoadDistanceMeters      *int            `gorm:"column:road_distance_meters"`
	RoadDurationSeconds     *int            `gorm:"column:road_duration_seconds"`
	CowPriceSheetID         uuid.UUID       `gorm:"column:cow_price_sheet_id"`
	CowPriceVersion         int64           `gorm:"column:cow_price_version"`
	SlabOrdinal             int             `gorm:"column:slab_ordinal"`
	MinimumCharge           decimal.Decimal `gorm:"column:minimum_charge"`
	VisitFees               decimal.Decimal `gorm:"column:visit_fees"`
	PricePerKWh             decimal.Decimal `gorm:"column:price_per_kwh"`
	Currency                string          `gorm:"column:currency"`
	SpareWh                 int64           `gorm:"column:spare_wh"`
	HoldAmount              decimal.Decimal `gorm:"column:hold_amount"`
	QuoteSnapshot           models.JSONB    `gorm:"column:quote_snapshot;type:jsonb"`
	CreatedAt               time.Time       `gorm:"column:created_at"`
	UpdatedAt               time.Time       `gorm:"column:updated_at"`
}

func (vanRow) TableName() string { return "cow_roaming_booking_vans" }

type holdRow struct {
	ID         uuid.UUID       `gorm:"column:id;primaryKey"`
	CPOID      uuid.UUID       `gorm:"column:cpo_id"`
	CustomerID uuid.UUID       `gorm:"column:customer_id"`
	BookingID  uuid.UUID       `gorm:"column:booking_id"`
	WalletID   uuid.UUID       `gorm:"column:wallet_id"`
	Amount     decimal.Decimal `gorm:"column:amount"`
	Currency   string          `gorm:"column:currency"`
	Status     string          `gorm:"column:status"`
	Version    int64           `gorm:"column:version"`
	CreatedAt  time.Time       `gorm:"column:created_at"`
	UpdatedAt  time.Time       `gorm:"column:updated_at"`
}

func (holdRow) TableName() string { return "cow_roaming_booking_holds" }

func lockClause(lock bool) []clause.Expression {
	if lock {
		return []clause.Expression{clause.Locking{Strength: "UPDATE"}}
	}
	return nil
}

// loadCustomerBooking returns one of the customer's own bookings (404
// otherwise). lock takes FOR UPDATE.
func (service *Service) loadCustomerBooking(tx *gorm.DB, principal customerauth.Principal, bookingID uuid.UUID, lock bool) (bookingRow, error) {
	var rows []bookingRow
	if err := tx.Clauses(lockClause(lock)...).Where("cpo_id = ? AND customer_id = ? AND id = ?", principal.CPOID, principal.CustomerID, bookingID).Find(&rows).Error; err != nil {
		return bookingRow{}, fmt.Errorf("load booking: %w", err)
	}
	if len(rows) != 1 {
		return bookingRow{}, errBookingNotFound
	}
	return rows[0], nil
}

func loadBooking(tx *gorm.DB, cpoID, bookingID uuid.UUID, lock bool) (bookingRow, bool, error) {
	var rows []bookingRow
	if err := tx.Clauses(lockClause(lock)...).Where("cpo_id = ? AND id = ?", cpoID, bookingID).Find(&rows).Error; err != nil {
		return bookingRow{}, false, fmt.Errorf("load booking: %w", err)
	}
	if len(rows) != 1 {
		return bookingRow{}, false, nil
	}
	return rows[0], true, nil
}

func loadVans(tx *gorm.DB, cpoID, bookingID uuid.UUID, states []string, lock bool) ([]vanRow, error) {
	var rows []vanRow
	query := tx.Clauses(lockClause(lock)...).Where("cpo_id = ? AND booking_id = ?", cpoID, bookingID)
	if len(states) > 0 {
		query = query.Where("state IN ?", states)
	}
	if err := query.Order("offered_at, id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load booking vans: %w", err)
	}
	return rows, nil
}

func loadHold(tx *gorm.DB, cpoID, bookingID uuid.UUID, lock bool) (holdRow, bool, error) {
	var rows []holdRow
	if err := tx.Clauses(lockClause(lock)...).Where("cpo_id = ? AND booking_id = ?", cpoID, bookingID).Find(&rows).Error; err != nil {
		return holdRow{}, false, fmt.Errorf("load booking hold: %w", err)
	}
	if len(rows) != 1 {
		return holdRow{}, false, nil
	}
	return rows[0], true, nil
}

// changeHold sets the booking hold to an amount and status and records the
// change. A hold that already has that amount and status is left alone.
func changeHold(tx *gorm.DB, hold holdRow, amount decimal.Decimal, status, change, reason string, vanID *uuid.UUID, now time.Time) (holdRow, error) {
	amount = amount.Round(2)
	if hold.Status == status && hold.Amount.Equal(amount) {
		return hold, nil
	}
	old := hold.Amount
	hold.Amount, hold.Status, hold.Version, hold.UpdatedAt = amount, status, hold.Version+1, now
	if err := tx.Model(&holdRow{}).Where("id = ?", hold.ID).Updates(map[string]any{
		"amount": hold.Amount, "status": hold.Status, "version": hold.Version, "updated_at": now,
	}).Error; err != nil {
		return hold, fmt.Errorf("change booking hold: %w", err)
	}
	if err := tx.Exec(`INSERT INTO cow_roaming_booking_hold_changes (cpo_id, hold_id, hold_version, change, old_amount, new_amount, booking_van_id, reason, changed_at)
        VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, hold.CPOID, hold.ID, hold.Version, change, old, hold.Amount, vanID, reason, now).Error; err != nil {
		return hold, fmt.Errorf("record booking hold change: %w", err)
	}
	return hold, nil
}

// releaseHold releases the booking hold (amount 0).
func releaseHold(tx *gorm.DB, cpoID, bookingID uuid.UUID, reason string, now time.Time) error {
	hold, ok, err := loadHold(tx, cpoID, bookingID, true)
	if err != nil || !ok || hold.Status != HoldHeld {
		return err
	}
	_, err = changeHold(tx, hold, decimal.Zero, HoldReleased, "RELEASED", reason, nil, now)
	return err
}
