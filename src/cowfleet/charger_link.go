package cowfleet

import (
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ChargerOfflineAfter: a van charger without a connection this long counts as
// offline. A shorter gap is a weak signal on the road and changes nothing.
const ChargerOfflineAfter = 5 * time.Minute

// OfflineChargers returns the given chargers of one CPO that count as offline
// at now, with the time the connection was lost, or nil for one that never
// connected. A charger the gateway last called UNKNOWN (it forgets every
// connection when it restarts) is judged by the same time. One last called
// ONLINE is never offline here, also when that report is old: a silent gateway
// must not hide every van.
func OfflineChargers(database *gorm.DB, cpoID uuid.UUID, chargerIDs []uuid.UUID, now time.Time) (map[uuid.UUID]*time.Time, error) {
	offline := map[uuid.UUID]*time.Time{}
	if len(chargerIDs) == 0 {
		return offline, nil
	}
	var rows []struct {
		ID    uuid.UUID
		Since *time.Time
	}
	if err := database.Raw(`SELECT c.id, COALESCE((
                SELECT MIN(h.observed_at) FROM charger_connection_history h WHERE h.charger_id = c.id AND h.observed_at > COALESCE((
                    SELECT o.observed_at FROM charger_connection_history o WHERE o.charger_id = c.id AND o.connection_state = 'ONLINE'
                    ORDER BY o.observed_at DESC, o.id DESC LIMIT 1), '-infinity')), r.observed_at) AS since
            FROM chargers c LEFT JOIN hal_charger_runtime r ON r.cpo_id = c.cpo_id AND r.cms_charger_id = c.id
            WHERE c.cpo_id = ? AND c.id IN ? AND r.connection_state IS DISTINCT FROM 'ONLINE'`, cpoID, chargerIDs).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load charger connections: %w", err)
	}
	for _, row := range rows {
		if row.Since == nil {
			offline[row.ID] = nil
			continue
		}
		if now.Sub(*row.Since) >= ChargerOfflineAfter {
			since := row.Since.UTC()
			offline[row.ID] = &since
		}
	}
	return offline, nil
}
