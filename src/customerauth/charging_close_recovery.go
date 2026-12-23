package customerauth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/workerobs"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// connectorFreeCloseReason is the close reason of a session whose charger is
// online and silent about it while its connector has shown no charge for the
// CPO's stuck-session timeout. HAL refused the end message (for example its
// reading was lower than an earlier one) or never got it.
const connectorFreeCloseReason = "connector_shows_no_charge"

// requestedCloseReconnectGrace is how long a charger may take to come back
// after our link lost it before a remembered staff close stops waiting for
// it: a restart of the link must not end a charge that is still running.
const requestedCloseReconnectGrace = 10 * time.Minute

// connectorShowsNoCharge reports whether the session's charger is ONLINE,
// has sent nothing for the session for timeout, and its connector has shown
// a status other than a running or paused charge for as long. An unknown
// connector status never qualifies.
func connectorShowsNoCharge(tx *gorm.DB, session models.ChargingSession, now time.Time, timeout time.Duration) (bool, error) {
	cutoff := now.Add(-timeout)
	if sessionSilenceStart(session).After(cutoff) || session.StartTime.After(cutoff) {
		return false, nil
	}
	charger, connector, err := sessionRuntime(tx, session)
	if err != nil || charger == nil || connector == nil {
		return false, err
	}
	if charger.ConnectionState != "ONLINE" || !showsNoCharge(connector.OCPPConnectorStatus) {
		return false, nil
	}
	// The change that ended the last running or paused status. A later
	// change between free statuses (another car plugging in) does not count.
	var since sql.NullTime
	if err := tx.Raw(`SELECT MIN(h.observed_at) FROM connector_status_history h WHERE h.connector_id = @connector
            AND h.id > COALESCE((SELECT MAX(a.id) FROM connector_status_history a WHERE a.connector_id = @connector AND a.ocpp_connector_status IN @active), 0)`,
		map[string]any{"connector": session.ConnectorID, "active": activeChargeConnectorStatuses}).Scan(&since).Error; err != nil {
		return false, fmt.Errorf("load connector status history: %w", err)
	}
	if !since.Valid {
		since.Time = connector.ObservedAt
	}
	return !since.Time.After(cutoff), nil
}

func showsNoCharge(status string) bool {
	return strings.TrimSpace(status) != "" && !slices.Contains(activeChargeConnectorStatuses, status)
}

// sessionRuntime reads what HAL last said about the session's charger and
// connector; nil for one HAL never reported.
func sessionRuntime(tx *gorm.DB, session models.ChargingSession) (*models.HALChargerRuntime, *models.HALConnectorRuntime, error) {
	var chargers []models.HALChargerRuntime
	if err := tx.Where("cms_charger_id = ? AND cpo_id = ?", session.ChargerID, session.CPOID).Limit(1).Find(&chargers).Error; err != nil {
		return nil, nil, fmt.Errorf("load charger runtime: %w", err)
	}
	var connectors []models.HALConnectorRuntime
	if err := tx.Where("cms_connector_id = ? AND cpo_id = ?", session.ConnectorID, session.CPOID).Limit(1).Find(&connectors).Error; err != nil {
		return nil, nil, fmt.Errorf("load connector runtime: %w", err)
	}
	var charger *models.HALChargerRuntime
	var connector *models.HALConnectorRuntime
	if len(chargers) == 1 {
		charger = &chargers[0]
	}
	if len(connectors) == 1 {
		connector = &connectors[0]
	}
	return charger, connector, nil
}

// closeSessionsWithFreeConnector closes the open sessions that
// connectorShowsNoCharge describes. Sessions whose charger accepted a stop
// keep their own rule (closeStopAcceptedFinishedSessions).
func (service *Service) closeSessionsWithFreeConnector(ctx context.Context, limit int) error {
	var ids []uuid.UUID
	now := service.now()
	if err := service.database.WithContext(ctx).Raw(`
		SELECT s.id
		  FROM charging_sessions s
		  JOIN hal_charger_runtime c ON c.cms_charger_id = s.charger_id AND c.cpo_id = s.cpo_id
		  JOIN hal_connector_runtime r ON r.cms_connector_id = s.connector_id AND r.cpo_id = s.cpo_id
		  LEFT JOIN settings st ON st.cpo_id = s.cpo_id
		 WHERE s.end_time IS NULL
		   AND s.closed_by IS NULL
		   AND s.status IN ?
		   AND s.hal_transaction_id IS NOT NULL
		   AND s.stop_accepted_at IS NULL
		   AND c.connection_state = 'ONLINE'
		   AND btrim(r.ocpp_connector_status) <> ''
		   AND r.ocpp_connector_status NOT IN ?
		   AND GREATEST(s.start_time, COALESCE(s.last_hal_fact_at, s.start_time)) <= CAST(? AS timestamptz) - make_interval(mins => COALESCE(st.stuck_session_timeout_minutes, ?))
		 ORDER BY COALESCE(s.last_hal_fact_at, s.start_time), s.id
		 LIMIT ?`, stuckSessionOpenStatuses, activeChargeConnectorStatuses, now, stuckSessionDefaultTimeoutMinutes, limit).Scan(&ids).Error; err != nil {
		return fmt.Errorf("list sessions with a free connector: %w", err)
	}
	var failures []error
	for _, id := range ids {
		var timeout int
		err := service.closeChargingSession(ctx, id, sessionCloseRequest{
			closedBy:       SessionClosedByAutoStuck,
			reason:         connectorFreeCloseReason,
			timeoutMinutes: &timeout,
			stopInitiator:  "CPO",
			eligible: func(tx *gorm.DB, session models.ChargingSession, now time.Time) (bool, error) {
				var err error
				if timeout, err = stuckSessionTimeoutMinutes(tx, session.CPOID); err != nil {
					return false, err
				}
				return connectorShowsNoCharge(tx, session, now, time.Duration(timeout)*time.Minute)
			},
		})
		if err != nil && !errors.Is(err, errStuckCloseHALNotAnswered) && !errors.Is(err, errSessionCloseNotEligible) {
			failures = append(failures, workerobs.Item(fmt.Errorf("auto-close session %s with a free connector: %w", id, err)))
		}
	}
	return errors.Join(failures...)
}

// rememberCloseRequest stores a staff close our charger link did not answer,
// so finishRequestedCloses completes it later. Asking again replaces the
// earlier request.
func (service *Service) rememberCloseRequest(ctx context.Context, sessionID, staffUserID uuid.UUID, reason string) error {
	return service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var session models.ChargingSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&session, "id = ?", sessionID).Error; err != nil {
			return err
		}
		if !sessionOpenForClose(session) {
			return errSessionCloseNotEligible
		}
		now := service.now()
		// Asking again with the same words is the same request.
		if session.CloseRequestedBy == nil || *session.CloseRequestedBy != staffUserID || session.CloseRequestReason == nil || *session.CloseRequestReason != reason || session.CloseRequestDroppedAt != nil {
			if err := auditStaffClose(tx, session, staffUserID, AuditSessionCloseRequested, models.JSONB{"reason": reason}, now); err != nil {
				return err
			}
		}
		if err := tx.Model(&session).Updates(map[string]any{"close_requested_at": now, "close_requested_by": staffUserID, "close_request_reason": reason, "close_request_dropped_at": nil, "updated_at": now}).Error; err != nil {
			return err
		}
		if session.TraceID != nil {
			_ = service.recordChargingTraceWithRoot(tx, *session.TraceID, session.CPOID, chargingTraceRoot{StartIntentID: session.StartIntentID, SessionID: &session.ID}, "CMS", "CMS", "LIFECYCLE", "POSTGRES", "STOPPING", "CPO staff asked to close; the charger gateway did not answer, so the close is remembered", "", models.JSONB{"closed_by": SessionClosedByCPOStaff, "reason": reason})
		}
		return service.emitChargingSessionChanged(tx, session)
	})
}

// What to do with a remembered staff close now.
type requestedCloseStep int

const (
	requestedCloseWait requestedCloseStep = iota
	requestedCloseFinish
	requestedCloseDrop
)

// requestedCloseDecision decides from what HAL reported since the request:
//   - the charger is away: finish once it had time to come back;
//   - the charger is back and its connector shows no charge: finish;
//   - the charger reports this charge again (a new meter reading, or a running
//     or paused status): drop the request, a live charge is not cut off;
//   - the charger is back but has not said anything about the charge yet:
//     wait, at most the CPO's stuck-session timeout.
func requestedCloseDecision(tx *gorm.DB, session models.ChargingSession, now time.Time) (requestedCloseStep, error) {
	if session.CloseRequestedAt == nil || session.CloseRequestDroppedAt != nil {
		return requestedCloseWait, nil
	}
	requested := *session.CloseRequestedAt
	charger, connector, err := sessionRuntime(tx, session)
	if err != nil {
		return requestedCloseWait, err
	}
	if charger == nil {
		return requestedCloseFinish, nil
	}
	if charger.ConnectionState != "ONLINE" {
		if now.Sub(charger.ObservedAt) >= requestedCloseReconnectGrace {
			return requestedCloseFinish, nil
		}
		return requestedCloseWait, nil
	}
	metered := session.MeterObservedAt != nil && session.MeterObservedAt.After(requested)
	if connector != nil && showsNoCharge(connector.OCPPConnectorStatus) && (!metered || !session.MeterObservedAt.After(connector.ObservedAt)) {
		return requestedCloseFinish, nil
	}
	if metered || (connector != nil && connector.ObservedAt.After(requested) && slices.Contains(activeChargeConnectorStatuses, connector.OCPPConnectorStatus)) {
		return requestedCloseDrop, nil
	}
	timeout, err := stuckSessionTimeoutMinutes(tx, session.CPOID)
	if err != nil {
		return requestedCloseWait, err
	}
	quietSince := requested
	for _, at := range []time.Time{charger.ObservedAt, sessionSilenceStart(session)} {
		if at.After(quietSince) {
			quietSince = at
		}
	}
	if now.Sub(quietSince) >= time.Duration(timeout)*time.Minute {
		return requestedCloseFinish, nil
	}
	return requestedCloseWait, nil
}

// finishRequestedCloses completes the staff closes that were remembered while
// our charger link did not answer (ADR 0018 rule 21).
func (service *Service) finishRequestedCloses(ctx context.Context, limit int) error {
	var sessions []models.ChargingSession
	if err := service.database.WithContext(ctx).Where("close_requested_at IS NOT NULL AND close_request_dropped_at IS NULL AND end_time IS NULL").
		Order("close_requested_at, id").Limit(limit).Find(&sessions).Error; err != nil {
		return fmt.Errorf("list requested closes: %w", err)
	}
	var failures []error
	for _, session := range sessions {
		step, err := requestedCloseDecision(service.database.WithContext(ctx), session, service.now())
		switch {
		case err != nil:
		case step == requestedCloseDrop:
			err = service.dropRequestedClose(ctx, session.ID)
		case step == requestedCloseFinish:
			err = service.closeChargingSession(ctx, session.ID, sessionCloseRequest{
				closedBy:      SessionClosedByCPOStaff,
				actorID:       session.CloseRequestedBy,
				reason:        *session.CloseRequestReason,
				stopInitiator: "CPO",
				halReason:     cpoStaffCloseHALReason,
				eligible: func(tx *gorm.DB, current models.ChargingSession, now time.Time) (bool, error) {
					step, err := requestedCloseDecision(tx, current, now)
					return step == requestedCloseFinish, err
				},
			})
		}
		if err != nil && !errors.Is(err, errStuckCloseHALNotAnswered) && !errors.Is(err, errSessionCloseNotEligible) {
			failures = append(failures, workerobs.Item(fmt.Errorf("finish requested close of session %s: %w", session.ID, err)))
		}
	}
	return errors.Join(failures...)
}

// dropRequestedClose gives up a remembered close because the charge is
// running again. The office sees it and may close it again.
func (service *Service) dropRequestedClose(ctx context.Context, sessionID uuid.UUID) error {
	return service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var session models.ChargingSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&session, "id = ?", sessionID).Error; err != nil {
			return err
		}
		now := service.now()
		if step, err := requestedCloseDecision(tx, session, now); err != nil || step != requestedCloseDrop || session.EndTime != nil {
			return err
		}
		if err := tx.Model(&session).Updates(map[string]any{"close_request_dropped_at": now, "updated_at": now}).Error; err != nil {
			return err
		}
		if session.TraceID != nil {
			_ = service.recordChargingTraceWithRoot(tx, *session.TraceID, session.CPOID, chargingTraceRoot{StartIntentID: session.StartIntentID, SessionID: &session.ID}, "CMS", "CMS", "LIFECYCLE", "POSTGRES", "CHARGING", "The charger is still charging, so the remembered close was dropped", "", models.JSONB{"closed_by": SessionClosedByCPOStaff})
		}
		return service.emitChargingSessionChanged(tx, session)
	})
}
