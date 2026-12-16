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

var (
	errUnitBusy = apiError(http.StatusConflict, ErrCodeUnitBusy,
		"The unit's charger has an unfinished charging session; wait until it has finished, then retry.")
	// errUnitBooked is the same refusal when the Unit is in an open ROAMING
	// booking (its charger idle). Only its message differs.
	errUnitBooked = apiError(http.StatusConflict, ErrCodeUnitBusy,
		"The unit is in an open ROAMING booking; wait until the booking has ended, then retry.")
)

// LiveBookingVanStates are the cow_roaming_booking_vans states that hold a
// van for a booking: offered to its Driver, or accepted until the booking
// ends. A Unit is "in an open booking" (rule 2 here, rule 6 eligibility)
// exactly while it has a row in one of these states; the partial unique
// index uq_cow_roaming_booking_vans_live_unit uses the same list. Every
// writer of van rows must hold the CPO row FOR UPDATE, like a charging start,
// so a Unit change cannot pass this check while a pick commits.
var LiveBookingVanStates = []string{"OFFERED", "ACCEPTED"}

var (
	unitBookedSQL = `SELECT EXISTS (
        SELECT 1 FROM cow_roaming_booking_vans
        WHERE cpo_id = ? AND unit_id = ? AND state IN (` + sqlList(LiveBookingVanStates) + `)
    )`
	unitsBookedSQL = `SELECT DISTINCT unit_id FROM cow_roaming_booking_vans
        WHERE cpo_id = ? AND unit_id IN ? AND state IN (` + sqlList(LiveBookingVanStates) + `)`
)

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

// chargersBusySQL is chargerBusySQL for many chargers at once (the Unit list
// and views): it returns the ids of the given chargers that are busy. Same
// status lists and filters; a test fails if the two ever disagree.
var chargersBusySQL = `SELECT DISTINCT c.charger_id FROM charging_start_intents i
        JOIN connectors c ON c.id = i.connector_id
        WHERE i.cpo_id = ? AND c.charger_id IN ? AND i.materialized_session_id IS NULL
          AND i.status IN (` + sqlList(BusyStartIntentStatuses) + `)
    UNION
    SELECT charger_id FROM charging_sessions
        WHERE cpo_id = ? AND charger_id IN ? AND status IN (` + sqlList(BusySessionStatuses) + `)`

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

// busyChargerIDs returns which of the CPO's chargers are busy by the same
// rule as requireChargerIdle, in one query. It only feeds the Unit view
// (busy, allowed_actions): it is a snapshot, and every Unit write still runs
// requireUnitIdle under the CPO lock.
func busyChargerIDs(database *gorm.DB, cpoID uuid.UUID, chargerIDs []uuid.UUID) (map[uuid.UUID]bool, error) {
	busy := map[uuid.UUID]bool{}
	if len(chargerIDs) == 0 {
		return busy, nil
	}
	var ids []uuid.UUID
	if err := database.Raw(chargersBusySQL, cpoID, chargerIDs, cpoID, chargerIDs).Scan(&ids).Error; err != nil {
		return nil, fmt.Errorf("check unit chargers busy: %w", err)
	}
	for _, id := range ids {
		busy[id] = true
	}
	return busy, nil
}

// requireUnitIdle is the ADR 0018 rule 2 check for one Unit: its charger
// has no unfinished session (checked first, so that message wins) and the
// Unit is in no open ROAMING booking. An idle on-duty Driver never makes a
// Unit busy.
func requireUnitIdle(tx *gorm.DB, row unitRow) error {
	if err := requireChargerIdle(tx, row.CPOID, row.ChargerID); err != nil {
		return err
	}
	var booked bool
	if err := tx.Raw(unitBookedSQL, row.CPOID, row.ID).Scan(&booked).Error; err != nil {
		return fmt.Errorf("check unit bookings: %w", err)
	}
	if booked {
		return errUnitBooked
	}
	return nil
}

// busyUnitIDs is requireUnitIdle for many Units of one CPO in two queries,
// for the Unit views (busy, allowed_actions, the mode-switch hint). It is a
// snapshot; every Unit write still runs requireUnitIdle under the CPO lock.
func busyUnitIDs(database *gorm.DB, cpoID uuid.UUID, units []unitRow) (map[uuid.UUID]bool, error) {
	busy := map[uuid.UUID]bool{}
	if len(units) == 0 {
		return busy, nil
	}
	chargerIDs := make([]uuid.UUID, 0, len(units))
	unitIDs := make([]uuid.UUID, 0, len(units))
	for _, unit := range units {
		chargerIDs = append(chargerIDs, unit.ChargerID)
		unitIDs = append(unitIDs, unit.ID)
	}
	busyChargers, err := busyChargerIDs(database, cpoID, chargerIDs)
	if err != nil {
		return nil, err
	}
	var booked []uuid.UUID
	if err := database.Raw(unitsBookedSQL, cpoID, unitIDs).Scan(&booked).Error; err != nil {
		return nil, fmt.Errorf("check unit bookings: %w", err)
	}
	for _, unit := range units {
		if busyChargers[unit.ChargerID] {
			busy[unit.ID] = true
		}
	}
	for _, id := range booked {
		busy[id] = true
	}
	return busy, nil
}
