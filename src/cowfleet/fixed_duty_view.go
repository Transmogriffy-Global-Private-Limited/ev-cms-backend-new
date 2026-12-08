package cowfleet

// CPO "Units on FIXED duty" view (slice 11b, cow.fleet.read). Machinery
// only: the CPO route is written by the CPO API workstream.
//
// Every non-retired Unit in FIXED mode is listed, on duty or not, with the
// FIXED start gate's answer (ready, or the first failing FixedReason* code,
// from FixedChargingSiteForCharger itself so the view can never disagree
// with a start), its Driver and since when they are on duty, its spot, its
// latest GPS reading, its charger's live connector status and its current
// charging session. No mode minutes (ADR 0018 outputs slice).

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/liveops"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	fixedDutyDefaultLimit = 50
	fixedDutyMaxLimit     = 100
)

// FixedDutyReasons are the reason codes the view (and its reason filter)
// can show: the FIXED start gate codes.
var FixedDutyReasons = []string{
	FixedReasonUnitNotActive, FixedReasonUnitNotFixed, FixedReasonZoneNotActive, FixedReasonNoDriverAssigned,
	FixedReasonDriverNotOnDuty, FixedReasonPositionMissing, FixedReasonPositionStale, FixedReasonUnitOutsideZone,
}

// SetLiveStatus gives the fleet service the live charger state used for
// connector status in the FIXED-duty view. Without it connectors show
// UNKNOWN.
func (service *Service) SetLiveStatus(live *liveops.Service) {
	if service != nil {
		service.live = live
	}
}

// FixedDutyFilter: zone_id, ready (true/false), reason (one of
// FixedDutyReasons; implies not ready), on_duty (true/false), limit (1 to
// 100, default 50) and cursor (next_cursor of the previous page). Units are
// ordered by Unit code.
type FixedDutyFilter struct {
	ZoneID *uuid.UUID
	Ready  *bool
	Reason string
	OnDuty *bool
	Limit  int
	Cursor string
}

type FixedDutyUnit struct {
	ID      uuid.UUID `json:"id"`
	Code    string    `json:"code"`
	Status  string    `json:"status"`
	Version int64     `json:"version"`
}

type FixedDutyZone struct {
	ID     uuid.UUID `json:"id"`
	Name   string    `json:"name"`
	Status string    `json:"status"`
}

// FixedDutyDriver is the Unit's assigned Driver. OnDutySince is the start
// of the open duty shift, null when not on duty.
type FixedDutyDriver struct {
	ID          uuid.UUID  `json:"id"`
	FullName    string     `json:"full_name"`
	OnDuty      bool       `json:"on_duty"`
	OnDutySince *time.Time `json:"on_duty_since"`
}

// FixedDutyPosition is the Unit's latest GPS reading against its Zone.
type FixedDutyPosition struct {
	ReadingID  uuid.UUID `json:"reading_id"`
	Latitude   float64   `json:"latitude"`
	Longitude  float64   `json:"longitude"`
	ObservedAt time.Time `json:"observed_at"`
	Stale      bool      `json:"stale"`
	InsideZone *bool     `json:"inside_zone"`
}

// FixedDutyConnector is one connector with its live status (AVAILABLE,
// CHARGING, FAULTED, UNAVAILABLE or UNKNOWN) and how fresh that is.
type FixedDutyConnector struct {
	ConnectorNumber int    `json:"connector_number"`
	ConnectorType   string `json:"connector_type"`
	Availability    string `json:"availability"`
	Freshness       string `json:"freshness"`
}

type FixedDutyCharger struct {
	ID              uuid.UUID            `json:"id"`
	ChargerID       string               `json:"charger_id"`
	Status          string               `json:"status"`
	ConnectionState string               `json:"connection_state"`
	Connectors      []FixedDutyConnector `json:"connectors"`
}

// FixedDutySession is the Unit's unfinished charging session, or its start
// still waiting to become one (id null, status the start's status).
type FixedDutySession struct {
	ID        *uuid.UUID `json:"id"`
	Status    string     `json:"status"`
	StartedAt time.Time  `json:"started_at"`
}

// FixedDutyItem is one FIXED Unit. Reason is null when Ready.
type FixedDutyItem struct {
	Unit           FixedDutyUnit      `json:"unit"`
	Zone           *FixedDutyZone     `json:"zone"`
	Ready          bool               `json:"ready"`
	Reason         *string            `json:"reason"`
	Driver         *FixedDutyDriver   `json:"driver"`
	Spot           *StaffFixedSpot    `json:"spot"`
	Position       *FixedDutyPosition `json:"position"`
	Charger        FixedDutyCharger   `json:"charger"`
	CurrentSession *FixedDutySession  `json:"current_session"`
}

type FixedDutyPage struct {
	Items      []FixedDutyItem `json:"items"`
	NextCursor *string         `json:"next_cursor"`
}

// ListFixedDutyUnits is the CPO "Units on FIXED duty" view (cow.fleet.read).
func (service *Service) ListFixedDutyUnits(ctx context.Context, principal auth.Principal, filter FixedDutyFilter) (FixedDutyPage, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowFleetRead)
	if err != nil {
		return FixedDutyPage{}, err
	}
	size := fixedDutyDefaultLimit
	if filter.Limit != 0 {
		if filter.Limit < 1 || filter.Limit > fixedDutyMaxLimit {
			return FixedDutyPage{}, errLimit
		}
		size = filter.Limit
	}
	if filter.Reason != "" {
		known := false
		for _, reason := range FixedDutyReasons {
			known = known || reason == filter.Reason
		}
		if !known {
			return FixedDutyPage{}, apiError(http.StatusBadRequest, "invalid_reason_filter", "reason must be one of "+strings.Join(FixedDutyReasons, ", ")+".")
		}
	}
	afterCode, afterID, hasCursor, err := decodeCodeCursor(filter.Cursor)
	if err != nil {
		return FixedDutyPage{}, err
	}
	database := service.database.WithContext(ctx)
	query := database.Table("cow_units").Where("cpo_id = ? AND status <> ? AND operating_mode = ?", cpoID, StatusRetired, ModeFixed)
	if filter.ZoneID != nil {
		query = query.Where("zone_id = ?", *filter.ZoneID)
	}
	if hasCursor {
		query = query.Where("(code, id) > (?, ?)", afterCode, afterID)
	}
	var units []unitRow
	if err := query.Order("code ASC, id ASC").Scan(&units).Error; err != nil {
		return FixedDutyPage{}, fmt.Errorf("list fixed units: %w", err)
	}
	now := service.now()
	duty, err := fixedDutyDrivers(database, cpoID, units, now)
	if err != nil {
		return FixedDutyPage{}, err
	}
	type evaluated struct {
		unit unitRow
		site FixedChargingSite
	}
	chosen := []evaluated{}
	page := FixedDutyPage{Items: []FixedDutyItem{}}
	for _, unit := range units {
		site, found, err := FixedChargingSiteForCharger(database, cpoID, unit.ChargerID, now, false)
		if err != nil {
			return FixedDutyPage{}, err
		}
		if !found || site.UnitID != unit.ID {
			continue
		}
		if filter.Ready != nil && site.Ready != *filter.Ready {
			continue
		}
		if filter.Reason != "" && site.Reason != filter.Reason {
			continue
		}
		if filter.OnDuty != nil {
			driver, ok := duty[unit.ID]
			if (ok && driver.OnDuty) != *filter.OnDuty {
				continue
			}
		}
		if len(chosen) == size {
			last := chosen[size-1].unit
			page.NextCursor = encodeCodeCursor(last.Code, last.ID)
			break
		}
		chosen = append(chosen, evaluated{unit: unit, site: site})
	}
	if len(chosen) == 0 {
		return page, nil
	}
	unitIDs, chargerIDs := make([]uuid.UUID, 0, len(chosen)), make([]uuid.UUID, 0, len(chosen))
	for _, item := range chosen {
		unitIDs, chargerIDs = append(unitIDs, item.unit.ID), append(chargerIDs, item.unit.ChargerID)
	}
	spots, err := CurrentFixedSpots(database, cpoID, unitIDs, now)
	if err != nil {
		return FixedDutyPage{}, err
	}
	chargers, err := service.fixedDutyChargers(ctx, database, cpoID, chargerIDs)
	if err != nil {
		return FixedDutyPage{}, err
	}
	sessions, err := fixedDutySessions(database, cpoID, chargerIDs)
	if err != nil {
		return FixedDutyPage{}, err
	}
	for _, item := range chosen {
		view := FixedDutyItem{
			Unit:    FixedDutyUnit{ID: item.unit.ID, Code: item.unit.Code, Status: item.unit.Status, Version: item.unit.Version},
			Ready:   item.site.Ready,
			Charger: chargers[item.unit.ChargerID],
		}
		if !item.site.Ready {
			reason := item.site.Reason
			view.Reason = &reason
		}
		if item.site.ZoneID != nil && item.site.ZoneName != "" {
			view.Zone = &FixedDutyZone{ID: *item.site.ZoneID, Name: item.site.ZoneName, Status: fixedDutyZoneStatus(database, cpoID, *item.site.ZoneID)}
		}
		if driver, ok := duty[item.unit.ID]; ok {
			driverCopy := driver
			view.Driver = &driverCopy
		}
		if spot, ok := spots[item.unit.ID]; ok {
			view.Spot = spot.StaffView()
		}
		if position := item.site.Position; position != nil {
			view.Position = &FixedDutyPosition{ReadingID: position.ReadingID, Latitude: position.Latitude, Longitude: position.Longitude,
				ObservedAt: position.ObservedAt, Stale: position.Stale, InsideZone: position.InsideZone}
		}
		if session, ok := sessions[item.unit.ChargerID]; ok {
			sessionCopy := session
			view.CurrentSession = &sessionCopy
		}
		page.Items = append(page.Items, view)
	}
	return page, nil
}

func fixedDutyZoneStatus(database *gorm.DB, cpoID, zoneID uuid.UUID) string {
	var statuses []string
	if err := database.Raw(`SELECT status FROM cow_zones WHERE cpo_id = ? AND id = ?`, cpoID, zoneID).Scan(&statuses).Error; err != nil || len(statuses) != 1 {
		return ""
	}
	return statuses[0]
}

// fixedDutyDrivers returns each Unit's live Driver assignment with the
// Driver's name and on-duty state: on duty means the same rule as the FIXED
// start gate (account and roster ACTIVE, an open shift before its max end).
func fixedDutyDrivers(database *gorm.DB, cpoID uuid.UUID, units []unitRow, now time.Time) (map[uuid.UUID]FixedDutyDriver, error) {
	result := map[uuid.UUID]FixedDutyDriver{}
	if len(units) == 0 {
		return result, nil
	}
	ids := make([]uuid.UUID, 0, len(units))
	for _, unit := range units {
		ids = append(ids, unit.ID)
	}
	var rows []struct {
		UnitID    uuid.UUID  `gorm:"column:unit_id"`
		DriverID  uuid.UUID  `gorm:"column:driver_id"`
		FullName  string     `gorm:"column:full_name"`
		StartedAt *time.Time `gorm:"column:started_at"`
	}
	if err := database.Raw(`SELECT a.unit_id, a.driver_id, d.full_name, s.started_at
        FROM cow_unit_driver_assignments a
        JOIN cow_driver_accounts d ON d.cpo_id = a.cpo_id AND d.id = a.driver_id
        LEFT JOIN cow_driver_workforce w ON w.cpo_id = a.cpo_id AND w.driver_id = a.driver_id
        LEFT JOIN cow_driver_duty_sessions s ON s.cpo_id = a.cpo_id AND s.driver_id = a.driver_id AND s.ended_at IS NULL AND s.max_end_at > ?
            AND d.status = ? AND w.status = ?
        WHERE a.cpo_id = ? AND a.unit_id IN ? AND a.ended_at IS NULL`,
		now, fixedChargingDriverStatusLive, fixedChargingDriverStatusLive, cpoID, ids).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load fixed unit drivers: %w", err)
	}
	for _, row := range rows {
		driver := FixedDutyDriver{ID: row.DriverID, FullName: row.FullName, OnDuty: row.StartedAt != nil}
		if row.StartedAt != nil {
			since := row.StartedAt.UTC()
			driver.OnDutySince = &since
		}
		result[row.UnitID] = driver
	}
	return result, nil
}

// fixedDutyChargers loads each charger with its connectors and live state.
func (service *Service) fixedDutyChargers(ctx context.Context, database *gorm.DB, cpoID uuid.UUID, chargerIDs []uuid.UUID) (map[uuid.UUID]FixedDutyCharger, error) {
	result := map[uuid.UUID]FixedDutyCharger{}
	var chargers []chargerRow
	if err := database.Raw(`SELECT `+chargerColumns+` FROM chargers WHERE cpo_id = ? AND id IN ?`, cpoID, chargerIDs).Scan(&chargers).Error; err != nil {
		return nil, fmt.Errorf("load fixed unit chargers: %w", err)
	}
	connectors, err := chargerConnectors(database, cpoID, chargerIDs)
	if err != nil {
		return nil, err
	}
	details := map[uuid.UUID]liveops.ChargerDetail{}
	if service.live != nil {
		if details, err = service.live.GetChargerDetails(ctx, cpoID, chargerIDs); err != nil {
			return nil, fmt.Errorf("load fixed unit live state: %w", err)
		}
	}
	for _, charger := range chargers {
		view := FixedDutyCharger{ID: charger.ID, ChargerID: charger.ChargerID, Status: charger.Status, ConnectionState: "UNKNOWN", Connectors: []FixedDutyConnector{}}
		detail, live := details[charger.ID]
		if live && detail.Charger.ConnectionState != "" {
			view.ConnectionState = detail.Charger.ConnectionState
		}
		for index, connector := range connectors[charger.ID] {
			item := FixedDutyConnector{ConnectorNumber: connector.ConnectorNumber, ConnectorType: connector.ConnectorType,
				Availability: "UNKNOWN", Freshness: liveops.FreshnessUnknown}
			if live && index < len(detail.Connectors) {
				item.Availability, item.Freshness = detail.Connectors[index].Availability, detail.Connectors[index].Freshness
			}
			view.Connectors = append(view.Connectors, item)
		}
		result[charger.ID] = view
	}
	return result, nil
}

// fixedDutySessions returns each charger's unfinished session (the same
// statuses that make a Unit busy), or a start that has not become a session
// yet. The newest wins.
func fixedDutySessions(database *gorm.DB, cpoID uuid.UUID, chargerIDs []uuid.UUID) (map[uuid.UUID]FixedDutySession, error) {
	result := map[uuid.UUID]FixedDutySession{}
	var rows []struct {
		ChargerID uuid.UUID  `gorm:"column:charger_id"`
		ID        *uuid.UUID `gorm:"column:id"`
		Status    string     `gorm:"column:status"`
		StartedAt time.Time  `gorm:"column:started_at"`
	}
	if err := database.Raw(`SELECT charger_id, id, status, started_at FROM (
            SELECT charger_id, id, status, start_time AS started_at FROM charging_sessions
            WHERE cpo_id = ? AND charger_id IN ? AND status IN (`+sqlList(BusySessionStatuses)+`)
            UNION ALL
            SELECT c.charger_id, NULL::uuid AS id, i.status, i.created_at AS started_at FROM charging_start_intents i
            JOIN connectors c ON c.id = i.connector_id
            WHERE i.cpo_id = ? AND c.charger_id IN ? AND i.materialized_session_id IS NULL AND i.status IN (`+sqlList(BusyStartIntentStatuses)+`)
        ) open ORDER BY started_at ASC`, cpoID, chargerIDs, cpoID, chargerIDs).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load fixed unit sessions: %w", err)
	}
	for _, row := range rows {
		result[row.ChargerID] = FixedDutySession{ID: row.ID, Status: row.Status, StartedAt: row.StartedAt.UTC()}
	}
	return result, nil
}
