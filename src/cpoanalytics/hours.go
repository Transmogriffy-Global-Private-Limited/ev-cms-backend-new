package cpoanalytics

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/walletsite"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// HoursQuery narrows the grid to one place, hub or charger.
type HoursQuery struct {
	Query
	Site      string     `form:"site"`
	HubID     *uuid.UUID `form:"-"`
	ChargerID *uuid.UUID `form:"-"`
}

// HourCell is one hour of the week in Indian time: Weekday 1 is Monday, 7
// Sunday. Started counts charges that began in it; AverageInUse is how many
// connectors were charging in it on an average week of the range.
type HourCell struct {
	Weekday      int    `json:"weekday"`
	Hour         int    `json:"hour"`
	Started      int64  `json:"started"`
	AverageInUse string `json:"average_in_use"`
}

// BusiestHours is the week as 7 x 24 cells, Monday 00:00 first. Busiest is
// the cell with the most use, nil when nothing charged.
type BusiestHours struct {
	Period     Period     `json:"period"`
	CowEnabled bool       `json:"cow_enabled"`
	Cells      []HourCell `json:"cells"`
	Busiest    *HourCell  `json:"busiest"`
}

// BusiestHours answers when chargers are used, from real charging times.
func (service *Service) BusiestHours(ctx context.Context, principal auth.Principal, query HoursQuery) (BusiestHours, error) {
	who, err := service.authorize(ctx, principal)
	if err != nil {
		return BusiestHours{}, err
	}
	now := service.now()
	period, _, err := query.resolve(now)
	if err != nil {
		return BusiestHours{}, err
	}
	if query.Site != "" && !walletsite.ValidKind(query.Site) {
		return BusiestHours{}, apiError(http.StatusBadRequest, "invalid_site", "site must be HUB, COW_FIXED or COW_ROAMING.")
	}
	end := period.End
	if now.Before(end) {
		end = now
	}
	where, arguments := Filter{Site: query.Site, HubID: query.HubID}.where()
	if query.ChargerID != nil {
		where, arguments = where+" AND charger_id = ?", append(arguments, *query.ChargerID)
	}
	var rows []struct {
		Weekday int
		Hour    int
		Started int64
		Seconds decimal.Decimal
	}
	// Indian time has no clock changes, so local times subtract safely.
	if err := service.database.WithContext(ctx).Raw(`WITH used AS (
            SELECT s.charger_id, COALESCE(`+walletsite.SessionKindSQL("s", "i", "c")+`, '`+SiteUnknown+`') AS site, `+walletsite.SessionHubSQL("s", "i", "c")+` AS hub_id,
                s.start_time >= ? AS began_here, GREATEST(s.start_time, ?) AT TIME ZONE 'Asia/Kolkata' AS a, LEAST(COALESCE(s.end_time, ?), ?) AT TIME ZONE 'Asia/Kolkata' AS z
            FROM charging_sessions s
            LEFT JOIN charging_start_intents i ON i.cpo_id = s.cpo_id AND i.id = s.start_intent_id
            JOIN chargers c ON c.cpo_id = s.cpo_id AND c.id = s.charger_id
            WHERE s.cpo_id = ? AND s.start_time >= ? AND s.start_time < ? AND COALESCE(s.end_time, ?) >= ?)
        SELECT EXTRACT(ISODOW FROM h)::int AS weekday, EXTRACT(HOUR FROM h)::int AS hour, COUNT(*) FILTER (WHERE began_here AND h = date_trunc('hour', a)) AS started,
            SUM(GREATEST(EXTRACT(EPOCH FROM LEAST(z, h + interval '1 hour') - GREATEST(a, h)), 0)) AS seconds
        FROM used CROSS JOIN LATERAL generate_series(date_trunc('hour', a), GREATEST(z, a), interval '1 hour') h
        WHERE `+where+` GROUP BY 1, 2`,
		append([]any{period.Start, period.Start, end, end, who.cpoID, period.Start.Add(-longest), end, end, period.Start}, arguments...)...).Scan(&rows).Error; err != nil {
		return BusiestHours{}, fmt.Errorf("count busiest hours: %w", err)
	}
	// How long each cell lasted in this range, in seconds.
	var lasted [7][24]int64
	for at := period.Start; at.Before(end); at = at.Add(time.Hour) {
		local := at.In(India)
		lasted[(int(local.Weekday())+6)%7][local.Hour()] += int64(min(end.Sub(at), time.Hour).Seconds())
	}
	result := BusiestHours{Period: period, Cells: make([]HourCell, 7*24)}
	if result.CowEnabled, err = cowEnabled(service.database.WithContext(ctx), who.cpoID); err != nil {
		return BusiestHours{}, err
	}
	for index := range result.Cells {
		result.Cells[index] = HourCell{Weekday: index/24 + 1, Hour: index % 24, AverageInUse: "0.00"}
	}
	most := decimal.Zero
	for _, row := range rows {
		cell := &result.Cells[(row.Weekday-1)*24+row.Hour]
		cell.Started = row.Started
		if long := lasted[row.Weekday-1][row.Hour]; long > 0 {
			use := row.Seconds.Div(decimal.NewFromInt(long))
			cell.AverageInUse = use.StringFixed(2)
			if use.GreaterThan(most) {
				most = use
				busiest := *cell
				result.Busiest = &busiest
			}
		}
	}
	return result, nil
}
