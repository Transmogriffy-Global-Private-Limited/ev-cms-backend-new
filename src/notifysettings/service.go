// Package notifysettings owns the notification settings: the switches a
// customer or Driver sees in the app, and the CPO's rule for each ("may people
// switch this off?"). Which topics exist and how a pop-up is decided live in
// src/notify.
package notifysettings

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const resourceSettings = "NOTIFICATION_SETTINGS"

// SwitchView is one switch on the app's settings screen. When CanChange is
// false the switch is shown on and greyed out, with LockedReason beside it.
type SwitchView struct {
	Topic        notify.Topic `json:"topic"`
	Name         string       `json:"name"`
	Description  string       `json:"description"`
	Enabled      bool         `json:"enabled"`
	CanChange    bool         `json:"can_change"`
	LockedReason *string      `json:"locked_reason"`
}

// SettingsView is the whole settings screen. AlwaysOn names what has no
// switch.
type SettingsView struct {
	Topics   []SwitchView `json:"topics"`
	AlwaysOn AlwaysOnView `json:"always_on"`
	Note     string       `json:"note"`
}

type AlwaysOnView struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// RuleView is one of the CPO's rules.
type RuleView struct {
	Topic        notify.Topic    `json:"topic"`
	Audience     notify.Audience `json:"audience"`
	Name         string          `json:"name"`
	Description  string          `json:"description"`
	MaySwitchOff bool            `json:"may_switch_off"`
	Default      bool            `json:"default"`
}

type RulesView struct {
	Rules []RuleView `json:"rules"`
}

const note = "A message you switch off is still saved in your messages. You just don't get a pop-up."

var alwaysOn = map[notify.Audience]AlwaysOnView{
	notify.AudienceCustomer: {"Always on", "Money, van bookings, your account, support replies, and a charge that didn't start or stopped by itself."},
	notify.AudienceDriver:   {"Always on", "Booking requests and changes, your shift, your account, and a van charger that goes offline."},
}

var lockedReason = "Set by your charging company"

func apiError(status int, code, message string) error {
	return &auth.APIError{Status: status, Code: code, Message: message}
}

var (
	errTopic  = apiError(http.StatusNotFound, "notification_topic_not_found", "This notification setting does not exist.")
	errLocked = apiError(http.StatusConflict, "notification_topic_locked", "Your charging company now requires this.")
)

type Service struct {
	database *gorm.DB
	events   *operationalrealtime.Service
	now      func() time.Time
}

func NewService(database *gorm.DB, events *operationalrealtime.Service) *Service {
	return &Service{database: database, events: events, now: func() time.Time { return time.Now().UTC() }}
}

// Settings answers the settings screen of one customer or Driver.
func (service *Service) Settings(ctx context.Context, audience notify.Audience, cpoID, personID uuid.UUID) (SettingsView, error) {
	rules, err := notify.Rules(ctx, service.database, cpoID, audience)
	if err != nil {
		return SettingsView{}, err
	}
	off, err := notify.SwitchedOff(ctx, service.database, audience, cpoID, personID)
	if err != nil {
		return SettingsView{}, err
	}
	view := SettingsView{Topics: []SwitchView{}, AlwaysOn: alwaysOn[audience], Note: note}
	for _, topic := range notify.Topics(audience) {
		row := SwitchView{Topic: topic.Key, Name: topic.Name, Description: topic.Description, CanChange: rules[topic.Key]}
		row.Enabled = !row.CanChange || !off[topic.Key]
		if !row.CanChange {
			row.LockedReason = &lockedReason
		}
		view.Topics = append(view.Topics, row)
	}
	return view, nil
}

// Switch saves one person's switch and tells that person's other open apps.
func (service *Service) Switch(ctx context.Context, audience notify.Audience, cpoID, personID uuid.UUID, topic notify.Topic, enabled bool) (SettingsView, error) {
	err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		rules, err := notify.Rules(ctx, tx, cpoID, audience)
		if err != nil {
			return err
		}
		allowed, known := rules[topic]
		if !known {
			return errTopic
		}
		if !allowed {
			return errLocked
		}
		if err := notify.SaveChoice(tx, audience, cpoID, personID, topic, enabled); err != nil {
			return err
		}
		event := operationalrealtime.Input{CPOID: cpoID, Type: operationalrealtime.EventNotificationSettings, ResourceType: resourceSettings, ResourceID: personID.String()}
		if audience == notify.AudienceDriver {
			event.DriverID = &personID
		} else {
			event.CustomerID = &personID
		}
		_, err = service.events.Emit(tx, event)
		return err
	})
	if err != nil {
		return SettingsView{}, err
	}
	return service.Settings(ctx, audience, cpoID, personID)
}

func (service *Service) authorize(ctx context.Context, principal auth.Principal, permission string) (uuid.UUID, error) {
	denied := apiError(http.StatusForbidden, "cpo_permission_denied", "You do not have permission for notification settings.")
	if principal.Scope != constants.AuthScopeCPO || principal.CPOID == nil {
		return uuid.Nil, denied
	}
	_, allowed, err := auth.EvaluateCPOPermission(ctx, service.database.WithContext(ctx), principal, permission)
	if err != nil {
		return uuid.Nil, auth.CPOAuthorizationError(err)
	}
	if !allowed {
		return uuid.Nil, denied
	}
	return *principal.CPOID, nil
}

// Rules lists the CPO's rules (settings.read).
func (service *Service) Rules(ctx context.Context, principal auth.Principal) (RulesView, error) {
	cpoID, err := service.authorize(ctx, principal, cpopermissions.SettingsRead)
	if err != nil {
		return RulesView{}, err
	}
	return service.rules(ctx, cpoID)
}

func (service *Service) rules(ctx context.Context, cpoID uuid.UUID) (RulesView, error) {
	view := RulesView{Rules: []RuleView{}}
	for _, audience := range []notify.Audience{notify.AudienceCustomer, notify.AudienceDriver} {
		rules, err := notify.Rules(ctx, service.database, cpoID, audience)
		if err != nil {
			return RulesView{}, err
		}
		for _, topic := range notify.Topics(audience) {
			if topic.CPODecides {
				view.Rules = append(view.Rules, RuleView{Topic: topic.Key, Audience: audience, Name: topic.Name, Description: topic.Description,
					MaySwitchOff: rules[topic.Key], Default: topic.MaySwitchOff})
			}
		}
	}
	return view, nil
}

// SetRule changes one rule (settings.manage). It counts for the next message,
// and every open Customer and Driver app of the CPO is told to read its
// settings again. A save that changes nothing does nothing.
func (service *Service) SetRule(ctx context.Context, principal auth.Principal, topic notify.Topic, maySwitchOff bool) (RulesView, error) {
	cpoID, err := service.authorize(ctx, principal, cpopermissions.SettingsManage)
	if err != nil {
		return RulesView{}, err
	}
	var info *notify.TopicInfo
	for _, audience := range []notify.Audience{notify.AudienceCustomer, notify.AudienceDriver} {
		for _, candidate := range notify.Topics(audience) {
			if candidate.Key == topic && candidate.CPODecides {
				info = &candidate
			}
		}
	}
	if info == nil {
		return RulesView{}, errTopic
	}
	err = service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// The CPO's row is the lock, so two saves can't both log a change.
		if err := tx.Exec(`SELECT 1 FROM cpos WHERE id = ? FOR NO KEY UPDATE`, cpoID).Error; err != nil {
			return fmt.Errorf("lock notification rules: %w", err)
		}
		before, err := notify.Rules(ctx, tx, cpoID, info.Audience)
		if err != nil {
			return err
		}
		if before[topic] == maySwitchOff {
			return nil
		}
		now := service.now()
		if err := tx.Exec(`INSERT INTO notification_topic_rules (cpo_id, topic, may_switch_off, updated_by_user_id, updated_at) VALUES (?, ?, ?, ?, ?)
            ON CONFLICT (cpo_id, topic) DO UPDATE SET may_switch_off = EXCLUDED.may_switch_off, updated_by_user_id = EXCLUDED.updated_by_user_id, updated_at = EXCLUDED.updated_at`,
			cpoID, topic, maySwitchOff, principal.UserID, now).Error; err != nil {
			return fmt.Errorf("save notification rule: %w", err)
		}
		if err := tx.Create(&models.AuditLog{ID: uuid.New(), CPOID: &cpoID, UserID: &principal.UserID, Action: "CPO_NOTIFICATION_RULE_UPDATED",
			Entity: "CPO", EntityID: &cpoID, Details: models.JSONB{"topic": info.Name, "audience": string(info.Audience), "may_switch_off": maySwitchOff}, CreatedAt: now}).Error; err != nil {
			return fmt.Errorf("audit notification rule: %w", err)
		}
		_, err = service.events.Emit(tx, operationalrealtime.Input{CPOID: cpoID, Type: operationalrealtime.EventNotificationSettings,
			ResourceType: resourceSettings, ResourceID: cpoID.String()})
		return err
	})
	if err != nil {
		return RulesView{}, err
	}
	return service.rules(ctx, cpoID)
}
