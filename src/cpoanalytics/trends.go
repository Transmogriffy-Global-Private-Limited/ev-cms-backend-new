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
	"gorm.io/gorm"
)

// Sites is the order places are shown in: a hub, a van parked at a spot, a
// van booking, and old rows whose place was never recorded.
var Sites = []string{walletsite.KindHub, walletsite.KindCowFixed, walletsite.KindCowRoaming, SiteUnknown}

// TrendsQuery: Bucket is day, week (from Monday) or month; left out it
// follows the length of the range. Site and HubID narrow the numbers.
type TrendsQuery struct {
	Query
	Bucket Bucket     `form:"bucket"`
	Site   string     `form:"site"`
	HubID  *uuid.UUID `form:"-"`
}

// Amounts are the numbers of one step or one place.
type Amounts struct {
	Money   string `json:"money"`
	GST     string `json:"gst"`
	KWh     string `json:"kwh"`
	Charges int64  `json:"charges"`
}

// SiteAmounts are the numbers of one place.
type SiteAmounts struct {
	Site string `json:"site"`
	Amounts
}

// TrendPoint is one step. From and To are the days in it that are inside the
// range, so the first and last week or month can be shorter.
type TrendPoint struct {
	From string `json:"from"`
	To   string `json:"to"`
	Amounts
	Sites []SiteAmounts `json:"sites"`
}

// Trends is money, energy and charges over time, split by place. Steps with
// nothing in them are there with zeros.
type Trends struct {
	Period     Period        `json:"period"`
	CowEnabled bool          `json:"cow_enabled"`
	Bucket     Bucket        `json:"bucket"`
	Total      Amounts       `json:"total"`
	Sites      []SiteAmounts `json:"sites"`
	Points     []TrendPoint  `json:"points"`
}

type running struct {
	money, gst, kwh decimal.Decimal
	charges         int64
}

func (sum *running) add(other running) {
	sum.money, sum.gst, sum.kwh = sum.money.Add(other.money), sum.gst.Add(other.gst), sum.kwh.Add(other.kwh)
	sum.charges += other.charges
}

func (sum running) amounts() Amounts {
	return Amounts{Money: money(sum.money), GST: money(sum.gst), KWh: kwh(sum.kwh), Charges: sum.charges}
}

type siteSums map[string]*running

func (sums siteSums) add(site string, value running) {
	if sums[site] == nil {
		sums[site] = &running{}
	}
	sums[site].add(value)
}

// list shows the three real places always, UNKNOWN only when it has rows.
func (sums siteSums) list() []SiteAmounts {
	result := []SiteAmounts{}
	for _, site := range Sites {
		sum := sums[site]
		if sum == nil {
			if site == SiteUnknown {
				continue
			}
			sum = &running{}
		}
		result = append(result, SiteAmounts{Site: site, Amounts: sum.amounts()})
	}
	return result
}

// Trends answers the trends of a range.
func (service *Service) Trends(ctx context.Context, principal auth.Principal, query TrendsQuery) (Trends, error) {
	who, err := service.authorize(ctx, principal)
	if err != nil {
		return Trends{}, err
	}
	period, _, err := query.resolve(service.now())
	if err != nil {
		return Trends{}, err
	}
	switch query.Bucket {
	case BucketDay, BucketWeek, BucketMonth:
	case "":
		query.Bucket = BucketDay
		if period.Days > 62 {
			query.Bucket = BucketWeek
		}
		if period.Days > 184 {
			query.Bucket = BucketMonth
		}
	default:
		return Trends{}, apiError(http.StatusBadRequest, "invalid_bucket", "bucket must be day, week or month.")
	}
	if query.Site != "" && !walletsite.ValidKind(query.Site) {
		return Trends{}, apiError(http.StatusBadRequest, "invalid_site", "site must be HUB, COW_FIXED or COW_ROAMING.")
	}
	rows, err := loadDays(service.database.WithContext(ctx), who.cpoID, period, Filter{Site: query.Site, HubID: query.HubID})
	if err != nil {
		return Trends{}, err
	}
	steps := map[string]siteSums{}
	total, sites := running{}, siteSums{}
	for _, row := range rows {
		key := query.Bucket.start(row.day).Format(dateLayout)
		if steps[key] == nil {
			steps[key] = siteSums{}
		}
		steps[key].add(row.site, row.running)
		sites.add(row.site, row.running)
		total.add(row.running)
	}
	result := Trends{Period: period, Bucket: query.Bucket, Total: total.amounts(), Sites: sites.list(), Points: []TrendPoint{}}
	if result.CowEnabled, err = cowEnabled(service.database.WithContext(ctx), who.cpoID); err != nil {
		return Trends{}, err
	}
	for start := query.Bucket.start(period.Start); start.Before(period.End); start = query.Bucket.next(start) {
		first, last := start, query.Bucket.next(start).AddDate(0, 0, -1)
		if first.Before(period.Start) {
			first = period.Start
		}
		if !last.Before(period.End) {
			last = period.End.AddDate(0, 0, -1)
		}
		step := steps[start.Format(dateLayout)]
		sum := running{}
		for _, part := range step {
			sum.add(*part)
		}
		result.Points = append(result.Points, TrendPoint{From: first.Format(dateLayout), To: last.Format(dateLayout), Amounts: sum.amounts(), Sites: step.list()})
	}
	return result, nil
}

type dayRow struct {
	day  time.Time
	site string
	running
}

// loadDays adds money and charges up per Indian day and place.
func loadDays(database *gorm.DB, cpoID uuid.UUID, period Period, filter Filter) ([]dayRow, error) {
	where, arguments := filter.where()
	var rows []struct {
		Day     string
		Site    string
		Money   decimal.Decimal
		GST     decimal.Decimal
		KWh     decimal.Decimal `gorm:"column:kwh"`
		Charges int64
	}
	all := append([]any{cpoID, period.Start, period.End, cpoID, period.Start, period.End, period.Start, period.End}, arguments...)
	if err := database.Raw(`WITH `+moneySQL+`, `+chargesSQL+`
        SELECT to_char(created_at AT TIME ZONE 'Asia/Kolkata', 'YYYY-MM-DD') AS day, site, SUM(amount) AS money, SUM(gst) AS gst, 0 AS kwh, 0 AS charges
            FROM money_rows WHERE `+where+` GROUP BY 1, 2
        UNION ALL
        SELECT to_char(counted_at AT TIME ZONE 'Asia/Kolkata', 'YYYY-MM-DD'), site, 0, 0, SUM(total_kwh), COUNT(*)
            FROM charge_rows WHERE `+where+` GROUP BY 1, 2`, append(all, arguments...)...).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("add up days: %w", err)
	}
	result := make([]dayRow, 0, len(rows))
	for _, row := range rows {
		day, err := time.ParseInLocation(dateLayout, row.Day, India)
		if err != nil {
			return nil, fmt.Errorf("read day: %w", err)
		}
		result = append(result, dayRow{day: day, site: row.Site, running: running{money: row.Money, gst: row.GST, kwh: row.KWh, charges: row.Charges}})
	}
	return result, nil
}
