// Package notify is the one way CoW code tells a Driver or the office that
// something happened. Publish runs inside the caller's business transaction
// and only inserts an operational event; nothing is sent over the network
// there. Every message type is listed in the catalogue with the parts on its
// whole path (the part that causes it and the channel that carries it). A
// message is written only when every one of those parts is on; otherwise
// Publish writes nothing and returns nil, so nothing piles up to be sent
// later.
package notify

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Part is one piece of the system a message needs.
type Part string

const (
	// PartDriverStream is the Driver live stream.
	PartDriverStream Part = "driver_stream"
	// PartOfficeStream is the existing CPO staff stream.
	PartOfficeStream Part = "office_stream"
	// PartCustomerStream is the existing User App stream.
	PartCustomerStream Part = "customer_stream"
	// PartStreamPush delivers each push copy over the live stream (the
	// dummy push provider) until a phone push provider is on.
	PartStreamPush Part = "stream_push"
	// PartPhonePush is push to phones (device tokens, push outbox, sender).
	PartPhonePush Part = "phone_push"
	// PartVanBooking is ROAMING van booking.
	PartVanBooking Part = "van_booking"
)

// builtParts are the parts that exist and are on today. Every other part
// counts as off. The part switches replace this list later.
var builtParts = map[Part]bool{
	PartDriverStream:   true,
	PartOfficeStream:   true,
	PartCustomerStream: true,
	PartStreamPush:     true,
	PartVanBooking:     true,
}

// Audience says who a message is for.
type Audience string

const (
	AudienceDriver   Audience = "DRIVER"
	AudienceOffice   Audience = "OFFICE"
	AudienceCustomer Audience = "CUSTOMER"
)

// Kind is one catalogue row.
type Kind struct {
	Type         string
	ResourceType string
	Audience     Audience
	// Push marks a message that also has a push copy (title and one line).
	Push bool
	// Parts lists every part on the message's path, push channel excluded.
	Parts []Part
	// Text gives the push copy's title and line. No money, address or phone
	// number, and no text typed by staff.
	Text func(models.JSONB) (string, string)
}

// Notice is one message to publish.
type Notice struct {
	Type       string
	CPOID      uuid.UUID
	DriverID   *uuid.UUID
	CustomerID *uuid.UUID
	ResourceID string
	Data       models.JSONB
}

// Publisher writes catalogue messages as operational events. A nil
// *Publisher publishes nothing, so services built without one (most tests)
// behave exactly as before.
type Publisher struct {
	events *operationalrealtime.Service
	on     func(Part) bool
	inbox  InboxSaver
}

// InboxMessage is the saved copy of a customer message that has a title and
// line (the customer inbox, src/inbox).
type InboxMessage struct {
	CPOID        uuid.UUID
	CustomerID   uuid.UUID
	Type         string
	Title        string
	Body         string
	ResourceType string
	ResourceID   string
}

// InboxSaver saves a customer message in the caller's transaction.
type InboxSaver interface {
	SaveInbox(tx *gorm.DB, message InboxMessage) error
}

// WithInbox makes every published customer message that has a title and
// line also land in the customer's inbox, in the same transaction.
func (publisher *Publisher) WithInbox(inbox InboxSaver) *Publisher {
	publisher.inbox = inbox
	return publisher
}

func New(events *operationalrealtime.Service) *Publisher {
	return &Publisher{events: events, on: PartOn}
}

// PartOn reports whether a part is on.
func PartOn(part Part) bool { return builtParts[part] }

// Lookup returns the catalogue row of a type.
func Lookup(eventType string) (Kind, bool) {
	kind, ok := catalogue[eventType]
	return kind, ok
}

// Active reports whether every part on a type's path is on.
func (publisher *Publisher) active(kind Kind) bool {
	for _, part := range kind.Parts {
		if !publisher.on(part) {
			return false
		}
	}
	return true
}

// Publish writes the message inside tx when its whole path is on. An unknown
// type is a programming error and fails the caller's transaction.
func (publisher *Publisher) Publish(tx *gorm.DB, notice Notice) error {
	if publisher == nil {
		return nil
	}
	kind, ok := catalogue[notice.Type]
	if !ok {
		return fmt.Errorf("notify: unknown message type %q", notice.Type)
	}
	if !publisher.active(kind) {
		return nil
	}
	if kind.Audience == AudienceDriver && notice.DriverID == nil {
		return fmt.Errorf("notify: %s needs a Driver", notice.Type)
	}
	if _, err := publisher.events.Emit(tx, operationalrealtime.Input{
		CPOID: notice.CPOID, CustomerID: notice.CustomerID, DriverID: notice.DriverID,
		Type: notice.Type, ResourceType: kind.ResourceType, ResourceID: notice.ResourceID, Data: notice.Data,
	}); err != nil {
		return err
	}
	if publisher.inbox == nil || kind.Audience != AudienceCustomer || kind.Text == nil || notice.CustomerID == nil {
		return nil
	}
	title, body := kind.Text(notice.Data)
	return publisher.inbox.SaveInbox(tx, InboxMessage{CPOID: notice.CPOID, CustomerID: *notice.CustomerID, Type: notice.Type,
		Title: title, Body: body, ResourceType: kind.ResourceType, ResourceID: notice.ResourceID})
}

// DriverTypes lists the Driver message types whose whole path is on, sorted.
// The Driver live stream sends only these.
func DriverTypes() []string {
	publisher := Publisher{on: PartOn}
	types := make([]string, 0)
	for name, kind := range catalogue {
		if kind.Audience == AudienceDriver && publisher.active(kind) {
			types = append(types, name)
		}
	}
	sort.Strings(types)
	return types
}

// PushMessage is the push copy of a message.
type PushMessage struct {
	EventID      int64        `json:"event_id"`
	Type         string       `json:"type"`
	Title        string       `json:"title"`
	Body         string       `json:"body"`
	ResourceType string       `json:"resource_type"`
	ResourceID   string       `json:"resource_id"`
	Data         models.JSONB `json:"data"`
}

// StreamPush returns the push copy to send over the live stream for an
// event, when the event has one and push goes over the stream (no phone
// push).
func StreamPush(event models.OperationalEvent) (PushMessage, bool) {
	kind, ok := catalogue[event.EventType]
	if !ok || !kind.Push || kind.Text == nil || !PartOn(PartStreamPush) || PartOn(PartPhonePush) {
		return PushMessage{}, false
	}
	title, body := kind.Text(event.Data)
	data := event.Data
	if data == nil {
		data = models.JSONB{}
	}
	return PushMessage{EventID: event.ID, Type: event.EventType, Title: title, Body: body,
		ResourceType: event.ResourceType, ResourceID: event.ResourceID, Data: data}, true
}

// WriteSSEWithPush writes each event as an SSE frame and, for a catalogue
// type with a phone-style text, a second "push" frame with the same id (the
// customer feed; the Driver stream has its own copy of this loop).
func WriteSSEWithPush(writer io.Writer, events []models.OperationalEvent) error {
	for _, event := range events {
		if err := operationalrealtime.WriteSSE(writer, []models.OperationalEvent{event}); err != nil {
			return err
		}
		push, ok := StreamPush(event)
		if !ok {
			continue
		}
		payload, err := json.Marshal(push)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(writer, "id: %d\nevent: push\ndata: %s\n\n", event.ID, payload); err != nil {
			return err
		}
	}
	return nil
}
