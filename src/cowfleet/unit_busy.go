package cowfleet

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ErrCodeUnitBusy (409) refuses a Unit change while the Unit is busy (ADR
// 0018 rule 2): any Unit edit (code, van, battery, charger), Zone or mode
// change, Zone unassignment, the move into MAINTENANCE and retire.
const ErrCodeUnitBusy = "unit_busy"

var errUnitBusy = apiError(http.StatusConflict, ErrCodeUnitBusy,
	"The unit's charger has an unfinished charging session; wait until it has finished, then retry.")

// BusyStartIntentStatuses and BusySessionStatuses mirror the connector
// occupancy rule of the customer charging start (customerauth
// chargingStartActiveStatuses and chargingSessionOccupancyStatuses), plus the
// legacy START_PENDING session status (no code writes it today; it is
// unfinished by definition). A test in customerauth fails if the lists drift
// apart. cowfleet cannot import customerauth (customerauth imports cowfleet).
var (
	BusyStartIntentStatuses = []string{
		string(constants.StartIntentStatusRequested),
		string(constants.StartIntentStatusAcceptedForDelivery),
		string(constants.StartIntentStatusProtocolAcknowledged),
		string(constants.StartIntentStatusReconciliation),
	}
	BusySessionStatuses = []string{
		string(constants.SessionStatusStartPending),
		string(constants.SessionStatusActive),
		string(constants.SessionStatusStopPending),
		string(constants.SessionStatusReconciliationRequired),
	}
)

// chargerBusySQL spells the status lists as literals (they are constants, not
// input) so PostgreSQL can match the partial open-intent index
// uq_charging_start_intents_open_connector (on connector_id, hence the
// connectors subquery); sessions use ix_charging_sessions_cpo_charger_status.
var chargerBusySQL = `SELECT EXISTS (
        SELECT 1 FROM charging_start_intents
        WHERE cpo_id = ? AND connector_id IN (SELECT id FROM connectors WHERE charger_id = ?)
          AND materialized_session_id IS NULL AND status IN (` + sqlList(BusyStartIntentStatuses) + `)
    ) OR EXISTS (
        SELECT 1 FROM charging_sessions
        WHERE cpo_id = ? AND charger_id = ? AND status IN (` + sqlList(BusySessionStatuses) + `)
    )`

// sqlList quotes constant status values for an IN list.
func sqlList(values []string) string {
	quoted := make([]string, len(values))
	for i, value := range values {
		quoted[i] = "'" + strings.ReplaceAll(value, "'", "''") + "'"
	}
	return strings.Join(quoted, ", ")
}

// requireChargerIdle refuses with 409 unit_busy while the charger has an
// unfinished charging session: a start intent that has not yet become a
// session, or a session that is ACTIVE, STOP_PENDING or
// RECONCILIATION_REQUIRED.
//
// No row lock is needed: every CoW Unit writer holds the CPO row FOR SHARE
// and a charging start holds it FOR UPDATE, so a start cannot commit between
// this read and the Unit change.
func requireChargerIdle(tx *gorm.DB, cpoID, chargerID uuid.UUID) error {
	var busy bool
	err := tx.Raw(chargerBusySQL, cpoID, chargerID, cpoID, chargerID).Scan(&busy).Error
	if err != nil {
		return fmt.Errorf("check charger sessions: %w", err)
	}
	if busy {
		return errUnitBusy
	}
	return nil
}

// requireUnitIdle is the ADR 0018 rule 2 check for one Unit. It checks the
// Unit's charger; an idle on-duty Driver never makes a Unit busy.
//
// Seam: when ROAMING bookings exist, an open booking on the Unit must also
// return errUnitBusy here.
func requireUnitIdle(tx *gorm.DB, row unitRow) error {
	return requireChargerIdle(tx, row.CPOID, row.ChargerID)
}
