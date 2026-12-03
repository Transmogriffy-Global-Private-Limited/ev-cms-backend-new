package cowfleet

import (
	"context"
	"database/sql/driver"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	maxMakeModelBytes = 100
	auditVehicle      = "cow_service_vehicle"
	dateLayout        = "2006-01-02"
)

var (
	registrationPattern = regexp.MustCompile(`^[A-Z0-9]{6,12}$`)

	errVehicleNotFound = apiError(http.StatusNotFound, "vehicle_not_found", "The vehicle was not found.")
	errVehicleVersion  = apiError(http.StatusConflict, "vehicle_version_conflict", "The vehicle changed; read it again before retrying.")
	errVehicleTaken    = apiError(http.StatusConflict, "vehicle_registration_taken", "Another vehicle of this CPO already has this registration number.")
	errVehicleRetired  = apiError(http.StatusConflict, "vehicle_retired", "The vehicle is retired.")
	errVehicleInUnit   = apiError(http.StatusConflict, "vehicle_in_unit", "The vehicle is part of a live unit; retire the unit or replace its vehicle first.")
)

// VehicleRequest is the body of create and update. Update replaces every
// field and needs expected_version. Dates are YYYY-MM-DD or null.
type VehicleRequest struct {
	ExpectedVersion     *int64  `json:"expected_version,omitempty"`
	RegistrationNumber  string  `json:"registration_number"`
	Make                string  `json:"make"`
	Model               string  `json:"model"`
	InsuranceValidUntil *string `json:"insurance_valid_until"`
	FitnessValidUntil   *string `json:"fitness_valid_until"`
}

// StatusRequest is the body of the vehicle and Unit status and retire calls.
// Status is ACTIVE or MAINTENANCE for SetVehicleStatus and SetUnitStatus and
// is ignored by retire. reason is required except when returning to ACTIVE.
type StatusRequest struct {
	ExpectedVersion *int64 `json:"expected_version"`
	Status          string `json:"status,omitempty"`
	Reason          string `json:"reason"`
}

// UnitRef names the live Unit a vehicle or charger belongs to.
type UnitRef struct {
	ID   uuid.UUID `json:"id"`
	Code string    `json:"code"`
}

type VehicleView struct {
	ID                  uuid.UUID  `json:"id"`
	RegistrationNumber  string     `json:"registration_number"`
	Make                string     `json:"make"`
	Model               string     `json:"model"`
	InsuranceValidUntil *string    `json:"insurance_valid_until"`
	FitnessValidUntil   *string    `json:"fitness_valid_until"`
	InsuranceExpired    bool       `json:"insurance_expired"`
	FitnessExpired      bool       `json:"fitness_expired"`
	Status              string     `json:"status"`
	StatusReason        *string    `json:"status_reason"`
	Unit                *UnitRef   `json:"unit"`
	Version             int64      `json:"version"`
	CreatedByUserID     uuid.UUID  `json:"created_by_user_id"`
	UpdatedByUserID     uuid.UUID  `json:"updated_by_user_id"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
	RetiredAt           *time.Time `json:"retired_at"`
}

type VehiclePage struct {
	Items      []VehicleView `json:"items"`
	NextCursor *string       `json:"next_cursor"`
}

// VehicleFilter: statuses (ACTIVE, MAINTENANCE, RETIRED; default all), q
// (registration, make or model), in_unit (true or false).
type VehicleFilter struct {
	Statuses []string
	Query    string
	InUnit   *bool
	Limit    int
	Cursor   string
}

type vehicleRow struct {
	ID                  uuid.UUID  `gorm:"column:id;type:uuid;primaryKey"`
	CPOID               uuid.UUID  `gorm:"column:cpo_id;type:uuid"`
	RegistrationNumber  string     `gorm:"column:registration_number"`
	Make                string     `gorm:"column:make"`
	Model               string     `gorm:"column:model"`
	InsuranceValidUntil *civilDate `gorm:"column:insurance_valid_until;type:date"`
	FitnessValidUntil   *civilDate `gorm:"column:fitness_valid_until;type:date"`
	Status              string     `gorm:"column:status"`
	StatusReason        *string    `gorm:"column:status_reason"`
	Version             int64      `gorm:"column:version"`
	CreatedByUserID     uuid.UUID  `gorm:"column:created_by_user_id;type:uuid"`
	UpdatedByUserID     uuid.UUID  `gorm:"column:updated_by_user_id;type:uuid"`
	CreatedAt           time.Time  `gorm:"column:created_at"`
	UpdatedAt           time.Time  `gorm:"column:updated_at"`
	RetiredAt           *time.Time `gorm:"column:retired_at"`
}

func (vehicleRow) TableName() string { return "cow_service_vehicles" }

type vehicleInput struct {
	registration string
	make         string
	model        string
	insurance    *civilDate
	fitness      *civilDate
}

// NormalizeRegistration uppercases and drops spaces, hyphens and dots, so
// "WB 02 AB-1234" becomes "WB02AB1234".
func NormalizeRegistration(value string) string {
	return strings.ToUpper(strings.NewReplacer(" ", "", "-", "", ".", "", "\t", "").Replace(strings.TrimSpace(value)))
}

// civilDate is a calendar date. It is written as "YYYY-MM-DD" text so the
// session time zone can never shift it.
type civilDate time.Time

func (d civilDate) Value() (driver.Value, error) { return time.Time(d).Format(dateLayout), nil }

func (d *civilDate) Scan(src any) error {
	switch value := src.(type) {
	case time.Time:
		*d = civilDate(time.Date(value.Year(), value.Month(), value.Day(), 0, 0, 0, 0, time.UTC))
		return nil
	case string:
		parsed, err := time.Parse(dateLayout, value)
		*d = civilDate(parsed)
		return err
	case []byte:
		parsed, err := time.Parse(dateLayout, string(value))
		*d = civilDate(parsed)
		return err
	}
	return fmt.Errorf("civilDate: cannot scan %T", src)
}

func parseDate(value *string, field string) (*civilDate, error) {
	if value == nil || strings.TrimSpace(*value) == "" {
		return nil, nil
	}
	parsed, err := time.Parse(dateLayout, strings.TrimSpace(*value))
	if err != nil || parsed.Year() < 2000 || parsed.Year() > 2100 {
		return nil, apiError(http.StatusBadRequest, "invalid_date", field+" must be a date YYYY-MM-DD between 2000 and 2100.")
	}
	date := civilDate(parsed)
	return &date, nil
}

func validateVehicleRequest(request VehicleRequest) (vehicleInput, error) {
	registration := NormalizeRegistration(request.RegistrationNumber)
	if !registrationPattern.MatchString(registration) {
		return vehicleInput{}, apiError(http.StatusBadRequest, "invalid_registration_number", "registration_number must be 6 to 12 letters and digits.")
	}
	makeName, model := strings.TrimSpace(request.Make), strings.TrimSpace(request.Model)
	if makeName == "" || len(makeName) > maxMakeModelBytes || !utf8.ValidString(makeName) {
		return vehicleInput{}, apiError(http.StatusBadRequest, "invalid_make", "make must contain 1 to 100 UTF-8 bytes.")
	}
	if model == "" || len(model) > maxMakeModelBytes || !utf8.ValidString(model) {
		return vehicleInput{}, apiError(http.StatusBadRequest, "invalid_model", "model must contain 1 to 100 UTF-8 bytes.")
	}
	insurance, err := parseDate(request.InsuranceValidUntil, "insurance_valid_until")
	if err != nil {
		return vehicleInput{}, err
	}
	fitness, err := parseDate(request.FitnessValidUntil, "fitness_valid_until")
	if err != nil {
		return vehicleInput{}, err
	}
	return vehicleInput{registration: registration, make: makeName, model: model, insurance: insurance, fitness: fitness}, nil
}

func formatDate(value *civilDate) *string {
	if value == nil {
		return nil
	}
	return ptr(time.Time(*value).Format(dateLayout))
}

// expired is true once the validity date is before today's date in IST.
func expired(value *civilDate, now time.Time) bool {
	if value == nil {
		return false
	}
	return *formatDate(value) < now.In(indiaZone).Format(dateLayout)
}

var indiaZone = time.FixedZone("IST", 5*60*60+30*60)

func mapVehicleWriteError(err error) error {
	code, constraint := pgConstraint(err)
	if code == "23505" && constraint == "uq_cow_service_vehicles_registration" {
		return errVehicleTaken
	}
	return fmt.Errorf("write vehicle: %w", err)
}

func lockVehicle(tx *gorm.DB, cpoID, vehicleID uuid.UUID) (vehicleRow, error) {
	var rows []vehicleRow
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("cpo_id = ? AND id = ?", cpoID, vehicleID).Find(&rows).Error; err != nil {
		return vehicleRow{}, fmt.Errorf("lock vehicle: %w", err)
	}
	if len(rows) != 1 {
		return vehicleRow{}, errVehicleNotFound
	}
	return rows[0], nil
}

func saveVehicle(tx *gorm.DB, row vehicleRow, previous int64) error {
	result := tx.Model(&vehicleRow{}).Where("cpo_id = ? AND id = ? AND version = ?", row.CPOID, row.ID, previous).
		Select("registration_number", "make", "model", "insurance_valid_until", "fitness_valid_until", "status", "status_reason",
			"version", "updated_by_user_id", "updated_at", "retired_at").Updates(&row)
	if result.Error != nil {
		return mapVehicleWriteError(result.Error)
	}
	if result.RowsAffected != 1 {
		return errVehicleVersion
	}
	return nil
}

func vehicleAuditDetails(row vehicleRow) models.JSONB {
	return models.JSONB{
		"vehicle_version": row.Version, "registration_number": row.RegistrationNumber, "make": row.Make, "model": row.Model,
		"insurance_valid_until": formatDate(row.InsuranceValidUntil), "fitness_valid_until": formatDate(row.FitnessValidUntil), "status": row.Status,
	}
}

// liveUnitFor returns the live Unit holding the vehicle or charger, if any.
func liveUnitFor(database *gorm.DB, cpoID uuid.UUID, column string, id uuid.UUID) (*UnitRef, error) {
	var refs []UnitRef
	if err := database.Raw(`SELECT id, code FROM cow_units WHERE cpo_id = ? AND `+column+` = ? AND status <> 'RETIRED'`, cpoID, id).Scan(&refs).Error; err != nil {
		return nil, fmt.Errorf("load live unit: %w", err)
	}
	if len(refs) == 0 {
		return nil, nil
	}
	return &refs[0], nil
}

func (service *Service) vehicleViews(database *gorm.DB, cpoID uuid.UUID, rows []vehicleRow, now time.Time) ([]VehicleView, error) {
	views := make([]VehicleView, 0, len(rows))
	if len(rows) == 0 {
		return views, nil
	}
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	var units []struct {
		ID        uuid.UUID `gorm:"column:id"`
		Code      string    `gorm:"column:code"`
		VehicleID uuid.UUID `gorm:"column:vehicle_id"`
	}
	if err := database.Raw(`SELECT id, code, vehicle_id FROM cow_units WHERE cpo_id = ? AND vehicle_id IN ? AND status <> 'RETIRED'`, cpoID, ids).
		Scan(&units).Error; err != nil {
		return nil, fmt.Errorf("load vehicle units: %w", err)
	}
	unitByVehicle := map[uuid.UUID]UnitRef{}
	for _, unit := range units {
		unitByVehicle[unit.VehicleID] = UnitRef{ID: unit.ID, Code: unit.Code}
	}
	for _, row := range rows {
		view := VehicleView{
			ID: row.ID, RegistrationNumber: row.RegistrationNumber, Make: row.Make, Model: row.Model,
			InsuranceValidUntil: formatDate(row.InsuranceValidUntil), FitnessValidUntil: formatDate(row.FitnessValidUntil),
			InsuranceExpired: expired(row.InsuranceValidUntil, now), FitnessExpired: expired(row.FitnessValidUntil, now),
			Status: row.Status, StatusReason: row.StatusReason, Version: row.Version,
			CreatedByUserID: row.CreatedByUserID, UpdatedByUserID: row.UpdatedByUserID, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, RetiredAt: row.RetiredAt,
		}
		if unit, ok := unitByVehicle[row.ID]; ok {
			view.Unit = &unit
		}
		views = append(views, view)
	}
	return views, nil
}

func (service *Service) vehicleView(database *gorm.DB, cpoID, vehicleID uuid.UUID, now time.Time) (VehicleView, error) {
	var rows []vehicleRow
	if err := database.Where("cpo_id = ? AND id = ?", cpoID, vehicleID).Find(&rows).Error; err != nil {
		return VehicleView{}, fmt.Errorf("load vehicle: %w", err)
	}
	if len(rows) != 1 {
		return VehicleView{}, errVehicleNotFound
	}
	views, err := service.vehicleViews(database, cpoID, rows, now)
	if err != nil {
		return VehicleView{}, err
	}
	return views[0], nil
}

// ListVehicles pages the CPO's service vehicles, most recently changed first
// (cow.fleet.read).
func (service *Service) ListVehicles(ctx context.Context, principal auth.Principal, filter VehicleFilter) (VehiclePage, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowFleetRead)
	if err != nil {
		return VehiclePage{}, err
	}
	size, err := pageLimit(filter.Limit)
	if err != nil {
		return VehiclePage{}, err
	}
	for _, status := range filter.Statuses {
		if status != StatusActive && status != StatusMaintenance && status != StatusRetired {
			return VehiclePage{}, apiError(http.StatusBadRequest, "invalid_status", "status must be ACTIVE, MAINTENANCE or RETIRED.")
		}
	}
	search, err := normalizeQuery(filter.Query)
	if err != nil {
		return VehiclePage{}, err
	}
	at, id, hasCursor, err := decodeCursor(filter.Cursor)
	if err != nil {
		return VehiclePage{}, err
	}
	database := service.database.WithContext(ctx)
	query := database.Table("cow_service_vehicles v").Select("v.*").Where("v.cpo_id = ?", cpoID)
	if len(filter.Statuses) > 0 {
		query = query.Where("v.status IN ?", filter.Statuses)
	}
	if search != "" {
		pattern := likePattern(search)
		query = query.Where("(lower(v.registration_number) LIKE ? OR lower(v.make) LIKE ? OR lower(v.model) LIKE ?)", likePattern(NormalizeRegistration(search)), pattern, pattern)
	}
	inUnit := "EXISTS (SELECT 1 FROM cow_units u WHERE u.cpo_id = v.cpo_id AND u.vehicle_id = v.id AND u.status <> 'RETIRED')"
	if filter.InUnit != nil {
		if *filter.InUnit {
			query = query.Where(inUnit)
		} else {
			query = query.Where("NOT " + inUnit)
		}
	}
	if hasCursor {
		query = query.Where("(v.updated_at, v.id) < (?, ?)", at, id)
	}
	var rows []vehicleRow
	if err := query.Order("v.updated_at DESC, v.id DESC").Limit(size + 1).Scan(&rows).Error; err != nil {
		return VehiclePage{}, fmt.Errorf("list vehicles: %w", err)
	}
	page := VehiclePage{}
	if len(rows) > size {
		rows = rows[:size]
		page.NextCursor = encodeCursor(rows[size-1].UpdatedAt, rows[size-1].ID)
	}
	page.Items, err = service.vehicleViews(database, cpoID, rows, service.now())
	if err != nil {
		return VehiclePage{}, err
	}
	return page, nil
}

// GetVehicle returns one vehicle of the caller's CPO (cow.fleet.read).
func (service *Service) GetVehicle(ctx context.Context, principal auth.Principal, vehicleID uuid.UUID) (VehicleView, error) {
	ctx = requireContext(ctx)
	cpoID, err := service.authorize(ctx, principal, cpopermissions.CowFleetRead)
	if err != nil {
		return VehicleView{}, err
	}
	return service.vehicleView(service.database.WithContext(ctx), cpoID, vehicleID, service.now())
}

// CreateVehicle adds an ACTIVE vehicle at version 1 (cow.fleet.manage).
func (service *Service) CreateVehicle(ctx context.Context, principal auth.Principal, request VehicleRequest) (VehicleView, error) {
	ctx = requireContext(ctx)
	input, err := validateVehicleRequest(request)
	if err != nil {
		return VehicleView{}, err
	}
	var result VehicleView
	err = service.write(ctx, principal, cpopermissions.CowFleetManage, func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error {
		row := vehicleRow{
			ID: uuid.New(), CPOID: cpoID, RegistrationNumber: input.registration, Make: input.make, Model: input.model,
			InsuranceValidUntil: input.insurance, FitnessValidUntil: input.fitness, Status: StatusActive, Version: 1,
			CreatedByUserID: principal.UserID, UpdatedByUserID: principal.UserID, CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(&row).Error; err != nil {
			return mapVehicleWriteError(err)
		}
		if err := writeAudit(tx, cpoID, principal.UserID, "COW_VEHICLE_CREATED", auditVehicle, row.ID, vehicleAuditDetails(row), now); err != nil {
			return err
		}
		result, err = service.vehicleView(tx, cpoID, row.ID, now)
		return err
	})
	return result, err
}

// UpdateVehicle replaces a vehicle's registration, make, model and validity
// dates (cow.fleet.manage). A RETIRED vehicle cannot change.
func (service *Service) UpdateVehicle(ctx context.Context, principal auth.Principal, vehicleID uuid.UUID, request VehicleRequest) (VehicleView, error) {
	ctx = requireContext(ctx)
	expected, err := expectedVersion(request.ExpectedVersion)
	if err != nil {
		return VehicleView{}, err
	}
	input, err := validateVehicleRequest(request)
	if err != nil {
		return VehicleView{}, err
	}
	var result VehicleView
	err = service.write(ctx, principal, cpopermissions.CowFleetManage, func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error {
		row, err := lockVehicle(tx, cpoID, vehicleID)
		if err != nil {
			return err
		}
		if row.Version != expected {
			return errVehicleVersion
		}
		if row.Status == StatusRetired {
			return errVehicleRetired
		}
		previous := vehicleAuditDetails(row)
		row.RegistrationNumber, row.Make, row.Model, row.InsuranceValidUntil, row.FitnessValidUntil =
			input.registration, input.make, input.model, input.insurance, input.fitness
		if row.Version, err = nextVersion(row.Version); err != nil {
			return err
		}
		row.UpdatedByUserID, row.UpdatedAt = principal.UserID, now
		if err := saveVehicle(tx, row, expected); err != nil {
			return err
		}
		details := vehicleAuditDetails(row)
		details["previous"] = previous
		if err := writeAudit(tx, cpoID, principal.UserID, "COW_VEHICLE_UPDATED", auditVehicle, row.ID, details, now); err != nil {
			return err
		}
		result, err = service.vehicleView(tx, cpoID, row.ID, now)
		return err
	})
	return result, err
}

// SetVehicleStatus moves a vehicle between ACTIVE and MAINTENANCE
// (cow.fleet.maintenance). MAINTENANCE needs a reason. It does not change the
// Unit the vehicle is in.
func (service *Service) SetVehicleStatus(ctx context.Context, principal auth.Principal, vehicleID uuid.UUID, request StatusRequest) (VehicleView, error) {
	ctx = requireContext(ctx)
	expected, err := expectedVersion(request.ExpectedVersion)
	if err != nil {
		return VehicleView{}, err
	}
	if request.Status != StatusActive && request.Status != StatusMaintenance {
		return VehicleView{}, apiError(http.StatusBadRequest, "invalid_status", "status must be ACTIVE or MAINTENANCE.")
	}
	reason, err := normalizeReason(request.Reason, request.Status == StatusMaintenance)
	if err != nil {
		return VehicleView{}, err
	}
	var result VehicleView
	err = service.write(ctx, principal, cpopermissions.CowFleetMaintenance, func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error {
		row, err := lockVehicle(tx, cpoID, vehicleID)
		if err != nil {
			return err
		}
		if row.Version != expected {
			return errVehicleVersion
		}
		if row.Status == StatusRetired {
			return errVehicleRetired
		}
		if row.Status == request.Status {
			return apiError(http.StatusConflict, "invalid_vehicle_transition", "The vehicle already has this status.")
		}
		details := models.JSONB{"from_status": row.Status, "to_status": request.Status}
		if reason != nil {
			details["reason"] = *reason
		}
		row.Status = request.Status
		row.StatusReason = nil
		if request.Status == StatusMaintenance {
			row.StatusReason = reason
		}
		if row.Version, err = nextVersion(row.Version); err != nil {
			return err
		}
		row.UpdatedByUserID, row.UpdatedAt = principal.UserID, now
		if err := saveVehicle(tx, row, expected); err != nil {
			return err
		}
		details["vehicle_version"] = row.Version
		if err := writeAudit(tx, cpoID, principal.UserID, "COW_VEHICLE_STATUS_CHANGED", auditVehicle, row.ID, details, now); err != nil {
			return err
		}
		result, err = service.vehicleView(tx, cpoID, row.ID, now)
		return err
	})
	return result, err
}

// RetireVehicle retires a vehicle for good (cow.fleet.manage). reason is
// required. It refuses while the vehicle is in a live Unit (409
// vehicle_in_unit). The registration number becomes free for a new record.
func (service *Service) RetireVehicle(ctx context.Context, principal auth.Principal, vehicleID uuid.UUID, request StatusRequest) (VehicleView, error) {
	ctx = requireContext(ctx)
	expected, err := expectedVersion(request.ExpectedVersion)
	if err != nil {
		return VehicleView{}, err
	}
	reason, err := normalizeReason(request.Reason, true)
	if err != nil {
		return VehicleView{}, err
	}
	var result VehicleView
	err = service.write(ctx, principal, cpopermissions.CowFleetManage, func(tx *gorm.DB, cpoID uuid.UUID, now time.Time) error {
		row, err := lockVehicle(tx, cpoID, vehicleID)
		if err != nil {
			return err
		}
		if row.Version != expected {
			return errVehicleVersion
		}
		if row.Status == StatusRetired {
			return errVehicleRetired
		}
		unit, err := liveUnitFor(tx, cpoID, "vehicle_id", row.ID)
		if err != nil {
			return err
		}
		if unit != nil {
			return errVehicleInUnit
		}
		from := row.Status
		row.Status, row.StatusReason, row.RetiredAt = StatusRetired, reason, &now
		if row.Version, err = nextVersion(row.Version); err != nil {
			return err
		}
		row.UpdatedByUserID, row.UpdatedAt = principal.UserID, now
		if err := saveVehicle(tx, row, expected); err != nil {
			return err
		}
		if err := writeAudit(tx, cpoID, principal.UserID, "COW_VEHICLE_RETIRED", auditVehicle, row.ID,
			models.JSONB{"from_status": from, "reason": *reason, "vehicle_version": row.Version}, now); err != nil {
			return err
		}
		result, err = service.vehicleView(tx, cpoID, row.ID, now)
		return err
	})
	return result, err
}
