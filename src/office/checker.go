package office

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpoanalytics"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/workerobs"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	// WorkerName is the office worker in the platform worker list.
	WorkerName = "office-notifications"
	// WorkerEvery is how often it delivers; it checks for problems every
	// checkEvery.
	WorkerEvery = 15 * time.Second
	checkEvery  = time.Minute

	// sameProblemFor: a problem that comes back this soon after it closed is
	// still the same problem, so nobody is told twice.
	sameProblemFor = time.Hour
	keepClosedFor  = 24 * time.Hour
	// summaryHour is when the daily summary goes out (Indian time).
	summaryHour = 9
	namesInLine = 20
)

var india = time.FixedZone("IST", 5*3600+1800)

// urgent says which problems are told at once, and under which topic. Every
// other kind waits for the daily summary.
var urgent = map[string]Topic{
	"CHARGER_OFFLINE":        TopicChargers,
	"CONNECTOR_FAULTED":      TopicChargers,
	"CHARGER_SWITCHING":      TopicChargers,
	"REPEATED_FAILED_STARTS": TopicChargers,
	"BILL_WAITING":           TopicBilling,
	"PAPER_NOT_MADE":         TopicBilling,
	"PAPER_FILE_FAILED":      TopicBilling,
	"START_NOT_CONFIRMED":    TopicBilling,
	"DISPUTE_WAITING":        TopicSupport,
}

// tellAfter holds a kind back while it is likely to solve itself: a failed
// bill is tried again every minute, and its own advice is to wait an hour.
var tellAfter = map[string]time.Duration{"BILL_WAITING": time.Hour}

// Run checks and delivers until ctx ends.
func (service *Service) Run(ctx context.Context, observer workerobs.Observer, instanceKey string) {
	ticker := time.NewTicker(WorkerEvery)
	defer ticker.Stop()
	var checked time.Time
	for {
		if observer != nil {
			_ = observer.Heartbeat(ctx, WorkerName, instanceKey)
		}
		if time.Since(checked) >= checkEvery {
			checked = time.Now()
			if err := service.CheckAll(ctx); err != nil && ctx.Err() == nil {
				log.Printf("office check: %v", err)
			}
		}
		if err := service.DeliverAll(ctx); err != nil && ctx.Err() == nil {
			log.Printf("office delivery: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// CheckAll looks at every active CPO. One that fails never stops the others.
func (service *Service) CheckAll(ctx context.Context) error {
	var ids []uuid.UUID
	if err := service.database.WithContext(ctx).Model(&models.CPO{}).Where("status = ?", constants.CPOStatusActive).Order("id").Pluck("id", &ids).Error; err != nil {
		return fmt.Errorf("list CPOs to check: %w", err)
	}
	var failures []error
	for _, id := range ids {
		if err := service.Check(ctx, id); err != nil {
			failures = append(failures, fmt.Errorf("check CPO %s: %w", id, err))
		}
	}
	return errors.Join(failures...)
}

type checkRow struct {
	CPOID          uuid.UUID `gorm:"column:cpo_id;primaryKey"`
	FirstCheckedAt time.Time
	LastSummaryOn  time.Time `gorm:"type:date"`
}

func (checkRow) TableName() string { return "office_checks" }

type problemRow struct {
	CPOID      uuid.UUID `gorm:"column:cpo_id;primaryKey"`
	ProblemKey string    `gorm:"primaryKey"`
	MessageID  *uuid.UUID
	OpenedAt   time.Time
	ClosedAt   *time.Time
}

func (problemRow) TableName() string { return "office_problems" }

// day is the Indian calendar day of a moment, as a date.
func day(at time.Time) time.Time {
	year, month, date := at.In(india).Date()
	return time.Date(year, month, date, 0, 0, 0, 0, time.UTC)
}

// Check compares the problems open now with those seen before: a new one gets
// a bell entry (one for all new problems of a kind), one that is gone closes,
// and an entry whose problems are all gone is solved. The first check of a CPO
// only remembers what is already open.
func (service *Service) Check(ctx context.Context, cpoID uuid.UUID) error {
	return service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := service.now()
		// The first summary comes on the next morning.
		started := day(now)
		if now.In(india).Hour() < summaryHour {
			started = started.AddDate(0, 0, -1)
		}
		first := tx.Exec(`INSERT INTO office_checks (cpo_id, first_checked_at, last_summary_on) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, cpoID, now, started)
		if first.Error != nil {
			return fmt.Errorf("start office check: %w", first.Error)
		}
		var locked []checkRow
		if err := tx.Raw(`SELECT * FROM office_checks WHERE cpo_id = ? FOR UPDATE SKIP LOCKED`, cpoID).Scan(&locked).Error; err != nil {
			return fmt.Errorf("lock office check: %w", err)
		}
		if len(locked) == 0 {
			return nil // another server is on it
		}
		open, err := cpoanalytics.OpenProblems(tx, cpoID, now)
		if err != nil {
			return err
		}
		if err := service.compare(tx, cpoID, open, first.RowsAffected == 1, now); err != nil {
			return err
		}
		return service.summarize(tx, locked[0], open, now)
	})
}

func problemKey(kind string, item cpoanalytics.ProblemItem) string {
	// The name tells two connectors of one charger, or two papers of one
	// charge, apart.
	return cut(kind+":"+item.ID.String()+":"+item.Name, 300)
}

func (service *Service) compare(tx *gorm.DB, cpoID uuid.UUID, open []cpoanalytics.Problem, silent bool, now time.Time) error {
	var rows []problemRow
	if err := tx.Where("cpo_id = ?", cpoID).Find(&rows).Error; err != nil {
		return fmt.Errorf("load seen problems: %w", err)
	}
	seen := map[string]problemRow{}
	for _, row := range rows {
		seen[row.ProblemKey] = row
	}
	current := map[string]bool{}
	reopened := []string{}
	for _, problem := range open {
		topic, tell := urgent[problem.Kind]
		if !tell {
			continue
		}
		fresh := []cpoanalytics.ProblemItem{}
		for _, item := range problem.Items {
			if item.Since != nil && now.Sub(*item.Since) < tellAfter[problem.Kind] {
				continue
			}
			key := problemKey(problem.Kind, item)
			if current[key] {
				continue
			}
			current[key] = true
			row, known := seen[key]
			switch {
			case known && row.ClosedAt == nil:
			case known && now.Sub(*row.ClosedAt) < sameProblemFor:
				reopened = append(reopened, key)
			default:
				fresh = append(fresh, item)
			}
		}
		if len(fresh) == 0 {
			continue
		}
		var messageID *uuid.UUID
		if !silent {
			message, err := linked(tx, problemMessage(cpoID, topic, problem, fresh))
			if err != nil {
				return err
			}
			id, err := service.save(tx, message)
			if err != nil {
				return err
			}
			messageID = &id
		}
		for _, item := range fresh {
			if err := tx.Exec(`INSERT INTO office_problems (cpo_id, problem_key, message_id, opened_at) VALUES (?, ?, ?, ?)
                ON CONFLICT (cpo_id, problem_key) DO UPDATE SET message_id = EXCLUDED.message_id, opened_at = EXCLUDED.opened_at, closed_at = NULL`,
				cpoID, problemKey(problem.Kind, item), messageID, now).Error; err != nil {
				return fmt.Errorf("remember problem: %w", err)
			}
		}
	}
	closed := []string{}
	for key, row := range seen {
		if row.ClosedAt == nil && !current[key] {
			closed = append(closed, key)
		}
	}
	return service.settle(tx, cpoID, reopened, closed, now)
}

// settle stores which problems came back and which are gone, and keeps the
// solved mark of their bell entries right.
func (service *Service) settle(tx *gorm.DB, cpoID uuid.UUID, reopened, closed []string, now time.Time) error {
	if len(reopened) > 0 {
		if err := tx.Model(&problemRow{}).Where("cpo_id = ? AND problem_key IN ?", cpoID, reopened).Update("closed_at", nil).Error; err != nil {
			return fmt.Errorf("reopen problems: %w", err)
		}
	}
	if len(closed) > 0 {
		if err := tx.Model(&problemRow{}).Where("cpo_id = ? AND problem_key IN ?", cpoID, closed).Update("closed_at", now).Error; err != nil {
			return fmt.Errorf("close problems: %w", err)
		}
	}
	if changed := slices.Concat(reopened, closed); len(changed) > 0 {
		var messages []struct {
			ID    uuid.UUID
			Topic Topic
		}
		if err := tx.Raw(`UPDATE office_messages m SET solved_at = CASE WHEN p.open THEN NULL ELSE CAST(@now AS timestamptz) END
            FROM (SELECT message_id, bool_or(closed_at IS NULL) AS open FROM office_problems WHERE cpo_id = @cpo AND message_id IN
                (SELECT message_id FROM office_problems WHERE cpo_id = @cpo AND problem_key IN @keys) GROUP BY 1) p
            WHERE m.id = p.message_id AND (m.solved_at IS NULL) <> p.open RETURNING m.id, m.topic`,
			map[string]any{"now": now, "cpo": cpoID, "keys": changed}).Scan(&messages).Error; err != nil {
			return fmt.Errorf("solve office messages: %w", err)
		}
		for _, message := range messages {
			if err := service.announce(tx, cpoID, message.ID, message.Topic); err != nil {
				return err
			}
		}
	}
	// An entry counts all its problems until it is solved, so a closed problem
	// is forgotten only when its entry is.
	if err := tx.Exec(`DELETE FROM office_problems p WHERE p.cpo_id = ? AND p.closed_at < ?
        AND NOT EXISTS (SELECT 1 FROM office_messages m WHERE m.id = p.message_id AND m.solved_at IS NULL)`, cpoID, now.Add(-keepClosedFor)).Error; err != nil {
		return fmt.Errorf("forget old problems: %w", err)
	}
	return nil
}

// linked gives a message about one charger the public ID its page opens with.
func linked(tx *gorm.DB, message Message) (Message, error) {
	if message.ResourceType != "CHARGER" {
		return message, nil
	}
	var publicID string
	if err := tx.Raw(`SELECT charger_id FROM chargers WHERE cpo_id = ? AND id = ?`, message.CPOID, message.ResourceID).Row().Scan(&publicID); err != nil {
		return message, fmt.Errorf("load public charger id: %w", err)
	}
	message.ResourceID = publicID
	return message, nil
}

// problemMessage words one bell entry for the new problems of a kind.
func problemMessage(cpoID uuid.UUID, topic Topic, problem cpoanalytics.Problem, items []cpoanalytics.ProblemItem) Message {
	message := Message{CPOID: cpoID, Topic: topic, Kind: problem.Kind, Title: problem.Title, NextStep: problem.NextStep, ResourceType: "ATTENTION", ResourceID: problem.Kind}
	if len(items) == 1 {
		message.ResourceType, message.ResourceID = items[0].EntityType, items[0].ID.String()
	}
	if topic == TopicSupport {
		// Its items are named by a reason code, which says nothing here.
		message.Line = count(len(items), "dispute is", "disputes are") + " waiting for a reply."
		return message
	}
	names := []string{}
	for _, item := range items {
		if name := strings.TrimSpace(item.Name); name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	more := ""
	if len(names) > namesInLine {
		more = fmt.Sprintf(" and %d more", len(names)-namesInLine)
		names = names[:namesInLine]
	}
	message.Line = strings.Join(names, ", ") + more
	if len(items) > 1 {
		message.Line = fmt.Sprintf("%d: %s", len(items), message.Line)
	}
	if len(names) == 0 {
		message.Line = fmt.Sprintf("%d now.", len(items))
	}
	return message
}

func count(number int, one, many string) string {
	if number == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", number, many)
}

// summarize writes the daily summary once a day, from 9 AM, when anything is
// open.
func (service *Service) summarize(tx *gorm.DB, state checkRow, open []cpoanalytics.Problem, now time.Time) error {
	today := day(now)
	if now.In(india).Hour() < summaryHour || !state.LastSummaryOn.Before(today) {
		return nil
	}
	if err := tx.Model(&checkRow{}).Where("cpo_id = ?", state.CPOID).Update("last_summary_on", today).Error; err != nil {
		return fmt.Errorf("note daily summary: %w", err)
	}
	items := []cmsmail.NotificationItem{}
	for _, problem := range open {
		items = append(items, cmsmail.NotificationItem{Title: fmt.Sprintf("%s: %d", problem.Title, len(problem.Items)), NextStep: problem.NextStep})
	}
	if len(items) == 0 {
		return nil
	}
	return service.Tell(tx, Message{CPOID: state.CPOID, Topic: TopicSummary, Kind: "DAILY_SUMMARY", Title: "Daily summary",
		Line: count(len(items), "thing needs", "things need") + " a look today.", Items: items, ResourceType: "ATTENTION", ResourceID: "ALL"})
}
