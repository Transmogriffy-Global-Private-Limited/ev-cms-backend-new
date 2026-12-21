package roaming

import (
	"context"
	"fmt"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// DriverJobsPageSize is how many past jobs one page holds.
const DriverJobsPageSize = 20

// DriverJobView is one van booking the Driver accepted and that is over for
// that Driver. It carries what the Driver did, never money and never the
// customer's name, phone or address.
type DriverJobView struct {
	JobID     uuid.UUID `json:"job_id"`
	BookingID uuid.UUID `json:"booking_id"`
	Zone      JobPlace  `json:"zone"`
	Van       JobPlace  `json:"van"`
	// GivenBy is CUSTOMER (the customer picked the van) or OFFICE.
	GivenBy    string     `json:"given_by"`
	OfferedAt  time.Time  `json:"offered_at"`
	AcceptedAt time.Time  `json:"accepted_at"`
	SetOffAt   *time.Time `json:"set_off_at"`
	ArrivedAt  *time.Time `json:"arrived_at"`
	EndedAt    time.Time  `json:"ended_at"`
	// EndReason is why this Driver's part ended (for example CABLE_STOWED,
	// CUSTOMER_CANCELLED, OFFICE_REASSIGNED); BookingCloseReason is how the
	// booking closed, null while the booking is still open for another van.
	EndReason          string  `json:"end_reason"`
	BookingCloseReason *string `json:"booking_close_reason"`
	// RoadKM is the road distance quoted at the offer, only when the maps
	// provider allows storing it.
	RoadKM *string `json:"road_km"`
	// Charges and EnergyWh count only the charges made on this van.
	Charges  int   `json:"charges"`
	EnergyWh int64 `json:"energy_wh"`
}

// JobPlace names a Zone or van.
type JobPlace struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

// DriverJobsView is one page of the Driver's past jobs, newest offer first.
type DriverJobsView struct {
	Items        []DriverJobView `json:"items"`
	HasMore      bool            `json:"has_more"`
	NextBefore   *time.Time      `json:"next_before"`
	NextBeforeID *uuid.UUID      `json:"next_before_id"`
}

// pastJobVanStates are the van row states a job can end in after the
// Driver's accept (a declined offer is not a job; an accepted row stays
// ACCEPTED until "cable stowed" and is the current job).
var pastJobVanStates = []string{VanEnded, VanCancelled}

// ListDriverJobs is GET /api/v1/driver/roaming/jobs: the signed-in Driver's
// past jobs in their own CPO. Send next_before and next_before_id of a page
// to get the one after it.
func (service *Service) ListDriverJobs(ctx context.Context, principal driverauth.Principal, query HistoryQuery) (DriverJobsView, error) {
	ctx = requireContext(ctx)
	if (query.Before == nil) != (query.BeforeID == nil) {
		return DriverJobsView{}, errHistoryCursor
	}
	database := service.database.WithContext(ctx)
	var vans []vanRow
	q := database.Where("cpo_id = ? AND driver_id = ? AND state IN ? AND responded_at IS NOT NULL", principal.CPOID, principal.DriverID, pastJobVanStates)
	if query.Before != nil {
		q = q.Where("(offered_at, id) < (?, ?)", query.Before.UTC(), *query.BeforeID)
	}
	if err := q.Order("offered_at DESC, id DESC").Limit(DriverJobsPageSize + 1).Find(&vans).Error; err != nil {
		return DriverJobsView{}, fmt.Errorf("list driver jobs: %w", err)
	}
	view := DriverJobsView{Items: []DriverJobView{}, HasMore: len(vans) > DriverJobsPageSize}
	if view.HasMore {
		vans = vans[:DriverJobsPageSize]
	}
	for _, van := range vans {
		item, err := pastDriverJob(database, van)
		if err != nil {
			return DriverJobsView{}, err
		}
		view.Items = append(view.Items, item)
	}
	if view.HasMore {
		last := vans[len(vans)-1]
		at, id := last.OfferedAt.UTC(), last.ID
		view.NextBefore, view.NextBeforeID = &at, &id
	}
	return view, nil
}

func pastDriverJob(tx *gorm.DB, van vanRow) (DriverJobView, error) {
	booking, ok, err := loadBooking(tx, van.CPOID, van.BookingID, false)
	if err != nil {
		return DriverJobView{}, err
	}
	if !ok {
		return DriverJobView{}, fmt.Errorf("driver job %s: booking missing", van.ID)
	}
	var place struct {
		ZoneName  string    `gorm:"column:zone_name"`
		UnitCode  string    `gorm:"column:unit_code"`
		ChargerID uuid.UUID `gorm:"column:charger_id"`
	}
	if err := tx.Raw(`SELECT z.name AS zone_name, u.code AS unit_code, u.charger_id
        FROM cow_units u JOIN cow_zones z ON z.cpo_id = u.cpo_id AND z.id = ?
        WHERE u.cpo_id = ? AND u.id = ?`, booking.ZoneID, van.CPOID, van.UnitID).Scan(&place).Error; err != nil {
		return DriverJobView{}, fmt.Errorf("load driver job places: %w", err)
	}
	facts, err := loadChargeFacts(tx, booking)
	if err != nil {
		return DriverJobView{}, err
	}
	item := DriverJobView{
		JobID: van.ID, BookingID: booking.ID,
		Zone:      JobPlace{ID: booking.ZoneID, Name: place.ZoneName},
		Van:       JobPlace{ID: van.UnitID, Name: place.UnitCode},
		GivenBy:   van.GivenBy,
		OfferedAt: van.OfferedAt.UTC(), AcceptedAt: van.RespondedAt.UTC(),
		SetOffAt: utcPointer(van.DispatchedAt), ArrivedAt: utcPointer(van.ArrivedAt),
		BookingCloseReason: booking.CloseReason,
	}
	if van.EndedAt != nil {
		item.EndedAt = van.EndedAt.UTC()
	}
	if van.EndReason != nil {
		item.EndReason = *van.EndReason
	}
	item.RoadKM, _ = roadOf(van)
	for _, session := range facts.sessions {
		if session.ChargerID == place.ChargerID {
			item.Charges++
			item.EnergyWh += session.deliveredWh()
		}
	}
	return item, nil
}

func utcPointer(at *time.Time) *time.Time {
	if at == nil {
		return nil
	}
	value := at.UTC()
	return &value
}
