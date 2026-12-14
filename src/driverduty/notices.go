package driverduty

import (
	"context"
	"fmt"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	// EndWarningBefore is how long before auto_end_at the Driver is warned.
	EndWarningBefore = 15 * time.Minute
	// ReadingStaleAfter matches the fixed 30-minute stale rule of the Unit
	// readings (cowfleet.StaleAfter); reminders repeat at the same rhythm.
	ReadingStaleAfter = 30 * time.Minute
)

// NoticeCounts says what one notice pass sent.
type NoticeCounts struct {
	EndWarnings, ChargeReminders, LocationReminders int
}

// SweepNotices sends the duty-limit worker's messages once: the shift-end
// warning and the stale van charge and location reminders. It writes
// nothing when no notifier is set. Each message is its own transaction, so
// one failure never holds back another or the shift-ending pass.
func (service *Service) SweepNotices(ctx context.Context) (NoticeCounts, error) {
	var counts NoticeCounts
	if service.notifier == nil {
		return counts, nil
	}
	ctx = requireContext(ctx)
	if err := service.sweepEndWarnings(ctx, &counts); err != nil {
		return counts, err
	}
	err := service.sweepStaleReadings(ctx, &counts)
	return counts, err
}

type warningCandidate struct {
	ID       uuid.UUID `gorm:"column:id"`
	CPOID    uuid.UUID `gorm:"column:cpo_id"`
	DriverID uuid.UUID `gorm:"column:driver_id"`
	MaxEndAt time.Time `gorm:"column:max_end_at"`
}

func (service *Service) sweepEndWarnings(ctx context.Context, counts *NoticeCounts) error {
	now := service.now()
	var candidates []warningCandidate
	if err := service.database.WithContext(ctx).Raw(`SELECT id, cpo_id, driver_id, max_end_at FROM cow_driver_duty_sessions
        WHERE ended_at IS NULL AND end_warning_sent_at IS NULL AND max_end_at > ? AND max_end_at <= ?
        ORDER BY max_end_at, id LIMIT ?`, now, now.Add(EndWarningBefore), sweepBatch).Scan(&candidates).Error; err != nil {
		return fmt.Errorf("find shifts to warn: %w", err)
	}
	for _, candidate := range candidates {
		sent := false
		err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			result := tx.Exec(`UPDATE cow_driver_duty_sessions SET end_warning_sent_at = ?
                WHERE id = ? AND ended_at IS NULL AND end_warning_sent_at IS NULL AND max_end_at > ?`, now, candidate.ID, now)
			if result.Error != nil {
				return fmt.Errorf("mark shift warning: %w", result.Error)
			}
			if result.RowsAffected != 1 {
				return nil
			}
			sent = true
			return service.publish(tx, notify.DriverDutyEndingSoon, candidate.CPOID, candidate.DriverID, candidate.ID.String(),
				models.JSONB{"session_id": candidate.ID.String(), "max_end_at": candidate.MaxEndAt.UTC().Format(time.RFC3339)})
		})
		if err != nil {
			return err
		}
		if sent {
			counts.EndWarnings++
		}
	}
	return nil
}

type staleCandidate struct {
	SessionID    uuid.UUID  `gorm:"column:session_id"`
	CPOID        uuid.UUID  `gorm:"column:cpo_id"`
	DriverID     uuid.UUID  `gorm:"column:driver_id"`
	UnitID       uuid.UUID  `gorm:"column:unit_id"`
	UnitCode     string     `gorm:"column:unit_code"`
	LastBattery  *time.Time `gorm:"column:last_battery"`
	LastPosition *time.Time `gorm:"column:last_position"`
	ChargeDue    bool       `gorm:"column:charge_due"`
	LocationDue  bool       `gorm:"column:location_due"`
}

// sweepStaleReadings finds open shifts whose Driver has an ACTIVE Unit with
// no battery (or position) reading from any source for 30 minutes, counted
// from the later of that reading, the shift start and the assignment, and
// not reminded in the last 30 minutes.
func (service *Service) sweepStaleReadings(ctx context.Context, counts *NoticeCounts) error {
	now := service.now()
	cutoff := now.Add(-ReadingStaleAfter)
	var candidates []staleCandidate
	if err := service.database.WithContext(ctx).Raw(`SELECT * FROM (
            SELECT d.id AS session_id, d.cpo_id, d.driver_id, u.id AS unit_id, u.code AS unit_code,
                b.observed_at AS last_battery, p.observed_at AS last_position,
                GREATEST(COALESCE(b.observed_at, d.started_at), d.started_at, a.assigned_at) <= ?
                    AND (d.charge_reminded_at IS NULL OR d.charge_reminded_at <= ?) AS charge_due,
                GREATEST(COALESCE(p.observed_at, d.started_at), d.started_at, a.assigned_at) <= ?
                    AND (d.location_reminded_at IS NULL OR d.location_reminded_at <= ?) AS location_due
            FROM cow_driver_duty_sessions d
            JOIN cow_unit_driver_assignments a ON a.cpo_id = d.cpo_id AND a.driver_id = d.driver_id AND a.ended_at IS NULL
            JOIN cow_units u ON u.cpo_id = a.cpo_id AND u.id = a.unit_id AND u.status = 'ACTIVE'
            LEFT JOIN LATERAL (SELECT observed_at FROM cow_unit_telemetry t
                WHERE t.cpo_id = u.cpo_id AND t.unit_id = u.id AND t.battery_percent IS NOT NULL
                ORDER BY observed_at DESC, id DESC LIMIT 1) b ON true
            LEFT JOIN LATERAL (SELECT observed_at FROM cow_unit_telemetry t
                WHERE t.cpo_id = u.cpo_id AND t.unit_id = u.id AND t.latitude IS NOT NULL
                ORDER BY observed_at DESC, id DESC LIMIT 1) p ON true
            WHERE d.ended_at IS NULL AND d.max_end_at > ?
        ) due WHERE charge_due OR location_due
        ORDER BY session_id LIMIT ?`, cutoff, cutoff, cutoff, cutoff, now, sweepBatch).Scan(&candidates).Error; err != nil {
		return fmt.Errorf("find stale readings: %w", err)
	}
	for _, candidate := range candidates {
		if candidate.ChargeDue {
			sent, err := service.remind(ctx, candidate, "charge_reminded_at", "BATTERY", notify.DriverChargeReminder, candidate.LastBattery, cutoff, now)
			if err != nil {
				return err
			}
			if sent {
				counts.ChargeReminders++
			}
		}
		if candidate.LocationDue {
			sent, err := service.remind(ctx, candidate, "location_reminded_at", "POSITION", notify.DriverLocationReminder, candidate.LastPosition, cutoff, now)
			if err != nil {
				return err
			}
			if sent {
				counts.LocationReminders++
			}
		}
	}
	return nil
}

// remind marks the shift and publishes the Driver reminder and its office
// copy in one transaction. The mark is conditional, so two workers never
// send the same reminder twice.
func (service *Service) remind(ctx context.Context, candidate staleCandidate, column, reading, eventType string, last *time.Time, cutoff, now time.Time) (bool, error) {
	sent := false
	err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Exec(`UPDATE cow_driver_duty_sessions SET `+column+` = ?
            WHERE id = ? AND ended_at IS NULL AND max_end_at > ? AND (`+column+` IS NULL OR `+column+` <= ?)`,
			now, candidate.SessionID, now, cutoff)
		if result.Error != nil {
			return fmt.Errorf("mark reminder: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return nil
		}
		var observed any
		if last != nil {
			observed = last.UTC().Format(time.RFC3339)
		}
		data := models.JSONB{"unit_id": candidate.UnitID.String(), "unit_code": candidate.UnitCode, "session_id": candidate.SessionID.String(), "last_observed_at": observed}
		if err := service.publish(tx, eventType, candidate.CPOID, candidate.DriverID, candidate.UnitID.String(), data); err != nil {
			return err
		}
		office := models.JSONB{"unit_id": candidate.UnitID.String(), "unit_code": candidate.UnitCode, "reading": reading, "last_observed_at": observed}
		if err := service.publish(tx, notify.OfficeUnitReadingStale, candidate.CPOID, candidate.DriverID, candidate.UnitID.String(), office); err != nil {
			return err
		}
		sent = true
		return nil
	})
	return sent, err
}
