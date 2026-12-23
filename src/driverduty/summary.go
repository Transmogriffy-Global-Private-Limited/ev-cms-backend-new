package driverduty

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	summaryDefaultDays = 7
	summaryMaxDays     = 31
	// longestCharge is far more than any charge lasts; it keeps the search for
	// charges that ended in a range to recent starts.
	longestCharge = 31 * 24 * time.Hour
)

// SummaryOffers counts the van booking requests offered to the Driver that
// are answered or over. Withdrawn went away before the Driver could answer.
type SummaryOffers struct {
	Accepted  int `json:"accepted"`
	Declined  int `json:"declined"`
	Missed    int `json:"missed"`
	Withdrawn int `json:"withdrawn"`
}

// SummaryFigures is a Driver's work: time on duty, van booking jobs, charges
// made on the van the Driver had, and offers. Never money.
type SummaryFigures struct {
	MinutesOnDuty int           `json:"minutes_on_duty"`
	Jobs          int           `json:"jobs"`
	Charges       int           `json:"charges"`
	EnergyWh      int64         `json:"energy_wh"`
	Offers        SummaryOffers `json:"offers"`
}

// SummaryDay is one Indian calendar day.
type SummaryDay struct {
	Date string `json:"date"`
	SummaryFigures
}

// WorkSummaryView is the Driver's work per day, newest day first, with every
// day of the range present. Total is the sum of the days.
type WorkSummaryView struct {
	From  string         `json:"from"`
	To    string         `json:"to"`
	Total SummaryFigures `json:"total"`
	Days  []SummaryDay   `json:"days"`
}

func summaryRange(rawFrom, rawTo string, now time.Time) (time.Time, time.Time, error) {
	local := now.In(indiaZone)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, indiaZone)
	if rawFrom == "" && rawTo == "" {
		return today.AddDate(0, 0, 1-summaryDefaultDays), today, nil
	}
	invalid := func(message string) (time.Time, time.Time, error) {
		return time.Time{}, time.Time{}, apiError(http.StatusBadRequest, "invalid_range", message)
	}
	if rawFrom == "" || rawTo == "" {
		return invalid("Send both from and to, or neither.")
	}
	from, err := time.ParseInLocation(dateLayout, rawFrom, indiaZone)
	if err != nil {
		return invalid("from must be a date like 2026-12-01.")
	}
	to, err := time.ParseInLocation(dateLayout, rawTo, indiaZone)
	if err != nil {
		return invalid("to must be a date like 2026-12-31.")
	}
	if to.Before(from) {
		return invalid("from must not be after to.")
	}
	if from.After(today) {
		return invalid("from must not be in the future.")
	}
	if to.Sub(from) >= summaryMaxDays*24*time.Hour {
		return time.Time{}, time.Time{}, apiError(http.StatusBadRequest, "range_too_long", fmt.Sprintf("A range can be at most %d days.", summaryMaxDays))
	}
	return from, to, nil
}

// GetOwnSummary is GET /api/v1/driver/work/summary: the signed-in Driver's
// work per Indian calendar day. A shift over midnight is split between its
// days, a job or charge counts on the day it ended, an offer on the day it
// came. Without dates it is the last 7 days.
func (service *Service) GetOwnSummary(ctx context.Context, principal driverauth.Principal, rawFrom, rawTo string) (WorkSummaryView, error) {
	if !service.validDriver(principal) {
		return WorkSummaryView{}, errForbidden
	}
	now := service.now()
	from, to, err := summaryRange(rawFrom, rawTo, now)
	if err != nil {
		return WorkSummaryView{}, err
	}
	end := to.AddDate(0, 0, 1)
	view := WorkSummaryView{From: from.Format(dateLayout), To: to.Format(dateLayout), Days: []SummaryDay{}}
	byDate := map[string]*SummaryFigures{}
	for day := to; !day.Before(from); day = day.AddDate(0, 0, -1) {
		view.Days = append(view.Days, SummaryDay{Date: day.Format(dateLayout)})
	}
	for i := range view.Days {
		byDate[view.Days[i].Date] = &view.Days[i].SummaryFigures
	}
	database := service.database.WithContext(requireContext(ctx))
	if err := addDuty(database, principal.CPOID, principal.DriverID, from, end, now, byDate); err != nil {
		return WorkSummaryView{}, err
	}
	if err := addWork(database, principal.CPOID, principal.DriverID, from, end, byDate); err != nil {
		return WorkSummaryView{}, err
	}
	for _, day := range view.Days {
		view.Total.MinutesOnDuty += day.MinutesOnDuty
		view.Total.Jobs += day.Jobs
		view.Total.Charges += day.Charges
		view.Total.EnergyWh += day.EnergyWh
		view.Total.Offers.Accepted += day.Offers.Accepted
		view.Total.Offers.Declined += day.Offers.Declined
		view.Total.Offers.Missed += day.Offers.Missed
		view.Total.Offers.Withdrawn += day.Offers.Withdrawn
	}
	return view, nil
}

// addDuty splits each shift at Indian midnight. An open shift counts up to
// now, never past its automatic end.
func addDuty(database *gorm.DB, cpoID, driverID uuid.UUID, start, end, now time.Time, byDate map[string]*SummaryFigures) error {
	var sessions []sessionRow
	if err := database.Where("cpo_id = ? AND driver_id = ? AND started_at < ? AND COALESCE(ended_at, max_end_at) > ?", cpoID, driverID, end, start).
		Find(&sessions).Error; err != nil {
		return fmt.Errorf("load driver shifts: %w", err)
	}
	worked := map[string]time.Duration{}
	for _, session := range sessions {
		until := session.MaxEndAt
		if session.EndedAt != nil {
			until = *session.EndedAt
		} else if now.Before(until) {
			until = now
		}
		for day := start; day.Before(end); day = day.AddDate(0, 0, 1) {
			begin, finish := session.StartedAt, until
			if begin.Before(day) {
				begin = day
			}
			if next := day.AddDate(0, 0, 1); finish.After(next) {
				finish = next
			}
			if finish.After(begin) {
				worked[day.Format(dateLayout)] += finish.Sub(begin)
			}
		}
	}
	for date, duration := range worked {
		byDate[date].MinutesOnDuty = int(duration / time.Minute)
	}
	return nil
}

// addWork counts jobs, charges and offers. A job is what the past jobs list
// shows. A charge is the Driver's who served its van booking, else of the
// Driver who had the van when it started, the same rule as the CPO's van
// numbers.
func addWork(database *gorm.DB, cpoID, driverID uuid.UUID, start, end time.Time, byDate map[string]*SummaryFigures) error {
	var rows []struct {
		Day       string
		Jobs      int
		Charges   int
		EnergyWh  int64
		Accepted  int
		Declined  int
		Missed    int
		Withdrawn int
	}
	if err := database.Raw(`SELECT to_char(at AT TIME ZONE 'Asia/Kolkata', 'YYYY-MM-DD') AS day,
            SUM(jobs) AS jobs, SUM(charges) AS charges, SUM(energy_wh)::bigint AS energy_wh,
            SUM(accepted) AS accepted, SUM(declined) AS declined, SUM(missed) AS missed, SUM(withdrawn) AS withdrawn
        FROM (
            SELECT ended_at AS at, 1 AS jobs, 0 AS charges, 0::bigint AS energy_wh, 0 AS accepted, 0 AS declined, 0 AS missed, 0 AS withdrawn
            FROM cow_roaming_booking_vans
            WHERE cpo_id = @cpo AND driver_id = @driver AND state IN ('ENDED', 'CANCELLED') AND responded_at IS NOT NULL AND ended_at >= @start AND ended_at < @end
            UNION ALL
            SELECT offered_at, 0, 0, 0,
                CASE WHEN responded_at IS NOT NULL AND state <> 'DECLINED' THEN 1 ELSE 0 END, CASE WHEN state = 'DECLINED' THEN 1 ELSE 0 END,
                CASE WHEN state = 'EXPIRED' THEN 1 ELSE 0 END, CASE WHEN responded_at IS NULL AND state IN ('CANCELLED', 'ENDED') THEN 1 ELSE 0 END
            FROM cow_roaming_booking_vans
            WHERE cpo_id = @cpo AND driver_id = @driver AND state <> 'OFFERED' AND offered_at >= @start AND offered_at < @end
            UNION ALL
            SELECT s.end_time, 0, 1, GREATEST(COALESCE(GREATEST(s.meter_stop_wh, s.late_meter_stop_wh), s.latest_meter_wh, s.meter_start_wh) - s.meter_start_wh, 0), 0, 0, 0, 0
            FROM charging_sessions s
            JOIN charging_start_intents i ON i.cpo_id = s.cpo_id AND i.id = s.start_intent_id AND i.charging_site_kind = 'COW_ZONE'
            LEFT JOIN LATERAL (SELECT van.driver_id FROM cow_roaming_booking_vans van
                WHERE van.cpo_id = i.cpo_id AND van.booking_id = i.roaming_booking_id AND van.unit_id = i.cow_unit_id
                AND van.responded_at IS NOT NULL AND van.state <> 'DECLINED' ORDER BY van.responded_at DESC, van.id DESC LIMIT 1) v ON true
            LEFT JOIN LATERAL (SELECT d.driver_id FROM cow_unit_driver_assignments d
                WHERE d.cpo_id = i.cpo_id AND d.unit_id = i.cow_unit_id AND d.assigned_at <= s.start_time AND (d.ended_at IS NULL OR d.ended_at > s.start_time)
                ORDER BY d.assigned_at DESC LIMIT 1) a ON true
            WHERE s.cpo_id = @cpo AND s.start_time >= @earliest AND s.start_time < @end AND s.end_time >= @start AND s.end_time < @end
                AND COALESCE(v.driver_id, a.driver_id) = @driver
        ) work GROUP BY 1`,
		map[string]any{"cpo": cpoID, "driver": driverID, "start": start, "end": end, "earliest": start.Add(-longestCharge)}).Scan(&rows).Error; err != nil {
		return fmt.Errorf("add up driver work: %w", err)
	}
	for _, row := range rows {
		day, ok := byDate[row.Day]
		if !ok {
			return fmt.Errorf("driver summary: day %s is outside the range", row.Day)
		}
		day.Jobs, day.Charges, day.EnergyWh = row.Jobs, row.Charges, row.EnergyWh
		day.Offers = SummaryOffers{Accepted: row.Accepted, Declined: row.Declined, Missed: row.Missed, Withdrawn: row.Withdrawn}
	}
	return nil
}
