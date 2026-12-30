package notifysettings

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/inbox"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport/tenantfixture"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

var bg = context.Background()

var must = tenantfixture.Must

type tenant struct {
	cpoID, customerID, driverID uuid.UUID
	admin, viewer               auth.Principal
}

func newTenant(t *testing.T, database *gorm.DB) tenant {
	t.Helper()
	one := tenantfixture.New(t, database)
	return tenant{cpoID: one.CPOID, customerID: one.Customer(t), driverID: one.Driver(t), admin: one.Staff(t, constants.CPORoleAdmin), viewer: one.Staff(t, constants.CPORoleViewer)}
}

func code(err error) string {
	var known *auth.APIError
	if errors.As(err, &known) {
		return known.Code
	}
	return ""
}

func show(view SettingsView) string {
	words := []string{}
	for _, row := range view.Topics {
		word := string(row.Topic)
		if row.Enabled {
			word += " on"
		} else {
			word += " off"
		}
		if !row.CanChange {
			word += " locked"
		}
		words = append(words, word)
	}
	return strings.Join(words, ", ")
}

// The CPO's rule wins, a person's own switch is kept under it, and open apps of
// that CPO are told at once.
func TestRulesAndSwitchesWithPostgreSQL(t *testing.T) {
	database := tenantfixture.OpenDatabase(t)
	one, other := newTenant(t, database), newTenant(t, database)
	events := operationalrealtime.New(database, config.Platform{EventRetention: time.Hour})
	service := NewService(database, events)
	customer, driver := notify.AudienceCustomer, notify.AudienceDriver
	screen := func(who tenant, audience notify.Audience) string {
		id := who.customerID
		if audience == driver {
			id = who.driverID
		}
		view, err := service.Settings(bg, audience, who.cpoID, id)
		must(t, err)
		return show(view)
	}
	equal := func(what, got, want string) {
		t.Helper()
		if got != want {
			t.Fatalf("%s = %q, want %q", what, got, want)
		}
	}
	equal("customer defaults", screen(one, customer), "charge_finished on, low_balance on, news_offers on")
	equal("Driver defaults", screen(one, driver), "reminders on locked, van_updates on locked")

	// The customer switches one off; it silences only that topic.
	_, err := service.Switch(bg, customer, one.cpoID, one.customerID, notify.TopicChargeFinished, false)
	must(t, err)
	muted, err := notify.Muted(bg, database, customer, one.cpoID, one.customerID)
	must(t, err)
	if len(muted) != 1 || !muted[notify.TopicChargeFinished] {
		t.Fatalf("muted = %v", muted)
	}

	// The CPO requires it: on and locked, whatever the customer chose.
	_, err = service.SetRule(bg, one.admin, notify.TopicChargeFinished, false)
	must(t, err)
	equal("required", screen(one, customer), "charge_finished on locked, low_balance on, news_offers on")
	muted, err = notify.Muted(bg, database, customer, one.cpoID, one.customerID)
	must(t, err)
	if len(muted) != 0 {
		t.Fatalf("muted under a required topic = %v", muted)
	}
	_, err = service.Switch(bg, customer, one.cpoID, one.customerID, notify.TopicChargeFinished, false)
	equal("switch while locked", code(err), "notification_topic_locked")

	// Allowed again: the customer's old choice is back.
	_, err = service.SetRule(bg, one.admin, notify.TopicChargeFinished, true)
	must(t, err)
	equal("allowed again", screen(one, customer), "charge_finished off, low_balance on, news_offers on")

	// Drivers once the CPO lets them.
	_, err = service.Switch(bg, driver, one.cpoID, one.driverID, notify.TopicDriverVan, false)
	equal("Driver before", code(err), "notification_topic_locked")
	_, err = service.SetRule(bg, one.admin, notify.TopicDriverVan, true)
	must(t, err)
	_, err = service.Switch(bg, driver, one.cpoID, one.driverID, notify.TopicDriverVan, false)
	must(t, err)
	equal("Driver after", screen(one, driver), "reminders on locked, van_updates off")

	// Guards: wrong audience, unknown topic, a topic the CPO doesn't decide,
	// staff without the permission.
	_, err = service.Switch(bg, customer, one.cpoID, one.customerID, notify.TopicDriverVan, false)
	equal("other audience", code(err), "notification_topic_not_found")
	_, err = service.SetRule(bg, one.admin, notify.TopicNews, false)
	equal("news rule", code(err), "notification_topic_not_found")
	_, err = service.SetRule(bg, one.viewer, notify.TopicLowBalance, false)
	equal("viewer", code(err), "cpo_permission_denied")
	rules, err := service.Rules(bg, one.viewer)
	must(t, err)
	if len(rules.Rules) != 4 {
		t.Fatalf("rules = %+v", rules)
	}

	// Saving the same rule again changes and logs nothing.
	_, err = service.SetRule(bg, one.admin, notify.TopicDriverVan, true)
	must(t, err)
	var logged int64
	must(t, database.Model(&models.AuditLog{}).Where("cpo_id = ? AND action = 'CPO_NOTIFICATION_RULE_UPDATED'", one.cpoID).Count(&logged).Error)
	if logged != 3 {
		t.Fatalf("logged = %d", logged)
	}

	// Feeds: three rule changes reach every app of this CPO, a person's own
	// switch only that person, and nothing reaches the other CPO.
	count := func(page operationalrealtime.Page, err error) int {
		must(t, err)
		found := 0
		for _, event := range page.Events {
			if event.EventType == operationalrealtime.EventNotificationSettings {
				found++
			}
		}
		return found
	}
	if got := []int{
		count(events.ListCustomer(bg, one.cpoID, one.customerID, 0, 100)),
		count(events.ListDriver(bg, one.cpoID, one.driverID, 0, 100, notify.DriverTypes())),
		count(events.ListCustomer(bg, other.cpoID, other.customerID, 0, 100)),
		count(events.ListDriver(bg, other.cpoID, other.driverID, 0, 100, notify.DriverTypes())),
	}; !slices.Equal(got, []int{4, 4, 0, 0}) {
		t.Fatalf("settings events = %v", got)
	}
	equal("other CPO", screen(other, customer), "charge_finished on, low_balance on, news_offers on")
}

// A Driver message with a title and line is saved in that Driver's list even
// when its pop-up is silenced.
func TestDriverMessagesAreSavedWithPostgreSQL(t *testing.T) {
	database := tenantfixture.OpenDatabase(t)
	one, other := newTenant(t, database), newTenant(t, database)
	events := operationalrealtime.New(database, config.Platform{EventRetention: time.Hour})
	publisher := notify.New(events).WithInbox(inbox.NewWriter(events))
	must(t, notify.SaveChoice(database, notify.AudienceDriver, one.cpoID, one.driverID, notify.TopicDriverVan, false))
	for _, kind := range []string{notify.DriverUnitAssigned, notify.DriverModeSwitchChanged} {
		must(t, database.Transaction(func(tx *gorm.DB) error {
			return publisher.Publish(tx, notify.Notice{Type: kind, CPOID: one.cpoID, DriverID: &one.driverID, ResourceID: "x"})
		}))
	}
	var rows []struct{ MessageType, Title string }
	must(t, database.Table("driver_inbox_messages").Where("cpo_id = ? AND driver_id = ?", one.cpoID, one.driverID).Find(&rows).Error)
	if len(rows) != 1 || rows[0].MessageType != notify.DriverUnitAssigned || rows[0].Title != "Van assigned" {
		t.Fatalf("saved = %+v", rows)
	}
	page, err := events.ListDriver(bg, one.cpoID, one.driverID, 0, 100, notify.DriverTypes())
	must(t, err)
	if len(page.Events) != 3 || page.Events[1].EventType != notify.EventDriverMessage {
		t.Fatalf("feed = %+v", page.Events)
	}
	// Another tenant's Driver can't be written under this CPO.
	if err := database.Transaction(func(tx *gorm.DB) error {
		return inbox.NewWriter(nil).SaveDriverInbox(tx, notify.DriverMessage{CPOID: one.cpoID, DriverID: other.driverID, Type: "x", Title: "t", Body: "b", ResourceType: "R", ResourceID: "1"})
	}); err == nil {
		t.Fatal("saved a message across tenants")
	}
}
