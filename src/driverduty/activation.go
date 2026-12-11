package driverduty

import (
	"fmt"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ActivateTx puts an approved Driver on the CPO's roster as ACTIVE. It runs
// inside the approval transaction (driverapplication), after the application
// row was locked and moved to APPROVED. A Driver already on the roster keeps
// their row as it is (a Driver is approved at most once per CPO).
func ActivateTx(tx *gorm.DB, cpoID, driverID, applicationID, approverUserID uuid.UUID, now time.Time) error {
	created := tx.Exec(`INSERT INTO cow_driver_workforce (cpo_id, driver_id, application_id, status, version,
            activated_at, activated_by_user_id, created_at, updated_at)
        VALUES (?, ?, ?, 'ACTIVE', 1, ?, ?, ?, ?) ON CONFLICT (cpo_id, driver_id) DO NOTHING`,
		cpoID, driverID, applicationID, now, approverUserID, now, now)
	if created.Error != nil {
		return fmt.Errorf("activate driver: %w", created.Error)
	}
	if created.RowsAffected != 1 {
		return nil
	}
	roster := rosterRow{CPOID: cpoID, DriverID: driverID, ApplicationID: &applicationID, Status: StatusActive, Version: 1}
	return writeAudit(tx, roster, "COW_DRIVER_ACTIVATED", &approverUserID, models.JSONB{"application_id": applicationID.String()}, now)
}
