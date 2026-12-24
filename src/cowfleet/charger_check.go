package cowfleet

import (
	"fmt"
	"net/http"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowpricing"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Where a CPO lets its van chargers go offline (ROAMING setting
// chargers_can_go_offline), the Driver answers for a charger the backend
// cannot see: "works" keeps the van bookable for charger_check_minutes, "does
// not work" takes it off the list until the Driver says it works again. An
// answer always comes with a position and a battery level, and counts only for
// the shift and the van assignment it was given in. It never starts a charge:
// that still needs a connected charger.

var errChargerAnswerReading = apiError(http.StatusBadRequest, "charger_answer_needs_reading",
	"charger_working needs the position and the battery level in the same reading.")

// ChargerAnswer is the latest answer of a van's Driver in the running shift.
type ChargerAnswer struct {
	Working bool
	At      time.Time
	// NotWorkingSince is the first "does not work" after the last "works";
	// nil when the latest answer is "works".
	NotWorkingSince *time.Time
}

// ChargerAnswers returns the answer that counts for each Unit; a Unit without
// one is absent. It does no authorization of its own.
func ChargerAnswers(database *gorm.DB, cpoID uuid.UUID, unitIDs []uuid.UUID, now time.Time) (map[uuid.UUID]ChargerAnswer, error) {
	result := map[uuid.UUID]ChargerAnswer{}
	if len(unitIDs) == 0 {
		return result, nil
	}
	var rows []struct {
		UnitID  uuid.UUID
		Working bool
		At      time.Time
		Since   *time.Time
	}
	if err := database.Raw(`WITH answers AS (
            SELECT t.unit_id, t.id, t.observed_at, t.charger_working
            FROM cow_unit_driver_assignments a
            JOIN cow_driver_duty_sessions s ON s.cpo_id = a.cpo_id AND s.driver_id = a.driver_id AND `+openShiftSQL("s.")+`
            JOIN cow_unit_telemetry t ON t.cpo_id = a.cpo_id AND t.unit_id = a.unit_id AND t.recorded_by_driver_id = a.driver_id
                AND t.charger_working IS NOT NULL AND t.recorded_at >= GREATEST(a.assigned_at, s.started_at)
            WHERE a.cpo_id = ? AND a.unit_id IN ? AND a.ended_at IS NULL)
        SELECT DISTINCT ON (l.unit_id) l.unit_id, l.charger_working AS working, l.observed_at AS at,
            CASE WHEN NOT l.charger_working THEN (
                SELECT MIN(n.observed_at) FROM answers n WHERE n.unit_id = l.unit_id AND NOT n.charger_working AND n.observed_at > COALESCE((
                    SELECT MAX(y.observed_at) FROM answers y WHERE y.unit_id = l.unit_id AND y.charger_working), '-infinity')) END AS since
        FROM answers l ORDER BY l.unit_id, l.observed_at DESC, l.charger_working, l.id DESC`, now, cpoID, unitIDs).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load charger answers: %w", err)
	}
	for _, row := range rows {
		answer := ChargerAnswer{Working: row.Working, At: row.At.UTC()}
		if !row.Working {
			since := row.At.UTC()
			if row.Since != nil {
				since = row.Since.UTC()
			}
			answer.NotWorkingSince = &since
		}
		result[row.UnitID] = answer
	}
	return result, nil
}

// validUntil is when a "works" stops counting.
func (answer ChargerAnswer) validUntil(settings cowpricing.RoamingSettings) time.Time {
	return answer.At.Add(time.Duration(settings.ChargerCheckMinutes) * time.Minute)
}

// chargerReason says why the charger keeps a van off the list, or "".
func chargerReason(settings cowpricing.RoamingSettings, offline bool, answer ChargerAnswer, now time.Time) string {
	switch {
	case !settings.ChargersCanGoOffline && offline:
		return RoamingReasonChargerOffline
	case !settings.ChargersCanGoOffline:
		return ""
	case answer.NotWorkingSince != nil:
		return RoamingReasonChargerNotWorking
	case offline && (!answer.Working || !now.Before(answer.validUntil(settings))):
		return RoamingReasonChargerCheckNeeded
	}
	return ""
}

// DriverChargerCheck is the charger question as the Driver app shows it.
type DriverChargerCheck struct {
	// Needed: the van is off the list until the Driver answers "works".
	Needed bool `json:"needed"`
	// ChargerOnline: the backend sees the charger, so no answer is needed
	// unless the Driver said it does not work.
	ChargerOnline bool       `json:"charger_online"`
	Working       *bool      `json:"working"`
	AnsweredAt    *time.Time `json:"answered_at"`
	// ValidUntil is set for a "works" that still counts.
	ValidUntil   *time.Time `json:"valid_until"`
	EveryMinutes int        `json:"every_minutes"`
}

// driverChargerCheck is nil when the van is not ROAMING in a Zone or its CPO
// expects chargers to stay connected.
func driverChargerCheck(database *gorm.DB, cpoID uuid.UUID, unit unitRow, now time.Time) (*DriverChargerCheck, error) {
	if unit.ZoneID == nil || unit.OperatingMode == nil || *unit.OperatingMode != ModeRoaming {
		return nil, nil
	}
	settings, err := cowpricing.LoadRoamingSettings(database, cpoID, *unit.ZoneID)
	if err != nil || !settings.ChargersCanGoOffline {
		return nil, err
	}
	offline, err := OfflineChargers(database, cpoID, []uuid.UUID{unit.ChargerID}, now)
	if err != nil {
		return nil, err
	}
	answers, err := ChargerAnswers(database, cpoID, []uuid.UUID{unit.ID}, now)
	if err != nil {
		return nil, err
	}
	_, isOffline := offline[unit.ChargerID]
	answer, answered := answers[unit.ID]
	check := &DriverChargerCheck{Needed: chargerReason(settings, isOffline, answer, now) != "", ChargerOnline: !isOffline,
		EveryMinutes: settings.ChargerCheckMinutes}
	if answered {
		working, at := answer.Working, answer.At
		check.Working, check.AnsweredAt = &working, &at
		if until := answer.validUntil(settings); working && now.Before(until) {
			check.ValidUntil = &until
		}
	}
	return check, nil
}
