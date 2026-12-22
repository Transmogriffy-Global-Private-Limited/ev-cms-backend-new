package cpoanalytics

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// historyMigration began recording charger status; uptime counts from then.
const historyMigration = "000107_charger_status_history.up.sql"

// UptimeHours are hours of a range. UptimePercent is online out of online
// plus offline, nil when neither was seen. NotKnown is time without a known
// state. Faulted is the part of online time with a connector in fault.
type UptimeHours struct {
	Online        string  `json:"online_hours"`
	Offline       string  `json:"offline_hours"`
	NotKnown      string  `json:"not_known_hours"`
	Faulted       string  `json:"faulted_hours"`
	UptimePercent *string `json:"uptime_percent"`
}

// Outage is one offline spell inside the range; Ongoing when it has not
// ended.
type Outage struct {
	From    time.Time `json:"from"`
	To      time.Time `json:"to"`
	Hours   string    `json:"hours"`
	Ongoing bool      `json:"ongoing"`
}

// UptimeRow is one charger. OfflineSince is set while it is offline now, and
// can be before the range.
type UptimeRow struct {
	ID            uuid.UUID  `json:"id"`
	ChargerID     string     `json:"charger_id"`
	Name          string     `json:"name"`
	HubID         *uuid.UUID `json:"hub_id"`
	HubName       *string    `json:"hub_name"`
	Status        string     `json:"status"`
	Outages       int        `gorm:"-" json:"outages"`
	LongestOutage *Outage    `gorm:"-" json:"longest_outage"`
	OfflineSince  *time.Time `json:"offline_since"`
	UptimeHours   `gorm:"-"`
	percent       *decimal.Decimal
}

// Uptime is how long chargers were reachable. RecordedFrom is when recording
// began: earlier time counts nowhere. Overall covers Chargers; Vans are
// apart, because a van's charger is switched off with the van.
type Uptime struct {
	Period       Period      `json:"period"`
	CowEnabled   bool        `json:"cow_enabled"`
	RecordedFrom time.Time   `json:"recorded_from"`
	Overall      UptimeHours `json:"overall"`
	Chargers     []UptimeRow `json:"chargers"`
	Vans         []UptimeRow `json:"vans"`
}

// change is one recorded status and when it began.
type change struct {
	at    time.Time
	state string
}

type span struct{ from, to time.Time }

type clocked struct{ online, offline, notKnown, faulted time.Duration }

func (sum *clocked) add(other clocked) {
	sum.online += other.online
	sum.offline += other.offline
	sum.notKnown += other.notKnown
	sum.faulted += other.faulted
}

func durationHours(length time.Duration) string {
	return hours(decimal.NewFromInt(int64(length / time.Second)))
}

func (sum clocked) percent() *decimal.Decimal {
	seen := int64((sum.online + sum.offline) / time.Second)
	if seen == 0 {
		return nil
	}
	value := decimal.NewFromInt(int64(sum.online / time.Second)).Mul(decimal.NewFromInt(100)).Div(decimal.NewFromInt(seen))
	return &value
}

func (sum clocked) hours() UptimeHours {
	result := UptimeHours{Online: durationHours(sum.online), Offline: durationHours(sum.offline), NotKnown: durationHours(sum.notKnown), Faulted: durationHours(sum.faulted)}
	if percent := sum.percent(); percent != nil {
		// Rounded down, so 100.0 is said only of a charger never offline.
		text := percent.RoundFloor(1).StringFixed(1)
		result.UptimePercent = &text
	}
	return result
}

// spells cuts [from, to) into the spells of one state. Changes are in time
// order; the last one at or before from says how the range begins.
func spells(changes []change, from, to time.Time, state string) []span {
	result := []span{}
	for index, item := range changes {
		if item.state != state {
			continue
		}
		begins, ends := item.at, to
		if index+1 < len(changes) {
			ends = changes[index+1].at
		}
		if begins.Before(from) {
			begins = from
		}
		if ends.After(to) {
			ends = to
		}
		if !ends.After(begins) {
			continue
		}
		// The same state recorded twice in a row is one spell.
		if last := len(result) - 1; last >= 0 && result[last].to.Equal(begins) {
			result[last].to = ends
			continue
		}
		result = append(result, span{begins, ends})
	}
	return result
}

func length(list []span) (sum time.Duration) {
	for _, item := range list {
		sum += item.to.Sub(item.from)
	}
	return sum
}

// overlap is how long the first list runs while any span of the second does.
func overlap(first, second []span) time.Duration {
	second = slices.Clone(second)
	slices.SortFunc(second, func(a, b span) int { return a.from.Compare(b.from) })
	merged := []span{}
	for _, item := range second {
		if last := len(merged) - 1; last >= 0 && !item.from.After(merged[last].to) {
			if item.to.After(merged[last].to) {
				merged[last].to = item.to
			}
			continue
		}
		merged = append(merged, item)
	}
	var sum time.Duration
	for _, a := range first {
		for _, b := range merged {
			from, to := a.from, a.to
			if b.from.After(from) {
				from = b.from
			}
			if b.to.Before(to) {
				to = b.to
			}
			if to.After(from) {
				sum += to.Sub(from)
			}
		}
	}
	return sum
}

// Uptime answers the uptime of every charger in use, the least first.
func (service *Service) Uptime(ctx context.Context, principal auth.Principal, query Query) (Uptime, error) {
	who, err := service.authorize(ctx, principal)
	if err != nil {
		return Uptime{}, err
	}
	now := service.now()
	period, _, err := query.resolve(now)
	if err != nil {
		return Uptime{}, err
	}
	return loadUptime(service.database.WithContext(ctx), who.cpoID, period, now)
}

func loadUptime(database *gorm.DB, cpoID uuid.UUID, period Period, now time.Time) (Uptime, error) {
	result := Uptime{Period: period, Chargers: []UptimeRow{}, Vans: []UptimeRow{}}
	cow, err := cowEnabled(database, cpoID)
	if err != nil {
		return Uptime{}, err
	}
	result.CowEnabled = cow
	if err := database.Raw(`SELECT applied_at FROM schema_migrations WHERE version = ?`, historyMigration).Row().Scan(&result.RecordedFrom); err != nil {
		return Uptime{}, fmt.Errorf("read when recording began: %w", err)
	}
	result.RecordedFrom = result.RecordedFrom.UTC()
	from, to := period.Start, period.End
	if result.RecordedFrom.After(from) {
		from = result.RecordedFrom
	}
	if now.Before(to) {
		to = now
	}
	var chargers []struct {
		UptimeRow
		Van       bool
		CreatedAt time.Time
	}
	if err := database.Raw(`SELECT c.id, c.charger_id, c.charger_name AS name, c.hub_id, h.name AS hub_name, c.status, c.deployment_mode = 'MOBILE' AS van, c.created_at,
            CASE WHEN r.connection_state = 'OFFLINE' THEN COALESCE((SELECT o.observed_at FROM charger_connection_history o WHERE o.charger_id = c.id ORDER BY o.observed_at DESC, o.id DESC LIMIT 1), r.observed_at) END AS offline_since
        FROM chargers c LEFT JOIN hubs h ON h.cpo_id = c.cpo_id AND h.id = c.hub_id
        LEFT JOIN hal_charger_runtime r ON r.cpo_id = c.cpo_id AND r.cms_charger_id = c.id
        WHERE c.cpo_id = ? AND c.status <> 'DECOMMISSIONED'`, cpoID).Scan(&chargers).Error; err != nil {
		return Uptime{}, fmt.Errorf("list chargers: %w", err)
	}
	links, err := loadChanges(database, "charger_connection_history", "charger_id", "connection_state", cpoID, from, to)
	if err != nil {
		return Uptime{}, err
	}
	plugs, err := loadChanges(database, "connector_status_history", "connector_id", "ocpp_connector_status", cpoID, from, to)
	if err != nil {
		return Uptime{}, err
	}
	var connectors []struct{ ID, ChargerID uuid.UUID }
	if err := database.Raw(`SELECT id, charger_id FROM connectors WHERE cpo_id = ?`, cpoID).Scan(&connectors).Error; err != nil {
		return Uptime{}, fmt.Errorf("list connectors: %w", err)
	}
	faults := map[uuid.UUID][]span{}
	for _, connector := range connectors {
		faults[connector.ChargerID] = append(faults[connector.ChargerID], spells(plugs[connector.ID], from, to, "Faulted")...)
	}
	overall := clocked{}
	for _, charger := range chargers {
		row, begins := charger.UptimeRow, from
		row.OfflineSince = utc(row.OfflineSince)
		if charger.CreatedAt.After(begins) {
			begins = charger.CreatedAt
		}
		sum := clocked{}
		if to.After(begins) {
			online, offline := spells(links[row.ID], begins, to, "ONLINE"), spells(links[row.ID], begins, to, "OFFLINE")
			sum = clocked{online: length(online), offline: length(offline), faulted: overlap(online, faults[row.ID])}
			sum.notKnown = to.Sub(begins) - sum.online - sum.offline
			row.Outages = len(offline)
			for _, outage := range offline {
				if row.LongestOutage == nil || outage.to.Sub(outage.from) > row.LongestOutage.To.Sub(row.LongestOutage.From) {
					row.LongestOutage = &Outage{From: outage.from.UTC(), To: outage.to.UTC(), Hours: durationHours(outage.to.Sub(outage.from)), Ongoing: row.OfflineSince != nil && outage.to.Equal(now)}
				}
			}
		}
		row.UptimeHours, row.percent = sum.hours(), sum.percent()
		if charger.Van {
			result.Vans = append(result.Vans, row)
			continue
		}
		overall.add(sum)
		result.Chargers = append(result.Chargers, row)
	}
	result.Overall = overall.hours()
	for _, list := range [][]UptimeRow{result.Chargers, result.Vans} {
		slices.SortFunc(list, func(a, b UptimeRow) int {
			switch {
			case a.percent == nil && b.percent != nil:
				return 1
			case a.percent != nil && b.percent == nil:
				return -1
			case a.percent != nil:
				if order := a.percent.Cmp(*b.percent); order != 0 {
					return order
				}
			}
			return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.ID.String(), b.ID.String()))
		})
	}
	return result, nil
}

// loadChanges reads one status history: each id's state when the range
// begins, then its changes in the range.
func loadChanges(database *gorm.DB, table, idColumn, stateColumn string, cpoID uuid.UUID, from, to time.Time) (map[uuid.UUID][]change, error) {
	var rows []struct {
		ID    uuid.UUID
		State string
		At    time.Time
	}
	if err := database.Raw(`SELECT id, state, at FROM (
            (SELECT DISTINCT ON (`+idColumn+`) `+idColumn+` AS id, `+stateColumn+` AS state, observed_at AS at, h.id AS row_id FROM `+table+` h
                WHERE cpo_id = ? AND observed_at <= ? ORDER BY `+idColumn+`, observed_at DESC, h.id DESC)
            UNION ALL
            SELECT `+idColumn+`, `+stateColumn+`, observed_at, h.id FROM `+table+` h WHERE cpo_id = ? AND observed_at > ? AND observed_at < ?) x
        ORDER BY at, row_id`, cpoID, from, cpoID, from, to).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("read %s: %w", table, err)
	}
	result := map[uuid.UUID][]change{}
	for _, row := range rows {
		result[row.ID] = append(result[row.ID], change{at: row.At, state: row.State})
	}
	return result, nil
}
