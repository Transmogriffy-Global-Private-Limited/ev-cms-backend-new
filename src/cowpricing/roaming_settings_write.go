package cowpricing

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Office read and write of the ROAMING settings (cow_roaming_settings,
// 3b Stop C). Same permissions as the Roaming policy beside them:
// cow.system.settings.read to read, cow.system.settings.manage to change.
// A request replaces the whole row of its level; a null (or absent) value
// means "not set here": a Zone then uses the CPO-wide value and that the code
// default. Every write keeps a version row and an audit row.

const auditRoamingSettings = "cow_roaming_settings"

// Where an effective value came from.
const (
	SettingsSourceZone    = "ZONE"
	SettingsSourceCPO     = "CPO"
	SettingsSourceDefault = "DEFAULT"
)

var (
	errSettingsNotFound = apiError(http.StatusNotFound, "roaming_settings_not_found", "No ROAMING settings row was found.")
	errSettingsVersion  = apiError(http.StatusConflict, "roaming_settings_version_conflict", "The ROAMING settings changed; read them again before retrying.")
)

// RoamingSettingsValues are the values of one settings level; null = not
// set at this level. The ranges are the table's checks.
type RoamingSettingsValues struct {
	LossPercent                 *decimal.Decimal `json:"loss_percent" gorm:"column:loss_percent"`
	SpareFloorWh                *int64           `json:"spare_floor_wh" gorm:"column:spare_floor_wh"`
	MinimumChargeCheck          *bool            `json:"minimum_charge_check" gorm:"column:minimum_charge_check"`
	MinimumChargeMarginPercent  *decimal.Decimal `json:"minimum_charge_margin_percent" gorm:"column:minimum_charge_margin_percent"`
	OfferSeconds                *int             `json:"offer_seconds" gorm:"column:offer_seconds"`
	GPSIntervalSeconds          *int             `json:"gps_interval_seconds" gorm:"column:gps_interval_seconds"`
	GPSStaleSeconds             *int             `json:"gps_stale_seconds" gorm:"column:gps_stale_seconds"`
	ShiftStartBatteryPercent    *int             `json:"shift_start_battery_percent" gorm:"column:shift_start_battery_percent"`
	SameAnswerSeconds           *int             `json:"same_answer_seconds" gorm:"column:same_answer_seconds"`
	CustomerLookups             *int             `json:"customer_lookups" gorm:"column:customer_lookups"`
	CustomerLookupWindowMinutes *int             `json:"customer_lookup_window_minutes" gorm:"column:customer_lookup_window_minutes"`
	MultiOfferMaxVans           *int             `json:"multi_offer_max_vans" gorm:"column:multi_offer_max_vans"`
	ChargersCanGoOffline        *bool            `json:"chargers_can_go_offline" gorm:"column:chargers_can_go_offline"`
	ChargerCheckMinutes         *int             `json:"charger_check_minutes" gorm:"column:charger_check_minutes"`
}

// RoamingSettingsRequest replaces one level. expected_version is required
// to replace an existing row and ignored when the first row is made.
type RoamingSettingsRequest struct {
	ExpectedVersion *int64 `json:"expected_version,omitempty"`
	RoamingSettingsValues
}

// RoamingSettingsRowView is one stored level.
type RoamingSettingsRowView struct {
	ID     uuid.UUID  `json:"id"`
	Scope  string     `json:"scope"`
	ZoneID *uuid.UUID `json:"zone_id"`
	RoamingSettingsValues
	Version         int64     `json:"version"`
	CreatedByUserID uuid.UUID `json:"created_by_user_id"`
	UpdatedByUserID uuid.UUID `json:"updated_by_user_id"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// EffectiveSetting is one value that applies and where it came from.
type EffectiveSetting struct {
	Value  any    `json:"value"`
	Source string `json:"source"`
}

// RoamingSettingsView is a level with what applies: for the CPO-wide level
// Zone is nil; for a Zone, Override is the Zone row.
type RoamingSettingsView struct {
	ZoneID     *uuid.UUID                  `json:"zone_id"`
	Override   *RoamingSettingsRowView     `json:"override"`
	CPODefault *RoamingSettingsRowView     `json:"cpo_default"`
	Effective  map[string]EffectiveSetting `json:"effective"`
}

// RoamingSettingsVersionView is one kept version of a settings row.
type RoamingSettingsVersionView struct {
	Version         int64        `json:"version"`
	ZoneID          *uuid.UUID   `json:"zone_id"`
	Values          models.JSONB `json:"values"`
	ChangedByUserID uuid.UUID    `json:"changed_by_user_id"`
	ChangedAt       time.Time    `json:"changed_at"`
}

type RoamingSettingsVersionPage struct {
	Items      []RoamingSettingsVersionView `json:"items"`
	NextCursor *string                      `json:"next_cursor"`
}

type settingsHeadRow struct {
	ID     uuid.UUID  `gorm:"column:id;primaryKey"`
	CPOID  uuid.UUID  `gorm:"column:cpo_id"`
	ZoneID *uuid.UUID `gorm:"column:zone_id"`
	RoamingSettingsValues
	Version         int64     `gorm:"column:version"`
	CreatedByUserID uuid.UUID `gorm:"column:created_by_user_id"`
	UpdatedByUserID uuid.UUID `gorm:"column:updated_by_user_id"`
	CreatedAt       time.Time `gorm:"column:created_at"`
	UpdatedAt       time.Time `gorm:"column:updated_at"`
}

func (settingsHeadRow) TableName() string { return "cow_roaming_settings" }

type settingsVersionRow struct {
	SettingsID      uuid.UUID    `gorm:"column:settings_id;primaryKey"`
	Version         int64        `gorm:"column:version;primaryKey"`
	CPOID           uuid.UUID    `gorm:"column:cpo_id"`
	ZoneID          *uuid.UUID   `gorm:"column:zone_id"`
	ValuesSnapshot  models.JSONB `gorm:"column:values_snapshot;type:jsonb"`
	ChangedByUserID uuid.UUID    `gorm:"column:changed_by_user_id"`
	ChangedAt       time.Time    `gorm:"column:changed_at"`
}

func (settingsVersionRow) TableName() string { return "cow_roaming_setting_versions" }

func rangeError(field, rangeText string) error {
	return apiError(http.StatusBadRequest, "invalid_roaming_settings", field+" must be null or "+rangeText+".")
}

func intIn(value *int, low, high int) bool { return value == nil || (*value >= low && *value <= high) }

func percentIn(value *decimal.Decimal, high int64) bool {
	return value == nil || (!value.IsNegative() && !value.GreaterThan(decimal.NewFromInt(high)) && value.Exponent() >= -2)
}

// validateSettings checks each value against its table range.
func validateSettings(values RoamingSettingsValues) error {
	switch {
	case !percentIn(values.LossPercent, 30):
		return rangeError("loss_percent", "0 to 30 with at most 2 decimals")
	case values.SpareFloorWh != nil && (*values.SpareFloorWh < 0 || *values.SpareFloorWh > 500000):
		return rangeError("spare_floor_wh", "0 to 500000")
	case !percentIn(values.MinimumChargeMarginPercent, 100):
		return rangeError("minimum_charge_margin_percent", "0 to 100 with at most 2 decimals")
	case !intIn(values.OfferSeconds, 30, 600):
		return rangeError("offer_seconds", "30 to 600")
	case !intIn(values.GPSIntervalSeconds, 15, 600):
		return rangeError("gps_interval_seconds", "15 to 600")
	case !intIn(values.GPSStaleSeconds, 60, 3600):
		return rangeError("gps_stale_seconds", "60 to 3600")
	case !intIn(values.ShiftStartBatteryPercent, 0, 100):
		return rangeError("shift_start_battery_percent", "0 to 100")
	case !intIn(values.SameAnswerSeconds, 10, 300):
		return rangeError("same_answer_seconds", "10 to 300")
	case !intIn(values.CustomerLookups, 1, 100):
		return rangeError("customer_lookups", "1 to 100")
	case !intIn(values.CustomerLookupWindowMinutes, 1, 60):
		return rangeError("customer_lookup_window_minutes", "1 to 60")
	case !intIn(values.MultiOfferMaxVans, 1, 10):
		return rangeError("multi_offer_max_vans", "1 to 10")
	case !intIn(values.ChargerCheckMinutes, 5, 30):
		return rangeError("charger_check_minutes", "5 to 30")
	}
	return nil
}

func settingsSnapshot(values RoamingSettingsValues) models.JSONB {
	text := func(value *decimal.Decimal) any {
		if value == nil {
			return nil
		}
		return value.StringFixed(2)
	}
	plain := func(value any, isNil bool) any {
		if isNil {
			return nil
		}
		return value
	}
	return models.JSONB{
		"loss_percent":                   text(values.LossPercent),
		"spare_floor_wh":                 plain(deref(values.SpareFloorWh), values.SpareFloorWh == nil),
		"minimum_charge_check":           plain(deref(values.MinimumChargeCheck), values.MinimumChargeCheck == nil),
		"minimum_charge_margin_percent":  text(values.MinimumChargeMarginPercent),
		"offer_seconds":                  plain(deref(values.OfferSeconds), values.OfferSeconds == nil),
		"gps_interval_seconds":           plain(deref(values.GPSIntervalSeconds), values.GPSIntervalSeconds == nil),
		"gps_stale_seconds":              plain(deref(values.GPSStaleSeconds), values.GPSStaleSeconds == nil),
		"shift_start_battery_percent":    plain(deref(values.ShiftStartBatteryPercent), values.ShiftStartBatteryPercent == nil),
		"same_answer_seconds":            plain(deref(values.SameAnswerSeconds), values.SameAnswerSeconds == nil),
		"customer_lookups":               plain(deref(values.CustomerLookups), values.CustomerLookups == nil),
		"customer_lookup_window_minutes": plain(deref(values.CustomerLookupWindowMinutes), values.CustomerLookupWindowMinutes == nil),
		"multi_offer_max_vans":           plain(deref(values.MultiOfferMaxVans), values.MultiOfferMaxVans == nil),
		"chargers_can_go_offline":        plain(deref(values.ChargersCanGoOffline), values.ChargersCanGoOffline == nil),
		"charger_check_minutes":          plain(deref(values.ChargerCheckMinutes), values.ChargerCheckMinutes == nil),
	}
}

func deref[T any](value *T) T {
	var zero T
	if value == nil {
		return zero
	}
	return *value
}

func roundPercent(value *decimal.Decimal) *decimal.Decimal {
	if value == nil {
		return nil
	}
	rounded := value.Round(2)
	return &rounded
}

func findSettings(tx *gorm.DB, cpoID uuid.UUID, zoneID *uuid.UUID, lock bool) (settingsHeadRow, bool, error) {
	query := tx.Where("cpo_id = ?", cpoID)
	if zoneID == nil {
		query = query.Where("zone_id IS NULL")
	} else {
		query = query.Where("zone_id = ?", *zoneID)
	}
	if lock {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var rows []settingsHeadRow
	if err := query.Limit(1).Find(&rows).Error; err != nil {
		return settingsHeadRow{}, false, fmt.Errorf("load roaming settings: %w", err)
	}
	if len(rows) != 1 {
		return settingsHeadRow{}, false, nil
	}
	return rows[0], true, nil
}

func settingsRowView(row settingsHeadRow) *RoamingSettingsRowView {
	scope := PolicyScopeCPO
	if row.ZoneID != nil {
		scope = PolicyScopeZone
	}
	return &RoamingSettingsRowView{ID: row.ID, Scope: scope, ZoneID: row.ZoneID, RoamingSettingsValues: row.RoamingSettingsValues,
		Version: row.Version, CreatedByUserID: row.CreatedByUserID, UpdatedByUserID: row.UpdatedByUserID,
		CreatedAt: row.CreatedAt.UTC(), UpdatedAt: row.UpdatedAt.UTC()}
}

// effectiveSettings lays the Zone row over the CPO-wide row over the code
// defaults, naming where each value came from.
func effectiveSettings(base, zone *RoamingSettingsRowView) map[string]EffectiveSetting {
	defaults := DefaultRoamingSettings()
	effective := map[string]EffectiveSetting{
		"loss_percent":                   {defaults.LossPercent.StringFixed(2), SettingsSourceDefault},
		"spare_floor_wh":                 {defaults.SpareFloorWh, SettingsSourceDefault},
		"minimum_charge_check":           {defaults.MinimumChargeCheck, SettingsSourceDefault},
		"minimum_charge_margin_percent":  {defaults.MinimumChargeMarginPercent.StringFixed(2), SettingsSourceDefault},
		"offer_seconds":                  {defaults.OfferSeconds, SettingsSourceDefault},
		"gps_interval_seconds":           {defaults.GPSIntervalSeconds, SettingsSourceDefault},
		"gps_stale_seconds":              {defaults.GPSStaleSeconds, SettingsSourceDefault},
		"shift_start_battery_percent":    {defaults.ShiftStartBatteryPercent, SettingsSourceDefault},
		"same_answer_seconds":            {defaults.SameAnswerSeconds, SettingsSourceDefault},
		"customer_lookups":               {defaults.CustomerLookups, SettingsSourceDefault},
		"customer_lookup_window_minutes": {defaults.CustomerLookupWindowMinutes, SettingsSourceDefault},
		"multi_offer_max_vans":           {defaults.MultiOfferMaxVans, SettingsSourceDefault},
		"chargers_can_go_offline":        {defaults.ChargersCanGoOffline, SettingsSourceDefault},
		"charger_check_minutes":          {defaults.ChargerCheckMinutes, SettingsSourceDefault},
	}
	for _, level := range []struct {
		row    *RoamingSettingsRowView
		source string
	}{{base, SettingsSourceCPO}, {zone, SettingsSourceZone}} {
		if level.row == nil {
			continue
		}
		for key, value := range settingsSnapshot(level.row.RoamingSettingsValues) {
			if value != nil {
				effective[key] = EffectiveSetting{Value: value, Source: level.source}
			}
		}
	}
	return effective
}

func (service *Service) settingsView(database *gorm.DB, cpoID uuid.UUID, zoneID *uuid.UUID) (RoamingSettingsView, error) {
	view := RoamingSettingsView{ZoneID: zoneID}
	base, ok, err := findSettings(database, cpoID, nil, false)
	if err != nil {
		return view, err
	}
	if ok {
		view.CPODefault = settingsRowView(base)
	}
	if zoneID != nil {
		row, ok, err := findSettings(database, cpoID, zoneID, false)
		if err != nil {
			return view, err
		}
		if ok {
			view.Override = settingsRowView(row)
		}
	}
	view.Effective = effectiveSettings(view.CPODefault, view.Override)
	return view, nil
}

// GetCPORoamingSettings shows the CPO-wide ROAMING settings row (null before
// the first save) and the values that apply where no Zone row overrides
// them (cow.system.settings.read).
func (service *Service) GetCPORoamingSettings(ctx context.Context, principal auth.Principal) (RoamingSettingsView, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowSystemSettingsRead)
	if err != nil {
		return RoamingSettingsView{}, err
	}
	return service.settingsView(service.database.WithContext(ctx), cpoID, nil)
}

// GetZoneRoamingSettings shows a Zone's override row, the CPO-wide row and
// the values that apply in the Zone (cow.system.settings.read).
func (service *Service) GetZoneRoamingSettings(ctx context.Context, principal auth.Principal, zoneID uuid.UUID) (RoamingSettingsView, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowSystemSettingsRead)
	if err != nil {
		return RoamingSettingsView{}, err
	}
	database := service.database.WithContext(ctx)
	if _, err := loadZone(database, cpoID, zoneID); err != nil {
		return RoamingSettingsView{}, err
	}
	return service.settingsView(database, cpoID, &zoneID)
}

// PutCPORoamingSettings creates or replaces the CPO-wide ROAMING settings
// (cow.system.settings.manage).
func (service *Service) PutCPORoamingSettings(ctx context.Context, principal auth.Principal, request RoamingSettingsRequest) (RoamingSettingsView, error) {
	return service.putSettings(ctx, principal, nil, request)
}

// PutZoneRoamingSettings creates or replaces a Zone's ROAMING settings
// override (cow.system.settings.manage). All values null keeps the row and
// makes the Zone follow the CPO-wide values.
func (service *Service) PutZoneRoamingSettings(ctx context.Context, principal auth.Principal, zoneID uuid.UUID, request RoamingSettingsRequest) (RoamingSettingsView, error) {
	return service.putSettings(ctx, principal, &zoneID, request)
}

func (service *Service) putSettings(ctx context.Context, principal auth.Principal, zoneID *uuid.UUID, request RoamingSettingsRequest) (RoamingSettingsView, error) {
	ctx = requireContext(ctx)
	if err := validateSettings(request.RoamingSettingsValues); err != nil {
		return RoamingSettingsView{}, err
	}
	values := request.RoamingSettingsValues
	values.LossPercent, values.MinimumChargeMarginPercent = roundPercent(values.LossPercent), roundPercent(values.MinimumChargeMarginPercent)
	var cpoID uuid.UUID
	err := service.write(ctx, principal, cpopermissions.CowSystemSettingsManage, func(tx *gorm.DB, writeCPO uuid.UUID, now time.Time) error {
		cpoID = writeCPO
		if zoneID != nil {
			if _, err := lockZoneShare(tx, cpoID, *zoneID); err != nil {
				return err
			}
		}
		row, exists, err := findSettings(tx, cpoID, zoneID, true)
		if err != nil {
			return err
		}
		previous := int64(0)
		action := "COW_ROAMING_SETTINGS_CREATED"
		if exists {
			expected, err := expectedVersion(request.ExpectedVersion)
			if err != nil {
				return err
			}
			if row.Version != expected {
				return errSettingsVersion
			}
			previous = row.Version
			if row.Version, err = nextVersion(row.Version); err != nil {
				return err
			}
			action = "COW_ROAMING_SETTINGS_UPDATED"
		} else {
			row = settingsHeadRow{ID: uuid.New(), CPOID: cpoID, ZoneID: zoneID, Version: 1, CreatedByUserID: principal.UserID, CreatedAt: now}
		}
		row.RoamingSettingsValues = values
		row.UpdatedByUserID, row.UpdatedAt = principal.UserID, now
		if previous == 0 {
			if err := tx.Create(&row).Error; err != nil {
				if code, constraint := pgConstraint(err); code == "23505" &&
					(constraint == "uq_cow_roaming_settings_cpo_default" || constraint == "uq_cow_roaming_settings_zone") {
					return errSettingsVersion
				}
				return fmt.Errorf("write roaming settings: %w", err)
			}
		} else {
			result := tx.Model(&settingsHeadRow{}).Where("cpo_id = ? AND id = ? AND version = ?", cpoID, row.ID, previous).Updates(map[string]any{
				"loss_percent": values.LossPercent, "spare_floor_wh": values.SpareFloorWh, "minimum_charge_check": values.MinimumChargeCheck,
				"minimum_charge_margin_percent": values.MinimumChargeMarginPercent, "offer_seconds": values.OfferSeconds,
				"gps_interval_seconds": values.GPSIntervalSeconds, "gps_stale_seconds": values.GPSStaleSeconds,
				"shift_start_battery_percent": values.ShiftStartBatteryPercent, "same_answer_seconds": values.SameAnswerSeconds,
				"customer_lookups": values.CustomerLookups, "customer_lookup_window_minutes": values.CustomerLookupWindowMinutes,
				"multi_offer_max_vans": values.MultiOfferMaxVans, "chargers_can_go_offline": values.ChargersCanGoOffline,
				"charger_check_minutes": values.ChargerCheckMinutes, "version": row.Version,
				"updated_by_user_id": principal.UserID, "updated_at": now,
			})
			if result.Error != nil {
				return fmt.Errorf("write roaming settings: %w", result.Error)
			}
			if result.RowsAffected != 1 {
				return errSettingsVersion
			}
		}
		snapshot := settingsSnapshot(values)
		if err := tx.Create(&settingsVersionRow{SettingsID: row.ID, Version: row.Version, CPOID: cpoID, ZoneID: zoneID,
			ValuesSnapshot: snapshot, ChangedByUserID: principal.UserID, ChangedAt: now}).Error; err != nil {
			return fmt.Errorf("write roaming settings version: %w", err)
		}
		details := models.JSONB{"version": row.Version, "values": snapshot}
		if zoneID != nil {
			details["zone_id"] = zoneID.String()
		}
		return writeAudit(tx, cpoID, principal.UserID, action, auditRoamingSettings, row.ID, details, now)
	})
	if err != nil {
		return RoamingSettingsView{}, err
	}
	return service.settingsView(service.database.WithContext(ctx), cpoID, zoneID)
}

// ListRoamingSettingsVersions pages one settings row's kept versions,
// newest first (cow.system.settings.read).
func (service *Service) ListRoamingSettingsVersions(ctx context.Context, principal auth.Principal, settingsID uuid.UUID, limit int, cursor string) (RoamingSettingsVersionPage, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowSystemSettingsRead)
	if err != nil {
		return RoamingSettingsVersionPage{}, err
	}
	size, err := pageLimit(limit)
	if err != nil {
		return RoamingSettingsVersionPage{}, err
	}
	before, hasCursor, err := decodeVersionCursor(cursor)
	if err != nil {
		return RoamingSettingsVersionPage{}, err
	}
	database := service.database.WithContext(ctx)
	var count int64
	if err := database.Model(&settingsHeadRow{}).Where("cpo_id = ? AND id = ?", cpoID, settingsID).Count(&count).Error; err != nil {
		return RoamingSettingsVersionPage{}, fmt.Errorf("load roaming settings: %w", err)
	}
	if count != 1 {
		return RoamingSettingsVersionPage{}, errSettingsNotFound
	}
	query := database.Where("cpo_id = ? AND settings_id = ?", cpoID, settingsID)
	if hasCursor {
		query = query.Where("version < ?", before)
	}
	var rows []settingsVersionRow
	if err := query.Order("version DESC").Limit(size + 1).Find(&rows).Error; err != nil {
		return RoamingSettingsVersionPage{}, fmt.Errorf("list roaming settings versions: %w", err)
	}
	page := RoamingSettingsVersionPage{Items: make([]RoamingSettingsVersionView, 0, len(rows))}
	if len(rows) > size {
		rows = rows[:size]
		page.NextCursor = encodeVersionCursor(rows[size-1].Version)
	}
	for _, row := range rows {
		page.Items = append(page.Items, RoamingSettingsVersionView{Version: row.Version, ZoneID: row.ZoneID, Values: row.ValuesSnapshot,
			ChangedByUserID: row.ChangedByUserID, ChangedAt: row.ChangedAt.UTC()})
	}
	return page, nil
}
