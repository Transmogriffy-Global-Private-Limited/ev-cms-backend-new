// Package halops owns CMS-side operational integration mechanics above the
// frozen HAL wire adapter. Business services authorize requests before calling
// this package; this package never grants business authority.
package halops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/halclient"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/platformops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/workerobs"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Service is the CMS capability for HAL mapping, command delivery, and exact
// identity reconciliation. It deliberately exposes CMS-shaped request types,
// leaving halclient wire DTOs private to this integration boundary.
type Service struct {
	database                  *gorm.DB
	client                    *halclient.Client
	now                       func() time.Time
	startCommandAbsentHandler StartCommandAbsentHandler
	unstartedStartCloser      UnstartedStartCloser
	startMaterializer         StartMaterializer
	stopCommandAbsentHandler  StopCommandAbsentHandler
	stopCommandReconciler     StopCommandReconciler
	completionMaterializer    CompletionMaterializer
	completionObserver        CompletionReconciliationObserver
	settlementReconciler      SettlementReconciler
	stuckSessionCloser        StuckSessionCloser
	startReconcileAfter       time.Duration
	observer                  workerobs.Observer
	workerName                string
	workerInstanceKey         string
}

// StartCommandAbsentHandler lets the charging domain own the financial
// consequence of an exact HAL command absence without making halops depend on
// customerauth. The handler must be transactional and idempotent.
type StartCommandAbsentHandler func(context.Context, uuid.UUID) error

// UnstartedStartCloser lets the charging domain end a start whose window is
// over and for which HAL confirmed, after that, that no charge began. The
// last argument is HAL's final command state, or "" when HAL never had the
// command. It must be transactional and idempotent.
type UnstartedStartCloser func(context.Context, uuid.UUID, string) error

// startCloseMargin is how long after a start command expires CMS still waits
// before it closes a start with no charge. HAL refuses a StartTransaction
// that arrives after the command expired, so nothing new can begin by then;
// the margin covers a start HAL is still storing and clock differences.
const startCloseMargin = 2 * time.Minute

// StartEvidence is HAL's durable, authoritative OCPP start truth normalized
// for the CMS business projection. It is transport-neutral so the same
// materializer serves immutable fact ingestion and exact HAL lookup recovery.
type StartEvidence struct {
	HALTransactionID    uuid.UUID
	HALCommandID        uuid.UUID
	CMSCommandID        uuid.UUID
	CMSStartIntentID    uuid.UUID
	CPOID               uuid.UUID
	CMSChargerID        uuid.UUID
	CMSConnectorID      uuid.UUID
	ChargerOCPPIdentity string
	OCPPConnectorNumber int
	OCPPTransactionID   int64
	MeterStartWh        int64
	ActualStartedAt     time.Time
}

// StartMaterializer belongs to the charging domain because it owns sessions,
// wallet holds, and customer-visible projection state. halops only discovers
// durable HAL truth and invokes this explicit socket.
type StartMaterializer func(context.Context, StartEvidence) error

// CompletionEvidence is HAL's durable terminal transaction truth. It is
// intentionally separate from diagnostic trace and live-runtime projections.
type CompletionEvidence struct {
	HALTransactionID       uuid.UUID
	CMSStartIntentID       uuid.UUID
	CMSCommandID           uuid.UUID
	CPOID                  uuid.UUID
	CMSChargerID           uuid.UUID
	CMSConnectorID         uuid.UUID
	ChargerOCPPIdentity    string
	OCPPConnectorNumber    int
	OCPPTransactionID      int64
	ActualStartedAt        time.Time
	MeterStartWh           int64
	ActualCompletedAt      time.Time
	MeterStopWh            int64
	RequestedStopInitiator string
	RequestedStopReason    string
	OCPPStopReason         string
}

// CompletionMaterializer belongs to the charging domain because it validates
// the CMS projection and applies the normal completion/settlement transition.
type CompletionMaterializer func(context.Context, CompletionEvidence) error

// CompletionReconciliationObserver records safe, durable ambiguity diagnostics
// in the charging domain without making HAL protocol uncertainty into a result.
type CompletionReconciliationObserver func(context.Context, uuid.UUID, string, string, bool) error

// Stop callbacks keep session policy in the charging domain while halops owns
// exact provider lookup and durable command evidence.
type StopCommandAbsentHandler func(context.Context, uuid.UUID) error
type StopCommandReconciler func(context.Context, uuid.UUID, Command) error
type SettlementReconciler func(context.Context, int) error

// StuckSessionCloser closes, in bounded batches, sessions whose charger is
// offline and silent past the CPO timeout.
type StuckSessionCloser func(context.Context, int) error

// ErrCommandNotFound is returned only when HAL's exact CMS command lookup
// responds with HTTP 404. It is authoritative absence, not a transport error.
var ErrCommandNotFound = errors.New("HAL command not found")

const materializedSessionReconciliationCursor = "hal-materialized-session-completion"

func New(database *gorm.DB, cfg config.HAL) *Service {
	return &Service{database: database, client: halclient.New(cfg), now: func() time.Time { return time.Now().UTC() }, startReconcileAfter: cfg.StartReconcileAfter}
}

func (service *Service) Available() bool {
	return service != nil && service.client != nil && service.client.Available()
}

// RequeuePlatformFact adapts HAL's receiver-recovery result to the platform
// operation port without letting platform code reach into the wire client.
func (service *Service) RequeuePlatformFact(ctx context.Context, factID uuid.UUID, correlationID string) error {
	if !service.Available() {
		return &platformops.HALFactRequeueError{Status: 503, Code: "hal_unavailable"}
	}
	err := service.client.RequeueFact(ctx, factID, correlationID)
	if err == nil {
		return nil
	}
	if isHALHTTPStatus(err, 404) {
		return &platformops.HALFactRequeueError{Status: 404, Code: "hal_fact_not_found"}
	}
	if isHALHTTPStatus(err, 409) {
		return &platformops.HALFactRequeueError{Status: 409, Code: "hal_fact_not_reconciliation_required"}
	}
	return &platformops.HALFactRequeueError{Status: 502, Code: "hal_fact_requeue_failed"}
}

// WithStartCommandAbsentHandler connects exact command lookup to the business
// owner of start-intent and wallet-hold state.
func (service *Service) WithStartCommandAbsentHandler(handler StartCommandAbsentHandler) *Service {
	service.startCommandAbsentHandler = handler
	return service
}

// WithUnstartedStartCloser registers the business close of starts that ended
// without a charge.
func (service *Service) WithUnstartedStartCloser(closer UnstartedStartCloser) *Service {
	service.unstartedStartCloser = closer
	return service
}

func (service *Service) WithStartMaterializer(materializer StartMaterializer) *Service {
	service.startMaterializer = materializer
	return service
}

func (service *Service) WithStopCommandAbsentHandler(handler StopCommandAbsentHandler) *Service {
	service.stopCommandAbsentHandler = handler
	return service
}
func (service *Service) WithStopCommandReconciler(reconciler StopCommandReconciler) *Service {
	service.stopCommandReconciler = reconciler
	return service
}
func (service *Service) WithCompletionMaterializer(materializer CompletionMaterializer) *Service {
	service.completionMaterializer = materializer
	return service
}
func (service *Service) WithCompletionReconciliationObserver(observer CompletionReconciliationObserver) *Service {
	service.completionObserver = observer
	return service
}

// WithStuckSessionCloser registers the business close of sessions whose
// charger is offline and silent (ADR 0018 rule 21). It runs in every
// reconciliation pass.
func (service *Service) WithStuckSessionCloser(closer StuckSessionCloser) *Service {
	service.stuckSessionCloser = closer
	return service
}

func (service *Service) WithSettlementReconciler(reconciler SettlementReconciler) *Service {
	service.settlementReconciler = reconciler
	return service
}

func (service *Service) WithWorkerObserver(observer workerobs.Observer, workerName, instanceKey string) *Service {
	service.observer = observer
	service.workerName = workerName
	service.workerInstanceKey = instanceKey
	return service
}

type ConnectorMapping struct {
	CMSConnectorID      uuid.UUID
	OCPPConnectorNumber int
}

type ChargerMapping struct {
	CPOID               uuid.UUID
	CMSChargerID        uuid.UUID
	ChargerOCPPIdentity string
	ExpectedSerial      string
	Enabled             bool
	Connectors          []ConnectorMapping
}

type StartRequest struct {
	TraceID             uuid.UUID
	CMSCommandID        uuid.UUID
	CMSStartIntentID    uuid.UUID
	CPOID               uuid.UUID
	CustomerID          uuid.UUID
	CMSChargerID        uuid.UUID
	CMSConnectorID      uuid.UUID
	ChargerOCPPIdentity string
	OCPPConnectorNumber int
	Credential          string
	CredentialExpiresAt time.Time
	CommandExpiresAt    time.Time
	LimitType           string
	EnergyLimitWh       int64
	EnergyLimitSource   string
	MaxDurationSeconds  int64
	DurationLimitSource string
}

type StopRequest struct {
	TraceID                uuid.UUID
	CMSCommandID           uuid.UUID
	CMSChargingSessionID   uuid.UUID
	CPOID                  uuid.UUID
	CustomerID             uuid.UUID
	CMSChargerID           uuid.UUID
	CMSConnectorID         uuid.UUID
	ChargerOCPPIdentity    string
	OCPPConnectorNumber    int
	HALTransactionID       uuid.UUID
	OCPPTransactionID      int64
	RequestedStopInitiator string
	RequestedStopReason    string
	CommandExpiresAt       time.Time
}

type Command struct {
	HALCommandID      uuid.UUID
	CMSCommandID      uuid.UUID
	Kind              string
	State             string
	HALTransactionID  *uuid.UUID
	OCPPTransactionID *int64
	UpdatedAt         time.Time
}

func fromWireCommand(command halclient.Command) Command {
	return Command{HALCommandID: command.HALCommandID, CMSCommandID: command.CMSCommandID, Kind: command.Kind, State: command.State, HALTransactionID: command.HALTransactionID, OCPPTransactionID: command.OCPPTransactionID, UpdatedAt: command.UpdatedAt}
}

func (service *Service) SyncMapping(ctx context.Context, mapping ChargerMapping, correlationID string) error {
	return service.syncMappingForOperation(ctx, mapping, correlationID, "mapping_sync")
}

// EnsureChargerMapping builds the mapping from committed CMS inventory. A
// failed provider attempt leaves the durable mapping pending for reconciliation.
func (service *Service) EnsureChargerMapping(ctx context.Context, chargerID uuid.UUID, correlationID string) error {
	return service.ensureChargerMappingForOperation(ctx, chargerID, correlationID, "mapping_sync")
}

func (service *Service) ensureChargerMappingForOperation(ctx context.Context, chargerID uuid.UUID, correlationID, operation string) error {
	var charger models.Charger
	if err := service.database.WithContext(ctx).Preload("Connectors").First(&charger, "id = ?", chargerID).Error; err != nil {
		return fmt.Errorf("load charger mapping: %w", err)
	}
	mapping := ChargerMapping{CPOID: charger.CPOID, CMSChargerID: charger.ID, ChargerOCPPIdentity: charger.OCPPIdentity, ExpectedSerial: strings.TrimSpace(charger.SerialNumber), Enabled: charger.Status == "ACTIVE", Connectors: make([]ConnectorMapping, 0, len(charger.Connectors))}
	for _, connector := range charger.Connectors {
		mapping.Connectors = append(mapping.Connectors, ConnectorMapping{CMSConnectorID: connector.ID, OCPPConnectorNumber: connector.ConnectorNumber})
	}
	if len(mapping.Connectors) == 0 {
		return errors.New("charger mapping requires at least one connector")
	}
	return service.syncMappingForOperation(ctx, mapping, correlationID, operation)
}

func (service *Service) syncMappingForOperation(ctx context.Context, mapping ChargerMapping, correlationID, operation string) error {
	if !service.Available() {
		outcome := halclient.ErrUnavailable
		service.recordMappingOutcome(ctx, mapping.CMSChargerID, correlationID, operation, outcome)
		return outcome
	}
	connectors := make([]halclient.ConnectorMapping, 0, len(mapping.Connectors))
	for _, connector := range mapping.Connectors {
		connectors = append(connectors, halclient.ConnectorMapping{CMSConnectorID: connector.CMSConnectorID, OCPPConnectorNumber: connector.OCPPConnectorNumber})
	}
	err := service.client.SyncMapping(ctx, halclient.ChargerMapping{CPOID: mapping.CPOID, CMSChargerID: mapping.CMSChargerID, ChargerOCPPIdentity: mapping.ChargerOCPPIdentity, ExpectedSerial: mapping.ExpectedSerial, Enabled: mapping.Enabled, Connectors: connectors}, correlationID)
	service.recordMappingOutcome(ctx, mapping.CMSChargerID, correlationID, operation, err)
	return err
}

func (service *Service) RequestStart(ctx context.Context, request StartRequest, correlationID string) (Command, error) {
	if !service.Available() {
		return Command{}, halclient.ErrUnavailable
	}
	command, err := service.client.Start(ctx, halclient.StartCommand{TraceID: request.TraceID, CMSCommandID: request.CMSCommandID, CMSStartIntentID: request.CMSStartIntentID, CPOID: request.CPOID, CustomerID: request.CustomerID, CMSChargerID: request.CMSChargerID, CMSConnectorID: request.CMSConnectorID, ChargerOCPPIdentity: request.ChargerOCPPIdentity, OCPPConnectorNumber: request.OCPPConnectorNumber, IDTag: request.Credential, CredentialExpiresAt: request.CredentialExpiresAt, CommandExpiresAt: request.CommandExpiresAt, LimitType: request.LimitType, EnergyLimitWh: request.EnergyLimitWh, EnergyLimitSource: request.EnergyLimitSource, MaxDurationSeconds: request.MaxDurationSeconds, DurationLimitSource: request.DurationLimitSource}, correlationID)
	return fromWireCommand(command), err
}

func (service *Service) RequestStop(ctx context.Context, request StopRequest, correlationID string) (Command, error) {
	if !service.Available() {
		return Command{}, halclient.ErrUnavailable
	}
	command, err := service.client.Stop(ctx, halclient.StopCommand{TraceID: request.TraceID, CMSCommandID: request.CMSCommandID, CMSChargingSessionID: request.CMSChargingSessionID, CPOID: request.CPOID, CustomerID: request.CustomerID, CMSChargerID: request.CMSChargerID, CMSConnectorID: request.CMSConnectorID, ChargerOCPPIdentity: request.ChargerOCPPIdentity, OCPPConnectorNumber: request.OCPPConnectorNumber, HALTransactionID: request.HALTransactionID, OCPPTransactionID: request.OCPPTransactionID, RequestedStopInitiator: request.RequestedStopInitiator, RequestedStopReason: request.RequestedStopReason, CommandExpiresAt: request.CommandExpiresAt}, correlationID)
	return fromWireCommand(command), err
}

// ReconcileCommand queries only the durable CMS command identity. It never
// guesses a transaction from a charger or creates a replacement command.
func (service *Service) ReconcileCommand(ctx context.Context, commandID uuid.UUID) (Command, error) {
	if !service.Available() {
		return Command{}, halclient.ErrUnavailable
	}
	command, err := service.client.GetCommand(ctx, commandID)
	if err != nil {
		if isHALHTTPStatus(err, 404) {
			return Command{}, fmt.Errorf("%w: %s", ErrCommandNotFound, commandID)
		}
		return Command{}, err
	}
	result := fromWireCommand(command)
	if result.CMSCommandID != commandID {
		return Command{}, errors.New("HAL exact command lookup returned a different CMS command identity")
	}
	if result.HALCommandID == uuid.Nil {
		return Command{}, halclient.ErrInvalidCommandResponse
	}
	if err := service.database.WithContext(ctx).Model(&models.HALCommandRecord{}).Where("cms_command_id = ?", commandID).Updates(map[string]any{"hal_command_id": result.HALCommandID, "state": result.State, "last_error_category": "", "last_error_detail": "", "updated_at": service.now()}).Error; err != nil {
		return Command{}, fmt.Errorf("store reconciled HAL command: %w", err)
	}
	return result, nil
}

func (service *Service) recordMappingOutcome(ctx context.Context, chargerID uuid.UUID, correlationID, operation string, outcome error) {
	now := service.now()
	updates := map[string]any{"updated_at": now}
	if outcome == nil {
		updates["sync_state"] = "SYNCHRONIZED"
		updates["last_sync_error"] = ""
		updates["last_sync_error_category"] = ""
		updates["last_sync_http_status"] = nil
		updates["last_sync_provider_code"] = ""
		updates["last_sync_correlation_id"] = nil
		updates["last_sync_operation"] = ""
		updates["last_synchronized_at"] = now
	} else {
		updates["sync_state"] = "RECONCILIATION_REQUIRED"
		category, status, code, detail := mappingFailureDiagnostic(outcome)
		updates["last_sync_error"] = detail
		updates["last_sync_error_category"] = category
		updates["last_sync_http_status"] = status
		updates["last_sync_provider_code"] = code
		updates["last_sync_operation"] = operation
		if parsed, err := uuid.Parse(correlationID); err == nil && parsed != uuid.Nil && parsed.String() == correlationID {
			updates["last_sync_correlation_id"] = parsed
		} else {
			updates["last_sync_correlation_id"] = nil
		}
	}
	_ = service.database.WithContext(ctx).Model(&models.HALChargerMapping{}).Where("cms_charger_id = ?", chargerID).Updates(updates).Error
}

// mappingFailureDiagnostic deliberately contains only bounded, transport-safe
// evidence. It never retains provider bodies, credentials, or request payloads.
func mappingFailureDiagnostic(cause error) (category string, status any, providerCode, detail string) {
	if errors.Is(cause, halclient.ErrUnavailable) {
		return "hal_unavailable", nil, "", "HAL mapping synchronization is unavailable; reconciliation will retry"
	}
	if errors.Is(cause, halclient.ErrMissingCorrelationID) {
		return "invalid_correlation", nil, "", "HAL mapping synchronization was not attempted because its correlation ID was invalid"
	}
	var httpError *halclient.HTTPError
	if errors.As(cause, &httpError) {
		code := safeProviderCode(httpError.Code)
		return "provider_http", httpError.Status, code, fmt.Sprintf("HAL mapping synchronization returned HTTP %d; reconciliation will retry", httpError.Status)
	}
	var networkError net.Error
	if errors.As(cause, &networkError) && networkError.Timeout() {
		return "timeout", nil, "", "HAL mapping synchronization timed out; reconciliation will retry"
	}
	return "transport", nil, "", "HAL mapping synchronization transport outcome is unknown; reconciliation will retry"
}

func safeProviderCode(code string) string {
	code = strings.TrimSpace(code)
	if len(code) > 128 {
		return ""
	}
	for _, runeValue := range code {
		if !(runeValue >= 'a' && runeValue <= 'z' || runeValue >= 'A' && runeValue <= 'Z' || runeValue >= '0' && runeValue <= '9' || runeValue == '_' || runeValue == '-') {
			return ""
		}
	}
	return code
}

func isHALHTTPStatus(cause error, status int) bool {
	var httpError *halclient.HTTPError
	return errors.As(cause, &httpError) && httpError.Status == status
}

func commandErrorCategory(cause error) string {
	if errors.Is(cause, halclient.ErrUnavailable) {
		return "hal_unavailable"
	}
	var httpError *halclient.HTTPError
	if errors.As(cause, &httpError) {
		return "provider_http"
	}
	return "transport"
}

func commandLookupFailureDetail(cause error) string {
	var httpError *halclient.HTTPError
	if errors.As(cause, &httpError) {
		return fmt.Sprintf("HAL exact command lookup returned HTTP %d; reconciliation will retry", httpError.Status)
	}
	if errors.Is(cause, halclient.ErrUnavailable) {
		return "HAL exact command lookup is unavailable; reconciliation will retry"
	}
	return "HAL exact command lookup transport outcome is unknown; reconciliation will retry"
}

func (service *Service) recordCommandLookupFailure(ctx context.Context, commandID uuid.UUID, cause error) {
	_ = service.database.WithContext(ctx).Model(&models.HALCommandRecord{}).Where("cms_command_id = ?", commandID).Updates(map[string]any{
		"state":               "RECONCILIATION_REQUIRED",
		"last_error_category": commandErrorCategory(cause),
		"last_error_detail":   commandLookupFailureDetail(cause),
		"updated_at":          service.now(),
	}).Error
}

func (service *Service) recordStopCommandAbsent(ctx context.Context, commandID uuid.UUID) {
	_ = service.database.WithContext(ctx).Model(&models.HALCommandRecord{}).Where("cms_command_id = ? AND kind = ?", commandID, "STOP").Updates(map[string]any{
		"state":               "RECONCILIATION_REQUIRED",
		"last_error_category": "confirmed_absent",
		"last_error_detail":   "HAL exact stop-command lookup found no durable command; stop reconciliation remains pending",
		"updated_at":          service.now(),
	}).Error
}

// ReconcilePending performs one bounded recovery pass. Missing provider state
// remains observable; it is never converted into a fabricated session result.
func (service *Service) ReconcilePending(ctx context.Context, limit int) error {
	if limit < 1 {
		limit = 50
	}
	var mappings []models.HALChargerMapping
	if err := service.database.WithContext(ctx).Where("sync_state IN ?", []string{"PENDING", "RECONCILIATION_REQUIRED"}).Order("updated_at ASC").Limit(limit).Find(&mappings).Error; err != nil {
		return fmt.Errorf("list pending HAL mappings: %w", err)
	}
	for _, mapping := range mappings {
		// Each recovery attempt is its own mutation and therefore needs a fresh
		// canonical correlation ID; the operation label belongs in diagnostics.
		_ = service.ensureChargerMappingForOperation(ctx, mapping.CMSChargerID, uuid.NewString(), "hal-mapping-reconciliation")
	}
	var commands []models.HALCommandRecord
	if err := service.database.WithContext(ctx).Where("state = ?", "RECONCILIATION_REQUIRED").Order("updated_at ASC").Limit(limit).Find(&commands).Error; err != nil {
		return fmt.Errorf("list pending HAL commands: %w", err)
	}
	// Errors are collected: one broken row must not stop the rows and the
	// steps after it on every pass.
	var failures []error
	for _, command := range commands {
		if ctx.Err() != nil {
			return errors.Join(append(failures, ctx.Err())...)
		}
		result, err := service.ReconcileCommand(ctx, command.CMSCommandID)
		if err == nil {
			if command.Kind == "STOP" && service.stopCommandReconciler != nil {
				if err := service.stopCommandReconciler(ctx, command.CMSCommandID, result); err != nil {
					failures = append(failures, workerobs.Item(fmt.Errorf("reconcile stop command %s: %w", command.CMSCommandID, err)))
				}
			}
			continue
		}
		if errors.Is(err, ErrCommandNotFound) {
			if command.Kind == "STOP" {
				if service.stopCommandAbsentHandler == nil {
					service.recordStopCommandAbsent(ctx, command.CMSCommandID)
					continue
				}
				if err := service.stopCommandAbsentHandler(ctx, command.CMSCommandID); err != nil {
					failures = append(failures, workerobs.Item(fmt.Errorf("reconcile confirmed-absent stop command %s: %w", command.CMSCommandID, err)))
				}
				continue
			}
			if service.startCommandAbsentHandler == nil {
				service.recordCommandLookupFailure(ctx, command.CMSCommandID, errors.New("start command absence handler is unavailable"))
				continue
			}
			if err := service.startCommandAbsentHandler(ctx, command.CMSCommandID); err != nil {
				failures = append(failures, workerobs.Item(fmt.Errorf("terminalize confirmed-absent start command %s: %w", command.CMSCommandID, err)))
			}
			continue
		}
		service.recordCommandLookupFailure(ctx, command.CMSCommandID, err)
	}
	failures = append(failures, service.reconcileStrandedStarts(ctx, limit), service.reconcileMaterializedSessions(ctx, limit))
	// The stuck-session close runs after HAL was asked about every open
	// session, so a real completion comes before a CMS close. When reading one
	// completion failed above, that session may still be closed here; the late
	// completion then corrects its bill (ADR 0018 rule 22).
	if service.stuckSessionCloser != nil {
		if err := service.stuckSessionCloser(ctx, limit); err != nil {
			failures = append(failures, fmt.Errorf("close stuck charging sessions: %w", err))
		}
	}
	if service.settlementReconciler != nil {
		if err := service.settlementReconciler(ctx, limit); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// reconcileMaterializedSessions reads only known HAL transaction identities.
// A durable circular cursor claims a bounded next batch without using a
// charging-session business timestamp as poll scheduling state.
func (service *Service) reconcileMaterializedSessions(ctx context.Context, limit int) error {
	if service.completionMaterializer == nil || !service.Available() {
		return nil
	}
	if limit < 1 {
		limit = 50
	}
	sessions, err := service.claimMaterializedSessionReconciliationBatch(ctx, limit)
	if err != nil {
		return err
	}
	var failures []error
	for _, session := range sessions {
		if ctx.Err() != nil {
			return errors.Join(append(failures, ctx.Err())...)
		}
		if session.HALTransactionID == nil || *session.HALTransactionID == uuid.Nil {
			continue
		}
		transaction, err := service.client.GetTransactionByHALTransactionID(ctx, *session.HALTransactionID)
		if err != nil {
			classification := classifyCompletionLookupError(err)
			if err := service.observeCompletionReconciliation(ctx, session.ID, classification.category, classification.detail, classification.reconciliationRequired); err != nil {
				failures = append(failures, workerobs.Item(err))
			}
			continue
		}
		evidence, completed, err := completionEvidenceFromTransaction(transaction)
		if err != nil {
			if err := service.observeCompletionReconciliation(ctx, session.ID, "hal_completion_evidence_invalid", "HAL transaction completion evidence is incomplete or inconsistent; CMS completion was not applied", true); err != nil {
				failures = append(failures, workerobs.Item(err))
			}
			continue
		}
		if !completed {
			if err := service.observeCompletionReconciliation(ctx, session.ID, "", "", false); err != nil {
				failures = append(failures, workerobs.Item(err))
			}
			continue
		}
		if err := service.completionMaterializer(ctx, evidence); err != nil {
			var projectionError *FactProjectionError
			if errors.As(err, &projectionError) {
				if err := service.observeCompletionReconciliation(ctx, session.ID, "hal_completion_identity_conflict", "HAL completion evidence conflicts with the established CMS session; CMS completion was not applied", true); err != nil {
					failures = append(failures, workerobs.Item(err))
				}
				continue
			}
			failures = append(failures, workerobs.Item(fmt.Errorf("materialize reconciled HAL completion %s: %w", session.ID, err)))
		}
	}
	return errors.Join(failures...)
}

// closedSessionCompletionPollWindow is how long HAL is still asked for the
// completion of a session CMS closed before its charger confirmed the end.
const closedSessionCompletionPollWindow = 7 * 24 * time.Hour

// claimMaterializedSessionReconciliationBatch advances one durable cursor
// under a row lock, then returns at most limit open sessions after that cursor.
// A second bounded range wraps to the beginning, so a fixed unresolved head
// cannot permanently starve later session IDs. The lock serializes cursor
// movement across workers; business finalization remains separately locked.
func (service *Service) claimMaterializedSessionReconciliationBatch(ctx context.Context, limit int) ([]models.ChargingSession, error) {
	var sessions []models.ChargingSession
	err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := service.now()
		seed := models.ChargingReconciliationCursor{Name: materializedSessionReconciliationCursor, UpdatedAt: now}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&seed).Error; err != nil {
			return fmt.Errorf("seed materialized-session reconciliation cursor: %w", err)
		}
		var cursor models.ChargingReconciliationCursor
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&cursor, "name = ?", materializedSessionReconciliationCursor).Error; err != nil {
			return fmt.Errorf("lock materialized-session reconciliation cursor: %w", err)
		}
		// Open sessions, plus sessions CMS closed in the last 7 days whose
		// charger has not yet reported the end (ADR 0018 rule 22): HAL also
		// pushes that completion, this poll is the safety net.
		closedSince := now.Add(-closedSessionCompletionPollWindow)
		eligible := func(query *gorm.DB) *gorm.DB {
			return query.Where("hal_transaction_id IS NOT NULL AND ((status IN ? AND end_time IS NULL) OR (closed_by IS NOT NULL AND late_status IS NULL AND closed_at >= ?))", []string{"ACTIVE", "STOP_PENDING", "RECONCILIATION_REQUIRED"}, closedSince)
		}
		first := eligible(tx.Session(&gorm.Session{NewDB: true})).Order("id ASC").Limit(limit)
		if cursor.LastSessionID != nil {
			first = first.Where("id > ?", *cursor.LastSessionID)
		}
		if err := first.Find(&sessions).Error; err != nil {
			return fmt.Errorf("list materialized sessions after reconciliation cursor: %w", err)
		}
		if len(sessions) < limit && cursor.LastSessionID != nil {
			var wrapped []models.ChargingSession
			if err := eligible(tx.Session(&gorm.Session{NewDB: true})).Where("id <= ?", *cursor.LastSessionID).Order("id ASC").Limit(limit - len(sessions)).Find(&wrapped).Error; err != nil {
				return fmt.Errorf("wrap materialized-session reconciliation cursor: %w", err)
			}
			sessions = append(sessions, wrapped...)
		}
		if len(sessions) == 0 {
			return nil
		}
		lastID := sessions[len(sessions)-1].ID
		if err := tx.Model(&cursor).Updates(map[string]any{"last_session_id": lastID, "updated_at": now}).Error; err != nil {
			return fmt.Errorf("advance materialized-session reconciliation cursor: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("claim materialized sessions for HAL reconciliation: %w", err)
	}
	return sessions, nil
}

func (service *Service) observeCompletionReconciliation(ctx context.Context, sessionID uuid.UUID, category, detail string, reconciliationRequired bool) error {
	if service.completionObserver == nil {
		return nil
	}
	return service.completionObserver(ctx, sessionID, category, detail, reconciliationRequired)
}

type completionLookupErrorClassification struct {
	category, detail       string
	reconciliationRequired bool
}

func classifyCompletionLookupError(cause error) completionLookupErrorClassification {
	if isHALHTTPStatus(cause, 404) {
		return completionLookupErrorClassification{"hal_transaction_not_found", "HAL exact transaction lookup found no durable transaction; CMS session remains unresolved", false}
	}
	if errors.Is(cause, halclient.ErrInvalidTransactionResponse) {
		return completionLookupErrorClassification{"hal_transaction_response_invalid", "HAL exact transaction response violated the established identity contract; CMS completion was not applied", true}
	}
	if errors.Is(cause, halclient.ErrUnavailable) {
		return completionLookupErrorClassification{"hal_unavailable", "HAL exact transaction lookup is unavailable; CMS session remains unresolved", false}
	}
	var httpError *halclient.HTTPError
	if errors.As(cause, &httpError) {
		return completionLookupErrorClassification{"provider_http", fmt.Sprintf("HAL exact transaction lookup returned HTTP %d; CMS session remains unresolved", httpError.Status), false}
	}
	var networkError net.Error
	if errors.As(cause, &networkError) && networkError.Timeout() {
		return completionLookupErrorClassification{"timeout", "HAL exact transaction lookup timed out; CMS session remains unresolved", false}
	}
	return completionLookupErrorClassification{"transport", "HAL exact transaction lookup transport outcome is unknown; CMS session remains unresolved", false}
}

func completionEvidenceFromTransaction(transaction halclient.Transaction) (CompletionEvidence, bool, error) {
	if transaction.CompletedAt == nil {
		if isHALNonTerminalStopState(transaction.StopState) {
			return CompletionEvidence{}, false, nil
		}
		return CompletionEvidence{}, false, errors.New("HAL transaction stop state is terminal or unknown without completion evidence")
	}
	if transaction.StopState != "COMPLETED" || transaction.MeterStopWh == nil || transaction.CompletedAt.IsZero() || transaction.CompletedAt.Before(transaction.ActualStartedAt) || *transaction.MeterStopWh < transaction.MeterStartWh {
		return CompletionEvidence{}, false, errors.New("HAL transaction lacks valid terminal evidence")
	}
	if transaction.HALTransactionID == uuid.Nil || transaction.CMSStartIntentID == uuid.Nil || transaction.CMSCommandID == uuid.Nil || transaction.CPOID == uuid.Nil || transaction.CMSChargerID == uuid.Nil || transaction.CMSConnectorID == uuid.Nil || transaction.OCPPTransactionID < 1 || transaction.MeterStartWh < 0 || transaction.ActualStartedAt.IsZero() || transaction.OCPPConnectorNumber < 1 || strings.TrimSpace(transaction.ChargerOCPPIdentity) == "" {
		return CompletionEvidence{}, false, errors.New("HAL transaction omits required identity evidence")
	}
	return CompletionEvidence{HALTransactionID: transaction.HALTransactionID, CMSStartIntentID: transaction.CMSStartIntentID, CMSCommandID: transaction.CMSCommandID, CPOID: transaction.CPOID, CMSChargerID: transaction.CMSChargerID, CMSConnectorID: transaction.CMSConnectorID, ChargerOCPPIdentity: transaction.ChargerOCPPIdentity, OCPPConnectorNumber: transaction.OCPPConnectorNumber, OCPPTransactionID: transaction.OCPPTransactionID, ActualStartedAt: transaction.ActualStartedAt, MeterStartWh: transaction.MeterStartWh, ActualCompletedAt: *transaction.CompletedAt, MeterStopWh: *transaction.MeterStopWh, RequestedStopInitiator: strings.TrimSpace(transaction.RequestedStopInitiator), RequestedStopReason: strings.TrimSpace(transaction.RequestedStopReason), OCPPStopReason: strings.TrimSpace(transaction.OCPPStopReason)}, true, nil
}

// HAL currently persists these states before a transaction's durable terminal
// completion. Any other state without completed_at is contradictory or unknown
// provider evidence, not an ordinary active transaction.
func isHALNonTerminalStopState(stopState string) bool {
	switch stopState {
	case "NONE", "PERSISTED", "PENDING_DELIVERY", "DELIVERY_ATTEMPTED", "OCPP_ACCEPTED", "OCPP_REJECTED", "AMBIGUOUS", "RECONCILIATION_REQUIRED":
		return true
	default:
		return false
	}
}

// nextMaterializedSessionReconciliationIDs mirrors the cursor's bounded
// database ordering for deterministic tests and future non-database callers:
// IDs after the cursor are selected first, then the sequence wraps once.
func nextMaterializedSessionReconciliationIDs(eligible []uuid.UUID, last *uuid.UUID, limit int) []uuid.UUID {
	if limit < 1 || len(eligible) == 0 {
		return nil
	}
	ordered := append([]uuid.UUID(nil), eligible...)
	slices.SortFunc(ordered, func(left, right uuid.UUID) int { return bytes.Compare(left[:], right[:]) })
	batch := make([]uuid.UUID, 0, min(limit, len(ordered)))
	appendRange := func(wrap bool) {
		for _, id := range ordered {
			if len(batch) == limit {
				return
			}
			if last == nil || (wrap && bytes.Compare(id[:], last[:]) <= 0) || (!wrap && bytes.Compare(id[:], last[:]) > 0) {
				batch = append(batch, id)
			}
		}
	}
	if last == nil {
		appendRange(false)
		return batch
	}
	appendRange(false)
	if len(batch) < limit {
		appendRange(true)
	}
	return batch
}

// reconcileStrandedStarts closes the gap in which HAL accepted/delivered a
// start and later materialized charger truth, but the immutable fact never
// became a CMS projection. It queries only the exact CMS start-intent ID; a
// 404 is absence of HAL transaction truth, never permission to fabricate one.
// Once the start window is over, that same 404 also proves no charge can begin
// any more, so the start is closed instead of being asked about forever. A
// start that never left CMS (the process stopped before the HAL call) is
// picked up the same way. A start that fails goes to the back of the line and
// the others still get their turn.
func (service *Service) reconcileStrandedStarts(ctx context.Context, limit int) error {
	if service.startMaterializer == nil || !service.Available() {
		return nil
	}
	after := service.startReconcileAfter
	if after <= 0 {
		after = 2 * time.Minute
	}
	var intents []models.ChargingStartIntent
	if err := service.database.WithContext(ctx).
		Where("materialized_session_id IS NULL AND updated_at <= ? AND (status IN ? OR (status = ? AND command_expires_at <= ?))",
			service.now().Add(-after), []string{"ACCEPTED_FOR_DELIVERY", "PROTOCOL_ACKNOWLEDGED", "RECONCILIATION_REQUIRED"}, "REQUESTED", service.now().Add(-startCloseMargin)).
		Order("updated_at ASC").Limit(limit).Find(&intents).Error; err != nil {
		return fmt.Errorf("list stranded HAL start intents: %w", err)
	}
	var failures error
	for _, intent := range intents {
		// Decided before HAL is asked: only an answer given after the window
		// proves that no charge can begin any more.
		windowOver := !service.now().Before(intent.CommandExpiresAt.Add(startCloseMargin))
		transaction, err := service.client.GetTransactionByStartIntent(ctx, intent.ID)
		if err == nil {
			command, commandErr := service.ReconcileCommand(ctx, transaction.CMSCommandID)
			if commandErr != nil {
				service.markStartReconciliation(ctx, intent.ID, commandLookupFailureDetail(commandErr))
				continue
			}
			evidence, conversionErr := startEvidenceFromTransaction(transaction, command.HALCommandID)
			if conversionErr != nil {
				service.markStartReconciliation(ctx, intent.ID, "HAL transaction lookup returned invalid authoritative start evidence")
				continue
			}
			if evidence.CMSStartIntentID != intent.ID {
				service.markStartReconciliation(ctx, intent.ID, "HAL transaction lookup returned a different start intent")
				continue
			}
			if err := service.startMaterializer(ctx, evidence); err != nil {
				failures = errors.Join(failures, workerobs.Item(fmt.Errorf("materialize reconciled HAL start %s: %w", intent.ID, err)))
				service.markStartReconciliation(ctx, intent.ID, "The HAL transaction of this start could not be saved")
			}
			continue
		}
		if isHALHTTPStatus(err, 404) {
			// Reconcile exact command state before making the unresolved outcome
			// customer-visible. A command response may still become late evidence.
			if err := service.reconcileStartCommandAfterMissingTransaction(ctx, intent.ID, windowOver); err != nil {
				failures = errors.Join(failures, workerobs.Item(err))
				service.markStartReconciliation(ctx, intent.ID, "The start could not be closed without a charge")
			}
			continue
		}
		service.markStartReconciliation(ctx, intent.ID, commandLookupFailureDetail(err))
	}
	return failures
}

func startEvidenceFromTransaction(transaction halclient.Transaction, halCommandID uuid.UUID) (StartEvidence, error) {
	if transaction.HALTransactionID == uuid.Nil || transaction.CMSStartIntentID == uuid.Nil || transaction.CMSCommandID == uuid.Nil || transaction.CPOID == uuid.Nil || transaction.CMSChargerID == uuid.Nil || transaction.CMSConnectorID == uuid.Nil || transaction.OCPPTransactionID < 1 || transaction.MeterStartWh < 0 || transaction.ActualStartedAt.IsZero() || transaction.OCPPConnectorNumber < 1 || transaction.ChargerOCPPIdentity == "" {
		return StartEvidence{}, errors.New("HAL transaction lookup omitted required start evidence")
	}
	if halCommandID == uuid.Nil {
		return StartEvidence{}, errors.New("HAL command lookup omitted HAL command identity")
	}
	return StartEvidence{HALTransactionID: transaction.HALTransactionID, HALCommandID: halCommandID, CMSCommandID: transaction.CMSCommandID, CMSStartIntentID: transaction.CMSStartIntentID, CPOID: transaction.CPOID, CMSChargerID: transaction.CMSChargerID, CMSConnectorID: transaction.CMSConnectorID, ChargerOCPPIdentity: transaction.ChargerOCPPIdentity, OCPPConnectorNumber: transaction.OCPPConnectorNumber, OCPPTransactionID: transaction.OCPPTransactionID, MeterStartWh: transaction.MeterStartWh, ActualStartedAt: transaction.ActualStartedAt}, nil
}

func (service *Service) reconcileStartCommandAfterMissingTransaction(ctx context.Context, intentID uuid.UUID, windowOver bool) error {
	var command models.HALCommandRecord
	if err := service.database.WithContext(ctx).First(&command, "start_intent_id = ? AND kind = ?", intentID, "START").Error; err != nil {
		service.markStartReconciliation(ctx, intentID, "CMS start command could not be loaded for exact HAL reconciliation")
		return nil
	}
	result, err := service.ReconcileCommand(ctx, command.CMSCommandID)
	if err != nil && !errors.Is(err, ErrCommandNotFound) {
		service.markStartReconciliation(ctx, intentID, commandLookupFailureDetail(err))
		return nil
	}
	// MATERIALIZED means HAL recorded a charge between the two lookups; the
	// next pass finds it.
	if windowOver && service.unstartedStartCloser != nil && result.State != "MATERIALIZED" {
		if err := service.unstartedStartCloser(ctx, command.CMSCommandID, result.State); err != nil {
			return fmt.Errorf("close start %s without a charge: %w", intentID, err)
		}
		return nil
	}
	service.markStartReconciliation(ctx, intentID, "HAL has no materialized transaction for the start intent; exact command reconciliation remains required")
	return nil
}

func (service *Service) markStartReconciliation(ctx context.Context, intentID uuid.UUID, detail string) {
	now := service.now()
	_ = service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.HALCommandRecord{}).Where("start_intent_id = ? AND kind = ? AND state <> ?", intentID, "START", "MATERIALIZED").Updates(map[string]any{"state": "RECONCILIATION_REQUIRED", "last_error_category": "start_projection_reconciliation", "last_error_detail": detail, "updated_at": now}).Error; err != nil {
			return err
		}
		return tx.Model(&models.ChargingStartIntent{}).Where("id = ? AND status IN ? AND materialized_session_id IS NULL", intentID, []string{"ACCEPTED_FOR_DELIVERY", "PROTOCOL_ACKNOWLEDGED", "RECONCILIATION_REQUIRED"}).Updates(map[string]any{"status": "RECONCILIATION_REQUIRED", "updated_at": now}).Error
	})
}

func (service *Service) RunReconciler(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		service.recordWorkerHeartbeat(ctx)
		if err := service.ReconcilePending(ctx, 50); ctx.Err() == nil {
			if err != nil {
				log.Printf("HAL reconciliation pass failed: %v", err)
			}
			fault, items := workerobs.Split(err)
			service.recordFailingItems(ctx, items)
			if fault != nil {
				service.markWorkerUnhealthy(ctx)
			} else {
				service.recordWorkerCompletion(ctx)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (service *Service) recordWorkerHeartbeat(ctx context.Context) {
	if service.observer == nil {
		return
	}
	if err := service.observer.Heartbeat(ctx, service.workerName, service.workerInstanceKey); err != nil && ctx.Err() == nil {
		log.Printf("record HAL reconciler heartbeat: %v", err)
	}
}

func (service *Service) recordWorkerCompletion(ctx context.Context) {
	if service.observer == nil {
		return
	}
	if err := service.observer.JobCompleted(ctx, service.workerName, service.workerInstanceKey); err != nil && ctx.Err() == nil {
		log.Printf("record HAL reconciler completion: %v", err)
	}
}

func (service *Service) recordFailingItems(ctx context.Context, items int) {
	if service.observer == nil {
		return
	}
	if err := service.observer.ItemsFailing(ctx, service.workerName, service.workerInstanceKey, items); err != nil && ctx.Err() == nil {
		log.Printf("record HAL reconciler failing items: %v", err)
	}
}

func (service *Service) markWorkerUnhealthy(ctx context.Context) {
	if service.observer == nil {
		return
	}
	if err := service.observer.MarkUnhealthy(ctx, service.workerName, service.workerInstanceKey); err != nil && ctx.Err() == nil {
		log.Printf("mark HAL reconciler unhealthy: %v", err)
	}
}
