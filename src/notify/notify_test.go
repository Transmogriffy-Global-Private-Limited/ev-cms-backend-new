package notify

import (
	"strings"
	"testing"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/google/uuid"
)

func TestCatalogueRowsAreComplete(t *testing.T) {
	for name, kind := range catalogue {
		if kind.Type != name || kind.ResourceType == "" || len(kind.Parts) == 0 {
			t.Fatalf("incomplete row %q: %+v", name, kind)
		}
		if kind.Push != (kind.Text != nil) {
			t.Fatalf("%s: a push copy needs a title and line, and only a push copy has one", name)
		}
		if kind.Push {
			// Only the CPO's own messages take their text from the data.
			title, body := kind.Text(models.JSONB{"title": "T", "line": "L"})
			if title == "" || body == "" {
				t.Fatalf("%s: empty push text", name)
			}
		}
		switch kind.Audience {
		case AudienceDriver:
			if !strings.HasPrefix(name, "driver.") {
				t.Fatalf("%s: Driver types start with driver.", name)
			}
		case AudienceOffice, AudienceCustomer:
			// Customer account and wallet types (not CoW) start with customer.
			account := kind.Audience == AudienceCustomer && !strings.HasPrefix(kind.ResourceType, "COW_") && strings.HasPrefix(name, "customer.")
			if !strings.HasPrefix(name, "cow.") && !account {
				t.Fatalf("%s: office and customer CoW types start with cow., customer account types with customer.", name)
			}
		default:
			t.Fatalf("%s: unknown audience %q", name, kind.Audience)
		}
	}
}

// Every message of a part that is switched off writes nothing (the nil
// event service would panic if it tried) and the Driver stream does not list
// it. Van booking is on since ROAMING step 3a; switching it off here proves
// the guard still works.
func TestSwitchedOffMessagesWriteNothing(t *testing.T) {
	builtParts[PartVanBooking] = false
	defer func() { builtParts[PartVanBooking] = true }()
	publisher := &Publisher{on: PartOn}
	driverID := uuid.New()
	off := 0
	for name, kind := range catalogue {
		if publisher.active(kind) {
			continue
		}
		off++
		if err := publisher.Publish(nil, Notice{Type: name, CPOID: uuid.New(), DriverID: &driverID, ResourceID: "x"}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		hasBooking := false
		for _, part := range kind.Parts {
			hasBooking = hasBooking || part == PartVanBooking
		}
		if !hasBooking {
			t.Fatalf("%s is off but is not a van booking message", name)
		}
	}
	if off == 0 {
		t.Fatal("expected switched-off van booking rows")
	}
	if got := strings.Join(DriverTypes(), ","); got != "driver.account_reinstated,driver.account_suspended,driver.charge_reminder,driver.duty_ended,"+
		"driver.duty_ending_soon,driver.fixed_spot_changed,driver.inbox_message,driver.location_reminder,driver.mode_switch_changed,driver.unit_assigned,"+
		"driver.unit_changed,driver.unit_unassigned,notification.settings_changed" {
		t.Fatalf("Driver types with van booking off = %s", got)
	}
}

// With van booking on, the Driver stream also lists the ROAMING Driver types.
func TestDriverTypesWithVanBooking(t *testing.T) {
	publisher := &Publisher{on: PartOn}
	for _, name := range DriverTypes() {
		if name == EventDriverMessage || name == operationalrealtime.EventNotificationSettings {
			continue
		}
		kind := catalogue[name]
		if kind.Audience != AudienceDriver || !publisher.active(kind) {
			t.Fatalf("Driver stream lists %s", name)
		}
	}
	got := "," + strings.Join(DriverTypes(), ",") + ","
	for _, name := range []string{DriverRoamingOffer, DriverRoamingOfferWithdrawn, DriverBookingCancelled, DriverDutyEnded} {
		if !strings.Contains(got, ","+name+",") {
			t.Fatalf("Driver types miss %s: %s", name, got)
		}
	}
	for _, name := range []string{CustomerBookingChanged, CustomerBookingVanLocation} {
		kind, ok := Lookup(name)
		if !ok || kind.Audience != AudienceCustomer || kind.Push || !publisher.active(kind) {
			t.Fatalf("%s = %+v %v", name, kind, ok)
		}
	}
}

func TestPublishGuards(t *testing.T) {
	var none *Publisher
	if err := none.Publish(nil, Notice{Type: "anything"}); err != nil {
		t.Fatalf("nil publisher: %v", err)
	}
	publisher := &Publisher{on: PartOn}
	if err := publisher.Publish(nil, Notice{Type: "driver.unknown"}); err == nil {
		t.Fatal("unknown type accepted")
	}
	if err := publisher.Publish(nil, Notice{Type: DriverDutyEnded, CPOID: uuid.New(), ResourceID: "x"}); err == nil {
		t.Fatal("Driver message without a Driver accepted")
	}
}

func TestStreamPushCopies(t *testing.T) {
	event := models.OperationalEvent{ID: 7, EventType: DriverDutyEnded, ResourceType: ResourceDutySession, ResourceID: "s",
		Data: models.JSONB{"end_reason": "MAX_DURATION"}}
	push, ok := StreamPush(event)
	if !ok || push.EventID != 7 || push.Title != "Shift ended" || push.Body != "Your shift reached its time limit." || push.ResourceID != "s" {
		t.Fatalf("push = %+v %v", push, ok)
	}
	for _, eventType := range []string{DriverModeSwitchChanged, OfficeDriverDutyChanged, "charger.live_state_changed"} {
		if _, ok := StreamPush(models.OperationalEvent{EventType: eventType}); ok {
			t.Fatalf("%s has no push copy", eventType)
		}
	}
	builtParts[PartPhonePush] = true
	defer delete(builtParts, PartPhonePush)
	if _, ok := StreamPush(event); ok {
		t.Fatal("stream copy sent while phone push is on")
	}
}

func TestWriteSSEWithPushAddsPushFramesOnlyForPushTypes(t *testing.T) {
	var out strings.Builder
	events := []models.OperationalEvent{
		{ID: 1, EventType: CustomerBookingAccepted, ResourceType: ResourceBooking, ResourceID: "b"},
		{ID: 2, EventType: CustomerBookingChanged, ResourceType: ResourceBooking, ResourceID: "b"},
		{ID: 3, EventType: "charging_session.updated", ResourceType: "CHARGING_SESSION", ResourceID: "s"},
	}
	if err := WriteSSEWithPush(&out, events, func() (map[Topic]bool, error) { t.Fatal("asked for topics no event has"); return nil, nil }); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if strings.Count(text, "event: push\n") != 1 || !strings.Contains(text, "id: 1\nevent: push\n") || !strings.Contains(text, "Driver on the way") {
		t.Fatalf("frames = %s", text)
	}
	for _, frame := range []string{"id: 1\nevent: cow.booking_accepted\n", "id: 2\nevent: cow.booking_changed\n", "id: 3\nevent: charging_session.updated\n"} {
		if !strings.Contains(text, frame) {
			t.Fatalf("missing %q in %s", frame, text)
		}
	}
}

// A silenced topic loses only its push frame; messages without a topic always
// keep theirs.
func TestWriteSSELeavesOutPushOfSilencedTopic(t *testing.T) {
	var out strings.Builder
	asked := 0
	events := []models.OperationalEvent{
		{ID: 1, EventType: CustomerChargeFinished, ResourceType: ResourceChargingSession, ResourceID: "s"},
		{ID: 2, EventType: CustomerLowBalance, ResourceType: ResourceWallet, ResourceID: "w"},
		{ID: 3, EventType: CustomerTopUpArrived, ResourceType: ResourceWalletRecharge, ResourceID: "r"},
	}
	if err := WriteSSEWithPush(&out, events, func() (map[Topic]bool, error) {
		asked++
		return map[Topic]bool{TopicChargeFinished: true}, nil
	}); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if asked != 1 || strings.Contains(text, "id: 1\nevent: push") || !strings.Contains(text, "id: 1\nevent: customer.charge_finished\n") ||
		!strings.Contains(text, "id: 2\nevent: push\n") || !strings.Contains(text, "id: 3\nevent: push\n") {
		t.Fatalf("asked %d, frames = %s", asked, text)
	}
}

// Every topic in the catalogue is a known switch for the same audience.
func TestTopicsMatchCatalogue(t *testing.T) {
	known := map[Topic]Audience{}
	for _, topic := range topics {
		if known[topic.Key] != "" || topic.Name == "" || topic.Description == "" {
			t.Fatalf("topic %+v", topic)
		}
		known[topic.Key] = topic.Audience
	}
	used := map[Topic]bool{}
	for name, kind := range catalogue {
		if kind.Topic == "" {
			continue
		}
		used[kind.Topic] = true
		if known[kind.Topic] != kind.Audience || !kind.Push || kind.Text == nil {
			t.Fatalf("%s has topic %q of %q", name, kind.Topic, known[kind.Topic])
		}
	}
	if len(used) != len(topics) {
		t.Fatalf("used topics = %v", used)
	}
}
