package customerauth

import (
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// TestOperationalEventCustomerScopeWithPostgreSQL pins the User App general
// feed to its documented allow-list: the customer's own events plus
// tenant-wide charger and connector availability. Staff charger operations,
// other customers' commands and Driver-scoped events never reach it, while
// the CPO feed and the chargeability wake-up still see every event.
func TestOperationalEventCustomerScopeWithPostgreSQL(t *testing.T) {
	h := newSettlementHarness(t)
	events := operationalrealtime.New(h.db, config.Platform{EventRetention: time.Hour})
	h.service.WithOperationalEvents(events)
	cpoID := h.fixture.cpo.ID

	runA := h.start(10 * time.Minute)
	runB := h.start(10 * time.Minute)
	startCommand := func(run settlementRun) models.HALCommandRecord {
		t.Helper()
		var command models.HALCommandRecord
		if err := h.db.First(&command, "start_intent_id = ?", run.session.StartIntentID).Error; err != nil {
			t.Fatalf("load start command: %v", err)
		}
		return command
	}
	startA, startB := startCommand(runA), startCommand(runB)
	h.applyFact("command.updated", models.JSONB{"cms_command_id": startA.CMSCommandID.String(), "state": "OCPP_ACCEPTED"})
	h.applyFact("command.updated", models.JSONB{"cms_command_id": startB.CMSCommandID.String(), "state": "OCPP_ACCEPTED"})
	h.stopTap(runA)
	stopA := h.latestStop(runA)
	h.applyFact("command.updated", models.JSONB{"cms_command_id": stopA.CMSCommandID.String(), "state": "AMBIGUOUS"})

	driverID := createScopeTestDriver(t, h.db, cpoID)
	chargerID, connectorID := h.fixture.charger.ID.String(), h.fixture.connector.ID.String()
	emit := func(input operationalrealtime.Input) {
		t.Helper()
		if err := h.db.Transaction(func(tx *gorm.DB) error { _, err := events.Emit(tx, input); return err }); err != nil {
			t.Fatalf("emit %s: %v", input.Type, err)
		}
	}
	emit(operationalrealtime.Input{CPOID: cpoID, Type: "charger.live_state_changed", ResourceType: "CHARGER", ResourceID: chargerID})
	emit(operationalrealtime.Input{CPOID: cpoID, Type: "connector.live_state_changed", ResourceType: "CONNECTOR", ResourceID: connectorID})
	emit(operationalrealtime.Input{CPOID: cpoID, Type: "charger.operation_changed", ResourceType: "CHARGER_OPERATION", ResourceID: uuid.NewString()})
	emit(operationalrealtime.Input{CPOID: cpoID, DriverID: &driverID, Type: "cow.driver_shift_ended", ResourceType: "COW_DRIVER_DUTY", ResourceID: uuid.NewString()})
	// Even an allow-listed type is withheld from customers once it is
	// scoped to a Driver.
	emit(operationalrealtime.Input{CPOID: cpoID, DriverID: &driverID, Type: "charger.live_state_changed", ResourceType: "CHARGER", ResourceID: chargerID})

	// The Driver tag must name a Driver of the same CPO.
	otherCPO := createActiveTestCPO(t, h.db)
	if err := h.db.Transaction(func(tx *gorm.DB) error {
		_, err := events.Emit(tx, operationalrealtime.Input{CPOID: otherCPO.ID, DriverID: &driverID, Type: "cow.driver_shift_ended", ResourceType: "COW_DRIVER_DUTY", ResourceID: uuid.NewString()})
		return err
	}); err == nil {
		t.Fatal("a Driver of another CPO was accepted as an event's Driver scope")
	}

	// Command events name the customer who owns the command.
	for _, commandID := range []uuid.UUID{startA.CMSCommandID, stopA.CMSCommandID, startB.CMSCommandID} {
		want := runA.principal.CustomerID
		if commandID == startB.CMSCommandID {
			want = runB.principal.CustomerID
		}
		var stored []models.OperationalEvent
		if err := h.db.Where("cpo_id = ? AND event_type = ? AND resource_id = ?", cpoID, "charging.command_changed", commandID.String()).Find(&stored).Error; err != nil || len(stored) == 0 {
			t.Fatalf("command %s events=%d err=%v", commandID, len(stored), err)
		}
		for _, event := range stored {
			if event.CustomerID == nil || *event.CustomerID != want {
				t.Fatalf("command %s event customer=%v, want %s", commandID, event.CustomerID, want)
			}
		}
	}

	type key struct{ eventType, resourceID string }
	seen := func(page operationalrealtime.Page) map[key]int {
		counts := map[key]int{}
		for _, event := range page.Events {
			counts[key{event.EventType, event.ResourceID}]++
		}
		return counts
	}
	listCustomer := func(run settlementRun) map[key]int {
		t.Helper()
		page, err := h.service.ListOperationalEvents(h.ctx, run.principal, 0, 500)
		if err != nil || page.HasMore {
			t.Fatalf("customer feed has_more=%t err=%v", page.HasMore, err)
		}
		for _, event := range page.Events {
			if event.DriverID != nil {
				t.Fatalf("customer feed returned Driver-scoped event %+v", event)
			}
			if event.CustomerID != nil && *event.CustomerID != run.principal.CustomerID {
				t.Fatalf("customer feed returned another customer's event %+v", event)
			}
			if event.CustomerID == nil && event.EventType != "charger.live_state_changed" && event.EventType != "connector.live_state_changed" {
				t.Fatalf("customer feed returned tenant-wide event outside the allow-list %+v", event)
			}
		}
		return seen(page)
	}

	a := listCustomer(runA)
	for _, want := range []key{
		{"charging.command_changed", startA.CMSCommandID.String()},
		{"charging.command_changed", stopA.CMSCommandID.String()},
		{"charger.live_state_changed", chargerID},
		{"connector.live_state_changed", connectorID},
	} {
		if a[want] == 0 {
			t.Fatalf("customer A feed missing %+v: %v", want, a)
		}
	}
	if a[key{"charger.live_state_changed", chargerID}] != 1 {
		t.Fatalf("customer A got the Driver-scoped availability copy: %v", a)
	}
	if a[key{"charging.command_changed", startB.CMSCommandID.String()}] != 0 {
		t.Fatalf("customer A saw customer B's command: %v", a)
	}
	b := listCustomer(runB)
	if b[key{"charging.command_changed", startB.CMSCommandID.String()}] == 0 || b[key{"charging.command_changed", startA.CMSCommandID.String()}] != 0 || b[key{"charging.command_changed", stopA.CMSCommandID.String()}] != 0 {
		t.Fatalf("customer B feed commands wrong: %v", b)
	}

	// Office and chargeability feeds are unchanged: every event of the CPO.
	var total int64
	if err := h.db.Model(&models.OperationalEvent{}).Where("cpo_id = ?", cpoID).Count(&total).Error; err != nil {
		t.Fatalf("count events: %v", err)
	}
	cpoPage, err := events.ListCPO(h.ctx, cpoID, 0, 500)
	if err != nil || int64(len(cpoPage.Events)) != total {
		t.Fatalf("CPO feed events=%d want %d err=%v", len(cpoPage.Events), total, err)
	}
	wake, err := events.ListCPOChargeabilityEvents(h.ctx, cpoID, 0, 500)
	if err != nil || int64(len(wake.Events)) != total {
		t.Fatalf("chargeability wake-up events=%d want %d err=%v", len(wake.Events), total, err)
	}
	latest, err := events.LatestCPOChargeabilityEventID(h.ctx, cpoID)
	if err != nil || latest != cpoPage.Events[len(cpoPage.Events)-1].ID {
		t.Fatalf("chargeability watermark=%d err=%v", latest, err)
	}
}

func createScopeTestDriver(t *testing.T, database *gorm.DB, cpoID uuid.UUID) uuid.UUID {
	t.Helper()
	id, now := uuid.New(), time.Now().UTC()
	if err := database.Exec(`INSERT INTO cow_driver_accounts (id, cpo_id, email, password_hash, full_name, status, password_changed_at, created_at, updated_at)
        VALUES (?, ?, ?, 'not-used', 'Scope Driver', 'ACTIVE', ?, ?, ?)`, id, cpoID, "scope-"+id.String()+"@example.com", now, now, now).Error; err != nil {
		t.Fatalf("create Driver: %v", err)
	}
	return id
}
