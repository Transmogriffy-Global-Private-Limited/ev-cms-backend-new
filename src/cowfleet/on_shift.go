package cowfleet

import (
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// The one definition of a Driver "on shift" used by the FIXED start gate,
// Driver readings, mode switch and FIXED spot, the FIXED duty view and
// ROAMING eligibility (ADR 0018 rule 6):
//
//   - the Driver account is ACTIVE,
//   - the Driver is ACTIVE on the CPO roster, and
//   - the Driver has one open duty shift (ended_at NULL) whose latest end
//     (max_end_at) is still ahead.
//
// Some callers check only part of it, as they always have (the mode-switch
// hint checks roster and shift; FIXED spots check the shift): they use the
// parts below, so every caller keeps its exact answer.

// openShiftSQL is the open-shift condition on cow_driver_duty_sessions,
// with alias "" or a table alias plus dot ("s."). It takes one argument: now.
func openShiftSQL(alias string) string {
	return alias + "ended_at IS NULL AND " + alias + "max_end_at > ?"
}

// driverDuty is what the on-shift rule found for one Driver. Parts after the
// first failing one are false and were not read (see loadDriverDuty).
type driverDuty struct {
	accountActive bool
	rosterActive  bool
	shiftOpen     bool
	shiftID       uuid.UUID
}

// onShift is the full rule.
func (duty driverDuty) onShift() bool {
	return duty.accountActive && duty.rosterActive && duty.shiftOpen
}

// loadDriverDuty reads account, roster and open shift in that order and
// stops at the first part that fails, so a caller sees the same reason and
// takes the same locks as before. lock adds FOR SHARE to each read.
func loadDriverDuty(tx *gorm.DB, cpoID, driverID uuid.UUID, now time.Time, lock bool) (driverDuty, error) {
	share := ""
	if lock {
		share = " FOR SHARE"
	}
	var duty driverDuty
	var accounts []string
	if err := tx.Raw(`SELECT status FROM cow_driver_accounts WHERE cpo_id = ? AND id = ?`+share, cpoID, driverID).Scan(&accounts).Error; err != nil {
		return driverDuty{}, fmt.Errorf("load driver account: %w", err)
	}
	if duty.accountActive = len(accounts) == 1 && accounts[0] == StatusActive; !duty.accountActive {
		return duty, nil
	}
	var roster []string
	if err := tx.Raw(`SELECT status FROM cow_driver_workforce WHERE cpo_id = ? AND driver_id = ?`+share, cpoID, driverID).Scan(&roster).Error; err != nil {
		return driverDuty{}, fmt.Errorf("load driver roster: %w", err)
	}
	if duty.rosterActive = len(roster) == 1 && roster[0] == StatusActive; !duty.rosterActive {
		return duty, nil
	}
	id, open, err := loadOpenShift(tx, cpoID, driverID, now, lock)
	if err != nil {
		return driverDuty{}, err
	}
	duty.shiftID, duty.shiftOpen = id, open
	return duty, nil
}

// loadOpenShift returns the Driver's open, unexpired duty shift.
func loadOpenShift(tx *gorm.DB, cpoID, driverID uuid.UUID, now time.Time, lock bool) (uuid.UUID, bool, error) {
	share := ""
	if lock {
		share = " FOR SHARE"
	}
	var ids []uuid.UUID
	if err := tx.Raw(`SELECT id FROM cow_driver_duty_sessions WHERE cpo_id = ? AND driver_id = ? AND `+openShiftSQL("")+share,
		cpoID, driverID, now).Scan(&ids).Error; err != nil {
		return uuid.Nil, false, fmt.Errorf("load duty session: %w", err)
	}
	if len(ids) != 1 {
		return uuid.Nil, false, nil
	}
	return ids[0], true, nil
}

// onShiftByDriver applies the full rule to many Drivers of one CPO in one
// query (ROAMING eligibility). The partial unique index uq_cow_driver_duty_open
// allows at most one open shift per Driver, so the join yields one row per
// Driver. It takes no locks.
func onShiftByDriver(database *gorm.DB, cpoID uuid.UUID, driverIDs []uuid.UUID, now time.Time) (map[uuid.UUID]bool, error) {
	result := map[uuid.UUID]bool{}
	if len(driverIDs) == 0 {
		return result, nil
	}
	var rows []struct {
		DriverID uuid.UUID `gorm:"column:driver_id"`
		OnShift  bool      `gorm:"column:on_shift"`
	}
	if err := database.Raw(`SELECT d.id AS driver_id,
            (d.status = ? AND w.status IS NOT DISTINCT FROM ? AND s.id IS NOT NULL) AS on_shift
        FROM cow_driver_accounts d
        LEFT JOIN cow_driver_workforce w ON w.cpo_id = d.cpo_id AND w.driver_id = d.id
        LEFT JOIN cow_driver_duty_sessions s ON s.cpo_id = d.cpo_id AND s.driver_id = d.id AND `+openShiftSQL("s.")+`
        WHERE d.cpo_id = ? AND d.id IN ?`, StatusActive, StatusActive, now, cpoID, driverIDs).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load drivers on shift: %w", err)
	}
	for _, row := range rows {
		result[row.DriverID] = row.OnShift
	}
	return result, nil
}

// DriverOnShift applies the full on-shift rule to one Driver (ROAMING
// accept). lock adds FOR SHARE to each read.
func DriverOnShift(tx *gorm.DB, cpoID, driverID uuid.UUID, now time.Time, lock bool) (bool, error) {
	duty, err := loadDriverDuty(tx, cpoID, driverID, now, lock)
	if err != nil {
		return false, err
	}
	return duty.onShift(), nil
}

// DriversOnShift applies the full rule to many Drivers of one CPO in one
// query, without locks (the ROAMING booking worker).
func DriversOnShift(database *gorm.DB, cpoID uuid.UUID, driverIDs []uuid.UUID, now time.Time) (map[uuid.UUID]bool, error) {
	return onShiftByDriver(database, cpoID, driverIDs, now)
}
