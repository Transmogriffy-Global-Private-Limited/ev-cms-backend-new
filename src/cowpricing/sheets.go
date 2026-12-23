package cowpricing

import (
	"context"
	"fmt"
	"math"
	"net/http"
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
	auditPriceSheet = "cow_zone_price_sheet"

	MaxSlabs = 20
	// MaxSlabKM bounds a slab edge; Zones are at most 200 km in radius.
	MaxSlabKM = 1000
	// ScheduleHorizon is how far ahead a price version may start.
	ScheduleHorizon = 366 * 24 * time.Hour
	// PastTolerance lets an effective_from a little behind the server clock
	// (client clock skew) start now instead of being refused.
	PastTolerance = 2 * time.Minute

	maxNoteBytes = 500
)

var (
	// Upper guards against typing mistakes, not price values.
	maxPricePerUnit = decimal.NewFromInt(10000)
	maxAmount       = decimal.NewFromInt(100000)

	errSheetNotFound        = apiError(http.StatusNotFound, "price_sheet_not_found", "The price sheet was not found.")
	errSheetVersion         = apiError(http.StatusConflict, "price_sheet_version_conflict", "The price sheet changed; read it again before retrying.")
	errSheetExists          = apiError(http.StatusConflict, "price_sheet_exists", "This zone already has a price sheet for this channel and customer group.")
	errDefaultSheetRequired = apiError(http.StatusConflict, "default_price_sheet_required", "Create the zone's default price sheet for this channel first.")
	errDefaultAlwaysActive  = apiError(http.StatusConflict, "default_price_sheet_always_active", "A zone's default price sheet cannot be switched off.")
	errSheetStatusUnchanged = apiError(http.StatusConflict, "price_sheet_status_unchanged", "The price sheet already has this status.")
	errUserGroupNotFound    = apiError(http.StatusNotFound, "user_group_not_found", "The customer group was not found for this CPO.")
	errUserGroupInactive    = apiError(http.StatusConflict, "user_group_inactive", "The customer group is not active.")
)

// SlabRequest is one distance band. to_km null means "and beyond" and is
// allowed on the last slab only.
type SlabRequest struct {
	FromKM        *float64         `json:"from_km"`
	ToKM          *float64         `json:"to_km"`
	MinimumCharge *decimal.Decimal `json:"minimum_charge"`
}

// PriceVersionRequest is one new price version. effective_from is optional
// (now when omitted). transport_fee, visit_fee and slabs are required on a
// ROAMING Zone default sheet and refused everywhere else.
type PriceVersionRequest struct {
	EffectiveFrom *time.Time       `json:"effective_from,omitempty"`
	PriceType     string           `json:"price_type"`
	PricePerUnit  *decimal.Decimal `json:"price_per_unit"`
	TransportFee  *decimal.Decimal `json:"transport_fee,omitempty"`
	VisitFee      *decimal.Decimal `json:"visit_fee,omitempty"`
	Slabs         []SlabRequest    `json:"slabs,omitempty"`
	Note          string           `json:"note,omitempty"`
}

// CreatePriceSheetRequest creates a Zone default sheet (user_group_id
// omitted) or a customer-group override with its first price version.
type CreatePriceSheetRequest struct {
	Channel     string     `json:"channel"`
	UserGroupID *uuid.UUID `json:"user_group_id,omitempty"`
	PriceVersionRequest
}

// PublishPriceVersionRequest adds a price version to an existing sheet.
type PublishPriceVersionRequest struct {
	ExpectedVersion *int64 `json:"expected_version"`
	PriceVersionRequest
}

// PriceSheetStatusRequest switches a group override on or off. reason is
// required to switch off.
type PriceSheetStatusRequest struct {
	ExpectedVersion *int64 `json:"expected_version"`
	Status          string `json:"status"`
	Reason          string `json:"reason"`
}

type SlabView struct {
	FromKM        float64  `json:"from_km"`
	ToKM          *float64 `json:"to_km"`
	MinimumCharge string   `json:"minimum_charge"`
}

type PriceVersionView struct {
	PriceVersion    int64      `json:"price_version"`
	EffectiveFrom   time.Time  `json:"effective_from"`
	TariffType      string     `json:"tariff_type"`
	PriceType       string     `json:"price_type"`
	Units           *string    `json:"units"`
	PricePerUnit    string     `json:"price_per_unit"`
	Currency        string     `json:"currency"`
	TransportFee    *string    `json:"transport_fee"`
	VisitFee        *string    `json:"visit_fee"`
	Slabs           []SlabView `json:"slabs"`
	Note            *string    `json:"note"`
	CreatedByUserID uuid.UUID  `json:"created_by_user_id"`
	CreatedAt       time.Time  `json:"created_at"`
}

// PriceSheetView is one sheet. Current is the version in force now (null if
// the first version is still scheduled); Scheduled lists the versions that
// will take over later, soonest first.
type PriceSheetView struct {
	ID                 uuid.UUID          `json:"id"`
	ZoneID             uuid.UUID          `json:"zone_id"`
	Channel            string             `json:"channel"`
	UserGroupID        *uuid.UUID         `json:"user_group_id"`
	IsGroupOverride    bool               `json:"is_group_override"`
	Status             string             `json:"status"`
	StatusReason       *string            `json:"status_reason"`
	Version            int64              `json:"version"`
	LatestPriceVersion int64              `json:"latest_price_version"`
	Current            *PriceVersionView  `json:"current"`
	Scheduled          []PriceVersionView `json:"scheduled"`
	CreatedByUserID    uuid.UUID          `json:"created_by_user_id"`
	UpdatedByUserID    uuid.UUID          `json:"updated_by_user_id"`
	CreatedAt          time.Time          `json:"created_at"`
	UpdatedAt          time.Time          `json:"updated_at"`
}

// PriceSheetFilter narrows ListZonePriceSheets. Empty values mean all.
type PriceSheetFilter struct {
	Channel string
	Status  string
}

type PriceVersionPage struct {
	Items      []PriceVersionView `json:"items"`
	NextCursor *string            `json:"next_cursor"`
}

type sheetRow struct {
	ID                 uuid.UUID  `gorm:"column:id;type:uuid;primaryKey"`
	CPOID              uuid.UUID  `gorm:"column:cpo_id;type:uuid"`
	ZoneID             uuid.UUID  `gorm:"column:zone_id;type:uuid"`
	Channel            string     `gorm:"column:channel"`
	UserGroupID        *uuid.UUID `gorm:"column:user_group_id;type:uuid"`
	Status             string     `gorm:"column:status"`
	StatusReason       *string    `gorm:"column:status_reason"`
	Version            int64      `gorm:"column:version"`
	LatestPriceVersion int64      `gorm:"column:latest_price_version"`
	CreatedByUserID    uuid.UUID  `gorm:"column:created_by_user_id;type:uuid"`
	UpdatedByUserID    uuid.UUID  `gorm:"column:updated_by_user_id;type:uuid"`
	CreatedAt          time.Time  `gorm:"column:created_at"`
	UpdatedAt          time.Time  `gorm:"column:updated_at"`
}

func (sheetRow) TableName() string { return "cow_zone_price_sheets" }

type versionRow struct {
	SheetID         uuid.UUID        `gorm:"column:sheet_id;type:uuid;primaryKey"`
	PriceVersion    int64            `gorm:"column:price_version;primaryKey"`
	CPOID           uuid.UUID        `gorm:"column:cpo_id;type:uuid"`
	Channel         string           `gorm:"column:channel"`
	IsGroupOverride bool             `gorm:"column:is_group_override"`
	EffectiveFrom   time.Time        `gorm:"column:effective_from"`
	TariffType      string           `gorm:"column:tariff_type"`
	PriceType       string           `gorm:"column:price_type"`
	Units           *string          `gorm:"column:units"`
	PricePerUnit    decimal.Decimal  `gorm:"column:price_per_unit"`
	Currency        string           `gorm:"column:currency"`
	TransportFee    *decimal.Decimal `gorm:"column:transport_fee"`
	VisitFee        *decimal.Decimal `gorm:"column:visit_fee"`
	Note            *string          `gorm:"column:note"`
	CreatedByUserID uuid.UUID        `gorm:"column:created_by_user_id;type:uuid"`
	CreatedAt       time.Time        `gorm:"column:created_at"`
}

func (versionRow) TableName() string { return "cow_zone_price_versions" }

type slabRow struct {
	SheetID       uuid.UUID       `gorm:"column:sheet_id;type:uuid;primaryKey"`
	PriceVersion  int64           `gorm:"column:price_version;primaryKey"`
	Ordinal       int             `gorm:"column:ordinal;primaryKey"`
	CPOID         uuid.UUID       `gorm:"column:cpo_id;type:uuid"`
	FromMeters    int             `gorm:"column:from_meters"`
	ToMeters      *int            `gorm:"column:to_meters"`
	MinimumCharge decimal.Decimal `gorm:"column:minimum_charge"`
}

func (slabRow) TableName() string { return "cow_zone_price_slabs" }

// priceInput is a validated PriceVersionRequest.
type priceInput struct {
	effectiveFrom time.Time
	priceType     string
	units         *string
	pricePerUnit  decimal.Decimal
	transportFee  *decimal.Decimal
	visitFee      *decimal.Decimal
	slabs         []slabInput
	note          *string
}

type slabInput struct {
	fromMeters    int
	toMeters      *int
	minimumCharge decimal.Decimal
}

func validChannel(channel string) bool { return channel == ChannelFixed || channel == ChannelRoaming }

// unitsFor is the only unit each price type may have (same shapes as
// constants.SupportedChargingTariff).
func unitsFor(priceType string) (*string, bool) {
	switch constants.PriceType(priceType) {
	case constants.PriceTypeEnergy:
		return ptr(string(constants.UnitKWh)), true
	case constants.PriceTypeTime:
		return ptr(string(constants.UnitMinutes)), true
	case constants.PriceTypeSession:
		return nil, true
	default:
		return nil, false
	}
}

func hasScale(value decimal.Decimal, places int32) bool { return value.Equal(value.Round(places)) }

func validAmount(value *decimal.Decimal) bool {
	return value != nil && !value.IsNegative() && value.LessThanOrEqual(maxAmount) && hasScale(*value, 2)
}

// kmToMeters turns a km value with at most 3 decimals into whole meters.
func kmToMeters(km float64) (int, bool) {
	if math.IsNaN(km) || math.IsInf(km, 0) || km < 0 || km > MaxSlabKM {
		return 0, false
	}
	meters := km * 1000
	rounded := math.Round(meters)
	if math.Abs(meters-rounded) > 1e-6 {
		return 0, false
	}
	return int(rounded), true
}

// validatePriceRequest checks shape only. now is the server clock; a
// missing or slightly past effective_from starts now.
func validatePriceRequest(request PriceVersionRequest, channel string, groupOverride bool, now time.Time) (priceInput, error) {
	input := priceInput{effectiveFrom: now}
	if request.EffectiveFrom != nil {
		at := request.EffectiveFrom.UTC().Truncate(time.Microsecond)
		switch {
		case at.Before(now.Add(-PastTolerance)):
			return priceInput{}, apiError(http.StatusBadRequest, "effective_from_in_past", "effective_from cannot be in the past; omit it to start now.")
		case at.After(now.Add(ScheduleHorizon)):
			return priceInput{}, apiError(http.StatusBadRequest, "effective_from_too_far", "effective_from can be at most 366 days ahead.")
		case at.After(now):
			input.effectiveFrom = at
		}
	}
	priceType := strings.TrimSpace(request.PriceType)
	units, ok := unitsFor(priceType)
	if !ok {
		return priceInput{}, apiError(http.StatusBadRequest, "invalid_price_type", "price_type must be energy, time or sessions.")
	}
	if channel == ChannelRoaming && priceType != string(constants.PriceTypeEnergy) {
		return priceInput{}, apiError(http.StatusBadRequest, "roaming_price_type_energy_only", "ROAMING is priced per kWh only; price_type must be energy.")
	}
	input.priceType, input.units = priceType, units
	if request.PricePerUnit == nil || request.PricePerUnit.IsNegative() || request.PricePerUnit.GreaterThan(maxPricePerUnit) || !hasScale(*request.PricePerUnit, 4) {
		return priceInput{}, apiError(http.StatusBadRequest, "invalid_price_per_unit", "price_per_unit must be between 0 and 10000 with at most 4 decimals.")
	}
	input.pricePerUnit = *request.PricePerUnit
	note := strings.TrimSpace(request.Note)
	if note != "" {
		if len(note) > maxNoteBytes || !utf8.ValidString(note) {
			return priceInput{}, apiError(http.StatusBadRequest, "invalid_note", "note must contain at most 500 UTF-8 bytes.")
		}
		input.note = &note
	}
	carriesVisit := channel == ChannelRoaming && !groupOverride
	if !carriesVisit {
		if request.TransportFee != nil || request.VisitFee != nil {
			return priceInput{}, apiError(http.StatusBadRequest, "fees_not_allowed", "transport_fee and visit_fee belong to a ROAMING zone default sheet only.")
		}
		if len(request.Slabs) > 0 {
			return priceInput{}, apiError(http.StatusBadRequest, "slabs_not_allowed", "Distance slabs belong to a ROAMING zone default sheet only.")
		}
		return input, nil
	}
	if !validAmount(request.TransportFee) {
		return priceInput{}, apiError(http.StatusBadRequest, "invalid_transport_fee", "transport_fee is required: 0 to 100000 with at most 2 decimals.")
	}
	if !validAmount(request.VisitFee) {
		return priceInput{}, apiError(http.StatusBadRequest, "invalid_visit_fee", "visit_fee is required: 0 to 100000 with at most 2 decimals.")
	}
	input.transportFee, input.visitFee = request.TransportFee, request.VisitFee
	slabs, err := validateSlabs(request.Slabs)
	if err != nil {
		return priceInput{}, err
	}
	input.slabs = slabs
	return input, nil
}

// validateSlabs requires 1 to 20 contiguous bands starting at 0 km, each
// ending after it starts; only the last may be open-ended (to_km null).
func validateSlabs(slabs []SlabRequest) ([]slabInput, error) {
	invalid := func(index int, message string) error {
		return apiError(http.StatusBadRequest, "invalid_slabs", fmt.Sprintf("slabs[%d]: %s", index, message))
	}
	if len(slabs) == 0 || len(slabs) > MaxSlabs {
		return nil, apiError(http.StatusBadRequest, "invalid_slabs", "slabs must contain 1 to 20 distance bands.")
	}
	result := make([]slabInput, 0, len(slabs))
	expectedFrom := 0
	for index, slab := range slabs {
		if slab.FromKM == nil {
			return nil, invalid(index, "from_km is required.")
		}
		from, ok := kmToMeters(*slab.FromKM)
		if !ok {
			return nil, invalid(index, "from_km must be 0 to 1000 with at most 3 decimals.")
		}
		if from != expectedFrom {
			if index == 0 {
				return nil, invalid(index, "the first band must start at 0 km.")
			}
			return nil, invalid(index, "from_km must equal the previous band's to_km.")
		}
		var to *int
		if slab.ToKM == nil {
			if index != len(slabs)-1 {
				return nil, invalid(index, "only the last band may leave to_km empty.")
			}
		} else {
			value, ok := kmToMeters(*slab.ToKM)
			if !ok {
				return nil, invalid(index, "to_km must be 0 to 1000 with at most 3 decimals.")
			}
			if value <= from {
				return nil, invalid(index, "to_km must be greater than from_km.")
			}
			to = &value
			expectedFrom = value
		}
		if !validAmount(slab.MinimumCharge) {
			return nil, invalid(index, "minimum_charge is required: 0 to 100000 with at most 2 decimals.")
		}
		result = append(result, slabInput{fromMeters: from, toMeters: to, minimumCharge: *slab.MinimumCharge})
	}
	return result, nil
}

func lockSheet(tx *gorm.DB, cpoID, sheetID uuid.UUID) (sheetRow, error) {
	var rows []sheetRow
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("cpo_id = ? AND id = ?", cpoID, sheetID).Find(&rows).Error; err != nil {
		return sheetRow{}, fmt.Errorf("lock price sheet: %w", err)
	}
	if len(rows) != 1 {
		return sheetRow{}, errSheetNotFound
	}
	return rows[0], nil
}

// checkUserGroup proves the group belongs to the CPO and is active.
func checkUserGroup(tx *gorm.DB, cpoID, groupID uuid.UUID) error {
	var rows []models.UserGroup
	if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("cpo_id = ? AND id = ?", cpoID, groupID).Find(&rows).Error; err != nil {
		return fmt.Errorf("load user group: %w", err)
	}
	if len(rows) != 1 {
		return errUserGroupNotFound
	}
	if !rows[0].IsActive {
		return errUserGroupInactive
	}
	return nil
}

func insertVersion(tx *gorm.DB, sheet sheetRow, priceVersion int64, input priceInput, userID uuid.UUID, now time.Time) error {
	row := versionRow{
		SheetID: sheet.ID, PriceVersion: priceVersion, CPOID: sheet.CPOID, Channel: sheet.Channel,
		IsGroupOverride: sheet.UserGroupID != nil, EffectiveFrom: input.effectiveFrom, TariffType: string(constants.TariffTypeFixed),
		PriceType: input.priceType, Units: input.units, PricePerUnit: input.pricePerUnit, Currency: "INR",
		TransportFee: input.transportFee, VisitFee: input.visitFee, Note: input.note, CreatedByUserID: userID, CreatedAt: now,
	}
	if err := tx.Create(&row).Error; err != nil {
		return fmt.Errorf("write price version: %w", err)
	}
	for index, slab := range input.slabs {
		record := slabRow{SheetID: sheet.ID, PriceVersion: priceVersion, Ordinal: index + 1, CPOID: sheet.CPOID,
			FromMeters: slab.fromMeters, ToMeters: slab.toMeters, MinimumCharge: slab.minimumCharge}
		if err := tx.Create(&record).Error; err != nil {
			return fmt.Errorf("write price slab: %w", err)
		}
	}
	return nil
}

// previousPrice is the price version a new one follows, for the audit log.
func previousPrice(tx *gorm.DB, sheet sheetRow, priceVersion int64) (models.JSONB, error) {
	var row versionRow
	if err := tx.First(&row, "sheet_id = ? AND price_version = ?", sheet.ID, priceVersion).Error; err != nil {
		return nil, fmt.Errorf("load previous price version: %w", err)
	}
	fields := models.JSONB{"price_per_unit": row.PricePerUnit.StringFixed(4)}
	if row.TransportFee != nil && row.VisitFee != nil {
		fields["transport_fee"], fields["visit_fee"] = row.TransportFee.StringFixed(2), row.VisitFee.StringFixed(2)
	}
	return fields, nil
}

func priceAuditDetails(sheet sheetRow, priceVersion int64, input priceInput) models.JSONB {
	details := models.JSONB{
		"zone_id": sheet.ZoneID.String(), "channel": sheet.Channel, "sheet_version": sheet.Version,
		"price_version": priceVersion, "effective_from": input.effectiveFrom.Format(time.RFC3339Nano),
		"price_type": input.priceType, "price_per_unit": input.pricePerUnit.StringFixed(4), "slab_count": len(input.slabs),
	}
	if sheet.UserGroupID != nil {
		details["user_group_id"] = sheet.UserGroupID.String()
	}
	if input.transportFee != nil {
		details["transport_fee"] = input.transportFee.StringFixed(2)
		details["visit_fee"] = input.visitFee.StringFixed(2)
	}
	return details
}

// CreatePriceSheet creates a Zone default sheet or a customer-group override
// for one channel, with its first price version (cow.pricing.manage). A
// group override needs the Zone default sheet of that channel first.
func (service *Service) CreatePriceSheet(ctx context.Context, principal auth.Principal, zoneID uuid.UUID, request CreatePriceSheetRequest) (PriceSheetView, error) {
	ctx = requireContext(ctx)
	channel := strings.TrimSpace(request.Channel)
	if !validChannel(channel) {
		return PriceSheetView{}, apiError(http.StatusBadRequest, "invalid_channel", "channel must be FIXED or ROAMING.")
	}
	groupOverride := request.UserGroupID != nil
	if groupOverride && *request.UserGroupID == uuid.Nil {
		return PriceSheetView{}, apiError(http.StatusBadRequest, "invalid_user_group_id", "user_group_id must be a UUID.")
	}
	var result PriceSheetView
	err := service.write(ctx, principal, cpopermissions.CowPricingManage, func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error {
		input, err := validatePriceRequest(request.PriceVersionRequest, channel, groupOverride, now)
		if err != nil {
			return err
		}
		if _, err := lockZoneShare(tx, cpoID, zoneID); err != nil {
			return err
		}
		if groupOverride {
			if err := checkUserGroup(tx, cpoID, *request.UserGroupID); err != nil {
				return err
			}
			var count int64
			if err := tx.Model(&sheetRow{}).Where("cpo_id = ? AND zone_id = ? AND channel = ? AND user_group_id IS NULL", cpoID, zoneID, channel).
				Count(&count).Error; err != nil {
				return fmt.Errorf("check default price sheet: %w", err)
			}
			if count != 1 {
				return errDefaultSheetRequired
			}
		}
		sheet := sheetRow{
			ID: uuid.New(), CPOID: cpoID, ZoneID: zoneID, Channel: channel, UserGroupID: request.UserGroupID, Status: StatusActive,
			Version: 1, LatestPriceVersion: 1, CreatedByUserID: principal.UserID, UpdatedByUserID: principal.UserID, CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(&sheet).Error; err != nil {
			if code, constraint := pgConstraint(err); code == "23505" &&
				(constraint == "uq_cow_zone_price_sheets_default" || constraint == "uq_cow_zone_price_sheets_group") {
				return errSheetExists
			}
			return fmt.Errorf("write price sheet: %w", err)
		}
		if err := insertVersion(tx, sheet, 1, input, principal.UserID, now); err != nil {
			return err
		}
		if err := writeAudit(tx, cpoID, principal.UserID, "COW_PRICE_SHEET_CREATED", auditPriceSheet, sheet.ID, priceAuditDetails(sheet, 1, input), now); err != nil {
			return err
		}
		result, err = sheetView(tx, sheet, now)
		return err
	})
	return result, err
}

// PublishPriceVersion adds a price version to a sheet (cow.pricing.manage).
// It starts at effective_from (now when omitted); older versions are never
// changed. To correct a scheduled version, publish another one with the same
// effective_from: the highest price_version wins a tie.
func (service *Service) PublishPriceVersion(ctx context.Context, principal auth.Principal, sheetID uuid.UUID, request PublishPriceVersionRequest) (PriceSheetView, error) {
	ctx = requireContext(ctx)
	expected, err := expectedVersion(request.ExpectedVersion)
	if err != nil {
		return PriceSheetView{}, err
	}
	var result PriceSheetView
	err = service.write(ctx, principal, cpopermissions.CowPricingManage, func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error {
		sheet, err := lockSheetWithZone(tx, cpoID, sheetID)
		if err != nil {
			return err
		}
		if sheet.Version != expected {
			return errSheetVersion
		}
		input, err := validatePriceRequest(request.PriceVersionRequest, sheet.Channel, sheet.UserGroupID != nil, now)
		if err != nil {
			return err
		}
		priceVersion, err := nextVersion(sheet.LatestPriceVersion)
		if err != nil {
			return err
		}
		if sheet.Version, err = nextVersion(sheet.Version); err != nil {
			return err
		}
		sheet.LatestPriceVersion, sheet.UpdatedByUserID, sheet.UpdatedAt = priceVersion, principal.UserID, now
		if err := saveSheetHead(tx, sheet, expected); err != nil {
			return err
		}
		if err := insertVersion(tx, sheet, priceVersion, input, principal.UserID, now); err != nil {
			return err
		}
		details := priceAuditDetails(sheet, priceVersion, input)
		if details["previous_fields"], err = previousPrice(tx, sheet, priceVersion-1); err != nil {
			return err
		}
		if err := writeAudit(tx, cpoID, principal.UserID, "COW_PRICE_SHEET_VERSION_PUBLISHED", auditPriceSheet, sheet.ID, details, now); err != nil {
			return err
		}
		result, err = sheetView(tx, sheet, now)
		return err
	})
	return result, err
}

// SetPriceSheetStatus switches a customer-group override on or off
// (cow.pricing.manage). The Zone default sheet is always ACTIVE.
func (service *Service) SetPriceSheetStatus(ctx context.Context, principal auth.Principal, sheetID uuid.UUID, request PriceSheetStatusRequest) (PriceSheetView, error) {
	ctx = requireContext(ctx)
	expected, err := expectedVersion(request.ExpectedVersion)
	if err != nil {
		return PriceSheetView{}, err
	}
	status := strings.TrimSpace(request.Status)
	if status != StatusActive && status != StatusInactive {
		return PriceSheetView{}, errInvalidStatus
	}
	reason, err := normalizeReason(request.Reason, status == StatusInactive)
	if err != nil {
		return PriceSheetView{}, err
	}
	var result PriceSheetView
	err = service.write(ctx, principal, cpopermissions.CowPricingManage, func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error {
		sheet, err := lockSheetWithZone(tx, cpoID, sheetID)
		if err != nil {
			return err
		}
		if sheet.Version != expected {
			return errSheetVersion
		}
		if sheet.UserGroupID == nil {
			return errDefaultAlwaysActive
		}
		if sheet.Status == status {
			return errSheetStatusUnchanged
		}
		if status == StatusActive {
			if err := checkUserGroup(tx, cpoID, *sheet.UserGroupID); err != nil {
				return err
			}
			reason = nil
		}
		if sheet.Version, err = nextVersion(sheet.Version); err != nil {
			return err
		}
		sheet.Status, sheet.StatusReason, sheet.UpdatedByUserID, sheet.UpdatedAt = status, reason, principal.UserID, now
		if err := saveSheetHead(tx, sheet, expected); err != nil {
			return err
		}
		action := "COW_PRICE_SHEET_ACTIVATED"
		if status == StatusInactive {
			action = "COW_PRICE_SHEET_DEACTIVATED"
		}
		details := models.JSONB{"zone_id": sheet.ZoneID.String(), "channel": sheet.Channel, "sheet_version": sheet.Version,
			"user_group_id": sheet.UserGroupID.String(), "status": status}
		if reason != nil {
			details["reason"] = *reason
		}
		if err := writeAudit(tx, cpoID, principal.UserID, action, auditPriceSheet, sheet.ID, details, now); err != nil {
			return err
		}
		result, err = sheetView(tx, sheet, now)
		return err
	})
	return result, err
}

// lockSheetWithZone keeps the documented lock order: Zone (SHARE) before
// the sheet (UPDATE). A missing or other-CPO sheet answers 404.
func lockSheetWithZone(tx *gorm.DB, cpoID, sheetID uuid.UUID) (sheetRow, error) {
	var zoneIDs []uuid.UUID
	if err := tx.Raw(`SELECT zone_id FROM cow_zone_price_sheets WHERE cpo_id = ? AND id = ?`, cpoID, sheetID).Scan(&zoneIDs).Error; err != nil {
		return sheetRow{}, fmt.Errorf("find price sheet: %w", err)
	}
	if len(zoneIDs) != 1 {
		return sheetRow{}, errSheetNotFound
	}
	if _, err := lockZoneShare(tx, cpoID, zoneIDs[0]); err != nil {
		return sheetRow{}, err
	}
	return lockSheet(tx, cpoID, sheetID)
}

func saveSheetHead(tx *gorm.DB, sheet sheetRow, previous int64) error {
	result := tx.Model(&sheetRow{}).Where("cpo_id = ? AND id = ? AND version = ?", sheet.CPOID, sheet.ID, previous).
		Select("status", "status_reason", "version", "latest_price_version", "updated_by_user_id", "updated_at").Updates(&sheet)
	if result.Error != nil {
		return fmt.Errorf("write price sheet: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return errSheetVersion
	}
	return nil
}

// GetPriceSheet returns one sheet of the caller's CPO (cow.pricing.read).
func (service *Service) GetPriceSheet(ctx context.Context, principal auth.Principal, sheetID uuid.UUID) (PriceSheetView, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowPricingRead)
	if err != nil {
		return PriceSheetView{}, err
	}
	database := service.database.WithContext(ctx)
	var rows []sheetRow
	if err := database.Where("cpo_id = ? AND id = ?", cpoID, sheetID).Find(&rows).Error; err != nil {
		return PriceSheetView{}, fmt.Errorf("load price sheet: %w", err)
	}
	if len(rows) != 1 {
		return PriceSheetView{}, errSheetNotFound
	}
	return sheetView(database, rows[0], service.now())
}

// ListZonePriceSheets returns every sheet of a Zone (cow.pricing.read):
// the FIXED default, the ROAMING default, then group overrides, each channel
// in that order. Filter by channel and status.
func (service *Service) ListZonePriceSheets(ctx context.Context, principal auth.Principal, zoneID uuid.UUID, filter PriceSheetFilter) ([]PriceSheetView, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowPricingRead)
	if err != nil {
		return nil, err
	}
	channel := strings.TrimSpace(filter.Channel)
	if channel != "" && !validChannel(channel) {
		return nil, apiError(http.StatusBadRequest, "invalid_channel", "channel must be FIXED or ROAMING.")
	}
	status := strings.TrimSpace(filter.Status)
	if status != "" && status != StatusActive && status != StatusInactive {
		return nil, errInvalidStatus
	}
	database := service.database.WithContext(ctx)
	if _, err := loadZone(database, cpoID, zoneID); err != nil {
		return nil, err
	}
	query := database.Where("cpo_id = ? AND zone_id = ?", cpoID, zoneID)
	if channel != "" {
		query = query.Where("channel = ?", channel)
	}
	if status != "" {
		query = query.Where("status = ?", status)
	}
	var rows []sheetRow
	if err := query.Order("channel ASC, (user_group_id IS NOT NULL) ASC, created_at ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list price sheets: %w", err)
	}
	return sheetViews(database, rows, service.now())
}

// ListPriceVersions pages every price version of a sheet, newest
// price_version first (cow.pricing.read).
func (service *Service) ListPriceVersions(ctx context.Context, principal auth.Principal, sheetID uuid.UUID, limit int, cursor string) (PriceVersionPage, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowPricingRead)
	if err != nil {
		return PriceVersionPage{}, err
	}
	size, err := pageLimit(limit)
	if err != nil {
		return PriceVersionPage{}, err
	}
	before, hasCursor, err := decodeVersionCursor(cursor)
	if err != nil {
		return PriceVersionPage{}, err
	}
	database := service.database.WithContext(ctx)
	var count int64
	if err := database.Model(&sheetRow{}).Where("cpo_id = ? AND id = ?", cpoID, sheetID).Count(&count).Error; err != nil {
		return PriceVersionPage{}, fmt.Errorf("load price sheet: %w", err)
	}
	if count != 1 {
		return PriceVersionPage{}, errSheetNotFound
	}
	query := database.Where("cpo_id = ? AND sheet_id = ?", cpoID, sheetID)
	if hasCursor {
		query = query.Where("price_version < ?", before)
	}
	var rows []versionRow
	if err := query.Order("price_version DESC").Limit(size + 1).Find(&rows).Error; err != nil {
		return PriceVersionPage{}, fmt.Errorf("list price versions: %w", err)
	}
	page := PriceVersionPage{}
	if len(rows) > size {
		rows = rows[:size]
		page.NextCursor = encodeVersionCursor(rows[size-1].PriceVersion)
	}
	page.Items, err = versionViews(database, rows)
	if err != nil {
		return PriceVersionPage{}, err
	}
	return page, nil
}

func sheetView(database *gorm.DB, row sheetRow, now time.Time) (PriceSheetView, error) {
	views, err := sheetViews(database, []sheetRow{row}, now)
	if err != nil {
		return PriceSheetView{}, err
	}
	return views[0], nil
}

// sheetViews loads, per sheet, the version in force at now and the versions
// that will still take over later.
func sheetViews(database *gorm.DB, rows []sheetRow, now time.Time) ([]PriceSheetView, error) {
	views := make([]PriceSheetView, 0, len(rows))
	if len(rows) == 0 {
		return views, nil
	}
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	var current []versionRow
	if err := database.Raw(`SELECT DISTINCT ON (sheet_id) * FROM cow_zone_price_versions
        WHERE cpo_id = ? AND sheet_id IN ? AND effective_from <= ?
        ORDER BY sheet_id, effective_from DESC, price_version DESC`, rows[0].CPOID, ids, now).Scan(&current).Error; err != nil {
		return nil, fmt.Errorf("load current price versions: %w", err)
	}
	var future []versionRow
	if err := database.Where("cpo_id = ? AND sheet_id IN ? AND effective_from > ?", rows[0].CPOID, ids, now).
		Order("effective_from ASC, price_version DESC").Find(&future).Error; err != nil {
		return nil, fmt.Errorf("load scheduled price versions: %w", err)
	}
	// Of several versions with the same effective_from only the highest
	// price_version will ever apply.
	scheduledRows := make([]versionRow, 0, len(future))
	seen := map[string]bool{}
	for _, row := range future {
		key := row.SheetID.String() + "|" + row.EffectiveFrom.UTC().Format(time.RFC3339Nano)
		if seen[key] {
			continue
		}
		seen[key] = true
		scheduledRows = append(scheduledRows, row)
	}
	all := append(append([]versionRow{}, current...), scheduledRows...)
	allViews, err := versionViews(database, all)
	if err != nil {
		return nil, err
	}
	currentBySheet := map[uuid.UUID]PriceVersionView{}
	for index := range current {
		currentBySheet[current[index].SheetID] = allViews[index]
	}
	scheduledBySheet := map[uuid.UUID][]PriceVersionView{}
	for index, row := range scheduledRows {
		scheduledBySheet[row.SheetID] = append(scheduledBySheet[row.SheetID], allViews[len(current)+index])
	}
	for _, row := range rows {
		view := PriceSheetView{
			ID: row.ID, ZoneID: row.ZoneID, Channel: row.Channel, UserGroupID: row.UserGroupID, IsGroupOverride: row.UserGroupID != nil,
			Status: row.Status, StatusReason: row.StatusReason, Version: row.Version, LatestPriceVersion: row.LatestPriceVersion,
			Scheduled: scheduledBySheet[row.ID], CreatedByUserID: row.CreatedByUserID, UpdatedByUserID: row.UpdatedByUserID,
			CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
		}
		if view.Scheduled == nil {
			view.Scheduled = []PriceVersionView{}
		}
		if currentView, ok := currentBySheet[row.ID]; ok {
			view.Current = &currentView
		}
		views = append(views, view)
	}
	return views, nil
}

func versionViews(database *gorm.DB, rows []versionRow) ([]PriceVersionView, error) {
	views := make([]PriceVersionView, 0, len(rows))
	if len(rows) == 0 {
		return views, nil
	}
	slabs, err := loadSlabs(database, rows)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		view := PriceVersionView{
			PriceVersion: row.PriceVersion, EffectiveFrom: row.EffectiveFrom, TariffType: row.TariffType, PriceType: row.PriceType,
			Units: row.Units, PricePerUnit: row.PricePerUnit.StringFixed(4), Currency: strings.TrimSpace(row.Currency),
			Slabs: []SlabView{}, Note: row.Note, CreatedByUserID: row.CreatedByUserID, CreatedAt: row.CreatedAt,
		}
		if row.TransportFee != nil {
			view.TransportFee = ptr(row.TransportFee.StringFixed(2))
		}
		if row.VisitFee != nil {
			view.VisitFee = ptr(row.VisitFee.StringFixed(2))
		}
		for _, slab := range slabs[versionKey{row.SheetID, row.PriceVersion}] {
			item := SlabView{FromKM: float64(slab.FromMeters) / 1000, MinimumCharge: slab.MinimumCharge.StringFixed(2)}
			if slab.ToMeters != nil {
				item.ToKM = ptr(float64(*slab.ToMeters) / 1000)
			}
			view.Slabs = append(view.Slabs, item)
		}
		views = append(views, view)
	}
	return views, nil
}

type versionKey struct {
	sheetID      uuid.UUID
	priceVersion int64
}

// loadSlabs returns the slabs of the given versions, in band order.
func loadSlabs(database *gorm.DB, rows []versionRow) (map[versionKey][]slabRow, error) {
	result := map[versionKey][]slabRow{}
	pairs := make([][]any, 0, len(rows))
	for _, row := range rows {
		if row.Channel == ChannelRoaming && !row.IsGroupOverride {
			pairs = append(pairs, []any{row.SheetID, row.PriceVersion})
		}
	}
	if len(pairs) == 0 {
		return result, nil
	}
	var slabs []slabRow
	if err := database.Where("cpo_id = ? AND (sheet_id, price_version) IN ?", rows[0].CPOID, pairs).
		Order("sheet_id, price_version, ordinal").Find(&slabs).Error; err != nil {
		return nil, fmt.Errorf("load price slabs: %w", err)
	}
	for _, slab := range slabs {
		key := versionKey{slab.SheetID, slab.PriceVersion}
		result[key] = append(result[key], slab)
	}
	return result, nil
}
