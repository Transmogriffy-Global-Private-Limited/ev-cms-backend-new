package driverduty

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cow"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const recentDutyCount = 10

func staffAuthorize(ctx context.Context, database *gorm.DB, principal auth.Principal, permission string) (uuid.UUID, error) {
	if database == nil {
		return uuid.Nil, errInternal
	}
	if err := cow.Authorize(ctx, database, principal, permission); err != nil {
		return uuid.Nil, err
	}
	return *principal.CPOID, nil
}

// rosterJoin is a roster row with the Driver account columns. Its fields are
// flat on purpose: GORM Scan does not fill an embedded rosterRow here.
type rosterJoin struct {
	CPOID               uuid.UUID  `gorm:"column:cpo_id"`
	DriverID            uuid.UUID  `gorm:"column:driver_id"`
	ApplicationID       *uuid.UUID `gorm:"column:application_id"`
	Status              string     `gorm:"column:status"`
	Version             int64      `gorm:"column:version"`
	ActivatedAt         time.Time  `gorm:"column:activated_at"`
	ActivatedByUserID   *uuid.UUID `gorm:"column:activated_by_user_id"`
	SuspendedAt         *time.Time `gorm:"column:suspended_at"`
	SuspendedByUserID   *uuid.UUID `gorm:"column:suspended_by_user_id"`
	SuspensionReason    *string    `gorm:"column:suspension_reason"`
	ModeSwitchAllowed   bool       `gorm:"column:mode_switch_allowed"`
	ModeSwitchChangedAt *time.Time `gorm:"column:mode_switch_changed_at"`
	ModeSwitchChangedBy *uuid.UUID `gorm:"column:mode_switch_changed_by_user_id"`
	UpdatedAt           time.Time  `gorm:"column:updated_at"`
	DriverEmail         string     `gorm:"column:driver_email"`
	DriverFullName      string     `gorm:"column:driver_full_name"`
	DriverPhone         *string    `gorm:"column:driver_phone"`
	DriverAccountStatus string     `gorm:"column:driver_account_status"`
}

func (rosterJoin) TableName() string { return "cow_driver_workforce" }

func rosterQuery(database *gorm.DB, cpoID uuid.UUID) *gorm.DB {
	return database.Table("cow_driver_workforce w").
		Select(`w.cpo_id, w.driver_id, w.application_id, w.status, w.version, w.activated_at, w.activated_by_user_id,
            w.suspended_at, w.suspended_by_user_id, w.suspension_reason, w.mode_switch_allowed, w.mode_switch_changed_at,
            w.mode_switch_changed_by_user_id, w.updated_at, a.email AS driver_email, a.full_name AS driver_full_name,
            COALESCE(NULLIF(btrim(a.phone), ''), app.phone) AS driver_phone, a.status AS driver_account_status`).
		Joins("JOIN cow_driver_accounts a ON a.cpo_id = w.cpo_id AND a.id = w.driver_id").
		Joins("LEFT JOIN cow_driver_applications app ON app.cpo_id = w.cpo_id AND app.id = w.application_id").
		Where("w.cpo_id = ?", cpoID)
}

func driverSummary(row rosterJoin) DriverSummary {
	return DriverSummary{
		ID:            row.DriverID,
		Email:         row.DriverEmail,
		FullName:      row.DriverFullName,
		Phone:         row.DriverPhone,
		AccountStatus: row.DriverAccountStatus,
	}
}

func staffSessionView(session sessionRow, now time.Time) StaffSessionView {
	return StaffSessionView{SessionView: sessionView(session, now), EndedByUserID: session.EndedByUserID}
}

func staffActions(status string, onDuty bool) []string {
	if status == StatusSuspended {
		return []string{ActionReinstate}
	}
	if onDuty {
		return []string{ActionEndDuty, ActionSuspend}
	}
	return []string{ActionSuspend}
}

func validRosterStatus(status string) bool {
	return status == StatusActive || status == StatusSuspended
}

// ListRoster pages the CPO's Drivers (cow.drivers.read), most recently changed
// first. OnDuty filters on a shift that is open and not past its deadline.
func (service *Service) ListRoster(ctx context.Context, principal auth.Principal, filter RosterFilter) (RosterPage, error) {
	ctx = requireContext(ctx)
	cpoID, err := staffAuthorize(ctx, service.database, principal, cpopermissions.CowDriversRead)
	if err != nil {
		return RosterPage{}, err
	}
	size, err := pageLimit(filter.Limit)
	if err != nil {
		return RosterPage{}, err
	}
	for _, status := range filter.Statuses {
		if !validRosterStatus(status) {
			return RosterPage{}, apiError(http.StatusBadRequest, "invalid_status", "status must be ACTIVE or SUSPENDED.")
		}
	}
	search := strings.TrimSpace(filter.Query)
	if len(search) > maxQueryBytes {
		return RosterPage{}, apiError(http.StatusBadRequest, "invalid_query", "q must be at most 200 bytes.")
	}
	at, id, hasCursor, err := decodeCursor(filter.Cursor)
	if err != nil {
		return RosterPage{}, err
	}
	now := service.now()
	query := rosterQuery(service.database.WithContext(ctx), cpoID)
	if len(filter.Statuses) > 0 {
		query = query.Where("w.status IN ?", filter.Statuses)
	}
	if search != "" {
		pattern := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.ToLower(search)) + "%"
		query = query.Where("(lower(a.email) LIKE ? OR lower(a.full_name) LIKE ?)", pattern, pattern)
	}
	openShift := "EXISTS (SELECT 1 FROM cow_driver_duty_sessions d WHERE d.cpo_id = w.cpo_id AND d.driver_id = w.driver_id AND d.ended_at IS NULL AND d.max_end_at > ?)"
	if filter.OnDuty != nil {
		if *filter.OnDuty {
			query = query.Where(openShift, now)
		} else {
			query = query.Where("NOT "+openShift, now)
		}
	}
	if hasCursor {
		query = query.Where("(w.updated_at, w.driver_id) < (?, ?)", at, id)
	}
	var rows []rosterJoin
	if err := query.Order("w.updated_at DESC, w.driver_id DESC").Limit(size + 1).Scan(&rows).Error; err != nil {
		return RosterPage{}, fmt.Errorf("list driver roster: %w", err)
	}
	page := RosterPage{Items: make([]RosterSummary, 0, len(rows))}
	if len(rows) > size {
		rows = rows[:size]
		last := rows[len(rows)-1]
		page.NextCursor = encodeCursor(last.UpdatedAt, last.DriverID)
	}
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.DriverID)
	}
	open := map[uuid.UUID]sessionRow{}
	if len(ids) > 0 {
		var sessions []sessionRow
		if err := service.database.WithContext(ctx).Where("cpo_id = ? AND driver_id IN ? AND ended_at IS NULL AND max_end_at > ?", cpoID, ids, now).
			Find(&sessions).Error; err != nil {
			return RosterPage{}, fmt.Errorf("load open duty: %w", err)
		}
		for _, session := range sessions {
			open[session.DriverID] = session
		}
	}
	for _, row := range rows {
		item := RosterSummary{
			Driver: driverSummary(row), Status: row.Status, Version: row.Version,
			ActivatedAt: row.ActivatedAt, SuspendedAt: row.SuspendedAt, ModeSwitchAllowed: row.ModeSwitchAllowed, UpdatedAt: row.UpdatedAt,
		}
		if session, ok := open[row.DriverID]; ok {
			item.OnDuty, item.DutyStartedAt, item.DutyAutoEndAt = true, ptr(session.StartedAt), ptr(session.MaxEndAt)
		}
		page.Items = append(page.Items, item)
	}
	return page, nil
}

func (service *Service) detail(database *gorm.DB, cpoID, driverID uuid.UUID, now time.Time) (StaffDriverDetail, error) {
	var rows []rosterJoin
	if err := rosterQuery(database, cpoID).Where("w.driver_id = ?", driverID).Scan(&rows).Error; err != nil {
		return StaffDriverDetail{}, fmt.Errorf("load driver roster: %w", err)
	}
	if len(rows) != 1 {
		return StaffDriverDetail{}, errDriverNotFound
	}
	row := rows[0]
	minutes, err := policyMinutes(database, cpoID)
	if err != nil {
		return StaffDriverDetail{}, err
	}
	recent, _, err := service.sessions(database, cpoID, driverID, recentDutyCount, "")
	if err != nil {
		return StaffDriverDetail{}, err
	}
	detail := StaffDriverDetail{
		Driver: driverSummary(row), ApplicationID: row.ApplicationID, Status: row.Status, Version: row.Version,
		ActivatedAt: row.ActivatedAt, ActivatedByUserID: row.ActivatedByUserID,
		SuspendedAt: row.SuspendedAt, SuspendedByUserID: row.SuspendedByUserID, SuspensionReason: row.SuspensionReason,
		ModeSwitchAllowed: row.ModeSwitchAllowed, ModeSwitchChangedAt: row.ModeSwitchChangedAt, ModeSwitchChangedByUserID: row.ModeSwitchChangedBy,
		UpdatedAt: row.UpdatedAt, RecentDuty: make([]StaffSessionView, 0, len(recent)), MaxContinuousDuty: minutes,
	}
	for _, session := range recent {
		view := staffSessionView(session, now)
		if view.EndedAt == nil {
			detail.Duty = &view
		}
		detail.RecentDuty = append(detail.RecentDuty, view)
	}
	detail.AllowedActions = staffActions(row.Status, detail.Duty != nil)
	if detail.Profile, err = loadProfile(database, cpoID, driverID); err != nil {
		return StaffDriverDetail{}, err
	}
	return detail, nil
}

// GetRosterDriver returns one Driver of the caller's CPO (cow.drivers.read)
// with the open shift and the latest ten shifts. Version is the
// expected_version for the next staff action.
func (service *Service) GetRosterDriver(ctx context.Context, principal auth.Principal, driverID uuid.UUID) (StaffDriverDetail, error) {
	ctx = requireContext(ctx)
	cpoID, err := staffAuthorize(ctx, service.database, principal, cpopermissions.CowDriversRead)
	if err != nil {
		return StaffDriverDetail{}, err
	}
	return service.detail(service.database.WithContext(ctx), cpoID, driverID, service.now())
}

// ListDriverDuty pages one Driver's shifts, newest first (cow.drivers.read).
func (service *Service) ListDriverDuty(ctx context.Context, principal auth.Principal, driverID uuid.UUID, limit int, cursor string) (StaffDutyPage, error) {
	ctx = requireContext(ctx)
	cpoID, err := staffAuthorize(ctx, service.database, principal, cpopermissions.CowDriversRead)
	if err != nil {
		return StaffDutyPage{}, err
	}
	database := service.database.WithContext(ctx)
	var count int64
	if err := database.Model(&rosterRow{}).Where("cpo_id = ? AND driver_id = ?", cpoID, driverID).Count(&count).Error; err != nil {
		return StaffDutyPage{}, fmt.Errorf("load driver roster: %w", err)
	}
	if count != 1 {
		return StaffDutyPage{}, errDriverNotFound
	}
	rows, next, err := service.sessions(database, cpoID, driverID, limit, cursor)
	if err != nil {
		return StaffDutyPage{}, err
	}
	now := service.now()
	page := StaffDutyPage{Items: make([]StaffSessionView, 0, len(rows)), NextCursor: next}
	for _, row := range rows {
		page.Items = append(page.Items, staffSessionView(row, now))
	}
	return page, nil
}

// staffAction runs one staff change on a roster row: CPO lock, grant and
// permission recheck, roster lock, expected_version fence, expired shift
// closed, then apply.
func (service *Service) staffAction(ctx context.Context, principal auth.Principal, permission string, driverID uuid.UUID,
	request StaffActionRequest, reasonRequired bool, apply func(*gorm.DB, *rosterRow, *string, time.Time) error) (StaffDriverDetail, error) {
	ctx = requireContext(ctx)
	cpoID, err := staffAuthorize(ctx, service.database, principal, permission)
	if err != nil {
		return StaffDriverDetail{}, err
	}
	expected, err := expectedVersion(request.ExpectedVersion)
	if err != nil {
		return StaffDriverDetail{}, err
	}
	reason, err := normalizeReason(request.Reason, reasonRequired)
	if err != nil {
		return StaffDriverDetail{}, err
	}
	if driverID == uuid.Nil {
		return StaffDriverDetail{}, errDriverNotFound
	}
	now := service.now()
	var result StaffDriverDetail
	err = service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		ok, err := lockCowCPO(tx, cpoID)
		if err != nil {
			return err
		}
		if !ok {
			return errForbidden
		}
		if err := cow.Authorize(ctx, tx, principal, permission); err != nil {
			return err
		}
		roster, found, err := lockRoster(tx, cpoID, driverID)
		if err != nil {
			return err
		}
		if !found {
			return errDriverNotFound
		}
		if roster.Version != expected {
			return errVersionConflict
		}
		if err := apply(tx, &roster, reason, now); err != nil {
			return err
		}
		result, err = service.detail(tx, cpoID, driverID, now)
		return err
	})
	if err != nil {
		return StaffDriverDetail{}, asAPIError(err)
	}
	return result, nil
}

// EndDriverDuty ends a Driver's open shift (cow.drivers.manage). reason is
// required and shown to the Driver as end_note.
func (service *Service) EndDriverDuty(ctx context.Context, principal auth.Principal, driverID uuid.UUID, request StaffActionRequest) (StaffDriverDetail, error) {
	return service.staffAction(ctx, principal, cpopermissions.CowDriversManage, driverID, request, true,
		func(tx *gorm.DB, roster *rosterRow, reason *string, now time.Time) error {
			session, open, err := closeExpired(tx, roster, now)
			if err != nil {
				return err
			}
			if !open {
				return errDutyNotActive
			}
			actor := principal.UserID
			if err := endSession(tx, &session, EndStaff, &actor, reason, now); err != nil {
				return err
			}
			if err := bumpRoster(tx, roster, now); err != nil {
				return err
			}
			if err := service.publish(tx, notify.DriverDutyEnded, roster.CPOID, roster.DriverID, session.ID.String(),
				models.JSONB{"session_id": session.ID.String(), "end_reason": *session.EndReason}); err != nil {
				return err
			}
			return writeAudit(tx, *roster, "COW_DRIVER_DUTY_ENDED", &actor, models.JSONB{
				"session_id": session.ID.String(), "end_reason": EndStaff, "reason": *reason, "actor": "CPO_STAFF",
			}, now)
		})
}

// SuspendDriver stops a Driver from working (cow.drivers.suspend) and ends an
// open shift as SUSPENDED. reason is required and shown to the Driver. It does
// not touch the login account: the Driver can still sign in and see why.
func (service *Service) SuspendDriver(ctx context.Context, principal auth.Principal, driverID uuid.UUID, request StaffActionRequest) (StaffDriverDetail, error) {
	return service.staffAction(ctx, principal, cpopermissions.CowDriversSuspend, driverID, request, true,
		func(tx *gorm.DB, roster *rosterRow, reason *string, now time.Time) error {
			if roster.Status != StatusActive {
				return apiError(http.StatusConflict, "invalid_driver_transition", "The driver is already suspended.")
			}
			session, open, err := closeExpired(tx, roster, now)
			if err != nil {
				return err
			}
			actor := principal.UserID
			details := models.JSONB{"reason": *reason, "from_status": StatusActive, "to_status": StatusSuspended}
			if open {
				if err := endSession(tx, &session, EndSuspended, &actor, reason, now); err != nil {
					return err
				}
				details["ended_session_id"] = session.ID.String()
			}
			// A suspended Driver loses their Unit (end_reason DRIVER_SUSPENDED).
			unitRemoved, err := cowfleet.EndDriverAssignmentsTx(tx, roster.CPOID, roster.DriverID, actor, now)
			if err != nil {
				return err
			}
			roster.Status, roster.SuspendedAt, roster.SuspendedByUserID, roster.SuspensionReason = StatusSuspended, &now, &actor, reason
			if err := bumpRoster(tx, roster, now); err != nil {
				return err
			}
			if err := service.publish(tx, notify.DriverAccountSuspended, roster.CPOID, roster.DriverID, roster.DriverID.String(),
				models.JSONB{"shift_ended": open, "unit_removed": unitRemoved}); err != nil {
				return err
			}
			return writeAudit(tx, *roster, "COW_DRIVER_SUSPENDED", &actor, details, now)
		})
}

// ReinstateDriver lets a suspended Driver work again (cow.drivers.suspend).
func (service *Service) ReinstateDriver(ctx context.Context, principal auth.Principal, driverID uuid.UUID, request StaffActionRequest) (StaffDriverDetail, error) {
	return service.staffAction(ctx, principal, cpopermissions.CowDriversSuspend, driverID, request, false,
		func(tx *gorm.DB, roster *rosterRow, reason *string, now time.Time) error {
			if roster.Status != StatusSuspended {
				return apiError(http.StatusConflict, "invalid_driver_transition", "The driver is not suspended.")
			}
			actor := principal.UserID
			details := models.JSONB{"from_status": StatusSuspended, "to_status": StatusActive, "previous_reason": *roster.SuspensionReason}
			if reason != nil {
				details["reason"] = *reason
			}
			roster.Status, roster.SuspendedAt, roster.SuspendedByUserID, roster.SuspensionReason = StatusActive, nil, nil, nil
			if err := bumpRoster(tx, roster, now); err != nil {
				return err
			}
			if err := service.publish(tx, notify.DriverAccountReinstated, roster.CPOID, roster.DriverID, roster.DriverID.String(), nil); err != nil {
				return err
			}
			return writeAudit(tx, *roster, "COW_DRIVER_REINSTATED", &actor, details, now)
		})
}

// SetDriverModeSwitch turns a Driver's mode-switch toggle on or off
// (cow.drivers.manage; ADR 0018 rule 3). allowed is required; reason is
// required both ways (3 to 1000 bytes) and goes to the audit row. Turning it
// off blocks only the Driver's future switches: the Unit keeps its mode. The
// value belongs to the Driver and survives unassign, suspend and reinstate.
// Asking for the value already set answers 409 mode_switch_unchanged.
// The roster version moves on, like every staff action.
func (service *Service) SetDriverModeSwitch(ctx context.Context, principal auth.Principal, driverID uuid.UUID, request ModeSwitchRequest) (StaffDriverDetail, error) {
	return service.staffAction(ctx, principal, cpopermissions.CowDriversManage, driverID,
		StaffActionRequest{ExpectedVersion: request.ExpectedVersion, Reason: request.Reason}, true,
		func(tx *gorm.DB, roster *rosterRow, reason *string, now time.Time) error {
			if request.Allowed == nil {
				return apiError(http.StatusBadRequest, "invalid_allowed", "allowed (true or false) is required.")
			}
			allowed := *request.Allowed
			if roster.ModeSwitchAllowed == allowed {
				return errModeSwitchUnchanged
			}
			actor := principal.UserID
			roster.ModeSwitchAllowed, roster.ModeSwitchChangedAt, roster.ModeSwitchChangedByUserID = allowed, &now, &actor
			if err := bumpRoster(tx, roster, now); err != nil {
				return err
			}
			if err := service.publish(tx, notify.DriverModeSwitchChanged, roster.CPOID, roster.DriverID, roster.DriverID.String(),
				models.JSONB{"mode_switch_allowed": allowed}); err != nil {
				return err
			}
			return writeAudit(tx, *roster, "COW_DRIVER_MODE_SWITCH_CHANGED", &actor, models.JSONB{
				"mode_switch_allowed": allowed, "previous_mode_switch_allowed": !allowed, "reason": *reason, "actor": "CPO_STAFF",
			}, now)
		})
}

func policyView(rows []policyRow) PolicyView {
	if len(rows) == 0 {
		return PolicyView{MaxContinuousDutyMinutes: DefaultMaxContinuousDutyMinutes, IsDefault: true}
	}
	row := rows[0]
	return PolicyView{MaxContinuousDutyMinutes: row.MaxContinuousDutyMinutes, Version: row.Version,
		UpdatedAt: ptr(row.UpdatedAt), UpdatedByUserID: row.UpdatedByUserID}
}

// GetDutyPolicy returns the CPO's duty policy (cow.system.settings.read).
func (service *Service) GetDutyPolicy(ctx context.Context, principal auth.Principal) (PolicyView, error) {
	ctx = requireContext(ctx)
	cpoID, err := staffAuthorize(ctx, service.database, principal, cpopermissions.CowSystemSettingsRead)
	if err != nil {
		return PolicyView{}, err
	}
	var rows []policyRow
	if err := service.database.WithContext(ctx).Where("cpo_id = ?", cpoID).Find(&rows).Error; err != nil {
		return PolicyView{}, fmt.Errorf("load duty policy: %w", err)
	}
	return policyView(rows), nil
}

// UpdateDutyPolicy sets the CPO's max continuous duty, 60 to 1440 minutes
// (cow.system.settings.manage). expected_version is 0 while the default is in
// use. Shifts already started keep their deadline.
func (service *Service) UpdateDutyPolicy(ctx context.Context, principal auth.Principal, request PolicyRequest) (PolicyView, error) {
	ctx = requireContext(ctx)
	cpoID, err := staffAuthorize(ctx, service.database, principal, cpopermissions.CowSystemSettingsManage)
	if err != nil {
		return PolicyView{}, err
	}
	expected, err := expectedVersion(request.ExpectedVersion)
	if err != nil {
		return PolicyView{}, err
	}
	if request.MaxContinuousDutyMinutes == nil || *request.MaxContinuousDutyMinutes < MinMaxContinuousDutyMinutes || *request.MaxContinuousDutyMinutes > MaxMaxContinuousDutyMinutes {
		return PolicyView{}, apiError(http.StatusBadRequest, "invalid_duty_policy", "max_continuous_duty_minutes must be between 60 and 1440.")
	}
	minutes := *request.MaxContinuousDutyMinutes
	now := service.now()
	var result PolicyView
	err = service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		ok, err := lockCowCPO(tx, cpoID)
		if err != nil {
			return err
		}
		if !ok {
			return errForbidden
		}
		if err := cow.Authorize(ctx, tx, principal, cpopermissions.CowSystemSettingsManage); err != nil {
			return err
		}
		actor := principal.UserID
		var previous any = DefaultMaxContinuousDutyMinutes
		if expected == 0 {
			row := policyRow{CPOID: cpoID, MaxContinuousDutyMinutes: minutes, Version: 1, UpdatedByUserID: &actor, CreatedAt: now, UpdatedAt: now}
			created := tx.Exec(`INSERT INTO cow_duty_policies (cpo_id, max_continuous_duty_minutes, version, updated_by_user_id, created_at, updated_at)
                VALUES (?, ?, 1, ?, ?, ?) ON CONFLICT (cpo_id) DO NOTHING`, cpoID, minutes, actor, now, now)
			if created.Error != nil {
				return fmt.Errorf("create duty policy: %w", created.Error)
			}
			if created.RowsAffected != 1 {
				return errPolicyConflict
			}
			result = policyView([]policyRow{row})
		} else {
			var rows []policyRow
			if err := tx.Raw(`SELECT * FROM cow_duty_policies WHERE cpo_id = ? FOR UPDATE`, cpoID).Scan(&rows).Error; err != nil {
				return fmt.Errorf("lock duty policy: %w", err)
			}
			if len(rows) != 1 || rows[0].Version != expected {
				return errPolicyConflict
			}
			row := rows[0]
			previous = row.MaxContinuousDutyMinutes
			row.MaxContinuousDutyMinutes, row.Version, row.UpdatedByUserID, row.UpdatedAt = minutes, row.Version+1, &actor, now
			if err := tx.Model(&policyRow{}).Where("cpo_id = ? AND version = ?", cpoID, expected).
				Select("max_continuous_duty_minutes", "version", "updated_by_user_id", "updated_at").Updates(&row).Error; err != nil {
				return fmt.Errorf("update duty policy: %w", err)
			}
			result = policyView([]policyRow{row})
		}
		record := models.AuditLog{
			ID: uuid.New(), CPOID: &cpoID, UserID: &actor, Action: "COW_DUTY_POLICY_UPDATED", Entity: auditPolicy,
			EntityID: &cpoID, CreatedAt: now,
			Details: models.JSONB{"from_minutes": previous, "to_minutes": minutes, "policy_version": result.Version},
		}
		if err := tx.Create(&record).Error; err != nil {
			return fmt.Errorf("audit duty policy: %w", err)
		}
		return nil
	})
	if err != nil {
		return PolicyView{}, asAPIError(err)
	}
	return result, nil
}
