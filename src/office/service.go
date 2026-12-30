// Package office is the notification centre of a CPO's staff (migration
// 000121): the bell list, each person's own Email and Pop-up tick boxes, the
// checker that notices new problems (checker.go) and the delivery by email and
// browser pop-up (deliver.go).
//
// The bell list shows every message whose topic the person may see. The tick
// boxes only decide what also goes out.
package office

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Topic is a group of office messages with its own tick boxes.
type Topic string

const (
	TopicChargers Topic = "chargers"
	TopicBilling  Topic = "billing"
	TopicBookings Topic = "van_bookings"
	TopicSupport  Topic = "customer_support"
	TopicSummary  Topic = "daily_summary"
	// TopicAccount has no tick boxes: it always goes to owners and admins.
	TopicAccount Topic = "account"
)

type topicInfo struct {
	key               Topic
	name, description string
	// permission lets a person see the topic at all.
	permission string
	// popup: the topic also has a Pop-up box.
	popup bool
	// always: no boxes; owners and admins get it both ways.
	always bool
}

var topics = []topicInfo{
	{TopicChargers, "Chargers", "Offline, faulted, keeps reconnecting, or starts keep failing.", cpopermissions.ChargersRead, true, false},
	{TopicBilling, "Billing", "A bill is waiting, an invoice could not be made, or a start was not confirmed.", cpopermissions.ChargingSessionsRead, true, false},
	{TopicBookings, "Van bookings", "A booking has a problem, a customer left without a van, or a booking closed because of a fault.", cpopermissions.CowJobsRead, true, false},
	{TopicSupport, "Customer support", "A new ticket, a customer's reply, or a dispute that waits too long.", cpopermissions.CustomerSupportRead, true, false},
	{TopicSummary, "Daily summary", "One email at 9 AM with everything still open. Nothing is sent when nothing is open.", cpopermissions.AnalyticsRead, false, false},
	{TopicAccount, "Your account", "Your subscription, your mailbox and messages that were not sent.", cpopermissions.OrganizationRead, true, true},
}

func topicOf(key Topic) (topicInfo, bool) {
	for _, topic := range topics {
		if topic.key == key {
			return topic, true
		}
	}
	return topicInfo{}, false
}

const (
	// EventMessage tells open portals to read the bell list again: a message is
	// new or was solved. It carries only the topic.
	EventMessage    = "office.message"
	resourceMessage = "OFFICE_MESSAGE"

	// PageSize is how many messages one page holds.
	PageSize = 20

	maxTitle = 120
	maxLine  = 1000
)

// Message is one entry to put in the bell list.
type Message struct {
	CPOID    uuid.UUID
	Topic    Topic
	Kind     string
	Title    string
	Line     string
	NextStep string
	// Items is the list a summary mail shows.
	Items        []cmsmail.NotificationItem
	ResourceType string
	ResourceID   string
	// ActionURL is the link of the mail's button, when there is one.
	ActionURL string
	// NoMail: another mail already tells them.
	NoMail bool
}

type messageRow struct {
	ID           uuid.UUID `gorm:"primaryKey"`
	CPOID        uuid.UUID `gorm:"column:cpo_id"`
	Topic        Topic
	Kind         string
	Title        string
	Line         string
	NextStep     string
	Items        *string `gorm:"type:jsonb"`
	ActionURL    string
	ResourceType string
	ResourceID   string
	CreatedAt    time.Time
	SolvedAt     *time.Time
	DeliverMail  bool
	MailedAt     *time.Time
	DeliverPopup bool
	PoppedAt     *time.Time
}

func (messageRow) TableName() string { return "office_messages" }

func (row messageRow) items() []cmsmail.NotificationItem {
	var items []cmsmail.NotificationItem
	if row.Items != nil {
		_ = json.Unmarshal([]byte(*row.Items), &items)
	}
	return items
}

// Popper shows a pop-up in every browser a staff member turned pop-ups on in.
type Popper interface {
	Pop(ctx context.Context, cpoID, userID uuid.UUID, popup Popup) error
}

// Popup is what a pop-up shows.
type Popup struct {
	Title        string `json:"title"`
	Line         string `json:"line"`
	Topic        Topic  `json:"topic"`
	MessageID    string `json:"message_id,omitempty"`
	ResourceType string `json:"resource_type,omitempty"`
	ResourceID   string `json:"resource_id,omitempty"`
}

type Service struct {
	database *gorm.DB
	events   *operationalrealtime.Service
	outbox   *cmsmail.Outbox
	popper   Popper
	now      func() time.Time
}

// NewService builds the office centre. outbox is nil when mail is off, popper
// when pop-ups are.
func NewService(database *gorm.DB, events *operationalrealtime.Service, outbox *cmsmail.Outbox, popper Popper) *Service {
	return &Service{database: database, events: events, outbox: outbox, popper: popper, now: func() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }}
}

// Tell saves a message in tx. Email and pop-ups follow within seconds, from
// the worker.
func (service *Service) Tell(tx *gorm.DB, message Message) error {
	_, err := service.save(tx, message)
	return err
}

func (service *Service) save(tx *gorm.DB, message Message) (uuid.UUID, error) {
	topic, known := topicOf(message.Topic)
	if !known {
		return uuid.Nil, fmt.Errorf("office: unknown topic %q", message.Topic)
	}
	row := messageRow{ID: uuid.New(), CPOID: message.CPOID, Topic: message.Topic, Kind: message.Kind, Title: cut(message.Title, maxTitle), Line: cut(message.Line, maxLine),
		NextStep: message.NextStep, ResourceType: message.ResourceType, ResourceID: message.ResourceID, CreatedAt: service.now(),
		ActionURL: message.ActionURL, DeliverMail: !message.NoMail, DeliverPopup: topic.popup}
	if len(message.Items) > 0 {
		encoded, err := json.Marshal(message.Items)
		if err != nil {
			return uuid.Nil, fmt.Errorf("encode office message items: %w", err)
		}
		text := string(encoded)
		row.Items = &text
	}
	if err := tx.Create(&row).Error; err != nil {
		return uuid.Nil, fmt.Errorf("save office message: %w", err)
	}
	return row.ID, service.announce(tx, message.CPOID, row.ID, message.Topic)
}

func (service *Service) announce(tx *gorm.DB, cpoID, messageID uuid.UUID, topic Topic) error {
	_, err := service.events.Emit(tx, operationalrealtime.Input{CPOID: cpoID, Type: EventMessage, ResourceType: resourceMessage,
		ResourceID: messageID.String(), Data: models.JSONB{"topic": string(topic)}})
	return err
}

// SaveOffice puts a van booking message in the bell list (notify.OfficeSaver).
func (service *Service) SaveOffice(tx *gorm.DB, message notify.OfficeMessage) error {
	return service.Tell(tx, Message{CPOID: message.CPOID, Topic: TopicBookings, Kind: message.Type, Title: message.Copy.Title, Line: message.Copy.Line,
		NextStep: message.Copy.NextStep, ResourceType: message.ResourceType, ResourceID: message.ResourceID})
}

// NewsMissed tells the office that a message to customers did not go out, or
// only partly.
func (service *Service) NewsMissed(tx *gorm.DB, cpoID, newsID uuid.UUID, sent int) error {
	line := "The server was not available at the time you set, so nobody got it."
	if sent > 0 {
		line = fmt.Sprintf("The server stopped while sending, so only %d customers got it.", sent)
	}
	return service.Tell(tx, Message{CPOID: cpoID, Topic: TopicAccount, Kind: "NEWS_MISSED", Title: "A message to customers was not sent", Line: line,
		NextStep: "Write it again if it is still useful.", ResourceType: "CUSTOMER_NEWS", ResourceID: newsID.String()})
}

func cut(text string, limit int) string {
	text = strings.TrimSpace(text)
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	return strings.TrimSpace(string([]rune(text)[:limit-1])) + "…"
}

func apiError(status int, code, message string) error {
	return &auth.APIError{Status: status, Code: code, Message: message}
}

var (
	errDenied   = apiError(http.StatusForbidden, "cpo_permission_denied", "You do not have access to these notifications.")
	errNotFound = apiError(http.StatusNotFound, "message_not_found", "The message was not found.")
	errTopic    = apiError(http.StatusNotFound, "notification_topic_not_found", "This notification setting does not exist.")
	errCursor   = apiError(http.StatusBadRequest, "invalid_cursor", "Send before and before_id together, from the last page.")
)

// reader is a signed-in staff member with the topics they may see.
type reader struct {
	cpoID, userID uuid.UUID
	topics        []Topic
	boss          bool
	since         time.Time
}

func (service *Service) reader(ctx context.Context, principal auth.Principal) (reader, error) {
	if principal.Scope != constants.AuthScopeCPO || principal.CPOID == nil {
		return reader{}, errDenied
	}
	access, err := auth.EvaluateCPOAccess(ctx, service.database.WithContext(ctx), principal)
	if err != nil {
		return reader{}, auth.CPOAuthorizationError(err)
	}
	who := reader{cpoID: *principal.CPOID, userID: principal.UserID, boss: isBoss(access.Membership), since: access.Membership.CreatedAt}
	for _, topic := range topics {
		if slices.Contains(access.Effective, topic.permission) {
			who.topics = append(who.topics, topic.key)
		}
	}
	return who, nil
}

// isBoss: owners and admins start with everything on.
func isBoss(membership models.CPOMembership) bool {
	return membership.IsPrimaryAdmin || membership.Role == constants.CPORoleOwner || membership.Role == constants.CPORoleAdmin
}

// MessageView is one bell entry.
type MessageView struct {
	ID           uuid.UUID  `json:"id"`
	Topic        Topic      `json:"topic"`
	TopicName    string     `json:"topic_name"`
	Kind         string     `json:"kind"`
	Title        string     `json:"title"`
	Line         string     `json:"line"`
	NextStep     string     `json:"next_step"`
	Items        []ItemView `json:"items"`
	ResourceType string     `json:"resource_type"`
	ResourceID   string     `json:"resource_id"`
	CreatedAt    time.Time  `json:"created_at"`
	SolvedAt     *time.Time `json:"solved_at"`
	ReadAt       *time.Time `json:"read_at"`
}

// ItemView is one line of a daily summary; empty for every other message.
type ItemView struct {
	Title    string `json:"title"`
	NextStep string `json:"next_step"`
}

// PageView is one page of the bell list, newest first, with the unread count of
// the whole list.
type PageView struct {
	Items        []MessageView `json:"items"`
	UnreadCount  int64         `json:"unread_count"`
	HasMore      bool          `json:"has_more"`
	NextBefore   *time.Time    `json:"next_before"`
	NextBeforeID *uuid.UUID    `json:"next_before_id"`
}

// visible is the messages a person may see. Those from before they joined
// count as history that is never "unread".
func (service *Service) visible(ctx context.Context, who reader) *gorm.DB {
	return service.database.WithContext(ctx).Table("office_messages m").
		Joins("LEFT JOIN office_message_reads r ON r.message_id = m.id AND r.user_id = ?", who.userID).
		Where("m.cpo_id = ? AND m.topic IN ? AND m.created_at >= ?", who.cpoID, who.topics, who.since)
}

type visibleRow struct {
	Row    messageRow `gorm:"embedded"`
	ReadAt *time.Time
}

// List pages the bell list. Topic nil means all.
func (service *Service) List(ctx context.Context, principal auth.Principal, topic *Topic, before *time.Time, beforeID *uuid.UUID) (PageView, error) {
	who, err := service.reader(ctx, principal)
	if err != nil {
		return PageView{}, err
	}
	if (before == nil) != (beforeID == nil) {
		return PageView{}, errCursor
	}
	view := PageView{Items: []MessageView{}}
	query := service.visible(ctx, who)
	if topic != nil {
		if _, known := topicOf(*topic); !known {
			return PageView{}, errTopic
		}
		query = query.Where("m.topic = ?", *topic)
	}
	if before != nil {
		query = query.Where("(m.created_at, m.id) < (?, ?)", before.UTC(), *beforeID)
	}
	var rows []visibleRow
	if err := query.Select("m.*, r.read_at").Order("m.created_at DESC, m.id DESC").Limit(PageSize + 1).Find(&rows).Error; err != nil {
		return PageView{}, fmt.Errorf("list office messages: %w", err)
	}
	if view.HasMore = len(rows) > PageSize; view.HasMore {
		rows = rows[:PageSize]
		last := rows[len(rows)-1].Row
		at := last.CreatedAt.UTC()
		view.NextBefore, view.NextBeforeID = &at, &last.ID
	}
	for _, row := range rows {
		view.Items = append(view.Items, toView(row))
	}
	view.UnreadCount, err = service.unread(ctx, who)
	return view, err
}

func (service *Service) unread(ctx context.Context, who reader) (int64, error) {
	var count int64
	if err := service.visible(ctx, who).Where("r.read_at IS NULL").Count(&count).Error; err != nil {
		return 0, fmt.Errorf("count unread office messages: %w", err)
	}
	return count, nil
}

func toView(shown visibleRow) MessageView {
	row := shown.Row
	topic, _ := topicOf(row.Topic)
	view := MessageView{ID: row.ID, Topic: row.Topic, TopicName: topic.name, Kind: row.Kind, Title: row.Title, Line: row.Line, NextStep: row.NextStep, Items: []ItemView{},
		ResourceType: row.ResourceType, ResourceID: row.ResourceID, CreatedAt: row.CreatedAt.UTC(), SolvedAt: utc(row.SolvedAt), ReadAt: utc(shown.ReadAt)}
	for _, item := range row.items() {
		view.Items = append(view.Items, ItemView{Title: item.Title, NextStep: item.NextStep})
	}
	return view
}

func utc(at *time.Time) *time.Time {
	if at == nil {
		return nil
	}
	value := at.UTC()
	return &value
}

// MarkRead marks one message read for this person only. A message already read
// keeps its first read time.
func (service *Service) MarkRead(ctx context.Context, principal auth.Principal, id uuid.UUID) (MessageView, error) {
	who, err := service.reader(ctx, principal)
	if err != nil {
		return MessageView{}, err
	}
	load := func() (visibleRow, error) {
		var rows []visibleRow
		if err := service.visible(ctx, who).Select("m.*, r.read_at").Where("m.id = ?", id).Limit(1).Find(&rows).Error; err != nil {
			return visibleRow{}, fmt.Errorf("load office message: %w", err)
		}
		if len(rows) == 0 {
			return visibleRow{}, errNotFound
		}
		return rows[0], nil
	}
	row, err := load()
	if err != nil {
		return MessageView{}, err
	}
	if row.ReadAt == nil {
		if err := service.database.WithContext(ctx).Exec(`INSERT INTO office_message_reads (message_id, user_id, read_at) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`,
			id, who.userID, service.now()).Error; err != nil {
			return MessageView{}, fmt.Errorf("mark office message read: %w", err)
		}
		if row, err = load(); err != nil {
			return MessageView{}, err
		}
	}
	return toView(row), nil
}

// ReadAllView answers "mark all read".
type ReadAllView struct {
	Marked      int64 `json:"marked"`
	UnreadCount int64 `json:"unread_count"`
}

// MarkAllRead marks everything this person may see.
func (service *Service) MarkAllRead(ctx context.Context, principal auth.Principal) (ReadAllView, error) {
	who, err := service.reader(ctx, principal)
	if err != nil {
		return ReadAllView{}, err
	}
	result := service.database.WithContext(ctx).Exec(`INSERT INTO office_message_reads (message_id, user_id, read_at) ? ON CONFLICT DO NOTHING`,
		service.visible(ctx, who).Where("r.read_at IS NULL").Select("m.id, CAST(? AS uuid), CAST(? AS timestamptz)", who.userID, service.now()))
	if result.Error != nil {
		return ReadAllView{}, fmt.Errorf("mark office messages read: %w", result.Error)
	}
	unread, err := service.unread(ctx, who)
	return ReadAllView{Marked: result.RowsAffected, UnreadCount: unread}, err
}

// ChoiceView is one topic on a person's settings screen. Popup is null for a
// topic without a Pop-up box.
type ChoiceView struct {
	Topic       Topic  `json:"topic"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Email       bool   `json:"email"`
	Popup       *bool  `json:"popup"`
}

type ChoicesView struct {
	Topics []ChoiceView `json:"topics"`
	Note   string       `json:"note"`
}

const choicesNote = "Everything stays in your bell list. If nobody takes a topic by email, owners and admins still get it. Subscription and mailbox warnings always go to owners and admins."

type choiceRow struct {
	CPOID     uuid.UUID `gorm:"column:cpo_id"`
	UserID    uuid.UUID
	Topic     Topic
	Email     bool
	Popup     bool
	UpdatedAt time.Time
}

func (choiceRow) TableName() string { return "staff_notification_choices" }

// Choices answers this person's tick boxes, for the topics they may see.
func (service *Service) Choices(ctx context.Context, principal auth.Principal) (ChoicesView, error) {
	who, err := service.reader(ctx, principal)
	if err != nil {
		return ChoicesView{}, err
	}
	var rows []choiceRow
	if err := service.database.WithContext(ctx).Where("cpo_id = ? AND user_id = ?", who.cpoID, who.userID).Find(&rows).Error; err != nil {
		return ChoicesView{}, fmt.Errorf("load staff notification choices: %w", err)
	}
	view := ChoicesView{Topics: []ChoiceView{}, Note: choicesNote}
	for _, topic := range topics {
		if topic.always || !slices.Contains(who.topics, topic.key) {
			continue
		}
		row := ChoiceView{Topic: topic.key, Name: topic.name, Description: topic.description, Email: who.boss}
		popup := who.boss
		for _, saved := range rows {
			if saved.Topic == topic.key {
				row.Email, popup = saved.Email, saved.Popup
			}
		}
		if topic.popup {
			row.Popup = &popup
		}
		view.Topics = append(view.Topics, row)
	}
	return view, nil
}

// Choose saves this person's boxes for one topic. popup is ignored for a topic
// without a Pop-up box.
func (service *Service) Choose(ctx context.Context, principal auth.Principal, key Topic, email, popup bool) (ChoicesView, error) {
	who, err := service.reader(ctx, principal)
	if err != nil {
		return ChoicesView{}, err
	}
	topic, known := topicOf(key)
	if !known || topic.always || !slices.Contains(who.topics, key) {
		return ChoicesView{}, errTopic
	}
	if err := service.database.WithContext(ctx).Exec(`INSERT INTO staff_notification_choices (cpo_id, user_id, topic, email, popup, updated_at) VALUES (?, ?, ?, ?, ?, ?)
        ON CONFLICT (cpo_id, user_id, topic) DO UPDATE SET email = EXCLUDED.email, popup = EXCLUDED.popup, updated_at = EXCLUDED.updated_at`,
		who.cpoID, who.userID, key, email, popup && topic.popup, service.now()).Error; err != nil {
		return ChoicesView{}, fmt.Errorf("save staff notification choice: %w", err)
	}
	return service.Choices(ctx, principal)
}
