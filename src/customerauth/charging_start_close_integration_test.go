package customerauth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/halops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/liveops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// startCloseHAL is a HAL stand-in whose command state and transaction answer
// each case sets.
type startCloseHAL struct {
	mu                sync.Mutex
	commandState      string
	commandStatus     int
	transactionStatus int
	transaction       map[string]any
	halCommandIDs     map[uuid.UUID]uuid.UUID
}

func (hal *startCloseHAL) set(change func(*startCloseHAL)) {
	hal.mu.Lock()
	defer hal.mu.Unlock()
	change(hal)
}

func (hal *startCloseHAL) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	hal.mu.Lock()
	defer hal.mu.Unlock()
	command := func(id uuid.UUID) {
		if hal.halCommandIDs[id] == uuid.Nil {
			hal.halCommandIDs[id] = uuid.New()
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{"command": map[string]any{"hal_command_id": hal.halCommandIDs[id], "cms_command_id": id, "kind": "START", "state": hal.commandState, "updated_at": time.Now().UTC()}})
	}
	switch {
	case request.Method == http.MethodPut:
		writer.WriteHeader(http.StatusNoContent)
	case request.Method == http.MethodPost && request.URL.Path == "/v1/remote-commands/start":
		var start struct {
			CMSCommandID uuid.UUID `json:"cms_command_id"`
		}
		_ = json.NewDecoder(request.Body).Decode(&start)
		command(start.CMSCommandID)
	case request.Method == http.MethodGet && request.URL.Path == "/v1/remote-commands":
		if hal.commandStatus != 0 {
			writer.WriteHeader(hal.commandStatus)
			return
		}
		command(uuid.MustParse(request.URL.Query().Get("cms_command_id")))
	case hal.transaction != nil:
		_ = json.NewEncoder(writer).Encode(map[string]any{"transaction": hal.transaction})
	default:
		writer.WriteHeader(hal.transactionStatus)
	}
}

// savedMessages stands in for the customer inbox (src/inbox imports this
// package).
type savedMessages struct{ messages []notify.InboxMessage }

func (saved *savedMessages) SaveDriverInbox(*gorm.DB, notify.DriverMessage) error { return nil }

func (saved *savedMessages) SaveInbox(_ *gorm.DB, message notify.InboxMessage) error {
	saved.messages = append(saved.messages, message)
	return nil
}

type startCloseFixture struct {
	chargingAdmissionFixture
	t          *testing.T
	db         *gorm.DB
	hal        *startCloseHAL
	service    *Service
	operations *halops.Service
	saved      *savedMessages
}

func newStartCloseFixture(t *testing.T) *startCloseFixture {
	t.Helper()
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	gormDB, sqlDB, err := db.Open(context.Background(), databaseURL)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.ApplyMigrations(context.Background(), sqlDB); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	hal := &startCloseHAL{commandState: "OCPP_ACCEPTED", transactionStatus: http.StatusNotFound, halCommandIDs: map[uuid.UUID]uuid.UUID{}}
	server := httptest.NewServer(hal)
	t.Cleanup(server.Close)
	cfg := config.HAL{BaseURL: server.URL, CMSBearerToken: "test", MeterStaleAfter: time.Minute, ConnectionStaleAfter: 15 * time.Minute}
	service, err := NewService(gormDB, config.Auth{}, false, nil, nil)
	if err != nil {
		t.Fatalf("create customer service: %v", err)
	}
	events := operationalrealtime.New(gormDB, config.Platform{EventRetention: time.Hour})
	saved := &savedMessages{}
	operations := halops.New(gormDB, cfg)
	service.WithHALOperations(operations, liveops.New(gormDB, cfg), cfg).WithOperationalEvents(events).WithNotifier(notify.New(events).WithInbox(saved))
	return &startCloseFixture{chargingAdmissionFixture: newChargingAdmissionFixture(t, gormDB), t: t, db: gormDB, hal: hal, service: service, operations: operations, saved: saved}
}

func (f *startCloseFixture) start() uuid.UUID {
	f.t.Helper()
	setChargingAdmissionProjection(f.t, f.db, f.chargingAdmissionFixture, f.connector.ID, "ONLINE", "Available", time.Now().UTC())
	amount := decimal.RequireFromString("10.00")
	response, err := f.service.StartCharging(context.Background(), f.firstPrincipal, ChargingStartRequest{ChargerID: f.charger.ChargerID, ConnectorID: f.connector.ID,
		Limit: &ChargingLimitRequest{Type: constants.ChargingLimitTypeMoney, Amount: &amount}}, uuid.NewString())
	if err != nil {
		f.t.Fatalf("start: %v", err)
	}
	return response.StartIntentID
}

// age moves a start's window so that it ended ago before now.
func (f *startCloseFixture) age(intentID uuid.UUID, ago time.Duration) {
	f.t.Helper()
	end := time.Now().UTC().Add(-ago)
	if err := f.db.Exec(`UPDATE charging_start_intents SET credential_expires_at = ?, command_expires_at = ?, updated_at = ? WHERE id = ?`, end.Add(-time.Minute), end, end.Add(-6*time.Minute), intentID).Error; err != nil {
		f.t.Fatalf("age start: %v", err)
	}
	if err := f.db.Exec(`UPDATE hal_command_records SET command_expires_at = ? WHERE start_intent_id = ?`, end, intentID).Error; err != nil {
		f.t.Fatalf("age command: %v", err)
	}
}

func (f *startCloseFixture) pass() {
	f.t.Helper()
	if err := f.operations.ReconcilePending(context.Background(), 50); err != nil {
		f.t.Fatalf("recovery pass: %v", err)
	}
}

func (f *startCloseFixture) messages(intentID uuid.UUID) []string {
	f.t.Helper()
	var bodies []string
	for _, message := range f.saved.messages {
		if message.ResourceType == notify.ResourceChargingStart && message.ResourceID == intentID.String() && message.CustomerID == f.firstPrincipal.CustomerID {
			bodies = append(bodies, message.Body)
		}
	}
	return bodies
}

func TestFailedStartIsClosedWithPostgreSQL(t *testing.T) {
	f := newStartCloseFixture(t)
	cases := []struct {
		name, halState string
		intentStatus   constants.StartIntentStatus
		category, text string
	}{
		{"refused", "OCPP_REJECTED", constants.StartIntentStatusRejected, StartFailureRefused, "refused to start"},
		{"accepted, nothing plugged in", "OCPP_ACCEPTED", constants.StartIntentStatusExpired, StartFailureNotBegun, "Plug in the cable"},
		{"no answer", "DELIVERY_ATTEMPTED", constants.StartIntentStatusExpired, StartFailureNoAnswer, "did not respond"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f.t = t
			f.hal.set(func(h *startCloseHAL) { h.commandState = c.halState })
			intentID := f.start()

			// The window is over but the margin is not: nothing is released.
			f.age(intentID, time.Minute)
			f.pass()
			if intent, _, hold := loadStartAttempt(t, f.db, intentID); intent.Status != constants.StartIntentStatusReconciliation || hold.Status != constants.WalletHoldStatusHeld {
				t.Fatalf("closed inside the margin: intent=%s hold=%s", intent.Status, hold.Status)
			}

			f.age(intentID, 3*time.Minute)
			// HAL cannot be asked: nothing is released however old the start is.
			f.hal.set(func(h *startCloseHAL) { h.transactionStatus = http.StatusServiceUnavailable })
			f.pass()
			if _, _, hold := loadStartAttempt(t, f.db, intentID); hold.Status != constants.WalletHoldStatusHeld {
				t.Fatalf("hold %s while HAL was unreachable, want HELD", hold.Status)
			}
			f.hal.set(func(h *startCloseHAL) { h.transactionStatus = http.StatusNotFound })
			f.age(intentID, 3*time.Minute)
			f.pass()
			f.age(intentID, 3*time.Minute)
			f.pass()
			intent, command, hold := loadStartAttempt(t, f.db, intentID)
			if intent.Status != c.intentStatus || command.State != startClosedNoChargeState || command.LastErrorCategory != c.category || hold.Status != constants.WalletHoldStatusReleased {
				t.Fatalf("intent=%s command=%s/%s hold=%s", intent.Status, command.State, command.LastErrorCategory, hold.Status)
			}
			if got := f.messages(intentID); len(got) != 1 || !strings.Contains(got[0], c.text) || !strings.Contains(got[0], "not charged") {
				t.Fatalf("customer messages=%q, want one with %q", got, c.text)
			}
			// A late delivery answer changes nothing.
			if err := f.db.Transaction(func(tx *gorm.DB) error {
				return f.service.applyCommandFact(tx, models.JSONB{"cms_command_id": command.CMSCommandID.String(), "state": "OCPP_ACCEPTED"})
			}); err != nil {
				t.Fatalf("late command fact: %v", err)
			}
			if _, command, _ = loadStartAttempt(t, f.db, intentID); command.LastErrorCategory != c.category || command.State != startClosedNoChargeState {
				t.Fatalf("late answer changed the closed start: %s/%s", command.State, command.LastErrorCategory)
			}
		})
	}
}

// A start CMS saved but never sent (the process stopped in between) must not
// hold the customer's money for ever.
func TestStartNeverSentIsClosedWithPostgreSQL(t *testing.T) {
	f := newStartCloseFixture(t)
	intentID := f.start()
	if err := f.db.Exec(`UPDATE charging_start_intents SET status = 'REQUESTED', hal_command_id = NULL WHERE id = ?`, intentID).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Exec(`UPDATE hal_command_records SET state = 'PERSISTED', hal_command_id = NULL WHERE start_intent_id = ?`, intentID).Error; err != nil {
		t.Fatal(err)
	}
	f.hal.set(func(h *startCloseHAL) { h.commandStatus = http.StatusNotFound })
	f.age(intentID, time.Minute)
	f.pass()
	if intent, _, _ := loadStartAttempt(t, f.db, intentID); intent.Status != constants.StartIntentStatusRequested {
		t.Fatalf("intent %s inside the margin, want REQUESTED", intent.Status)
	}
	f.age(intentID, 3*time.Minute)
	f.pass()
	intent, command, hold := loadStartAttempt(t, f.db, intentID)
	if intent.Status != constants.StartIntentStatusExpired || command.LastErrorCategory != StartFailureNotSent || hold.Status != constants.WalletHoldStatusReleased {
		t.Fatalf("intent=%s command=%s hold=%s", intent.Status, command.LastErrorCategory, hold.Status)
	}
}

// If a start does turn up after CMS closed it, the charge is not lost: it
// becomes a normal session, the customer sees it, and it is billed in full.
func TestLateStartAfterCloseIsChargedWithPostgreSQL(t *testing.T) {
	f := newStartCloseFixture(t)
	ctx := context.Background()
	intentID := f.start()
	f.age(intentID, 3*time.Minute)
	f.pass()
	intent, command, hold := loadStartAttempt(t, f.db, intentID)
	if hold.Status != constants.WalletHoldStatusReleased {
		t.Fatalf("hold=%s, want RELEASED", hold.Status)
	}
	var before decimal.Decimal
	if err := f.db.Raw(`SELECT balance FROM wallets WHERE id = ?`, intent.WalletID).Scan(&before).Error; err != nil {
		t.Fatal(err)
	}
	started := time.Now().UTC().Add(-30 * time.Minute).Truncate(time.Microsecond)
	halTransactionID := uuid.New()
	f.hal.set(func(h *startCloseHAL) {
		h.commandState = "MATERIALIZED"
		h.transaction = map[string]any{"hal_transaction_id": halTransactionID, "cms_start_intent_id": intentID, "cms_command_id": command.CMSCommandID, "cpo_id": f.cpo.ID, "cms_charger_id": f.charger.ID, "cms_connector_id": f.connector.ID,
			"charger_ocpp_identity": f.charger.OCPPIdentity, "ocpp_connector_number": f.connector.ConnectorNumber, "ocpp_transaction_id": 77, "meter_start_wh": 1000, "actual_started_at": started, "stop_state": "NONE"}
	})
	evidence := halops.StartEvidence{HALTransactionID: halTransactionID, HALCommandID: *command.HALCommandID, CMSCommandID: command.CMSCommandID, CMSStartIntentID: intentID, CPOID: f.cpo.ID, CMSChargerID: f.charger.ID, CMSConnectorID: f.connector.ID,
		ChargerOCPPIdentity: f.charger.OCPPIdentity, OCPPConnectorNumber: f.connector.ConnectorNumber, OCPPTransactionID: 77, MeterStartWh: 1000, ActualStartedAt: started}
	if err := f.service.MaterializeAuthoritativeStart(ctx, evidence); err != nil {
		t.Fatalf("late start: %v", err)
	}
	if err := f.db.Exec(`UPDATE charging_start_intents SET updated_at = now() - interval '5 minutes' WHERE id = ?`, intentID).Error; err != nil {
		t.Fatal(err)
	}
	f.pass()
	var session models.ChargingSession
	if err := f.db.First(&session, "start_intent_id = ?", intentID).Error; err != nil || session.Status != constants.SessionStatusActive {
		t.Fatalf("late start session=%s err=%v, want ACTIVE", session.Status, err)
	}
	if err := f.service.MaterializeAuthoritativeCompletion(ctx, halops.CompletionEvidence{HALTransactionID: halTransactionID, CMSStartIntentID: intentID, CMSCommandID: command.CMSCommandID, CPOID: f.cpo.ID, CMSChargerID: f.charger.ID, CMSConnectorID: f.connector.ID,
		ChargerOCPPIdentity: f.charger.OCPPIdentity, OCPPConnectorNumber: f.connector.ConnectorNumber, OCPPTransactionID: 77, ActualStartedAt: started, MeterStartWh: 1000, ActualCompletedAt: started.Add(20 * time.Minute), MeterStopWh: 1500}); err != nil {
		t.Fatalf("complete late start: %v", err)
	}
	if err := f.db.First(&session, "id = ?", session.ID).Error; err != nil || session.SettlementStatus != "SETTLED" || !session.TotalAmount.IsPositive() {
		t.Fatalf("late charge settlement=%s amount=%s err=%v", session.SettlementStatus, session.TotalAmount, err)
	}
	var after decimal.Decimal
	if err := f.db.Raw(`SELECT balance FROM wallets WHERE id = ?`, intent.WalletID).Scan(&after).Error; err != nil {
		t.Fatal(err)
	}
	if !before.Sub(after).Equal(session.TotalAmount) {
		t.Fatalf("wallet moved %s, want %s", before.Sub(after), session.TotalAmount)
	}
}

// One start that can't be closed must not keep every other customer's money
// held: it is reported, and the starts after it still close.
func TestBrokenStartDoesNotBlockOthersWithPostgreSQL(t *testing.T) {
	broken, f := newStartCloseFixture(t), newStartCloseFixture(t)
	brokenID, intentID := broken.start(), f.start()
	broken.age(brokenID, 10*time.Minute)
	f.age(intentID, 3*time.Minute)
	setHold := func(status constants.WalletHoldStatus) {
		if err := f.db.Exec(`UPDATE wallet_holds SET status = ? WHERE start_intent_id = ?`, status, brokenID).Error; err != nil {
			t.Fatal(err)
		}
	}
	setHold(constants.WalletHoldStatusReconciling)
	if err := f.operations.ReconcilePending(context.Background(), 50); err == nil || !strings.Contains(err.Error(), brokenID.String()) {
		t.Fatalf("recovery pass error=%v, want the broken start named", err)
	}
	if intent, _, hold := loadStartAttempt(t, f.db, intentID); intent.Status != constants.StartIntentStatusExpired || hold.Status != constants.WalletHoldStatusReleased {
		t.Fatalf("start after the broken one: intent=%s hold=%s", intent.Status, hold.Status)
	}
	setHold(constants.WalletHoldStatusHeld)
	broken.age(brokenID, 10*time.Minute)
	f.pass()
	if _, _, hold := loadStartAttempt(t, f.db, brokenID); hold.Status != constants.WalletHoldStatusReleased {
		t.Fatalf("repaired start hold=%s, want RELEASED", hold.Status)
	}
}
