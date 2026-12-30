// Package inbox owns the saved lists: the copy of every customer message
// (migration 000108) and Driver message (000119) that has a title and line. The
// live feeds (operational_events) expire; the lists do not. Writers save in the
// caller's transaction, so a message exists exactly when its change does.
package inbox

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	// EventNewMessage is the live feed event sent with every new message, so
	// the app can update its unread badge at once. It carries only the
	// message type; the app reads the inbox for the text.
	EventNewMessage = "customer.inbox_message"
	// ResourceMessage is the feed event's resource type (resource_id = the
	// inbox message id).
	ResourceMessage = "CUSTOMER_INBOX_MESSAGE"
	// ResourceDriverMessage is the same for a Driver's list.
	ResourceDriverMessage = "DRIVER_INBOX_MESSAGE"
	// PageSize is how many messages one page holds.
	PageSize = 20

	maxTitle = 120
	maxBody  = 500
)

type messageRow struct {
	ID           uuid.UUID
	MessageType  string
	Title        string
	Body         string
	ResourceType string
	ResourceID   string
	CreatedAt    time.Time
	ReadAt       *time.Time
}

// box is one person's list. Customers and Drivers have a table each with the
// same columns, except for the person's own.
type box struct {
	table, person   string
	cpoID, personID uuid.UUID
}

func customerBox(cpoID, customerID uuid.UUID) box {
	return box{"customer_inbox_messages", "customer_id", cpoID, customerID}
}

func driverBox(cpoID, driverID uuid.UUID) box {
	return box{"driver_inbox_messages", "driver_id", cpoID, driverID}
}

// Writer saves inbox messages. A nil *Writer saves nothing.
type Writer struct {
	events *operationalrealtime.Service
	now    func() time.Time
}

// NewWriter returns a writer that also sends the live badge event when
// events is set.
func NewWriter(events *operationalrealtime.Service) *Writer {
	return &Writer{events: events, now: func() time.Time { return time.Now().UTC() }}
}

// SaveInbox saves one customer message in tx and sends the live badge event in
// the same transaction. Text longer than the list keeps is cut, never refused,
// so a long subject cannot fail the change that sent the message.
func (writer *Writer) SaveInbox(tx *gorm.DB, message notify.InboxMessage) error {
	if writer == nil {
		return nil
	}
	customerID := message.CustomerID
	return writer.save(tx, customerBox(message.CPOID, customerID), messageRow{MessageType: message.Type, Title: message.Title, Body: message.Body,
		ResourceType: message.ResourceType, ResourceID: message.ResourceID},
		operationalrealtime.Input{CustomerID: &customerID, Type: EventNewMessage, ResourceType: ResourceMessage})
}

// SaveDriverInbox is SaveInbox for a Driver's list.
func (writer *Writer) SaveDriverInbox(tx *gorm.DB, message notify.DriverMessage) error {
	if writer == nil {
		return nil
	}
	driverID := message.DriverID
	return writer.save(tx, driverBox(message.CPOID, driverID), messageRow{MessageType: message.Type, Title: message.Title, Body: message.Body,
		ResourceType: message.ResourceType, ResourceID: message.ResourceID},
		operationalrealtime.Input{DriverID: &driverID, Type: notify.EventDriverMessage, ResourceType: ResourceDriverMessage})
}

func (writer *Writer) save(tx *gorm.DB, to box, row messageRow, badge operationalrealtime.Input) error {
	if tx == nil || to.cpoID == uuid.Nil || to.personID == uuid.Nil || strings.TrimSpace(row.MessageType) == "" ||
		strings.TrimSpace(row.Title) == "" || strings.TrimSpace(row.Body) == "" ||
		strings.TrimSpace(row.ResourceType) == "" || strings.TrimSpace(row.ResourceID) == "" {
		return fmt.Errorf("inbox: message %q needs scope, type, text and resource", row.MessageType)
	}
	id := uuid.New()
	if err := tx.Table(to.table).Create(map[string]any{
		"id": id, "cpo_id": to.cpoID, to.person: to.personID, "message_type": row.MessageType,
		"title": cut(row.Title, maxTitle), "body": cut(row.Body, maxBody),
		"resource_type": row.ResourceType, "resource_id": row.ResourceID, "created_at": writer.now(),
	}).Error; err != nil {
		return fmt.Errorf("save inbox message: %w", err)
	}
	if writer.events == nil {
		return nil
	}
	badge.CPOID, badge.ResourceID, badge.Data = to.cpoID, id.String(), map[string]any{"message_type": row.MessageType}
	_, err := writer.events.Emit(tx, badge)
	return err
}

func cut(text string, limit int) string {
	text = strings.TrimSpace(text)
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	runes := []rune(text)
	return strings.TrimSpace(string(runes[:limit-1])) + "…"
}

// MessageView is one inbox message.
type MessageView struct {
	ID           uuid.UUID  `json:"id"`
	Type         string     `json:"type"`
	Title        string     `json:"title"`
	Body         string     `json:"body"`
	ResourceType string     `json:"resource_type"`
	ResourceID   string     `json:"resource_id"`
	CreatedAt    time.Time  `json:"created_at"`
	ReadAt       *time.Time `json:"read_at"`
}

// PageView is one page of the inbox, newest first, with the unread count of
// the whole inbox.
type PageView struct {
	Items        []MessageView `json:"items"`
	UnreadCount  int64         `json:"unread_count"`
	HasMore      bool          `json:"has_more"`
	NextBefore   *time.Time    `json:"next_before"`
	NextBeforeID *uuid.UUID    `json:"next_before_id"`
}

// ReadAllView answers "mark all read".
type ReadAllView struct {
	Marked      int64 `json:"marked"`
	UnreadCount int64 `json:"unread_count"`
}

// Query pages the inbox: send next_before and next_before_id of a page to
// get the one after it.
type Query struct {
	Before   *time.Time
	BeforeID *uuid.UUID
}

var (
	errCursor   = &customerauth.APIError{Status: http.StatusBadRequest, Code: "invalid_cursor", Message: "Send before and before_id together, from the last page."}
	errNotFound = &customerauth.APIError{Status: http.StatusNotFound, Code: "message_not_found", Message: "The message was not found."}
)

// Service reads and marks the signed-in person's own list.
type Service struct {
	database *gorm.DB
	now      func() time.Time
}

func NewService(database *gorm.DB) *Service {
	return &Service{database: database, now: func() time.Time { return time.Now().UTC() }}
}

func (service *Service) scoped(ctx context.Context, of box) *gorm.DB {
	return service.database.WithContext(ctx).Table(of.table).Where("cpo_id = ? AND "+of.person+" = ?", of.cpoID, of.personID)
}

// List, MarkRead and MarkAllRead are the customer's list.
func (service *Service) List(ctx context.Context, principal customerauth.Principal, query Query) (PageView, error) {
	return service.list(ctx, customerBox(principal.CPOID, principal.CustomerID), query)
}

func (service *Service) MarkRead(ctx context.Context, principal customerauth.Principal, messageID uuid.UUID) (MessageView, error) {
	return service.markRead(ctx, customerBox(principal.CPOID, principal.CustomerID), messageID)
}

func (service *Service) MarkAllRead(ctx context.Context, principal customerauth.Principal) (ReadAllView, error) {
	return service.markAllRead(ctx, customerBox(principal.CPOID, principal.CustomerID))
}

// list answers one page, newest first.
func (service *Service) list(ctx context.Context, of box, query Query) (PageView, error) {
	if (query.Before == nil) != (query.BeforeID == nil) {
		return PageView{}, errCursor
	}
	q := service.scoped(ctx, of)
	if query.Before != nil {
		q = q.Where("(created_at, id) < (?, ?)", query.Before.UTC(), *query.BeforeID)
	}
	var rows []messageRow
	if err := q.Order("created_at DESC, id DESC").Limit(PageSize + 1).Find(&rows).Error; err != nil {
		return PageView{}, fmt.Errorf("list inbox: %w", err)
	}
	view := PageView{Items: make([]MessageView, 0, len(rows)), HasMore: len(rows) > PageSize}
	if view.HasMore {
		rows = rows[:PageSize]
	}
	for _, row := range rows {
		view.Items = append(view.Items, toView(row))
	}
	if view.HasMore {
		last := rows[len(rows)-1]
		at, id := last.CreatedAt.UTC(), last.ID
		view.NextBefore, view.NextBeforeID = &at, &id
	}
	if err := service.scoped(ctx, of).Where("read_at IS NULL").Count(&view.UnreadCount).Error; err != nil {
		return PageView{}, fmt.Errorf("count unread inbox: %w", err)
	}
	return view, nil
}

// markRead marks one message. One that is already read keeps its first read
// time.
func (service *Service) markRead(ctx context.Context, of box, messageID uuid.UUID) (MessageView, error) {
	if err := service.scoped(ctx, of).Where("id = ? AND read_at IS NULL", messageID).Update("read_at", service.now()).Error; err != nil {
		return MessageView{}, fmt.Errorf("mark inbox message read: %w", err)
	}
	var rows []messageRow
	if err := service.scoped(ctx, of).Where("id = ?", messageID).Limit(1).Find(&rows).Error; err != nil {
		return MessageView{}, fmt.Errorf("load inbox message: %w", err)
	}
	if len(rows) == 0 {
		return MessageView{}, errNotFound
	}
	return toView(rows[0]), nil
}

// markAllRead marks everything unread.
func (service *Service) markAllRead(ctx context.Context, of box) (ReadAllView, error) {
	result := service.scoped(ctx, of).Where("read_at IS NULL").Update("read_at", service.now())
	if result.Error != nil {
		return ReadAllView{}, fmt.Errorf("mark inbox read: %w", result.Error)
	}
	return ReadAllView{Marked: result.RowsAffected}, nil
}

func toView(row messageRow) MessageView {
	view := MessageView{ID: row.ID, Type: row.MessageType, Title: row.Title, Body: row.Body,
		ResourceType: row.ResourceType, ResourceID: row.ResourceID, CreatedAt: row.CreatedAt.UTC()}
	if row.ReadAt != nil {
		at := row.ReadAt.UTC()
		view.ReadAt = &at
	}
	return view
}
