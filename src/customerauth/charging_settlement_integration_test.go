package customerauth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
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
	return &settlementHarness{t: t, ctx: ctx, db: gormDB, service: service, fixture: fixture, ocppID: 5000}
}

func (h *settlementHarness) setChargerMaxPowerKW(kw float64) {
	h.t.Helper()
	if err := h.db.Model(&models.Charger{}).Where("id = ?", h.fixture.charger.ID).Update("max_power_kw", kw).Error; err != nil {
		h.t.Fatalf("set charger max power: %v", err)
	}
}

// start creates a fresh customer, starts on a fresh connector and
// materializes the HAL start `duration` before now with meter start 100 Wh.
func (h *settlementHarness) start(duration time.Duration) settlementRun {
	h.t.Helper()
	principal := createChargingAdmissionCustomer(h.t, h.db, h.fixture.cpo.ID, time.Now().UTC())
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

// TestHubSettlementOverHoldWithPostgreSQL pins today's over-hold outcome:
// nothing is debited and the session and hold wait in RECONCILIATION_REQUIRED.
func TestHubSettlementOverHoldWithPostgreSQL(t *testing.T) {
	h := newSettlementHarness(t)
	h.setChargerMaxPowerKW(60)
	run := h.start(2 * time.Hour)
	h.complete(&run, whForAmount(run.hold.Amount))
	if !run.session.TotalAmount.GreaterThan(run.hold.Amount) {
		t.Fatalf("test energy billed %s, not above hold %s", run.session.TotalAmount, run.hold.Amount)
	}
	if run.session.Status != constants.SessionStatusReconciliationRequired || run.session.SettlementStatus != "RECONCILIATION_REQUIRED" || run.hold.Status != constants.WalletHoldStatusReconciling {
		t.Fatalf("over-hold session=%s/%s hold=%s, want RECONCILIATION_REQUIRED", run.session.Status, run.session.SettlementStatus, run.hold.Status)
	}
	if debits, payments := h.money(run); len(debits) != 0 || payments != 0 {
		t.Fatalf("over-hold wrote ledger=%d payments=%d", len(debits), payments)
	}
	if balance := h.wallet(run).Balance; !balance.Equal(decimal.RequireFromString("1000.00")) {
		t.Fatalf("over-hold wallet balance=%s, want unchanged", balance)
	}
}
