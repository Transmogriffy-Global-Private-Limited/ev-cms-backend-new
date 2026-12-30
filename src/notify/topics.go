package notify

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Topic groups messages that a person can silence together. A message whose
// kind has no topic always pops up. A silenced message is still saved in the
// person's list; only its pop-up is left out.
type Topic string

const (
	TopicChargeFinished  Topic = "charge_finished"
	TopicLowBalance      Topic = "low_balance"
	TopicNews            Topic = "news_offers"
	TopicDriverReminders Topic = "reminders"
	TopicDriverVan       Topic = "van_updates"
)

// TopicInfo is one switch in the Customer or Driver app.
type TopicInfo struct {
	Key         Topic
	Audience    Audience
	Name        string
	Description string
	// CPODecides: the CPO chooses whether people may switch it off. Without
	// it the switch is always the person's own.
	CPODecides bool
	// MaySwitchOff is the rule until the CPO changes it.
	MaySwitchOff bool
}

// topics is every switch, in screen order. A new one needs only a row here and
// the topic on its messages in the catalogue.
var topics = []TopicInfo{
	{TopicChargeFinished, AudienceCustomer, "Charge finished", "When your charge has ended.", true, true},
	{TopicLowBalance, AudienceCustomer, "Low wallet balance", "When your wallet balance is running low.", true, true},
	{TopicNews, AudienceCustomer, "News and offers", "Messages your charging company writes.", false, true},
	{TopicDriverReminders, AudienceDriver, "Reminders", "To enter your van's charge or turn location on.", true, false},
	{TopicDriverVan, AudienceDriver, "Van updates", "When the office gives you a van, takes it back or changes it.", true, false},
}

// Topics lists the switches of an audience, in screen order.
func Topics(audience Audience) []TopicInfo {
	result := []TopicInfo{}
	for _, topic := range topics {
		if topic.Audience == audience {
			result = append(result, topic)
		}
	}
	return result
}

// Rules says, for each topic of an audience, whether a CPO's people may switch
// it off.
func Rules(ctx context.Context, database *gorm.DB, cpoID uuid.UUID, audience Audience) (map[Topic]bool, error) {
	var rows []struct {
		Topic        Topic
		MaySwitchOff bool
	}
	if err := database.WithContext(ctx).Table("notification_topic_rules").Select("topic", "may_switch_off").
		Where("cpo_id = ?", cpoID).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load notification rules: %w", err)
	}
	saved := map[Topic]bool{}
	for _, row := range rows {
		saved[row.Topic] = row.MaySwitchOff
	}
	rules := map[Topic]bool{}
	for _, topic := range Topics(audience) {
		rules[topic.Key] = topic.MaySwitchOff
		if value, ok := saved[topic.Key]; ok && topic.CPODecides {
			rules[topic.Key] = value
		}
	}
	return rules, nil
}

// choiceTable is where an audience's own switches are kept.
func choiceTable(audience Audience) (table, person string) {
	if audience == AudienceDriver {
		return "driver_notification_choices", "driver_id"
	}
	return "customer_notification_choices", "customer_id"
}

// SwitchedOff lists the topics a person has switched off, whatever the CPO's
// rule says now.
func SwitchedOff(ctx context.Context, database *gorm.DB, audience Audience, cpoID, personID uuid.UUID) (map[Topic]bool, error) {
	table, person := choiceTable(audience)
	var keys []Topic
	if err := database.WithContext(ctx).Table(table).Where("cpo_id = ? AND "+person+" = ? AND NOT enabled", cpoID, personID).
		Pluck("topic", &keys).Error; err != nil {
		return nil, fmt.Errorf("load notification choices: %w", err)
	}
	off := map[Topic]bool{}
	for _, key := range keys {
		off[key] = true
	}
	return off, nil
}

// SaveChoice stores a person's own switch.
func SaveChoice(tx *gorm.DB, audience Audience, cpoID, personID uuid.UUID, topic Topic, enabled bool) error {
	table, person := choiceTable(audience)
	if err := tx.Exec(`INSERT INTO `+table+` (cpo_id, `+person+`, topic, enabled, updated_at) VALUES (?, ?, ?, ?, now())
        ON CONFLICT (cpo_id, `+person+`, topic) DO UPDATE SET enabled = EXCLUDED.enabled, updated_at = EXCLUDED.updated_at`,
		cpoID, personID, topic, enabled).Error; err != nil {
		return fmt.Errorf("save notification choice: %w", err)
	}
	return nil
}

// Muted is the one place that decides whether a pop-up is left out: the person
// switched the topic off and the CPO lets them.
func Muted(ctx context.Context, database *gorm.DB, audience Audience, cpoID, personID uuid.UUID) (map[Topic]bool, error) {
	muted, err := SwitchedOff(ctx, database, audience, cpoID, personID)
	if err != nil || len(muted) == 0 {
		return nil, err
	}
	rules, err := Rules(ctx, database, cpoID, audience)
	if err != nil {
		return nil, err
	}
	for topic := range muted {
		if !rules[topic] {
			delete(muted, topic)
		}
	}
	return muted, nil
}
