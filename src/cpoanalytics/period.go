package cpoanalytics

import (
	"net/http"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
)

// India is the clock every analytics day, week and month follows.
var India = time.FixedZone("IST", 5*3600+30*60)

const (
	dateLayout   = "2006-01-02"
	maxRangeDays = 366
)

// Query is the range of a view: calendar days in Indian time, both
// included. With neither date it is this month so far.
type Query struct {
	From string `form:"from"`
	To   string `form:"to"`
}

// Period is a resolved range. Start is included, End is not.
type Period struct {
	From  string    `json:"from"`
	To    string    `json:"to"`
	Days  int       `json:"days"`
	Start time.Time `json:"-"`
	End   time.Time `json:"-"`
}

func apiError(status int, code, message string) *auth.APIError {
	return &auth.APIError{Status: status, Code: code, Message: message}
}

func newPeriod(from, to time.Time) Period {
	return Period{From: from.Format(dateLayout), To: to.Format(dateLayout), Days: daysBetween(from, to) + 1, Start: from, End: to.AddDate(0, 0, 1)}
}

func daysBetween(from, to time.Time) int { return int(to.Sub(from).Hours() / 24) }

func dayOf(at time.Time) time.Time {
	local := at.In(India)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, India)
}

// resolve reads the range and works out the one it is compared with: a
// range inside one month that starts on the 1st compares with the same dates
// of the month before; any other range with the same number of days just
// before it.
func (query Query) resolve(now time.Time) (Period, Period, error) {
	today := dayOf(now)
	from, to := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, India), today
	if (query.From == "") != (query.To == "") {
		return Period{}, Period{}, apiError(http.StatusBadRequest, "invalid_range", "Send both from and to, or neither.")
	}
	if query.From != "" {
		var err error
		if from, err = time.ParseInLocation(dateLayout, query.From, India); err != nil {
			return Period{}, Period{}, apiError(http.StatusBadRequest, "invalid_range", "from must be a date like 2026-12-01.")
		}
		if to, err = time.ParseInLocation(dateLayout, query.To, India); err != nil {
			return Period{}, Period{}, apiError(http.StatusBadRequest, "invalid_range", "to must be a date like 2026-12-31.")
		}
		if to.Before(from) {
			return Period{}, Period{}, apiError(http.StatusBadRequest, "invalid_range", "from must not be after to.")
		}
		if from.After(today) {
			return Period{}, Period{}, apiError(http.StatusBadRequest, "invalid_range", "from must not be in the future.")
		}
		if daysBetween(from, to) >= maxRangeDays {
			return Period{}, Period{}, apiError(http.StatusBadRequest, "range_too_long", "A range can be at most 366 days.")
		}
	}
	period := newPeriod(from, to)
	if from.Day() == 1 && from.Year() == to.Year() && from.Month() == to.Month() {
		previousFrom := from.AddDate(0, -1, 0)
		lastOfPrevious := from.AddDate(0, 0, -1)
		previousTo := previousFrom.AddDate(0, 0, to.Day()-1)
		// A whole month compares with a whole month, and the 31st with the
		// last day the month before has.
		if to.AddDate(0, 0, 1).Day() == 1 || previousTo.After(lastOfPrevious) {
			previousTo = lastOfPrevious
		}
		return period, newPeriod(previousFrom, previousTo), nil
	}
	return period, newPeriod(from.AddDate(0, 0, -period.Days), from.AddDate(0, 0, -1)), nil
}

// Bucket is the step of a trend.
type Bucket string

const (
	BucketDay   Bucket = "day"
	BucketWeek  Bucket = "week"
	BucketMonth Bucket = "month"
)

// start is the first day of the bucket a day falls in; weeks start on
// Monday.
func (bucket Bucket) start(day time.Time) time.Time {
	switch bucket {
	case BucketWeek:
		return day.AddDate(0, 0, -(int(day.Weekday())+6)%7)
	case BucketMonth:
		return time.Date(day.Year(), day.Month(), 1, 0, 0, 0, 0, India)
	default:
		return day
	}
}

func (bucket Bucket) next(start time.Time) time.Time {
	switch bucket {
	case BucketWeek:
		return start.AddDate(0, 0, 7)
	case BucketMonth:
		return start.AddDate(0, 1, 0)
	default:
		return start.AddDate(0, 0, 1)
	}
}

// CalendarRange is the Indian day, week (from Monday), month or year that
// holds a date. Without a known period and a valid date it is all time.
func CalendarRange(period, date string) (time.Time, time.Time) {
	day, err := time.ParseInLocation(dateLayout, date, India)
	if err == nil {
		switch period {
		case "day", "week", "month":
			start := Bucket(period).start(day)
			return start, Bucket(period).next(start)
		case "year":
			start := time.Date(day.Year(), 1, 1, 0, 0, 0, 0, India)
			return start, start.AddDate(1, 0, 0)
		}
	}
	return time.Date(2000, 1, 1, 0, 0, 0, 0, India), time.Date(9999, 1, 1, 0, 0, 0, 0, India)
}
