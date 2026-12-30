// Package broadcast owns a CPO's own messages to its customers ("News and
// offers"): written by staff, sent now or once at a set time, to all customers
// or to some customer groups (migration 000120). A message lands in each
// customer's saved list and pops up unless they switched the topic off.
package broadcast

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Message statuses.
const (
	StatusScheduled = "SCHEDULED"
	StatusSending   = "SENDING"
	StatusSent      = "SENT"
	StatusMissed    = "MISSED"
	StatusCancelled = "CANCELLED"
)

const (
	maxTitle  = 60
	maxLine   = 200
	maxGroups = 50
	// PageSize is how many messages one page holds.
	PageSize = 20

	opensAt  = 8  // 8 AM
	closesAt = 21 // 9 PM
	farthest = 90 * 24 * time.Hour
	// lateBy is how long after its time a message may still go out, when the
	// server was down.
	lateBy = 2 * time.Hour
)

// india is the clock for sending hours; every CPO is in India.
var india = time.FixedZone("IST", 5*3600+1800)

type newsRow struct {
	ID              uuid.UUID `gorm:"primaryKey"`
	CPOID           uuid.UUID `gorm:"column:cpo_id"`
	Title           string
	Line            string
	AllCustomers    bool
	SendAt          time.Time
	Status          string
	SentCount       int
	LastCustomerID  *uuid.UUID
	FinishedAt      *time.Time
	CreatedByUserID *uuid.UUID
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

func (newsRow) TableName() string { return "customer_news" }

type groupRow struct {
	NewsID      uuid.UUID
	CPOID       uuid.UUID `gorm:"column:cpo_id"`
	Position    int
	UserGroupID *uuid.UUID
	GroupName   string
}

func (groupRow) TableName() string { return "customer_news_groups" }

// Request writes or changes a message. Exactly one of AllCustomers and GroupIDs
// says who gets it. SendAt nil means now.
type Request struct {
	Title        string      `json:"title"`
	Line         string      `json:"line"`
	AllCustomers bool        `json:"all_customers"`
	GroupIDs     []uuid.UUID `json:"group_ids"`
	SendAt       *time.Time  `json:"send_at"`
}

// View is one message. SentCount is how many customers have it so far.
// CanChange: it can still be edited or cancelled.
type View struct {
	ID           uuid.UUID   `json:"id"`
	Title        string      `json:"title"`
	Line         string      `json:"line"`
	AllCustomers bool        `json:"all_customers"`
	Groups       []GroupView `json:"groups"`
	SendAt       time.Time   `json:"send_at"`
	Status       string      `json:"status"`
	CanChange    bool        `json:"can_change"`
	SentCount    int         `json:"sent_count"`
	FinishedAt   *time.Time  `json:"finished_at"`
	CreatedAt    time.Time   `json:"created_at"`
	CreatedBy    *string     `json:"created_by"`
}

// GroupView names a group. ID is null once the message is finished: only the
// name is kept.
type GroupView struct {
	ID   *uuid.UUID `json:"id"`
	Name string     `json:"name"`
}

type PageView struct {
	Items        []View     `json:"items"`
	HasMore      bool       `json:"has_more"`
	NextBefore   *time.Time `json:"next_before"`
	NextBeforeID *uuid.UUID `json:"next_before_id"`
}

// CountView is how many customers a message would reach now.
type CountView struct {
	Customers int64 `json:"customers"`
}

func apiError(status int, code, message string) error {
	return &auth.APIError{Status: status, Code: code, Message: message}
}

func invalid(message string) error {
	return apiError(http.StatusBadRequest, "invalid_message", message)
}

var (
	errDenied   = apiError(http.StatusForbidden, "cpo_permission_denied", "You do not have permission to send messages to customers.")
	errNotFound = apiError(http.StatusNotFound, "message_not_found", "The message was not found.")
	errStarted  = apiError(http.StatusConflict, "message_already_sent", "This message is already being sent or is finished, so it can't be changed or cancelled.")
	errHours    = apiError(http.StatusConflict, "outside_sending_hours", "Messages go out between 8 AM and 9 PM. Pick a time in those hours.")
	errGroup    = apiError(http.StatusNotFound, "user_group_not_found", "One of the customer groups was not found.")
)

// OfficeTeller tells the office that a message was missed.
type OfficeTeller interface {
	NewsMissed(tx *gorm.DB, cpoID, newsID uuid.UUID, sent int) error
}

type Service struct {
	database  *gorm.DB
	publisher *notify.Publisher
	office    OfficeTeller
	now       func() time.Time
	batch     int
}

func NewService(database *gorm.DB, publisher *notify.Publisher, office OfficeTeller) *Service {
	return &Service{database: database, publisher: publisher, office: office, now: func() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }, batch: 200}
}

func (service *Service) authorize(ctx context.Context, principal auth.Principal) (uuid.UUID, error) {
	if principal.Scope != constants.AuthScopeCPO || principal.CPOID == nil {
		return uuid.Nil, errDenied
	}
	_, allowed, err := auth.EvaluateCPOPermission(ctx, service.database.WithContext(ctx), principal, cpopermissions.CustomerNewsSend)
	if err != nil {
		return uuid.Nil, auth.CPOAuthorizationError(err)
	}
	if !allowed {
		return uuid.Nil, errDenied
	}
	return *principal.CPOID, nil
}

// inHours: sending may start from 8 AM up to, not at, 9 PM.
func inHours(at time.Time) bool {
	hour := at.In(india).Hour()
	return hour >= opensAt && hour < closesAt
}

// clean makes one line of text: no line breaks or other control characters.
func clean(text string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)), " ")
}

// checked validates a request and returns the row it asks for and the group
// ids, without doubles.
func (service *Service) checked(request Request) (newsRow, []uuid.UUID, error) {
	now := service.now()
	row := newsRow{Title: clean(request.Title), Line: clean(request.Line), AllCustomers: request.AllCustomers, SendAt: now, Status: StatusScheduled}
	if row.Title == "" || utf8.RuneCountInString(row.Title) > maxTitle {
		return row, nil, invalid(fmt.Sprintf("Write a title of up to %d characters.", maxTitle))
	}
	if row.Line == "" || utf8.RuneCountInString(row.Line) > maxLine {
		return row, nil, invalid(fmt.Sprintf("Write a message of up to %d characters.", maxLine))
	}
	groups, seen := []uuid.UUID{}, map[uuid.UUID]bool{}
	for _, id := range request.GroupIDs {
		if !seen[id] {
			seen[id] = true
			groups = append(groups, id)
		}
	}
	if request.AllCustomers == (len(groups) > 0) {
		return row, nil, invalid("Choose either all customers or at least one customer group.")
	}
	if len(groups) > maxGroups {
		return row, nil, invalid(fmt.Sprintf("Choose up to %d customer groups.", maxGroups))
	}
	if request.SendAt != nil {
		row.SendAt = request.SendAt.UTC().Truncate(time.Microsecond)
		if row.SendAt.Before(now.Add(-time.Minute)) {
			return row, nil, invalid("Pick a time that has not passed yet.")
		}
		if row.SendAt.After(now.Add(farthest)) {
			return row, nil, invalid("Pick a time within the next 90 days.")
		}
	}
	if !inHours(row.SendAt) {
		return row, nil, errHours
	}
	return row, groups, nil
}

// saveGroups writes the groups of a waiting message, replacing earlier ones.
func saveGroups(tx *gorm.DB, cpoID, newsID uuid.UUID, ids []uuid.UUID) error {
	if err := tx.Where("news_id = ?", newsID).Delete(&groupRow{}).Error; err != nil {
		return fmt.Errorf("replace message groups: %w", err)
	}
	if len(ids) == 0 {
		return nil
	}
	var found []models.UserGroup
	if err := tx.Clauses(clause.Locking{Strength: "KEY SHARE"}).Select("id", "name").Where("cpo_id = ? AND id IN ?", cpoID, ids).Order("name, id").Find(&found).Error; err != nil {
		return fmt.Errorf("load message groups: %w", err)
	}
	if len(found) != len(ids) {
		return errGroup
	}
	rows := make([]groupRow, 0, len(found))
	for position, group := range found {
		id := group.ID
		rows = append(rows, groupRow{NewsID: newsID, CPOID: cpoID, Position: position, UserGroupID: &id, GroupName: group.Name})
	}
	if err := tx.Create(&rows).Error; err != nil {
		return fmt.Errorf("save message groups: %w", err)
	}
	return nil
}

func (service *Service) audit(tx *gorm.DB, principal auth.Principal, action string, row newsRow) error {
	if err := tx.Create(&models.AuditLog{ID: uuid.New(), CPOID: principal.CPOID, UserID: &principal.UserID, Action: action,
		Entity: "CUSTOMER_NEWS", EntityID: &row.ID, Details: models.JSONB{"title": row.Title, "send_at": row.SendAt.Format(time.RFC3339)}, CreatedAt: service.now()}).Error; err != nil {
		return fmt.Errorf("audit customer message: %w", err)
	}
	return nil
}

// Create writes a message that goes out at its time, or within seconds when
// SendAt is not given.
func (service *Service) Create(ctx context.Context, principal auth.Principal, request Request) (View, error) {
	cpoID, err := service.authorize(ctx, principal)
	if err != nil {
		return View{}, err
	}
	row, groups, err := service.checked(request)
	if err != nil {
		return View{}, err
	}
	now := service.now()
	row.ID, row.CPOID, row.CreatedByUserID, row.CreatedAt, row.UpdatedAt = uuid.New(), cpoID, &principal.UserID, now, now
	err = service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&row).Error; err != nil {
			return fmt.Errorf("save customer message: %w", err)
		}
		if err := saveGroups(tx, cpoID, row.ID, groups); err != nil {
			return err
		}
		return service.audit(tx, principal, "CUSTOMER_NEWS_CREATED", row)
	})
	if err != nil {
		return View{}, err
	}
	return service.view(ctx, cpoID, row.ID)
}

// lockWaiting locks a message that has not started.
func lockWaiting(tx *gorm.DB, cpoID, id uuid.UUID) (newsRow, error) {
	var rows []newsRow
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("cpo_id = ? AND id = ?", cpoID, id).Limit(1).Find(&rows).Error; err != nil {
		return newsRow{}, fmt.Errorf("lock customer message: %w", err)
	}
	if len(rows) == 0 {
		return newsRow{}, errNotFound
	}
	if rows[0].Status != StatusScheduled {
		return newsRow{}, errStarted
	}
	return rows[0], nil
}

// Update replaces a waiting message.
func (service *Service) Update(ctx context.Context, principal auth.Principal, id uuid.UUID, request Request) (View, error) {
	cpoID, err := service.authorize(ctx, principal)
	if err != nil {
		return View{}, err
	}
	next, groups, err := service.checked(request)
	if err != nil {
		return View{}, err
	}
	err = service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := lockWaiting(tx, cpoID, id)
		if err != nil {
			return err
		}
		row.Title, row.Line, row.AllCustomers, row.SendAt, row.UpdatedAt = next.Title, next.Line, next.AllCustomers, next.SendAt, service.now()
		if err := tx.Save(&row).Error; err != nil {
			return fmt.Errorf("change customer message: %w", err)
		}
		if err := saveGroups(tx, cpoID, id, groups); err != nil {
			return err
		}
		return service.audit(tx, principal, "CUSTOMER_NEWS_UPDATED", row)
	})
	if err != nil {
		return View{}, err
	}
	return service.view(ctx, cpoID, id)
}

// Cancel calls a waiting message back.
func (service *Service) Cancel(ctx context.Context, principal auth.Principal, id uuid.UUID) (View, error) {
	cpoID, err := service.authorize(ctx, principal)
	if err != nil {
		return View{}, err
	}
	err = service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := lockWaiting(tx, cpoID, id)
		if err != nil {
			return err
		}
		if err := finish(tx, &row, StatusCancelled, service.now()); err != nil {
			return err
		}
		return service.audit(tx, principal, "CUSTOMER_NEWS_CANCELLED", row)
	})
	if err != nil {
		return View{}, err
	}
	return service.view(ctx, cpoID, id)
}

// finish ends a message and lets go of its groups, keeping their names.
func finish(tx *gorm.DB, row *newsRow, status string, now time.Time) error {
	row.Status, row.FinishedAt, row.UpdatedAt = status, &now, now
	if err := tx.Save(row).Error; err != nil {
		return fmt.Errorf("finish customer message: %w", err)
	}
	if err := tx.Model(&groupRow{}).Where("news_id = ?", row.ID).Update("user_group_id", nil).Error; err != nil {
		return fmt.Errorf("release message groups: %w", err)
	}
	return nil
}

// Count answers how many customers would get a message now. Who really gets it
// is decided when it is sent.
func (service *Service) Count(ctx context.Context, principal auth.Principal, allCustomers bool, groupIDs []uuid.UUID) (CountView, error) {
	cpoID, err := service.authorize(ctx, principal)
	if err != nil {
		return CountView{}, err
	}
	if allCustomers == (len(groupIDs) > 0) {
		return CountView{}, invalid("Choose either all customers or at least one customer group.")
	}
	query := service.database.WithContext(ctx).Model(&models.Customer{}).Where("cpo_id = ? AND status = ?", cpoID, constants.CustomerStatusActive)
	if !allCustomers {
		query = query.Where("user_group_id IN ?", groupIDs)
	}
	var view CountView
	if err := query.Count(&view.Customers).Error; err != nil {
		return CountView{}, fmt.Errorf("count message customers: %w", err)
	}
	return view, nil
}

// List pages the CPO's messages, newest first.
func (service *Service) List(ctx context.Context, principal auth.Principal, before *time.Time, beforeID *uuid.UUID) (PageView, error) {
	cpoID, err := service.authorize(ctx, principal)
	if err != nil {
		return PageView{}, err
	}
	if (before == nil) != (beforeID == nil) {
		return PageView{}, apiError(http.StatusBadRequest, "invalid_cursor", "Send before and before_id together, from the last page.")
	}
	query := service.database.WithContext(ctx).Where("cpo_id = ?", cpoID)
	if before != nil {
		query = query.Where("(created_at, id) < (?, ?)", before.UTC(), *beforeID)
	}
	var rows []newsRow
	if err := query.Order("created_at DESC, id DESC").Limit(PageSize + 1).Find(&rows).Error; err != nil {
		return PageView{}, fmt.Errorf("list customer messages: %w", err)
	}
	page := PageView{HasMore: len(rows) > PageSize}
	if page.HasMore {
		rows = rows[:PageSize]
		last := rows[len(rows)-1]
		at := last.CreatedAt.UTC()
		page.NextBefore, page.NextBeforeID = &at, &last.ID
	}
	page.Items, err = service.views(ctx, rows)
	return page, err
}

// Get answers one message.
func (service *Service) Get(ctx context.Context, principal auth.Principal, id uuid.UUID) (View, error) {
	cpoID, err := service.authorize(ctx, principal)
	if err != nil {
		return View{}, err
	}
	return service.view(ctx, cpoID, id)
}

func (service *Service) view(ctx context.Context, cpoID, id uuid.UUID) (View, error) {
	var row newsRow
	if err := service.database.WithContext(ctx).First(&row, "cpo_id = ? AND id = ?", cpoID, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return View{}, errNotFound
		}
		return View{}, fmt.Errorf("load customer message: %w", err)
	}
	views, err := service.views(ctx, []newsRow{row})
	if err != nil {
		return View{}, err
	}
	return views[0], nil
}

func (service *Service) views(ctx context.Context, rows []newsRow) ([]View, error) {
	ids, writers := []uuid.UUID{}, []uuid.UUID{}
	for _, row := range rows {
		ids = append(ids, row.ID)
		if row.CreatedByUserID != nil {
			writers = append(writers, *row.CreatedByUserID)
		}
	}
	var groups []groupRow
	if err := service.database.WithContext(ctx).Where("news_id IN ?", ids).Order("position").Find(&groups).Error; err != nil {
		return nil, fmt.Errorf("load message groups: %w", err)
	}
	var users []models.User
	if err := service.database.WithContext(ctx).Select("id", "full_name").Where("id IN ?", writers).Find(&users).Error; err != nil {
		return nil, fmt.Errorf("load message writers: %w", err)
	}
	names := map[uuid.UUID]string{}
	for _, user := range users {
		names[user.ID] = user.FullName
	}
	views := make([]View, 0, len(rows))
	for _, row := range rows {
		view := View{ID: row.ID, Title: row.Title, Line: row.Line, AllCustomers: row.AllCustomers, Groups: []GroupView{}, SendAt: row.SendAt.UTC(),
			Status: row.Status, CanChange: row.Status == StatusScheduled, SentCount: row.SentCount, CreatedAt: row.CreatedAt.UTC()}
		for _, group := range groups {
			if group.NewsID == row.ID {
				view.Groups = append(view.Groups, GroupView{ID: group.UserGroupID, Name: group.GroupName})
			}
		}
		if row.FinishedAt != nil {
			at := row.FinishedAt.UTC()
			view.FinishedAt = &at
		}
		if row.CreatedByUserID != nil {
			if name, ok := names[*row.CreatedByUserID]; ok {
				view.CreatedBy = &name
			}
		}
		views = append(views, view)
	}
	return views, nil
}
