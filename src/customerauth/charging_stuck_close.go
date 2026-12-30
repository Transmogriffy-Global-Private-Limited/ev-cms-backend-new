package customerauth

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/halclient"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/halops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/workerobs"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Who ended a session in CMS before its charger confirmed the end (ADR 0018
// rules 21 and 22). Stored in charging_sessions.closed_by.
const (
	SessionClosedByAutoStuck = "AUTO_STUCK"
	SessionClosedByCustomer  = "CUSTOMER"
	SessionClosedByCPOStaff  = "CPO_STAFF"
)

const (
	stuckSessionAutoCloseReason        = "stuck_session_auto_close"
	stuckSessionDefaultTimeoutMinutes  = 30
	stuckSessionCloseDefaultBatchLimit = 50
)

// errStuckCloseHALNotAnswered means HAL gave no answer for the session in this
// attempt. The session is not closed, so a HAL outage never closes sessions in
// bulk; the next pass tries again.
var errStuckCloseHALNotAnswered = errors.New("HAL did not answer for the session; not closed")

// stuckSessionOpenStatuses are the statuses of a session that still has no
// end time and may be closed in CMS.
var stuckSessionOpenStatuses = []constants.SessionStatus{constants.SessionStatusActive, constants.SessionStatusStopPending, constants.SessionStatusReconciliationRequired}

type sessionCloseRequest struct {
	closedBy       string
	actorID        *uuid.UUID
	reason         string
	timeoutMinutes *int
	// stopInitiator is what HAL records as the stop's requester: CPO for the
	// automatic and staff closes, CUSTOMER for a customer close.
	stopInitiator string
	// halReason is the stop reason sent to HAL when it differs from reason
	// (a staff close keeps its free-text reason in CMS only).
	halReason string
	// eligible re-checks, under the session row lock, that this close is
	// still allowed (for example the charger is still offline and silent).
	eligible func(tx *gorm.DB, session models.ChargingSession, now time.Time) (bool, error)
}

// CloseStuckSessions is the automatic close (ADR 0018 rule 21). It runs in
// every HAL reconciliation pass and closes sessions whose charger is OFFLINE
// by HAL's own connection fact, or has not come back for the CPO's
// stuck-session timeout since HAL restarted (UNKNOWN), and has sent no session
// fact for that timeout. It also finishes remembered staff closes and closes
// sessions whose connector shows no charge. One session's failure never stops
// the others.
func (service *Service) CloseStuckSessions(ctx context.Context, limit int) error {
	if service.hal == nil || !service.hal.Available() {
		return nil
	}
	if limit < 1 {
		limit = stuckSessionCloseDefaultBatchLimit
	}
	type candidate struct {
		ID             uuid.UUID
		TimeoutMinutes int
	}
	var candidates []candidate
	now := service.now()
	if err := service.database.WithContext(ctx).Raw(`
		SELECT s.id, COALESCE(st.stuck_session_timeout_minutes, ?) AS timeout_minutes
		  FROM charging_sessions s
		  JOIN hal_charger_runtime r ON r.cms_charger_id = s.charger_id AND r.cpo_id = s.cpo_id
		  LEFT JOIN settings st ON st.cpo_id = s.cpo_id
		 WHERE s.end_time IS NULL
		   AND s.status IN ?
		   AND s.hal_transaction_id IS NOT NULL
		   AND (r.connection_state = 'OFFLINE'
		        OR (r.connection_state = 'UNKNOWN' AND r.observed_at <= CAST(? AS timestamptz) - make_interval(mins => COALESCE(st.stuck_session_timeout_minutes, ?))))
		   AND COALESCE(s.last_hal_fact_at, s.start_time) <= CAST(? AS timestamptz) - make_interval(mins => COALESCE(st.stuck_session_timeout_minutes, ?))
		 ORDER BY COALESCE(s.last_hal_fact_at, s.start_time), s.id
		 LIMIT ?`, stuckSessionDefaultTimeoutMinutes, stuckSessionOpenStatuses, now, stuckSessionDefaultTimeoutMinutes, now, stuckSessionDefaultTimeoutMinutes, limit).Scan(&candidates).Error; err != nil {
		return fmt.Errorf("list stuck charging sessions: %w", err)
	}
	var failures []error
	// Remembered staff closes go first, so they keep the staff member's name.
	if err := service.finishRequestedCloses(ctx, limit); err != nil {
		failures = append(failures, err)
	}
	for _, item := range candidates {
		timeout := item.TimeoutMinutes
		err := service.closeChargingSession(ctx, item.ID, sessionCloseRequest{
			closedBy:       SessionClosedByAutoStuck,
			reason:         stuckSessionAutoCloseReason,
			timeoutMinutes: &timeout,
			stopInitiator:  "CPO",
			eligible:       stuckSessionStillSilentAndOffline,
		})
		if err != nil && !errors.Is(err, errStuckCloseHALNotAnswered) && !errors.Is(err, errSessionCloseNotEligible) {
			failures = append(failures, workerobs.Item(fmt.Errorf("auto-close session %s: %w", item.ID, err)))
		}
	}
	// An online charger that accepted the stop and finished, but never sent
	// the end message (rule 23).
	if err := service.closeStopAcceptedFinishedSessions(ctx, limit); err != nil {
		failures = append(failures, err)
	}
	// An online charger whose end message never counted.
	if err := service.closeSessionsWithFreeConnector(ctx, limit); err != nil {
		failures = append(failures, err)
	}
	return errors.Join(failures...)
}

var errSessionCloseNotEligible = errors.New("charging session is no longer eligible for this close")

// stuckSessionStillSilentAndOffline re-reads, under the session lock, the
// conditions the candidate query used: a fact or a reconnect that arrived in
// the meantime keeps the session open. The timeout is read again, so a CPO
// change applies at once.
func stuckSessionStillSilentAndOffline(tx *gorm.DB, session models.ChargingSession, now time.Time) (bool, error) {
	var runtime models.HALChargerRuntime
	if err := tx.First(&runtime, "cms_charger_id = ? AND cpo_id = ?", session.ChargerID, session.CPOID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	timeout, err := stuckSessionTimeoutMinutes(tx, session.CPOID)
	if err != nil {
		return false, err
	}
	cutoff := now.Add(-time.Duration(timeout) * time.Minute)
	switch runtime.ConnectionState {
	case "OFFLINE":
	case "UNKNOWN":
		// Every charger is UNKNOWN after a HAL restart until it reconnects;
		// one that stays away for the whole timeout is as good as offline.
		if runtime.ObservedAt.After(cutoff) {
			return false, nil
		}
	default:
		return false, nil
	}
	return !sessionSilenceStart(session).After(cutoff), nil
}

func stuckSessionTimeoutMinutes(tx *gorm.DB, cpoID uuid.UUID) (int, error) {
	var settings models.Settings
	err := tx.Select("stuck_session_timeout_minutes").First(&settings, "cpo_id = ?", cpoID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return stuckSessionDefaultTimeoutMinutes, nil
	}
	if err != nil {
		return 0, err
	}
	return settings.StuckSessionTimeoutMinutes, nil
}

// sessionSilenceStart is the last time CMS heard from the charger about this
// session. A session without a stamp (none after migration 000095) falls back
// to its start time.
func sessionSilenceStart(session models.ChargingSession) time.Time {
	if session.LastHALFactAt != nil {
		return *session.LastHALFactAt
	}
	return session.StartTime
}

// closeChargingSession is the one close path shared by the automatic,
// customer and CPO staff closes. It first makes sure HAL holds a stop for the
// transaction and answered for it in this attempt, then ends the session on
// the last accepted meter value and settles it through the normal settlement.
func (service *Service) closeChargingSession(ctx context.Context, sessionID uuid.UUID, request sessionCloseRequest) error {
	if service.hal == nil || !service.hal.Available() {
		return errStuckCloseHALNotAnswered
	}
	var session models.ChargingSession
	if err := service.database.WithContext(ctx).First(&session, "id = ?", sessionID).Error; err != nil {
		return err
	}
	if !sessionOpenForClose(session) {
		return errSessionCloseNotEligible
	}
	if ok, err := request.eligible(service.database.WithContext(ctx), session, service.now()); err != nil {
		return err
	} else if !ok {
		return errSessionCloseNotEligible
	}
	if err := service.ensureCloseStopAnswered(ctx, session, request); err != nil {
		return err
	}
	return service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var locked models.ChargingSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&locked, "id = ?", sessionID).Error; err != nil {
			return err
		}
		now := service.now()
		if !sessionOpenForClose(locked) {
			return errSessionCloseNotEligible
		}
		if ok, err := request.eligible(tx, locked, now); err != nil {
			return err
		} else if !ok {
			return errSessionCloseNotEligible
		}
		meterStop, endTime := closedSessionMeterAndEnd(locked, now)
		meterStop, endTime = billableStop(locked, meterStop, endTime)
		amount, err := chargingAmount(locked.TariffSnapshot, locked.TaxSnapshot, meterStop-locked.MeterStartWh, locked.StartTime, endTime)
		if err != nil {
			return err
		}
		totalKWh := decimal.NewFromInt(meterStop - locked.MeterStartWh).Div(decimal.NewFromInt(1000))
		reason := request.reason
		updates := map[string]any{
			"meter_stop_wh": meterStop, "end_time": endTime, "total_kwh": totalKWh, "total_amount": amount,
			"status": constants.SessionStatusReconciliationRequired, "settlement_status": "RECONCILIATION_REQUIRED",
			"closed_by": request.closedBy, "closed_at": now, "close_reason": reason, "closed_by_actor_id": request.actorID,
			"close_timeout_minutes": request.timeoutMinutes, "updated_at": now,
		}
		if err := tx.Model(&locked).Updates(updates).Error; err != nil {
			return err
		}
		if locked.TraceID != nil {
			data := models.JSONB{"closed_by": request.closedBy, "reason": reason, "meter_wh": meterStop, "amount": amount.String(), "currency": locked.Currency, "status": string(constants.SessionStatusReconciliationRequired)}
			if request.timeoutMinutes != nil {
				data["close_timeout_minutes"] = *request.timeoutMinutes
			}
			_ = service.recordChargingTraceWithRoot(tx, *locked.TraceID, locked.CPOID, chargingTraceRoot{StartIntentID: locked.StartIntentID, SessionID: &locked.ID}, "CMS", "CMS", "LIFECYCLE", "POSTGRES", "POST_STOP", "Session closed in CMS before the charger confirmed the end", "", data)
		}
		closedBy, closedAt := request.closedBy, now
		locked.MeterStopWh, locked.EndTime, locked.TotalKWh, locked.TotalAmount = &meterStop, &endTime, totalKWh, amount
		locked.Status, locked.SettlementStatus, locked.ClosedBy, locked.ClosedAt = constants.SessionStatusReconciliationRequired, "RECONCILIATION_REQUIRED", &closedBy, &closedAt
		if err := service.settleCompletedSession(tx, &locked); err != nil {
			return err
		}
		if request.closedBy == SessionClosedByCPOStaff && request.actorID != nil {
			details := models.JSONB{"reason": reason, "amount": locked.TotalAmount.StringFixed(2), "currency": locked.Currency}
			if err := auditStaffClose(tx, locked, *request.actorID, AuditSessionClosedByStaff, details, now); err != nil {
				return err
			}
		}
		return service.emitChargingSessionChanged(tx, locked)
	})
}

func (request sessionCloseRequest) halStopReason() string {
	if request.halReason != "" {
		return request.halReason
	}
	return request.reason
}

func sessionOpenForClose(session models.ChargingSession) bool {
	if session.EndTime != nil || session.HALTransactionID == nil || session.ClosedBy != nil {
		return false
	}
	for _, status := range stuckSessionOpenStatuses {
		if session.Status == status {
			return true
		}
	}
	return false
}

// closedSessionMeterAndEnd bills on the last accepted meter value (ADR 0018
// rule 21) and ends the session at that reading's time, so a time-priced
// tariff never charges the silent gap. Without a reading the session ends at
// its start with no energy. The reading time is kept within [start, now].
func closedSessionMeterAndEnd(session models.ChargingSession, now time.Time) (int64, time.Time) {
	meterStop, endTime := session.MeterStartWh, session.StartTime
	if session.LatestMeterWh != nil && *session.LatestMeterWh >= session.MeterStartWh {
		meterStop = *session.LatestMeterWh
		if session.MeterObservedAt != nil {
			endTime = *session.MeterObservedAt
		}
	}
	if endTime.Before(session.StartTime) {
		endTime = session.StartTime
	}
	if endTime.After(now) {
		endTime = now
	}
	return meterStop, endTime
}

// ensureCloseStopAnswered makes sure HAL holds a stop for the session's
// transaction before CMS closes it, so the charger is stopped when it comes
// back (HAL re-arms an AMBIGUOUS stop on reconnect, rule 23). An existing stop
// is looked up; otherwise, or when the charger rejected it, a new one is sent.
// Any HAL answer counts, including AMBIGUOUS for an offline charger. No answer
// leaves the session open.
func (service *Service) ensureCloseStopAnswered(ctx context.Context, session models.ChargingSession, request sessionCloseRequest) error {
	var existing models.HALCommandRecord
	err := service.database.WithContext(ctx).Where("charging_session_id = ? AND kind = ?", session.ID, "STOP").Order("created_at DESC").First(&existing).Error
	if err == nil {
		result, lookupErr := service.hal.ReconcileCommand(ctx, existing.CMSCommandID)
		switch {
		case lookupErr == nil:
			if err := service.ReconcileStopCommand(ctx, existing.CMSCommandID, result); err != nil {
				return err
			}
			if result.State != "OCPP_REJECTED" {
				return nil
			}
			// The charger rejected that stop: HAL holds nothing it will send,
			// so send a new one, which HAL re-arms (follow-up 1.3b).
		case errors.Is(lookupErr, halops.ErrCommandNotFound):
			// HAL never stored that stop: record it and send a new one.
			if err := service.ReconcileConfirmedAbsentStopCommand(ctx, existing.CMSCommandID); err != nil {
				return err
			}
		default:
			return errStuckCloseHALNotAnswered
		}
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	return service.sendCloseStop(ctx, session.ID, request)
}

// sendCloseStop persists and sends a stop for a session being closed. It
// mirrors StopCharging's command record and trace; the HAL requester is CPO
// (automatic or staff close) or CUSTOMER.
func (service *Service) sendCloseStop(ctx context.Context, sessionID uuid.UUID, request sessionCloseRequest) error {
	var session models.ChargingSession
	if err := service.database.WithContext(ctx).First(&session, "id = ?", sessionID).Error; err != nil {
		return err
	}
	if !sessionOpenForClose(session) {
		return errSessionCloseNotEligible
	}
	var connector models.Connector
	if err := service.database.WithContext(ctx).First(&connector, "id = ? AND cpo_id = ?", session.ConnectorID, session.CPOID).Error; err != nil {
		return err
	}
	var charger models.Charger
	if err := service.database.WithContext(ctx).First(&charger, "id = ? AND cpo_id = ?", session.ChargerID, session.CPOID).Error; err != nil {
		return err
	}
	commandID := uuid.New()
	traceID := uuid.New()
	if session.TraceID != nil {
		traceID = *session.TraceID
	}
	now := service.now()
	expires := now.Add(chargingCommandLifetime)
	if err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&models.HALCommandRecord{CMSCommandID: commandID, TraceID: &traceID, CPOID: session.CPOID, Kind: "STOP", ChargingSessionID: &sessionID, State: "PERSISTED", CommandExpiresAt: expires, CreatedAt: now, UpdatedAt: now}).Error; err != nil {
			return err
		}
		linkage := chargingTraceRoot{StartIntentID: session.StartIntentID, SessionID: &sessionID, CommandID: &commandID}
		_ = service.recordChargingTraceWithRoot(tx, traceID, session.CPOID, linkage, "CMS", "CMS", "COMMAND", "POSTGRES", "STOPPING", "Stop command persisted for a CMS session close", "", models.JSONB{"cms_command_id": commandID.String(), "status": "PERSISTED", "closed_by": request.closedBy, "reason": request.halStopReason()})
		if session.TraceID == nil {
			if err := tx.Model(&models.ChargingSession{}).Where("id = ?", sessionID).Update("trace_id", traceID).Error; err != nil {
				return err
			}
		}
		return tx.Model(&models.ChargingSession{}).Where("id = ? AND status = ? AND end_time IS NULL", sessionID, constants.SessionStatusActive).Updates(map[string]any{"status": constants.SessionStatusStopPending, "updated_at": now}).Error
	}); err != nil {
		return err
	}
	command, err := service.hal.RequestStop(ctx, halops.StopRequest{TraceID: traceID, CMSCommandID: commandID, CMSChargingSessionID: sessionID, CPOID: session.CPOID, CustomerID: session.CustomerID, CMSChargerID: charger.ID, CMSConnectorID: connector.ID, ChargerOCPPIdentity: charger.OCPPIdentity, OCPPConnectorNumber: connector.ConnectorNumber, HALTransactionID: *session.HALTransactionID, OCPPTransactionID: session.TransactionID, RequestedStopInitiator: request.stopInitiator, RequestedStopReason: request.halStopReason(), CommandExpiresAt: expires}, uuid.NewString())
	if err != nil {
		if markErr := service.markHALStopCommandFailure(ctx, commandID, err); markErr != nil {
			log.Printf("record stop command failure for session close: %v", markErr)
		}
		return errStuckCloseHALNotAnswered
	}
	if command.HALCommandID == uuid.Nil {
		if markErr := service.markHALStopCommandFailure(ctx, commandID, halclient.ErrInvalidCommandResponse); markErr != nil {
			log.Printf("record stop command failure for session close: %v", markErr)
		}
		return errStuckCloseHALNotAnswered
	}
	if err := service.database.WithContext(ctx).Model(&models.HALCommandRecord{}).Where("cms_command_id = ? AND (hal_command_id IS NULL OR hal_command_id = ?)", commandID, uuid.Nil).Updates(map[string]any{"hal_command_id": command.HALCommandID, "state": command.State, "updated_at": service.now()}).Error; err != nil {
		return fmt.Errorf("store HAL stop command identity: %w", err)
	}
	return service.ReconcileStopCommand(ctx, commandID, command)
}

// Late-completion outcomes for a session CMS closed before its charger
// confirmed the end (charging_sessions.late_status, ADR 0018 rule 22).
const (
	lateStatusConfirmedNoExtra       = "CONFIRMED_NO_EXTRA"
	lateStatusBilled                 = "BILLED"
	lateStatusReconciliationRequired = "RECONCILIATION_REQUIRED"
	lateStatusLowerMeter             = "LOWER_METER"
)

// applyLateCompletion handles the charger's completion for a session CMS
// already closed (ADR 0018 rule 22). The closed bill stays as it is. If the
// charger delivered more energy after the close, the difference is debited
// once (its own idempotency key; the wallet may go negative, rule 19). The
// same meter sanity guard as settlement applies above the hold. A lower
// meter is recorded but never refunded. Only the first completion counts.
func (service *Service) applyLateCompletion(tx *gorm.DB, session *models.ChargingSession, ocppTransactionID, meterStop int64, stopped time.Time, stop completionStopMetadata) error {
	metadataUpdates, err := mergeCompletedSessionStopMetadata(session, stop)
	if err != nil {
		return err
	}
	if session.LateStatus != nil {
		if len(metadataUpdates) == 0 {
			return nil
		}
		metadataUpdates["updated_at"] = service.now()
		return tx.Model(session).Updates(metadataUpdates).Error
	}
	if meterStop < session.MeterStartWh || ocppTransactionID != session.TransactionID || stopped.IsZero() || session.MeterStopWh == nil || session.EndTime == nil {
		return invalidFact()
	}
	now := service.now()
	closedMeter := *session.MeterStopWh
	status, extra := lateStatusConfirmedNoExtra, decimal.Zero
	var ledgerID *uuid.UUID
	// Extra energy counts only up to an accepted stop the charger ignored.
	billMeter, billStopped := billableStop(*session, meterStop, stopped)
	switch {
	case meterStop < closedMeter:
		status = lateStatusLowerMeter
	case billMeter > closedMeter:
		meterStop, stopped := billMeter, billStopped
		endedAt := stopped
		if endedAt.Before(session.StartTime) {
			endedAt = session.StartTime
		}
		full, err := chargingAmount(session.TariffSnapshot, session.TaxSnapshot, meterStop-session.MeterStartWh, session.StartTime, endedAt)
		if err != nil {
			return err
		}
		extra = full.Sub(session.TotalAmount)
		if !extra.IsPositive() {
			extra = decimal.Zero
			break
		}
		if session.SettlementStatus != "SETTLED" || session.RoamingBookingID != nil {
			// The closed bill itself still awaits reconciliation, or the charge
			// belongs to a van booking (billed once at the booking close): the
			// extra is recorded and not debited here.
			status = lateStatusReconciliationRequired
			break
		}
		var hold models.WalletHold
		if err := tx.First(&hold, "start_intent_id = ?", session.StartIntentID).Error; err != nil {
			return err
		}
		if full.GreaterThan(hold.Amount) || session.BillLimitedReason != nil {
			// A charger that already sent an impossible reading is always
			// checked.
			plausible, err := readingPlausible(tx, *session, meterStop, endedAt)
			if err != nil {
				return err
			}
			if !plausible {
				status = lateStatusReconciliationRequired
				break
			}
		}
		var wallet models.Wallet
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&wallet, "id = ?", hold.WalletID).Error; err != nil {
			return err
		}
		ledger := models.WalletTransaction{ID: uuid.New(), CPOID: session.CPOID, WalletID: wallet.ID, SessionID: &session.ID, Amount: extra, TransactionType: constants.WalletTransactionTypeDebit, Description: "Late charger reading for a charging session", IdempotencyKey: chargingStringPtr("charging-late-completion-" + session.ID.String()), Status: constants.FinancialStatusCompleted, CreatedAt: now, UpdatedAt: now}
		if err := tx.Create(&ledger).Error; err != nil {
			return err
		}
		before := wallet // the update below also changes wallet
		if err := tx.Model(&wallet).Updates(map[string]any{"balance": before.Balance.Sub(extra), "updated_at": now}).Error; err != nil {
			return err
		}
		status, ledgerID = lateStatusBilled, &ledger.ID
		if err := service.notifier.Publish(tx, notify.Notice{Type: notify.CustomerExtraCharged, CPOID: session.CPOID, CustomerID: &session.CustomerID, ResourceID: session.ID.String(),
			Data: models.JSONB{"session_id": session.ID.String(), "wallet_transaction_id": ledger.ID.String()}}); err != nil {
			return err
		}
		if err := service.notifier.TellLowBalance(tx, before, before.Balance.Sub(extra)); err != nil {
			return err
		}
	}
	updates := map[string]any{"late_meter_stop_wh": meterStop, "late_completed_at": stopped, "late_amount": extra, "late_status": status, "updated_at": now}
	for key, value := range metadataUpdates {
		updates[key] = value
	}
	if err := tx.Model(session).Updates(updates).Error; err != nil {
		return err
	}
	session.LateMeterStopWh, session.LateCompletedAt, session.LateAmount, session.LateStatus = &meterStop, &stopped, &extra, &status
	if session.TraceID != nil {
		summary := map[string]string{
			lateStatusConfirmedNoExtra:       "Charger confirmed the end after a CMS close; no extra energy",
			lateStatusBilled:                 "Extra energy after a CMS close was debited",
			lateStatusReconciliationRequired: "Extra energy after a CMS close needs reconciliation; not debited",
			lateStatusLowerMeter:             "Charger reported less energy than the CMS close; no refund",
		}[status]
		data := models.JSONB{"late_meter_wh": meterStop, "late_amount": extra.String(), "late_status": status, "meter_wh": closedMeter, "amount": session.TotalAmount.String(), "currency": session.Currency}
		if ledgerID != nil {
			data["wallet_transaction_id"] = ledgerID.String()
		}
		_ = service.recordChargingTraceWithRoot(tx, *session.TraceID, session.CPOID, chargingTraceRoot{StartIntentID: session.StartIntentID, SessionID: &session.ID}, "CMS", "CMS", "COMMERCIAL", "POSTGRES", "POST_STOP", summary, "", data)
	}
	return nil
}
