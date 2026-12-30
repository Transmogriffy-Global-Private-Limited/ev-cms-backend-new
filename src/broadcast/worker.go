package broadcast

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/workerobs"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	// WorkerName is the sender in the platform worker list.
	WorkerName = "customer-news"
	// WorkerEvery is how often it looks for due messages.
	WorkerEvery = 10 * time.Second
)

// Run sends due messages until ctx ends.
func (service *Service) Run(ctx context.Context, observer workerobs.Observer, instanceKey string) {
	ticker := time.NewTicker(WorkerEvery)
	defer ticker.Stop()
	for {
		if observer != nil {
			_ = observer.Heartbeat(ctx, WorkerName, instanceKey)
		}
		if err := service.SendDue(ctx); err != nil && ctx.Err() == nil {
			log.Printf("customer messages: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// SendDue sends every due message. A message that fails is tried again on the
// next round and never holds up the others.
func (service *Service) SendDue(ctx context.Context) error {
	var due []uuid.UUID
	if err := service.database.WithContext(ctx).Model(&newsRow{}).Where("status IN ? AND send_at <= ?", []string{StatusScheduled, StatusSending}, service.now()).
		Order("send_at, id").Pluck("id", &due).Error; err != nil {
		return fmt.Errorf("list due customer messages: %w", err)
	}
	var failures []error
	for _, id := range due {
		for more := true; more && ctx.Err() == nil; {
			var err error
			if more, err = service.sendBatch(ctx, id); err != nil {
				failures = append(failures, fmt.Errorf("send customer message %s: %w", id, err))
				break
			}
		}
	}
	return errors.Join(failures...)
}

// sendBatch gives one batch of customers the message and says whether there
// may be more. The customers and how far we got commit together, so a crash
// between batches neither repeats nor skips anyone. The row lock keeps a second
// server away.
func (service *Service) sendBatch(ctx context.Context, id uuid.UUID) (bool, error) {
	more := false
	err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var rows []newsRow
		if err := tx.Raw(`SELECT * FROM customer_news WHERE id = ? AND status IN ('SCHEDULED', 'SENDING') AND send_at <= ? FOR UPDATE SKIP LOCKED`, id, service.now()).Scan(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		row, now := rows[0], service.now()
		if !inHours(now) || now.After(row.SendAt.Add(lateBy)) {
			if err := finish(tx, &row, StatusMissed, now); err != nil {
				return err
			}
			return service.office.NewsMissed(tx, row.CPOID, row.ID, row.SentCount)
		}
		query := tx.Model(&models.Customer{}).Where("cpo_id = ? AND status = ?", row.CPOID, constants.CustomerStatusActive)
		if !row.AllCustomers {
			query = query.Where("user_group_id IN (SELECT user_group_id FROM customer_news_groups WHERE news_id = ? AND user_group_id IS NOT NULL)", row.ID)
		}
		if row.LastCustomerID != nil {
			query = query.Where("id > ?", *row.LastCustomerID)
		}
		var customers []uuid.UUID
		if err := query.Order("id").Limit(service.batch).Pluck("id", &customers).Error; err != nil {
			return err
		}
		for _, customerID := range customers {
			if err := service.publisher.Publish(tx, notify.Notice{Type: notify.CustomerNews, CPOID: row.CPOID, CustomerID: &customerID, ResourceID: row.ID.String(),
				Data: models.JSONB{"title": row.Title, "line": row.Line}}); err != nil {
				return err
			}
		}
		row.SentCount += len(customers)
		if len(customers) < service.batch {
			return finish(tx, &row, StatusSent, now)
		}
		more = true
		row.Status, row.LastCustomerID, row.UpdatedAt = StatusSending, &customers[len(customers)-1], now
		return tx.Save(&row).Error
	})
	return more && err == nil, err
}
