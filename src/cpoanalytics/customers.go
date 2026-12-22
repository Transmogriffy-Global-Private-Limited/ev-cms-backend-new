package cpoanalytics

import (
	"context"
	"fmt"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const topCustomers = 10

// CustomerCounts are the people of one range. Active charged at least once:
// New for the first time ever, Returning had charged before the range.
// Repeat charged twice or more in the range; AverageCharges is per active
// customer. SignedUp opened an account in the range, charged or not.
type CustomerCounts struct {
	Period         Period  `json:"period"`
	SignedUp       int64   `json:"signed_up"`
	Active         int64   `json:"active"`
	New            int64   `json:"new"`
	Returning      int64   `json:"returning"`
	Repeat         int64   `json:"repeat"`
	RepeatPercent  *string `json:"repeat_percent"`
	AverageCharges *string `json:"average_charges"`
}

// TopCustomer: CustomerID and Name are nil for staff who may not view
// customers.
type TopCustomer struct {
	Rank       int        `json:"rank"`
	CustomerID *uuid.UUID `json:"customer_id"`
	Name       *string    `json:"name"`
	Money      string     `json:"money"`
	KWh        string     `json:"kwh"`
	Charges    int64      `json:"charges"`
}

// Owing is the customers whose wallet is below zero now. They can't charge
// until they top up.
type Owing struct {
	Customers int64  `json:"customers"`
	Amount    string `json:"amount"`
}

// Customers is the customers view. Owing and Blocked are now, not of the
// range.
type Customers struct {
	Current    CustomerCounts `json:"current"`
	Previous   CustomerCounts `json:"previous"`
	TopByMoney []TopCustomer  `json:"top_by_money"`
	TopByKWh   []TopCustomer  `json:"top_by_kwh"`
	Owing      Owing          `json:"owing_now"`
	Blocked    int64          `json:"blocked_now"`
}

// Customers answers who charges, who comes back and who owes.
func (service *Service) Customers(ctx context.Context, principal auth.Principal, query Query) (Customers, error) {
	who, err := service.authorize(ctx, principal)
	if err != nil {
		return Customers{}, err
	}
	current, previous, err := query.resolve(service.now())
	if err != nil {
		return Customers{}, err
	}
	database := service.database.WithContext(ctx)
	var result Customers
	if result.Current, err = loadCustomerCounts(database, who.cpoID, current); err != nil {
		return Customers{}, err
	}
	if result.Previous, err = loadCustomerCounts(database, who.cpoID, previous); err != nil {
		return Customers{}, err
	}
	if result.TopByMoney, err = loadTopCustomers(database, who, current, "money"); err != nil {
		return Customers{}, err
	}
	if result.TopByKWh, err = loadTopCustomers(database, who, current, "kwh"); err != nil {
		return Customers{}, err
	}
	if result.Owing, err = loadOwing(database, who.cpoID); err != nil {
		return Customers{}, err
	}
	if err := database.Raw(`SELECT COUNT(*) FROM customers WHERE cpo_id = ? AND status = 'BLOCKED'`, who.cpoID).Row().Scan(&result.Blocked); err != nil {
		return Customers{}, fmt.Errorf("count blocked customers: %w", err)
	}
	return result, nil
}

func loadCustomerCounts(database *gorm.DB, cpoID uuid.UUID, period Period) (CustomerCounts, error) {
	counts := CustomerCounts{Period: period}
	var row struct{ Active, Returning, Repeat, Charges int64 }
	if err := database.Raw(`WITH `+chargesSQL+`, people AS (SELECT customer_id, COUNT(*) AS charges FROM charge_rows GROUP BY 1)
        SELECT COUNT(*) AS active, COALESCE(SUM(charges), 0) AS charges, COUNT(*) FILTER (WHERE charges > 1) AS repeat,
            COUNT(*) FILTER (WHERE EXISTS (SELECT 1 FROM charging_sessions e LEFT JOIN cow_roaming_bookings b ON b.cpo_id = e.cpo_id AND b.id = e.roaming_booking_id
                WHERE e.cpo_id = ? AND e.customer_id = people.customer_id AND e.status = 'COMPLETED' AND e.end_time IS NOT NULL
                    AND COALESCE(b.billed_at, e.settled_at) < ?)) AS returning FROM people`,
		cpoID, period.Start, period.End, period.Start, period.End, cpoID, period.Start).Scan(&row).Error; err != nil {
		return CustomerCounts{}, fmt.Errorf("count customers: %w", err)
	}
	counts.Active, counts.Returning, counts.New, counts.Repeat = row.Active, row.Returning, row.Active-row.Returning, row.Repeat
	counts.RepeatPercent = share(decimal.NewFromInt(row.Repeat), decimal.NewFromInt(row.Active))
	counts.AverageCharges = average(decimal.NewFromInt(row.Charges), row.Active, 1)
	if err := database.Raw(`SELECT COUNT(*) FROM customers WHERE cpo_id = ? AND created_at >= ? AND created_at < ?`, cpoID, period.Start, period.End).
		Row().Scan(&counts.SignedUp); err != nil {
		return CustomerCounts{}, fmt.Errorf("count signups: %w", err)
	}
	return counts, nil
}

func loadTopCustomers(database *gorm.DB, who viewer, period Period, by string) ([]TopCustomer, error) {
	var rows []struct {
		CustomerID uuid.UUID
		Name       string
		Money      decimal.Decimal
		KWh        decimal.Decimal `gorm:"column:kwh"`
		Charges    int64
	}
	if err := database.Raw(`WITH `+moneySQL+`, `+chargesSQL+`
        SELECT x.customer_id, u.full_name AS name, SUM(x.money) AS money, SUM(x.kwh) AS kwh, SUM(x.charges)::bigint AS charges FROM (
            SELECT customer_id, amount AS money, 0 AS kwh, 0 AS charges FROM money_rows
            UNION ALL SELECT customer_id, 0, total_kwh, 1 FROM charge_rows) x
        JOIN customers u ON u.cpo_id = ? AND u.id = x.customer_id
        GROUP BY 1, 2 HAVING SUM(x.`+by+`) > 0 ORDER BY SUM(x.`+by+`) DESC, x.customer_id LIMIT ?`,
		who.cpoID, period.Start, period.End, who.cpoID, period.Start, period.End, period.Start, period.End, who.cpoID, topCustomers).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("list top customers: %w", err)
	}
	result := []TopCustomer{}
	for index, row := range rows {
		item := TopCustomer{Rank: index + 1, Money: money(row.Money), KWh: kwh(row.KWh), Charges: row.Charges}
		if who.names {
			item.CustomerID, item.Name = &row.CustomerID, &row.Name
		}
		result = append(result, item)
	}
	return result, nil
}

func loadOwing(database *gorm.DB, cpoID uuid.UUID) (Owing, error) {
	var row struct {
		Customers int64
		Amount    decimal.Decimal
	}
	if err := database.Raw(`SELECT COUNT(*) AS customers, COALESCE(SUM(-balance), 0) AS amount FROM wallets WHERE cpo_id = ? AND balance < 0`, cpoID).
		Scan(&row).Error; err != nil {
		return Owing{}, fmt.Errorf("add up money owed: %w", err)
	}
	return Owing{Customers: row.Customers, Amount: money(row.Amount)}, nil
}
