// Package activity is the CPO's activity log: who did what, in plain
// sentences, read from audit_logs. It shows what the CPO's staff did and, as
// "TransEV platform", what the platform did to this CPO. What customers and
// Drivers do for themselves is not in it.
//
// The log is read only. CPO routes call List with the staff login; the CPO
// always comes from the login. Errors are *auth.APIError.
package activity

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	defaultPage = 25
	maxPage     = 100
	// PlatformName stands for every SuperAdmin.
	PlatformName = "TransEV platform"

	WhoStaff    = "STAFF"
	WhoPlatform = "PLATFORM"
)

func apiError(status int, code, message string) *auth.APIError {
	return &auth.APIError{Status: status, Code: code, Message: message}
}

var errForbidden = apiError(http.StatusForbidden, "forbidden", "You do not have access to this operation.")

func invalidQuery(message string) error {
	return apiError(http.StatusBadRequest, "invalid_query", message)
}

// Service reads the log.
type Service struct{ database *gorm.DB }

func NewService(database *gorm.DB) *Service { return &Service{database: database} }

// Query filters the log; all filters together narrow it. From is inclusive
// and To exclusive. Areas empty is every area but SIGN_INS, which shows only
// when asked for. ChargerID, CustomerID, VanID and DriverID keep the actions
// about that one thing. Before and BeforeID page (both or neither).
type Query struct {
	From       *time.Time
	To         *time.Time
	StaffID    *uuid.UUID
	Areas      []string
	ChargerID  *uuid.UUID
	CustomerID *uuid.UUID
	VanID      *uuid.UUID
	DriverID   *uuid.UUID
	Before     *time.Time
	BeforeID   *uuid.UUID
	Limit      int
}

// Who did it. ID is null for the platform.
type Who struct {
	Type string     `json:"type"`
	ID   *uuid.UUID `json:"id"`
	Name string     `json:"name"`
}

// Subject is what an action was about, for a link. ID is null when it was not
// recorded; the thing itself may be deleted since.
type Subject struct {
	Type string     `json:"type"`
	ID   *uuid.UUID `json:"id"`
}

// Item is one action. Text is the whole sentence with the person's name;
// Reason is what the staff member typed, null when nothing was.
type Item struct {
	ID      uuid.UUID `json:"id"`
	At      time.Time `json:"at"`
	Who     Who       `json:"who"`
	Area    string    `json:"area"`
	Action  string    `json:"action"`
	Text    string    `json:"text"`
	Reason  *string   `json:"reason"`
	Changes []Change  `json:"changes"`
	Subject *Subject  `json:"subject"`
}

// Page is one page of the log, newest first.
type Page struct {
	Items        []Item     `json:"items"`
	NextBefore   *time.Time `json:"next_before"`
	NextBeforeID *uuid.UUID `json:"next_before_id"`
	HasMore      bool       `json:"has_more"`
}

func actionsOf(area string) []string {
	result := []string{}
	for name, entry := range catalog {
		if entry.area == area {
			result = append(result, name)
		}
	}
	return result
}

func known() []string {
	result := slices.Clone(hidden)
	for name := range catalog {
		result = append(result, name)
	}
	return result
}

// List reads the log (activity.read: Owner and Admin by default).
func (service *Service) List(ctx context.Context, principal auth.Principal, query Query) (Page, error) {
	if principal.Scope != constants.AuthScopeCPO || principal.CPOID == nil || *principal.CPOID == uuid.Nil {
		return Page{}, errForbidden
	}
	database := service.database.WithContext(ctx)
	access, allowed, err := auth.EvaluateCPOPermission(ctx, database, principal, cpopermissions.ActivityRead)
	if err != nil {
		return Page{}, auth.CPOAuthorizationError(err)
	}
	if !allowed {
		return Page{}, errForbidden
	}
	limit := query.Limit
	if limit == 0 {
		limit = defaultPage
	}
	switch {
	case limit < 1 || limit > maxPage:
		return Page{}, invalidQuery("limit must be between 1 and 100.")
	case (query.Before == nil) != (query.BeforeID == nil):
		return Page{}, invalidQuery("Send before and before_id together.")
	case query.From != nil && query.To != nil && !query.From.Before(*query.To):
		return Page{}, invalidQuery("from must be before to.")
	}
	cpoID := *principal.CPOID
	q := database.Where("cpo_id = ? AND user_id IS NOT NULL AND action NOT IN ?", cpoID, hidden)
	if q, err = filterAreas(q, query.Areas); err != nil {
		return Page{}, err
	}
	if query.From != nil {
		q = q.Where("created_at >= ?", query.From.UTC())
	}
	if query.To != nil {
		q = q.Where("created_at < ?", query.To.UTC())
	}
	if query.StaffID != nil {
		// Never answers for a SuperAdmin: that would name them.
		q = q.Where("user_id = ? AND action NOT IN ?", *query.StaffID, actionsOf(AreaPlatform))
	}
	if query.ChargerID != nil {
		// Older rows hold the charger's short code in place of its ID.
		q = q.Where(`(details->>'charger_id' = ? OR details->>'target_id' = ?
            OR details->>'charger_id' = (SELECT charger_id FROM chargers WHERE cpo_id = ? AND id = ?))`,
			query.ChargerID.String(), query.ChargerID.String(), cpoID, *query.ChargerID)
	}
	if query.CustomerID != nil {
		q = q.Where("((entity = 'CUSTOMER' AND entity_id = ?) OR details->>'customer_id' = ?)", *query.CustomerID, query.CustomerID.String())
	}
	if query.VanID != nil {
		id := query.VanID.String()
		q = q.Where("((entity = 'cow_unit' AND entity_id = ?) OR details->>'unit_id' = ? OR details->>'from_unit_id' = ? OR details->>'to_unit_id' = ?)", *query.VanID, id, id, id)
	}
	if query.DriverID != nil {
		q = q.Where("((entity = 'cow_driver_workforce' AND entity_id = ?) OR details->>'driver_id' = ?)", *query.DriverID, query.DriverID.String())
	}
	if query.Before != nil {
		q = q.Where("(created_at, id) < (?, ?)", query.Before.UTC(), *query.BeforeID)
	}
	var rows []models.AuditLog
	if err := q.Order("created_at DESC, id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return Page{}, fmt.Errorf("list activity: %w", err)
	}
	page := Page{Items: []Item{}}
	if len(rows) > limit {
		rows, page.HasMore = rows[:limit], true
		at, id := rows[limit-1].CreatedAt.UTC(), rows[limit-1].ID
		page.NextBefore, page.NextBeforeID = &at, &id
	}
	names, err := loadNames(database, cpoID, rows)
	if err != nil {
		return Page{}, err
	}
	customers := slices.Contains(access.Effective, cpopermissions.CustomersRead)
	for _, row := range rows {
		page.Items = append(page.Items, item(row, names, customers))
	}
	return page, nil
}

func filterAreas(q *gorm.DB, areas []string) (*gorm.DB, error) {
	if len(areas) == 0 {
		return q.Where("action NOT IN ?", actionsOf(AreaSignIns)), nil
	}
	wanted, other := []string{""}, false
	for _, area := range areas {
		area = strings.ToUpper(strings.TrimSpace(area))
		if !slices.Contains(Areas, area) {
			return nil, invalidQuery("area must be one of " + strings.Join(Areas, ", ") + ".")
		}
		if area == AreaOther {
			other = true
		}
		wanted = append(wanted, actionsOf(area)...)
	}
	if other {
		return q.Where("(action IN ? OR action NOT IN ?)", wanted, known()), nil
	}
	return q.Where("action IN ?", wanted), nil
}

func item(row models.AuditLog, names map[uuid.UUID]string, customers bool) Item {
	facts := facts{at: row.CreatedAt, entityID: row.EntityID, details: map[string]any(row.Details), names: names, customers: customers}
	entry, ok := catalog[row.Action]
	if !ok {
		// An action without a sentence still shows; a test keeps this rare.
		entry = action{area: AreaOther, text: say("did: " + plain(row.Action))}
	}
	result := Item{ID: row.ID, At: row.CreatedAt.UTC(), Area: entry.area, Action: row.Action, Changes: facts.changes(),
		Who: Who{Type: WhoStaff, ID: row.UserID, Name: facts.or(names[*row.UserID], "A former staff member")}}
	if entry.area == AreaPlatform {
		result.Who = Who{Type: WhoPlatform, Name: PlatformName}
	} else {
		for _, key := range []string{"reason", "note"} {
			if reason := facts.text(key); reason != "" {
				result.Reason = &reason
				break
			}
		}
	}
	if entry.subjectType != "" {
		result.Subject = &Subject{Type: entry.subjectType}
		if id, err := uuid.Parse(facts.text(entry.subjectKey)); err == nil {
			result.Subject.ID = &id
		}
	}
	result.Text = result.Who.Name + " " + entry.text(facts)
	return result
}

// loadNames reads the present name of every staff member, hub, charger,
// customer, van and so on the rows mention, in one query.
func loadNames(database *gorm.DB, cpoID uuid.UUID, rows []models.AuditLog) (map[uuid.UUID]string, error) {
	names, ids, users := map[uuid.UUID]string{}, []uuid.UUID{}, []uuid.UUID{}
	for _, row := range rows {
		users = append(users, *row.UserID)
		if row.EntityID != nil {
			ids = append(ids, *row.EntityID)
		}
		for _, value := range row.Details {
			if text, ok := value.(string); ok && len(text) == 36 {
				if id, err := uuid.Parse(text); err == nil {
					ids = append(ids, id)
				}
			}
		}
	}
	if len(rows) == 0 {
		return names, nil
	}
	if len(ids) == 0 {
		ids = append(ids, uuid.Nil)
	}
	var found []struct {
		ID   uuid.UUID `gorm:"column:id"`
		Name string    `gorm:"column:name"`
	}
	if err := database.Raw(`SELECT id, full_name AS name FROM users WHERE id IN @users
        UNION ALL SELECT m.id, u.full_name FROM cpo_memberships m JOIN users u ON u.id = m.user_id WHERE m.cpo_id = @cpo AND m.id IN @ids
        UNION ALL SELECT id, name FROM hubs WHERE cpo_id = @cpo AND id IN @ids
        UNION ALL SELECT id, charger_id || CASE WHEN btrim(COALESCE(charger_name, '')) <> '' THEN ' (' || charger_name || ')' ELSE '' END
            FROM chargers WHERE cpo_id = @cpo AND id IN @ids
        UNION ALL SELECT id, name FROM gsts WHERE cpo_id = @cpo AND id IN @ids
        UNION ALL SELECT id, name FROM user_groups WHERE cpo_id = @cpo AND id IN @ids
        UNION ALL SELECT id, full_name FROM customers WHERE cpo_id = @cpo AND id IN @ids
        UNION ALL SELECT id, name FROM cow_zones WHERE cpo_id = @cpo AND id IN @ids
        UNION ALL SELECT id, code FROM cow_units WHERE cpo_id = @cpo AND id IN @ids
        UNION ALL SELECT id, registration_number FROM cow_service_vehicles WHERE cpo_id = @cpo AND id IN @ids
        UNION ALL SELECT id, full_name FROM cow_driver_accounts WHERE cpo_id = @cpo AND id IN @ids`,
		map[string]any{"cpo": cpoID, "ids": ids, "users": users}).Scan(&found).Error; err != nil {
		return nil, fmt.Errorf("load activity names: %w", err)
	}
	for _, row := range found {
		if row.Name != "" {
			names[row.ID] = row.Name
		}
	}
	return names, nil
}
