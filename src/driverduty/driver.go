package driverduty

import (
	"context"
	"fmt"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func (service *Service) validDriver(principal driverauth.Principal) bool {
	return service != nil && service.database != nil && principal.CPOID != uuid.Nil && principal.DriverID != uuid.Nil
}

func sessionView(session sessionRow, now time.Time) SessionView {
	view := SessionView{
		ID: session.ID, StartedAt: session.StartedAt, AutoEndAt: session.MaxEndAt,
		EndedAt: session.EndedAt, EndReason: session.EndReason, EndNote: session.EndNote,
		DurationMinutes: durationMinutes(session, now),
	}
	// An open shift past its deadline is shown as ended even before the worker
	// writes it.
	if session.EndedAt == nil && !now.Before(session.MaxEndAt) {
		view.EndedAt, view.EndReason = ptr(session.MaxEndAt), ptr(EndMaxDuration)
	}
	return view
}

func workView(roster *rosterRow, open *sessionRow, minutes int, now time.Time) WorkView {
	view := WorkView{WorkStatus: WorkStatusNotApproved, MaxContinuousDutyMinutes: minutes, AllowedActions: []string{}}
	if roster == nil {
		return view
	}
	view.WorkStatus, view.Version, view.ActivatedAt = roster.Status, ptr(roster.Version), ptr(roster.ActivatedAt)
	view.SuspendedAt, view.SuspensionReason = roster.SuspendedAt, roster.SuspensionReason
	if open != nil && now.Before(open.MaxEndAt) {
		view.Duty = &DutyView{ID: open.ID, StartedAt: open.StartedAt, AutoEndAt: open.MaxEndAt, MinutesOnDuty: durationMinutes(*open, now)}
		view.AllowedActions = []string{ActionEndDuty}
	} else if roster.Status == StatusActive {
		view.AllowedActions = []string{ActionStartDuty}
	}
	return view
}

// GetOwnWork returns whether the Driver may work, the open shift and the CPO's
// max continuous duty. It never writes.
func (service *Service) GetOwnWork(ctx context.Context, principal driverauth.Principal) (WorkView, error) {
	if !service.validDriver(principal) {
		return WorkView{}, errForbidden
	}
	database := service.database.WithContext(requireContext(ctx))
	now := service.now()
	minutes, err := policyMinutes(database, principal.CPOID)
	if err != nil {
		return WorkView{}, err
	}
	var rows []rosterRow
	if err := database.Where("cpo_id = ? AND driver_id = ?", principal.CPOID, principal.DriverID).Find(&rows).Error; err != nil {
		return WorkView{}, fmt.Errorf("load driver roster: %w", err)
	}
	if len(rows) == 0 {
		return workView(nil, nil, minutes, now), nil
	}
	session, open, err := openSession(database, principal.CPOID, principal.DriverID)
	if err != nil {
		return WorkView{}, err
	}
	if !open {
		return workView(&rows[0], nil, minutes, now), nil
	}
	return workView(&rows[0], &session, minutes, now), nil
}

// driverGate locks CPO, Driver account and roster row, in that order, and
// closes an expired shift.
func driverGate(tx *gorm.DB, principal driverauth.Principal, now time.Time) (rosterRow, bool, sessionRow, bool, error) {
	ok, err := lockCowCPO(tx, principal.CPOID)
	if err != nil {
		return rosterRow{}, false, sessionRow{}, false, err
	}
	if !ok {
		return rosterRow{}, false, sessionRow{}, false, errDriverUnavail
	}
	var statuses []string
	if err := tx.Raw(`SELECT status FROM cow_driver_accounts WHERE cpo_id = ? AND id = ? FOR UPDATE`,
		principal.CPOID, principal.DriverID).Scan(&statuses).Error; err != nil {
		return rosterRow{}, false, sessionRow{}, false, fmt.Errorf("lock driver account: %w", err)
	}
	if len(statuses) != 1 || statuses[0] != accountActive {
		return rosterRow{}, false, sessionRow{}, false, errDriverUnavail
	}
	roster, found, err := lockRoster(tx, principal.CPOID, principal.DriverID)
	if err != nil || !found {
		return roster, found, sessionRow{}, false, err
	}
	session, open, err := closeExpired(tx, &roster, now)
	return roster, true, session, open, err
}

// StartOwnDuty starts a shift. The deadline is now + the CPO's max continuous
// duty at this moment; a later policy change does not move it.
func (service *Service) StartOwnDuty(ctx context.Context, principal driverauth.Principal) (WorkView, error) {
	if !service.validDriver(principal) {
		return WorkView{}, errForbidden
	}
	now := service.now()
	var result WorkView
	err := service.database.WithContext(requireContext(ctx)).Transaction(func(tx *gorm.DB) error {
		roster, found, _, open, err := driverGate(tx, principal, now)
		if err != nil {
			return err
		}
		if !found {
			return errNotApproved
		}
		if roster.Status != StatusActive {
			return errSuspended
		}
		if open {
			return errDutyActive
		}
		minutes, err := policyMinutes(tx, principal.CPOID)
		if err != nil {
			return err
		}
		session := sessionRow{
			ID: uuid.New(), CPOID: principal.CPOID, DriverID: principal.DriverID,
			StartedAt: now, MaxEndAt: now.Add(time.Duration(minutes) * time.Minute), CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(&session).Error; err != nil {
			return fmt.Errorf("start duty: %w", err)
		}
		if err := bumpRoster(tx, &roster, now); err != nil {
			return err
		}
		if err := service.publish(tx, notify.OfficeDriverDutyChanged, principal.CPOID, principal.DriverID, session.ID.String(),
			models.JSONB{"state": "STARTED", "session_id": session.ID.String()}); err != nil {
			return err
		}
		if err := writeAudit(tx, roster, "COW_DRIVER_DUTY_STARTED", nil, models.JSONB{
			"session_id": session.ID.String(), "max_end_at": session.MaxEndAt, "actor": "DRIVER",
		}, now); err != nil {
			return err
		}
		result = workView(&roster, &session, minutes, now)
		return nil
	})
	if err != nil {
		return WorkView{}, asAPIError(err)
	}
	return result, nil
}

// EndOwnDuty ends the Driver's open shift.
func (service *Service) EndOwnDuty(ctx context.Context, principal driverauth.Principal) (WorkView, error) {
	if !service.validDriver(principal) {
		return WorkView{}, errForbidden
	}
	now := service.now()
	var result WorkView
	err := service.database.WithContext(requireContext(ctx)).Transaction(func(tx *gorm.DB) error {
		roster, found, session, open, err := driverGate(tx, principal, now)
		if err != nil {
			return err
		}
		if !found || !open {
			return errDutyNotActive
		}
		if err := endSession(tx, &session, EndDriver, nil, nil, now); err != nil {
			return err
		}
		if err := bumpRoster(tx, &roster, now); err != nil {
			return err
		}
		if err := service.publish(tx, notify.OfficeDriverDutyChanged, principal.CPOID, principal.DriverID, session.ID.String(),
			models.JSONB{"state": "ENDED", "session_id": session.ID.String(), "end_reason": *session.EndReason}); err != nil {
			return err
		}
		if err := writeAudit(tx, roster, "COW_DRIVER_DUTY_ENDED", nil, models.JSONB{
			"session_id": session.ID.String(), "end_reason": *session.EndReason, "actor": "DRIVER",
		}, now); err != nil {
			return err
		}
		minutes, err := policyMinutes(tx, principal.CPOID)
		if err != nil {
			return err
		}
		result = workView(&roster, nil, minutes, now)
		return nil
	})
	if err != nil {
		return WorkView{}, asAPIError(err)
	}
	return result, nil
}

// ListOwnDuty pages the Driver's shifts, newest first.
func (service *Service) ListOwnDuty(ctx context.Context, principal driverauth.Principal, limit int, cursor string) (DutyPage, error) {
	if !service.validDriver(principal) {
		return DutyPage{}, errForbidden
	}
	rows, next, err := service.sessions(service.database.WithContext(requireContext(ctx)), principal.CPOID, principal.DriverID, limit, cursor)
	if err != nil {
		return DutyPage{}, err
	}
	now := service.now()
	page := DutyPage{Items: make([]SessionView, 0, len(rows)), NextCursor: next}
	for _, row := range rows {
		page.Items = append(page.Items, sessionView(row, now))
	}
	return page, nil
}

func (service *Service) sessions(database *gorm.DB, cpoID, driverID uuid.UUID, limit int, cursor string) ([]sessionRow, *string, error) {
	size, err := pageLimit(limit)
	if err != nil {
		return nil, nil, err
	}
	at, id, hasCursor, err := decodeCursor(cursor)
	if err != nil {
		return nil, nil, err
	}
	query := database.Where("cpo_id = ? AND driver_id = ?", cpoID, driverID)
	if hasCursor {
		query = query.Where("(started_at, id) < (?, ?)", at, id)
	}
	var rows []sessionRow
	if err := query.Order("started_at DESC, id DESC").Limit(size + 1).Find(&rows).Error; err != nil {
		return nil, nil, fmt.Errorf("list duty: %w", err)
	}
	var next *string
	if len(rows) > size {
		rows = rows[:size]
		last := rows[len(rows)-1]
		next = encodeCursor(last.StartedAt, last.ID)
	}
	return rows, next, nil
}
