package cowfleet

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	maxZoneNameBytes = 120
	auditZone        = "cow_zone"

	ZoneChangeCreated     = "CREATED"
	ZoneChangeUpdated     = "UPDATED"
	ZoneChangeActivated   = "ACTIVATED"
	ZoneChangeDeactivated = "DEACTIVATED"
)

var (
	errZoneNotFound    = apiError(http.StatusNotFound, "zone_not_found", "The zone was not found.")
	errZoneVersion     = apiError(http.StatusConflict, "zone_version_conflict", "The zone changed; read it again before retrying.")
	errZoneNameTaken   = apiError(http.StatusConflict, "zone_name_taken", "Another zone of this CPO already has this name.")
	errZoneCircleTaken = apiError(http.StatusConflict, "zone_circle_taken", "Another zone of this CPO already has the same center and radius.")
	errZoneInUse       = apiError(http.StatusConflict, "zone_in_use", "Units are still assigned to this zone; move them first.")
	errGSTNotFound     = apiError(http.StatusNotFound, "gst_profile_not_found", "The GST profile was not found for this CPO.")
	errGSTInactive     = apiError(http.StatusConflict, "gst_profile_inactive", "The GST profile is not active.")
	errGSTState        = apiError(http.StatusConflict, "gst_state_mismatch", "The GST profile's state must match the zone's state.")
)

// ZoneRequest is the body of create and update. Update replaces every field
// and needs expected_version; create ignores expected_version.
type ZoneRequest struct {
	ExpectedVersion *int64     `json:"expected_version,omitempty"`
	Name            string     `json:"name"`
	CenterLatitude  *float64   `json:"center_latitude"`
	CenterLongitude *float64   `json:"center_longitude"`
	RadiusKM        *float64   `json:"radius_km"`
	State           string     `json:"state"`
	GSTID           *uuid.UUID `json:"gst_id"`
}

// ZoneStatusRequest activates or deactivates a Zone. reason is required to
// deactivate and optional to activate.
type ZoneStatusRequest struct {
	ExpectedVersion *int64 `json:"expected_version"`
	Status          string `json:"status"`
	Reason          string `json:"reason"`
}

type ZoneGST struct {
	ID       uuid.UUID        `json:"id"`
	Name     string           `json:"name"`
	State    string           `json:"state"`
	IsActive bool             `json:"is_active"`
	SGSTRate *decimal.Decimal `json:"sgst_rate"`
	CGSTRate *decimal.Decimal `json:"cgst_rate"`
	IGSTRate *decimal.Decimal `json:"igst_rate"`
}

// ZoneView is one Zone. UnitCount counts live (not RETIRED) Units assigned to it.
type ZoneView struct {
	ID              uuid.UUID `json:"id"`
	Name            string    `json:"name"`
	CenterLatitude  float64   `json:"center_latitude"`
	CenterLongitude float64   `json:"center_longitude"`
	RadiusKM        float64   `json:"radius_km"`
	State           string    `json:"state"`
	GST             ZoneGST   `json:"gst"`
	Status          string    `json:"status"`
	StatusReason    *string   `json:"status_reason"`
	Version         int64     `json:"version"`
	UnitCount       int64     `json:"unit_count"`
	CreatedByUserID uuid.UUID `json:"created_by_user_id"`
	UpdatedByUserID uuid.UUID `json:"updated_by_user_id"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type ZonePage struct {
	Items      []ZoneView `json:"items"`
	NextCursor *string    `json:"next_cursor"`
}

// ZoneFilter is parsed from the list query by the route handler.
type ZoneFilter struct {
	Statuses []string
	Query    string
	Limit    int
	Cursor   string
}

// ZoneVersionView is one saved version of a Zone, newest first in a page.
type ZoneVersionView struct {
	Version         int64     `json:"version"`
	Change          string    `json:"change"`
	Name            string    `json:"name"`
	CenterLatitude  float64   `json:"center_latitude"`
	CenterLongitude float64   `json:"center_longitude"`
	RadiusKM        float64   `json:"radius_km"`
	State           string    `json:"state"`
	GSTID           uuid.UUID `json:"gst_id"`
	Status          string    `json:"status"`
	StatusReason    *string   `json:"status_reason"`
	ChangedByUserID uuid.UUID `json:"changed_by_user_id"`
	ChangedAt       time.Time `json:"changed_at"`
}

type ZoneVersionPage struct {
	Items      []ZoneVersionView `json:"items"`
	NextCursor *string           `json:"next_cursor"`
}

// ZoneLookup answers "which Zone covers this point". Zone is null when no
// ACTIVE Zone covers it; DistanceKM is then null too.
type ZoneLookup struct {
	Covered    bool      `json:"covered"`
	Zone       *ZoneView `json:"zone"`
	DistanceKM *float64  `json:"distance_km"`
}

type zoneRow struct {
	ID              uuid.UUID `gorm:"column:id;type:uuid;primaryKey"`
	CPOID           uuid.UUID `gorm:"column:cpo_id;type:uuid"`
	Name            string    `gorm:"column:name"`
	CenterLatitude  float64   `gorm:"column:center_latitude"`
	CenterLongitude float64   `gorm:"column:center_longitude"`
	RadiusMeters    int       `gorm:"column:radius_meters"`
	State           string    `gorm:"column:state"`
	GSTID           uuid.UUID `gorm:"column:gst_id;type:uuid"`
	Status          string    `gorm:"column:status"`
	StatusReason    *string   `gorm:"column:status_reason"`
	Version         int64     `gorm:"column:version"`
	CreatedByUserID uuid.UUID `gorm:"column:created_by_user_id;type:uuid"`
	UpdatedByUserID uuid.UUID `gorm:"column:updated_by_user_id;type:uuid"`
	CreatedAt       time.Time `gorm:"column:created_at"`
	UpdatedAt       time.Time `gorm:"column:updated_at"`
}

func (zoneRow) TableName() string { return "cow_zones" }

type zoneVersionRow struct {
	ZoneID          uuid.UUID `gorm:"column:zone_id;type:uuid;primaryKey"`
	Version         int64     `gorm:"column:version;primaryKey"`
	CPOID           uuid.UUID `gorm:"column:cpo_id;type:uuid"`
	Change          string    `gorm:"column:change"`
	Name            string    `gorm:"column:name"`
	CenterLatitude  float64   `gorm:"column:center_latitude"`
	CenterLongitude float64   `gorm:"column:center_longitude"`
	RadiusMeters    int       `gorm:"column:radius_meters"`
	State           string    `gorm:"column:state"`
	GSTID           uuid.UUID `gorm:"column:gst_id;type:uuid"`
	Status          string    `gorm:"column:status"`
	StatusReason    *string   `gorm:"column:status_reason"`
	ChangedByUserID uuid.UUID `gorm:"column:changed_by_user_id;type:uuid"`
	ChangedAt       time.Time `gorm:"column:changed_at"`
}

func (zoneVersionRow) TableName() string { return "cow_zone_versions" }

type zoneInput struct {
	name         string
	latitude     float64
	longitude    float64
	radiusMeters int
	state        string
	gstID        uuid.UUID
}

// validateZoneRequest checks shape only; GST ownership is checked in the
// transaction.
func validateZoneRequest(request ZoneRequest) (zoneInput, error) {
	name := strings.TrimSpace(request.Name)
	if name == "" || len(name) > maxZoneNameBytes || !utf8.ValidString(name) {
		return zoneInput{}, apiError(http.StatusBadRequest, "invalid_zone_name", "name must contain 1 to 120 UTF-8 bytes.")
	}
	if request.CenterLatitude == nil || !validFloat(*request.CenterLatitude) || *request.CenterLatitude < -90 || *request.CenterLatitude > 90 {
		return zoneInput{}, apiError(http.StatusBadRequest, "invalid_center", "center_latitude must be between -90 and 90.")
	}
	if request.CenterLongitude == nil || !validFloat(*request.CenterLongitude) || *request.CenterLongitude < -180 || *request.CenterLongitude > 180 {
		return zoneInput{}, apiError(http.StatusBadRequest, "invalid_center", "center_longitude must be between -180 and 180.")
	}
	radius, ok := radiusMeters(request.RadiusKM)
	if !ok {
		return zoneInput{}, apiError(http.StatusBadRequest, "invalid_radius", "radius_km must be between 0.1 and 200 with at most 3 decimals.")
	}
	state := strings.TrimSpace(request.State)
	if !constants.IndianState(state).Valid() {
		return zoneInput{}, apiError(http.StatusBadRequest, "invalid_state", "state must be an Indian state or union territory name.")
	}
	if request.GSTID == nil || *request.GSTID == uuid.Nil {
		return zoneInput{}, apiError(http.StatusBadRequest, "invalid_gst_id", "gst_id is required.")
	}
	return zoneInput{
		name: name, latitude: roundTo(*request.CenterLatitude, 8), longitude: roundTo(*request.CenterLongitude, 8),
		radiusMeters: radius, state: state, gstID: *request.GSTID,
	}, nil
}

// radiusMeters turns radius_km (0.1 to 200, at most 3 decimals) into whole meters.
func radiusMeters(km *float64) (int, bool) {
	if km == nil || !validFloat(*km) {
		return 0, false
	}
	meters := *km * 1000
	rounded := math.Round(meters)
	if math.Abs(meters-rounded) > 1e-6 || rounded < MinRadiusMeters || rounded > MaxRadiusMeters {
		return 0, false
	}
	return int(rounded), true
}

func roundTo(value float64, places int) float64 {
	scale := math.Pow(10, float64(places))
	return math.Round(value*scale) / scale
}

// DistanceKM is the great-circle (haversine) distance between two points on a
// sphere of radius 6371.0088 km. CoW uses straight-line distance only; no
// maps provider is involved.
func DistanceKM(lat1, lon1, lat2, lon2 float64) float64 {
	const earthRadiusKM = 6371.0088
	toRad := math.Pi / 180
	dLat := (lat2 - lat1) * toRad
	dLon := (lon2 - lon1) * toRad
	a := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(lat1*toRad)*math.Cos(lat2*toRad)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * earthRadiusKM * math.Asin(math.Min(1, math.Sqrt(a)))
}

// checkGST proves the GST profile belongs to the CPO, is active and is
// registered in the Zone's state. It takes a SHARE lock so the profile
// cannot change state or deactivate under the write.
func checkGST(tx *gorm.DB, cpoID, gstID uuid.UUID, state string) error {
	var rows []models.GST
	if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("cpo_id = ? AND id = ?", cpoID, gstID).Find(&rows).Error; err != nil {
		return fmt.Errorf("load GST profile: %w", err)
	}
	if len(rows) != 1 {
		return errGSTNotFound
	}
	if !rows[0].IsActive {
		return errGSTInactive
	}
	if string(rows[0].State) != state {
		return errGSTState
	}
	return nil
}

func mapZoneWriteError(err error) error {
	code, constraint := pgConstraint(err)
	if code == "23505" {
		switch constraint {
		case "uq_cow_zones_cpo_name":
			return errZoneNameTaken
		case "uq_cow_zones_cpo_circle":
			return errZoneCircleTaken
		}
	}
	return fmt.Errorf("write zone: %w", err)
}

func zoneVersionOf(row zoneRow, change string) zoneVersionRow {
	return zoneVersionRow{
		ZoneID: row.ID, Version: row.Version, CPOID: row.CPOID, Change: change, Name: row.Name,
		CenterLatitude: row.CenterLatitude, CenterLongitude: row.CenterLongitude, RadiusMeters: row.RadiusMeters,
		State: row.State, GSTID: row.GSTID, Status: row.Status, StatusReason: row.StatusReason,
		ChangedByUserID: row.UpdatedByUserID, ChangedAt: row.UpdatedAt,
	}
}

func zoneAuditDetails(row zoneRow) models.JSONB {
	return models.JSONB{
		"zone_version": row.Version, "name": row.Name, "center_latitude": row.CenterLatitude,
		"center_longitude": row.CenterLongitude, "radius_meters": row.RadiusMeters, "state": row.State,
		"gst_id": row.GSTID.String(), "status": row.Status,
	}
}

func lockZone(tx *gorm.DB, cpoID, zoneID uuid.UUID) (zoneRow, error) {
	var rows []zoneRow
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("cpo_id = ? AND id = ?", cpoID, zoneID).Find(&rows).Error; err != nil {
		return zoneRow{}, fmt.Errorf("lock zone: %w", err)
	}
	if len(rows) != 1 {
		return zoneRow{}, errZoneNotFound
	}
	return rows[0], nil
}

// saveZone writes the new head row (compare-and-swap on previous version) and
// its version row.
func saveZone(tx *gorm.DB, row zoneRow, previous int64, change string) error {
	if previous == 0 {
		if err := tx.Create(&row).Error; err != nil {
			return mapZoneWriteError(err)
		}
	} else {
		result := tx.Model(&zoneRow{}).Where("cpo_id = ? AND id = ? AND version = ?", row.CPOID, row.ID, previous).
			Select("name", "center_latitude", "center_longitude", "radius_meters", "state", "gst_id", "status", "status_reason",
				"version", "updated_by_user_id", "updated_at").Updates(&row)
		if result.Error != nil {
			return mapZoneWriteError(result.Error)
		}
		if result.RowsAffected != 1 {
			return errZoneVersion
		}
	}
	version := zoneVersionOf(row, change)
	if err := tx.Create(&version).Error; err != nil {
		return fmt.Errorf("write zone version: %w", err)
	}
	return nil
}

func (service *Service) zoneViews(database *gorm.DB, cpoID uuid.UUID, rows []zoneRow) ([]ZoneView, error) {
	views := make([]ZoneView, 0, len(rows))
	if len(rows) == 0 {
		return views, nil
	}
	ids := make([]uuid.UUID, 0, len(rows))
	gstIDs := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
		gstIDs = append(gstIDs, row.GSTID)
	}
	var gsts []models.GST
	if err := database.Where("cpo_id = ? AND id IN ?", cpoID, gstIDs).Find(&gsts).Error; err != nil {
		return nil, fmt.Errorf("load zone GST: %w", err)
	}
	gstByID := map[uuid.UUID]models.GST{}
	for _, gst := range gsts {
		gstByID[gst.ID] = gst
	}
	var counts []struct {
		ZoneID uuid.UUID `gorm:"column:zone_id"`
		Count  int64     `gorm:"column:count"`
	}
	if err := database.Raw(`SELECT zone_id, count(*) AS count FROM cow_units WHERE cpo_id = ? AND zone_id IN ? AND status <> 'RETIRED' GROUP BY zone_id`,
		cpoID, ids).Scan(&counts).Error; err != nil {
		return nil, fmt.Errorf("count zone units: %w", err)
	}
	countByID := map[uuid.UUID]int64{}
	for _, count := range counts {
		countByID[count.ZoneID] = count.Count
	}
	for _, row := range rows {
		gst := gstByID[row.GSTID]
		views = append(views, ZoneView{
			ID: row.ID, Name: row.Name, CenterLatitude: row.CenterLatitude, CenterLongitude: row.CenterLongitude,
			RadiusKM: float64(row.RadiusMeters) / 1000, State: row.State,
			GST: ZoneGST{ID: row.GSTID, Name: gst.Name, State: string(gst.State), IsActive: gst.IsActive,
				SGSTRate: gst.SGSTRate, CGSTRate: gst.CGSTRate, IGSTRate: gst.IGSTRate},
			Status: row.Status, StatusReason: row.StatusReason, Version: row.Version, UnitCount: countByID[row.ID],
			CreatedByUserID: row.CreatedByUserID, UpdatedByUserID: row.UpdatedByUserID, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
		})
	}
	return views, nil
}

func (service *Service) zoneView(database *gorm.DB, cpoID, zoneID uuid.UUID) (ZoneView, error) {
	var rows []zoneRow
	if err := database.Where("cpo_id = ? AND id = ?", cpoID, zoneID).Find(&rows).Error; err != nil {
		return ZoneView{}, fmt.Errorf("load zone: %w", err)
	}
	if len(rows) != 1 {
		return ZoneView{}, errZoneNotFound
	}
	views, err := service.zoneViews(database, cpoID, rows)
	if err != nil {
		return ZoneView{}, err
	}
	return views[0], nil
}

// ListZones pages the CPO's Zones, most recently changed first
// (cow.system.settings.read). Filter by status (ACTIVE, INACTIVE) and q (name).
func (service *Service) ListZones(ctx context.Context, principal auth.Principal, filter ZoneFilter) (ZonePage, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowSystemSettingsRead)
	if err != nil {
		return ZonePage{}, err
	}
	size, err := pageLimit(filter.Limit)
	if err != nil {
		return ZonePage{}, err
	}
	for _, status := range filter.Statuses {
		if status != StatusActive && status != StatusInactive {
			return ZonePage{}, apiError(http.StatusBadRequest, "invalid_status", "status must be ACTIVE or INACTIVE.")
		}
	}
	search, err := normalizeQuery(filter.Query)
	if err != nil {
		return ZonePage{}, err
	}
	at, id, hasCursor, err := decodeCursor(filter.Cursor)
	if err != nil {
		return ZonePage{}, err
	}
	database := service.database.WithContext(ctx)
	query := database.Where("cpo_id = ?", cpoID)
	if len(filter.Statuses) > 0 {
		query = query.Where("status IN ?", filter.Statuses)
	}
	if search != "" {
		query = query.Where("lower(name) LIKE ?", likePattern(search))
	}
	if hasCursor {
		query = query.Where("(updated_at, id) < (?, ?)", at, id)
	}
	var rows []zoneRow
	if err := query.Order("updated_at DESC, id DESC").Limit(size + 1).Find(&rows).Error; err != nil {
		return ZonePage{}, fmt.Errorf("list zones: %w", err)
	}
	page := ZonePage{}
	if len(rows) > size {
		rows = rows[:size]
		page.NextCursor = encodeCursor(rows[size-1].UpdatedAt, rows[size-1].ID)
	}
	page.Items, err = service.zoneViews(database, cpoID, rows)
	if err != nil {
		return ZonePage{}, err
	}
	return page, nil
}

// GetZone returns one Zone of the caller's CPO (cow.system.settings.read).
func (service *Service) GetZone(ctx context.Context, principal auth.Principal, zoneID uuid.UUID) (ZoneView, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowSystemSettingsRead)
	if err != nil {
		return ZoneView{}, err
	}
	return service.zoneView(service.database.WithContext(ctx), cpoID, zoneID)
}

// ListZoneVersions pages a Zone's saved versions, newest first
// (cow.system.settings.read).
func (service *Service) ListZoneVersions(ctx context.Context, principal auth.Principal, zoneID uuid.UUID, limit int, cursor string) (ZoneVersionPage, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowSystemSettingsRead)
	if err != nil {
		return ZoneVersionPage{}, err
	}
	size, err := pageLimit(limit)
	if err != nil {
		return ZoneVersionPage{}, err
	}
	before, hasCursor, err := decodeVersionCursor(cursor)
	if err != nil {
		return ZoneVersionPage{}, err
	}
	database := service.database.WithContext(ctx)
	var count int64
	if err := database.Model(&zoneRow{}).Where("cpo_id = ? AND id = ?", cpoID, zoneID).Count(&count).Error; err != nil {
		return ZoneVersionPage{}, fmt.Errorf("load zone: %w", err)
	}
	if count != 1 {
		return ZoneVersionPage{}, errZoneNotFound
	}
	query := database.Where("cpo_id = ? AND zone_id = ?", cpoID, zoneID)
	if hasCursor {
		query = query.Where("version < ?", before)
	}
	var rows []zoneVersionRow
	if err := query.Order("version DESC").Limit(size + 1).Find(&rows).Error; err != nil {
		return ZoneVersionPage{}, fmt.Errorf("list zone versions: %w", err)
	}
	page := ZoneVersionPage{Items: make([]ZoneVersionView, 0, len(rows))}
	if len(rows) > size {
		rows = rows[:size]
		page.NextCursor = encodeVersionCursor(rows[size-1].Version)
	}
	for _, row := range rows {
		page.Items = append(page.Items, ZoneVersionView{
			Version: row.Version, Change: row.Change, Name: row.Name, CenterLatitude: row.CenterLatitude,
			CenterLongitude: row.CenterLongitude, RadiusKM: float64(row.RadiusMeters) / 1000, State: row.State,
			GSTID: row.GSTID, Status: row.Status, StatusReason: row.StatusReason,
			ChangedByUserID: row.ChangedByUserID, ChangedAt: row.ChangedAt,
		})
	}
	return page, nil
}

// CreateZone adds an ACTIVE Zone at version 1 (cow.system.settings.manage).
func (service *Service) CreateZone(ctx context.Context, principal auth.Principal, request ZoneRequest) (ZoneView, error) {
	ctx = requireContext(ctx)
	input, err := validateZoneRequest(request)
	if err != nil {
		return ZoneView{}, err
	}
	var result ZoneView
	err = service.write(ctx, principal, cpopermissions.CowSystemSettingsManage, func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error {
		if err := checkGST(tx, cpoID, input.gstID, input.state); err != nil {
			return err
		}
		row := zoneRow{
			ID: uuid.New(), CPOID: cpoID, Name: input.name, CenterLatitude: input.latitude, CenterLongitude: input.longitude,
			RadiusMeters: input.radiusMeters, State: input.state, GSTID: input.gstID, Status: StatusActive, Version: 1,
			CreatedByUserID: principal.UserID, UpdatedByUserID: principal.UserID, CreatedAt: now, UpdatedAt: now,
		}
		if err := saveZone(tx, row, 0, ZoneChangeCreated); err != nil {
			return err
		}
		if err := writeAudit(tx, cpoID, principal.UserID, "COW_ZONE_CREATED", auditZone, row.ID, zoneAuditDetails(row), now); err != nil {
			return err
		}
		result, err = service.zoneView(tx, cpoID, row.ID)
		return err
	})
	return result, err
}

// UpdateZone replaces a Zone's name, circle, state and GST profile
// (cow.system.settings.manage). Units stay assigned. Status is unchanged; use
// SetZoneStatus.
func (service *Service) UpdateZone(ctx context.Context, principal auth.Principal, zoneID uuid.UUID, request ZoneRequest) (ZoneView, error) {
	ctx = requireContext(ctx)
	expected, err := expectedVersion(request.ExpectedVersion)
	if err != nil {
		return ZoneView{}, err
	}
	input, err := validateZoneRequest(request)
	if err != nil {
		return ZoneView{}, err
	}
	var result ZoneView
	err = service.write(ctx, principal, cpopermissions.CowSystemSettingsManage, func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error {
		row, err := lockZone(tx, cpoID, zoneID)
		if err != nil {
			return err
		}
		if row.Version != expected {
			return errZoneVersion
		}
		if err := checkGST(tx, cpoID, input.gstID, input.state); err != nil {
			return err
		}
		previous := row
		row.Name, row.CenterLatitude, row.CenterLongitude, row.RadiusMeters, row.State, row.GSTID =
			input.name, input.latitude, input.longitude, input.radiusMeters, input.state, input.gstID
		if row.Version, err = nextVersion(row.Version); err != nil {
			return err
		}
		row.UpdatedByUserID, row.UpdatedAt = principal.UserID, now
		if err := saveZone(tx, row, expected, ZoneChangeUpdated); err != nil {
			return err
		}
		details := zoneAuditDetails(row)
		details["previous"] = zoneAuditDetails(previous)
		if err := writeAudit(tx, cpoID, principal.UserID, "COW_ZONE_UPDATED", auditZone, row.ID, details, now); err != nil {
			return err
		}
		result, err = service.zoneView(tx, cpoID, row.ID)
		return err
	})
	return result, err
}

// SetZoneStatus activates or deactivates a Zone (cow.system.settings.manage).
// Deactivating needs a reason and refuses while live Units are assigned
// (409 zone_in_use). Activating rechecks the GST profile.
func (service *Service) SetZoneStatus(ctx context.Context, principal auth.Principal, zoneID uuid.UUID, request ZoneStatusRequest) (ZoneView, error) {
	ctx = requireContext(ctx)
	expected, err := expectedVersion(request.ExpectedVersion)
	if err != nil {
		return ZoneView{}, err
	}
	if request.Status != StatusActive && request.Status != StatusInactive {
		return ZoneView{}, apiError(http.StatusBadRequest, "invalid_status", "status must be ACTIVE or INACTIVE.")
	}
	reason, err := normalizeReason(request.Reason, request.Status == StatusInactive)
	if err != nil {
		return ZoneView{}, err
	}
	var result ZoneView
	err = service.write(ctx, principal, cpopermissions.CowSystemSettingsManage, func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error {
		row, err := lockZone(tx, cpoID, zoneID)
		if err != nil {
			return err
		}
		if row.Version != expected {
			return errZoneVersion
		}
		if row.Status == request.Status {
			return apiError(http.StatusConflict, "invalid_zone_transition", "The zone already has this status.")
		}
		change, action := ZoneChangeActivated, "COW_ZONE_ACTIVATED"
		if request.Status == StatusInactive {
			change, action = ZoneChangeDeactivated, "COW_ZONE_DEACTIVATED"
			var live int64
			if err := tx.Raw(`SELECT count(*) FROM cow_units WHERE cpo_id = ? AND zone_id = ? AND status <> 'RETIRED'`, cpoID, zoneID).Scan(&live).Error; err != nil {
				return fmt.Errorf("count zone units: %w", err)
			}
			if live > 0 {
				return errZoneInUse
			}
			row.StatusReason = reason
		} else {
			if err := checkGST(tx, cpoID, row.GSTID, row.State); err != nil {
				return err
			}
			row.StatusReason = nil
		}
		row.Status = request.Status
		if row.Version, err = nextVersion(row.Version); err != nil {
			return err
		}
		row.UpdatedByUserID, row.UpdatedAt = principal.UserID, now
		if err := saveZone(tx, row, expected, change); err != nil {
			return err
		}
		details := zoneAuditDetails(row)
		if reason != nil {
			details["reason"] = *reason
		}
		if err := writeAudit(tx, cpoID, principal.UserID, action, auditZone, row.ID, details, now); err != nil {
			return err
		}
		result, err = service.zoneView(tx, cpoID, row.ID)
		return err
	})
	return result, err
}

// ZoneAt returns the ACTIVE Zone of the CPO that covers the point: the
// smallest radius wins, then the nearest center, then the lowest id. It is
// the shared lookup for later slices (quotes, bookings, FIXED spots); it does
// no authorization of its own.
func ZoneAt(database *gorm.DB, cpoID uuid.UUID, latitude, longitude float64) (uuid.UUID, float64, bool, error) {
	var rows []zoneRow
	if err := database.Where("cpo_id = ? AND status = ?", cpoID, StatusActive).Find(&rows).Error; err != nil {
		return uuid.Nil, 0, false, fmt.Errorf("load active zones: %w", err)
	}
	row, distance, ok := pickZone(rows, latitude, longitude)
	return row.ID, distance, ok, nil
}

func pickZone(rows []zoneRow, latitude, longitude float64) (zoneRow, float64, bool) {
	type candidate struct {
		row      zoneRow
		distance float64
	}
	covering := make([]candidate, 0, len(rows))
	for _, row := range rows {
		distance := DistanceKM(latitude, longitude, row.CenterLatitude, row.CenterLongitude)
		if distance*1000 <= float64(row.RadiusMeters) {
			covering = append(covering, candidate{row: row, distance: distance})
		}
	}
	if len(covering) == 0 {
		return zoneRow{}, 0, false
	}
	sort.Slice(covering, func(i, j int) bool {
		a, b := covering[i], covering[j]
		if a.row.RadiusMeters != b.row.RadiusMeters {
			return a.row.RadiusMeters < b.row.RadiusMeters
		}
		if a.distance != b.distance {
			return a.distance < b.distance
		}
		return a.row.ID.String() < b.row.ID.String()
	})
	return covering[0].row, covering[0].distance, true
}

// LookupZone tells staff which ACTIVE Zone covers a point
// (cow.system.settings.read). It is the same rule as ZoneAt.
func (service *Service) LookupZone(ctx context.Context, principal auth.Principal, latitude, longitude *float64) (ZoneLookup, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowSystemSettingsRead)
	if err != nil {
		return ZoneLookup{}, err
	}
	if latitude == nil || longitude == nil || !validFloat(*latitude) || !validFloat(*longitude) ||
		*latitude < -90 || *latitude > 90 || *longitude < -180 || *longitude > 180 {
		return ZoneLookup{}, apiError(http.StatusBadRequest, "invalid_point", "latitude must be -90 to 90 and longitude -180 to 180.")
	}
	database := service.database.WithContext(ctx)
	zoneID, distance, ok, err := ZoneAt(database, cpoID, *latitude, *longitude)
	if err != nil || !ok {
		return ZoneLookup{Covered: false}, err
	}
	view, err := service.zoneView(database, cpoID, zoneID)
	if err != nil {
		return ZoneLookup{}, err
	}
	distance = roundTo(distance, 3)
	return ZoneLookup{Covered: true, Zone: &view, DistanceKM: &distance}, nil
}
