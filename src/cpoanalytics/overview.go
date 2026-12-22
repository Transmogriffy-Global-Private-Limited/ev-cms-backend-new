package cpoanalytics

import (
	"context"
	"fmt"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Money is money earned in rupees with two decimals. Total is what
// customers paid; Charging, VisitFees, CancelFees and GST add up to it.
type Money struct {
	Total      string `json:"total"`
	Charging   string `json:"charging"`
	VisitFees  string `json:"visit_fees"`
	CancelFees string `json:"cancel_fees"`
	GST        string `json:"gst"`
}

func (totals Totals) money() Money {
	return Money{Total: money(totals.Total), Charging: money(totals.Charging), VisitFees: money(totals.VisitFees),
		CancelFees: money(totals.CancelFees), GST: money(totals.GST)}
}

// Starts counts the taps to charge that were accepted in a range. Failed:
// no charge ever began. Open: not known yet. FailedPercent is Failed out of
// Began and Failed, nil when there were none.
type Starts struct {
	Accepted      int64   `json:"accepted"`
	Began         int64   `json:"began"`
	Failed        int64   `json:"failed"`
	Open          int64   `json:"open"`
	FailedPercent *string `json:"failed_percent"`
}

// Figures are the overview numbers of one range. Averages are nil when there
// was no charge. AveragePaid counts charging money without fees and GST.
type Figures struct {
	Period          Period  `json:"period"`
	Money           Money   `json:"money"`
	KWh             string  `json:"kwh"`
	Charges         int64   `json:"charges"`
	Customers       int64   `json:"customers"`
	AverageKWh      *string `json:"average_kwh"`
	AverageMinutes  *string `json:"average_minutes"`
	AverageCharging *string `json:"average_charging"`
	Starts          Starts  `json:"starts"`
	total           decimal.Decimal
	energy          decimal.Decimal
}

// Change is this range against the one before, in percent; nil when the one
// before was zero.
type Change struct {
	Money     *string `json:"money"`
	KWh       *string `json:"kwh"`
	Charges   *string `json:"charges"`
	Customers *string `json:"customers"`
}

// ChargersNow counts chargers in service by their last known link state.
type ChargersNow struct {
	InService int64 `json:"in_service"`
	Online    int64 `json:"online"`
	Offline   int64 `json:"offline"`
	NotKnown  int64 `json:"not_known"`
}

// SupportNow: tickets and disputes from customers. AverageFirstReplyMinutes
// covers the tickets opened in the range that staff have answered.
type SupportNow struct {
	OpenTickets              int64   `json:"open_tickets"`
	OpenDisputes             int64   `json:"open_disputes"`
	AverageFirstReplyMinutes *string `json:"average_first_reply_minutes"`
}

// Overview is the first analytics screen. NeedsAttention lists what is wrong
// now, each with what to do about it; it does not follow the range.
type Overview struct {
	AsOf               time.Time   `json:"as_of"`
	CowEnabled         bool        `json:"cow_enabled"`
	Current            Figures     `json:"current"`
	Previous           Figures     `json:"previous"`
	Change             Change      `json:"change_percent"`
	Chargers           ChargersNow `json:"chargers_now"`
	VanChargers        ChargersNow `json:"van_chargers_now"`
	Support            SupportNow  `json:"support"`
	ChargesWaitingBill int64       `json:"charges_waiting_for_bill"`
	NeedsAttention     []Attention `json:"needs_attention"`
}

// failedStart is an accepted tap that ended with no charge: refused at once,
// or closed later (customerauth.CloseStartWithoutCharge).
const failedStart = `(i.status IN ('REJECTED', 'EXPIRED') AND i.materialized_session_id IS NULL)`

// Overview answers the overview of a range, compared with the one before.
func (service *Service) Overview(ctx context.Context, principal auth.Principal, query Query) (Overview, error) {
	who, err := service.authorize(ctx, principal)
	if err != nil {
		return Overview{}, err
	}
	now := service.now()
	current, previous, err := query.resolve(now)
	if err != nil {
		return Overview{}, err
	}
	database := service.database.WithContext(ctx)
	result := Overview{AsOf: now}
	if result.CowEnabled, err = cowEnabled(service.database.WithContext(ctx), who.cpoID); err != nil {
		return Overview{}, err
	}
	if result.Current, err = loadFigures(database, who.cpoID, current); err != nil {
		return Overview{}, err
	}
	if result.Previous, err = loadFigures(database, who.cpoID, previous); err != nil {
		return Overview{}, err
	}
	result.Change = Change{
		Money:     percentChange(result.Previous.total, result.Current.total),
		KWh:       percentChange(result.Previous.energy, result.Current.energy),
		Charges:   percentChange(decimal.NewFromInt(result.Previous.Charges), decimal.NewFromInt(result.Current.Charges)),
		Customers: percentChange(decimal.NewFromInt(result.Previous.Customers), decimal.NewFromInt(result.Current.Customers)),
	}
	if err := loadChargersNow(database, who.cpoID, &result); err != nil {
		return Overview{}, err
	}
	if result.Support, err = loadSupport(database, who.cpoID, current); err != nil {
		return Overview{}, err
	}
	if err := database.Raw(`SELECT (SELECT COUNT(*) FROM `+notBilledYet+`)
            + (SELECT COUNT(*) FROM cow_roaming_bookings b WHERE b.cpo_id = @cpo AND b.bill_status = 'PENDING')`, map[string]any{"cpo": who.cpoID, "now": now}).
		Row().Scan(&result.ChargesWaitingBill); err != nil {
		return Overview{}, fmt.Errorf("count charges waiting for a bill: %w", err)
	}
	if result.NeedsAttention, err = loadAttention(database, who, now); err != nil {
		return Overview{}, err
	}
	return result, nil
}

func loadFigures(database *gorm.DB, cpoID uuid.UUID, period Period) (Figures, error) {
	totals, err := LoadTotals(database, cpoID, period.Start, period.End, Filter{})
	if err != nil {
		return Figures{}, err
	}
	figures := Figures{Period: period, Money: totals.money(), KWh: kwh(totals.KWh), Charges: totals.Charges, total: totals.Total, energy: totals.KWh}
	var extra struct {
		Customers int64
		Seconds   decimal.Decimal
	}
	if err := database.Raw(`WITH `+chargesSQL+` SELECT COUNT(DISTINCT customer_id) AS customers,
            COALESCE(SUM(EXTRACT(EPOCH FROM end_time - start_time)), 0) AS seconds FROM charge_rows`,
		cpoID, period.Start, period.End, period.Start, period.End).Scan(&extra).Error; err != nil {
		return Figures{}, fmt.Errorf("count customers: %w", err)
	}
	figures.Customers = extra.Customers
	figures.AverageKWh = average(totals.KWh, totals.Charges, 3)
	figures.AverageMinutes = average(extra.Seconds.Div(decimal.NewFromInt(60)), totals.Charges, 0)
	figures.AverageCharging = average(totals.Charging, totals.Charges, 2)
	if figures.Starts, err = loadStarts(database, cpoID, period); err != nil {
		return Figures{}, err
	}
	return figures, nil
}

func loadStarts(database *gorm.DB, cpoID uuid.UUID, period Period) (Starts, error) {
	var starts Starts
	if err := database.Raw(`SELECT COUNT(*) AS accepted, COUNT(*) FILTER (WHERE i.materialized_session_id IS NOT NULL) AS began,
            COUNT(*) FILTER (WHERE `+failedStart+`) AS failed
        FROM charging_start_intents i WHERE i.cpo_id = ? AND i.created_at >= ? AND i.created_at < ?`, cpoID, period.Start, period.End).
		Scan(&starts).Error; err != nil {
		return Starts{}, fmt.Errorf("count starts: %w", err)
	}
	starts.finish()
	return starts, nil
}

func (starts *Starts) finish() {
	starts.Open = starts.Accepted - starts.Began - starts.Failed
	starts.FailedPercent = share(decimal.NewFromInt(starts.Failed), decimal.NewFromInt(starts.Began+starts.Failed))
}

func loadChargersNow(database *gorm.DB, cpoID uuid.UUID, result *Overview) error {
	var rows []struct {
		Van bool
		ChargersNow
	}
	if err := database.Raw(`SELECT c.deployment_mode = 'MOBILE' AS van, COUNT(*) AS in_service, COUNT(*) FILTER (WHERE r.connection_state = 'ONLINE') AS online,
            COUNT(*) FILTER (WHERE r.connection_state = 'OFFLINE') AS offline,
            COUNT(*) FILTER (WHERE COALESCE(r.connection_state, 'UNKNOWN') NOT IN ('ONLINE', 'OFFLINE')) AS not_known
        FROM chargers c LEFT JOIN hal_charger_runtime r ON r.cpo_id = c.cpo_id AND r.cms_charger_id = c.id
        WHERE c.cpo_id = ? AND c.status = 'ACTIVE' GROUP BY 1`, cpoID).Scan(&rows).Error; err != nil {
		return fmt.Errorf("count chargers: %w", err)
	}
	for _, row := range rows {
		if row.Van {
			result.VanChargers = row.ChargersNow
		} else {
			result.Chargers = row.ChargersNow
		}
	}
	return nil
}

func loadSupport(database *gorm.DB, cpoID uuid.UUID, period Period) (SupportNow, error) {
	var row struct {
		OpenTickets  int64
		OpenDisputes int64
		Replied      int64
		Seconds      decimal.Decimal
	}
	if err := database.Raw(`SELECT COUNT(*) FILTER (WHERE t.status IN ('OPEN', 'IN_PROGRESS') AND t.dispute_reason IS NULL) AS open_tickets,
            COUNT(*) FILTER (WHERE t.status IN ('OPEN', 'IN_PROGRESS') AND t.dispute_reason IS NOT NULL) AS open_disputes,
            COUNT(r.at) AS replied, COALESCE(SUM(EXTRACT(EPOCH FROM r.at - t.created_at)), 0) AS seconds
        FROM support_tickets t
        LEFT JOIN LATERAL (SELECT MIN(m.created_at) AS at FROM support_ticket_messages m
            WHERE m.ticket_id = t.id AND m.author_scope = 'CPO' AND t.created_at >= ? AND t.created_at < ?) r ON true
        WHERE t.cpo_id = ? AND t.channel = 'CUSTOMER_CPO'`, period.Start, period.End, cpoID).Scan(&row).Error; err != nil {
		return SupportNow{}, fmt.Errorf("count support: %w", err)
	}
	return SupportNow{OpenTickets: row.OpenTickets, OpenDisputes: row.OpenDisputes,
		AverageFirstReplyMinutes: average(row.Seconds.Div(decimal.NewFromInt(60)), row.Replied, 0)}, nil
}

func average(sum decimal.Decimal, count int64, places int32) *string {
	if count == 0 {
		return nil
	}
	value := sum.Div(decimal.NewFromInt(count)).StringFixed(places)
	return &value
}

// share is part of whole in percent with one decimal.
func share(part, whole decimal.Decimal) *string {
	if !whole.IsPositive() {
		return nil
	}
	value := part.Mul(decimal.NewFromInt(100)).Div(whole).StringFixed(1)
	return &value
}

func percentChange(before, after decimal.Decimal) *string { return share(after.Sub(before), before) }
