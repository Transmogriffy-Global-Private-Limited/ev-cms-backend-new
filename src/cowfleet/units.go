package cowfleet

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowpricing"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	auditUnit         = "cow_unit"
	maxBatteryKWH     = 2000
	UnitChangeCreated = "CREATED"
	UnitChangeUpdated = "UPDATED"
	UnitChangeStatus  = "STATUS_CHANGED"
	UnitChangeZone    = "ZONE_ASSIGNED"
	UnitChangeUnzone  = "ZONE_UNASSIGNED"
	UnitChangeRetired = "RETIRED"

	ActionUpdate         = "UPDATE"
	ActionSetActive      = "SET_ACTIVE"
	ActionSetMaintenance = "SET_MAINTENANCE"
	ActionRetire         = "RETIRE"
	ActionAssignZone     = "ASSIGN_ZONE"
	ActionUnassignZone   = "UNASSIGN_ZONE"

	// ErrCodeZoneModeNotReady (409) refuses a Zone assignment in a mode the
	// Zone cannot sell yet: no Zone price in force for it, no usable Zone GST,
	// or for ROAMING no Roaming policy.
	ErrCodeZoneModeNotReady = "zone_mode_not_ready"
)

var (
	unitCodePattern = regexp.MustCompile(`^[A-Z0-9][A-Z0-9-]{0,39}$`)

	errUnitNotFound          = apiError(http.StatusNotFound, "unit_not_found", "The unit was not found.")
	errUnitVersion           = apiError(http.StatusConflict, "unit_version_conflict", "The unit changed; read it again before retrying.")
	errUnitRetired           = apiError(http.StatusConflict, "unit_retired", "The unit is retired.")
	errUnitCodeTaken         = apiError(http.StatusConflict, "unit_code_taken", "Another live unit of this CPO already has this code.")
	errUnitNotActive         = apiError(http.StatusConflict, "unit_not_active", "Only an ACTIVE unit can be assigned to a zone.")
	errUnitNoZone            = apiError(http.StatusConflict, "unit_not_in_zone", "The unit is not assigned to a zone.")
	errUnitNoChange          = apiError(http.StatusConflict, "unit_unchanged", "The unit already has these values.")
	errZoneNotActive         = apiError(http.StatusConflict, "zone_not_active", "The zone is not ACTIVE.")
	errChargerNotFound       = apiError(http.StatusNotFound, "charger_not_found", "The charger was not found.")
	errChargerInUnit         = apiError(http.StatusConflict, "charger_in_unit", "The charger is already part of another live unit.")
	errChargerHasHub         = apiError(http.StatusConflict, "charger_has_hub", "Remove the charger from its hub before putting it in a unit.")
	errChargerDecommissioned = apiError(http.StatusConflict, "charger_decommissioned", "A decommissioned charger cannot be put in a unit.")
	errChargerHubOnly        = apiError(http.StatusConflict, "charger_hub_only", "This charger is tagged HUB_ONLY; it cannot be put in a unit.")
	errVehicleInOtherUnit    = apiError(http.StatusConflict, "vehicle_in_unit", "The vehicle is already part of another live unit.")
)

// UnitRequest is the body of create and update. Update replaces every field
// and needs expected_version; reason is optional and kept in history.
type UnitRequest struct {
	ExpectedVersion    *int64     `json:"expected_version,omitempty"`
	Code               string     `json:"code"`
	VehicleID          *uuid.UUID `json:"vehicle_id"`
	ChargerID          *uuid.UUID `json:"charger_id"`
	BatteryCapacityKWH *float64   `json:"battery_capacity_kwh"`
	Reason             string     `json:"reason,omitempty"`
}

// UnitZoneRequest assigns a Unit to a Zone (or changes its Zone or mode).
type UnitZoneRequest struct {
	ExpectedVersion *int64     `json:"expected_version"`
	ZoneID          *uuid.UUID `json:"zone_id"`
	OperatingMode   string     `json:"operating_mode"`
	Reason          string     `json:"reason,omitempty"`
}

type UnitVehicle struct {
	ID                 uuid.UUID `json:"id"`
	RegistrationNumber string    `json:"registration_number"`
	Make               string    `json:"make"`
	Model              string    `json:"model"`
	Status             string    `json:"status"`
	InsuranceExpired   bool      `json:"insurance_expired"`
	FitnessExpired     bool      `json:"fitness_expired"`
}

type ChargerConnector struct {
	ConnectorNumber int    `json:"connector_number"`
	ConnectorType   string `json:"connector_type"`
	Status          string `json:"status"`
}

// UnitCharger is the OCPP charger inside a Unit. ChargerID is the 6-character
// public id used by the existing charger APIs.
type UnitCharger struct {
	ID             uuid.UUID          `json:"id"`
	ChargerID      string             `json:"charger_id"`
	OCPPIdentity   string             `json:"ocpp_identity"`
	ChargerName    string             `json:"charger_name"`
	MaxPowerKW     float64            `json:"max_power_kw"`
	Status         string             `json:"status"`
	DeploymentMode string             `json:"deployment_mode"`
	UsageScope     string             `json:"usage_scope"`
	Connectors     []ChargerConnector `json:"connectors"`
}

type UnitZone struct {
	ID     uuid.UUID `json:"id"`
	Name   string    `json:"name"`
	Status string    `json:"status"`
}

// UnitView is one Unit. AllowedActions lists UPDATE, SET_ACTIVE,
// SET_MAINTENANCE, RETIRE, ASSIGN_ZONE and UNASSIGN_ZONE as the state allows;
// it does not look at the caller's permissions. Busy is true while the Unit's
// charger has an unfinished charging session (ADR 0018 rule 2); a busy Unit
// lists only SET_ACTIVE (from MAINTENANCE). Both are a snapshot: a write can
// still answer 409 unit_busy.
type UnitView struct {
	ID                   uuid.UUID   `json:"id"`
	Code                 string      `json:"code"`
	Status               string      `json:"status"`
	StatusReason         *string     `json:"status_reason"`
	BatteryCapacityKWH   float64     `json:"battery_capacity_kwh"`
	Vehicle              UnitVehicle `json:"vehicle"`
	Charger              UnitCharger `json:"charger"`
	Zone                 *UnitZone   `json:"zone"`
	OperatingMode        *string     `json:"operating_mode"`
	ZoneAssignedAt       *time.Time  `json:"zone_assigned_at"`
	ZoneAssignedByUserID *uuid.UUID  `json:"zone_assigned_by_user_id"`
	Version              int64       `json:"version"`
	Busy                 bool        `json:"busy"`
	AllowedActions       []string    `json:"allowed_actions"`
	CreatedByUserID      uuid.UUID   `json:"created_by_user_id"`
	// UpdatedByUserID is null when a Driver made the last change (Driver
	// mode switch); UpdatedByDriverID names that Driver. Exactly one is set.
	UpdatedByUserID   *uuid.UUID `json:"updated_by_user_id"`
	UpdatedByDriverID *uuid.UUID `json:"updated_by_driver_id"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
	RetiredAt         *time.Time `json:"retired_at"`
}

type UnitPage struct {
	Items      []UnitView `json:"items"`
	NextCursor *string    `json:"next_cursor"`
}

// UnitFilter: statuses (ACTIVE, MAINTENANCE, RETIRED; default all), zone_id,
// in_zone (true or false), operating_mode (FIXED, ROAMING), q (code or van
// registration).
type UnitFilter struct {
	Statuses      []string
	ZoneID        *uuid.UUID
	InZone        *bool
	OperatingMode string
	Query         string
	Limit         int
	Cursor        string
}

type UnitHistoryView struct {
	Version            int64      `json:"version"`
	Change             string     `json:"change"`
	Code               string     `json:"code"`
	VehicleID          uuid.UUID  `json:"vehicle_id"`
	ChargerID          uuid.UUID  `json:"charger_id"`
	BatteryCapacityKWH float64    `json:"battery_capacity_kwh"`
	Status             string     `json:"status"`
	ZoneID             *uuid.UUID `json:"zone_id"`
	OperatingMode      *string    `json:"operating_mode"`
	Reason             *string    `json:"reason"`
	// ChangedByUserID is null on a Driver row (change MODE_CHANGED);
	// ChangedByDriverID names that Driver. Exactly one is set.
	ChangedByUserID   *uuid.UUID `json:"changed_by_user_id"`
	ChangedByDriverID *uuid.UUID `json:"changed_by_driver_id"`
	ChangedAt         time.Time  `json:"changed_at"`
}

type UnitHistoryPage struct {
	Items      []UnitHistoryView `json:"items"`
	NextCursor *string           `json:"next_cursor"`
}

// PairableChargerUnit summarizes the live CoW Unit, its assigned service Zone
// (when assigned), and full vehicle details a charger is currently paired into.
type PairableChargerUnit struct {
	ID            uuid.UUID   `json:"id"`
	Code          string      `json:"code"`
	Status        string      `json:"status"`
	OperatingMode *string     `json:"operating_mode"`
	Zone          *UnitZone   `json:"zone"`
	Vehicle       UnitVehicle `json:"vehicle"`
}

// PairableChargerFilter narrows ListPairableChargersWithFilter.
type PairableChargerFilter struct {
	Query         string
	IncludePaired bool
	Limit         int
	Cursor        string
	onlyPaired    bool
}

// PairableCharger is a charger that can go into a Unit: no hub, not
// DECOMMISSIONED and not in a live Unit.
type PairableCharger struct {
	UnitCharger
	InUnit    bool                 `json:"in_unit"`
	Unit      *PairableChargerUnit `json:"unit"`
	UpdatedAt time.Time            `json:"updated_at"`
}

type PairableChargerPage struct {
	Items      []PairableCharger `json:"items"`
	NextCursor *string           `json:"next_cursor"`
}

type unitRow struct {
	ID                   uuid.UUID  `gorm:"column:id;type:uuid;primaryKey"`
	CPOID                uuid.UUID  `gorm:"column:cpo_id;type:uuid"`
	Code                 string     `gorm:"column:code"`
	VehicleID            uuid.UUID  `gorm:"column:vehicle_id;type:uuid"`
	ChargerID            uuid.UUID  `gorm:"column:charger_id;type:uuid"`
	BatteryCapacityKWH   float64    `gorm:"column:battery_capacity_kwh"`
	Status               string     `gorm:"column:status"`
	StatusReason         *string    `gorm:"column:status_reason"`
	ZoneID               *uuid.UUID `gorm:"column:zone_id;type:uuid"`
	OperatingMode        *string    `gorm:"column:operating_mode"`
	ZoneAssignedAt       *time.Time `gorm:"column:zone_assigned_at"`
	ZoneAssignedByUserID *uuid.UUID `gorm:"column:zone_assigned_by_user_id;type:uuid"`
	Version              int64      `gorm:"column:version"`
	CreatedByUserID      uuid.UUID  `gorm:"column:created_by_user_id;type:uuid"`
	UpdatedByUserID      *uuid.UUID `gorm:"column:updated_by_user_id;type:uuid"`
	UpdatedByDriverID    *uuid.UUID `gorm:"column:updated_by_driver_id;type:uuid"`
	CreatedAt            time.Time  `gorm:"column:created_at"`
	UpdatedAt            time.Time  `gorm:"column:updated_at"`
	RetiredAt            *time.Time `gorm:"column:retired_at"`
}

func (unitRow) TableName() string { return "cow_units" }

type unitHistoryRow struct {
	UnitID             uuid.UUID  `gorm:"column:unit_id;type:uuid;primaryKey"`
	Version            int64      `gorm:"column:version;primaryKey"`
	CPOID              uuid.UUID  `gorm:"column:cpo_id;type:uuid"`
	Change             string     `gorm:"column:change"`
	Code               string     `gorm:"column:code"`
	VehicleID          uuid.UUID  `gorm:"column:vehicle_id;type:uuid"`
	ChargerID          uuid.UUID  `gorm:"column:charger_id;type:uuid"`
	BatteryCapacityKWH float64    `gorm:"column:battery_capacity_kwh"`
	Status             string     `gorm:"column:status"`
	ZoneID             *uuid.UUID `gorm:"column:zone_id;type:uuid"`
	OperatingMode      *string    `gorm:"column:operating_mode"`
	Reason             *string    `gorm:"column:reason"`
	ChangedByUserID    *uuid.UUID `gorm:"column:changed_by_user_id;type:uuid"`
	ChangedByDriverID  *uuid.UUID `gorm:"column:changed_by_driver_id;type:uuid"`
	ChangedAt          time.Time  `gorm:"column:changed_at"`
}

func (unitHistoryRow) TableName() string { return "cow_unit_history" }

type chargerRow struct {
	ID                 uuid.UUID  `gorm:"column:id"`
	ChargerID          string     `gorm:"column:charger_id"`
	OCPPIdentity       string     `gorm:"column:ocpp_identity"`
	ChargerName        string     `gorm:"column:charger_name"`
	MaxPowerKW         float64    `gorm:"column:max_power_kw"`
	Status             string     `gorm:"column:status"`
	DeploymentMode     string     `gorm:"column:deployment_mode"`
	UsageScope         string     `gorm:"column:usage_scope"`
	HubID              *uuid.UUID `gorm:"column:hub_id"`
	CustomerVisibility bool       `gorm:"column:customer_visibility"`
	UpdatedAt          time.Time  `gorm:"column:updated_at"`
}

const chargerColumns = "id, charger_id, ocpp_identity, charger_name, max_power_kw, status, deployment_mode, usage_scope, hub_id, customer_visibility, updated_at"

type unitInput struct {
	code      string
	vehicleID uuid.UUID
	chargerID uuid.UUID
	battery   float64
}

// staffActor is the user id a staff write records as the Unit's actor; the
// Driver id is cleared at the same time (one actor per version).
func staffActor(principal auth.Principal) *uuid.UUID {
	actor := principal.UserID
	return &actor
}

// NormalizeUnitCode uppercases and trims: " cow-01 " becomes "COW-01".
func NormalizeUnitCode(value string) string { return strings.ToUpper(strings.TrimSpace(value)) }

func validateUnitRequest(request UnitRequest) (unitInput, error) {
	code := NormalizeUnitCode(request.Code)
	if !unitCodePattern.MatchString(code) {
		return unitInput{}, apiError(http.StatusBadRequest, "invalid_unit_code", "code must be 1 to 40 letters, digits or hyphens, starting with a letter or digit.")
	}
	if request.VehicleID == nil || *request.VehicleID == uuid.Nil {
		return unitInput{}, apiError(http.StatusBadRequest, "invalid_vehicle_id", "vehicle_id is required.")
	}
	if request.ChargerID == nil || *request.ChargerID == uuid.Nil {
		return unitInput{}, apiError(http.StatusBadRequest, "invalid_charger_id", "charger_id is required.")
	}
	battery, ok := batteryKWH(request.BatteryCapacityKWH)
	if !ok {
		return unitInput{}, apiError(http.StatusBadRequest, "invalid_battery_capacity", "battery_capacity_kwh must be above 0 and at most 2000, with at most 2 decimals.")
	}
	return unitInput{code: code, vehicleID: *request.VehicleID, chargerID: *request.ChargerID, battery: battery}, nil
}

func batteryKWH(value *float64) (float64, bool) {
	if value == nil || !validFloat(*value) || *value <= 0 || *value > maxBatteryKWH {
		return 0, false
	}
	rounded := roundTo(*value, 2)
	if math.Abs(*value-rounded) > 1e-9 || rounded <= 0 {
		return 0, false
	}
	return rounded, true
}

func mapUnitWriteError(err error) error {
	code, constraint := pgConstraint(err)
	if code == "23505" {
		switch constraint {
		case "uq_cow_units_live_code":
			return errUnitCodeTaken
		case "uq_cow_units_live_vehicle":
			return errVehicleInOtherUnit
		case "uq_cow_units_live_charger":
			return errChargerInUnit
		}
	}
	return fmt.Errorf("write unit: %w", err)
}

func lockUnit(tx *gorm.DB, cpoID, unitID uuid.UUID) (unitRow, error) {
	var rows []unitRow
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("cpo_id = ? AND id = ?", cpoID, unitID).Find(&rows).Error; err != nil {
		return unitRow{}, fmt.Errorf("lock unit: %w", err)
	}
	if len(rows) != 1 {
		return unitRow{}, errUnitNotFound
	}
	return rows[0], nil
}

func lockCharger(tx *gorm.DB, cpoID, chargerID uuid.UUID) (chargerRow, error) {
	var rows []chargerRow
	if err := tx.Raw(`SELECT `+chargerColumns+` FROM chargers WHERE cpo_id = ? AND id = ? FOR UPDATE`, cpoID, chargerID).Scan(&rows).Error; err != nil {
		return chargerRow{}, fmt.Errorf("lock charger: %w", err)
	}
	if len(rows) != 1 {
		return chargerRow{}, errChargerNotFound
	}
	return rows[0], nil
}

func otherLiveUnit(tx *gorm.DB, cpoID uuid.UUID, column string, id, unitID uuid.UUID) (bool, error) {
	var count int64
	if err := tx.Raw(`SELECT count(*) FROM cow_units WHERE cpo_id = ? AND `+column+` = ? AND status <> 'RETIRED' AND id <> ?`, cpoID, id, unitID).
		Scan(&count).Error; err != nil {
		return false, fmt.Errorf("check live units: %w", err)
	}
	return count > 0, nil
}

// claimVehicle checks a van can be in the Unit (vehicles are claimed through
// the live-unit unique index; there is nothing to flag on the van).
func claimVehicle(tx *gorm.DB, cpoID, vehicleID, unitID uuid.UUID) error {
	vehicle, err := lockVehicle(tx, cpoID, vehicleID)
	if err != nil {
		return err
	}
	if vehicle.Status == StatusRetired {
		return errVehicleRetired
	}
	taken, err := otherLiveUnit(tx, cpoID, "vehicle_id", vehicleID, unitID)
	if err != nil {
		return err
	}
	if taken {
		return errVehicleInOtherUnit
	}
	return nil
}

// claimCharger checks a charger can be in the Unit and marks it MOBILE.
func claimCharger(tx *gorm.DB, cpoID, chargerID, unitID uuid.UUID, now time.Time) error {
	charger, err := lockCharger(tx, cpoID, chargerID)
	if err != nil {
		return err
	}
	if charger.HubID != nil {
		return errChargerHasHub
	}
	if charger.Status == string(constants.ChargerStatusDecommissioned) {
		return errChargerDecommissioned
	}
	if charger.UsageScope == constants.ChargerUsageHubOnly {
		return errChargerHubOnly
	}
	taken, err := otherLiveUnit(tx, cpoID, "charger_id", chargerID, unitID)
	if err != nil {
		return err
	}
	if taken {
		return errChargerInUnit
	}
	if charger.DeploymentMode == DeploymentMobile {
		return nil
	}
	return setDeploymentMode(tx, cpoID, chargerID, DeploymentMobile, now)
}

// setDeploymentMode moves a charger between FIXED and MOBILE. A MOBILE
// charger may be ACTIVE without a hub (CoW Fixed charging); when it returns
// to FIXED with no hub it is switched to INACTIVE, because a hubless FIXED
// charger may never be ACTIVE (chargers_active_requires_hub).
func setDeploymentMode(tx *gorm.DB, cpoID, chargerID uuid.UUID, mode string, now time.Time) error {
	result := tx.Exec(`UPDATE chargers SET deployment_mode = ?, updated_at = ?,
        status = CASE WHEN ? = ? AND hub_id IS NULL AND status = ? THEN ? ELSE status END
        WHERE cpo_id = ? AND id = ?`,
		mode, now, mode, DeploymentFixed, string(constants.ChargerStatusActive), string(constants.ChargerStatusInactive), cpoID, chargerID)
	if result.Error != nil {
		code, _ := pgConstraint(result.Error)
		if code == "23514" {
			return errChargerHasHub
		}
		return fmt.Errorf("set charger deployment mode: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return errChargerNotFound
	}
	return nil
}

// saveUnit writes the head row (compare-and-swap on previous version, or
// insert when previous is 0) and its history row.
func saveUnit(tx *gorm.DB, row unitRow, previous int64, change string, reason *string) error {
	if previous == 0 {
		if err := tx.Create(&row).Error; err != nil {
			return mapUnitWriteError(err)
		}
	} else {
		result := tx.Model(&unitRow{}).Where("cpo_id = ? AND id = ? AND version = ?", row.CPOID, row.ID, previous).
			Select("code", "vehicle_id", "charger_id", "battery_capacity_kwh", "status", "status_reason", "zone_id", "operating_mode",
				"zone_assigned_at", "zone_assigned_by_user_id", "version", "updated_by_user_id", "updated_by_driver_id", "updated_at", "retired_at").Updates(&row)
		if result.Error != nil {
			return mapUnitWriteError(result.Error)
		}
		if result.RowsAffected != 1 {
			return errUnitVersion
		}
	}
	history := unitHistoryRow{
		UnitID: row.ID, Version: row.Version, CPOID: row.CPOID, Change: change, Code: row.Code, VehicleID: row.VehicleID,
		ChargerID: row.ChargerID, BatteryCapacityKWH: row.BatteryCapacityKWH, Status: row.Status, ZoneID: row.ZoneID,
		OperatingMode: row.OperatingMode, Reason: reason, ChangedByUserID: row.UpdatedByUserID, ChangedByDriverID: row.UpdatedByDriverID, ChangedAt: row.UpdatedAt,
	}
	if err := tx.Create(&history).Error; err != nil {
		return fmt.Errorf("write unit history: %w", err)
	}
	return nil
}

func unitAuditDetails(row unitRow) models.JSONB {
	details := models.JSONB{
		"unit_version": row.Version, "code": row.Code, "vehicle_id": row.VehicleID.String(), "charger_id": row.ChargerID.String(),
		"battery_capacity_kwh": row.BatteryCapacityKWH, "status": row.Status, "zone_id": nil, "operating_mode": row.OperatingMode,
	}
	if row.ZoneID != nil {
		details["zone_id"] = row.ZoneID.String()
	}
	return details
}

// unitActions lists the actions the Unit's state allows. While busy only
// MAINTENANCE -> ACTIVE stays; every other action answers 409 unit_busy.
func unitActions(row unitRow, busy bool) []string {
	if busy {
		if row.Status == StatusMaintenance {
			return []string{ActionSetActive}
		}
		return []string{}
	}
	switch row.Status {
	case StatusActive:
		actions := []string{ActionUpdate, ActionSetMaintenance, ActionRetire, ActionAssignZone}
		if row.ZoneID != nil {
			actions = append(actions, ActionUnassignZone)
		}
		return actions
	case StatusMaintenance:
		actions := []string{ActionUpdate, ActionSetActive, ActionRetire}
		if row.ZoneID != nil {
			actions = append(actions, ActionUnassignZone)
		}
		return actions
	}
	return []string{}
}

func chargerConnectors(database *gorm.DB, cpoID uuid.UUID, chargerIDs []uuid.UUID) (map[uuid.UUID][]ChargerConnector, error) {
	result := map[uuid.UUID][]ChargerConnector{}
	if len(chargerIDs) == 0 {
		return result, nil
	}
	var rows []struct {
		ChargerID       uuid.UUID `gorm:"column:charger_id"`
		ConnectorNumber int       `gorm:"column:connector_number"`
		ConnectorType   string    `gorm:"column:connector_type"`
		Status          string    `gorm:"column:status"`
	}
	if err := database.Raw(`SELECT charger_id, connector_number, connector_type, status FROM connectors
        WHERE cpo_id = ? AND charger_id IN ? ORDER BY charger_id, connector_number`, cpoID, chargerIDs).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load connectors: %w", err)
	}
	for _, row := range rows {
		result[row.ChargerID] = append(result[row.ChargerID], ChargerConnector{ConnectorNumber: row.ConnectorNumber, ConnectorType: row.ConnectorType, Status: row.Status})
	}
	return result, nil
}

func unitCharger(row chargerRow, connectors []ChargerConnector) UnitCharger {
	if connectors == nil {
		connectors = []ChargerConnector{}
	}
	return UnitCharger{ID: row.ID, ChargerID: row.ChargerID, OCPPIdentity: row.OCPPIdentity, ChargerName: row.ChargerName,
		MaxPowerKW: row.MaxPowerKW, Status: row.Status, DeploymentMode: row.DeploymentMode, UsageScope: row.UsageScope, Connectors: connectors}
}

func unitVehicle(vehicle vehicleRow, now time.Time) UnitVehicle {
	return UnitVehicle{
		ID:                 vehicle.ID,
		RegistrationNumber: vehicle.RegistrationNumber,
		Make:               vehicle.Make,
		Model:              vehicle.Model,
		Status:             vehicle.Status,
		InsuranceExpired:   expired(vehicle.InsuranceValidUntil, now),
		FitnessExpired:     expired(vehicle.FitnessValidUntil, now),
	}
}

func (service *Service) unitViews(database *gorm.DB, cpoID uuid.UUID, rows []unitRow, now time.Time) ([]UnitView, error) {
	views := make([]UnitView, 0, len(rows))
	if len(rows) == 0 {
		return views, nil
	}
	vehicleIDs, chargerIDs, zoneIDs := []uuid.UUID{}, []uuid.UUID{}, []uuid.UUID{}
	for _, row := range rows {
		vehicleIDs = append(vehicleIDs, row.VehicleID)
		chargerIDs = append(chargerIDs, row.ChargerID)
		if row.ZoneID != nil {
			zoneIDs = append(zoneIDs, *row.ZoneID)
		}
	}
	var vehicles []vehicleRow
	if err := database.Where("cpo_id = ? AND id IN ?", cpoID, vehicleIDs).Find(&vehicles).Error; err != nil {
		return nil, fmt.Errorf("load unit vehicles: %w", err)
	}
	vehicleByID := map[uuid.UUID]vehicleRow{}
	for _, vehicle := range vehicles {
		vehicleByID[vehicle.ID] = vehicle
	}
	var chargers []chargerRow
	if err := database.Raw(`SELECT `+chargerColumns+` FROM chargers WHERE cpo_id = ? AND id IN ?`, cpoID, chargerIDs).Scan(&chargers).Error; err != nil {
		return nil, fmt.Errorf("load unit chargers: %w", err)
	}
	chargerByID := map[uuid.UUID]chargerRow{}
	for _, charger := range chargers {
		chargerByID[charger.ID] = charger
	}
	connectors, err := chargerConnectors(database, cpoID, chargerIDs)
	if err != nil {
		return nil, err
	}
	busyChargers, err := busyChargerIDs(database, cpoID, chargerIDs)
	if err != nil {
		return nil, err
	}
	zoneByID := map[uuid.UUID]zoneRow{}
	if len(zoneIDs) > 0 {
		var zones []zoneRow
		if err := database.Where("cpo_id = ? AND id IN ?", cpoID, zoneIDs).Find(&zones).Error; err != nil {
			return nil, fmt.Errorf("load unit zones: %w", err)
		}
		for _, zone := range zones {
			zoneByID[zone.ID] = zone
		}
	}
	for _, row := range rows {
		vehicle := vehicleByID[row.VehicleID]
		busy := row.Status != StatusRetired && busyChargers[row.ChargerID]
		view := UnitView{
			ID: row.ID, Code: row.Code, Status: row.Status, StatusReason: row.StatusReason, BatteryCapacityKWH: row.BatteryCapacityKWH,
			Vehicle:       unitVehicle(vehicle, now),
			Charger:       unitCharger(chargerByID[row.ChargerID], connectors[row.ChargerID]),
			OperatingMode: row.OperatingMode, ZoneAssignedAt: row.ZoneAssignedAt, ZoneAssignedByUserID: row.ZoneAssignedByUserID,
			Version: row.Version, Busy: busy, AllowedActions: unitActions(row, busy), CreatedByUserID: row.CreatedByUserID, UpdatedByUserID: row.UpdatedByUserID, UpdatedByDriverID: row.UpdatedByDriverID,
			CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, RetiredAt: row.RetiredAt,
		}
		if row.ZoneID != nil {
			zone := zoneByID[*row.ZoneID]
			view.Zone = &UnitZone{ID: zone.ID, Name: zone.Name, Status: zone.Status}
		}
		views = append(views, view)
	}
	return views, nil
}

func (service *Service) unitView(database *gorm.DB, cpoID, unitID uuid.UUID, now time.Time) (UnitView, error) {
	var rows []unitRow
	if err := database.Where("cpo_id = ? AND id = ?", cpoID, unitID).Find(&rows).Error; err != nil {
		return UnitView{}, fmt.Errorf("load unit: %w", err)
	}
	if len(rows) != 1 {
		return UnitView{}, errUnitNotFound
	}
	views, err := service.unitViews(database, cpoID, rows, now)
	if err != nil {
		return UnitView{}, err
	}
	return views[0], nil
}

// ListUnits pages the CPO's Units, most recently changed first (cow.fleet.read).
func (service *Service) ListUnits(ctx context.Context, principal auth.Principal, filter UnitFilter) (UnitPage, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowFleetRead)
	if err != nil {
		return UnitPage{}, err
	}
	size, err := pageLimit(filter.Limit)
	if err != nil {
		return UnitPage{}, err
	}
	for _, status := range filter.Statuses {
		if status != StatusActive && status != StatusMaintenance && status != StatusRetired {
			return UnitPage{}, apiError(http.StatusBadRequest, "invalid_status", "status must be ACTIVE, MAINTENANCE or RETIRED.")
		}
	}
	if filter.OperatingMode != "" && filter.OperatingMode != ModeFixed && filter.OperatingMode != ModeRoaming {
		return UnitPage{}, apiError(http.StatusBadRequest, "invalid_operating_mode", "operating_mode must be FIXED or ROAMING.")
	}
	search, err := normalizeQuery(filter.Query)
	if err != nil {
		return UnitPage{}, err
	}
	at, id, hasCursor, err := decodeCursor(filter.Cursor)
	if err != nil {
		return UnitPage{}, err
	}
	database := service.database.WithContext(ctx)
	query := database.Table("cow_units u").Select("u.*").Where("u.cpo_id = ?", cpoID)
	if len(filter.Statuses) > 0 {
		query = query.Where("u.status IN ?", filter.Statuses)
	}
	if filter.ZoneID != nil {
		query = query.Where("u.zone_id = ?", *filter.ZoneID)
	}
	if filter.InZone != nil {
		if *filter.InZone {
			query = query.Where("u.zone_id IS NOT NULL")
		} else {
			query = query.Where("u.zone_id IS NULL")
		}
	}
	if filter.OperatingMode != "" {
		query = query.Where("u.operating_mode = ?", filter.OperatingMode)
	}
	if search != "" {
		query = query.Joins("JOIN cow_service_vehicles v ON v.cpo_id = u.cpo_id AND v.id = u.vehicle_id").
			Where("(lower(u.code) LIKE ? OR lower(v.registration_number) LIKE ?)", likePattern(search), likePattern(NormalizeRegistration(search)))
	}
	if hasCursor {
		query = query.Where("(u.updated_at, u.id) < (?, ?)", at, id)
	}
	var rows []unitRow
	if err := query.Order("u.updated_at DESC, u.id DESC").Limit(size + 1).Scan(&rows).Error; err != nil {
		return UnitPage{}, fmt.Errorf("list units: %w", err)
	}
	page := UnitPage{}
	if len(rows) > size {
		rows = rows[:size]
		page.NextCursor = encodeCursor(rows[size-1].UpdatedAt, rows[size-1].ID)
	}
	page.Items, err = service.unitViews(database, cpoID, rows, service.now())
	if err != nil {
		return UnitPage{}, err
	}
	return page, nil
}

// GetUnit returns one Unit of the caller's CPO (cow.fleet.read).
func (service *Service) GetUnit(ctx context.Context, principal auth.Principal, unitID uuid.UUID) (UnitView, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowFleetRead)
	if err != nil {
		return UnitView{}, err
	}
	return service.unitView(service.database.WithContext(ctx), cpoID, unitID, service.now())
}

// ListUnitHistory pages a Unit's versions, newest first (cow.fleet.read).
func (service *Service) ListUnitHistory(ctx context.Context, principal auth.Principal, unitID uuid.UUID, limit int, cursor string) (UnitHistoryPage, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowFleetRead)
	if err != nil {
		return UnitHistoryPage{}, err
	}
	size, err := pageLimit(limit)
	if err != nil {
		return UnitHistoryPage{}, err
	}
	before, hasCursor, err := decodeVersionCursor(cursor)
	if err != nil {
		return UnitHistoryPage{}, err
	}
	database := service.database.WithContext(ctx)
	var count int64
	if err := database.Model(&unitRow{}).Where("cpo_id = ? AND id = ?", cpoID, unitID).Count(&count).Error; err != nil {
		return UnitHistoryPage{}, fmt.Errorf("load unit: %w", err)
	}
	if count != 1 {
		return UnitHistoryPage{}, errUnitNotFound
	}
	query := database.Where("cpo_id = ? AND unit_id = ?", cpoID, unitID)
	if hasCursor {
		query = query.Where("version < ?", before)
	}
	var rows []unitHistoryRow
	if err := query.Order("version DESC").Limit(size + 1).Find(&rows).Error; err != nil {
		return UnitHistoryPage{}, fmt.Errorf("list unit history: %w", err)
	}
	page := UnitHistoryPage{Items: make([]UnitHistoryView, 0, len(rows))}
	if len(rows) > size {
		rows = rows[:size]
		page.NextCursor = encodeVersionCursor(rows[size-1].Version)
	}
	for _, row := range rows {
		page.Items = append(page.Items, UnitHistoryView{
			Version: row.Version, Change: row.Change, Code: row.Code, VehicleID: row.VehicleID, ChargerID: row.ChargerID,
			BatteryCapacityKWH: row.BatteryCapacityKWH, Status: row.Status, ZoneID: row.ZoneID, OperatingMode: row.OperatingMode,
			Reason: row.Reason, ChangedByUserID: row.ChangedByUserID, ChangedByDriverID: row.ChangedByDriverID, ChangedAt: row.ChangedAt,
		})
	}
	return page, nil
}

// ListPairableChargers pages the CPO's chargers that can go into a Unit: no
// hub, not DECOMMISSIONED, not in a live Unit (cow.fleet.read). q matches the
// 6-character charger id, OCPP identity or charger name.
func (service *Service) ListPairableChargers(ctx context.Context, principal auth.Principal, query string, limit int, cursor string) (PairableChargerPage, error) {
	return service.ListPairableChargersWithFilter(ctx, principal, PairableChargerFilter{
		Query:  query,
		Limit:  limit,
		Cursor: cursor,
	})
}

// ListPairedChargers pages only the CPO's chargers currently paired in a live
// CoW Unit, with their Unit and vehicle details (cow.fleet.read).
func (service *Service) ListPairedChargers(ctx context.Context, principal auth.Principal, query string, limit int, cursor string) (PairableChargerPage, error) {
	return service.ListPairableChargersWithFilter(ctx, principal, PairableChargerFilter{
		Query:         query,
		IncludePaired: true,
		Limit:         limit,
		Cursor:        cursor,
		onlyPaired:    true,
	})
}

// ListPairableChargersWithFilter pages the CPO's hubless, non-DECOMMISSIONED,
// non-HUB_ONLY chargers (cow.fleet.read). By default it excludes chargers in a
// live Unit; set IncludePaired to include them with their paired Unit/vehicle.
// When onlyPaired is true (used by ListPairedChargers), it ignores the pairable
// rules (hub_id IS NULL, status <> DECOMMISSIONED, usage_scope <> HUB_ONLY) and
// returns every charger currently in a live Unit.
func (service *Service) ListPairableChargersWithFilter(ctx context.Context, principal auth.Principal, filter PairableChargerFilter) (PairableChargerPage, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowFleetRead)
	if err != nil {
		return PairableChargerPage{}, err
	}
	size, err := pageLimit(filter.Limit)
	if err != nil {
		return PairableChargerPage{}, err
	}
	search, err := normalizeQuery(filter.Query)
	if err != nil {
		return PairableChargerPage{}, err
	}
	at, id, hasCursor, err := decodeCursor(filter.Cursor)
	if err != nil {
		return PairableChargerPage{}, err
	}
	database := service.database.WithContext(ctx)
	sql := `SELECT ` + chargerColumns + ` FROM chargers c WHERE c.cpo_id = ?`
	args := []any{cpoID}
	if filter.onlyPaired {
		sql += ` AND EXISTS (SELECT 1 FROM cow_units u WHERE u.cpo_id = c.cpo_id AND u.charger_id = c.id AND u.status <> 'RETIRED')`
	} else {
		sql += ` AND c.hub_id IS NULL AND c.status <> ? AND c.usage_scope <> 'HUB_ONLY'`
		args = append(args, string(constants.ChargerStatusDecommissioned))
		if !filter.IncludePaired {
			sql += ` AND NOT EXISTS (SELECT 1 FROM cow_units u WHERE u.cpo_id = c.cpo_id AND u.charger_id = c.id AND u.status <> 'RETIRED')`
		}
	}
	if search != "" {
		pattern := likePattern(search)
		sql += ` AND (lower(c.charger_id) LIKE ? OR lower(c.ocpp_identity) LIKE ? OR lower(c.charger_name) LIKE ?)`
		args = append(args, pattern, pattern, pattern)
	}
	if hasCursor {
		sql += ` AND (c.updated_at, c.id) < (?, ?)`
		args = append(args, at, id)
	}
	sql += ` ORDER BY c.updated_at DESC, c.id DESC LIMIT ?`
	args = append(args, size+1)
	var rows []chargerRow
	if err := database.Raw(sql, args...).Scan(&rows).Error; err != nil {
		return PairableChargerPage{}, fmt.Errorf("list pairable chargers: %w", err)
	}
	page := PairableChargerPage{Items: make([]PairableCharger, 0, len(rows))}
	if len(rows) > size {
		rows = rows[:size]
		page.NextCursor = encodeCursor(rows[size-1].UpdatedAt, rows[size-1].ID)
	}
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	connectors, err := chargerConnectors(database, cpoID, ids)
	if err != nil {
		return PairableChargerPage{}, err
	}
	pairedUnits := map[uuid.UUID]PairableChargerUnit{}
	if (filter.IncludePaired || filter.onlyPaired) && len(ids) > 0 {
		var unitRows []unitRow
		if err := database.Where("cpo_id = ? AND charger_id IN ? AND status <> ?", cpoID, ids, StatusRetired).
			Find(&unitRows).Error; err != nil {
			return PairableChargerPage{}, fmt.Errorf("load paired units: %w", err)
		}
		if len(unitRows) > 0 {
			vehicleIDs := make([]uuid.UUID, 0, len(unitRows))
			zoneIDs := make([]uuid.UUID, 0, len(unitRows))
			for _, u := range unitRows {
				vehicleIDs = append(vehicleIDs, u.VehicleID)
				if u.ZoneID != nil {
					zoneIDs = append(zoneIDs, *u.ZoneID)
				}
			}
			var vehicles []vehicleRow
			if err := database.Where("cpo_id = ? AND id IN ?", cpoID, vehicleIDs).Find(&vehicles).Error; err != nil {
				return PairableChargerPage{}, fmt.Errorf("load paired unit vehicles: %w", err)
			}
			vehicleByID := make(map[uuid.UUID]vehicleRow, len(vehicles))
			for _, v := range vehicles {
				vehicleByID[v.ID] = v
			}
			zoneByID := map[uuid.UUID]zoneRow{}
			if len(zoneIDs) > 0 {
				var zones []zoneRow
				if err := database.Where("cpo_id = ? AND id IN ?", cpoID, zoneIDs).Find(&zones).Error; err != nil {
					return PairableChargerPage{}, fmt.Errorf("load paired unit zones: %w", err)
				}
				for _, z := range zones {
					zoneByID[z.ID] = z
				}
			}
			now := service.now()
			for _, u := range unitRows {
				summary := PairableChargerUnit{
					ID:            u.ID,
					Code:          u.Code,
					Status:        u.Status,
					OperatingMode: u.OperatingMode,
					Vehicle:       unitVehicle(vehicleByID[u.VehicleID], now),
				}
				if u.ZoneID != nil {
					if z, ok := zoneByID[*u.ZoneID]; ok {
						summary.Zone = &UnitZone{ID: z.ID, Name: z.Name, Status: z.Status}
					}
				}
				pairedUnits[u.ChargerID] = summary
			}
		}
	}
	for _, row := range rows {
		item := PairableCharger{UnitCharger: unitCharger(row, connectors[row.ID]), UpdatedAt: row.UpdatedAt}
		if unit, ok := pairedUnits[row.ID]; ok {
			u := unit
			item.InUnit = true
			item.Unit = &u
		}
		page.Items = append(page.Items, item)
	}
	return page, nil
}

// CreateUnit pairs a van and a charger into a new ACTIVE Unit at version 1
// (cow.fleet.manage). The charger becomes MOBILE.
func (service *Service) CreateUnit(ctx context.Context, principal auth.Principal, request UnitRequest) (UnitView, error) {
	ctx = requireContext(ctx)
	input, err := validateUnitRequest(request)
	if err != nil {
		return UnitView{}, err
	}
	reason, err := normalizeReason(request.Reason, false)
	if err != nil {
		return UnitView{}, err
	}
	var result UnitView
	err = service.write(ctx, principal, cpopermissions.CowFleetManage, func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error {
		unitID := uuid.New()
		if err := claimVehicle(tx, cpoID, input.vehicleID, unitID); err != nil {
			return err
		}
		if err := claimCharger(tx, cpoID, input.chargerID, unitID, now); err != nil {
			return err
		}
		row := unitRow{
			ID: unitID, CPOID: cpoID, Code: input.code, VehicleID: input.vehicleID, ChargerID: input.chargerID,
			BatteryCapacityKWH: input.battery, Status: StatusActive, Version: 1,
			CreatedByUserID: principal.UserID, UpdatedByUserID: staffActor(principal), CreatedAt: now, UpdatedAt: now,
		}
		if err := saveUnit(tx, row, 0, UnitChangeCreated, reason); err != nil {
			return err
		}
		if err := writeAudit(tx, cpoID, principal.UserID, "COW_UNIT_CREATED", auditUnit, row.ID, unitAuditDetails(row), now); err != nil {
			return err
		}
		result, err = service.unitView(tx, cpoID, row.ID, now)
		return err
	})
	return result, err
}

// UpdateUnit replaces a Unit's code, van, charger and battery capacity
// (cow.fleet.manage). Swapping the charger turns the old one back to FIXED and
// the new one MOBILE. A RETIRED Unit cannot change. Any edit is refused with
// 409 unit_busy while the Unit is busy, and a swap also while the new charger
// has an unfinished session.
func (service *Service) UpdateUnit(ctx context.Context, principal auth.Principal, unitID uuid.UUID, request UnitRequest) (UnitView, error) {
	ctx = requireContext(ctx)
	expected, err := expectedVersion(request.ExpectedVersion)
	if err != nil {
		return UnitView{}, err
	}
	input, err := validateUnitRequest(request)
	if err != nil {
		return UnitView{}, err
	}
	reason, err := normalizeReason(request.Reason, false)
	if err != nil {
		return UnitView{}, err
	}
	var result UnitView
	err = service.write(ctx, principal, cpopermissions.CowFleetManage, func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error {
		row, err := lockUnit(tx, cpoID, unitID)
		if err != nil {
			return err
		}
		if row.Version != expected {
			return errUnitVersion
		}
		if row.Status == StatusRetired {
			return errUnitRetired
		}
		if row.Code == input.code && row.VehicleID == input.vehicleID && row.ChargerID == input.chargerID && row.BatteryCapacityKWH == input.battery {
			return errUnitNoChange
		}
		if err := requireUnitIdle(tx, row); err != nil {
			return err
		}
		if input.chargerID != row.ChargerID {
			if err := requireChargerIdle(tx, cpoID, input.chargerID); err != nil {
				return err
			}
		}
		previous := unitAuditDetails(row)
		if input.vehicleID != row.VehicleID {
			if err := claimVehicle(tx, cpoID, input.vehicleID, row.ID); err != nil {
				return err
			}
		}
		if input.chargerID != row.ChargerID {
			if err := claimCharger(tx, cpoID, input.chargerID, row.ID, now); err != nil {
				return err
			}
			if err := setDeploymentMode(tx, cpoID, row.ChargerID, DeploymentFixed, now); err != nil {
				return err
			}
		}
		row.Code, row.VehicleID, row.ChargerID, row.BatteryCapacityKWH = input.code, input.vehicleID, input.chargerID, input.battery
		if row.Version, err = nextVersion(row.Version); err != nil {
			return err
		}
		row.UpdatedByUserID, row.UpdatedByDriverID, row.UpdatedAt = staffActor(principal), nil, now
		if err := saveUnit(tx, row, expected, UnitChangeUpdated, reason); err != nil {
			return err
		}
		details := unitAuditDetails(row)
		details["previous"] = previous
		if reason != nil {
			details["reason"] = *reason
		}
		if err := writeAudit(tx, cpoID, principal.UserID, "COW_UNIT_UPDATED", auditUnit, row.ID, details, now); err != nil {
			return err
		}
		result, err = service.unitView(tx, cpoID, row.ID, now)
		return err
	})
	return result, err
}

// SetUnitStatus moves a Unit between ACTIVE and MAINTENANCE
// (cow.fleet.maintenance). MAINTENANCE needs a reason; the Zone assignment is
// kept so the Unit returns to the same Zone. The move into MAINTENANCE is
// refused with 409 unit_busy while the Unit is busy; back to ACTIVE is not.
func (service *Service) SetUnitStatus(ctx context.Context, principal auth.Principal, unitID uuid.UUID, request StatusRequest) (UnitView, error) {
	ctx = requireContext(ctx)
	expected, err := expectedVersion(request.ExpectedVersion)
	if err != nil {
		return UnitView{}, err
	}
	if request.Status != StatusActive && request.Status != StatusMaintenance {
		return UnitView{}, apiError(http.StatusBadRequest, "invalid_status", "status must be ACTIVE or MAINTENANCE.")
	}
	reason, err := normalizeReason(request.Reason, request.Status == StatusMaintenance)
	if err != nil {
		return UnitView{}, err
	}
	return service.unitChange(ctx, principal, cpopermissions.CowFleetMaintenance, unitID, expected, func(tx *gorm.DB, row *unitRow, now time.Time) (string, string, *string, error) {
		if row.Status == request.Status {
			return "", "", nil, apiError(http.StatusConflict, "invalid_unit_transition", "The unit already has this status.")
		}
		if request.Status == StatusMaintenance {
			if err := requireUnitIdle(tx, *row); err != nil {
				return "", "", nil, err
			}
		}
		row.Status, row.StatusReason = request.Status, nil
		if request.Status == StatusMaintenance {
			row.StatusReason = reason
		}
		return UnitChangeStatus, "COW_UNIT_STATUS_CHANGED", reason, nil
	})
}

// RetireUnit retires a Unit for good (cow.fleet.manage). reason is required.
// The Zone assignment is cleared, the charger turns back to FIXED, the van and
// charger are free for another Unit, and its Driver assignment (if any) ends
// as UNIT_RETIRED. Refused with 409 unit_busy while the Unit is busy.
func (service *Service) RetireUnit(ctx context.Context, principal auth.Principal, unitID uuid.UUID, request StatusRequest) (UnitView, error) {
	ctx = requireContext(ctx)
	expected, err := expectedVersion(request.ExpectedVersion)
	if err != nil {
		return UnitView{}, err
	}
	reason, err := normalizeReason(request.Reason, true)
	if err != nil {
		return UnitView{}, err
	}
	return service.unitChange(ctx, principal, cpopermissions.CowFleetManage, unitID, expected, func(tx *gorm.DB, row *unitRow, now time.Time) (string, string, *string, error) {
		if err := requireUnitIdle(tx, *row); err != nil {
			return "", "", nil, err
		}
		row.Status, row.StatusReason, row.RetiredAt = StatusRetired, reason, &now
		row.ZoneID, row.OperatingMode, row.ZoneAssignedAt, row.ZoneAssignedByUserID = nil, nil, nil, nil
		if err := setDeploymentMode(tx, row.CPOID, row.ChargerID, DeploymentFixed, now); err != nil {
			return "", "", nil, err
		}
		if err := endUnitAssignmentTx(tx, row.CPOID, row.ID, EndUnitRetired, principal.UserID, now); err != nil {
			return "", "", nil, err
		}
		return UnitChangeRetired, "COW_UNIT_RETIRED", reason, nil
	})
}

// AssignUnitZone puts an ACTIVE Unit in an ACTIVE Zone with operating_mode
// FIXED or ROAMING (cow.fleet.assign). It also changes the Zone or mode of a
// Unit that is already assigned. The Zone must be ready to sell that mode
// (cowpricing.ZoneReadinessAt): a Zone default price in force, a usable Zone
// GST profile and, for ROAMING, a Roaming policy. Otherwise 409
// zone_mode_not_ready. Refused with 409 unit_busy while the Unit is busy.
func (service *Service) AssignUnitZone(ctx context.Context, principal auth.Principal, unitID uuid.UUID, request UnitZoneRequest) (UnitView, error) {
	ctx = requireContext(ctx)
	expected, err := expectedVersion(request.ExpectedVersion)
	if err != nil {
		return UnitView{}, err
	}
	if request.ZoneID == nil || *request.ZoneID == uuid.Nil {
		return UnitView{}, apiError(http.StatusBadRequest, "invalid_zone_id", "zone_id is required.")
	}
	if request.OperatingMode != ModeFixed && request.OperatingMode != ModeRoaming {
		return UnitView{}, apiError(http.StatusBadRequest, "invalid_operating_mode", "operating_mode must be FIXED or ROAMING.")
	}
	reason, err := normalizeReason(request.Reason, false)
	if err != nil {
		return UnitView{}, err
	}
	zoneID, mode := *request.ZoneID, request.OperatingMode
	return service.unitChange(ctx, principal, cpopermissions.CowFleetAssign, unitID, expected, func(tx *gorm.DB, row *unitRow, now time.Time) (string, string, *string, error) {
		if row.Status != StatusActive {
			return "", "", nil, errUnitNotActive
		}
		if row.ZoneID != nil && *row.ZoneID == zoneID && row.OperatingMode != nil && *row.OperatingMode == mode {
			return "", "", nil, errUnitNoChange
		}
		if err := requireUnitIdle(tx, *row); err != nil {
			return "", "", nil, err
		}
		var zones []zoneRow
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("cpo_id = ? AND id = ?", row.CPOID, zoneID).Find(&zones).Error; err != nil {
			return "", "", nil, fmt.Errorf("lock zone: %w", err)
		}
		if len(zones) != 1 {
			return "", "", nil, errZoneNotFound
		}
		if zones[0].Status != StatusActive {
			return "", "", nil, errZoneNotActive
		}
		if err := requireZoneModeReady(tx, row.CPOID, zoneID, mode, now); err != nil {
			return "", "", nil, err
		}
		actor := principal.UserID
		row.ZoneID, row.OperatingMode, row.ZoneAssignedAt, row.ZoneAssignedByUserID = &zoneID, &mode, &now, &actor
		return UnitChangeZone, "COW_UNIT_ZONE_ASSIGNED", reason, nil
	})
}

// requireZoneModeReady refuses a Zone assignment in a mode the Zone cannot
// sell yet. The message lists the cowpricing Reason* codes that are missing.
func requireZoneModeReady(tx *gorm.DB, cpoID, zoneID uuid.UUID, mode string, now time.Time) error {
	readiness, err := cowpricing.ZoneReadinessAt(tx, cpoID, zoneID, now)
	if err != nil {
		return fmt.Errorf("check zone readiness: %w", err)
	}
	channel := readiness.Fixed
	if mode == ModeRoaming {
		channel = readiness.Roaming
	}
	if channel.Ready {
		return nil
	}
	return apiError(http.StatusConflict, ErrCodeZoneModeNotReady, fmt.Sprintf(
		"The zone cannot run %s yet (missing: %s). Publish a Zone price in force for %s (ROAMING also needs a Roaming policy), then retry.",
		mode, strings.Join(channel.Missing, ", "), mode))
}

// UnassignUnitZone takes a Unit out of its Zone (cow.fleet.assign). reason is
// optional. Works for ACTIVE and MAINTENANCE Units. Refused with 409
// unit_busy while the Unit is busy.
func (service *Service) UnassignUnitZone(ctx context.Context, principal auth.Principal, unitID uuid.UUID, request StatusRequest) (UnitView, error) {
	ctx = requireContext(ctx)
	expected, err := expectedVersion(request.ExpectedVersion)
	if err != nil {
		return UnitView{}, err
	}
	reason, err := normalizeReason(request.Reason, false)
	if err != nil {
		return UnitView{}, err
	}
	return service.unitChange(ctx, principal, cpopermissions.CowFleetAssign, unitID, expected, func(tx *gorm.DB, row *unitRow, now time.Time) (string, string, *string, error) {
		if row.ZoneID == nil {
			return "", "", nil, errUnitNoZone
		}
		if err := requireUnitIdle(tx, *row); err != nil {
			return "", "", nil, err
		}
		row.ZoneID, row.OperatingMode, row.ZoneAssignedAt, row.ZoneAssignedByUserID = nil, nil, nil, nil
		return UnitChangeUnzone, "COW_UNIT_ZONE_UNASSIGNED", reason, nil
	})
}

// unitChange runs a status or Zone change on one Unit: lock, version fence,
// not RETIRED, apply, save with history, audit, reload.
func (service *Service) unitChange(ctx context.Context, principal auth.Principal, permission string, unitID uuid.UUID, expected int64,
	apply func(tx *gorm.DB, row *unitRow, now time.Time) (string, string, *string, error)) (UnitView, error) {
	var result UnitView
	err := service.write(ctx, principal, permission, func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error {
		row, err := lockUnit(tx, cpoID, unitID)
		if err != nil {
			return err
		}
		if row.Version != expected {
			return errUnitVersion
		}
		if row.Status == StatusRetired {
			return errUnitRetired
		}
		before := unitAuditDetails(row)
		// Read before apply: retiring ends the assignment.
		driverID, err := liveDriverID(tx, cpoID, row.ID)
		if err != nil {
			return err
		}
		change, action, reason, err := apply(tx, &row, now)
		if err != nil {
			return err
		}
		if row.Version, err = nextVersion(row.Version); err != nil {
			return err
		}
		row.UpdatedByUserID, row.UpdatedByDriverID, row.UpdatedAt = staffActor(principal), nil, now
		if err := saveUnit(tx, row, expected, change, reason); err != nil {
			return err
		}
		details := unitAuditDetails(row)
		details["previous"] = before
		if reason != nil {
			details["reason"] = *reason
		}
		if err := writeAudit(tx, cpoID, principal.UserID, action, auditUnit, row.ID, details, now); err != nil {
			return err
		}
		if driverID != nil {
			data := models.JSONB{"unit_code": row.Code, "change": change, "status": row.Status, "operating_mode": nil, "zone_id": nil}
			if row.OperatingMode != nil {
				data["operating_mode"] = *row.OperatingMode
			}
			if row.ZoneID != nil {
				data["zone_id"] = row.ZoneID.String()
			}
			if err := service.publish(tx, notify.DriverUnitChanged, cpoID, *driverID, row.ID, data); err != nil {
				return err
			}
		}
		result, err = service.unitView(tx, cpoID, row.ID, now)
		return err
	})
	return result, err
}
