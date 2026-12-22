package cpoanalytics

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/walletsite"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// longest is far more than any charge lasts; it keeps the queries that look
// for charges running into a range from reading all history.
const longest = 31 * 24 * time.Hour

// Why a start failed.
const (
	FailureRefused  = "REFUSED"          // the charger said no
	FailureNotBegun = "NO_CHARGE_BEGAN"  // it said yes, no charge followed
	FailureNoAnswer = "CHARGER_NO_REPLY" // it never answered, or could not be reached
	FailureOther    = "OTHER"
)

const failureSQL = `CASE k.last_error_category WHEN 'start_refused' THEN '` + FailureRefused + `' WHEN 'start_accepted_not_begun' THEN '` + FailureNotBegun + `'
    WHEN 'start_no_answer' THEN '` + FailureNoAnswer + `' WHEN 'start_not_sent' THEN '` + FailureNoAnswer + `' WHEN 'confirmed_absent' THEN '` + FailureNoAnswer + `'
    ELSE '` + FailureOther + `' END`

// How a charge ended. A close without the charger's word comes first, then
// who asked for the stop, then what the charger reported.
const (
	EndNoWord         = "CLOSED_WITHOUT_CHARGER" // the charger went silent; closed by us, the customer or the office
	EndLimit          = "LIMIT_REACHED"
	EndStoppedInApp   = "STOPPED_REMOTELY" // from an app or the office
	EndUnplugged      = "ENDED_AT_CHARGER" // unplugged, or stopped on the charger
	EndChargerProblem = "CHARGER_PROBLEM"  // power loss, emergency stop, restart
	EndNotKnown       = "NOT_KNOWN"
)

const endSQL = `CASE WHEN s.closed_by IS NOT NULL THEN '` + EndNoWord + `'
    WHEN s.requested_stop_initiator LIKE '%\_LIMIT' THEN '` + EndLimit + `'
    WHEN s.requested_stop_initiator IS NOT NULL OR s.ocpp_stop_reason = 'Remote' THEN '` + EndStoppedInApp + `'
    WHEN s.ocpp_stop_reason IN ('Local', 'EVDisconnected', 'DeAuthorized') THEN '` + EndUnplugged + `'
    WHEN s.ocpp_stop_reason IN ('PowerLoss', 'EmergencyStop', 'HardReset', 'SoftReset', 'Reboot', 'UnlockCommand') THEN '` + EndChargerProblem + `'
    ELSE '` + EndNotKnown + `' END`

// Activity is what a charger or a hub did in a range. HoursInUse is real
// charging time; UsePercent is its share of all connectors over the whole
// day and night, up to now. Rating is the average of the ratings given in the
// range (1 to 5).
type Activity struct {
	Charges    int64            `json:"charges"`
	KWh        string           `json:"kwh"`
	Money      string           `json:"money"`
	GST        string           `json:"gst"`
	HoursInUse string           `json:"hours_in_use"`
	UsePercent *string          `json:"use_percent"`
	Starts     Starts           `json:"starts"`
	Failures   map[string]int64 `json:"failures"`
	Endings    map[string]int64 `json:"endings"`
	Rating     *string          `json:"rating"`
	Ratings    int64            `json:"ratings"`
}

// ChargerRow is one charger. HubID is its hub now.
type ChargerRow struct {
	ID         uuid.UUID  `json:"id"`
	ChargerID  string     `json:"charger_id"`
	Name       string     `json:"name"`
	HubID      *uuid.UUID `json:"hub_id"`
	HubName    *string    `json:"hub_name"`
	Status     string     `json:"status"`
	Van        bool       `json:"van"`
	Connectors int64      `json:"connectors"`
	Activity
}

// HubRow is one hub with the charges that took place at it, also from
// chargers that have moved since.
type HubRow struct {
	ID         uuid.UUID `json:"id"`
	Name       string    `json:"name"`
	Chargers   int64     `json:"chargers"`
	Connectors int64     `json:"connectors"`
	Activity
}

// RowsQuery sorts and pages: Sort is money (default), kwh, charges, hours or
// failed, highest first. HubID keeps the chargers of one hub.
type RowsQuery struct {
	Query
	Sort   string     `form:"sort"`
	Limit  int        `form:"limit"`
	Offset int        `form:"offset"`
	HubID  *uuid.UUID `form:"-"`
}

// ChargerList is one page of chargers; Total counts all of them.
type ChargerList struct {
	Period Period       `json:"period"`
	Total  int64        `json:"total"`
	Items  []ChargerRow `json:"items"`
}

// HubList is one page of hubs.
type HubList struct {
	Period Period   `json:"period"`
	Total  int64    `json:"total"`
	Items  []HubRow `json:"items"`
}

// tally collects one charger's or hub's numbers before they are shown.
type tally struct {
	running
	seconds, available decimal.Decimal
	starts             Starts
	failures, endings  map[string]int64
	stars, ratings     int64
}

func newTally() *tally { return &tally{failures: map[string]int64{}, endings: map[string]int64{}} }

func (sum *tally) activity() Activity {
	sum.starts.finish()
	return Activity{Charges: sum.charges, KWh: kwh(sum.kwh), Money: money(sum.money), GST: money(sum.gst), HoursInUse: hours(sum.seconds),
		UsePercent: share(sum.seconds, sum.available), Starts: sum.starts, Failures: sum.failures, Endings: sum.endings,
		Rating: average(decimal.NewFromInt(sum.stars), sum.ratings, 1), Ratings: sum.ratings}
}

func hours(seconds decimal.Decimal) string {
	return seconds.Div(decimal.NewFromInt(3600)).StringFixed(1)
}

func (query *RowsQuery) check() error {
	if query.Sort == "" {
		query.Sort = "money"
	}
	if !slices.Contains([]string{"money", "kwh", "charges", "hours", "failed"}, query.Sort) {
		return apiError(http.StatusBadRequest, "invalid_sort", "sort must be money, kwh, charges, hours or failed.")
	}
	return checkPage(&query.Limit, query.Offset)
}

func checkPage(limit *int, offset int) error {
	if *limit == 0 {
		*limit = 50
	}
	if *limit < 1 || *limit > 200 || offset < 0 {
		return apiError(http.StatusBadRequest, "invalid_page", "limit must be 1 to 200 and offset 0 or more.")
	}
	return nil
}

// before orders the highest first.
func (sum *tally) compare(other *tally, by string) int {
	switch by {
	case "kwh":
		return other.kwh.Cmp(sum.kwh)
	case "charges":
		return cmp.Compare(other.charges, sum.charges)
	case "hours":
		return other.seconds.Cmp(sum.seconds)
	case "failed":
		return cmp.Compare(other.starts.Failed, sum.starts.Failed)
	default:
		return other.money.Cmp(sum.money)
	}
}

func page[T any](rows []T, limit, offset int) []T {
	if offset >= len(rows) {
		return []T{}
	}
	return rows[offset:min(offset+limit, len(rows))]
}

// Chargers answers every charger, vans' chargers too, with what it did.
// Retired chargers show only when they did something in the range.
func (service *Service) Chargers(ctx context.Context, principal auth.Principal, query RowsQuery) (ChargerList, error) {
	who, period, err := service.rows(ctx, principal, &query)
	if err != nil {
		return ChargerList{}, err
	}
	rows, tallies, err := loadChargerRows(service.database.WithContext(ctx), who.cpoID, period, service.now(), query.HubID)
	if err != nil {
		return ChargerList{}, err
	}
	slices.SortFunc(rows, func(a, b ChargerRow) int {
		return cmp.Or(tallies[a.ID].compare(tallies[b.ID], query.Sort), strings.Compare(a.Name, b.Name), strings.Compare(a.ID.String(), b.ID.String()))
	})
	return ChargerList{Period: period, Total: int64(len(rows)), Items: page(rows, query.Limit, query.Offset)}, nil
}

// loadChargerRows is every charger of a CPO, or of one hub, with its activity,
// in no order. A decommissioned one is there only if it did something.
func loadChargerRows(database *gorm.DB, cpoID uuid.UUID, period Period, now time.Time, hubID *uuid.UUID) ([]ChargerRow, map[uuid.UUID]*tally, error) {
	var places []struct {
		ID         uuid.UUID
		ChargerID  string
		Name       string
		HubID      *uuid.UUID
		HubName    *string
		Status     string
		Van        bool
		Connectors int64
		CreatedAt  time.Time
	}
	if err := database.Raw(`SELECT c.id, c.charger_id, c.charger_name AS name, c.hub_id, h.name AS hub_name, c.status, c.deployment_mode = 'MOBILE' AS van, c.created_at,
            (SELECT COUNT(*) FROM connectors n WHERE n.cpo_id = c.cpo_id AND n.charger_id = c.id) AS connectors
        FROM chargers c LEFT JOIN hubs h ON h.cpo_id = c.cpo_id AND h.id = c.hub_id
        WHERE c.cpo_id = ? AND (CAST(? AS uuid) IS NULL OR c.hub_id = ?)`, cpoID, hubID, hubID).Scan(&places).Error; err != nil {
		return nil, nil, fmt.Errorf("list chargers: %w", err)
	}
	tallies, err := loadTallies(database, cpoID, period, now, byCharger)
	if err != nil {
		return nil, nil, err
	}
	rows := []ChargerRow{}
	for _, place := range places {
		sum := tallies[place.ID]
		if sum == nil {
			if place.Status == "DECOMMISSIONED" {
				continue
			}
			sum = newTally()
			tallies[place.ID] = sum
		}
		sum.available = availableSeconds(period, now, place.CreatedAt, place.Connectors)
		rows = append(rows, ChargerRow{ID: place.ID, ChargerID: place.ChargerID, Name: place.Name, HubID: place.HubID, HubName: place.HubName,
			Status: place.Status, Van: place.Van, Connectors: place.Connectors, Activity: sum.activity()})
	}
	return rows, tallies, nil
}

// Hubs answers every hub with what took place at it.
func (service *Service) Hubs(ctx context.Context, principal auth.Principal, query RowsQuery) (HubList, error) {
	who, period, err := service.rows(ctx, principal, &query)
	if err != nil {
		return HubList{}, err
	}
	database, now := service.database.WithContext(ctx), service.now()
	var chargers []struct {
		HubID      uuid.UUID
		Name       string
		ID         *uuid.UUID
		CreatedAt  *time.Time
		Connectors int64
	}
	if err := database.Raw(`SELECT h.id AS hub_id, h.name, c.id, c.created_at,
            (SELECT COUNT(*) FROM connectors n WHERE n.cpo_id = c.cpo_id AND n.charger_id = c.id) AS connectors
        FROM hubs h LEFT JOIN chargers c ON c.cpo_id = h.cpo_id AND c.hub_id = h.id AND c.status <> 'DECOMMISSIONED'
        WHERE h.cpo_id = ? AND (CAST(? AS uuid) IS NULL OR h.id = ?)`, who.cpoID, query.HubID, query.HubID).Scan(&chargers).Error; err != nil {
		return HubList{}, fmt.Errorf("list hubs: %w", err)
	}
	tallies, err := loadTallies(database, who.cpoID, period, now, byHub)
	if err != nil {
		return HubList{}, err
	}
	hubs, order := map[uuid.UUID]*HubRow{}, []uuid.UUID{}
	for _, row := range chargers {
		hub := hubs[row.HubID]
		if hub == nil {
			hub = &HubRow{ID: row.HubID, Name: row.Name}
			hubs[row.HubID], order = hub, append(order, row.HubID)
			if tallies[row.HubID] == nil {
				tallies[row.HubID] = newTally()
			}
		}
		if row.ID != nil {
			hub.Chargers++
			hub.Connectors += row.Connectors
			sum := tallies[row.HubID]
			sum.available = sum.available.Add(availableSeconds(period, now, *row.CreatedAt, row.Connectors))
		}
	}
	slices.SortFunc(order, func(a, b uuid.UUID) int {
		return cmp.Or(tallies[a].compare(tallies[b], query.Sort), strings.Compare(hubs[a].Name, hubs[b].Name), strings.Compare(a.String(), b.String()))
	})
	rows := []HubRow{}
	for _, id := range order {
		hub := hubs[id]
		hub.Activity = tallies[id].activity()
		rows = append(rows, *hub)
	}
	return HubList{Period: period, Total: int64(len(rows)), Items: page(rows, query.Limit, query.Offset)}, nil
}

func (service *Service) rows(ctx context.Context, principal auth.Principal, query *RowsQuery) (viewer, Period, error) {
	who, err := service.authorize(ctx, principal)
	if err != nil {
		return viewer{}, Period{}, err
	}
	period, _, err := query.resolve(service.now())
	if err != nil {
		return viewer{}, Period{}, err
	}
	return who, period, query.check()
}

// availableSeconds is how long the connectors could have been used: from the
// start of the range, or the charger's first day, until its end or now.
func availableSeconds(period Period, now, created time.Time, connectors int64) decimal.Decimal {
	from, to := period.Start, period.End
	if created.After(from) {
		from = created
	}
	if now.Before(to) {
		to = now
	}
	if !to.After(from) {
		return decimal.Zero
	}
	return decimal.NewFromInt(int64(to.Sub(from).Seconds())).Mul(decimal.NewFromInt(connectors))
}

// grouping says what numbers are collected under. key reads a money or
// charge row; sessionKey a session s, start i and charger c; ratingKey a
// rating r.
type grouping struct{ key, sessionKey, ratingKey string }

var (
	byCharger = grouping{key: "charger_id", sessionKey: "c.id", ratingKey: "r.charger_id"}
	byHub     = grouping{
		key:        "CASE WHEN site = '" + walletsite.KindHub + "' THEN hub_id END",
		sessionKey: "CASE WHEN " + walletsite.SessionKindSQL("s", "i", "c") + " = '" + walletsite.KindHub + "' THEN " + walletsite.SessionHubSQL("s", "i", "c") + " END",
		ratingKey:  "COALESCE(r.hub_id, c.hub_id)",
	}
)

func loadTallies(database *gorm.DB, cpoID uuid.UUID, period Period, now time.Time, by grouping) (map[uuid.UUID]*tally, error) {
	result := map[uuid.UUID]*tally{}
	of := func(id uuid.UUID) *tally {
		if result[id] == nil {
			result[id] = newTally()
		}
		return result[id]
	}
	start, end := period.Start, period.End
	var sums []struct {
		ID      *uuid.UUID
		Money   decimal.Decimal
		GST     decimal.Decimal
		KWh     decimal.Decimal `gorm:"column:kwh"`
		Charges int64
	}
	if err := database.Raw(`WITH `+moneySQL+`, `+chargesSQL+`
        SELECT `+by.key+` AS id, SUM(amount) AS money, SUM(gst) AS gst, 0 AS kwh, 0 AS charges FROM money_rows GROUP BY 1
        UNION ALL SELECT `+by.key+`, 0, 0, SUM(total_kwh), COUNT(*) FROM charge_rows GROUP BY 1`,
		cpoID, start, end, cpoID, start, end, start, end).Scan(&sums).Error; err != nil {
		return nil, fmt.Errorf("add up chargers: %w", err)
	}
	for _, row := range sums {
		if row.ID != nil {
			of(*row.ID).add(running{money: row.Money, gst: row.GST, kwh: row.KWh, charges: row.Charges})
		}
	}
	// Older starts can no longer be running (see longest).
	since := start.Add(-longest)
	const joins = ` LEFT JOIN charging_start_intents i ON i.cpo_id = s.cpo_id AND i.id = s.start_intent_id JOIN chargers c ON c.cpo_id = s.cpo_id AND c.id = s.charger_id `
	var uses []struct {
		ID      *uuid.UUID
		Seconds decimal.Decimal
	}
	if err := database.Raw(`SELECT `+by.sessionKey+` AS id, SUM(EXTRACT(EPOCH FROM LEAST(COALESCE(s.end_time, CAST(? AS timestamptz)), ?, ?) - GREATEST(s.start_time, ?))) AS seconds
        FROM charging_sessions s`+joins+`WHERE s.cpo_id = ? AND s.start_time >= ? AND s.start_time < ? AND COALESCE(s.end_time, ?) > ? AND s.start_time < ? GROUP BY 1`,
		now, now, end, start, cpoID, since, end, now, start, now).Scan(&uses).Error; err != nil {
		return nil, fmt.Errorf("add up hours in use: %w", err)
	}
	for _, row := range uses {
		if row.ID != nil {
			of(*row.ID).seconds = row.Seconds
		}
	}
	var endings []struct {
		ID     *uuid.UUID
		Ending string
		Count  int64
	}
	if err := database.Raw(`SELECT `+by.sessionKey+` AS id, `+endSQL+` AS ending, COUNT(*) AS count
        FROM charging_sessions s`+joins+`WHERE s.cpo_id = ? AND s.start_time >= ? AND s.start_time < ? AND s.end_time >= ? AND s.end_time < ? GROUP BY 1, 2`,
		cpoID, since, end, start, end).Scan(&endings).Error; err != nil {
		return nil, fmt.Errorf("count endings: %w", err)
	}
	for _, row := range endings {
		if row.ID != nil {
			of(*row.ID).endings[row.Ending] = row.Count
		}
	}
	var starts []struct {
		ID      *uuid.UUID
		Failure *string
		Starts
	}
	// A start has no session row to read its booking from, so s is empty.
	if err := database.Raw(`SELECT `+by.sessionKey+` AS id, CASE WHEN `+failedStart+` THEN `+failureSQL+` END AS failure, COUNT(*) AS accepted,
            COUNT(*) FILTER (WHERE i.materialized_session_id IS NOT NULL) AS began, COUNT(*) FILTER (WHERE `+failedStart+`) AS failed
        FROM charging_start_intents i JOIN chargers c ON c.cpo_id = i.cpo_id AND c.id = i.charger_id
        LEFT JOIN hal_command_records k ON k.start_intent_id = i.id AND k.kind = 'START'
        LEFT JOIN (SELECT NULL::uuid AS roaming_booking_id) s ON true
        WHERE i.cpo_id = ? AND i.created_at >= ? AND i.created_at < ? GROUP BY 1, 2`, cpoID, start, end).Scan(&starts).Error; err != nil {
		return nil, fmt.Errorf("count starts: %w", err)
	}
	for _, row := range starts {
		if row.ID == nil {
			continue
		}
		sum := of(*row.ID)
		sum.starts.Accepted += row.Accepted
		sum.starts.Began += row.Began
		sum.starts.Failed += row.Failed
		if row.Failure != nil {
			sum.failures[*row.Failure] += row.Failed
		}
	}
	var ratings []struct {
		ID    *uuid.UUID
		Stars int64
		Count int64
	}
	if err := database.Raw(`SELECT `+by.ratingKey+` AS id, SUM(r.overall_rating) AS stars, COUNT(*) AS count
        FROM customer_ratings r LEFT JOIN chargers c ON c.cpo_id = r.cpo_id AND c.id = r.charger_id
        WHERE r.cpo_id = ? AND r.created_at >= ? AND r.created_at < ? GROUP BY 1`, cpoID, start, end).Scan(&ratings).Error; err != nil {
		return nil, fmt.Errorf("average ratings: %w", err)
	}
	for _, row := range ratings {
		if row.ID != nil {
			of(*row.ID).stars, of(*row.ID).ratings = row.Stars, row.Count
		}
	}
	return result, nil
}
