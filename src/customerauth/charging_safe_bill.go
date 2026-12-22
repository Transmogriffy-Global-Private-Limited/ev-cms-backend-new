package customerauth

import (
	"sort"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// billLimitedImpossibleReading is why a charge was billed on a safe reading:
// the charger reported more energy than it could have delivered (ADR 0018
// rule 19).
const billLimitedImpossibleReading = "IMPOSSIBLE_READING"

// readingPlausibilityMargin allows 10% above the rated power for meter and
// clock tolerance before a reading is treated as impossible.
var readingPlausibilityMargin = decimal.RequireFromString("1.10")

// sessionRatedPowerKW is the charger's rated power, or its connector's when
// the charger has none on record. 0 means neither is known.
func sessionRatedPowerKW(tx *gorm.DB, session models.ChargingSession) (float64, error) {
	var charger models.Charger
	if err := tx.Select("id", "max_power_kw").First(&charger, "id = ? AND cpo_id = ?", session.ChargerID, session.CPOID).Error; err != nil {
		return 0, err
	}
	if charger.MaxPowerKW > 0 {
		return charger.MaxPowerKW, nil
	}
	var connector models.Connector
	if err := tx.Select("id", "connector_total_capacity").First(&connector, "id = ? AND cpo_id = ?", session.ConnectorID, session.CPOID).Error; err != nil {
		return 0, err
	}
	return max(connector.ConnectorTotalCapacity, 0), nil
}

// deliverableWh is the most energy powerKW can give in elapsed, with margin.
func deliverableWh(powerKW float64, elapsed time.Duration) int64 {
	if elapsed <= 0 {
		return 0
	}
	hours := decimal.NewFromInt(int64(elapsed)).Div(decimal.NewFromInt(int64(time.Hour)))
	return decimal.NewFromFloat(powerKW).Mul(hours).Mul(decimal.NewFromInt(1000)).Mul(readingPlausibilityMargin).IntPart()
}

// readingPlausible reports whether the session's charger could have delivered
// meterWh by at. Without a rated power nothing can be checked.
func readingPlausible(tx *gorm.DB, session models.ChargingSession, meterWh int64, at time.Time) (bool, error) {
	power, err := sessionRatedPowerKW(tx, session)
	if err != nil || power <= 0 {
		return err == nil, err
	}
	elapsed := at.Sub(session.StartTime)
	return elapsed >= 0 && meterWh-session.MeterStartWh <= deliverableWh(power, elapsed), nil
}

// limitImpossibleBill puts an ended charge whose reading is impossible on a
// safe reading: the last believable one, or else the most the charger could
// give in that time. The bill never exceeds the money held. What the charger
// reported is kept beside it for the office.
func (service *Service) limitImpossibleBill(tx *gorm.DB, session *models.ChargingSession, held decimal.Decimal, now time.Time) error {
	reportedMeter, reportedEnd := *session.MeterStopWh, *session.EndTime
	power, err := sessionRatedPowerKW(tx, *session)
	if err != nil {
		return err
	}
	meter := session.MeterStartWh + deliverableWh(power, reportedEnd.Sub(session.StartTime))
	if session.BelievableMeterWh != nil && session.BelievableMeterAt != nil && *session.BelievableMeterWh >= session.MeterStartWh && *session.BelievableMeterWh <= reportedMeter {
		// Judged again: the rated power may have been corrected since.
		believable, err := readingPlausible(tx, *session, *session.BelievableMeterWh, *session.BelievableMeterAt)
		if err != nil {
			return err
		}
		if believable {
			meter = *session.BelievableMeterWh
		}
	}
	meter = min(meter, reportedMeter)
	end := reportedEnd
	if end.Before(session.StartTime) {
		end = session.StartTime
	}
	amountFor := func(meterWh int64, at time.Time) (decimal.Decimal, error) {
		return chargingAmount(session.TariffSnapshot, session.TaxSnapshot, meterWh-session.MeterStartWh, session.StartTime, at)
	}
	amount, err := amountFor(meter, end)
	if err != nil {
		return err
	}
	if amount.GreaterThan(held) {
		// Bill the most energy the held money pays for, so that energy and
		// price still add up.
		fitting, err := largestWithin(session.MeterStartWh, meter, held, func(value int64) (decimal.Decimal, error) { return amountFor(value, end) })
		if err != nil {
			return err
		}
		fittingAmount, err := amountFor(fitting, end)
		if err != nil {
			return err
		}
		if !fittingAmount.GreaterThan(held) {
			meter, amount = fitting, fittingAmount
		} else {
			// Energy does not set this price (a per-minute tariff): bill the
			// most seconds the held money pays for.
			seconds, err := largestWithin(0, int64(end.Sub(session.StartTime)/time.Second), held, func(value int64) (decimal.Decimal, error) {
				return amountFor(meter, session.StartTime.Add(time.Duration(value)*time.Second))
			})
			if err != nil {
				return err
			}
			end = session.StartTime.Add(time.Duration(seconds) * time.Second)
			if amount, err = amountFor(meter, end); err != nil {
				return err
			}
			// A flat price per charge fits neither way: the held money is
			// all that is taken.
			amount = decimal.Min(amount, held)
		}
	}
	reason := billLimitedImpossibleReading
	totalKWh := decimal.NewFromInt(meter - session.MeterStartWh).Div(decimal.NewFromInt(1000))
	if err := tx.Model(&models.ChargingSession{}).Where("id = ?", session.ID).Updates(map[string]any{
		"meter_stop_wh": meter, "latest_meter_wh": meter, "end_time": end, "total_kwh": totalKWh, "total_amount": amount,
		"reported_meter_stop_wh": reportedMeter, "reported_end_time": reportedEnd, "bill_limited_reason": reason, "bill_limited_at": now, "updated_at": now,
	}).Error; err != nil {
		return err
	}
	session.MeterStopWh, session.LatestMeterWh, session.EndTime, session.TotalKWh, session.TotalAmount = &meter, &meter, &end, totalKWh, amount
	session.ReportedMeterStopWh, session.ReportedEndTime, session.BillLimitedReason, session.BillLimitedAt = &reportedMeter, &reportedEnd, &reason, &now
	if session.TraceID != nil {
		_ = service.recordChargingTraceWithRoot(tx, *session.TraceID, session.CPOID, chargingTraceRoot{StartIntentID: session.StartIntentID, SessionID: &session.ID}, "CMS", "CMS", "COMMERCIAL", "POSTGRES", "POST_STOP", "The charger reported more energy than it could deliver; billed on a safe reading", "", models.JSONB{"reported_meter_wh": reportedMeter, "meter_wh": meter, "amount": amount.String(), "hold_amount": held.String(), "currency": session.Currency})
	}
	return nil
}

// largestWithin finds the largest value in [low, high] whose amount is at
// most limit; low when none is. Amounts never fall as the value rises.
func largestWithin(low, high int64, limit decimal.Decimal, amount func(int64) (decimal.Decimal, error)) (int64, error) {
	if high <= low {
		return low, nil
	}
	var failure error
	steps := sort.Search(int(high-low), func(step int) bool {
		if failure != nil {
			return true
		}
		value, err := amount(low + int64(step) + 1)
		if err != nil {
			failure = err
			return true
		}
		return value.GreaterThan(limit)
	})
	return low + int64(steps), failure
}
