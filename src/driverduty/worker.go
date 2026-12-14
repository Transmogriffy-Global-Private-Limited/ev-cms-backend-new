package driverduty

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// WorkerName is the worker_instances name of the duty-limit worker.
const WorkerName = "cow-duty-limit"

const sweepBatch = 200

type WorkerObserver interface {
	Heartbeat(context.Context, string, string) error
}

// RunDutyLimits ends shifts that must not stay open: past their deadline
// (MAX_DURATION), Driver account no longer ACTIVE (ACCOUNT_INACTIVE), or CPO no
// longer ACTIVE with CoW on (COW_UNAVAILABLE). Reads already hide an expired
// shift; this makes the database say the same thing. After each shift pass
// it sends the shift-end warnings and stale reading reminders
// (SweepNotices); a notice failure never stops the shift pass.
func (service *Service) RunDutyLimits(ctx context.Context, interval time.Duration, observer WorkerObserver, instanceKey string) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if observer != nil {
			_ = observer.Heartbeat(ctx, WorkerName, instanceKey)
		}
		if _, err := service.SweepDuty(ctx); err != nil && ctx.Err() == nil {
			log.Printf("cow duty limit sweep failed: %v", err)
		}
		if _, err := service.SweepNotices(ctx); err != nil && ctx.Err() == nil {
			log.Printf("cow duty notice sweep failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type sweepCandidate struct {
	ID       uuid.UUID `gorm:"column:id"`
	CPOID    uuid.UUID `gorm:"column:cpo_id"`
	DriverID uuid.UUID `gorm:"column:driver_id"`
}

// SweepDuty runs one pass and returns how many shifts it ended.
func (service *Service) SweepDuty(ctx context.Context) (int, error) {
	ctx = requireContext(ctx)
	now := service.now()
	var candidates []sweepCandidate
	err := service.database.WithContext(ctx).Raw(`SELECT d.id, d.cpo_id, d.driver_id
        FROM cow_driver_duty_sessions d
        JOIN cow_driver_accounts a ON a.cpo_id = d.cpo_id AND a.id = d.driver_id
        JOIN cpos c ON c.id = d.cpo_id
        LEFT JOIN cpo_module_entitlements e ON e.cpo_id = d.cpo_id AND e.module_key = 'cow'
        WHERE d.ended_at IS NULL
          AND (d.max_end_at <= ? OR a.status <> ? OR c.status <> ? OR e.enabled IS NOT TRUE)
        ORDER BY d.max_end_at, d.id LIMIT ?`, now, accountActive, string(constants.CPOStatusActive), sweepBatch).Scan(&candidates).Error
	if err != nil {
		return 0, fmt.Errorf("find duty to end: %w", err)
	}
	ended := 0
	for _, candidate := range candidates {
		done, err := service.sweepOne(ctx, candidate)
		if err != nil {
			return ended, err
		}
		if done {
			ended++
		}
	}
	return ended, nil
}

func (service *Service) sweepOne(ctx context.Context, candidate sweepCandidate) (bool, error) {
	done := false
	err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := service.now()
		// Same order as the Driver and staff planes: CPO (SHARE), roster, shift.
		var cpoRows []struct {
			Status  string `gorm:"column:status"`
			Enabled *bool  `gorm:"column:enabled"`
		}
		if err := tx.Raw(`SELECT c.status, e.enabled FROM cpos c
            LEFT JOIN cpo_module_entitlements e ON e.cpo_id = c.id AND e.module_key = 'cow'
            WHERE c.id = ? FOR SHARE OF c`, candidate.CPOID).Scan(&cpoRows).Error; err != nil {
			return fmt.Errorf("lock CPO: %w", err)
		}
		cowOK := len(cpoRows) == 1 && cpoRows[0].Status == string(constants.CPOStatusActive) && cpoRows[0].Enabled != nil && *cpoRows[0].Enabled
		var statuses []string
		if err := tx.Raw(`SELECT status FROM cow_driver_accounts WHERE cpo_id = ? AND id = ? FOR SHARE`,
			candidate.CPOID, candidate.DriverID).Scan(&statuses).Error; err != nil {
			return fmt.Errorf("lock driver account: %w", err)
		}
		accountOK := len(statuses) == 1 && statuses[0] == accountActive
		roster, found, err := lockRoster(tx, candidate.CPOID, candidate.DriverID)
		if err != nil || !found {
			return err
		}
		session, open, err := openSession(tx, candidate.CPOID, candidate.DriverID)
		if err != nil || !open || session.ID != candidate.ID {
			return err
		}
		reason := ""
		switch {
		case !now.Before(session.MaxEndAt):
			reason = EndMaxDuration
		case !cowOK:
			reason = EndCowUnavailable
		case !accountOK:
			reason = EndAccountInactive
		default:
			return nil
		}
		if err := endSession(tx, &session, reason, nil, nil, now); err != nil {
			return err
		}
		if err := bumpRoster(tx, &roster, now); err != nil {
			return err
		}
		if err := service.publish(tx, notify.DriverDutyEnded, candidate.CPOID, candidate.DriverID, session.ID.String(),
			models.JSONB{"session_id": session.ID.String(), "end_reason": *session.EndReason}); err != nil {
			return err
		}
		done = true
		return writeAudit(tx, roster, "COW_DRIVER_DUTY_ENDED", nil, models.JSONB{
			"session_id": session.ID.String(), "end_reason": *session.EndReason, "actor": "SYSTEM",
		}, now)
	})
	return done, err
}
