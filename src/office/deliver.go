package office

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"sync"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	// mailEvery: after an email, further messages of the topic wait this long
	// and then share the next one.
	mailEvery = 10 * time.Minute
	popupLine = 150
	// tooOld: after a long stop a message is only kept in the bell list.
	tooOld = 24 * time.Hour
)

// person is a staff member who may be told.
type person struct {
	models.CPOMembership
	Email, FullName string
	allowed         []string
	choices         map[Topic]choiceRow
}

// DeliverAll sends what waits, CPO by CPO.
func (service *Service) DeliverAll(ctx context.Context) error {
	var ids []uuid.UUID
	if err := service.database.WithContext(ctx).Raw(`SELECT DISTINCT cpo_id FROM office_messages
        WHERE (deliver_mail AND mailed_at IS NULL) OR (deliver_popup AND popped_at IS NULL)`).Scan(&ids).Error; err != nil {
		return fmt.Errorf("list waiting office messages: %w", err)
	}
	var failures []error
	for _, id := range ids {
		if err := service.Deliver(ctx, id); err != nil {
			failures = append(failures, fmt.Errorf("deliver to CPO %s: %w", id, err))
		}
	}
	return errors.Join(failures...)
}

type popFor struct {
	userID uuid.UUID
	popup  Popup
}

// Deliver queues the emails of one CPO and marks its messages in one
// transaction, so an email is queued exactly once. Pop-ups go out after it: a
// crash in between loses the pop-up, never the bell entry or the email.
func (service *Service) Deliver(ctx context.Context, cpoID uuid.UUID) error {
	var pops []popFor
	err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		pops = nil
		now := service.now()
		var rows []messageRow
		if err := tx.Raw(`SELECT * FROM office_messages WHERE cpo_id = ? AND ((deliver_mail AND mailed_at IS NULL) OR (deliver_popup AND popped_at IS NULL))
            ORDER BY created_at, id FOR UPDATE SKIP LOCKED`, cpoID).Scan(&rows).Error; err != nil {
			return fmt.Errorf("lock waiting office messages: %w", err)
		}
		if len(rows) == 0 {
			return nil
		}
		people, err := loadPeople(ctx, tx, cpoID)
		if err != nil {
			return err
		}
		for _, topic := range topics {
			mails, popups, dropped := []messageRow{}, []messageRow{}, []uuid.UUID{}
			for _, row := range rows {
				if row.Topic != topic.key {
					continue
				}
				if row.SolvedAt != nil || now.Sub(row.CreatedAt) > tooOld {
					dropped = append(dropped, row.ID)
					continue
				}
				if row.DeliverMail && row.MailedAt == nil {
					mails = append(mails, row)
				}
				if row.DeliverPopup && row.PoppedAt == nil {
					popups = append(popups, row)
				}
			}
			if len(dropped) > 0 {
				if err := tx.Exec(`UPDATE office_messages SET deliver_mail = deliver_mail AND mailed_at IS NOT NULL, deliver_popup = deliver_popup AND popped_at IS NOT NULL WHERE id IN ?`, dropped).Error; err != nil {
					return fmt.Errorf("drop solved office messages: %w", err)
				}
			}
			if len(popups) > 0 {
				popup := popupOf(topic, popups)
				for _, who := range popupPeople(people, topic) {
					pops = append(pops, popFor{who.UserID, popup})
				}
				if err := mark(tx, "popped_at", popups, now); err != nil {
					return err
				}
			}
			if len(mails) == 0 {
				continue
			}
			var recent bool
			if err := tx.Raw(`SELECT EXISTS (SELECT 1 FROM office_messages WHERE cpo_id = ? AND topic = ? AND mailed_at > ?)`, cpoID, topic.key, now.Add(-mailEvery)).Scan(&recent).Error; err != nil {
				return fmt.Errorf("load last office mail: %w", err)
			}
			if recent {
				continue
			}
			if service.outbox != nil {
				payload := mailOf(topic, mails)
				for _, who := range mailPeople(people, topic) {
					payload.RecipientName = who.FullName
					userID := who.UserID
					if err := service.outbox.EnqueueMessageWithContext(tx, who.Email, cmsmail.NotificationTemplate, payload, cmsmail.MessageContext{CPOID: &cpoID, UserID: &userID}); err != nil {
						return err
					}
				}
			}
			if err := mark(tx, "mailed_at", mails, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if service.popper != nil {
		// Together: one push service that hangs must not hold up the rest.
		var group sync.WaitGroup
		for _, pop := range pops {
			group.Go(func() {
				if err := service.popper.Pop(ctx, cpoID, pop.userID, pop.popup); err != nil && ctx.Err() == nil {
					log.Printf("office pop-up: %v", err)
				}
			})
		}
		group.Wait()
	}
	return nil
}

func mark(tx *gorm.DB, column string, rows []messageRow, now time.Time) error {
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	if err := tx.Model(&messageRow{}).Where("id IN ?", ids).Update(column, now).Error; err != nil {
		return fmt.Errorf("mark office messages delivered: %w", err)
	}
	return nil
}

// loadPeople loads the active staff with what each may see and has chosen.
func loadPeople(ctx context.Context, tx *gorm.DB, cpoID uuid.UUID) ([]person, error) {
	var people []person
	if err := tx.Table("cpo_memberships").Select("cpo_memberships.*, users.email, users.full_name").Joins("JOIN users ON users.id = cpo_memberships.user_id").
		Where("cpo_memberships.cpo_id = ? AND cpo_memberships.status = ? AND users.is_active", cpoID, constants.MembershipStatusActive).
		Order("users.email").Scan(&people).Error; err != nil {
		return nil, fmt.Errorf("load office staff: %w", err)
	}
	var choices []choiceRow
	if err := tx.Where("cpo_id = ?", cpoID).Find(&choices).Error; err != nil {
		return nil, fmt.Errorf("load staff notification choices: %w", err)
	}
	for index := range people {
		who := &people[index]
		access, err := auth.EvaluateCPOAccess(ctx, tx, auth.Principal{UserID: who.UserID, Scope: constants.AuthScopeCPO, CPOID: &cpoID})
		if err != nil {
			return nil, err
		}
		who.allowed, who.choices = access.Effective, map[Topic]choiceRow{}
		for _, choice := range choices {
			if choice.UserID == who.UserID {
				who.choices[choice.Topic] = choice
			}
		}
	}
	return people, nil
}

func (who person) wants(topic topicInfo, pick func(choiceRow) bool) bool {
	if !slices.Contains(who.allowed, topic.permission) {
		return false
	}
	boss := isBoss(who.CPOMembership)
	if choice, saved := who.choices[topic.key]; saved && !topic.always {
		return pick(choice)
	}
	return boss
}

func popupPeople(people []person, topic topicInfo) []person {
	return slices.DeleteFunc(slices.Clone(people), func(who person) bool {
		return !who.wants(topic, func(choice choiceRow) bool { return choice.Popup })
	})
}

// mailPeople: whoever ticked Email. When nobody did, owners and admins still
// get it, so a problem never goes unseen. The daily summary is only a
// convenience and can be off for all.
func mailPeople(people []person, topic topicInfo) []person {
	chosen := slices.DeleteFunc(slices.Clone(people), func(who person) bool {
		return !who.wants(topic, func(choice choiceRow) bool { return choice.Email })
	})
	if len(chosen) > 0 || topic.key == TopicSummary {
		return chosen
	}
	return slices.DeleteFunc(slices.Clone(people), func(who person) bool { return !isBoss(who.CPOMembership) })
}

func popupOf(topic topicInfo, rows []messageRow) Popup {
	if len(rows) == 1 {
		row := rows[0]
		return Popup{Title: row.Title, Line: cut(row.Line, popupLine), Topic: topic.key, MessageID: row.ID.String(), ResourceType: row.ResourceType, ResourceID: row.ResourceID}
	}
	return Popup{Title: fmt.Sprintf("%s: %d new", topic.name, len(rows)), Line: "Open the portal to see them.", Topic: topic.key}
}

func mailOf(topic topicInfo, rows []messageRow) cmsmail.MessagePayload {
	if len(rows) == 1 {
		row := rows[0]
		return cmsmail.MessagePayload{Title: row.Title, Line: row.Line, NextStep: row.NextStep, Items: row.items(), ActionURL: row.ActionURL}
	}
	payload := cmsmail.MessagePayload{Title: fmt.Sprintf("%s: %d new", topic.name, len(rows)), Line: "These came in within a few minutes."}
	for _, row := range rows {
		payload.Items = append(payload.Items, cmsmail.NotificationItem{Title: row.Title, Line: row.Line, NextStep: row.NextStep})
	}
	return payload
}
