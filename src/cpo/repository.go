package cpo

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants" // <-- added

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Repository interface {
	GetAnalytics(ctx context.Context, cpoID uuid.UUID, hubID *uuid.UUID, query AnalyticsQuery) (Analytics, error)
	ListWalletTransactions(ctx context.Context, cpoID uuid.UUID, query WalletTransactionListQuery) ([]WalletTransactionDetail, error)
	GetChargingSession(ctx context.Context, cpoID, sessionID uuid.UUID) (*models.ChargingSession, error)
	ListChargingSessions(ctx context.Context, cpoID uuid.UUID, query ChargingSessionListQuery) ([]models.ChargingSession, error)
	ListLiveChargingSessions(ctx context.Context, cpoID uuid.UUID, query LiveChargingSessionListQuery) ([]models.ChargingSession, error)
	ListChargerTransactions(ctx context.Context, cpoID uuid.UUID, query ChargerTransactionListQuery) ([]ChargerTransaction, error)
	ListChargersByHub(ctx context.Context, cpoID, hubID uuid.UUID) ([]models.Charger, error)
	ListCustomerUsageWalletTransactions(ctx context.Context, cpoID, customerID uuid.UUID, limit int) ([]WalletTransactionDetail, error)
	ListVehicles(ctx context.Context, cpoID uuid.UUID, query VehicleListQuery) ([]VehicleDetail, error)
	ListCustomerRatings(ctx context.Context, cpoID uuid.UUID, query CustomerRatingListQuery) ([]models.CustomerRating, error)
}
type repository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) Repository {
	return &repository{db: db}
}

type Analytics struct {
	TotalChargers   int64
	TotalConnectors int64
	TotalRevenue    decimal.Decimal
	TotalUsage      decimal.Decimal
	TotalSessions   int64
}

// AnalyticsQuery holds optional time‑range filters for analytics.
// It should be defined in schemas.go (or alongside the repository).

// GetAnalytics returns overall and optionally period‑filtered analytics.
// GetAnalytics returns overall or hub‑filtered analytics.
func (r *repository) GetAnalytics(
	ctx context.Context,
	cpoID uuid.UUID,
	hubID *uuid.UUID,
	query AnalyticsQuery,
) (Analytics, error) {
	var analytics Analytics

	// 1) Total chargers – filter by hub if given
	dbCharger := r.db.WithContext(ctx).Model(&models.Charger{}).Where("cpo_id = ?", cpoID)
	if hubID != nil {
		dbCharger = dbCharger.Where("hub_id = ?", *hubID)
	}
	if err := dbCharger.Count(&analytics.TotalChargers).Error; err != nil {
		return Analytics{}, err
	}

	// 2) Total connectors – join with chargers to filter by hub
	dbConnector := r.db.WithContext(ctx).Model(&models.Connector{}).
		Joins("JOIN chargers ON chargers.id = connectors.charger_id").
		Where("connectors.cpo_id = ?", cpoID)
	if hubID != nil {
		dbConnector = dbConnector.Where("chargers.hub_id = ?", *hubID)
	}
	if err := dbConnector.Count(&analytics.TotalConnectors).Error; err != nil {
		return Analytics{}, err
	}

	// 3) Build session aggregation query – join with chargers to filter by hub
	db := r.db.WithContext(ctx).Model(&models.ChargingSession{}).
		Joins("JOIN chargers ON chargers.id = charging_sessions.charger_id").
		Where("charging_sessions.cpo_id = ?", cpoID)
	if hubID != nil {
		db = db.Where("chargers.hub_id = ?", *hubID)
	}

	// 4) Apply time filter if period and date are given and valid
	if query.Period != "" && query.Date != "" {
		var start, end time.Time
		var err error

		switch query.Period {
		case "day":
			start, err = time.Parse("2006-01-02", query.Date)
			if err == nil {
				end = start.Add(24 * time.Hour)
				db = db.Where("start_time >= ? AND start_time < ?", start, end)
			}
		case "week":
			t, err := time.Parse("2006-01-02", query.Date)
			if err == nil {
				offset := int((t.Weekday() + 6) % 7) // days back to Monday
				start = t.AddDate(0, 0, -offset)
				end = start.AddDate(0, 0, 7)
				db = db.Where("start_time >= ? AND start_time < ?", start, end)
			}
		case "month":
			t, err := time.Parse("2006-01-02", query.Date)
			if err == nil {
				start = time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location())
				end = start.AddDate(0, 1, 0)
				db = db.Where("start_time >= ? AND start_time < ?", start, end)
			}
		case "year":
			t, err := time.Parse("2006-01-02", query.Date)
			if err == nil {
				start = time.Date(t.Year(), 1, 1, 0, 0, 0, 0, t.Location())
				end = start.AddDate(1, 0, 0)
				db = db.Where("start_time >= ? AND start_time < ?", start, end)
			}
		default:
			// Unsupported period – ignore filter (or you may return an error)
		}
	}

	// 5) Execute aggregation
	var sessionAnalytics struct {
		TotalRevenue  decimal.Decimal
		TotalUsage    decimal.Decimal
		TotalSessions int64
	}
	if err := db.Select(
		"COALESCE(SUM(total_amount), 0) as total_revenue, " +
			"COALESCE(SUM(total_kwh), 0) as total_usage, " +
			"COUNT(*) as total_sessions",
	).Scan(&sessionAnalytics).Error; err != nil {
		return Analytics{}, err
	}

	analytics.TotalRevenue = sessionAnalytics.TotalRevenue
	analytics.TotalUsage = sessionAnalytics.TotalUsage
	analytics.TotalSessions = sessionAnalytics.TotalSessions

	return analytics, nil
}

func (r *repository) GetChargingSession(ctx context.Context, cpoID, sessionID uuid.UUID) (*models.ChargingSession, error) {
	var session models.ChargingSession
	err := r.db.WithContext(ctx).
		Preload("Customer").
		Preload("Charger").
		Preload("Charger.Hub").
		Preload("Charger.Hub.GST", "cpo_id = ?", cpoID).
		Preload("Connector").
		Preload("Connector.Charger").
		Preload("Connector.Charger.Hub").
		Preload("Tariff", "cpo_id = ?", cpoID).
		Preload("StartIntent", "cpo_id = ?", cpoID).
		Where("cpo_id = ? AND id = ?", cpoID, sessionID).
		First(&session).Error
	if err != nil {
		return nil, err
	}

	sessions := []models.ChargingSession{session}
	if err := r.hydrateMissingSessionChargers(ctx, cpoID, sessions); err != nil {
		return nil, err
	}
	return &sessions[0], nil
}

func (r *repository) ListChargingSessions(
	ctx context.Context,
	cpoID uuid.UUID,
	query ChargingSessionListQuery,
) ([]models.ChargingSession, error) {
	var sessions []models.ChargingSession
	// Keep SQL usage semantics identical to the list projection. Open sessions
	// use their latest durable meter observation; finalized/non-live sessions
	// retain their settled total_kwh value.
	usageExpr := `CASE
		WHEN charging_sessions.status IN ('START_PENDING', 'ACTIVE', 'STOP_PENDING')
			AND charging_sessions.latest_meter_wh IS NOT NULL
			AND charging_sessions.latest_meter_wh >= charging_sessions.meter_start_wh
		THEN (charging_sessions.latest_meter_wh - charging_sessions.meter_start_wh)::numeric / 1000
		ELSE charging_sessions.total_kwh
	END`
	durationExpr := ""
	if query.AsOf != nil {
		durationExpr = "GREATEST(0::bigint, FLOOR(EXTRACT(EPOCH FROM (COALESCE(charging_sessions.end_time, ?) - charging_sessions.start_time)))::bigint)"
	}

	db := r.db.WithContext(ctx).
		Preload("Customer").
		Preload("Charger").
		Preload("Charger.Hub").
		Preload("Charger.Hub.GST", "cpo_id = ?", cpoID).
		Preload("Connector").
		Preload("Connector.Charger").
		Preload("Connector.Charger.Hub").
		Preload("Tariff", "cpo_id = ?", cpoID).
		Preload("StartIntent", "cpo_id = ?", cpoID).
		Where("charging_sessions.cpo_id = ?", cpoID)

	if query.Status != nil {
		db = db.Where("charging_sessions.status = ?", *query.Status)
	}
	if query.ChargerID != nil {
		db = db.Where("charging_sessions.charger_id = ?", *query.ChargerID)
	}
	if query.CustomerID != nil {
		db = db.Where("charging_sessions.customer_id = ?", *query.CustomerID)
	}

	if query.StartTimeFrom != nil {
		db = db.Where("charging_sessions.start_time >= ?", *query.StartTimeFrom)
	}
	if query.StartTimeTo != nil {
		db = db.Where("charging_sessions.start_time < ?", *query.StartTimeTo)
	}
	if query.EndTimeFrom != nil {
		db = db.Where("charging_sessions.end_time >= ?", *query.EndTimeFrom)
	}
	if query.EndTimeTo != nil {
		db = db.Where("charging_sessions.end_time < ?", *query.EndTimeTo)
	}
	if query.CreatedAtFrom != nil {
		db = db.Where("charging_sessions.created_at >= ?", *query.CreatedAtFrom)
	}
	if query.CreatedAtTo != nil {
		db = db.Where("charging_sessions.created_at < ?", *query.CreatedAtTo)
	}
	if query.TotalKWhGT != nil {
		db = db.Where(usageExpr+" > ?", *query.TotalKWhGT)
	}
	if query.TotalKWhLT != nil {
		db = db.Where(usageExpr+" < ?", *query.TotalKWhLT)
	}
	if query.TotalKWhMin != nil {
		db = db.Where(usageExpr+" >= ?", *query.TotalKWhMin)
	}
	if query.TotalKWhMax != nil {
		db = db.Where(usageExpr+" <= ?", *query.TotalKWhMax)
	}
	if query.TotalAmountGT != nil {
		db = db.Where("charging_sessions.total_amount > ?", *query.TotalAmountGT)
	}
	if query.TotalAmountLT != nil {
		db = db.Where("charging_sessions.total_amount < ?", *query.TotalAmountLT)
	}
	if query.TotalAmountMin != nil {
		db = db.Where("charging_sessions.total_amount >= ?", *query.TotalAmountMin)
	}
	if query.TotalAmountMax != nil {
		db = db.Where("charging_sessions.total_amount <= ?", *query.TotalAmountMax)
	}
	if query.DurationMin != nil {
		db = db.Where(durationExpr+" >= ?", *query.AsOf, *query.DurationMin)
	}
	if query.DurationMax != nil {
		db = db.Where(durationExpr+" <= ?", *query.AsOf, *query.DurationMax)
	}
	if query.Currency != nil {
		db = db.Where("charging_sessions.currency = ?", *query.Currency)
	}
	if query.StopReason != nil {
		db = db.Where("charging_sessions.stop_reason = ?", *query.StopReason)
	}
	if query.SettlementStatus != nil {
		db = db.Where("charging_sessions.settlement_status = ?", *query.SettlementStatus)
	}
	if query.ConnectorID != nil {
		db = db.Where("charging_sessions.connector_id = ?", *query.ConnectorID)
	}
	if query.TariffID != nil {
		db = db.Where("charging_sessions.tariff_id = ?", *query.TariffID)
	}

	sortExpr := "charging_sessions.created_at"
	switch query.SortBy {
	case "start_time":
		sortExpr = "charging_sessions.start_time"
	case "end_time":
		sortExpr = "charging_sessions.end_time"
	case "duration":
		sortExpr = durationExpr
	case "usage":
		sortExpr = usageExpr
	case "created_at":
		sortExpr = "charging_sessions.created_at"
	}

	order := "DESC"
	if strings.EqualFold(query.SortOrder, "asc") {
		order = "ASC"
	}

	if query.Before != nil {
		if query.BeforeID != nil {
			db = db.Where("(charging_sessions.created_at, charging_sessions.id) < (?, ?)", *query.Before, *query.BeforeID)
		} else {
			db = db.Where("charging_sessions.created_at < ?", *query.Before)
		}
	}

	if query.Cursor != nil {
		op := "<"
		if order == "ASC" {
			op = ">"
		}

		switch query.SortBy {
		case "usage":
			db = db.Where(
				fmt.Sprintf("(%s, charging_sessions.id) %s (?, ?)", sortExpr, op),
				*query.Cursor.UsageKWh,
				query.Cursor.ID,
			)

		case "start_time", "created_at":
			db = db.Where(
				fmt.Sprintf("(%s, charging_sessions.id) %s (?, ?)", sortExpr, op),
				*query.Cursor.Timestamp,
				query.Cursor.ID,
			)

		case "end_time":
			if query.Cursor.EndTimeIsNull {
				db = db.Where("charging_sessions.end_time IS NULL AND charging_sessions.id "+op+" ?", query.Cursor.ID)
			} else {
				db = db.Where(
					"(charging_sessions.end_time IS NULL OR charging_sessions.end_time "+op+" ? OR (charging_sessions.end_time = ? AND charging_sessions.id "+op+" ?))",
					*query.Cursor.Timestamp,
					*query.Cursor.Timestamp,
					query.Cursor.ID,
				)
			}

		case "duration":
			db = db.Where(
				fmt.Sprintf("(%s, charging_sessions.id) %s (?, ?)", sortExpr, op),
				*query.AsOf,
				*query.Cursor.DurationSeconds,
				query.Cursor.ID,
			)
		}
	}

	if query.Limit > 0 {
		db = db.Limit(query.Limit + 1)
	}

	if query.SortBy == "end_time" {
		db = db.Order("charging_sessions.end_time IS NULL ASC")
	}
	if query.SortBy == "duration" {
		// GORM Order(...) does not accept a bare clause.Expr. Install a real
		// ORDER BY clause so duration and UUID are ordered by the same keys
		// used by the keyset cursor comparison.
		db = db.Clauses(clause.OrderBy{Expression: clause.Expr{
			SQL:  sortExpr + " " + order + ", charging_sessions.id " + order,
			Vars: []any{*query.AsOf},
		}})
	} else {
		db = db.Order(sortExpr + " " + order).Order("charging_sessions.id " + order)
	}
	err := db.Find(&sessions).Error
	if err != nil {
		return nil, err
	}

	if err := r.hydrateMissingSessionChargers(ctx, cpoID, sessions); err != nil {
		return nil, err
	}

	return sessions, nil
}

func (r *repository) ListLiveChargingSessions(ctx context.Context, cpoID uuid.UUID, query LiveChargingSessionListQuery) ([]models.ChargingSession, error) {
	var sessions []models.ChargingSession
	db := r.db.WithContext(ctx).
		Preload("Customer").
		Preload("Charger").
		Preload("Charger.Hub").
		Preload("Charger.Hub.GST", "cpo_id = ?", cpoID).
		Preload("Connector").
		Preload("Connector.Charger").
		Preload("Connector.Charger.Hub").
		Preload("Tariff", "cpo_id = ?", cpoID).
		Preload("StartIntent", "cpo_id = ?", cpoID).
		Where("cpo_id = ? AND status IN ?", cpoID, []constants.SessionStatus{
			constants.SessionStatusActive,
			constants.SessionStatusStopPending,
			constants.SessionStatusReconciliationRequired,
		})
	if query.StopIgnored != nil {
		if *query.StopIgnored {
			db = db.Where("stop_ignored_at IS NOT NULL")
		} else {
			db = db.Where("stop_ignored_at IS NULL")
		}
	}
	if query.AfterStartedAt != nil {
		if query.AfterID != nil {
			db = db.Where("(start_time, id) > (?, ?)", *query.AfterStartedAt, *query.AfterID)
		} else {
			db = db.Where("start_time > ?", *query.AfterStartedAt)
		}
	}
	if query.Limit > 0 {
		db = db.Limit(query.Limit + 1)
	}
	if err := db.Order("start_time ASC, id ASC").Find(&sessions).Error; err != nil {
		return nil, err
	}
	if err := r.hydrateMissingSessionChargers(ctx, cpoID, sessions); err != nil {
		return nil, err
	}
	return sessions, nil
}

// hydrateMissingSessionChargers protects historical CPO session reads from an
// incomplete nested preload. Connector ownership is the fallback authority for
// a session whose direct charger association was not hydrated; the lookup stays
// CPO-scoped and never fabricates a relation when neither persisted key resolves.
func (r *repository) hydrateMissingSessionChargers(ctx context.Context, cpoID uuid.UUID, sessions []models.ChargingSession) error {
	chargerIDs := make([]uuid.UUID, 0, len(sessions)*2)
	for _, session := range sessions {
		if session.Charger.ID != uuid.Nil {
			continue
		}
		if session.Connector.ChargerID != uuid.Nil {
			chargerIDs = append(chargerIDs, session.Connector.ChargerID)
		}
		if session.ChargerID != uuid.Nil {
			chargerIDs = append(chargerIDs, session.ChargerID)
		}
	}
	chargerIDs = uniqueUUIDs(chargerIDs)
	if len(chargerIDs) == 0 {
		return nil
	}

	var chargers []models.Charger
	if err := r.db.WithContext(ctx).
		Preload("Hub").
		Preload("Hub.GST", "cpo_id = ?", cpoID).
		Where("cpo_id = ? AND id IN ?", cpoID, chargerIDs).
		Find(&chargers).Error; err != nil {
		return err
	}
	chargersByID := make(map[uuid.UUID]models.Charger, len(chargers))
	for _, charger := range chargers {
		chargersByID[charger.ID] = charger
	}
	for i := range sessions {
		assignSessionChargerFallback(&sessions[i], chargersByID)
	}
	return nil
}

func assignSessionChargerFallback(session *models.ChargingSession, chargersByID map[uuid.UUID]models.Charger) {
	if session.Charger.ID != uuid.Nil {
		return
	}
	for _, candidateID := range []uuid.UUID{session.Connector.ChargerID, session.ChargerID} {
		if charger, ok := chargersByID[candidateID]; ok {
			session.Charger = charger
			session.ChargerID = charger.ID
			return
		}
	}
}

func uniqueUUIDs(ids []uuid.UUID) []uuid.UUID {
	seen := make(map[uuid.UUID]struct{}, len(ids))
	result := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if id == uuid.Nil {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		result = append(result, id)
	}
	return result
}

func (r *repository) ListChargersByHub(ctx context.Context, cpoID, hubID uuid.UUID) ([]models.Charger, error) {
	var chargers []models.Charger
	if err := r.db.WithContext(ctx).
		Preload("Connectors", func(tx *gorm.DB) *gorm.DB {
			return tx.Order("connector_number ASC")
		}).
		Preload("Hub").
		Where("cpo_id = ? AND hub_id = ?", cpoID, hubID).
		Find(&chargers).Error; err != nil {
		return nil, err
	}
	return chargers, nil
}

type ChargerTransaction struct {
	models.ChargingSession
	PaymentStatus       constants.FinancialStatus `gorm:"column:payment_status"`
	ChargerCode         string                    `gorm:"column:charger_code"`
	ChargerOCPPIdentity string                    `gorm:"column:charger_ocpp_identity"`
	ChargerName         string                    `gorm:"column:charger_name"`
	HubID               *uuid.UUID                `gorm:"column:hub_id"`
	HubName             string                    `gorm:"column:hub_name"`
	HubAddress          string                    `gorm:"column:hub_address"`
	ConnectorNumber     *int                      `gorm:"column:connector_number"`
	ConnectorType       string                    `gorm:"column:connector_type"`
	TariffPricePerUnit  decimal.Decimal           `gorm:"column:tariff_price_per_unit"`
	CPOBusinessName     string                    `gorm:"column:cpo_business_name"`
	ChargerHostName     string                    `gorm:"column:charger_host_name"`
	ChargerHostPhoneNo  string                    `gorm:"column:charger_host_phone_no"`
	CustomerFullName    string                    `gorm:"column:customer_full_name"`
	CustomerEmail       string                    `gorm:"column:customer_email"`
	CustomerPhone       *string                   `gorm:"column:customer_phone"`
}

func (r *repository) ListChargerTransactions(ctx context.Context, cpoID uuid.UUID, query ChargerTransactionListQuery) ([]ChargerTransaction, error) {
	var transactions []ChargerTransaction
	db := r.db.WithContext(ctx).Model(&models.ChargingSession{}).
		Joins("LEFT JOIN wallet_transactions ON wallet_transactions.session_id = charging_sessions.id").
		Joins("LEFT JOIN connectors AS session_connectors ON session_connectors.id = charging_sessions.connector_id").
		Joins("LEFT JOIN chargers AS session_chargers ON session_chargers.id = charging_sessions.charger_id").
		Joins("LEFT JOIN chargers AS connector_chargers ON connector_chargers.id = session_connectors.charger_id").
		Joins("LEFT JOIN hubs ON hubs.id = COALESCE(session_chargers.hub_id, connector_chargers.hub_id)").
		Joins("LEFT JOIN tariffs ON tariffs.id = charging_sessions.tariff_id").
		Joins("LEFT JOIN cpos ON cpos.id = charging_sessions.cpo_id").
		Joins("LEFT JOIN customers ON customers.id = charging_sessions.customer_id").
		Where("charging_sessions.cpo_id = ?", cpoID)

	if query.ChargerID != nil {
		db = db.Where("charging_sessions.charger_id = ?", *query.ChargerID)
	}
	if query.CustomerID != nil {
		db = db.Where("charging_sessions.customer_id = ?", *query.CustomerID)
	}

	if query.Before != nil {
		if query.BeforeID != nil {
			db = db.Where("(charging_sessions.created_at, charging_sessions.id) < (?, ?)", *query.Before, *query.BeforeID)
		} else {
			db = db.Where("charging_sessions.created_at < ?", *query.Before)
		}
	}

	if query.Limit > 0 {
		db = db.Limit(query.Limit + 1)
	}

	err := db.Select(
		"charging_sessions.*",
		"wallet_transactions.status as payment_status",
		"COALESCE(session_chargers.charger_id, connector_chargers.charger_id) as charger_code",
		"COALESCE(session_chargers.ocpp_identity, connector_chargers.ocpp_identity) as charger_ocpp_identity",
		"COALESCE(session_chargers.charger_name, connector_chargers.charger_name) as charger_name",
		"hubs.id as hub_id",
		"hubs.name as hub_name",
		"hubs.address as hub_address",
		"session_connectors.connector_number",
		"session_connectors.connector_type",
		"tariffs.price_per_unit as tariff_price_per_unit",
		"cpos.business_name as cpo_business_name",
		"COALESCE(session_chargers.charger_host_name, connector_chargers.charger_host_name) as charger_host_name",
		"COALESCE(session_chargers.charger_host_phone_no, connector_chargers.charger_host_phone_no) as charger_host_phone_no",
		"customers.full_name as customer_full_name",
		"customers.email as customer_email",
		"customers.phone as customer_phone",
	).
		Order("charging_sessions.created_at DESC, charging_sessions.id DESC").
		Scan(&transactions).Error

	if err != nil {
		return nil, err
	}

	return transactions, nil
}

// Define a new struct to hold the joined data from wallet_transactions, wallets, and customers.
type WalletTransactionDetail struct {
	models.WalletTransaction
	CustomerID    uuid.UUID `gorm:"column:customer_id"`
	CustomerName  string    `gorm:"column:customer_name"`
	CustomerEmail string    `gorm:"column:customer_email"`
	Currency      string    `gorm:"column:currency"`
}
type VehicleDetail struct {
	models.Vehicle
	CustomerName  string `gorm:"column:customer_name"`
	CustomerEmail string `gorm:"column:customer_email"`
}

// Implement the new method for the repository struct (around line 114)
func (r *repository) ListWalletTransactions(ctx context.Context, cpoID uuid.UUID, query WalletTransactionListQuery) ([]WalletTransactionDetail, error) {
	var transactions []WalletTransactionDetail
	db := r.db.WithContext(ctx).
		Table("wallet_transactions").
		Select("wallet_transactions.*, customers.id as customer_id, customers.full_name as customer_name, customers.email as customer_email, wallets.currency").
		Joins("JOIN wallets ON wallets.id = wallet_transactions.wallet_id").
		Joins("JOIN customers ON customers.id = wallets.customer_id").
		Where("wallet_transactions.cpo_id = ?", cpoID)

	if query.CustomerID != nil {
		db = db.Where("customers.id = ?", *query.CustomerID)
	}

	if query.Before != nil {
		if query.BeforeID != nil {
			db = db.Where("(wallet_transactions.created_at, wallet_transactions.id) < (?, ?)", *query.Before, *query.BeforeID)
		} else {
			db = db.Where("wallet_transactions.created_at < ?", *query.Before)
		}
	}

	if query.Limit > 0 {
		db = db.Limit(query.Limit + 1)
	}

	if err := db.Order("wallet_transactions.created_at DESC, wallet_transactions.id DESC").Scan(&transactions).Error; err != nil {
		return nil, err
	}

	return transactions, nil
}

// ListCustomerUsageWalletTransactions returns charge and van booking wallet
// transactions (those with a session_id or a roaming_booking_id) for one
// customer in one CPO, newest first. Recharge/top-up transactions are
// intentionally excluded.
func (r *repository) ListCustomerUsageWalletTransactions(
	ctx context.Context,
	cpoID, customerID uuid.UUID,
	limit int,
) ([]WalletTransactionDetail, error) {
	var transactions []WalletTransactionDetail
	db := r.db.WithContext(ctx).
		Table("wallet_transactions").
		Select("wallet_transactions.*, customers.id as customer_id, customers.full_name as customer_name, customers.email as customer_email, wallets.currency").
		Joins("JOIN wallets ON wallets.id = wallet_transactions.wallet_id").
		Joins("JOIN customers ON customers.id = wallets.customer_id").
		Where("wallet_transactions.cpo_id = ?", cpoID).
		Where("customers.id = ?", customerID).
		Where("(wallet_transactions.session_id IS NOT NULL OR wallet_transactions.roaming_booking_id IS NOT NULL)") // usage only

	if limit > 0 {
		db = db.Limit(limit)
	}

	if err := db.
		Order("wallet_transactions.created_at DESC, wallet_transactions.id DESC").
		Scan(&transactions).Error; err != nil {
		return nil, err
	}
	return transactions, nil
}

func (r *repository) ListVehicles(ctx context.Context, cpoID uuid.UUID, query VehicleListQuery) ([]VehicleDetail, error) {
	var vehicles []VehicleDetail
	db := r.db.WithContext(ctx).
		Table("vehicles").
		Select("vehicles.*, customers.full_name as customer_name, customers.email as customer_email").
		Joins("JOIN customers ON customers.id = vehicles.customer_id").
		Where("vehicles.cpo_id = ?", cpoID)

	if query.CustomerID != nil {
		db = db.Where("vehicles.customer_id = ?", *query.CustomerID)
	}

	if query.Before != nil {
		if query.BeforeID != nil {
			db = db.Where("(vehicles.created_at, vehicles.id) < (?, ?)", *query.Before, *query.BeforeID)
		} else {
			db = db.Where("vehicles.created_at < ?", *query.Before)
		}
	}

	if query.Limit > 0 {
		db = db.Limit(query.Limit + 1)
	}

	if err := db.Order("vehicles.created_at DESC, vehicles.id DESC").Scan(&vehicles).Error; err != nil {
		return nil, err
	}
	return vehicles, nil
}

// ListCustomerRatings returns CPO-scoped ratings in newest-first order with
// the parent customer, charger, hub, and session associations preloaded.
// It follows the same keyset pagination contract as the other list endpoints.
func (r *repository) ListCustomerRatings(
	ctx context.Context,
	cpoID uuid.UUID,
	query CustomerRatingListQuery,
) ([]models.CustomerRating, error) {
	var ratings []models.CustomerRating

	db := r.db.WithContext(ctx).
		Model(&models.CustomerRating{}).
		Preload("Customer").
		Preload("Charger").
		Preload("Hub").
		Preload("Session", "cpo_id = ?", cpoID).
		Preload("Session.Connector", "cpo_id = ?", cpoID).
		Where("customer_ratings.cpo_id = ?", cpoID)

	if query.CustomerID != nil {
		db = db.Where("customer_ratings.customer_id = ?", *query.CustomerID)
	}
	if query.ChargerID != nil {
		db = db.Where("customer_ratings.charger_id = ?", *query.ChargerID)
	}
	if query.HubID != nil {
		db = db.Where("customer_ratings.hub_id = ?", *query.HubID)
	}
	if query.SessionID != nil {
		db = db.Where("customer_ratings.session_id = ?", *query.SessionID)
	}
	if query.MinOverall != nil {
		db = db.Where("customer_ratings.overall_rating >= ?", *query.MinOverall)
	}
	if query.MaxOverall != nil {
		db = db.Where("customer_ratings.overall_rating <= ?", *query.MaxOverall)
	}
	if query.MinStation != nil {
		db = db.Where("customer_ratings.station_rating >= ?", *query.MinStation)
	}
	if query.MaxStation != nil {
		db = db.Where("customer_ratings.station_rating <= ?", *query.MaxStation)
	}
	if query.MinCharger != nil {
		db = db.Where("customer_ratings.charger_rating >= ?", *query.MinCharger)
	}
	if query.MaxCharger != nil {
		db = db.Where("customer_ratings.charger_rating <= ?", *query.MaxCharger)
	}
	if query.HasReview != nil {
		if *query.HasReview {
			db = db.Where("NULLIF(BTRIM(customer_ratings.reason), '') IS NOT NULL")
		} else {
			db = db.Where("NULLIF(BTRIM(customer_ratings.reason), '') IS NULL")
		}
	}

	if query.Before != nil {
		if query.BeforeID != nil {
			operator := "<"
			if query.SortBy == "created_at" && query.SortOrder == "asc" {
				operator = ">"
			}
			db = db.Where(
				"(customer_ratings.created_at, customer_ratings.id) "+operator+" (?, ?)",
				*query.Before,
				*query.BeforeID,
			)
		} else {
			db = db.Where("customer_ratings.created_at < ?", *query.Before)
		}
	}
	if query.CursorValue != nil {
		column := "customer_ratings." + query.SortBy
		operator := "<"
		if query.SortOrder == "asc" {
			operator = ">"
		}
		var cursor any = *query.CursorValue
		if query.SortBy == "updated_at" {
			cursor, _ = time.Parse(time.RFC3339Nano, *query.CursorValue)
		} else if *query.CursorValue != "null" {
			cursor, _ = strconv.Atoi(*query.CursorValue)
		}
		if (query.SortBy == "station_rating" || query.SortBy == "charger_rating") && *query.CursorValue == "null" {
			db = db.Where(column+" IS NULL AND customer_ratings.id "+operator+" ?", *query.CursorID)
		} else if query.SortBy == "station_rating" || query.SortBy == "charger_rating" {
			db = db.Where(column+" IS NULL OR ("+column+", customer_ratings.id) "+operator+" (?, ?)", cursor, *query.CursorID)
		} else {
			db = db.Where("("+column+", customer_ratings.id) "+operator+" (?, ?)", cursor, *query.CursorID)
		}
	}

	if query.Limit > 0 {
		db = db.Limit(query.Limit + 1)
	}

	order := "customer_ratings.created_at DESC, customer_ratings.id DESC"
	if query.SortBy != "" && query.SortBy != "created_at" {
		order = "customer_ratings." + query.SortBy + " " + strings.ToUpper(query.SortOrder) + " NULLS LAST, customer_ratings.id " + strings.ToUpper(query.SortOrder)
	} else if query.SortOrder == "asc" {
		order = "customer_ratings.created_at ASC, customer_ratings.id ASC"
	}
	if err := db.
		Order(order).
		Find(&ratings).Error; err != nil {
		return nil, err
	}

	// A rating must retain its charger identity, even if an ORM association
	// preload was not materialized. Batch-hydrate only missing associations
	// from the SAME CPO; never fall back to a cross-tenant charger query.
	missing := make([]uuid.UUID, 0)
	for i := range ratings {
		if ratings[i].Charger.ID == uuid.Nil {
			missing = append(missing, ratings[i].ChargerID)
		}
	}
	if len(missing) != 0 {
		var chargers []models.Charger
		if err := r.db.WithContext(ctx).
			Where("cpo_id = ? AND id IN ?", cpoID, missing).
			Find(&chargers).Error; err != nil {
			return nil, fmt.Errorf("hydrate rating chargers: %w", err)
		}
		byID := make(map[uuid.UUID]models.Charger, len(chargers))
		for _, charger := range chargers {
			byID[charger.ID] = charger
		}
		for i := range ratings {
			if ratings[i].Charger.ID != uuid.Nil {
				continue
			}
			charger, ok := byID[ratings[i].ChargerID]
			if !ok {
				return nil, fmt.Errorf("rating %s charger association is missing in CPO %s", ratings[i].ID, cpoID)
			}
			ratings[i].Charger = charger
		}
	}
	return ratings, nil
}
