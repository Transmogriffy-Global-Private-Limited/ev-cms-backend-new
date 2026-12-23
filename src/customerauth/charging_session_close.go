package customerauth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	customerCloseMinimumSilence = 10 * time.Minute
	customerCloseReason         = "customer_close"
	cpoStaffCloseHALReason      = "cpo_staff_close"
	cpoStaffCloseMaxReasonRunes = 200
)

// CloseChargingSession is the customer's manual close (ADR 0018 rule 21). It
// is allowed after the charger has sent nothing for the session for 10
// minutes, or 10 minutes after the charger accepted the stop when its meter
// stopped rising and its connector no longer shows a charge (ADR 0018 rule
// 23); before that the customer uses Stop. The close is billed like the
// automatic one. A session that already ended is returned as it is.
func (service *Service) CloseChargingSession(ctx context.Context, principal Principal, sessionID uuid.UUID) (ChargingSessionView, error) {
	var session models.ChargingSession
	if err := service.database.WithContext(ctx).First(&session, "id = ? AND cpo_id = ? AND customer_id = ?", sessionID, principal.CPOID, principal.CustomerID).Error; err != nil {
		return ChargingSessionView{}, customerNetworkNotFound(err, "charging session")
	}
	if session.EndTime == nil {
		if !sessionOpenForClose(session) {
			return ChargingSessionView{}, sessionNotClosable("The charging session cannot be closed.")
		}
		if service.hal == nil || !service.hal.Available() {
			return ChargingSessionView{}, &APIError{http.StatusServiceUnavailable, "hal_unavailable", "Charging is temporarily unavailable."}
		}
		finished, err := stopAcceptedChargerFinished(service.database.WithContext(ctx), session, service.now(), customerCloseMinimumSilence)
		if err != nil {
			return ChargingSessionView{}, err
		}
		if !finished && service.now().Sub(sessionSilenceStart(session)) < customerCloseMinimumSilence {
			return ChargingSessionView{}, sessionNotClosable("The charger is still reporting this session. Use Stop instead.")
		}
		customerID := principal.CustomerID
		err = service.closeChargingSession(ctx, sessionID, sessionCloseRequest{
			closedBy:      SessionClosedByCustomer,
			actorID:       &customerID,
			reason:        customerCloseReason,
			stopInitiator: "CUSTOMER",
			eligible: func(tx *gorm.DB, current models.ChargingSession, now time.Time) (bool, error) {
				if current.CustomerID != customerID {
					return false, nil
				}
				if now.Sub(sessionSilenceStart(current)) >= customerCloseMinimumSilence {
					return true, nil
				}
				// The charger accepted the stop and finished but never sent
				// the end message (rule 23).
				return stopAcceptedChargerFinished(tx, current, now, customerCloseMinimumSilence)
			},
		})
		switch {
		case errors.Is(err, errStuckCloseHALNotAnswered):
			return ChargingSessionView{}, &APIError{http.StatusServiceUnavailable, "hal_unavailable", "Charging is temporarily unavailable."}
		case errors.Is(err, errSessionCloseNotEligible):
			// A fact or a completion won the race; the current state is returned
			// unless the session is still open and now fresh.
			var current models.ChargingSession
			if loadErr := service.database.WithContext(ctx).First(&current, "id = ?", sessionID).Error; loadErr != nil {
				return ChargingSessionView{}, loadErr
			}
			if current.EndTime == nil {
				return ChargingSessionView{}, sessionNotClosable("The charger is still reporting this session. Use Stop instead.")
			}
		case err != nil:
			return ChargingSessionView{}, err
		}
	}
	return service.GetChargingSession(ctx, principal, sessionID)
}

func sessionNotClosable(message string) *APIError {
	return &APIError{http.StatusConflict, "session_not_closable", message}
}

// CPOSessionCloseResult is what a CPO staff close returns to the CPO route.
type CPOSessionCloseResult struct {
	SessionID        uuid.UUID               `json:"session_id"`
	Status           constants.SessionStatus `json:"status"`
	SettlementStatus string                  `json:"settlement_status"`
	ClosedBy         string                  `json:"closed_by"`
	ClosedAt         time.Time               `json:"closed_at"`
	CloseReason      string                  `json:"close_reason"`
	MeterStopWh      int64                   `json:"meter_stop_wh"`
	TotalKWh         string                  `json:"total_kwh"`
	TotalAmount      string                  `json:"total_amount"`
	Currency         string                  `json:"currency"`
}

// ErrCPOSessionCloseNotFound, ErrCPOSessionCloseNotAllowed and
// ErrCPOSessionCloseHALUnavailable are the typed outcomes the CPO route maps
// to 404, 409 and 503. A reason error is a *CPOSessionCloseReasonError (400).
var (
	ErrCPOSessionCloseNotFound       = errors.New("charging session not found for this CPO")
	ErrCPOSessionCloseNotAllowed     = errors.New("charging session cannot be closed")
	ErrCPOSessionCloseHALUnavailable = errors.New("HAL did not answer; the close is remembered and finishes once it does")
)

type CPOSessionCloseReasonError struct{ Message string }

func (err *CPOSessionCloseReasonError) Error() string { return err.Message }

// CloseChargingSessionByCPO is the CPO staff close (ADR 0018 rule 21). The
// CPO route checks permission charging_sessions.close and passes the trusted
// CPO and staff user IDs. Staff may close any open session (no silence
// minimum) with a reason. A session that ended but could not be billed yet is
// billed now, by the same rules as the automatic bill. A settled session is
// returned as it is.
func (service *Service) CloseChargingSessionByCPO(ctx context.Context, cpoID, staffUserID, sessionID uuid.UUID, reason string) (CPOSessionCloseResult, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" || utf8.RuneCountInString(reason) > cpoStaffCloseMaxReasonRunes {
		return CPOSessionCloseResult{}, &CPOSessionCloseReasonError{Message: "A close reason of 1 to 200 characters is required."}
	}
	var session models.ChargingSession
	if err := service.database.WithContext(ctx).First(&session, "id = ? AND cpo_id = ?", sessionID, cpoID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return CPOSessionCloseResult{}, ErrCPOSessionCloseNotFound
		}
		return CPOSessionCloseResult{}, err
	}
	switch {
	case session.EndTime == nil:
		if !sessionOpenForClose(session) {
			return CPOSessionCloseResult{}, ErrCPOSessionCloseNotAllowed
		}
		staff := staffUserID
		err := service.closeChargingSession(ctx, sessionID, sessionCloseRequest{
			closedBy:      SessionClosedByCPOStaff,
			actorID:       &staff,
			reason:        reason,
			stopInitiator: "CPO",
			halReason:     cpoStaffCloseHALReason,
			eligible:      func(*gorm.DB, models.ChargingSession, time.Time) (bool, error) { return true, nil },
		})
		switch {
		case errors.Is(err, errStuckCloseHALNotAnswered):
			// The close is remembered and finished by the recovery pass once
			// HAL answers, so nobody has to come back to it.
			if err := service.rememberCloseRequest(ctx, sessionID, staffUserID, reason); err == nil {
				return CPOSessionCloseResult{}, ErrCPOSessionCloseHALUnavailable
			} else if !errors.Is(err, errSessionCloseNotEligible) {
				return CPOSessionCloseResult{}, err
			}
			// It ended meanwhile; report the current state.
		case errors.Is(err, errSessionCloseNotEligible):
			// Another close or the completion won; report the current state.
		case err != nil:
			return CPOSessionCloseResult{}, err
		}
	case session.Status == constants.SessionStatusReconciliationRequired && session.SettlementStatus == "RECONCILIATION_REQUIRED":
		if err := service.resolveEndedReconciliationByCPO(ctx, sessionID, staffUserID, reason); err != nil {
			return CPOSessionCloseResult{}, err
		}
	}
	if err := service.database.WithContext(ctx).First(&session, "id = ?", sessionID).Error; err != nil {
		return CPOSessionCloseResult{}, err
	}
	if session.EndTime == nil {
		return CPOSessionCloseResult{}, ErrCPOSessionCloseNotAllowed
	}
	return cpoSessionCloseResult(session), nil
}

func cpoSessionCloseResult(session models.ChargingSession) CPOSessionCloseResult {
	result := CPOSessionCloseResult{SessionID: session.ID, Status: session.Status, SettlementStatus: session.SettlementStatus, TotalKWh: session.TotalKWh.StringFixed(3), TotalAmount: session.TotalAmount.StringFixed(2), Currency: session.Currency}
	if session.ClosedBy != nil {
		result.ClosedBy = *session.ClosedBy
	}
	if session.ClosedAt != nil {
		result.ClosedAt = *session.ClosedAt
	}
	if session.CloseReason != nil {
		result.CloseReason = *session.CloseReason
	}
	if session.MeterStopWh != nil {
		result.MeterStopWh = *session.MeterStopWh
	}
	return result
}

// resolveEndedReconciliationByCPO bills an ended session whose bill could not
// be made yet, with the normal settlement: an impossible reading is billed on
// a safe reading (rule 19). Staff, time and reason are recorded.
func (service *Service) resolveEndedReconciliationByCPO(ctx context.Context, sessionID, staffUserID uuid.UUID, reason string) error {
	return service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var session models.ChargingSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&session, "id = ?", sessionID).Error; err != nil {
			return err
		}
		if session.EndTime == nil || session.Status != constants.SessionStatusReconciliationRequired || session.SettlementStatus != "RECONCILIATION_REQUIRED" {
			return nil
		}
		if session.RoamingBookingID != nil {
			// A van booking charge is billed with its booking, never capped at
			// its own (zero) charge hold.
			return nil
		}
		// Bill first: the close record below then carries what was billed.
		if err := service.settleCompletedSession(tx, &session); err != nil {
			return err
		}
		now := service.now()
		updates := map[string]any{"updated_at": now}
		if session.ClosedBy == nil {
			// The charger itself ended this session, so its end is already in
			// hand: record the staff close and mark the end confirmed, which
			// keeps the 7-day completion poll away from it.
			closedBy, confirmed, zero := SessionClosedByCPOStaff, lateStatusConfirmedNoExtra, decimal.Zero
			updates["closed_by"], updates["closed_at"], updates["close_reason"], updates["closed_by_actor_id"] = closedBy, now, reason, staffUserID
			updates["late_status"], updates["late_meter_stop_wh"], updates["late_completed_at"], updates["late_amount"] = confirmed, session.MeterStopWh, session.EndTime, zero
			session.ClosedBy, session.ClosedAt, session.CloseReason, session.ClosedByActorID = &closedBy, &now, &reason, &staffUserID
			session.LateStatus, session.LateMeterStopWh, session.LateCompletedAt, session.LateAmount = &confirmed, session.MeterStopWh, session.EndTime, &zero
		}
		// A session CMS closed earlier keeps its close record and its pending
		// late completion; the staff decision is in the trace.
		if err := tx.Model(&session).Updates(updates).Error; err != nil {
			return err
		}
		if session.TraceID != nil {
			_ = service.recordChargingTraceWithRoot(tx, *session.TraceID, session.CPOID, chargingTraceRoot{StartIntentID: session.StartIntentID, SessionID: &session.ID}, "CMS", "CMS", "COMMERCIAL", "POSTGRES", "POST_STOP", "CPO staff billed a session that was waiting for its bill", "", models.JSONB{"closed_by": SessionClosedByCPOStaff, "reason": reason, "amount": session.TotalAmount.String(), "currency": session.Currency})
		}
		if err := auditStaffClose(tx, session, staffUserID, AuditSessionBilledByStaff,
			models.JSONB{"reason": reason, "amount": session.TotalAmount.StringFixed(2), "currency": session.Currency}, now); err != nil {
			return err
		}
		return service.emitChargingSessionChanged(tx, session)
	})
}

// Audit actions of a staff close: closed now, remembered until the charger
// link answers, and an ended charge billed by hand.
const (
	AuditSessionClosedByStaff  = "CHARGING_SESSION_CLOSED_BY_STAFF"
	AuditSessionCloseRequested = "CHARGING_SESSION_CLOSE_REQUESTED"
	AuditSessionBilledByStaff  = "CHARGING_SESSION_BILLED_BY_STAFF"
)

func auditStaffClose(tx *gorm.DB, session models.ChargingSession, staffUserID uuid.UUID, action string, details models.JSONB, now time.Time) error {
	details["charger_id"], details["customer_id"] = session.ChargerID, session.CustomerID
	if err := tx.Create(&models.AuditLog{ID: uuid.New(), CPOID: &session.CPOID, UserID: &staffUserID, Action: action,
		Entity: "CHARGING_SESSION", EntityID: &session.ID, Details: details, CreatedAt: now}).Error; err != nil {
		return fmt.Errorf("audit staff close: %w", err)
	}
	return nil
}
