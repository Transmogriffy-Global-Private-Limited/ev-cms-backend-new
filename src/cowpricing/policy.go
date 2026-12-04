package cowpricing

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	auditRoamingPolicy = "cow_roaming_policy"

	PolicyScopeCPO  = "CPO"
	PolicyScopeZone = "ZONE"

	PolicyChangeCreated     = "CREATED"
	PolicyChangeUpdated     = "UPDATED"
	PolicyChangeActivated   = "ACTIVATED"
	PolicyChangeDeactivated = "DEACTIVATED"

	MinNoShowWaitMinutes    = 1
	MaxNoShowWaitMinutes    = 240
	MinArrivalGeofenceMeter = 25
	MaxArrivalGeofenceMeter = 5000
)

var (
	errPolicyNotFound        = apiError(http.StatusNotFound, "roaming_policy_not_found", "No Roaming policy has been saved yet.")
	errPolicyVersion         = apiError(http.StatusConflict, "roaming_policy_version_conflict", "The Roaming policy changed; read it again before retrying.")
	errPolicyStatusUnchanged = apiError(http.StatusConflict, "roaming_policy_status_unchanged", "The Roaming policy already has this status.")
)

// RoamingPolicyRequest saves (creates or replaces) a Roaming policy. Every
// field is required; there are no defaults. expected_version is required to
// replace an existing policy and ignored when creating.
type RoamingPolicyRequest struct {
	ExpectedVersion               *int64           `json:"expected_version,omitempty"`
	NoShowWaitMinutes             *int             `json:"no_show_wait_minutes"`
	ArrivalGeofenceMeters         *int             `json:"arrival_geofence_meters"`
	SafetyBufferAmount            *decimal.Decimal `json:"safety_buffer_amount"`
	EnRouteCancelChargesVisitFees *bool            `json:"en_route_cancel_charges_visit_fees"`
	NoShowChargesVisitFees        *bool            `json:"no_show_charges_visit_fees"`
}

// RoamingPolicyStatusRequest switches a Zone override on or off. reason is
// required to switch off. The CPO-wide policy is always ACTIVE.
type RoamingPolicyStatusRequest struct {
	ExpectedVersion *int64 `json:"expected_version"`
	Status          string `json:"status"`
	Reason          string `json:"reason"`
}

type RoamingPolicyView struct {
	ID                            uuid.UUID  `json:"id"`
	Scope                         string     `json:"scope"`
	ZoneID                        *uuid.UUID `json:"zone_id"`
	Status                        string     `json:"status"`
	StatusReason                  *string    `json:"status_reason"`
	NoShowWaitMinutes             int        `json:"no_show_wait_minutes"`
	ArrivalGeofenceMeters         int        `json:"arrival_geofence_meters"`
	SafetyBufferAmount            string     `json:"safety_buffer_amount"`
	EnRouteCancelChargesVisitFees bool       `json:"en_route_cancel_charges_visit_fees"`
	NoShowChargesVisitFees        bool       `json:"no_show_charges_visit_fees"`
	Version                       int64      `json:"version"`
	CreatedByUserID               uuid.UUID  `json:"created_by_user_id"`
	UpdatedByUserID               uuid.UUID  `json:"updated_by_user_id"`
	CreatedAt                     time.Time  `json:"created_at"`
	UpdatedAt                     time.Time  `json:"updated_at"`
}

// ZoneRoamingPolicyView shows a Zone's override, the CPO-wide policy and the
// one that applies (EffectiveScope ZONE, CPO, or null when neither exists).
type ZoneRoamingPolicyView struct {
	ZoneID         uuid.UUID          `json:"zone_id"`
	Override       *RoamingPolicyView `json:"override"`
	CPODefault     *RoamingPolicyView `json:"cpo_default"`
	Effective      *RoamingPolicyView `json:"effective"`
	EffectiveScope *string            `json:"effective_scope"`
}

type RoamingPolicyVersionView struct {
	Version                       int64      `json:"version"`
	Change                        string     `json:"change"`
	ZoneID                        *uuid.UUID `json:"zone_id"`
	Status                        string     `json:"status"`
	StatusReason                  *string    `json:"status_reason"`
	NoShowWaitMinutes             int        `json:"no_show_wait_minutes"`
	ArrivalGeofenceMeters         int        `json:"arrival_geofence_meters"`
	SafetyBufferAmount            string     `json:"safety_buffer_amount"`
	EnRouteCancelChargesVisitFees bool       `json:"en_route_cancel_charges_visit_fees"`
	NoShowChargesVisitFees        bool       `json:"no_show_charges_visit_fees"`
	ChangedByUserID               uuid.UUID  `json:"changed_by_user_id"`
	ChangedAt                     time.Time  `json:"changed_at"`
}

type RoamingPolicyVersionPage struct {
	Items      []RoamingPolicyVersionView `json:"items"`
	NextCursor *string                    `json:"next_cursor"`
}

// ResolvedRoamingPolicy is the policy that applies in a Zone, with the
// exact version so a booking can pin it.
type ResolvedRoamingPolicy struct {
	PolicyID                      uuid.UUID
	Version                       int64
	Scope                         string
	NoShowWaitMinutes             int
	ArrivalGeofenceMeters         int
	SafetyBufferAmount            decimal.Decimal
	EnRouteCancelChargesVisitFees bool
	NoShowChargesVisitFees        bool
}

type policyRow struct {
	ID                            uuid.UUID       `gorm:"column:id;type:uuid;primaryKey"`
	CPOID                         uuid.UUID       `gorm:"column:cpo_id;type:uuid"`
	ZoneID                        *uuid.UUID      `gorm:"column:zone_id;type:uuid"`
	Status                        string          `gorm:"column:status"`
	StatusReason                  *string         `gorm:"column:status_reason"`
	NoShowWaitMinutes             int             `gorm:"column:no_show_wait_minutes"`
	ArrivalGeofenceMeters         int             `gorm:"column:arrival_geofence_meters"`
	SafetyBufferAmount            decimal.Decimal `gorm:"column:safety_buffer_amount"`
	EnRouteCancelChargesVisitFees bool            `gorm:"column:en_route_cancel_charges_visit_fees"`
	NoShowChargesVisitFees        bool            `gorm:"column:no_show_charges_visit_fees"`
	Version                       int64           `gorm:"column:version"`
	CreatedByUserID               uuid.UUID       `gorm:"column:created_by_user_id;type:uuid"`
	UpdatedByUserID               uuid.UUID       `gorm:"column:updated_by_user_id;type:uuid"`
	CreatedAt                     time.Time       `gorm:"column:created_at"`
	UpdatedAt                     time.Time       `gorm:"column:updated_at"`
}

func (policyRow) TableName() string { return "cow_roaming_policies" }

type policyVersionRow struct {
	PolicyID                      uuid.UUID       `gorm:"column:policy_id;type:uuid;primaryKey"`
	Version                       int64           `gorm:"column:version;primaryKey"`
	CPOID                         uuid.UUID       `gorm:"column:cpo_id;type:uuid"`
	ZoneID                        *uuid.UUID      `gorm:"column:zone_id;type:uuid"`
	Change                        string          `gorm:"column:change"`
	Status                        string          `gorm:"column:status"`
	StatusReason                  *string         `gorm:"column:status_reason"`
	NoShowWaitMinutes             int             `gorm:"column:no_show_wait_minutes"`
	ArrivalGeofenceMeters         int             `gorm:"column:arrival_geofence_meters"`
	SafetyBufferAmount            decimal.Decimal `gorm:"column:safety_buffer_amount"`
	EnRouteCancelChargesVisitFees bool            `gorm:"column:en_route_cancel_charges_visit_fees"`
	NoShowChargesVisitFees        bool            `gorm:"column:no_show_charges_visit_fees"`
	ChangedByUserID               uuid.UUID       `gorm:"column:changed_by_user_id;type:uuid"`
	ChangedAt                     time.Time       `gorm:"column:changed_at"`
}

func (policyVersionRow) TableName() string { return "cow_roaming_policy_versions" }

type policyInput struct {
	wait, geofence int
	buffer         decimal.Decimal
	enRouteF       bool
	noShowF        bool
}

func validatePolicyRequest(request RoamingPolicyRequest) (policyInput, error) {
	if request.NoShowWaitMinutes == nil || *request.NoShowWaitMinutes < MinNoShowWaitMinutes || *request.NoShowWaitMinutes > MaxNoShowWaitMinutes {
		return policyInput{}, apiError(http.StatusBadRequest, "invalid_no_show_wait_minutes", "no_show_wait_minutes is required: 1 to 240.")
	}
	if request.ArrivalGeofenceMeters == nil || *request.ArrivalGeofenceMeters < MinArrivalGeofenceMeter || *request.ArrivalGeofenceMeters > MaxArrivalGeofenceMeter {
		return policyInput{}, apiError(http.StatusBadRequest, "invalid_arrival_geofence_meters", "arrival_geofence_meters is required: 25 to 5000.")
	}
	if !validAmount(request.SafetyBufferAmount) {
		return policyInput{}, apiError(http.StatusBadRequest, "invalid_safety_buffer_amount", "safety_buffer_amount is required: 0 to 100000 with at most 2 decimals.")
	}
	if request.EnRouteCancelChargesVisitFees == nil {
		return policyInput{}, apiError(http.StatusBadRequest, "invalid_en_route_cancel_charges_visit_fees", "en_route_cancel_charges_visit_fees is required: true or false.")
	}
	if request.NoShowChargesVisitFees == nil {
		return policyInput{}, apiError(http.StatusBadRequest, "invalid_no_show_charges_visit_fees", "no_show_charges_visit_fees is required: true or false.")
	}
	return policyInput{wait: *request.NoShowWaitMinutes, geofence: *request.ArrivalGeofenceMeters, buffer: *request.SafetyBufferAmount,
		enRouteF: *request.EnRouteCancelChargesVisitFees, noShowF: *request.NoShowChargesVisitFees}, nil
}

func policyView(row policyRow) RoamingPolicyView {
	scope := PolicyScopeCPO
	if row.ZoneID != nil {
		scope = PolicyScopeZone
	}
	return RoamingPolicyView{
		ID: row.ID, Scope: scope, ZoneID: row.ZoneID, Status: row.Status, StatusReason: row.StatusReason,
		NoShowWaitMinutes: row.NoShowWaitMinutes, ArrivalGeofenceMeters: row.ArrivalGeofenceMeters,
		SafetyBufferAmount: row.SafetyBufferAmount.StringFixed(2), EnRouteCancelChargesVisitFees: row.EnRouteCancelChargesVisitFees,
		NoShowChargesVisitFees: row.NoShowChargesVisitFees, Version: row.Version, CreatedByUserID: row.CreatedByUserID,
		UpdatedByUserID: row.UpdatedByUserID, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

func policyAuditDetails(row policyRow) models.JSONB {
	details := models.JSONB{
		"policy_version": row.Version, "status": row.Status, "no_show_wait_minutes": row.NoShowWaitMinutes,
		"arrival_geofence_meters": row.ArrivalGeofenceMeters, "safety_buffer_amount": row.SafetyBufferAmount.StringFixed(2),
		"en_route_cancel_charges_visit_fees": row.EnRouteCancelChargesVisitFees, "no_show_charges_visit_fees": row.NoShowChargesVisitFees,
	}
	if row.ZoneID != nil {
		details["zone_id"] = row.ZoneID.String()
	}
	return details
}

// findPolicy loads the CPO-wide policy (zoneID nil) or a Zone override.
func findPolicy(database *gorm.DB, cpoID uuid.UUID, zoneID *uuid.UUID, lock bool) (policyRow, bool, error) {
	query := database.Where("cpo_id = ?", cpoID)
	if zoneID == nil {
		query = query.Where("zone_id IS NULL")
	} else {
		query = query.Where("zone_id = ?", *zoneID)
	}
	if lock {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var rows []policyRow
	if err := query.Find(&rows).Error; err != nil {
		return policyRow{}, false, fmt.Errorf("load roaming policy: %w", err)
	}
	if len(rows) != 1 {
		return policyRow{}, false, nil
	}
	return rows[0], true, nil
}

// savePolicy writes the head row (insert, or compare-and-swap on the
// previous version) and its version row.
func savePolicy(tx *gorm.DB, row policyRow, previous int64, change string) error {
	if previous == 0 {
		if err := tx.Create(&row).Error; err != nil {
			if code, constraint := pgConstraint(err); code == "23505" &&
				(constraint == "uq_cow_roaming_policies_cpo_default" || constraint == "uq_cow_roaming_policies_zone") {
				return errPolicyVersion
			}
			return fmt.Errorf("write roaming policy: %w", err)
		}
	} else {
		result := tx.Model(&policyRow{}).Where("cpo_id = ? AND id = ? AND version = ?", row.CPOID, row.ID, previous).
			Select("status", "status_reason", "no_show_wait_minutes", "arrival_geofence_meters", "safety_buffer_amount",
				"en_route_cancel_charges_visit_fees", "no_show_charges_visit_fees", "version", "updated_by_user_id", "updated_at").Updates(&row)
		if result.Error != nil {
			return fmt.Errorf("write roaming policy: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return errPolicyVersion
		}
	}
	version := policyVersionRow{
		PolicyID: row.ID, Version: row.Version, CPOID: row.CPOID, ZoneID: row.ZoneID, Change: change, Status: row.Status,
		StatusReason: row.StatusReason, NoShowWaitMinutes: row.NoShowWaitMinutes, ArrivalGeofenceMeters: row.ArrivalGeofenceMeters,
		SafetyBufferAmount: row.SafetyBufferAmount, EnRouteCancelChargesVisitFees: row.EnRouteCancelChargesVisitFees,
		NoShowChargesVisitFees: row.NoShowChargesVisitFees, ChangedByUserID: row.UpdatedByUserID, ChangedAt: row.UpdatedAt,
	}
	if err := tx.Create(&version).Error; err != nil {
		return fmt.Errorf("write roaming policy version: %w", err)
	}
	return nil
}

// putPolicy creates or replaces one policy inside a write transaction.
func putPolicy(tx *gorm.DB, principal auth.Principal, cpoID uuid.UUID, zoneID *uuid.UUID, request RoamingPolicyRequest, input policyInput, now time.Time) (policyRow, error) {
	row, exists, err := findPolicy(tx, cpoID, zoneID, true)
	if err != nil {
		return policyRow{}, err
	}
	change, previous := PolicyChangeCreated, int64(0)
	if exists {
		expected, err := expectedVersion(request.ExpectedVersion)
		if err != nil {
			return policyRow{}, err
		}
		if row.Version != expected {
			return policyRow{}, errPolicyVersion
		}
		previous = row.Version
		if row.Version, err = nextVersion(row.Version); err != nil {
			return policyRow{}, err
		}
		change = PolicyChangeUpdated
	} else {
		row = policyRow{ID: uuid.New(), CPOID: cpoID, ZoneID: zoneID, Status: StatusActive, Version: 1,
			CreatedByUserID: principal.UserID, CreatedAt: now}
	}
	row.NoShowWaitMinutes, row.ArrivalGeofenceMeters, row.SafetyBufferAmount = input.wait, input.geofence, input.buffer
	row.EnRouteCancelChargesVisitFees, row.NoShowChargesVisitFees = input.enRouteF, input.noShowF
	row.UpdatedByUserID, row.UpdatedAt = principal.UserID, now
	if err := savePolicy(tx, row, previous, change); err != nil {
		return policyRow{}, err
	}
	action := "COW_ROAMING_POLICY_CREATED"
	if exists {
		action = "COW_ROAMING_POLICY_UPDATED"
	}
	if err := writeAudit(tx, cpoID, principal.UserID, action, auditRoamingPolicy, row.ID, policyAuditDetails(row), now); err != nil {
		return policyRow{}, err
	}
	return row, nil
}

// GetCPORoamingPolicy returns the CPO-wide Roaming policy
// (cow.system.settings.read); 404 roaming_policy_not_found before the first save.
func (service *Service) GetCPORoamingPolicy(ctx context.Context, principal auth.Principal) (RoamingPolicyView, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowSystemSettingsRead)
	if err != nil {
		return RoamingPolicyView{}, err
	}
	row, ok, err := findPolicy(service.database.WithContext(ctx), cpoID, nil, false)
	if err != nil {
		return RoamingPolicyView{}, err
	}
	if !ok {
		return RoamingPolicyView{}, errPolicyNotFound
	}
	return policyView(row), nil
}

// PutCPORoamingPolicy creates or replaces the CPO-wide Roaming policy
// (cow.system.settings.manage).
func (service *Service) PutCPORoamingPolicy(ctx context.Context, principal auth.Principal, request RoamingPolicyRequest) (RoamingPolicyView, error) {
	ctx = requireContext(ctx)
	input, err := validatePolicyRequest(request)
	if err != nil {
		return RoamingPolicyView{}, err
	}
	var result RoamingPolicyView
	err = service.write(ctx, principal, cpopermissions.CowSystemSettingsManage, func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error {
		row, err := putPolicy(tx, principal, cpoID, nil, request, input, now)
		if err != nil {
			return err
		}
		result = policyView(row)
		return nil
	})
	return result, err
}

// GetZoneRoamingPolicy shows a Zone's override, the CPO-wide policy and the
// one that applies (cow.system.settings.read).
func (service *Service) GetZoneRoamingPolicy(ctx context.Context, principal auth.Principal, zoneID uuid.UUID) (ZoneRoamingPolicyView, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowSystemSettingsRead)
	if err != nil {
		return ZoneRoamingPolicyView{}, err
	}
	database := service.database.WithContext(ctx)
	if _, err := loadZone(database, cpoID, zoneID); err != nil {
		return ZoneRoamingPolicyView{}, err
	}
	view := ZoneRoamingPolicyView{ZoneID: zoneID}
	override, ok, err := findPolicy(database, cpoID, &zoneID, false)
	if err != nil {
		return ZoneRoamingPolicyView{}, err
	}
	if ok {
		view.Override = ptr(policyView(override))
	}
	base, ok, err := findPolicy(database, cpoID, nil, false)
	if err != nil {
		return ZoneRoamingPolicyView{}, err
	}
	if ok {
		view.CPODefault = ptr(policyView(base))
	}
	switch {
	case view.Override != nil && view.Override.Status == StatusActive:
		view.Effective, view.EffectiveScope = view.Override, ptr(PolicyScopeZone)
	case view.CPODefault != nil:
		view.Effective, view.EffectiveScope = view.CPODefault, ptr(PolicyScopeCPO)
	}
	return view, nil
}

// PutZoneRoamingPolicy creates or replaces a Zone's override
// (cow.system.settings.manage). A new override starts ACTIVE; replacing one
// keeps its status.
func (service *Service) PutZoneRoamingPolicy(ctx context.Context, principal auth.Principal, zoneID uuid.UUID, request RoamingPolicyRequest) (RoamingPolicyView, error) {
	ctx = requireContext(ctx)
	input, err := validatePolicyRequest(request)
	if err != nil {
		return RoamingPolicyView{}, err
	}
	var result RoamingPolicyView
	err = service.write(ctx, principal, cpopermissions.CowSystemSettingsManage, func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error {
		if _, err := lockZoneShare(tx, cpoID, zoneID); err != nil {
			return err
		}
		row, err := putPolicy(tx, principal, cpoID, &zoneID, request, input, now)
		if err != nil {
			return err
		}
		result = policyView(row)
		return nil
	})
	return result, err
}

// SetZoneRoamingPolicyStatus switches a Zone override on or off
// (cow.system.settings.manage). While INACTIVE the CPO-wide policy applies.
func (service *Service) SetZoneRoamingPolicyStatus(ctx context.Context, principal auth.Principal, zoneID uuid.UUID, request RoamingPolicyStatusRequest) (RoamingPolicyView, error) {
	ctx = requireContext(ctx)
	expected, err := expectedVersion(request.ExpectedVersion)
	if err != nil {
		return RoamingPolicyView{}, err
	}
	status := strings.TrimSpace(request.Status)
	if status != StatusActive && status != StatusInactive {
		return RoamingPolicyView{}, errInvalidStatus
	}
	reason, err := normalizeReason(request.Reason, status == StatusInactive)
	if err != nil {
		return RoamingPolicyView{}, err
	}
	if status == StatusActive {
		reason = nil
	}
	var result RoamingPolicyView
	err = service.write(ctx, principal, cpopermissions.CowSystemSettingsManage, func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error {
		if _, err := lockZoneShare(tx, cpoID, zoneID); err != nil {
			return err
		}
		row, ok, err := findPolicy(tx, cpoID, &zoneID, true)
		if err != nil {
			return err
		}
		if !ok {
			return errPolicyNotFound
		}
		if row.Version != expected {
			return errPolicyVersion
		}
		if row.Status == status {
			return errPolicyStatusUnchanged
		}
		previous := row.Version
		if row.Version, err = nextVersion(row.Version); err != nil {
			return err
		}
		row.Status, row.StatusReason, row.UpdatedByUserID, row.UpdatedAt = status, reason, principal.UserID, now
		change, action := PolicyChangeActivated, "COW_ROAMING_POLICY_ACTIVATED"
		if status == StatusInactive {
			change, action = PolicyChangeDeactivated, "COW_ROAMING_POLICY_DEACTIVATED"
		}
		if err := savePolicy(tx, row, previous, change); err != nil {
			return err
		}
		details := policyAuditDetails(row)
		if reason != nil {
			details["reason"] = *reason
		}
		if err := writeAudit(tx, cpoID, principal.UserID, action, auditRoamingPolicy, row.ID, details, now); err != nil {
			return err
		}
		result = policyView(row)
		return nil
	})
	return result, err
}

// ListRoamingPolicyVersions pages a policy's saved versions, newest first
// (cow.system.settings.read).
func (service *Service) ListRoamingPolicyVersions(ctx context.Context, principal auth.Principal, policyID uuid.UUID, limit int, cursor string) (RoamingPolicyVersionPage, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowSystemSettingsRead)
	if err != nil {
		return RoamingPolicyVersionPage{}, err
	}
	size, err := pageLimit(limit)
	if err != nil {
		return RoamingPolicyVersionPage{}, err
	}
	before, hasCursor, err := decodeVersionCursor(cursor)
	if err != nil {
		return RoamingPolicyVersionPage{}, err
	}
	database := service.database.WithContext(ctx)
	var count int64
	if err := database.Model(&policyRow{}).Where("cpo_id = ? AND id = ?", cpoID, policyID).Count(&count).Error; err != nil {
		return RoamingPolicyVersionPage{}, fmt.Errorf("load roaming policy: %w", err)
	}
	if count != 1 {
		return RoamingPolicyVersionPage{}, errPolicyNotFound
	}
	query := database.Where("cpo_id = ? AND policy_id = ?", cpoID, policyID)
	if hasCursor {
		query = query.Where("version < ?", before)
	}
	var rows []policyVersionRow
	if err := query.Order("version DESC").Limit(size + 1).Find(&rows).Error; err != nil {
		return RoamingPolicyVersionPage{}, fmt.Errorf("list roaming policy versions: %w", err)
	}
	page := RoamingPolicyVersionPage{Items: make([]RoamingPolicyVersionView, 0, len(rows))}
	if len(rows) > size {
		rows = rows[:size]
		page.NextCursor = encodeVersionCursor(rows[size-1].Version)
	}
	for _, row := range rows {
		page.Items = append(page.Items, RoamingPolicyVersionView{
			Version: row.Version, Change: row.Change, ZoneID: row.ZoneID, Status: row.Status, StatusReason: row.StatusReason,
			NoShowWaitMinutes: row.NoShowWaitMinutes, ArrivalGeofenceMeters: row.ArrivalGeofenceMeters,
			SafetyBufferAmount: row.SafetyBufferAmount.StringFixed(2), EnRouteCancelChargesVisitFees: row.EnRouteCancelChargesVisitFees,
			NoShowChargesVisitFees: row.NoShowChargesVisitFees, ChangedByUserID: row.ChangedByUserID, ChangedAt: row.ChangedAt,
		})
	}
	return page, nil
}

// ResolveRoamingPolicy returns the policy that applies in a Zone: its
// ACTIVE override, else the CPO-wide policy. ok=false when neither exists.
// Internal machinery for the quote and booking slices (no permission check).
func ResolveRoamingPolicy(database *gorm.DB, cpoID, zoneID uuid.UUID) (ResolvedRoamingPolicy, bool, error) {
	override, ok, err := findPolicy(database, cpoID, &zoneID, false)
	if err != nil {
		return ResolvedRoamingPolicy{}, false, err
	}
	if !ok || override.Status != StatusActive {
		override, ok, err = findPolicy(database, cpoID, nil, false)
		if err != nil || !ok {
			return ResolvedRoamingPolicy{}, false, err
		}
	}
	scope := PolicyScopeCPO
	if override.ZoneID != nil {
		scope = PolicyScopeZone
	}
	return ResolvedRoamingPolicy{
		PolicyID: override.ID, Version: override.Version, Scope: scope, NoShowWaitMinutes: override.NoShowWaitMinutes,
		ArrivalGeofenceMeters: override.ArrivalGeofenceMeters, SafetyBufferAmount: override.SafetyBufferAmount,
		EnRouteCancelChargesVisitFees: override.EnRouteCancelChargesVisitFees, NoShowChargesVisitFees: override.NoShowChargesVisitFees,
	}, true, nil
}
