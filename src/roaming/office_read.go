package roaming

// Office reads for van bookings (3b Stop C): the booking board, one booking
// in full, the problems list, the vans the office may give a booking and
// the Drivers' offer counts. All need cow.jobs.read. The customer's 6-digit
// code is never read here.

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowpricing"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/maps"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Office actions a booking allows now (the route still checks permissions).
const (
	OfficeActionAssign     = "assign"
	OfficeActionReassign   = "reassign"
	OfficeActionCancel     = "cancel"
	OfficeActionStopCharge = "stop_charge"
)

// Board status filters besides one booking status.
const (
	BoardOpen   = "OPEN"
	BoardClosed = "CLOSED"
)

// Problem kinds: bookings that need a person.
const (
	ProblemStuckAfterWait   = "STUCK_AFTER_WAIT"
	ProblemVanNotStowed     = "VAN_NOT_STOWED"
	ProblemVanMovedEarly    = "VAN_MOVED_EARLY"
	ProblemFeeWithoutMaps   = "FEE_WITHOUT_MAPS"
	ProblemFailedStarts     = "FAILED_STARTS"
	ProblemCPOCannotCharge  = "CPO_SIDE_CANNOT_CHARGE"
	ProblemFaultClosed      = "FAULT_CLOSED"
	ProblemEnergyCapped     = "ENERGY_CAPPED"
	ProblemLateExtraBilled  = "LATE_EXTRA_BILLED"
	officeDefaultPage       = 25
	officeMaxPage           = 100
	officeMaxRange          = 92 * 24 * time.Hour
	OfficeProblemsDefaultIn = 7 * 24 * time.Hour
)

var problemKinds = []string{ProblemStuckAfterWait, ProblemVanNotStowed, ProblemVanMovedEarly, ProblemFeeWithoutMaps, ProblemFailedStarts,
	ProblemCPOCannotCharge, ProblemFaultClosed, ProblemEnergyCapped, ProblemLateExtraBilled}

var (
	errOfficeQuery = func(message string) error {
		return officeAPIError(http.StatusBadRequest, "invalid_query", message)
	}
)

// OfficePerson is a customer or Driver as the office sees them.
type OfficePerson struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Phone *string   `json:"phone"`
}

// OfficeVanRef is the van now on a booking (or the last one that answered).
type OfficeVanRef struct {
	OfferID  uuid.UUID     `json:"offer_id"`
	UnitID   uuid.UUID     `json:"unit_id"`
	UnitCode string        `json:"unit_code"`
	Driver   *OfficePerson `json:"driver"`
	GivenBy  string        `json:"given_by"`
	State    string        `json:"state"`
}

// OfficeProblem is one reason a booking needs a person. At is when it was
// seen (null when not recorded); Detail is a short code or figure.
type OfficeProblem struct {
	Kind   string     `json:"kind"`
	At     *time.Time `json:"at"`
	Detail *string    `json:"detail"`
}

// OfficeBillSummary is a board row's bill.
type OfficeBillSummary struct {
	Status string  `json:"status"`
	Reason string  `json:"reason"`
	Total  *string `json:"total"`
}

// OfficeBoardItem is one booking on the board.
type OfficeBoardItem struct {
	ID              uuid.UUID          `json:"id"`
	Status          string             `json:"status"`
	Version         int64              `json:"version"`
	CreatedAt       time.Time          `json:"created_at"`
	StatusChangedAt time.Time          `json:"status_changed_at"`
	ClosedAt        *time.Time         `json:"closed_at"`
	CloseReason     *string            `json:"close_reason"`
	Zone            ZoneRef            `json:"zone"`
	Customer        OfficePerson       `json:"customer"`
	Van             *OfficeVanRef      `json:"van"`
	OpenOffers      int                `json:"open_offers"`
	Bill            *OfficeBillSummary `json:"bill"`
	Problems        []OfficeProblem    `json:"problems"`
}

// OfficeBoardQuery filters the board. Status: empty (all), OPEN, CLOSED or
// one booking status. From/To bound created_at (To exclusive). Before and
// BeforeID page (both or neither); Limit 1 to 100, default 25.
type OfficeBoardQuery struct {
	ZoneID     *uuid.UUID
	Status     string
	From       *time.Time
	To         *time.Time
	DriverID   *uuid.UUID
	CustomerID *uuid.UUID
	Before     *time.Time
	BeforeID   *uuid.UUID
	Limit      int
}

// OfficeBoardPage is one page of bookings, newest first.
type OfficeBoardPage struct {
	Items        []OfficeBoardItem `json:"items"`
	NextBefore   *time.Time        `json:"next_before"`
	NextBeforeID *uuid.UUID        `json:"next_before_id"`
	HasMore      bool              `json:"has_more"`
}

// OfficeProblemsQuery filters the problems list: bookings made in
// [From, To) (default the last 7 days, at most 92 days) with at least one
// problem, optionally of one Kind and in one Zone; paged like the board.
type OfficeProblemsQuery struct {
	ZoneID   *uuid.UUID
	Kind     string
	From     *time.Time
	To       *time.Time
	Before   *time.Time
	BeforeID *uuid.UUID
	Limit    int
}

// OfficeVanRow is one van tried on the booking, with its frozen price.
type OfficeVanRow struct {
	OfferID        uuid.UUID     `json:"offer_id"`
	UnitID         uuid.UUID     `json:"unit_id"`
	UnitCode       string        `json:"unit_code"`
	Driver         *OfficePerson `json:"driver"`
	GivenBy        string        `json:"given_by"`
	GivenByUserID  *uuid.UUID    `json:"given_by_user_id"`
	State          string        `json:"state"`
	OfferedAt      time.Time     `json:"offered_at"`
	OfferExpiresAt time.Time     `json:"offer_expires_at"`
	RespondedAt    *time.Time    `json:"responded_at"`
	DeclineReason  *string       `json:"decline_reason"`
	DispatchedAt   *time.Time    `json:"dispatched_at"`
	ArrivedAt      *time.Time    `json:"arrived_at"`
	CableStowedAt  *time.Time    `json:"cable_stowed_at"`
	MovedEarlyAt   *time.Time    `json:"moved_early_at"`
	EndedAt        *time.Time    `json:"ended_at"`
	EndReason      *string       `json:"end_reason"`
	RoadKM         *string       `json:"road_km"`
	SpareWh        int64         `json:"spare_wh"`
	Quote          OfferQuote    `json:"quote"`
}

// OfficeHoldChange is one change of the booking's wallet hold.
type OfficeHoldChange struct {
	Change    string     `json:"change"`
	OldAmount string     `json:"old_amount"`
	NewAmount string     `json:"new_amount"`
	OfferID   *uuid.UUID `json:"offer_id"`
	Reason    string     `json:"reason"`
	At        time.Time  `json:"at"`
}

// OfficeCharge is one charge under the booking.
type OfficeCharge struct {
	SessionID      uuid.UUID  `json:"session_id"`
	ChargerID      uuid.UUID  `json:"charger_id"`
	Status         string     `json:"status"`
	StartedAt      time.Time  `json:"started_at"`
	EndedAt        *time.Time `json:"ended_at"`
	EnergyWh       int64      `json:"energy_wh"`
	ClosedBy       *string    `json:"closed_by"`
	OCPPStopReason *string    `json:"ocpp_stop_reason"`
	LateStatus     *string    `json:"late_status"`
}

// OfficeLateDebit is an extra debit for a charger reading that came after
// the booking was billed.
type OfficeLateDebit struct {
	WalletTransactionID uuid.UUID `json:"wallet_transaction_id"`
	Amount              string    `json:"amount"`
	At                  time.Time `json:"at"`
}

// OfficeBookingDetail is one booking in full for the office. Never the code.
type OfficeBookingDetail struct {
	OfficeBoardItem
	CustomerWalletBalance string             `json:"customer_wallet_balance"`
	LastOutcome           *string            `json:"last_outcome"`
	PickBy                *time.Time         `json:"pick_by"`
	WaitEndsAt            *time.Time         `json:"wait_ends_at"`
	Car                   CarRef             `json:"car"`
	Place                 PlaceRef           `json:"place"`
	Vans                  []OfficeVanRow     `json:"vans"`
	Hold                  HoldView           `json:"hold"`
	HoldChanges           []OfficeHoldChange `json:"hold_changes"`
	Charging              *ChargingView      `json:"charging"`
	Charges               []OfficeCharge     `json:"charges"`
	CannotChargeReason    *string            `json:"cannot_charge_reason"`
	StoppedBy             *string            `json:"stopped_by"`
	StopReason            *string            `json:"stop_reason"`
	StopNote              *string            `json:"stop_note"`
	Bill                  *BillView          `json:"bill"`
	WalletTransactionID   *uuid.UUID         `json:"wallet_transaction_id"`
	LateDebits            []OfficeLateDebit  `json:"late_debits"`
	AllowedActions        []string           `json:"allowed_actions"`
}

// OfficeVanChoice is one ROAMING van of the booking's Zone the office could
// give the booking: eligible now or the first reason it is not, and the
// straight-line distance to the customer's pin (no maps lookup).
type OfficeVanChoice struct {
	UnitID         uuid.UUID     `json:"unit_id"`
	UnitCode       string        `json:"unit_code"`
	Driver         *OfficePerson `json:"driver"`
	Eligible       bool          `json:"eligible"`
	Reason         *string       `json:"reason"`
	StraightMeters *int          `json:"straight_meters"`
	SpareWh        int64         `json:"spare_wh"`
	PositionAt     *time.Time    `json:"position_at"`
	BatteryAt      *time.Time    `json:"battery_at"`
	// OnThisBooking: the van's latest row on this booking (OFFERED,
	// ACCEPTED, DECLINED, EXPIRED, CANCELLED or ENDED), null if never tried.
	OnThisBooking *string `json:"on_this_booking"`
}

// OfficeVanChoices is GET van choices for one booking.
type OfficeVanChoices struct {
	BookingID uuid.UUID         `json:"booking_id"`
	Status    string            `json:"status"`
	Vans      []OfficeVanChoice `json:"vans"`
}

// OfficeOfferCountsQuery: offers made in [From, To) (both required, at most
// 92 days), optionally one Zone or one Driver.
type OfficeOfferCountsQuery struct {
	From     *time.Time
	To       *time.Time
	ZoneID   *uuid.UUID
	DriverID *uuid.UUID
}

// OfficeOfferCount is one Driver's offers in the range. Offers = Accepted +
// Declined + Missed; Withdrawn (another van won, the customer or office
// cancelled, the office moved the booking) is shown apart and never
// counts against the Driver (rule 9).
type OfficeOfferCount struct {
	Driver    OfficePerson `json:"driver"`
	Offers    int          `json:"offers"`
	Accepted  int          `json:"accepted"`
	Declined  int          `json:"declined"`
	Missed    int          `json:"missed"`
	Withdrawn int          `json:"withdrawn"`
}

type OfficeOfferCounts struct {
	From  time.Time          `json:"from"`
	To    time.Time          `json:"to"`
	Items []OfficeOfferCount `json:"items"`
}

func officeLimit(limit int) (int, error) {
	if limit == 0 {
		return officeDefaultPage, nil
	}
	if limit < 1 || limit > officeMaxPage {
		return 0, errOfficeQuery("limit must be between 1 and 100.")
	}
	return limit, nil
}

func officeCursor(before *time.Time, beforeID *uuid.UUID) error {
	if (before == nil) != (beforeID == nil) {
		return errOfficeQuery("Send before and before_id together.")
	}
	return nil
}

func officeRange(from, to *time.Time, required bool, defaultSpan time.Duration, now time.Time) (time.Time, time.Time, error) {
	if required && (from == nil || to == nil) {
		return time.Time{}, time.Time{}, errOfficeQuery("Send from and to.")
	}
	end := now
	if to != nil {
		end = *to
	}
	start := end.Add(-defaultSpan)
	if from != nil {
		start = *from
	}
	if !start.Before(end) {
		return time.Time{}, time.Time{}, errOfficeQuery("from must be before to.")
	}
	if end.Sub(start) > officeMaxRange {
		return time.Time{}, time.Time{}, errOfficeQuery("The range may be at most 92 days.")
	}
	return start.UTC(), end.UTC(), nil
}

func validBoardStatus(status string) bool {
	switch status {
	case "", BoardOpen, BoardClosed, StatusPicking, StatusOffered, StatusAccepted, StatusEnRoute, StatusArrived, StatusCharging,
		StatusCompleted, StatusCancelled, StatusNoShow, StatusAbandoned, StatusFailed:
		return true
	}
	return false
}

// OfficeBoard is the booking board (cow.jobs.read): newest first, filtered
// and paged.
func (service *Service) OfficeBoard(ctx context.Context, principal auth.Principal, query OfficeBoardQuery) (OfficeBoardPage, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.officeCPO(ctx, principal, cpopermissions.CowJobsRead)
	if err != nil {
		return OfficeBoardPage{}, err
	}
	size, err := officeLimit(query.Limit)
	if err != nil {
		return OfficeBoardPage{}, err
	}
	status := strings.ToUpper(strings.TrimSpace(query.Status))
	if !validBoardStatus(status) {
		return OfficeBoardPage{}, errOfficeQuery("status must be OPEN, CLOSED or a booking status.")
	}
	if err := officeCursor(query.Before, query.BeforeID); err != nil {
		return OfficeBoardPage{}, err
	}
	if query.From != nil && query.To != nil && !query.From.Before(*query.To) {
		return OfficeBoardPage{}, errOfficeQuery("from must be before to.")
	}
	database := service.database.WithContext(ctx)
	sql := database.Model(&bookingRow{}).Where("cpo_id = ?", cpoID)
	if query.ZoneID != nil {
		sql = sql.Where("zone_id = ?", *query.ZoneID)
	}
	switch status {
	case "":
	case BoardOpen:
		sql = sql.Where("closed_at IS NULL")
	case BoardClosed:
		sql = sql.Where("closed_at IS NOT NULL")
	default:
		sql = sql.Where("status = ?", status)
	}
	if query.From != nil {
		sql = sql.Where("created_at >= ?", *query.From)
	}
	if query.To != nil {
		sql = sql.Where("created_at < ?", *query.To)
	}
	if query.CustomerID != nil {
		sql = sql.Where("customer_id = ?", *query.CustomerID)
	}
	if query.DriverID != nil {
		sql = sql.Where(`EXISTS (SELECT 1 FROM cow_roaming_booking_vans v WHERE v.cpo_id = cow_roaming_bookings.cpo_id
            AND v.booking_id = cow_roaming_bookings.id AND v.driver_id = ?)`, *query.DriverID)
	}
	if query.Before != nil {
		sql = sql.Where("(created_at, id) < (?, ?)", *query.Before, *query.BeforeID)
	}
	var rows []bookingRow
	if err := sql.Order("created_at DESC, id DESC").Limit(size + 1).Find(&rows).Error; err != nil {
		return OfficeBoardPage{}, fmt.Errorf("list bookings: %w", err)
	}
	page := OfficeBoardPage{Items: []OfficeBoardItem{}}
	if len(rows) > size {
		rows, page.HasMore = rows[:size], true
		last := rows[size-1]
		before, id := last.CreatedAt.UTC(), last.ID
		page.NextBefore, page.NextBeforeID = &before, &id
	}
	if page.Items, err = boardItems(database, cpoID, rows); err != nil {
		return OfficeBoardPage{}, err
	}
	return page, nil
}

// OfficeProblems lists bookings that need a person (cow.jobs.read). There
// is no "handled" mark (decided for v1): a booking stays listed while it is
// inside the date range.
func (service *Service) OfficeProblems(ctx context.Context, principal auth.Principal, query OfficeProblemsQuery) (OfficeBoardPage, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.officeCPO(ctx, principal, cpopermissions.CowJobsRead)
	if err != nil {
		return OfficeBoardPage{}, err
	}
	size, err := officeLimit(query.Limit)
	if err != nil {
		return OfficeBoardPage{}, err
	}
	kind := strings.ToUpper(strings.TrimSpace(query.Kind))
	if kind != "" && !containsString(problemKinds, kind) {
		return OfficeBoardPage{}, errOfficeQuery("kind is not a problem kind.")
	}
	if err := officeCursor(query.Before, query.BeforeID); err != nil {
		return OfficeBoardPage{}, err
	}
	from, to, err := officeRange(query.From, query.To, false, OfficeProblemsDefaultIn, service.now())
	if err != nil {
		return OfficeBoardPage{}, err
	}
	database := service.database.WithContext(ctx)
	scope := `cpo_id = ? AND created_at >= ? AND created_at < ?`
	args := []any{cpoID, from, to}
	if query.ZoneID != nil {
		scope += ` AND zone_id = ?`
		args = append(args, *query.ZoneID)
	}
	problems, err := loadProblems(database, scope, args)
	if err != nil {
		return OfficeBoardPage{}, err
	}
	ids := make([]uuid.UUID, 0, len(problems))
	for id, list := range problems {
		if kind == "" || hasKind(list, kind) {
			ids = append(ids, id)
		}
	}
	page := OfficeBoardPage{Items: []OfficeBoardItem{}}
	if len(ids) == 0 {
		return page, nil
	}
	sql := database.Where("cpo_id = ? AND id IN ?", cpoID, ids)
	if query.Before != nil {
		sql = sql.Where("(created_at, id) < (?, ?)", *query.Before, *query.BeforeID)
	}
	var rows []bookingRow
	if err := sql.Order("created_at DESC, id DESC").Limit(size + 1).Find(&rows).Error; err != nil {
		return OfficeBoardPage{}, fmt.Errorf("list problem bookings: %w", err)
	}
	if len(rows) > size {
		rows, page.HasMore = rows[:size], true
		last := rows[size-1]
		before, id := last.CreatedAt.UTC(), last.ID
		page.NextBefore, page.NextBeforeID = &before, &id
	}
	if page.Items, err = boardItems(database, cpoID, rows); err != nil {
		return OfficeBoardPage{}, err
	}
	return page, nil
}

func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func hasKind(list []OfficeProblem, kind string) bool {
	for _, problem := range list {
		if problem.Kind == kind {
			return true
		}
	}
	return false
}

// problemSQL finds every problem of the bookings in scope (a WHERE over
// cow_roaming_bookings). Energy capped: the bill used less energy than the
// charges delivered by the time it was billed (rule 19's meter check).
const problemSQL = `WITH b AS (SELECT * FROM cow_roaming_bookings WHERE %s)
SELECT b.id AS booking_id, 'STUCK_AFTER_WAIT' AS kind, b.stuck_told_at AS at, NULL::text AS detail FROM b WHERE b.stuck_told_at IS NOT NULL
UNION ALL
SELECT v.booking_id, 'VAN_NOT_STOWED', v.ended_at, u.code FROM b JOIN cow_roaming_booking_vans v ON v.cpo_id = b.cpo_id AND v.booking_id = b.id
    LEFT JOIN cow_units u ON u.cpo_id = v.cpo_id AND u.id = v.unit_id WHERE v.end_reason = 'STOW_TIMEOUT'
UNION ALL
SELECT v.booking_id, 'VAN_MOVED_EARLY', v.moved_early_at, u.code FROM b JOIN cow_roaming_booking_vans v ON v.cpo_id = b.cpo_id AND v.booking_id = b.id
    LEFT JOIN cow_units u ON u.cpo_id = v.cpo_id AND u.id = v.unit_id WHERE v.moved_early_at IS NOT NULL
UNION ALL
SELECT b.id, 'FEE_WITHOUT_MAPS', b.billed_at, NULL FROM b WHERE b.fee_without_maps
UNION ALL
SELECT b.id, 'FAILED_STARTS', b.closed_at, b.failed_starts::text FROM b WHERE b.failed_starts >= 3
UNION ALL
SELECT b.id, 'CPO_SIDE_CANNOT_CHARGE', b.closed_at, b.cannot_charge_reason FROM b WHERE b.cannot_charge_reason IN ('CHARGER_FAULT', 'WRONG_VAN')
UNION ALL
SELECT b.id, 'FAULT_CLOSED', b.closed_at, COALESCE(b.stop_reason, b.close_reason) FROM b
    WHERE b.bill_reason = 'CHARGED_FAULT' AND b.stopped_by IS DISTINCT FROM 'OFFICE'
UNION ALL
SELECT b.id, 'ENERGY_CAPPED', b.billed_at, b.billed_wh::text || '/' || d.wh::text FROM b
    JOIN LATERAL (SELECT SUM(GREATEST(CASE
            WHEN s.meter_stop_wh IS NOT NULL THEN GREATEST(s.meter_stop_wh,
                CASE WHEN s.late_completed_at IS NOT NULL AND s.late_completed_at <= b.billed_at THEN COALESCE(s.late_meter_stop_wh, 0) ELSE 0 END)
            ELSE COALESCE(s.latest_meter_wh, s.meter_start_wh) END - s.meter_start_wh, 0)) AS wh
        FROM charging_sessions s WHERE s.cpo_id = b.cpo_id AND s.roaming_booking_id = b.id) d ON true
    WHERE b.bill_reason IN ('CHARGED', 'CHARGED_FAULT') AND b.billed_wh IS NOT NULL AND d.wh IS NOT NULL AND b.billed_wh < d.wh
UNION ALL
SELECT w.roaming_booking_id, 'LATE_EXTRA_BILLED', w.created_at, w.amount::text FROM b
    JOIN wallet_transactions w ON w.cpo_id = b.cpo_id AND w.roaming_booking_id = b.id
    WHERE w.idempotency_key LIKE 'roaming-booking-late-%%'`

type problemRow struct {
	BookingID uuid.UUID  `gorm:"column:booking_id"`
	Kind      string     `gorm:"column:kind"`
	At        *time.Time `gorm:"column:at"`
	Detail    *string    `gorm:"column:detail"`
}

func loadProblems(database *gorm.DB, scope string, args []any) (map[uuid.UUID][]OfficeProblem, error) {
	var rows []problemRow
	if err := database.Raw(fmt.Sprintf(problemSQL, scope), args...).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load booking problems: %w", err)
	}
	result := map[uuid.UUID][]OfficeProblem{}
	for _, row := range rows {
		problem := OfficeProblem{Kind: row.Kind, Detail: row.Detail}
		if row.At != nil {
			at := row.At.UTC()
			problem.At = &at
		}
		result[row.BookingID] = append(result[row.BookingID], problem)
	}
	for id := range result {
		list := result[id]
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].At == nil || list[j].At == nil {
				return list[j].At == nil && list[i].At != nil
			}
			return list[i].At.Before(*list[j].At)
		})
	}
	return result, nil
}

type personRow struct {
	ID    uuid.UUID `gorm:"column:id"`
	Name  string    `gorm:"column:name"`
	Phone *string   `gorm:"column:phone"`
}

func peopleByID(rows []personRow) map[uuid.UUID]OfficePerson {
	result := map[uuid.UUID]OfficePerson{}
	for _, row := range rows {
		result[row.ID] = OfficePerson{ID: row.ID, Name: row.Name, Phone: row.Phone}
	}
	return result
}

func loadCustomers(database *gorm.DB, cpoID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]OfficePerson, error) {
	var rows []personRow
	if len(ids) > 0 {
		if err := database.Raw(`SELECT id, full_name AS name, phone FROM customers WHERE cpo_id = ? AND id IN ?`, cpoID, ids).Scan(&rows).Error; err != nil {
			return nil, fmt.Errorf("load customers: %w", err)
		}
	}
	return peopleByID(rows), nil
}

func loadDrivers(database *gorm.DB, cpoID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]OfficePerson, error) {
	var rows []personRow
	if len(ids) > 0 {
		if err := database.Raw(`SELECT a.id, a.full_name AS name, COALESCE(NULLIF(btrim(a.phone), ''), app.phone) AS phone
            FROM cow_driver_accounts a
            LEFT JOIN LATERAL (SELECT phone FROM cow_driver_applications
                WHERE cpo_id = a.cpo_id AND driver_id = a.id ORDER BY attempt_no DESC LIMIT 1) app ON true
            WHERE a.cpo_id = ? AND a.id IN ?`, cpoID, ids).Scan(&rows).Error; err != nil {
			return nil, fmt.Errorf("load drivers: %w", err)
		}
	}
	return peopleByID(rows), nil
}

func personRef(people map[uuid.UUID]OfficePerson, id uuid.UUID) *OfficePerson {
	if person, ok := people[id]; ok {
		return &person
	}
	return &OfficePerson{ID: id}
}

// boardItems builds board rows for a page of bookings with a fixed number
// of queries (not one per row).
func boardItems(database *gorm.DB, cpoID uuid.UUID, rows []bookingRow) ([]OfficeBoardItem, error) {
	items := make([]OfficeBoardItem, 0, len(rows))
	if len(rows) == 0 {
		return items, nil
	}
	ids := make([]uuid.UUID, 0, len(rows))
	customerIDs := []uuid.UUID{}
	zoneIDs := []uuid.UUID{}
	for _, row := range rows {
		ids = append(ids, row.ID)
		customerIDs = append(customerIDs, row.CustomerID)
		zoneIDs = append(zoneIDs, row.ZoneID)
	}
	customers, err := loadCustomers(database, cpoID, customerIDs)
	if err != nil {
		return nil, err
	}
	var zones []struct {
		ID   uuid.UUID `gorm:"column:id"`
		Name string    `gorm:"column:name"`
	}
	if err := database.Raw(`SELECT id, name FROM cow_zones WHERE cpo_id = ? AND id IN ?`, cpoID, zoneIDs).Scan(&zones).Error; err != nil {
		return nil, fmt.Errorf("load zones: %w", err)
	}
	zoneNames := map[uuid.UUID]string{}
	for _, zone := range zones {
		zoneNames[zone.ID] = zone.Name
	}
	var vans []vanRow
	if err := database.Where("cpo_id = ? AND booking_id IN ?", cpoID, ids).Order("offered_at, created_at").Find(&vans).Error; err != nil {
		return nil, fmt.Errorf("load booking vans: %w", err)
	}
	codes, err := unitCodes(database, cpoID, vans)
	if err != nil {
		return nil, err
	}
	driverIDs := []uuid.UUID{}
	for _, van := range vans {
		driverIDs = append(driverIDs, van.DriverID)
	}
	drivers, err := loadDrivers(database, cpoID, driverIDs)
	if err != nil {
		return nil, err
	}
	byBooking := map[uuid.UUID][]vanRow{}
	for _, van := range vans {
		byBooking[van.BookingID] = append(byBooking[van.BookingID], van)
	}
	problems, err := loadProblems(database, `cpo_id = ? AND id IN ?`, []any{cpoID, ids})
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		item := OfficeBoardItem{ID: row.ID, Status: row.Status, Version: row.Version, CreatedAt: row.CreatedAt.UTC(),
			StatusChangedAt: row.StatusChangedAt.UTC(), ClosedAt: utcPointer(row.ClosedAt), CloseReason: row.CloseReason,
			Zone: ZoneRef{ID: row.ZoneID, Name: zoneNames[row.ZoneID]}, Customer: *personRef(customers, row.CustomerID),
			Problems: problems[row.ID]}
		if item.Problems == nil {
			item.Problems = []OfficeProblem{}
		}
		var current *vanRow
		for index := range byBooking[row.ID] {
			van := &byBooking[row.ID][index]
			if van.State == VanOffered {
				item.OpenOffers++
			}
			if van.State == VanAccepted || (van.RespondedAt != nil && van.State != VanDeclined) {
				current = van // the last van that accepted (rows are oldest first)
			}
		}
		if current != nil {
			item.Van = &OfficeVanRef{OfferID: current.ID, UnitID: current.UnitID, UnitCode: codes[current.UnitID],
				Driver: personRef(drivers, current.DriverID), GivenBy: current.GivenBy, State: current.State}
		}
		if row.BillStatus != nil {
			bill := &OfficeBillSummary{Status: *row.BillStatus}
			if row.BillReason != nil {
				bill.Reason = *row.BillReason
			}
			if row.BillTotal != nil {
				total := fixed(*row.BillTotal, 2)
				bill.Total = &total
			}
			item.Bill = bill
		}
		items = append(items, item)
	}
	return items, nil
}

// OfficeBooking is one booking in full for the office (cow.jobs.read):
// every van tried with its frozen price and answers, the hold and its
// changes, the charges, the bill, late debits and the problems. The
// customer's 6-digit code is never included.
func (service *Service) OfficeBooking(ctx context.Context, principal auth.Principal, bookingID uuid.UUID) (OfficeBookingDetail, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.officeCPO(ctx, principal, cpopermissions.CowJobsRead)
	if err != nil {
		return OfficeBookingDetail{}, err
	}
	database := service.database.WithContext(ctx)
	booking, err := loadOfficeBooking(database, cpoID, bookingID, false)
	if err != nil {
		return OfficeBookingDetail{}, err
	}
	detail, err := service.officeDetail(database, booking)
	return detail, officeErr(err)
}

func (service *Service) officeDetail(database *gorm.DB, booking bookingRow) (OfficeBookingDetail, error) {
	items, err := boardItems(database, booking.CPOID, []bookingRow{booking})
	if err != nil {
		return OfficeBookingDetail{}, err
	}
	shared, err := service.bookingViewFor(database, booking, false)
	if err != nil {
		return OfficeBookingDetail{}, err
	}
	detail := OfficeBookingDetail{OfficeBoardItem: items[0], LastOutcome: booking.LastOutcome, PickBy: shared.PickBy, WaitEndsAt: shared.WaitEndsAt,
		Car: shared.Car, Place: shared.Place, Hold: shared.Hold, Charging: shared.Charging, CannotChargeReason: booking.CannotChargeReason,
		StoppedBy: booking.StoppedBy, StopReason: booking.StopReason, StopNote: booking.StopNote, Bill: shared.Bill,
		WalletTransactionID: booking.WalletTransactionID, Vans: []OfficeVanRow{}, HoldChanges: []OfficeHoldChange{},
		Charges: []OfficeCharge{}, LateDebits: []OfficeLateDebit{}, AllowedActions: []string{}, CustomerWalletBalance: "0.00"}
	var balances []decimal.Decimal
	if err := database.Raw(`SELECT balance FROM wallets WHERE cpo_id = ? AND id = ?`, booking.CPOID, booking.WalletID).Scan(&balances).Error; err != nil {
		return detail, fmt.Errorf("load wallet: %w", err)
	}
	if len(balances) == 1 {
		detail.CustomerWalletBalance = fixed(balances[0], 2)
	}
	vans, err := loadVans(database, booking.CPOID, booking.ID, nil, false)
	if err != nil {
		return detail, err
	}
	sort.SliceStable(vans, func(i, j int) bool { return vanOlder(vans[i], vans[j]) })
	codes, err := unitCodes(database, booking.CPOID, vans)
	if err != nil {
		return detail, err
	}
	driverIDs := []uuid.UUID{}
	for _, van := range vans {
		driverIDs = append(driverIDs, van.DriverID)
	}
	drivers, err := loadDrivers(database, booking.CPOID, driverIDs)
	if err != nil {
		return detail, err
	}
	for _, van := range vans {
		km, _ := roadOf(van)
		detail.Vans = append(detail.Vans, OfficeVanRow{OfferID: van.ID, UnitID: van.UnitID, UnitCode: codes[van.UnitID],
			Driver: personRef(drivers, van.DriverID), GivenBy: van.GivenBy, GivenByUserID: van.GivenByUserID, State: van.State,
			OfferedAt: van.OfferedAt.UTC(), OfferExpiresAt: van.OfferExpiresAt.UTC(), RespondedAt: utcPointer(van.RespondedAt), DeclineReason: van.DeclineReason,
			DispatchedAt: utcPointer(van.DispatchedAt), ArrivedAt: utcPointer(van.ArrivedAt), CableStowedAt: utcPointer(van.CableStowedAt), MovedEarlyAt: utcPointer(van.MovedEarlyAt),
			EndedAt: utcPointer(van.EndedAt), EndReason: van.EndReason, RoadKM: km, SpareWh: van.SpareWh, Quote: offerQuote(van)})
	}
	var changes []struct {
		Change    string          `gorm:"column:change"`
		OldAmount decimal.Decimal `gorm:"column:old_amount"`
		NewAmount decimal.Decimal `gorm:"column:new_amount"`
		VanID     *uuid.UUID      `gorm:"column:booking_van_id"`
		Reason    string          `gorm:"column:reason"`
		ChangedAt time.Time       `gorm:"column:changed_at"`
	}
	if err := database.Raw(`SELECT c.change, c.old_amount, c.new_amount, c.booking_van_id, c.reason, c.changed_at
        FROM cow_roaming_booking_hold_changes c JOIN cow_roaming_booking_holds h ON h.cpo_id = c.cpo_id AND h.id = c.hold_id
        WHERE h.cpo_id = ? AND h.booking_id = ? ORDER BY c.hold_version`, booking.CPOID, booking.ID).Scan(&changes).Error; err != nil {
		return detail, fmt.Errorf("load hold changes: %w", err)
	}
	for _, change := range changes {
		detail.HoldChanges = append(detail.HoldChanges, OfficeHoldChange{Change: change.Change, OldAmount: fixed(change.OldAmount, 2),
			NewAmount: fixed(change.NewAmount, 2), OfferID: change.VanID, Reason: change.Reason, At: change.ChangedAt.UTC()})
	}
	facts, err := loadChargeFacts(database, booking)
	if err != nil {
		return detail, err
	}
	for _, session := range facts.sessions {
		detail.Charges = append(detail.Charges, OfficeCharge{SessionID: session.ID, ChargerID: session.ChargerID, Status: session.Status,
			StartedAt: session.StartTime.UTC(), EndedAt: utcPointer(session.EndTime), EnergyWh: session.deliveredWh(), ClosedBy: session.ClosedBy,
			OCPPStopReason: session.OCPPStopReason, LateStatus: session.LateStatus})
	}
	var late []struct {
		ID        uuid.UUID       `gorm:"column:id"`
		Amount    decimal.Decimal `gorm:"column:amount"`
		CreatedAt time.Time       `gorm:"column:created_at"`
	}
	if err := database.Raw(`SELECT id, amount, created_at FROM wallet_transactions WHERE cpo_id = ? AND roaming_booking_id = ?
        AND idempotency_key LIKE 'roaming-booking-late-%' ORDER BY created_at, id`, booking.CPOID, booking.ID).Scan(&late).Error; err != nil {
		return detail, fmt.Errorf("load late debits: %w", err)
	}
	for _, row := range late {
		detail.LateDebits = append(detail.LateDebits, OfficeLateDebit{WalletTransactionID: row.ID, Amount: fixed(row.Amount, 2), At: row.CreatedAt.UTC()})
	}
	detail.AllowedActions = officeActions(booking, vans, facts)
	return detail, nil
}

// vanOlder orders a booking's van rows oldest offer first.
func vanOlder(a, b vanRow) bool {
	if !a.OfferedAt.Equal(b.OfferedAt) {
		return a.OfferedAt.Before(b.OfferedAt)
	}
	return a.CreatedAt.Before(b.CreatedAt)
}

// officeActions: assign at the van list; reassign until the van arrives;
// cancel before the first charge starts; stop while a charge runs (with the
// existing CPO close of that charge).
func officeActions(booking bookingRow, vans []vanRow, facts chargeFacts) []string {
	actions := []string{}
	if !booking.open() {
		return actions
	}
	if booking.Status == StatusPicking {
		actions = append(actions, OfficeActionAssign)
	}
	if booking.Status == StatusAccepted || booking.Status == StatusEnRoute {
		for _, van := range vans {
			if van.State == VanAccepted && van.ArrivedAt == nil {
				actions = append(actions, OfficeActionReassign)
			}
		}
	}
	switch booking.Status {
	case StatusPicking, StatusOffered, StatusAccepted, StatusEnRoute, StatusArrived:
		if !facts.started() && !facts.busy() {
			actions = append(actions, OfficeActionCancel)
		}
	}
	if facts.running != nil {
		actions = append(actions, OfficeActionStopCharge)
	}
	return actions
}

// OfficeVanChoices lists the ROAMING vans of the booking's Zone for an
// office assign or reassign (cow.jobs.read; Stop C point 5): eligible ones
// first by straight-line distance to the customer's pin, then the others
// with the first reason they cannot go. No maps lookup is made; the assign
// makes one for the van chosen. Vans that already said no or missed this
// booking are listed (the office may give them again).
func (service *Service) OfficeVanChoices(ctx context.Context, principal auth.Principal, bookingID uuid.UUID) (OfficeVanChoices, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.officeCPO(ctx, principal, cpopermissions.CowJobsRead)
	if err != nil {
		return OfficeVanChoices{}, err
	}
	database := service.database.WithContext(ctx)
	booking, err := loadOfficeBooking(database, cpoID, bookingID, false)
	if err != nil {
		return OfficeVanChoices{}, err
	}
	result := OfficeVanChoices{BookingID: booking.ID, Status: booking.Status, Vans: []OfficeVanChoice{}}
	if !booking.open() {
		return result, nil
	}
	snapshot, err := booking.serviceContext()
	if err != nil {
		return OfficeVanChoices{}, err
	}
	car, err := carFromSnapshot(snapshot.Vehicle)
	if err != nil {
		return OfficeVanChoices{}, officeErr(err)
	}
	settings, err := cowpricing.LoadRoamingSettings(database, cpoID, booking.ZoneID)
	if err != nil {
		return OfficeVanChoices{}, err
	}
	now := service.now()
	vans, err := cowfleet.RoamingVans(database, cowfleet.RoamingEligibilityInput{CPOID: cpoID, ZoneID: booking.ZoneID,
		CarConnectorTypes: car.ConnectorTypes, Settings: settings, Now: now})
	if err != nil {
		return OfficeVanChoices{}, err
	}
	tried, err := loadVans(database, cpoID, booking.ID, nil, false)
	if err != nil {
		return OfficeVanChoices{}, err
	}
	sort.SliceStable(tried, func(i, j int) bool { return vanOlder(tried[i], tried[j]) })
	latest := map[uuid.UUID]string{}
	for _, van := range tried {
		latest[van.UnitID] = van.State
	}
	driverIDs := []uuid.UUID{}
	for _, van := range vans {
		if van.DriverID != nil {
			driverIDs = append(driverIDs, *van.DriverID)
		}
	}
	drivers, err := loadDrivers(database, cpoID, driverIDs)
	if err != nil {
		return OfficeVanChoices{}, err
	}
	pin := maps.Point{Latitude: booking.ServiceLatitude, Longitude: booking.ServiceLongitude}
	for _, van := range vans {
		choice := OfficeVanChoice{UnitID: van.UnitID, UnitCode: van.UnitCode, Eligible: van.Eligible, SpareWh: van.SpareWh,
			PositionAt: utcPointer(van.PositionAt), BatteryAt: utcPointer(van.BatteryAt)}
		if van.DriverID != nil {
			choice.Driver = personRef(drivers, *van.DriverID)
		}
		if !van.Eligible {
			reason := van.Reason
			choice.Reason = &reason
		}
		if van.Latitude != nil && van.Longitude != nil {
			meters := int(math.Round(maps.StraightLineMeters(maps.Point{Latitude: *van.Latitude, Longitude: *van.Longitude}, pin)))
			choice.StraightMeters = &meters
		}
		if state, ok := latest[van.UnitID]; ok {
			value := state
			choice.OnThisBooking = &value
		}
		result.Vans = append(result.Vans, choice)
	}
	sort.SliceStable(result.Vans, func(i, j int) bool {
		a, b := result.Vans[i], result.Vans[j]
		if a.Eligible != b.Eligible {
			return a.Eligible
		}
		if (a.StraightMeters == nil) != (b.StraightMeters == nil) {
			return a.StraightMeters != nil
		}
		if a.StraightMeters != nil && *a.StraightMeters != *b.StraightMeters {
			return *a.StraightMeters < *b.StraightMeters
		}
		return a.UnitCode < b.UnitCode
	})
	return result, nil
}

// OfficeDriverOfferCounts counts each Driver's van booking offers made in a
// date range (cow.jobs.read): accepted, declined and missed; withdrawn
// offers are shown apart and never count against the Driver (rule 9).
func (service *Service) OfficeDriverOfferCounts(ctx context.Context, principal auth.Principal, query OfficeOfferCountsQuery) (OfficeOfferCounts, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.officeCPO(ctx, principal, cpopermissions.CowJobsRead)
	if err != nil {
		return OfficeOfferCounts{}, err
	}
	from, to, err := officeRange(query.From, query.To, true, 0, service.now())
	if err != nil {
		return OfficeOfferCounts{}, err
	}
	database := service.database.WithContext(ctx)
	sql := `SELECT v.driver_id,
            COUNT(*) FILTER (WHERE v.responded_at IS NOT NULL AND v.state <> 'DECLINED') AS accepted,
            COUNT(*) FILTER (WHERE v.state = 'DECLINED') AS declined,
            COUNT(*) FILTER (WHERE v.state = 'EXPIRED') AS missed,
            COUNT(*) FILTER (WHERE v.responded_at IS NULL AND v.state IN ('CANCELLED', 'ENDED')) AS withdrawn
        FROM cow_roaming_booking_vans v JOIN cow_roaming_bookings b ON b.cpo_id = v.cpo_id AND b.id = v.booking_id
        WHERE v.cpo_id = ? AND v.offered_at >= ? AND v.offered_at < ? AND v.state <> 'OFFERED'`
	args := []any{cpoID, from, to}
	if query.ZoneID != nil {
		sql += ` AND b.zone_id = ?`
		args = append(args, *query.ZoneID)
	}
	if query.DriverID != nil {
		sql += ` AND v.driver_id = ?`
		args = append(args, *query.DriverID)
	}
	sql += ` GROUP BY v.driver_id`
	var rows []struct {
		DriverID  uuid.UUID `gorm:"column:driver_id"`
		Accepted  int       `gorm:"column:accepted"`
		Declined  int       `gorm:"column:declined"`
		Missed    int       `gorm:"column:missed"`
		Withdrawn int       `gorm:"column:withdrawn"`
	}
	if err := database.Raw(sql, args...).Scan(&rows).Error; err != nil {
		return OfficeOfferCounts{}, fmt.Errorf("count driver offers: %w", err)
	}
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.DriverID)
	}
	drivers, err := loadDrivers(database, cpoID, ids)
	if err != nil {
		return OfficeOfferCounts{}, err
	}
	result := OfficeOfferCounts{From: from, To: to, Items: make([]OfficeOfferCount, 0, len(rows))}
	for _, row := range rows {
		result.Items = append(result.Items, OfficeOfferCount{Driver: *personRef(drivers, row.DriverID),
			Offers: row.Accepted + row.Declined + row.Missed, Accepted: row.Accepted, Declined: row.Declined, Missed: row.Missed, Withdrawn: row.Withdrawn})
	}
	sort.SliceStable(result.Items, func(i, j int) bool {
		if result.Items[i].Driver.Name != result.Items[j].Driver.Name {
			return result.Items[i].Driver.Name < result.Items[j].Driver.Name
		}
		return result.Items[i].Driver.ID.String() < result.Items[j].Driver.ID.String()
	})
	return result, nil
}
