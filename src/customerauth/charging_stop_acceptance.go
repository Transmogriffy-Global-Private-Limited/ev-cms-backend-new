package customerauth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/workerobs"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A charger can answer a stop with Accepted and keep charging (ADR 0018 rule
// 23). CMS records the first acceptance and the meter the charger had then.
// When HAL reports that the charger ignored the stop through every re-send,
// or the charger later rejects a re-sent stop (it no longer knows the
// transaction), the session is flagged for the office and billing stops at
// that accepted meter and time. Energy after it is the CPO's loss.

// stopIgnoredCategory is HAL's last_error_category for a stop the charger
// accepted but kept charging through.
const stopIgnoredCategory = "stop_ignored"

// applyStopAcceptanceFact records stop acceptance evidence from a STOP
// command fact on its open session and flags an ignored stop. It reports
// whether the session has a recorded acceptance, so a later rejection does
// not reopen it. The caller holds the command row lock; the session row is
// locked here.
func (service *Service) applyStopAcceptanceFact(tx *gorm.DB, command models.HALCommandRecord, state string, p models.JSONB) (bool, error) {
	var session models.ChargingSession
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&session, "id = ?", *command.ChargingSessionID).Error; err != nil {
		return false, err
	}
	if session.EndTime != nil {
		return session.StopAcceptedAt != nil, nil
	}
	updates := map[string]any{}
	if session.StopAcceptedAt == nil {
		at, meter, ok := stopAcceptanceEvidence(session, state, p, service.now())
		if ok {
			updates["stop_accepted_at"], updates["stop_accepted_meter_wh"] = at, meter
			session.StopAcceptedAt, session.StopAcceptedMeterWh = &at, &meter
		}
	}
	category, _ := p["last_error_category"].(string)
	ignored := session.StopAcceptedAt != nil && (category == stopIgnoredCategory || state == "OCPP_REJECTED")
	if ignored && session.StopIgnoredAt == nil {
		now := service.now()
		updates["stop_ignored_at"] = now
		session.StopIgnoredAt = &now
	}
	if len(updates) == 0 {
		return session.StopAcceptedAt != nil, nil
	}
	updates["updated_at"] = service.now()
	if err := tx.Model(&session).Updates(updates).Error; err != nil {
		return false, err
	}
	if _, flagged := updates["stop_ignored_at"]; flagged {
		if session.TraceID != nil {
			_ = service.recordChargingTraceWithRoot(tx, *session.TraceID, session.CPOID, chargingTraceRoot{StartIntentID: session.StartIntentID, SessionID: &session.ID}, "HAL", "CMS", "FAILURE", "POSTGRES", "STOPPING", "Charger did not stop after accepting the stop; billing stops at the accepted meter", "", models.JSONB{"meter_wh": *session.StopAcceptedMeterWh, "state": state})
		}
		return true, service.emitChargingSessionChanged(tx, session)
	}
	return true, nil
}

// stopAcceptanceEvidence prefers HAL's own record of the first acceptance.
// Without it (a HAL that does not send it yet), an Accepted fact counts at
// its own time with the session's latest meter.
func stopAcceptanceEvidence(session models.ChargingSession, state string, p models.JSONB, now time.Time) (time.Time, int64, bool) {
	at, okAt := factTime(p, "stop_accepted_at")
	meter, okMeter := factInt(p, "stop_accepted_meter_wh")
	if !okAt || !okMeter {
		if state != "OCPP_ACCEPTED" {
			return time.Time{}, 0, false
		}
		at, okAt = factTime(p, "occurred_at")
		if !okAt {
			at = now
		}
		meter = session.MeterStartWh
		if session.LatestMeterWh != nil {
			meter = *session.LatestMeterWh
		}
	}
	if meter < session.MeterStartWh {
		meter = session.MeterStartWh
	}
	if at.Before(session.StartTime) {
		at = session.StartTime
	}
	return at.UTC(), meter, true
}

// billableStop limits a meter reading and its time to the accepted stop when
// the charger ignored that stop. Otherwise both are returned unchanged.
func billableStop(session models.ChargingSession, meterWh int64, at time.Time) (int64, time.Time) {
	if session.StopIgnoredAt == nil || session.StopAcceptedAt == nil || session.StopAcceptedMeterWh == nil {
		return meterWh, at
	}
	if meterWh > *session.StopAcceptedMeterWh {
		meterWh = *session.StopAcceptedMeterWh
	}
	if at.After(*session.StopAcceptedAt) {
		at = *session.StopAcceptedAt
	}
	return meterWh, at
}

// stopAcceptedFinishedCloseReason is the close reason when the charger
// accepted the stop, its meter stayed flat and its connector no longer shows
// a charge, but it never sent the end message.
const stopAcceptedFinishedCloseReason = "stop_accepted_charger_finished"

// activeChargeConnectorStatuses are the OCPP connector statuses that still
// show a charge in progress (energy flowing or paused).
var activeChargeConnectorStatuses = []string{"Charging", "SuspendedEV", "SuspendedEVSE"}

// stopAcceptedFlatSince is when the meter last rose, or the stop acceptance
// or the start if later: a flat-meter close counts from the newest of them.
func stopAcceptedFlatSince(session models.ChargingSession) time.Time {
	since := session.StartTime
	for _, at := range []*time.Time{session.MeterChangedAt, session.StopAcceptedAt} {
		if at != nil && at.After(since) {
			since = *at
		}
	}
	return since
}

// stopAcceptedChargerFinished reports, under the caller's session lock,
// whether a stopping session may be closed although the charger is online:
// the charger accepted the stop, the meter has not risen for minFlat, and
// HAL's latest connector status no longer shows a charge. An unknown
// connector status never qualifies.
func stopAcceptedChargerFinished(tx *gorm.DB, session models.ChargingSession, now time.Time, minFlat time.Duration) (bool, error) {
	if session.Status != constants.SessionStatusStopPending || session.StopAcceptedAt == nil || session.EndTime != nil {
		return false, nil
	}
	if now.Sub(stopAcceptedFlatSince(session)) < minFlat {
		return false, nil
	}
	var runtime models.HALConnectorRuntime
	if err := tx.First(&runtime, "cms_connector_id = ? AND cpo_id = ?", session.ConnectorID, session.CPOID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	for _, status := range activeChargeConnectorStatuses {
		if runtime.OCPPConnectorStatus == status {
			return false, nil
		}
	}
	return true, nil
}

// closeStopAcceptedFinishedSessions is the automatic close for chargers that
// accepted the stop and finished but never sent the end message. It uses the
// CPO's stuck-session timeout, read again under the lock.
func (service *Service) closeStopAcceptedFinishedSessions(ctx context.Context, limit int) error {
	type candidate struct {
		ID             uuid.UUID
		TimeoutMinutes int
	}
	var candidates []candidate
	now := service.now()
	if err := service.database.WithContext(ctx).Raw(`
		SELECT s.id, COALESCE(st.stuck_session_timeout_minutes, ?) AS timeout_minutes
		  FROM charging_sessions s
		  JOIN hal_connector_runtime r ON r.cms_connector_id = s.connector_id AND r.cpo_id = s.cpo_id
		  LEFT JOIN settings st ON st.cpo_id = s.cpo_id
		 WHERE s.end_time IS NULL
		   AND s.closed_by IS NULL
		   AND s.status = ?
		   AND s.hal_transaction_id IS NOT NULL
		   AND s.stop_accepted_at IS NOT NULL
		   AND r.ocpp_connector_status NOT IN ?
		   AND GREATEST(s.start_time, s.stop_accepted_at, COALESCE(s.meter_changed_at, s.start_time)) <= CAST(? AS timestamptz) - make_interval(mins => COALESCE(st.stuck_session_timeout_minutes, ?))
		 ORDER BY s.stop_accepted_at, s.id
		 LIMIT ?`, stuckSessionDefaultTimeoutMinutes, constants.SessionStatusStopPending, activeChargeConnectorStatuses, now, stuckSessionDefaultTimeoutMinutes, limit).Scan(&candidates).Error; err != nil {
		return fmt.Errorf("list finished stopping sessions: %w", err)
	}
	var failures []error
	for _, item := range candidates {
		timeout := item.TimeoutMinutes
		err := service.closeChargingSession(ctx, item.ID, sessionCloseRequest{
			closedBy:       SessionClosedByAutoStuck,
			reason:         stopAcceptedFinishedCloseReason,
			timeoutMinutes: &timeout,
			stopInitiator:  "CPO",
			eligible: func(tx *gorm.DB, session models.ChargingSession, now time.Time) (bool, error) {
				minutes, err := stuckSessionTimeoutMinutes(tx, session.CPOID)
				if err != nil {
					return false, err
				}
				return stopAcceptedChargerFinished(tx, session, now, time.Duration(minutes)*time.Minute)
			},
		})
		if err != nil && !errors.Is(err, errStuckCloseHALNotAnswered) && !errors.Is(err, errSessionCloseNotEligible) {
			failures = append(failures, workerobs.Item(fmt.Errorf("auto-close finished session %s: %w", item.ID, err)))
		}
	}
	return errors.Join(failures...)
}
