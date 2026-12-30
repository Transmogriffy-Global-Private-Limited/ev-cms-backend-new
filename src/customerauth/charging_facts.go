package customerauth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/commercial"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/halops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/workerobs"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// HALFactEnvelope remains a source-compatible alias while ingress ownership
// lives in halops.
type HALFactEnvelope = halops.FactEnvelope

func canonicalFactDigest(envelope HALFactEnvelope) (string, error) {
	return halops.CanonicalFactDigest(envelope)
}

// ApplyHALFactProjection is the business projection socket consumed by the
// shared HAL fact ingestor. It retains customer/wallet settlement ownership
// while ingress, integrity, receipt and idempotency are integration concerns.
func (service *Service) ApplyHALFactProjection(tx *gorm.DB, envelope halops.FactEnvelope, payload models.JSONB) error {
	var err error
	emit := true
	switch envelope.FactType {
	case "charger.connection.updated":
		err = service.applyConnectionFact(tx, payload)
	case "connector.status.updated":
		err = service.applyConnectorFact(tx, payload)
	case "command.updated":
		err = service.applyCommandFact(tx, payload)
	case "transaction.started":
		emit, err = service.applyStartedFact(tx, payload)
	case "transaction.meter":
		err = service.applyMeterFact(tx, payload)
	case "transaction.soc":
		err = service.applySoCFact(tx, payload)
	case "transaction.completed":
		err = service.applyCompletedFact(tx, payload)
	default:
		return halops.NewFactProjectionError(400, "unsupported_hal_fact", "The HAL fact type is unsupported.", nil)
	}
	if err != nil || !emit || service.operationalEvents == nil {
		return err
	}
	return service.emitOperationalFact(tx, envelope.FactType, payload)
}

func (service *Service) emitOperationalFact(tx *gorm.DB, factType string, payload models.JSONB) error {
	cpoID, hasCPO := factID(payload, "cpo_id")
	input := operationalrealtime.Input{Data: models.JSONB{}}
	switch factType {
	case "command.updated":
		commandID, ok := factID(payload, "cms_command_id")
		if !ok {
			return nil
		}
		var command models.HALCommandRecord
		if err := tx.Select("cpo_id", "start_intent_id", "charging_session_id").First(&command, "cms_command_id = ?", commandID).Error; err != nil {
			return err
		}
		input.CPOID = command.CPOID
		// A command event reaches only the customer who owns the command.
		// Without an owner it stays staff-only (customer feeds are an
		// allow-list), never tenant-wide.
		owner, err := commandOwningCustomer(tx, command)
		if err != nil {
			return err
		}
		input.CustomerID = owner
		input.Type, input.ResourceType, input.ResourceID = "charging.command_changed", "HAL_COMMAND", commandID.String()
	case "charger.connection.updated":
		if !hasCPO {
			return nil
		}
		sequence, ok := factInt(payload, "connection_sequence")
		if !ok {
			return nil
		}
		input.CPOID = cpoID
		chargerID, ok := factID(payload, "cms_charger_id")
		if !ok {
			return nil
		}
		var runtime models.HALChargerRuntime
		if err := tx.First(&runtime, "cms_charger_id = ?", chargerID).Error; err != nil || runtime.ConnectionSequence != sequence {
			return err
		}
		input.Type, input.ResourceType, input.ResourceID = "charger.live_state_changed", "CHARGER", chargerID.String()
	case "connector.status.updated":
		if !hasCPO {
			return nil
		}
		sequence, ok := factInt(payload, "connector_status_sequence")
		if !ok {
			return nil
		}
		input.CPOID = cpoID
		connectorID, ok := factID(payload, "cms_connector_id")
		if !ok {
			return nil
		}
		var runtime models.HALConnectorRuntime
		if err := tx.First(&runtime, "cms_connector_id = ?", connectorID).Error; err != nil || runtime.ConnectorStatusSequence != sequence {
			return err
		}
		input.Type, input.ResourceType, input.ResourceID = "connector.live_state_changed", "CONNECTOR", connectorID.String()
	case "transaction.started", "transaction.meter", "transaction.soc", "transaction.completed":
		intentID, ok := factID(payload, "cms_start_intent_id")
		if !ok {
			return nil
		}
		var session models.ChargingSession
		if err := tx.Select("id", "cpo_id", "customer_id", "meter_sequence", "soc_sequence").First(&session, "start_intent_id = ?", intentID).Error; err != nil {
			return err
		}
		var emit bool
		input, emit = chargingSessionOperationalEvent(factType, session, payload)
		if !emit {
			return nil
		}
	default:
		return nil
	}
	_, err := service.operationalEvents.Emit(tx, input)
	return err
}

// commandOwningCustomer names the customer whose start intent (START) or
// charging session (STOP) the command belongs to, in the command's CPO.
func commandOwningCustomer(tx *gorm.DB, command models.HALCommandRecord) (*uuid.UUID, error) {
	var owners []uuid.UUID
	switch {
	case command.StartIntentID != nil:
		if err := tx.Model(&models.ChargingStartIntent{}).Where("id = ? AND cpo_id = ?", *command.StartIntentID, command.CPOID).Limit(1).Pluck("customer_id", &owners).Error; err != nil {
			return nil, err
		}
	case command.ChargingSessionID != nil:
		if err := tx.Model(&models.ChargingSession{}).Where("id = ? AND cpo_id = ?", *command.ChargingSessionID, command.CPOID).Limit(1).Pluck("customer_id", &owners).Error; err != nil {
			return nil, err
		}
	}
	if len(owners) == 0 || owners[0] == uuid.Nil {
		return nil, nil
	}
	return &owners[0], nil
}

// chargingSessionOperationalEvent keeps transaction invalidation correlation
// testable: CHARGING_SESSION always names the materialized CMS session, never
// the start intent that caused it to exist.
func chargingSessionOperationalEvent(factType string, session models.ChargingSession, payload models.JSONB) (operationalrealtime.Input, bool) {
	input := operationalrealtime.Input{
		CPOID:        session.CPOID,
		CustomerID:   &session.CustomerID,
		ResourceType: "CHARGING_SESSION",
		ResourceID:   session.ID.String(),
		Data:         models.JSONB{},
	}
	switch factType {
	case "transaction.started", "transaction.completed":
		input.Type = "charging.session_changed"
	case "transaction.meter":
		sequence, ok := factInt(payload, "meter_sequence")
		if !ok || session.MeterSequence != sequence {
			return operationalrealtime.Input{}, false
		}
		input.Type = "charging.meter_changed"
	case "transaction.soc":
		sequence, ok := factInt(payload, "soc_sequence")
		if !ok || session.SoCSequence != sequence {
			return operationalrealtime.Input{}, false
		}
		input.Type = "charging.telemetry_changed"
	default:
		return operationalrealtime.Input{}, false
	}
	return input, true
}

func (service *Service) applyConnectionFact(tx *gorm.DB, p models.JSONB) error {
	cpo, charger, err := factIDs(p, "cpo_id", "cms_charger_id")
	if err != nil {
		return err
	}
	state, ok := p["connection_state"].(string)
	if !ok || (state != "ONLINE" && state != "OFFLINE" && state != "UNKNOWN") {
		return invalidFact()
	}
	generation, ok := factInt(p, "connection_generation")
	if !ok {
		return invalidFact()
	}
	sequence, ok := factInt(p, "connection_sequence")
	if !ok {
		return invalidFact()
	}
	observed, ok := factTime(p, "observed_at")
	if !ok {
		return invalidFact()
	}
	identity, ok := p["charger_ocpp_identity"].(string)
	if !ok || identity == "" {
		return invalidFact()
	}
	// Sent only by a HAL that lets the newest connection win.
	replaced := false
	if value, sent := p["replaced_open_connection"]; sent {
		if replaced, ok = value.(bool); !ok || (replaced && state != "ONLINE") {
			return invalidFact()
		}
	}
	var chargerRecord models.Charger
	if tx.First(&chargerRecord, "id = ? AND cpo_id = ? AND ocpp_identity = ?", charger, cpo, identity).Error != nil {
		return invalidFact()
	}
	history := models.ChargerConnectionHistory{CPOID: cpo, ChargerID: charger, ConnectionState: state, ConnectionGeneration: generation, ConnectionSequence: sequence, ReplacedOpenConnection: replaced, ObservedAt: observed, RecordedAt: service.now()}
	var row models.HALChargerRuntime
	err = tx.First(&row, "cms_charger_id = ?", charger).Error
	if err == gorm.ErrRecordNotFound {
		if err := tx.Create(&models.HALChargerRuntime{CMSChargerID: charger, CPOID: cpo, ConnectionState: state, ConnectionGeneration: generation, ConnectionSequence: sequence, ObservedAt: observed, UpdatedAt: service.now()}).Error; err != nil {
			return err
		}
		return recordStatusHistory(tx, &history)
	}
	if err != nil {
		return err
	}
	if row.CPOID != cpo {
		return invalidFact()
	}
	if sequence <= row.ConnectionSequence {
		return nil
	}
	previous := row.ConnectionState
	if err := tx.Model(&row).Updates(map[string]any{"connection_state": state, "connection_generation": generation, "connection_sequence": sequence, "observed_at": observed, "updated_at": service.now()}).Error; err != nil {
		return err
	}
	// A replacement is kept even when the end of the older connection was not
	// reported in between.
	if previous == state && !replaced {
		return nil
	}
	return recordStatusHistory(tx, &history)
}

// recordStatusHistory saves one real status change for uptime (migration
// 000107) in the caller's transaction. A row for the same sequence already
// saved is left as it is, so a replayed fact can never fail the projection.
func recordStatusHistory(tx *gorm.DB, row any) error {
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(row).Error
}
func (service *Service) applyConnectorFact(tx *gorm.DB, p models.JSONB) error {
	cpo, charger, err := factIDs(p, "cpo_id", "cms_charger_id")
	if err != nil {
		return err
	}
	_, connector, err := factIDs(p, "cpo_id", "cms_connector_id")
	if err != nil {
		return err
	}
	status, ok := p["ocpp_connector_status"].(string)
	if !ok || status == "" {
		return invalidFact()
	}
	sequence, ok := factInt(p, "connector_status_sequence")
	if !ok {
		return invalidFact()
	}
	observed, ok := factTime(p, "observed_at")
	if !ok {
		return invalidFact()
	}
	identity, ok := p["charger_ocpp_identity"].(string)
	connectorNumber, connectorNumberOK := factInt(p, "ocpp_connector_number")
	if !ok || !connectorNumberOK {
		return invalidFact()
	}
	var chargerRecord models.Charger
	var connectorRecord models.Connector
	if tx.First(&chargerRecord, "id = ? AND cpo_id = ? AND ocpp_identity = ?", charger, cpo, identity).Error != nil ||
		tx.First(&connectorRecord, "id = ? AND charger_id = ? AND cpo_id = ? AND connector_number = ?", connector, charger, cpo, connectorNumber).Error != nil {
		return invalidFact()
	}
	history := models.ConnectorStatusHistory{CPOID: cpo, ChargerID: charger, ConnectorID: connector, OCPPConnectorStatus: status, StatusSequence: sequence, ObservedAt: observed, RecordedAt: service.now()}
	var row models.HALConnectorRuntime
	err = tx.First(&row, "cms_connector_id = ?", connector).Error
	if err == gorm.ErrRecordNotFound {
		if err := tx.Create(&models.HALConnectorRuntime{CMSConnectorID: connector, CMSChargerID: charger, CPOID: cpo, OCPPConnectorStatus: status, ConnectorStatusSequence: sequence, ObservedAt: observed, UpdatedAt: service.now()}).Error; err != nil {
			return err
		}
		return recordStatusHistory(tx, &history)
	}
	if err != nil {
		return err
	}
	if row.CPOID != cpo || row.CMSChargerID != charger {
		return invalidFact()
	}
	if sequence <= row.ConnectorStatusSequence {
		return nil
	}
	previous := row.OCPPConnectorStatus
	if err := tx.Model(&row).Updates(map[string]any{"ocpp_connector_status": status, "connector_status_sequence": sequence, "observed_at": observed, "updated_at": service.now()}).Error; err != nil {
		return err
	}
	if previous == status {
		return nil
	}
	return recordStatusHistory(tx, &history)
}
func (service *Service) applyCommandFact(tx *gorm.DB, p models.JSONB) error {
	commandID, ok := factID(p, "cms_command_id")
	if !ok {
		return invalidFact()
	}
	state, ok := p["state"].(string)
	if !ok {
		return invalidFact()
	}
	var command models.HALCommandRecord
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&command, "cms_command_id = ?", commandID).Error; err != nil {
		return invalidFact()
	}
	// A later command fact may be delivered after the authoritative start fact.
	// MATERIALIZED is terminal command evidence for this purpose and must never
	// regress to an earlier delivery acknowledgement.
	if command.State == "MATERIALIZED" && state != "MATERIALIZED" {
		return nil
	}
	// A start closed without a charge keeps its reason: an old delivery
	// answer that arrives late changes nothing. Only a real start reopens it.
	if command.State == startClosedNoChargeState {
		return nil
	}
	if err := tx.Model(&command).Updates(map[string]any{"state": state, "updated_at": service.now()}).Error; err != nil {
		return err
	}
	if command.Kind != "STOP" || command.ChargingSessionID == nil {
		return nil
	}
	accepted, err := service.applyStopAcceptanceFact(tx, command, state, p)
	if err != nil {
		return err
	}
	// A rejection after the charger had accepted the stop means it no longer
	// knows the transaction: the session stays STOP_PENDING (flagged above)
	// instead of reopening, since another stop cannot help.
	if state == "OCPP_REJECTED" && !accepted {
		return service.reopenSessionAfterRejectedStop(tx, command)
	}
	return nil
}

// reopenSessionAfterRejectedStop returns a STOP_PENDING session to ACTIVE when
// the charger rejected its latest stop, so the customer sees it still
// charging and the next stop tap sends a new stop (follow-up 1.3b). A fact
// for an older stop command, or for an ended session, changes nothing.
func (service *Service) reopenSessionAfterRejectedStop(tx *gorm.DB, command models.HALCommandRecord) error {
	var latest models.HALCommandRecord
	if err := tx.Select("cms_command_id").Where("charging_session_id = ? AND kind = ?", *command.ChargingSessionID, "STOP").Order("created_at DESC").First(&latest).Error; err != nil {
		return err
	}
	if latest.CMSCommandID != command.CMSCommandID {
		return nil
	}
	var session models.ChargingSession
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&session, "id = ?", *command.ChargingSessionID).Error; err != nil {
		return err
	}
	if session.EndTime != nil || session.Status != constants.SessionStatusStopPending {
		return nil
	}
	if err := tx.Model(&session).Updates(map[string]any{"status": constants.SessionStatusActive, "updated_at": service.now()}).Error; err != nil {
		return err
	}
	session.Status = constants.SessionStatusActive
	return service.emitChargingSessionChanged(tx, session)
}
func (service *Service) applyStartedFact(tx *gorm.DB, p models.JSONB) (bool, error) {
	evidence, err := startEvidenceFromFact(p)
	if err != nil {
		return false, err
	}
	_, materialized, err := service.materializeAuthoritativeStart(tx, evidence)
	return materialized, err
}

// MaterializeAuthoritativeStart is the reconciliation socket used after HAL
// confirms a transaction by the exact CMS start-intent ID. It deliberately
// shares the same transaction-local materializer as immutable fact ingress;
// neither path can invent a session when HAL returns no transaction.
func (service *Service) MaterializeAuthoritativeStart(ctx context.Context, evidence halops.StartEvidence) error {
	return service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		session, materialized, err := service.materializeAuthoritativeStart(tx, evidence)
		if err != nil || !materialized || service.operationalEvents == nil {
			return err
		}
		return service.emitStartedOperationalEvent(tx, *session)
	})
}

func (service *Service) materializeAuthoritativeStart(tx *gorm.DB, evidence halops.StartEvidence) (*models.ChargingSession, bool, error) {
	if evidence.HALTransactionID == uuid.Nil || evidence.HALCommandID == uuid.Nil || evidence.CMSCommandID == uuid.Nil || evidence.CMSStartIntentID == uuid.Nil || evidence.CPOID == uuid.Nil || evidence.CMSChargerID == uuid.Nil || evidence.CMSConnectorID == uuid.Nil || evidence.OCPPTransactionID < 1 || evidence.MeterStartWh < 0 || evidence.ActualStartedAt.IsZero() || strings.TrimSpace(evidence.ChargerOCPPIdentity) == "" || evidence.OCPPConnectorNumber < 1 {
		return nil, false, invalidFact()
	}
	var intent models.ChargingStartIntent
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&intent, "id = ?", evidence.CMSStartIntentID).Error; err != nil {
		return nil, false, invalidFact()
	}
	var command models.HALCommandRecord
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&command, "cms_command_id = ? AND start_intent_id = ?", evidence.CMSCommandID, intent.ID).Error; err != nil {
		return nil, false, invalidFact()
	}
	if establishedHALCommandIdentityConflicts(command.HALCommandID, evidence.HALCommandID) {
		return nil, false, halops.NewFactProjectionError(409, "hal_start_evidence_conflict", "The HAL start evidence conflicts with the recorded command.", nil)
	}
	if establishedHALCommandIdentityConflicts(intent.HALCommandID, evidence.HALCommandID) {
		return nil, false, halops.NewFactProjectionError(409, "hal_start_evidence_conflict", "The HAL start evidence conflicts with the recorded intent.", nil)
	}
	if intent.CPOID != evidence.CPOID || intent.ChargerID != evidence.CMSChargerID || intent.ConnectorID != evidence.CMSConnectorID {
		return nil, false, halops.NewFactProjectionError(409, "hal_start_evidence_conflict", "The HAL start evidence conflicts with the recorded intent.", nil)
	}
	var charger models.Charger
	var connector models.Connector
	if tx.First(&charger, "id = ? AND cpo_id = ? AND ocpp_identity = ?", intent.ChargerID, intent.CPOID, evidence.ChargerOCPPIdentity).Error != nil ||
		tx.First(&connector, "id = ? AND charger_id = ? AND cpo_id = ? AND connector_number = ?", intent.ConnectorID, intent.ChargerID, intent.CPOID, evidence.OCPPConnectorNumber).Error != nil {
		return nil, false, invalidFact()
	}
	if intent.Status == constants.StartIntentStatusExpired || intent.Status == constants.StartIntentStatusRejected {
		now := service.now()
		if err := tx.Model(&command).Updates(map[string]any{"hal_command_id": evidence.HALCommandID, "state": "RECONCILIATION_REQUIRED", "last_error_category": "late_authoritative_start", "last_error_detail": "HAL confirmed a start after CMS terminalized the intent", "updated_at": now}).Error; err != nil {
			return nil, false, err
		}
		if err := tx.Model(&intent).Updates(map[string]any{"status": constants.StartIntentStatusReconciliation, "hal_command_id": evidence.HALCommandID, "updated_at": now}).Error; err != nil {
			return nil, false, err
		}
		return nil, false, nil
	}
	var session models.ChargingSession
	if err := tx.First(&session, "start_intent_id = ?", intent.ID).Error; err == nil {
		if session.CPOID != intent.CPOID || session.CustomerID != intent.CustomerID || session.ChargerID != intent.ChargerID || session.ConnectorID != intent.ConnectorID || session.HALTransactionID == nil || *session.HALTransactionID != evidence.HALTransactionID || session.TransactionID != evidence.OCPPTransactionID || session.MeterStartWh != evidence.MeterStartWh || !samePostgresStartInstant(session.StartTime, evidence.ActualStartedAt) {
			return nil, false, halops.NewFactProjectionError(409, "hal_start_evidence_conflict", "The HAL start evidence conflicts with the materialized session.", nil)
		}
		return &session, false, nil
	} else if err != gorm.ErrRecordNotFound {
		return nil, false, err
	}
	if intent.Status == constants.StartIntentStatusActuallyStarted || intent.MaterializedSessionID != nil {
		return nil, false, halops.NewFactProjectionError(409, "hal_start_evidence_conflict", "The recorded start intent is incomplete or contradictory.", nil)
	}
	session = materializedChargingSession(intent, evidence.OCPPTransactionID, evidence.HALTransactionID, evidence.ActualStartedAt, evidence.MeterStartWh, service.now())
	if err := tx.Create(&session).Error; err != nil {
		return nil, false, err
	}
	if intent.TraceID != nil {
		// A fact must remain authoritative even when its diagnostic projection
		// cannot be appended. The durable session is never derived from trace.
		_ = service.recordChargingTraceWithRoot(tx, *intent.TraceID, intent.CPOID, chargingTraceRoot{StartIntentID: &intent.ID, SessionID: &session.ID, CommandID: &evidence.CMSCommandID, HALTransactionID: &evidence.HALTransactionID, OCPPTransactionID: &evidence.OCPPTransactionID, ChargerOCPPIdentity: evidence.ChargerOCPPIdentity, OCPPConnectorNumber: evidence.OCPPConnectorNumber}, "CMS", "CMS", "LIFECYCLE", "POSTGRES", "CHARGING", "CMS session materialized from HAL start fact", "", models.JSONB{"hal_transaction_id": evidence.HALTransactionID.String(), "ocpp_transaction_id": evidence.OCPPTransactionID, "status": string(constants.SessionStatusActive)})
	}
	now := service.now()
	if err := tx.Model(&command).Updates(map[string]any{"hal_command_id": evidence.HALCommandID, "state": "MATERIALIZED", "last_error_category": "", "last_error_detail": "", "updated_at": now}).Error; err != nil {
		return nil, false, err
	}
	if err := tx.Model(&intent).Updates(map[string]any{"status": constants.StartIntentStatusActuallyStarted, "materialized_session_id": session.ID, "hal_command_id": evidence.HALCommandID, "updated_at": now}).Error; err != nil {
		return nil, false, err
	}
	return &session, true, nil
}

// A nil identifier is unknown and a historical zero UUID is invalid external
// input, not an established HAL identity. Only two different nonzero values
// are a true identity conflict.
// samePostgresStartInstant compares an authoritative instant with its stored
// timestamptz counterpart. PostgreSQL persists at one-microsecond resolution;
// pgx may discard sub-microsecond digits on INSERT. An exact time.Time.Equal
// would reject the same HAL fact when it is replayed after a DB round trip.
// Differences of a full microsecond or more remain identity conflicts.
func samePostgresStartInstant(stored, reported time.Time) bool {
	if stored.IsZero() || reported.IsZero() {
		return false
	}
	delta := stored.Sub(reported)
	return delta > -time.Microsecond && delta < time.Microsecond
}

func establishedHALCommandIdentityConflicts(recorded *uuid.UUID, authoritative uuid.UUID) bool {
	return recorded != nil && *recorded != uuid.Nil && *recorded != authoritative
}

func startEvidenceFromFact(p models.JSONB) (halops.StartEvidence, error) {
	intentID, intentOK := factID(p, "cms_start_intent_id")
	commandID, commandOK := factID(p, "cms_command_id")
	halCommandID, halCommandOK := factID(p, "hal_command_id")
	halTransactionID, halTransactionOK := factID(p, "hal_transaction_id")
	cpoID, cpoOK := factID(p, "cpo_id")
	chargerID, chargerOK := factID(p, "cms_charger_id")
	connectorID, connectorOK := factID(p, "cms_connector_id")
	ocppID, ocppOK := factInt(p, "ocpp_transaction_id")
	meter, meterOK := factInt(p, "meter_start_wh")
	startedAt, startedOK := factTime(p, "started_at")
	identity, identityOK := p["charger_ocpp_identity"].(string)
	connectorNumber, connectorNumberOK := factInt(p, "ocpp_connector_number")
	if !intentOK || !commandOK || !halCommandOK || !halTransactionOK || !cpoOK || !chargerOK || !connectorOK || !ocppOK || !meterOK || !startedOK || !identityOK || !connectorNumberOK {
		return halops.StartEvidence{}, invalidFact()
	}
	return halops.StartEvidence{HALTransactionID: halTransactionID, HALCommandID: halCommandID, CMSCommandID: commandID, CMSStartIntentID: intentID, CPOID: cpoID, CMSChargerID: chargerID, CMSConnectorID: connectorID, ChargerOCPPIdentity: identity, OCPPConnectorNumber: int(connectorNumber), OCPPTransactionID: ocppID, MeterStartWh: meter, ActualStartedAt: startedAt}, nil
}

func (service *Service) emitStartedOperationalEvent(tx *gorm.DB, session models.ChargingSession) error {
	return service.emitChargingSessionChanged(tx, session)
}

// emitChargingSessionChanged is the transactionally coupled wake-up for CMS
// mutations that affect a customer live-session projection without waiting for
// a later HAL fact. The event is never browser state; it only prompts a full
// replacement projection after commit.
func (service *Service) emitChargingSessionChanged(tx *gorm.DB, session models.ChargingSession) error {
	if service.operationalEvents == nil {
		return nil
	}
	_, err := service.operationalEvents.Emit(tx, operationalrealtime.Input{CPOID: session.CPOID, CustomerID: &session.CustomerID, Type: "charging.session_changed", ResourceType: "CHARGING_SESSION", ResourceID: session.ID.String(), Data: models.JSONB{}})
	return err
}

// materializedChargingSession copies the commercial decision already frozen on
// the start intent. It never re-reads the mutable live tariff when HAL later
// reports that physical charging started.
func materializedChargingSession(intent models.ChargingStartIntent, ocppID int64, halTransactionID uuid.UUID, startedAt time.Time, meterStartWh int64, now time.Time) models.ChargingSession {
	return models.ChargingSession{
		ID:               uuid.New(),
		CPOID:            intent.CPOID,
		StartIntentID:    &intent.ID,
		TraceID:          intent.TraceID,
		HALTransactionID: &halTransactionID,
		TransactionID:    ocppID,
		CustomerID:       intent.CustomerID,
		ChargerID:        intent.ChargerID,
		ConnectorID:      intent.ConnectorID,
		TariffID:         intent.TariffID,
		StartTime:        startedAt,
		MeterStartWh:     meterStartWh,
		TotalKWh:         decimal.Zero,
		TotalAmount:      decimal.Zero,
		Currency:         stringValue(intent.TariffSnapshot, "currency", "INR"),
		TariffSnapshot:   intent.TariffSnapshot,
		TaxSnapshot:      intent.TaxSnapshot,
		RoamingBookingID: intent.RoamingBookingID,
		Status:           constants.SessionStatusActive,
		LastHALFactAt:    &now,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
}
func (service *Service) applyMeterFact(tx *gorm.DB, p models.JSONB) error {
	halTx, ok := factID(p, "hal_transaction_id")
	if !ok {
		return invalidFact()
	}
	sequence, ok := factInt(p, "meter_sequence")
	if !ok {
		return invalidFact()
	}
	meter, ok := factInt(p, "meter_value_wh")
	if !ok {
		return invalidFact()
	}
	observed, ok := factTime(p, "meter_observed_at")
	if !ok {
		return invalidFact()
	}
	var session models.ChargingSession
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&session, "hal_transaction_id = ?", halTx).Error; err != nil {
		return invalidFact()
	}
	if session.Status != constants.SessionStatusActive && session.Status != constants.SessionStatusStopPending {
		return nil
	}
	if meter < session.MeterStartWh || sequence <= session.MeterSequence {
		return nil
	}
	now := service.now()
	updates := map[string]any{"latest_meter_wh": meter, "meter_observed_at": observed, "meter_sequence": sequence, "last_hal_fact_at": now, "updated_at": now}
	if session.LatestMeterWh == nil || meter > *session.LatestMeterWh {
		// Only a rising reading moves the clock a flat-meter close reads.
		updates["meter_changed_at"] = now
	}
	believable, err := readingPlausible(tx, session, meter, observed)
	if err != nil {
		return err
	}
	if believable {
		updates["believable_meter_wh"], updates["believable_meter_at"] = meter, observed
	}
	return tx.Model(&session).Updates(updates).Error
}

// applySoCFact deliberately has no energy requirements. The new immutable
// fact represents only a valid charger-observed SoC transition, with its own
// ordering stream, so missing SoC never clears state and a stale SoC cannot
// suppress an independently valid meter update.
func (service *Service) applySoCFact(tx *gorm.DB, p models.JSONB) error {
	halTx, ok := factID(p, "hal_transaction_id")
	if !ok {
		return invalidFact()
	}
	sequence, ok := factInt(p, "soc_sequence")
	if !ok || sequence < 1 {
		return invalidFact()
	}
	soc, ok := factSoC(p, "soc_percent")
	if !ok {
		return invalidFact()
	}
	observed, ok := factTime(p, "soc_observed_at")
	if !ok {
		return invalidFact()
	}
	var session models.ChargingSession
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&session, "hal_transaction_id = ?", halTx).Error; err != nil {
		return invalidFact()
	}
	// A SoC fact accepted by HAL before completion can be delivered after the
	// completion fact. Preserve that real historical observation; HAL refuses
	// fresh SoC after completion, so this does not reopen a transaction.
	if sequence <= session.SoCSequence || (session.SoCObservedAt != nil && !observed.After(*session.SoCObservedAt)) {
		return nil
	}
	now := service.now()
	updates := map[string]any{"latest_soc_percent": soc, "soc_observed_at": observed, "soc_sequence": sequence, "updated_at": now}
	// A SoC delivered after the session ended is history, not word from a
	// live charger, so it never restarts the stuck-session clock.
	if session.EndTime == nil {
		updates["last_hal_fact_at"] = now
	}
	if session.InitialSoCPercent == nil {
		updates["initial_soc_percent"] = soc
	}
	return tx.Model(&session).Updates(updates).Error
}
func (service *Service) applyCompletedFact(tx *gorm.DB, p models.JSONB) error {
	halTx, ok := factID(p, "hal_transaction_id")
	if !ok {
		return invalidFact()
	}
	meterStop, ok := factInt(p, "meter_stop_wh")
	if !ok {
		return invalidFact()
	}
	stopped, ok := factTime(p, "stopped_at")
	if !ok {
		return invalidFact()
	}
	var session models.ChargingSession
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&session, "hal_transaction_id = ?", halTx).Error; err != nil {
		return invalidFact()
	}
	ocppID, ok := factInt(p, "ocpp_transaction_id")
	if !ok {
		return invalidFact()
	}
	stop, err := completionStopMetadataFromFact(p)
	if err != nil {
		return err
	}
	return service.finalizeAuthoritativeCompletion(tx, &session, ocppID, meterStop, stopped, stop)
}

// MaterializeAuthoritativeCompletion is the reconciliation socket for an exact
// HAL transaction read. It validates the complete established identity chain,
// then reuses the same terminal business transition as immutable fact ingress.
func (service *Service) MaterializeAuthoritativeCompletion(ctx context.Context, evidence halops.CompletionEvidence) error {
	return service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var session models.ChargingSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&session, "hal_transaction_id = ?", evidence.HALTransactionID).Error; err != nil {
			return halops.NewFactProjectionError(409, "hal_completion_evidence_conflict", "The HAL completion evidence does not match a materialized CMS session.", err)
		}
		if err := service.validateAuthoritativeCompletion(tx, session, evidence); err != nil {
			return err
		}
		stop, err := completionStopMetadataFromEvidence(evidence)
		if err != nil {
			return err
		}
		if err := service.finalizeAuthoritativeCompletion(tx, &session, evidence.OCPPTransactionID, evidence.MeterStopWh, evidence.ActualCompletedAt, stop); err != nil {
			return err
		}
		return service.emitChargingSessionChanged(tx, session)
	})
}

func (service *Service) validateAuthoritativeCompletion(tx *gorm.DB, session models.ChargingSession, evidence halops.CompletionEvidence) error {
	if session.HALTransactionID == nil || *session.HALTransactionID != evidence.HALTransactionID || session.StartIntentID == nil || *session.StartIntentID != evidence.CMSStartIntentID || session.CPOID != evidence.CPOID || session.ChargerID != evidence.CMSChargerID || session.ConnectorID != evidence.CMSConnectorID || session.TransactionID != evidence.OCPPTransactionID || session.MeterStartWh != evidence.MeterStartWh || !samePostgresStartInstant(session.StartTime, evidence.ActualStartedAt) {
		return halops.NewFactProjectionError(409, "hal_completion_evidence_conflict", "The HAL completion evidence conflicts with the materialized CMS session.", nil)
	}
	var command models.HALCommandRecord
	if err := tx.First(&command, "start_intent_id = ? AND kind = ?", *session.StartIntentID, "START").Error; err != nil || command.CMSCommandID != evidence.CMSCommandID {
		return halops.NewFactProjectionError(409, "hal_completion_evidence_conflict", "The HAL completion evidence conflicts with the recorded start command.", err)
	}
	var charger models.Charger
	var connector models.Connector
	if tx.First(&charger, "id = ? AND cpo_id = ? AND ocpp_identity = ?", session.ChargerID, session.CPOID, evidence.ChargerOCPPIdentity).Error != nil ||
		tx.First(&connector, "id = ? AND charger_id = ? AND cpo_id = ? AND connector_number = ?", session.ConnectorID, session.ChargerID, session.CPOID, evidence.OCPPConnectorNumber).Error != nil {
		return halops.NewFactProjectionError(409, "hal_completion_evidence_conflict", "The HAL completion evidence conflicts with the recorded charger mapping.", nil)
	}
	return nil
}

// ObserveAuthoritativeCompletionReconciliation retains safe lookup evidence on
// the existing start-command record. It never changes financial state; only a
// malformed/conflicting terminal snapshot marks the session reconciliation-required.
func (service *Service) ObserveAuthoritativeCompletionReconciliation(ctx context.Context, sessionID uuid.UUID, category, detail string, reconciliationRequired bool) error {
	return service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var session models.ChargingSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&session, "id = ?", sessionID).Error; err != nil {
			return err
		}
		if session.Status == constants.SessionStatusCompleted || session.EndTime != nil {
			return nil
		}
		if session.StartIntentID != nil {
			if err := tx.Model(&models.HALCommandRecord{}).Where("start_intent_id = ? AND kind = ?", *session.StartIntentID, "START").Updates(map[string]any{"last_error_category": category, "last_error_detail": detail, "updated_at": service.now()}).Error; err != nil {
				return err
			}
		}
		if !reconciliationRequired || session.Status == constants.SessionStatusReconciliationRequired {
			return nil
		}
		if err := tx.Model(&session).Updates(map[string]any{"status": constants.SessionStatusReconciliationRequired, "updated_at": service.now()}).Error; err != nil {
			return err
		}
		session.Status = constants.SessionStatusReconciliationRequired
		return service.emitChargingSessionChanged(tx, session)
	})
}

// completionStopMetadata keeps HAL's requested-stop provenance distinct from
// the charger-reported OCPP StopTransaction reason.
type completionStopMetadata struct {
	RequestedStopInitiator *string
	RequestedStopReason    *string
	OCPPStopReason         *string
}

func completionStopMetadataFromFact(payload models.JSONB) (completionStopMetadata, error) {
	requestedInitiator, err := factOptionalStopMetadataString(payload, "requested_stop_initiator")
	if err != nil {
		return completionStopMetadata{}, err
	}
	requestedReason, err := factOptionalStopMetadataString(payload, "requested_stop_reason")
	if err != nil {
		return completionStopMetadata{}, err
	}
	ocppReason, err := factOptionalStopMetadataString(payload, "ocpp_stop_reason")
	if err != nil {
		return completionStopMetadata{}, err
	}
	return completionStopMetadata{RequestedStopInitiator: requestedInitiator, RequestedStopReason: requestedReason, OCPPStopReason: ocppReason}, nil
}

func completionStopMetadataFromEvidence(evidence halops.CompletionEvidence) (completionStopMetadata, error) {
	return completionStopMetadata{RequestedStopInitiator: optionalStopMetadataString(evidence.RequestedStopInitiator), RequestedStopReason: optionalStopMetadataString(evidence.RequestedStopReason), OCPPStopReason: optionalStopMetadataString(evidence.OCPPStopReason)}, nil
}

func factOptionalStopMetadataString(payload models.JSONB, key string) (*string, error) {
	raw, present := payload[key]
	if !present || raw == nil {
		return nil, nil
	}
	value, ok := raw.(string)
	value = strings.TrimSpace(value)
	if !ok || value == "" {
		return nil, invalidFact()
	}
	return &value, nil
}

func optionalStopMetadataString(value string) *string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return &value
}

// finalizeAuthoritativeCompletion is the sole CMS completion/settlement path
// for both immutable HAL facts and exact HAL recovery reads.
func (service *Service) finalizeAuthoritativeCompletion(tx *gorm.DB, session *models.ChargingSession, ocppTransactionID, meterStop int64, stopped time.Time, stop completionStopMetadata) error {
	// A session CMS already closed is never re-settled here: the charger's
	// late completion bills only extra energy (ADR 0018 rule 22).
	if session.ClosedBy != nil {
		return service.applyLateCompletion(tx, session, ocppTransactionID, meterStop, stopped, stop)
	}
	if session.Status == constants.SessionStatusCompleted {
		metadataUpdates, err := mergeCompletedSessionStopMetadata(session, stop)
		if err != nil {
			return err
		}
		if len(metadataUpdates) == 0 {
			return nil
		}
		metadataUpdates["updated_at"] = service.now()
		return tx.Model(session).Updates(metadataUpdates).Error
	}
	metadataUpdates, err := mergeCompletionStopMetadata(session, stop)
	if err != nil {
		return err
	}
	if meterStop < session.MeterStartWh || ocppTransactionID != session.TransactionID || stopped.IsZero() {
		return invalidFact()
	}
	// The charger's reading stays the latest meter; the bill ends at the
	// accepted stop when the charger ignored it (rule 23).
	chargerMeter, chargerStopped := meterStop, stopped
	meterStop, stopped = billableStop(*session, meterStop, stopped)
	amount, err := chargingAmount(session.TariffSnapshot, session.TaxSnapshot, meterStop-session.MeterStartWh, session.StartTime, stopped)
	if err != nil {
		return err
	}
	updates := map[string]any{"meter_stop_wh": meterStop, "latest_meter_wh": chargerMeter, "meter_observed_at": chargerStopped, "end_time": stopped, "total_kwh": decimal.NewFromInt(meterStop - session.MeterStartWh).Div(decimal.NewFromInt(1000)), "total_amount": amount, "status": constants.SessionStatusReconciliationRequired, "settlement_status": "RECONCILIATION_REQUIRED", "updated_at": service.now()}
	for key, value := range metadataUpdates {
		updates[key] = value
	}
	if stop.OCPPStopReason != nil {
		// stop_reason remains a legacy compatibility projection of the charger
		// OCPP reason; requested-stop reason is never flattened into it.
		updates["stop_reason"] = *stop.OCPPStopReason
	}
	if err := tx.Model(session).Updates(updates).Error; err != nil {
		return err
	}
	if session.TraceID != nil {
		_ = service.recordChargingTraceWithRoot(tx, *session.TraceID, session.CPOID, chargingTraceRoot{StartIntentID: session.StartIntentID, SessionID: &session.ID}, "CMS", "CMS", "COMMERCIAL", "POSTGRES", "POST_STOP", "Final charge calculated from frozen commercial snapshot", "", models.JSONB{"amount": amount.String(), "currency": session.Currency, "meter_wh": meterStop, "stop_reason": updates["stop_reason"], "requested_stop_initiator": updates["requested_stop_initiator"], "requested_stop_reason": updates["requested_stop_reason"], "ocpp_stop_reason": updates["ocpp_stop_reason"], "status": string(constants.SessionStatusReconciliationRequired), "settlement_status": "RECONCILIATION_REQUIRED"})
	}
	session.MeterStopWh, session.LatestMeterWh, session.MeterObservedAt, session.EndTime, session.TotalAmount = &meterStop, &chargerMeter, &chargerStopped, &stopped, amount
	if stop.OCPPStopReason != nil {
		session.StopReason = stop.OCPPStopReason
	}
	session.TotalKWh, session.Status, session.SettlementStatus = decimal.NewFromInt(meterStop-session.MeterStartWh).Div(decimal.NewFromInt(1000)), constants.SessionStatusReconciliationRequired, "RECONCILIATION_REQUIRED"
	return service.settleCompletedSession(tx, session)
}

func mergeCompletionStopMetadata(session *models.ChargingSession, incoming completionStopMetadata) (map[string]any, error) {
	updates := map[string]any{}
	fields := []struct {
		column   string
		current  **string
		incoming *string
	}{
		{"requested_stop_initiator", &session.RequestedStopInitiator, incoming.RequestedStopInitiator},
		{"requested_stop_reason", &session.RequestedStopReason, incoming.RequestedStopReason},
		{"ocpp_stop_reason", &session.OCPPStopReason, incoming.OCPPStopReason},
	}
	for _, field := range fields {
		if field.incoming == nil {
			continue
		}
		if *field.current != nil && **field.current != *field.incoming {
			return nil, halops.NewFactProjectionError(409, "hal_completion_evidence_conflict", "The HAL completion stop metadata conflicts with established CMS session truth.", nil)
		}
	}
	for _, field := range fields {
		if field.incoming != nil && *field.current == nil {
			updates[field.column] = *field.incoming
			*field.current = field.incoming
		}
	}
	return updates, nil
}

// mergeCompletedSessionStopMetadata preserves canonical HAL truth while also
// filling the legacy OCPP projection only when that projection is absent.
func mergeCompletedSessionStopMetadata(session *models.ChargingSession, incoming completionStopMetadata) (map[string]any, error) {
	updates, err := mergeCompletionStopMetadata(session, incoming)
	if err != nil {
		return nil, err
	}
	if _, filledOCPPReason := updates["ocpp_stop_reason"]; filledOCPPReason && session.StopReason == nil {
		// Historical stop_reason may not have canonical provenance, so it is
		// never conflict evidence and is never overwritten during enrichment.
		updates["stop_reason"] = *incoming.OCPPStopReason
		session.StopReason = incoming.OCPPStopReason
	}
	return updates, nil
}

// settleCompletedSession is called under the session transaction by both the
// immutable completion fact and bounded recovery. Its payment identity is the
// session ID, so retries cannot debit a wallet twice.
func (service *Service) settleCompletedSession(tx *gorm.DB, session *models.ChargingSession) error {
	if session.EndTime == nil || session.MeterStopWh == nil {
		return errors.New("completed settlement lacks terminal session evidence")
	}
	var hold models.WalletHold
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&hold, "start_intent_id = ?", session.StartIntentID).Error; err != nil {
		return err
	}
	now := service.now()
	if session.RoamingBookingID != nil {
		return service.settleBookingOwnedSession(tx, session, &hold, now)
	}
	var payment models.Payment
	err := tx.First(&payment, "session_id = ?", session.ID).Error
	if err == nil {
		if err := tx.Model(&hold).Updates(map[string]any{"status": constants.WalletHoldStatusCaptured, "captured_at": now, "updated_at": now}).Error; err != nil {
			return err
		}
		if err := tx.Model(&models.ChargingSession{}).Where("id = ?", session.ID).Updates(map[string]any{"status": constants.SessionStatusCompleted, "settlement_status": "SETTLED", "settled_at": now, "updated_at": now}).Error; err != nil {
			return err
		}
		if session.TraceID != nil {
			_ = service.recordChargingTraceWithRoot(tx, *session.TraceID, session.CPOID, chargingTraceRoot{StartIntentID: session.StartIntentID, SessionID: &session.ID}, "CMS", "CMS", "COMMERCIAL", "POSTGRES", "POST_STOP", "Existing settlement confirmed", "", models.JSONB{"status": string(constants.SessionStatusCompleted), "settlement_status": "SETTLED", "wallet_hold_id": hold.ID.String()})
		}
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	// ADR 0018 rule 19: an amount above the hold (a stop that landed late) is
	// debited in full and the wallet may go negative. A meter reading the
	// charger could not physically have delivered is billed on a safe reading
	// instead, never above the hold.
	overshoot := decimal.Zero
	if session.TotalAmount.GreaterThan(hold.Amount) {
		plausible, err := readingPlausible(tx, *session, *session.MeterStopWh, *session.EndTime)
		if err != nil {
			return err
		}
		if plausible {
			overshoot = session.TotalAmount.Sub(hold.Amount)
		} else if err := service.limitImpossibleBill(tx, session, hold.Amount, now); err != nil {
			return err
		}
	}
	if session.TotalAmount.IsZero() {
		if err := tx.Model(&hold).Updates(map[string]any{"status": constants.WalletHoldStatusCaptured, "captured_at": now, "updated_at": now}).Error; err != nil {
			return err
		}
		if err := tx.Model(&models.ChargingSession{}).Where("id = ?", session.ID).Updates(map[string]any{"status": constants.SessionStatusCompleted, "settlement_status": "SETTLED", "settled_at": now, "updated_at": now}).Error; err != nil {
			return err
		}
		if session.TraceID != nil {
			_ = service.recordChargingTraceWithRoot(tx, *session.TraceID, session.CPOID, chargingTraceRoot{StartIntentID: session.StartIntentID, SessionID: &session.ID}, "CMS", "CMS", "COMMERCIAL", "POSTGRES", "POST_STOP", "Zero-amount settlement completed", "", models.JSONB{"amount": session.TotalAmount.String(), "currency": session.Currency, "status": string(constants.SessionStatusCompleted), "settlement_status": "SETTLED", "wallet_hold_id": hold.ID.String()})
		}
		return service.tellChargeEnded(tx, session)
	}
	var wallet models.Wallet
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&wallet, "id = ?", hold.WalletID).Error; err != nil {
		return err
	}
	ledger := models.WalletTransaction{ID: uuid.New(), CPOID: session.CPOID, WalletID: wallet.ID, SessionID: &session.ID, Amount: session.TotalAmount, TransactionType: constants.WalletTransactionTypeDebit, Description: "Charging session settlement", IdempotencyKey: chargingStringPtr("charging-settlement-" + session.ID.String()), Status: constants.FinancialStatusCompleted, CreatedAt: now, UpdatedAt: now}
	if err := tx.Create(&ledger).Error; err != nil {
		return err
	}
	if err := tx.Create(&models.Payment{ID: uuid.New(), CPOID: session.CPOID, SessionID: session.ID, WalletTransactionID: ledger.ID, Amount: session.TotalAmount, PaymentMethod: "WALLET", Status: constants.FinancialStatusCompleted, CreatedAt: now, UpdatedAt: now}).Error; err != nil {
		return err
	}
	before := wallet // the update below also changes wallet
	if err := tx.Model(&wallet).Updates(map[string]any{"balance": before.Balance.Sub(session.TotalAmount), "updated_at": now}).Error; err != nil {
		return err
	}
	if err := tx.Model(&hold).Updates(map[string]any{"status": constants.WalletHoldStatusCaptured, "captured_at": now, "updated_at": now}).Error; err != nil {
		return err
	}
	if err := tx.Model(&models.ChargingSession{}).Where("id = ?", session.ID).Updates(map[string]any{"status": constants.SessionStatusCompleted, "settlement_status": "SETTLED", "settled_at": now, "updated_at": now}).Error; err != nil {
		return err
	}
	if session.TraceID != nil {
		_ = service.recordChargingTraceWithRoot(tx, *session.TraceID, session.CPOID, chargingTraceRoot{StartIntentID: session.StartIntentID, SessionID: &session.ID}, "CMS", "CMS", "COMMERCIAL", "POSTGRES", "POST_STOP", "Wallet debit and settlement completed", "", models.JSONB{"amount": session.TotalAmount.String(), "currency": session.Currency, "status": string(constants.SessionStatusCompleted), "settlement_status": "SETTLED", "wallet_hold_id": hold.ID.String(), "wallet_transaction_id": ledger.ID.String()})
		if overshoot.IsPositive() {
			_ = service.recordChargingTraceWithRoot(tx, *session.TraceID, session.CPOID, chargingTraceRoot{StartIntentID: session.StartIntentID, SessionID: &session.ID}, "CMS", "CMS", "COMMERCIAL", "POSTGRES", "POST_STOP", "Charge exceeded the wallet hold and was debited in full", "", models.JSONB{"amount": session.TotalAmount.String(), "hold_amount": hold.Amount.String(), "overshoot_amount": overshoot.String(), "currency": session.Currency, "wallet_hold_id": hold.ID.String(), "wallet_transaction_id": ledger.ID.String()})
		}
	}
	if err := service.tellChargeEnded(tx, session); err != nil {
		return err
	}
	return service.notifier.TellLowBalance(tx, before, before.Balance.Sub(session.TotalAmount))
}

// tellChargeEnded tells the customer that the charge ended and its bill is
// ready. A charge that nobody meant to end, or that the office ended, gets the
// message that has no switch.
func (service *Service) tellChargeEnded(tx *gorm.DB, session *models.ChargingSession) error {
	notice := notify.Notice{Type: notify.CustomerChargeFinished, CPOID: session.CPOID, CustomerID: &session.CustomerID, ResourceID: session.ID.String(),
		Data: models.JSONB{"session_id": session.ID.String()}}
	if reason := unplannedEnd(session); reason != "" {
		notice.Type, notice.Data["reason"] = notify.CustomerChargeStopped, reason
	}
	return service.notifier.Publish(tx, notice)
}

// unplannedEnd says who ended a charge that the customer did not end; empty when
// the customer did, or a limit they agreed to was reached. A reason we don't
// know counts as an ordinary end.
func unplannedEnd(session *models.ChargingSession) string {
	if session.ClosedBy != nil {
		switch *session.ClosedBy {
		case SessionClosedByCPOStaff:
			return notify.ReasonOffice
		case SessionClosedByAutoStuck:
			if session.StopAcceptedAt == nil {
				return notify.ReasonCharger
			}
		}
		return ""
	}
	if session.RequestedStopInitiator != nil {
		if *session.RequestedStopInitiator == "CPO" {
			return notify.ReasonOffice
		}
		return ""
	}
	if session.OCPPStopReason != nil {
		switch *session.OCPPStopReason {
		case "PowerLoss", "EmergencyStop", "HardReset", "SoftReset", "Reboot", "UnlockCommand":
			return notify.ReasonCharger
		}
	}
	return ""
}

// settlementStatusBooking marks a charge that belongs to a CoW ROAMING
// booking: it is never debited or invoiced on its own; its booking is paid
// once, with one invoice, when the booking closes (ADR 0018 rule 18).
const settlementStatusBooking = "BOOKING"

// settleBookingOwnedSession ends a booking-owned charge without touching the
// wallet: no debit, no payment row, no overshoot or meter check of its own
// (the booking close does those). Its own wallet hold (always zero for a
// start under a booking) is captured so nothing stays reserved.
func (service *Service) settleBookingOwnedSession(tx *gorm.DB, session *models.ChargingSession, hold *models.WalletHold, now time.Time) error {
	if hold.Status != constants.WalletHoldStatusCaptured {
		if err := tx.Model(hold).Updates(map[string]any{"status": constants.WalletHoldStatusCaptured, "captured_at": now, "updated_at": now}).Error; err != nil {
			return err
		}
	}
	if session.Status == constants.SessionStatusCompleted && session.SettlementStatus == settlementStatusBooking {
		return nil
	}
	if err := tx.Model(&models.ChargingSession{}).Where("id = ?", session.ID).Updates(map[string]any{"status": constants.SessionStatusCompleted, "settlement_status": settlementStatusBooking, "updated_at": now}).Error; err != nil {
		return err
	}
	session.Status, session.SettlementStatus = constants.SessionStatusCompleted, settlementStatusBooking
	if session.TraceID != nil {
		_ = service.recordChargingTraceWithRoot(tx, *session.TraceID, session.CPOID, chargingTraceRoot{StartIntentID: session.StartIntentID, SessionID: &session.ID}, "CMS", "CMS", "COMMERCIAL", "POSTGRES", "POST_STOP", "Charge belongs to a van booking; the booking is billed once when it closes", "", models.JSONB{"amount": session.TotalAmount.String(), "currency": session.Currency, "status": string(constants.SessionStatusCompleted), "settlement_status": settlementStatusBooking, "wallet_hold_id": hold.ID.String(), "roaming_booking_id": session.RoamingBookingID.String()})
	}
	return nil
}

// ReconcileCompletedSettlements makes durable completion evidence recoverable
// after a wallet top-up or transient financial failure without replaying HAL.
func (service *Service) ReconcileCompletedSettlements(ctx context.Context, limit int) error {
	if limit < 1 {
		limit = 50
	}
	var ids []uuid.UUID
	if err := service.database.WithContext(ctx).Model(&models.ChargingSession{}).Where("status = ? AND settlement_status = ?", constants.SessionStatusReconciliationRequired, "RECONCILIATION_REQUIRED").Order("updated_at ASC").Limit(limit).Pluck("id", &ids).Error; err != nil {
		return err
	}
	var failures []error
	for _, id := range ids {
		if ctx.Err() != nil {
			return errors.Join(append(failures, ctx.Err())...)
		}
		if err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var session models.ChargingSession
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&session, "id = ?", id).Error; err != nil {
				return err
			}
			if session.Status != constants.SessionStatusReconciliationRequired || session.SettlementStatus != "RECONCILIATION_REQUIRED" {
				return nil
			}
			return service.settleCompletedSession(tx, &session)
		}); err != nil {
			// One broken session must not keep the others unbilled. It also goes
			// to the back of the queue, so a full batch of broken sessions
			// cannot hide the healthy ones behind it.
			failures = append(failures, workerobs.Item(fmt.Errorf("reconcile completed session %s: %w", id, err)))
			if err := service.database.WithContext(ctx).Model(&models.ChargingSession{}).
				Where("id = ? AND status = ? AND settlement_status = ?", id, constants.SessionStatusReconciliationRequired, "RECONCILIATION_REQUIRED").
				UpdateColumn("updated_at", time.Now().UTC()).Error; err != nil {
				failures = append(failures, fmt.Errorf("requeue completed session %s: %w", id, err))
			}
		}
	}
	return errors.Join(failures...)
}

func chargingAmount(tariff, tax models.JSONB, consumedWh int64, startedAt, stoppedAt time.Time) (decimal.Decimal, error) {
	return commercial.SessionAmountFromSnapshots(
		tariff,
		tax,
		consumedWh,
		startedAt,
		stoppedAt,
	)
}
func factID(p models.JSONB, key string) (uuid.UUID, bool) {
	v, ok := p[key].(string)
	if !ok {
		return uuid.Nil, false
	}
	id, e := uuid.Parse(v)
	return id, e == nil && id != uuid.Nil
}
func factString(p models.JSONB, key string) (string, bool) {
	v, ok := p[key].(string)
	return strings.TrimSpace(v), ok && strings.TrimSpace(v) != ""
}
func factIDs(p models.JSONB, first, second string) (uuid.UUID, uuid.UUID, error) {
	a, ok := factID(p, first)
	if !ok {
		return uuid.Nil, uuid.Nil, invalidFact()
	}
	b, ok := factID(p, second)
	if !ok {
		return uuid.Nil, uuid.Nil, invalidFact()
	}
	return a, b, nil
}
func factInt(p models.JSONB, key string) (int64, bool) {
	v, ok := p[key].(float64)
	if !ok || v != float64(int64(v)) {
		return 0, false
	}
	return int64(v), true
}
func factSoC(p models.JSONB, key string) (decimal.Decimal, bool) {
	raw, ok := p[key].(string)
	if !ok || strings.TrimSpace(raw) == "" {
		return decimal.Zero, false
	}
	value, err := decimal.NewFromString(raw)
	if err != nil || value.IsNegative() || value.GreaterThan(decimal.NewFromInt(100)) || value.Exponent() < -3 {
		return decimal.Zero, false
	}
	return value, true
}
func factTime(p models.JSONB, key string) (time.Time, bool) {
	v, ok := p[key].(string)
	if !ok {
		return time.Time{}, false
	}
	t, e := time.Parse(time.RFC3339, v)
	return t, e == nil
}
func invalidFact() error {
	return halops.NewFactProjectionError(422, "invalid_hal_fact", "The HAL fact cannot be safely applied.", nil)
}
func stringValue(p models.JSONB, key, def string) string {
	v, ok := p[key].(string)
	if !ok {
		return def
	}
	return v
}
func chargingStringPtr(value string) *string { return &value }
