package roaming

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/google/uuid"
)

// How one offer to a Driver went. WITHDRAWN never counts against the Driver
// (rule 9); WAITING is an offer that is still open.
const (
	OfferOutcomeAccepted  = "ACCEPTED"
	OfferOutcomeDeclined  = "DECLINED"
	OfferOutcomeMissed    = "MISSED"
	OfferOutcomeWithdrawn = "WITHDRAWN"
	OfferOutcomeWaiting   = "WAITING"
)

// officeOffersDefaultIn is the range used when from is not sent.
const officeOffersDefaultIn = 30 * 24 * time.Hour

// offerOutcomeSQL holds each outcome's rows, on alias v. The first four are
// OfficeDriverOfferCounts' own conditions.
var offerOutcomeSQL = map[string]string{
	OfferOutcomeAccepted:  "v.responded_at IS NOT NULL AND v.state <> 'DECLINED'",
	OfferOutcomeDeclined:  "v.state = 'DECLINED'",
	OfferOutcomeMissed:    "v.state = 'EXPIRED'",
	OfferOutcomeWithdrawn: "v.responded_at IS NULL AND v.state IN ('CANCELLED', 'ENDED')",
	OfferOutcomeWaiting:   "v.state = 'OFFERED'",
}

func offerOutcome(van vanRow) string {
	switch {
	case van.State == VanDeclined:
		return OfferOutcomeDeclined
	case van.State == VanExpired:
		return OfferOutcomeMissed
	case van.State == VanOffered:
		return OfferOutcomeWaiting
	case van.RespondedAt != nil:
		return OfferOutcomeAccepted
	}
	return OfferOutcomeWithdrawn
}

// OfficeOffersQuery: one Driver's offers made in [From, To), by default the
// last 30 days and at most 92, optionally one Outcome; paged like the board.
type OfficeOffersQuery struct {
	Outcome  string
	From     *time.Time
	To       *time.Time
	Before   *time.Time
	BeforeID *uuid.UUID
	Limit    int
}

// OfficeOfferItem is one offer made to the Driver. ResponseSeconds is how
// long the Driver took to accept or decline. EndReason and EndedAt say how
// the Driver's part ended (null while it goes on); BookingCloseReason how
// the whole booking closed, null while it is open.
type OfficeOfferItem struct {
	OfferID            uuid.UUID    `json:"offer_id"`
	BookingID          uuid.UUID    `json:"booking_id"`
	BookingStatus      string       `json:"booking_status"`
	BookingCloseReason *string      `json:"booking_close_reason"`
	Customer           OfficePerson `json:"customer"`
	Area               string       `json:"area"`
	Zone               ZoneRef      `json:"zone"`
	Van                JobPlace     `json:"van"`
	GivenBy            string       `json:"given_by"`
	OfferedAt          time.Time    `json:"offered_at"`
	ExpiresAt          time.Time    `json:"expires_at"`
	Outcome            string       `json:"outcome"`
	RespondedAt        *time.Time   `json:"responded_at"`
	ResponseSeconds    *int64       `json:"response_seconds"`
	DeclineReason      *string      `json:"decline_reason"`
	EndedAt            *time.Time   `json:"ended_at"`
	EndReason          *string      `json:"end_reason"`
}

// OfficeOffersPage is one page of a Driver's offers, newest first. Totals
// covers the whole range, whatever the outcome filter and page.
type OfficeOffersPage struct {
	From         time.Time         `json:"from"`
	To           time.Time         `json:"to"`
	Totals       OfficeOfferCount  `json:"totals"`
	Items        []OfficeOfferItem `json:"items"`
	NextBefore   *time.Time        `json:"next_before"`
	NextBeforeID *uuid.UUID        `json:"next_before_id"`
	HasMore      bool              `json:"has_more"`
}

// OfficeDriverOffers lists the van booking offers made to one Driver
// (cow.jobs.read).
func (service *Service) OfficeDriverOffers(ctx context.Context, principal auth.Principal, driverID uuid.UUID, query OfficeOffersQuery) (OfficeOffersPage, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.officeCPO(ctx, principal, cpopermissions.CowJobsRead)
	if err != nil {
		return OfficeOffersPage{}, err
	}
	condition, ok := "", true
	if outcome := strings.ToUpper(strings.TrimSpace(query.Outcome)); outcome != "" {
		if condition, ok = offerOutcomeSQL[outcome]; !ok {
			return OfficeOffersPage{}, errOfficeQuery("outcome must be ACCEPTED, DECLINED, MISSED, WITHDRAWN or WAITING.")
		}
	}
	from, to, err := officeRange(query.From, query.To, false, officeOffersDefaultIn, service.now())
	if err != nil {
		return OfficeOffersPage{}, err
	}
	if err := officeCursor(query.Before, query.BeforeID); err != nil {
		return OfficeOffersPage{}, err
	}
	limit, err := officeLimit(query.Limit)
	if err != nil {
		return OfficeOffersPage{}, err
	}
	database := service.database.WithContext(ctx)
	drivers, err := loadDrivers(database, cpoID, []uuid.UUID{driverID})
	if err != nil {
		return OfficeOffersPage{}, err
	}
	driver, ok := drivers[driverID]
	if !ok {
		return OfficeOffersPage{}, officeAPIError(http.StatusNotFound, "driver_not_found", "Driver not found.")
	}
	page := OfficeOffersPage{From: from, To: to, Totals: OfficeOfferCount{Driver: driver}, Items: []OfficeOfferItem{}}
	counts, err := service.OfficeDriverOfferCounts(ctx, principal, OfficeOfferCountsQuery{From: &from, To: &to, DriverID: &driverID})
	if err != nil {
		return OfficeOffersPage{}, err
	}
	if len(counts.Items) == 1 {
		page.Totals = counts.Items[0]
	}

	var vans []vanRow
	q := database.Table("cow_roaming_booking_vans v").Select("v.*").
		Where("v.cpo_id = ? AND v.driver_id = ? AND v.offered_at >= ? AND v.offered_at < ?", cpoID, driverID, from, to)
	if condition != "" {
		q = q.Where("(" + condition + ")")
	}
	if query.Before != nil {
		q = q.Where("(v.offered_at, v.id) < (?, ?)", query.Before.UTC(), *query.BeforeID)
	}
	if err := q.Order("v.offered_at DESC, v.id DESC").Limit(limit + 1).Scan(&vans).Error; err != nil {
		return OfficeOffersPage{}, fmt.Errorf("list driver offers: %w", err)
	}
	if len(vans) > limit {
		vans, page.HasMore = vans[:limit], true
		at, id := vans[limit-1].OfferedAt.UTC(), vans[limit-1].ID
		page.NextBefore, page.NextBeforeID = &at, &id
	}
	if len(vans) == 0 {
		return page, nil
	}

	bookingIDs, unitIDs := make([]uuid.UUID, 0, len(vans)), make([]uuid.UUID, 0, len(vans))
	for _, van := range vans {
		bookingIDs, unitIDs = append(bookingIDs, van.BookingID), append(unitIDs, van.UnitID)
	}
	var rows []bookingRow
	if err := database.Where("cpo_id = ? AND id IN ?", cpoID, bookingIDs).Find(&rows).Error; err != nil {
		return OfficeOffersPage{}, fmt.Errorf("load offer bookings: %w", err)
	}
	bookings := map[uuid.UUID]bookingRow{}
	customerIDs, zoneIDs := []uuid.UUID{}, []uuid.UUID{}
	for _, row := range rows {
		bookings[row.ID] = row
		customerIDs, zoneIDs = append(customerIDs, row.CustomerID), append(zoneIDs, row.ZoneID)
	}
	customers, err := loadCustomers(database, cpoID, customerIDs)
	if err != nil {
		return OfficeOffersPage{}, err
	}
	var names []struct {
		ID   uuid.UUID `gorm:"column:id"`
		Name string    `gorm:"column:name"`
	}
	if err := database.Raw(`SELECT id, name FROM cow_zones WHERE cpo_id = ? AND id IN ?
        UNION ALL SELECT id, code FROM cow_units WHERE cpo_id = ? AND id IN ?`, cpoID, zoneIDs, cpoID, unitIDs).Scan(&names).Error; err != nil {
		return OfficeOffersPage{}, fmt.Errorf("load offer places: %w", err)
	}
	places := map[uuid.UUID]string{}
	for _, row := range names {
		places[row.ID] = row.Name
	}
	for _, van := range vans {
		booking, ok := bookings[van.BookingID]
		if !ok {
			return OfficeOffersPage{}, fmt.Errorf("driver offer %s: booking missing", van.ID)
		}
		snapshot, err := booking.serviceContext()
		if err != nil {
			return OfficeOffersPage{}, err
		}
		item := OfficeOfferItem{OfferID: van.ID, BookingID: booking.ID, BookingStatus: booking.Status, BookingCloseReason: booking.CloseReason,
			Customer: *personRef(customers, booking.CustomerID), Area: area(snapshot.Address.Locality, snapshot.Address.City),
			Zone: ZoneRef{ID: booking.ZoneID, Name: places[booking.ZoneID]}, Van: JobPlace{ID: van.UnitID, Name: places[van.UnitID]}, GivenBy: van.GivenBy,
			OfferedAt: van.OfferedAt.UTC(), ExpiresAt: van.OfferExpiresAt.UTC(), Outcome: offerOutcome(van), RespondedAt: utcPointer(van.RespondedAt),
			DeclineReason: van.DeclineReason, EndedAt: utcPointer(van.EndedAt), EndReason: van.EndReason}
		if van.RespondedAt != nil {
			seconds := int64(math.Round(van.RespondedAt.Sub(van.OfferedAt).Seconds()))
			item.ResponseSeconds = &seconds
		}
		page.Items = append(page.Items, item)
	}
	return page, nil
}
