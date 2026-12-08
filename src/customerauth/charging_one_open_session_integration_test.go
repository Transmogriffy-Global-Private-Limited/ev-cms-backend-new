package customerauth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/halops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/liveops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
)

// TestOneOpenChargingSessionPerCustomerWithPostgreSQL pins ADR 0018 rule 24:
// one customer account may have only one open start intent or occupying
// session at a time, on any charger of the CPO. Same-connector replay, other
// customers and connector-level reasons keep their existing behaviour.
func TestOneOpenChargingSessionPerCustomerWithPostgreSQL(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	gormDB, sqlDB, err := db.Open(ctx, databaseURL)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	defer sqlDB.Close()
	if err := db.ApplyMigrations(ctx, sqlDB); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	var halStarts atomic.Int32
	halServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch {
		case request.Method == http.MethodPut && strings.HasPrefix(request.URL.Path, "/v1/mappings/chargers/"):
			writer.WriteHeader(http.StatusNoContent)
		case request.Method == http.MethodPost && request.URL.Path == "/v1/remote-commands/start":
			halStarts.Add(1)
			var start struct {
				CMSCommandID uuid.UUID `json:"cms_command_id"`
			}
			if err := json.NewDecoder(request.Body).Decode(&start); err != nil {
				t.Errorf("decode HAL start: %v", err)
			}
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"command": map[string]any{"hal_command_id": uuid.New(), "cms_command_id": start.CMSCommandID, "kind": "START", "state": "OCPP_ACCEPTED", "updated_at": time.Now().UTC()},
			})
		default:
			http.NotFound(writer, request)
		}
	}))
	defer halServer.Close()

	fixture := newChargingAdmissionFixture(t, gormDB)
	if err := gormDB.Create(&models.HALChargerMapping{CMSChargerID: fixture.charger.ID, CPOID: fixture.cpo.ID, ChargerOCPPIdentity: fixture.charger.OCPPIdentity, SyncState: "SYNCHRONIZED", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}).Error; err != nil {
		t.Fatalf("create synchronized mapping: %v", err)
	}
	var tariff models.Tariff
	if err := gormDB.Where("cpo_id = ?", fixture.cpo.ID).First(&tariff).Error; err != nil {
		t.Fatalf("load fixture tariff: %v", err)
	}
	service, err := NewService(gormDB, config.Auth{}, false, nil, nil)
	if err != nil {
		t.Fatalf("create customer service: %v", err)
	}
	halConfig := config.HAL{BaseURL: halServer.URL, CMSBearerToken: "test", MeterStaleAfter: time.Minute, ConnectionStaleAfter: 15 * time.Minute}
	service.WithHALOperations(halops.New(gormDB, halConfig), liveops.New(gormDB, halConfig), halConfig)

	connectorA := fixture.connector
	connectorB := fixture.newConnector(t)
	connectorC := fixture.newConnector(t)
	available := func(connectors ...models.Connector) {
		for _, connector := range connectors {
			setChargingAdmissionProjection(t, gormDB, fixture, connector.ID, "ONLINE", "Available", time.Now().UTC())
		}
	}
	start := func(principal Principal, connector models.Connector) (ChargingStartResponse, error) {
		return service.StartCharging(ctx, principal, ChargingStartRequest{ChargerID: fixture.charger.ChargerID, ConnectorID: connector.ID}, uuid.NewString())
	}
	requireAlreadyOpen := func(label string, err error) {
		t.Helper()
		var apiError *APIError
		if !errors.As(err, &apiError) || apiError.Status != http.StatusConflict || apiError.Code != "charging_session_already_open" {
			t.Fatalf("%s: error=%v, want 409 charging_session_already_open", label, err)
		}
	}
	endIntent := func(intentID uuid.UUID) {
		t.Helper()
		if err := gormDB.Model(&models.ChargingStartIntent{}).Where("id = ?", intentID).Update("status", constants.StartIntentStatusExpired).Error; err != nil {
			t.Fatalf("terminalize start intent: %v", err)
		}
		if err := gormDB.Model(&models.WalletHold{}).Where("start_intent_id = ?", intentID).Updates(map[string]any{"status": constants.WalletHoldStatusReleased, "released_at": time.Now().UTC()}).Error; err != nil {
			t.Fatalf("release start intent hold: %v", err)
		}
	}
	chargerReason := func(response CustomerChargeabilityResponse) (bool, string) {
		return response.Chargers[0].CanCharge, response.Chargers[0].ChargeabilityReason
	}

	// No open charging: every free connector is AVAILABLE.
	available(connectorA, connectorB, connectorC)
	response := requireCustomerChargeability(t, service, fixture.firstPrincipal, fixture.charger.ChargerID)
	assertCustomerConnectorChargeability(t, response, connectorB.ID, true, chargeabilityAvailable)

	// First start on A succeeds.
	first, err := start(fixture.firstPrincipal, connectorA)
	if err != nil {
		t.Fatalf("first start: response=%+v err=%v", first, err)
	}
	if halStarts.Load() != 1 {
		t.Fatalf("HAL start calls=%d, want 1", halStarts.Load())
	}

	// Same account, different free connector: refused with no side effects.
	available(connectorB)
	before := chargingAdmissionSideEffects(t, gormDB, fixture.cpo.ID)
	_, err = start(fixture.firstPrincipal, connectorB)
	requireAlreadyOpen("second connector while start intent open", err)
	if after := chargingAdmissionSideEffects(t, gormDB, fixture.cpo.ID); after != before {
		t.Fatalf("refused start created side effects: before=%+v after=%+v", before, after)
	}
	if halStarts.Load() != 1 {
		t.Fatalf("refused start called HAL: calls=%d", halStarts.Load())
	}

	// Same connector replay still returns the existing intent, not 409.
	replay, err := start(fixture.firstPrincipal, connectorA)
	if err != nil || replay.StartIntentID != first.StartIntentID {
		t.Fatalf("same-connector replay=%+v err=%v, want intent %s", replay, err, first.StartIntentID)
	}

	// Chargeability: own connector keeps START_IN_PROGRESS; other free
	// connectors say CUSTOMER_SESSION_OPEN, and so does the charger.
	available(connectorB, connectorC)
	response = requireCustomerChargeability(t, service, fixture.firstPrincipal, fixture.charger.ChargerID)
	assertCustomerConnectorChargeability(t, response, connectorA.ID, false, chargeabilityStartInProgress)
	assertCustomerConnectorChargeability(t, response, connectorB.ID, false, chargeabilityCustomerSessionOpen)
	assertCustomerConnectorChargeability(t, response, connectorC.ID, false, chargeabilityCustomerSessionOpen)
	if canCharge, reason := chargerReason(response); canCharge || reason != chargeabilityCustomerSessionOpen {
		t.Fatalf("charger chargeability can_charge=%t reason=%s, want false %s", canCharge, reason, chargeabilityCustomerSessionOpen)
	}
	// The open session's hold can use the whole usable balance; the account
	// reason must still win over the wallet reasons.
	var firstHold models.WalletHold
	if err := gormDB.First(&firstHold, "start_intent_id = ?", first.StartIntentID).Error; err != nil {
		t.Fatalf("load first hold: %v", err)
	}
	if err := gormDB.Model(&models.Wallet{}).Where("id = ?", fixture.firstPrincipal.Wallet.ID).Update("balance", firstHold.Amount).Error; err != nil {
		t.Fatalf("set wallet to hold amount: %v", err)
	}
	response = requireCustomerChargeability(t, service, fixture.firstPrincipal, fixture.charger.ChargerID)
	assertCustomerConnectorChargeability(t, response, connectorB.ID, false, chargeabilityCustomerSessionOpen)
	if canCharge, reason := chargerReason(response); canCharge || reason != chargeabilityCustomerSessionOpen {
		t.Fatalf("fully held wallet: charger can_charge=%t reason=%s, want false %s", canCharge, reason, chargeabilityCustomerSessionOpen)
	}
	if err := gormDB.Model(&models.Wallet{}).Where("id = ?", fixture.firstPrincipal.Wallet.ID).Update("balance", fixture.firstPrincipal.Wallet.Balance).Error; err != nil {
		t.Fatalf("restore wallet: %v", err)
	}
	// A stronger blocker on a connector still wins over the account reason.
	setChargingAdmissionProjection(t, gormDB, fixture, connectorC.ID, "ONLINE", "Faulted", time.Now().UTC())
	response = requireCustomerChargeability(t, service, fixture.firstPrincipal, fixture.charger.ChargerID)
	assertCustomerConnectorChargeability(t, response, connectorC.ID, false, chargeabilityConnectorFaulted)
	available(connectorC)

	// Another account is unaffected: it sees AVAILABLE and can start on B.
	response = requireCustomerChargeability(t, service, fixture.secondPrincipal, fixture.charger.ChargerID)
	assertCustomerConnectorChargeability(t, response, connectorB.ID, true, chargeabilityAvailable)
	assertCustomerConnectorChargeability(t, response, connectorA.ID, false, chargeabilityStartInProgress)
	if _, err := start(fixture.secondPrincipal, connectorB); err != nil {
		t.Fatalf("other customer start on free connector: %v", err)
	}

	// Close the first account's start intent so only sessions are tested.
	endIntent(first.StartIntentID)
	if _, err := start(fixture.firstPrincipal, connectorC); err != nil {
		t.Fatalf("start after own intent ended: %v", err)
	}
	var thirdIntent models.ChargingStartIntent
	if err := gormDB.Where("customer_id = ? AND connector_id = ?", fixture.firstPrincipal.CustomerID, connectorC.ID).First(&thirdIntent).Error; err != nil {
		t.Fatalf("load third intent: %v", err)
	}
	endIntent(thirdIntent.ID)

	// Every occupying session status blocks a new start on another connector;
	// a COMPLETED session does not. Sessions sit on connector A (free again).
	connectorD := fixture.newConnector(t)
	for _, status := range []constants.SessionStatus{constants.SessionStatusActive, constants.SessionStatusStopPending, constants.SessionStatusReconciliationRequired, constants.SessionStatusCompleted} {
		session := models.ChargingSession{ID: uuid.New(), CPOID: fixture.cpo.ID, TransactionID: time.Now().UnixNano(), CustomerID: fixture.firstPrincipal.CustomerID, ChargerID: fixture.charger.ID, ConnectorID: connectorA.ID, TariffID: tariff.ID, StartTime: time.Now().UTC(), Currency: "INR", Status: status, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
		if err := gormDB.Create(&session).Error; err != nil {
			t.Fatalf("create %s session: %v", status, err)
		}
		available(connectorD)
		response = requireCustomerChargeability(t, service, fixture.firstPrincipal, fixture.charger.ChargerID)
		if status == constants.SessionStatusCompleted {
			// The intent that produced a finished session is no longer open,
			// whatever status it was left in.
			finished := models.ChargingStartIntent{ID: uuid.New(), CPOID: fixture.cpo.ID, CustomerID: fixture.firstPrincipal.CustomerID, ChargerID: fixture.charger.ID, ConnectorID: connectorA.ID, WalletID: fixture.firstPrincipal.Wallet.ID, TariffID: tariff.ID, Status: constants.StartIntentStatusProtocolAcknowledged, MaterializedSessionID: &session.ID, CredentialHash: "1111111111111111111111111111111111111111111111111111111111111111", CredentialExpiresAt: time.Now().UTC().Add(time.Minute), CommandExpiresAt: time.Now().UTC().Add(time.Minute), TariffSnapshot: models.JSONB{}, TaxSnapshot: models.JSONB{}, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
			if err := gormDB.Create(&finished).Error; err != nil {
				t.Fatalf("create materialized start intent: %v", err)
			}
			response = requireCustomerChargeability(t, service, fixture.firstPrincipal, fixture.charger.ChargerID)
			assertCustomerConnectorChargeability(t, response, connectorD.ID, true, chargeabilityAvailable)
			if err := gormDB.Delete(&finished).Error; err != nil {
				t.Fatalf("delete materialized start intent: %v", err)
			}
		} else {
			assertCustomerConnectorChargeability(t, response, connectorD.ID, false, chargeabilityCustomerSessionOpen)
			before := chargingAdmissionSideEffects(t, gormDB, fixture.cpo.ID)
			_, err := start(fixture.firstPrincipal, connectorD)
			requireAlreadyOpen("session "+string(status), err)
			if after := chargingAdmissionSideEffects(t, gormDB, fixture.cpo.ID); after != before {
				t.Fatalf("%s: refused start created side effects: before=%+v after=%+v", status, before, after)
			}
		}
		if err := gormDB.Delete(&session).Error; err != nil {
			t.Fatalf("delete %s session: %v", status, err)
		}
	}

	// Two concurrent starts from one account on two free connectors: exactly
	// one wins, the other is refused as already open.
	racer := createChargingAdmissionCustomer(t, gormDB, fixture.cpo.ID, time.Now().UTC())
	raceOne, raceTwo := fixture.newConnector(t), fixture.newConnector(t)
	available(raceOne, raceTwo)
	var wait sync.WaitGroup
	results := make(chan error, 2)
	for _, connector := range []models.Connector{raceOne, raceTwo} {
		connector := connector
		wait.Add(1)
		go func() {
			defer wait.Done()
			_, err := start(racer, connector)
			results <- err
		}()
	}
	wait.Wait()
	close(results)
	var won, refused int
	for result := range results {
		if result == nil {
			won++
			continue
		}
		requireAlreadyOpen("concurrent same-account start", result)
		refused++
	}
	if won != 1 || refused != 1 {
		t.Fatalf("concurrent same-account starts won=%d refused=%d, want 1/1", won, refused)
	}
	var racerIntents int64
	if err := gormDB.Model(&models.ChargingStartIntent{}).Where("customer_id = ?", racer.CustomerID).Count(&racerIntents).Error; err != nil || racerIntents != 1 {
		t.Fatalf("concurrent same-account intents=%d err=%v, want 1", racerIntents, err)
	}
}
