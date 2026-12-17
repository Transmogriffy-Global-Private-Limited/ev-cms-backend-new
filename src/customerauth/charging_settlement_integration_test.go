package customerauth

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/walletsite"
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
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// settlementHarness drives real customer starts through authoritative HAL
// start and completion evidence so settleCompletedSession runs exactly as it
// does for a live Hub session (energy tariff 10/kWh, CGST 9% + SGST 9%).
type settlementHarness struct {
	t       *testing.T
	ctx     context.Context
	db      *gorm.DB
	service *Service
	fixture chargingAdmissionFixture
	ocppID  int64
	hal     *fakeHALStops
}

// fakeHALStops is the harness HAL's stop behaviour. By default a stop is
// answered AMBIGUOUS (what HAL says for an offline charger) and remembered,
// so the exact command lookup returns it.
type fakeHALStops struct {
	mu           sync.Mutex
	stopState    string
	stopStatus   int // non-zero: answer every stop with this HTTP status
	lookupStatus int // non-zero: answer every command lookup with this status
	requests     []fakeHALStopRequest
	commands     map[uuid.UUID]fakeHALCommand
	// transactions answers the exact transaction read by HAL transaction ID.
	transactions map[uuid.UUID]map[string]any
}

type fakeHALStopRequest struct {
	CMSCommandID           uuid.UUID `json:"cms_command_id"`
	CMSChargingSessionID   uuid.UUID `json:"cms_charging_session_id"`
	RequestedStopInitiator string    `json:"requested_stop_initiator"`
	RequestedStopReason    string    `json:"requested_stop_reason"`
}

type fakeHALCommand struct {
	halCommandID uuid.UUID
	state        string
}

func (f *fakeHALStops) set(change func(*fakeHALStops)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f)
}

func (f *fakeHALStops) stopsFor(sessionID uuid.UUID) []fakeHALStopRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []fakeHALStopRequest
	for _, request := range f.requests {
		if request.CMSChargingSessionID == sessionID {
			out = append(out, request)
		}
	}
	return out
}

type settlementRun struct {
	principal Principal
	session   models.ChargingSession
	hold      models.WalletHold
	evidence  halops.CompletionEvidence
}

func newSettlementHarness(t *testing.T) *settlementHarness {
	t.Helper()
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	gormDB, sqlDB, err := db.Open(ctx, databaseURL)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.ApplyMigrations(ctx, sqlDB); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	stops := &fakeHALStops{stopState: "AMBIGUOUS", commands: map[uuid.UUID]fakeHALCommand{}, transactions: map[uuid.UUID]map[string]any{}}
	halServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch {
		case request.Method == http.MethodPut && strings.HasPrefix(request.URL.Path, "/v1/mappings/chargers/"):
			writer.WriteHeader(http.StatusNoContent)
		case request.Method == http.MethodPost && request.URL.Path == "/v1/remote-commands/start":
			var start struct {
				CMSCommandID uuid.UUID `json:"cms_command_id"`
			}
			if err := json.NewDecoder(request.Body).Decode(&start); err != nil {
				t.Errorf("decode HAL start: %v", err)
			}
			_ = json.NewEncoder(writer).Encode(map[string]any{"command": map[string]any{
				"hal_command_id": uuid.New(), "cms_command_id": start.CMSCommandID,
				"kind": "START", "state": "OCPP_ACCEPTED", "updated_at": time.Now().UTC(),
			}})
		case request.Method == http.MethodPost && request.URL.Path == "/v1/remote-commands/stop":
			// HAL's answer for a stop sent while the charger is offline.
			var stop fakeHALStopRequest
			if err := json.NewDecoder(request.Body).Decode(&stop); err != nil {
				t.Errorf("decode HAL stop: %v", err)
			}
			stops.mu.Lock()
			status, state := stops.stopStatus, stops.stopState
			if status == 0 {
				stops.requests = append(stops.requests, stop)
				stops.commands[stop.CMSCommandID] = fakeHALCommand{halCommandID: uuid.New(), state: state}
			}
			command := stops.commands[stop.CMSCommandID]
			stops.mu.Unlock()
			if status != 0 {
				writer.WriteHeader(status)
				return
			}
			_ = json.NewEncoder(writer).Encode(map[string]any{"command": map[string]any{
				"hal_command_id": command.halCommandID, "cms_command_id": stop.CMSCommandID,
				"kind": "STOP", "state": state, "updated_at": time.Now().UTC(),
			}})
		case request.Method == http.MethodGet && strings.HasPrefix(request.URL.Path, "/v1/transactions/"):
			id, err := uuid.Parse(strings.TrimPrefix(request.URL.Path, "/v1/transactions/"))
			stops.mu.Lock()
			transaction, known := stops.transactions[id]
			stops.mu.Unlock()
			if err != nil || !known {
				http.NotFound(writer, request)
				return
			}
			_ = json.NewEncoder(writer).Encode(map[string]any{"transaction": transaction})
		case request.Method == http.MethodGet && request.URL.Path == "/v1/remote-commands":
			id, err := uuid.Parse(request.URL.Query().Get("cms_command_id"))
			stops.mu.Lock()
			status := stops.lookupStatus
			command, known := stops.commands[id]
			stops.mu.Unlock()
			switch {
			case status != 0:
				writer.WriteHeader(status)
			case err != nil || !known:
				http.NotFound(writer, request)
			default:
				_ = json.NewEncoder(writer).Encode(map[string]any{"command": map[string]any{
					"hal_command_id": command.halCommandID, "cms_command_id": id,
					"kind": "STOP", "state": command.state, "updated_at": time.Now().UTC(),
				}})
			}
		default:
			http.NotFound(writer, request)
		}
	}))
	t.Cleanup(halServer.Close)
	fixture := newChargingAdmissionFixture(t, gormDB)
	service, err := NewService(gormDB, config.Auth{}, false, nil, nil)
	if err != nil {
		t.Fatalf("create customer service: %v", err)
	}
	halConfig := config.HAL{BaseURL: halServer.URL, CMSBearerToken: "test", MeterStaleAfter: time.Minute, ConnectionStaleAfter: 15 * time.Minute}
	service.WithHALOperations(halops.New(gormDB, halConfig), liveops.New(gormDB, halConfig), halConfig)
	return &settlementHarness{t: t, ctx: ctx, db: gormDB, service: service, fixture: fixture, ocppID: 5000, hal: stops}
}

func (h *settlementHarness) setChargerMaxPowerKW(kw float64) {
	h.t.Helper()
	if err := h.db.Model(&models.Charger{}).Where("id = ?", h.fixture.charger.ID).Update("max_power_kw", kw).Error; err != nil {
		h.t.Fatalf("set charger max power: %v", err)
	}
}

// start creates a fresh customer (wallet 1000.00), starts on a fresh
// connector and materializes the HAL start `duration` before now with meter
// start 100 Wh.
func (h *settlementHarness) start(duration time.Duration) settlementRun {
	h.t.Helper()
	return h.startWithBalance(duration, "1000.00")
}

func (h *settlementHarness) startWithBalance(duration time.Duration, balance string) settlementRun {
	h.t.Helper()
	principal := createChargingAdmissionCustomer(h.t, h.db, h.fixture.cpo.ID, time.Now().UTC())
	if err := h.db.Model(&models.Wallet{}).Where("id = ?", principal.Wallet.ID).Update("balance", decimal.RequireFromString(balance)).Error; err != nil {
		h.t.Fatalf("set opening balance: %v", err)
	}
	connector := h.fixture.newConnector(h.t)
	setChargingAdmissionProjection(h.t, h.db, h.fixture, connector.ID, "ONLINE", "Available", time.Now().UTC())
	response, err := h.service.StartCharging(h.ctx, principal, ChargingStartRequest{ChargerID: h.fixture.charger.ChargerID, ConnectorID: connector.ID}, uuid.NewString())
	if err != nil || response.Status != constants.StartIntentStatusProtocolAcknowledged {
		h.t.Fatalf("start response=%+v err=%v", response, err)
	}
	intent, command, hold := loadStartAttempt(h.t, h.db, response.StartIntentID)
	h.ocppID++
	startedAt := time.Now().UTC().Add(-duration).Truncate(time.Second)
	halTransactionID := uuid.New()
	if err := h.service.MaterializeAuthoritativeStart(h.ctx, halops.StartEvidence{HALTransactionID: halTransactionID, HALCommandID: *command.HALCommandID, CMSCommandID: command.CMSCommandID, CMSStartIntentID: intent.ID, CPOID: h.fixture.cpo.ID, CMSChargerID: h.fixture.charger.ID, CMSConnectorID: connector.ID, ChargerOCPPIdentity: h.fixture.charger.OCPPIdentity, OCPPConnectorNumber: connector.ConnectorNumber, OCPPTransactionID: h.ocppID, MeterStartWh: 100, ActualStartedAt: startedAt}); err != nil {
		h.t.Fatalf("materialize start: %v", err)
	}
	var session models.ChargingSession
	if err := h.db.First(&session, "hal_transaction_id = ?", halTransactionID).Error; err != nil {
		h.t.Fatalf("load materialized session: %v", err)
	}
	evidence := halops.CompletionEvidence{HALTransactionID: halTransactionID, CMSStartIntentID: intent.ID, CMSCommandID: command.CMSCommandID, CPOID: h.fixture.cpo.ID, CMSChargerID: h.fixture.charger.ID, CMSConnectorID: connector.ID, ChargerOCPPIdentity: h.fixture.charger.OCPPIdentity, OCPPConnectorNumber: connector.ConnectorNumber, OCPPTransactionID: h.ocppID, ActualStartedAt: startedAt, MeterStartWh: 100, ActualCompletedAt: startedAt.Add(duration), OCPPStopReason: "Local"}
	return settlementRun{principal: principal, session: session, hold: hold, evidence: evidence}
}

// complete delivers the authoritative completion with `consumedWh` energy.
func (h *settlementHarness) complete(run *settlementRun, consumedWh int64) {
	h.t.Helper()
	run.evidence.MeterStopWh = run.evidence.MeterStartWh + consumedWh
	if err := h.service.MaterializeAuthoritativeCompletion(h.ctx, run.evidence); err != nil {
		h.t.Fatalf("materialize completion: %v", err)
	}
	h.reload(run)
}

func (h *settlementHarness) reload(run *settlementRun) {
	h.t.Helper()
	if err := h.db.First(&run.session, "id = ?", run.session.ID).Error; err != nil {
		h.t.Fatalf("reload session: %v", err)
	}
	if err := h.db.First(&run.hold, "id = ?", run.hold.ID).Error; err != nil {
		h.t.Fatalf("reload hold: %v", err)
	}
}

func (h *settlementHarness) wallet(run settlementRun) models.Wallet {
	h.t.Helper()
	var wallet models.Wallet
	if err := h.db.First(&wallet, "id = ?", run.principal.Wallet.ID).Error; err != nil {
		h.t.Fatalf("load wallet: %v", err)
	}
	return wallet
}

func (h *settlementHarness) money(run settlementRun) (debits []models.WalletTransaction, payments int64) {
	h.t.Helper()
	if err := h.db.Where("session_id = ?", run.session.ID).Find(&debits).Error; err != nil {
		h.t.Fatalf("load ledger rows: %v", err)
	}
	if err := h.db.Model(&models.Payment{}).Where("session_id = ?", run.session.ID).Count(&payments).Error; err != nil {
		h.t.Fatalf("count payments: %v", err)
	}
	return debits, payments
}

func (h *settlementHarness) traceSummaries(run settlementRun) []string {
	h.t.Helper()
	var summaries []string
	if err := h.db.Model(&models.ChargingTraceEvent{}).Where("trace_id = ? AND phase = ?", *run.session.TraceID, "POST_STOP").Order("occurred_at, recorded_at").Pluck("summary", &summaries).Error; err != nil {
		h.t.Fatalf("load trace summaries: %v", err)
	}
	return summaries
}

// whForAmount is the energy that bills strictly more than amount at
// 10/kWh + 18% GST (11.80 per kWh).
func whForAmount(amount decimal.Decimal) int64 {
	return amount.Div(decimal.RequireFromString("11.80")).Mul(decimal.NewFromInt(1000)).Ceil().IntPart() + 1000
}

func requireSettled(t *testing.T, h *settlementHarness, run settlementRun, wantAmount decimal.Decimal, wantBalance decimal.Decimal) {
	t.Helper()
	if run.session.Status != constants.SessionStatusCompleted || run.session.SettlementStatus != "SETTLED" || run.session.SettledAt == nil {
		t.Fatalf("session status=%s settlement=%s settled_at=%v, want COMPLETED/SETTLED", run.session.Status, run.session.SettlementStatus, run.session.SettledAt)
	}
	if !run.session.TotalAmount.Equal(wantAmount) {
		t.Fatalf("session total_amount=%s, want %s", run.session.TotalAmount, wantAmount)
	}
	if run.hold.Status != constants.WalletHoldStatusCaptured || run.hold.CapturedAt == nil {
		t.Fatalf("hold status=%s captured_at=%v, want CAPTURED", run.hold.Status, run.hold.CapturedAt)
	}
	debits, payments := h.money(run)
	if wantAmount.IsZero() {
		if len(debits) != 0 || payments != 0 {
			t.Fatalf("zero-amount settlement wrote ledger=%d payments=%d", len(debits), payments)
		}
	} else {
		if len(debits) != 1 || payments != 1 {
			t.Fatalf("ledger rows=%d payments=%d, want exactly 1 and 1", len(debits), payments)
		}
		debit := debits[0]
		if debit.TransactionType != constants.WalletTransactionTypeDebit || !debit.Amount.Equal(wantAmount) || debit.Status != constants.FinancialStatusCompleted || debit.IdempotencyKey == nil || *debit.IdempotencyKey != "charging-settlement-"+run.session.ID.String() || debit.Description != "Charging session settlement" {
			t.Fatalf("ledger row=%+v, want one COMPLETED DEBIT of %s keyed to the session", debit, wantAmount)
		}
	}
	if balance := h.wallet(run).Balance; !balance.Equal(wantBalance) {
		t.Fatalf("wallet balance=%s, want %s", balance, wantBalance)
	}
}

// TestHubSettlementWithinHoldWithPostgreSQL pins today's within-hold Hub
// settlement: one debit, one payment, hold captured, COMPLETED/SETTLED, and a
// duplicate completion or a settlement reconciler pass never debits twice.
func TestHubSettlementWithinHoldWithPostgreSQL(t *testing.T) {
	h := newSettlementHarness(t)
	run := h.start(time.Hour)
	h.complete(&run, 1000)
	opening := decimal.RequireFromString("1000.00")
	amount := decimal.RequireFromString("11.80")
	requireSettled(t, h, run, amount, opening.Sub(amount))
	if summaries := h.traceSummaries(run); len(summaries) == 0 || summaries[len(summaries)-1] != "Wallet debit and settlement completed" {
		t.Fatalf("settlement trace summaries=%v", summaries)
	}

	// The customer's wallet list tags the debit with the hub it was spent at.
	list, err := h.service.ListCustomerWalletTransactions(h.ctx, run.principal, CustomerWalletTransactionQuery{})
	if err != nil || len(list.Transactions) != 1 {
		t.Fatalf("wallet list = %+v %v", list, err)
	}
	if site := list.Transactions[0].Site; site == nil || site.Kind != walletsite.KindHub || site.HubID == nil || *site.HubID != *h.fixture.charger.HubID ||
		site.HubName == nil || *site.HubName != "Admission hub" || site.ZoneID != nil || site.BookingID != nil {
		t.Fatalf("hub debit site = %+v", list.Transactions[0].Site)
	}

	// A duplicate completion (HAL retry / recovery read) changes nothing.
	if err := h.service.MaterializeAuthoritativeCompletion(h.ctx, run.evidence); err != nil {
		t.Fatalf("duplicate completion: %v", err)
	}
	if err := h.service.ReconcileCompletedSettlements(h.ctx, 50); err != nil {
		t.Fatalf("settlement reconciler: %v", err)
	}
	h.reload(&run)
	requireSettled(t, h, run, amount, opening.Sub(amount))
}

// TestHubSettlementZeroEnergyWithPostgreSQL pins the zero-amount path: no
// ledger row or payment, hold captured, COMPLETED/SETTLED.
func TestHubSettlementZeroEnergyWithPostgreSQL(t *testing.T) {
	h := newSettlementHarness(t)
	run := h.start(10 * time.Minute)
	h.complete(&run, 0)
	requireSettled(t, h, run, decimal.Zero, decimal.RequireFromString("1000.00"))
	if err := h.service.MaterializeAuthoritativeCompletion(h.ctx, run.evidence); err != nil {
		t.Fatalf("duplicate zero completion: %v", err)
	}
	h.reload(&run)
	requireSettled(t, h, run, decimal.Zero, decimal.RequireFromString("1000.00"))
}

// TestHubSettlementOverHoldDebitsInFullWithPostgreSQL pins ADR 0018 rule 19:
// a plausible charge above the hold is debited in full in one ledger row,
// the wallet may go negative, and a negative wallet blocks the next start.
func TestHubSettlementOverHoldDebitsInFullWithPostgreSQL(t *testing.T) {
	h := newSettlementHarness(t)
	h.setChargerMaxPowerKW(60)
	opening := decimal.RequireFromString("1000.00")

	// Above the hold, still inside the balance (the customer topped up to
	// 2000.00 while charging).
	run := h.start(2 * time.Hour)
	toppedUp := decimal.RequireFromString("2000.00")
	if err := h.db.Model(&models.Wallet{}).Where("id = ?", run.principal.Wallet.ID).Update("balance", toppedUp).Error; err != nil {
		t.Fatalf("top up during session: %v", err)
	}
	h.complete(&run, whForAmount(run.hold.Amount))
	if !run.session.TotalAmount.GreaterThan(run.hold.Amount) || run.session.TotalAmount.GreaterThan(toppedUp) {
		t.Fatalf("test energy billed %s, want above hold %s and within %s", run.session.TotalAmount, run.hold.Amount, toppedUp)
	}
	requireSettled(t, h, run, run.session.TotalAmount, toppedUp.Sub(run.session.TotalAmount))
	summaries := h.traceSummaries(run)
	if len(summaries) < 2 || summaries[len(summaries)-1] != "Charge exceeded the wallet hold and was debited in full" || summaries[len(summaries)-2] != "Wallet debit and settlement completed" {
		t.Fatalf("overshoot trace summaries=%v", summaries)
	}
	var overshootEvent models.ChargingTraceEvent
	if err := h.db.Where("trace_id = ? AND summary = ?", *run.session.TraceID, "Charge exceeded the wallet hold and was debited in full").First(&overshootEvent).Error; err != nil {
		t.Fatalf("load overshoot trace event: %v", err)
	}
	wantOvershoot := run.session.TotalAmount.Sub(run.hold.Amount).String()
	if overshootEvent.Data["overshoot_amount"] != wantOvershoot || overshootEvent.Data["hold_amount"] != run.hold.Amount.String() || overshootEvent.Data["amount"] != run.session.TotalAmount.String() {
		t.Fatalf("overshoot trace data=%v, want overshoot %s", overshootEvent.Data, wantOvershoot)
	}

	// Above the whole balance: the wallet goes negative.
	negative := h.start(2 * time.Hour)
	h.complete(&negative, whForAmount(decimal.RequireFromString("1100.00")))
	wantBalance := opening.Sub(negative.session.TotalAmount)
	if !wantBalance.IsNegative() {
		t.Fatalf("test energy billed %s, want above the %s balance", negative.session.TotalAmount, opening)
	}
	requireSettled(t, h, negative, negative.session.TotalAmount, wantBalance)

	// Duplicate completion and a reconciler pass never debit again.
	if err := h.service.MaterializeAuthoritativeCompletion(h.ctx, negative.evidence); err != nil {
		t.Fatalf("duplicate overshoot completion: %v", err)
	}
	if err := h.service.ReconcileCompletedSettlements(h.ctx, 50); err != nil {
		t.Fatalf("settlement reconciler: %v", err)
	}
	h.reload(&negative)
	requireSettled(t, h, negative, negative.session.TotalAmount, wantBalance)

	// The customer sees the debt and cannot start until it is cleared.
	view := customerWalletView(h.wallet(negative), models.Settings{CPOID: h.fixture.cpo.ID})
	if view.Balance != wantBalance.StringFixed(2) || view.UsableBalance != "0.00" || view.MinimumRechargeAmount != wantBalance.Neg().StringFixed(2) {
		t.Fatalf("negative wallet view=%+v, want balance %s and minimum recharge %s", view, wantBalance.StringFixed(2), wantBalance.Neg().StringFixed(2))
	}
	connector := h.fixture.newConnector(t)
	setChargingAdmissionProjection(t, h.db, h.fixture, connector.ID, "ONLINE", "Available", time.Now().UTC())
	// StartCharging already created the charger mapping; mark it synchronized.
	if err := h.db.Model(&models.HALChargerMapping{}).Where("cms_charger_id = ?", h.fixture.charger.ID).Update("sync_state", "SYNCHRONIZED").Error; err != nil {
		t.Fatalf("synchronize mapping: %v", err)
	}
	response := requireCustomerChargeability(t, h.service, negative.principal, h.fixture.charger.ChargerID)
	assertCustomerConnectorChargeability(t, response, connector.ID, false, chargeabilityWalletMinimumBalanceNotMet)
	_, err := h.service.StartCharging(h.ctx, negative.principal, ChargingStartRequest{ChargerID: h.fixture.charger.ChargerID, ConnectorID: connector.ID}, uuid.NewString())
	var apiError *APIError
	if !errors.As(err, &apiError) || apiError.Code != "wallet_minimum_balance_not_met" {
		t.Fatalf("start with negative wallet error=%v, want wallet_minimum_balance_not_met", err)
	}

	// While any wallet is negative, migration 000094 DOWN refuses to run.
	down, err := os.ReadFile("../../db/migrations/000094_wallet_negative_balance.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	tx := h.db.Begin()
	defer tx.Rollback()
	if downErr := tx.Exec(string(down)).Error; downErr == nil || !strings.Contains(downErr.Error(), "000094 down refused") {
		t.Fatalf("000094 down with a negative wallet = %v, want refusal", downErr)
	}
}

// TestHubSettlementImplausibleOvershootWaitsWithPostgreSQL pins the meter
// sanity guard: energy above max_power_kw x hours x 1.10 is not debited and
// waits in RECONCILIATION_REQUIRED; once plausible (e.g. the charger's rated
// power is corrected) the settlement reconciler debits it in full. A charger
// with no rated power is not checked.
func TestHubSettlementImplausibleOvershootWaitsWithPostgreSQL(t *testing.T) {
	h := newSettlementHarness(t)
	opening := decimal.RequireFromString("1000.00")
	h.setChargerMaxPowerKW(60)
	run := h.start(10 * time.Minute) // 60 kW x 1/6 h x 1.10 = 11 kWh at most
	h.complete(&run, whForAmount(run.hold.Amount))
	if !run.session.TotalAmount.GreaterThan(run.hold.Amount) {
		t.Fatalf("test energy billed %s, not above hold %s", run.session.TotalAmount, run.hold.Amount)
	}
	if run.session.Status != constants.SessionStatusReconciliationRequired || run.session.SettlementStatus != "RECONCILIATION_REQUIRED" || run.hold.Status != constants.WalletHoldStatusReconciling {
		t.Fatalf("implausible overshoot session=%s/%s hold=%s, want RECONCILIATION_REQUIRED", run.session.Status, run.session.SettlementStatus, run.hold.Status)
	}
	if debits, payments := h.money(run); len(debits) != 0 || payments != 0 {
		t.Fatalf("implausible overshoot wrote ledger=%d payments=%d", len(debits), payments)
	}
	if balance := h.wallet(run).Balance; !balance.Equal(opening) {
		t.Fatalf("implausible overshoot wallet balance=%s, want unchanged", balance)
	}
	if err := h.service.ReconcileCompletedSettlements(h.ctx, 50); err != nil {
		t.Fatalf("settlement reconciler while implausible: %v", err)
	}
	h.reload(&run)
	if run.session.Status != constants.SessionStatusReconciliationRequired {
		t.Fatalf("reconciler settled an implausible reading: %s", run.session.Status)
	}

	// The ceiling is inclusive: 7.4 kW x 1 h x 1.10 = 8140 Wh is debited,
	// 8141 Wh waits. A 50.00 wallet keeps the hold below both amounts.
	h.setChargerMaxPowerKW(7.4)
	small := decimal.RequireFromString("50.00")
	edge := h.startWithBalance(time.Hour, "50.00")
	h.complete(&edge, 8140)
	if !edge.session.TotalAmount.GreaterThan(edge.hold.Amount) {
		t.Fatalf("edge energy billed %s, not above hold %s", edge.session.TotalAmount, edge.hold.Amount)
	}
	requireSettled(t, h, edge, edge.session.TotalAmount, small.Sub(edge.session.TotalAmount))
	over := h.startWithBalance(time.Hour, "50.00")
	h.complete(&over, 8141)
	if over.session.Status != constants.SessionStatusReconciliationRequired {
		t.Fatalf("8141 Wh on 7.4 kW for 1 h settled as %s, want RECONCILIATION_REQUIRED", over.session.Status)
	}

	// Unknown rated power (0) is not checked; the waiting row from above is
	// settled in full by the reconciler.
	h.setChargerMaxPowerKW(0)
	if err := h.service.ReconcileCompletedSettlements(h.ctx, 50); err != nil {
		t.Fatalf("settlement reconciler: %v", err)
	}
	h.reload(&run)
	requireSettled(t, h, run, run.session.TotalAmount, opening.Sub(run.session.TotalAmount))
}
