package notify

import (
	"strings"
	"testing"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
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
			title, body := kind.Text(models.JSONB{})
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
			if !strings.HasPrefix(name, "cow.") {
				t.Fatalf("%s: office and customer CoW types start with cow.", name)
			}
		default:
			t.Fatalf("%s: unknown audience %q", name, kind.Audience)
		}
	}
}

// Every message of a part that is not built yet stays off: Publish writes
// nothing (the nil event service would panic if it tried) and the Driver
// stream does not list it.
func TestSwitchedOffMessagesWriteNothing(t *testing.T) {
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
	for _, name := range DriverTypes() {
		kind := catalogue[name]
		if kind.Audience != AudienceDriver || !publisher.active(kind) {
			t.Fatalf("Driver stream lists %s", name)
		}
	}
	if got := strings.Join(DriverTypes(), ","); got != "driver.account_reinstated,driver.account_suspended,driver.charge_reminder,driver.duty_ended,"+
		"driver.duty_ending_soon,driver.fixed_spot_changed,driver.location_reminder,driver.mode_switch_changed,driver.unit_assigned,"+
		"driver.unit_changed,driver.unit_unassigned" {
		t.Fatalf("Driver types = %s", got)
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
