package office

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport/tenantfixture"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

var ctx = context.Background()

type popped struct {
	user  uuid.UUID
	popup Popup
}

type screen struct {
	mutex sync.Mutex
	shown []popped
}

func (screen *screen) Pop(_ context.Context, _, userID uuid.UUID, popup Popup) error {
	screen.mutex.Lock()
	defer screen.mutex.Unlock()
	screen.shown = append(screen.shown, popped{userID, popup})
	return nil
}

type rig struct {
	*testing.T
	database *gorm.DB
	service  *Service
	screen   *screen
	tenant   tenantfixture.Tenant
	now      time.Time
	hub      uuid.UUID
}

// newRig starts at 11 AM Indian time tomorrow, after everyone has joined.
func newRig(t *testing.T) *rig {
	database := tenantfixture.OpenDatabase(t)
	box, err := security.NewSecretBox("test", []byte(strings.Repeat("k", 32)))
	tenantfixture.Must(t, err)
	r := &rig{T: t, database: database, screen: &screen{}, tenant: tenantfixture.New(t, database), now: day(time.Now()).Add(29*time.Hour + 30*time.Minute), hub: uuid.New()}
	r.service = NewService(database, operationalrealtime.New(database, config.Platform{EventRetention: time.Hour}), cmsmail.NewOutbox(box), r.screen)
	r.service.now = func() time.Time { return r.now }
	r.exec(`INSERT INTO hubs (id, cpo_id, name, address, latitude, longitude, state) VALUES (?, ?, 'Hub', '1 Test Road', 22.5, 88.3, 'West Bengal')`, r.hub, r.tenant.CPOID)
	return r
}

func (r *rig) exec(sql string, arguments ...any) {
	r.Helper()
	tenantfixture.Must(r.T, r.database.Exec(sql, arguments...).Error)
}

func (r *rig) charger(name string) uuid.UUID {
	r.Helper()
	id := uuid.New()
	r.exec(`INSERT INTO chargers (id, cpo_id, hub_id, charger_id, ocpp_identity, status, charger_name, deployment_mode, max_power_kw) VALUES (?, ?, ?, ?, ?, 'ACTIVE', ?, 'FIXED', 60)`,
		id, r.tenant.CPOID, r.hub, testsupport.ChargerPublicID(), id.String(), name)
	r.exec(`INSERT INTO hal_charger_runtime (cms_charger_id, cpo_id, connection_state, connection_generation, connection_sequence, observed_at) VALUES (?, ?, 'ONLINE', 1, 1, ?)`, id, r.tenant.CPOID, r.now)
	return id
}

// offline since long enough to count, or back online.
func (r *rig) set(state string, chargers ...uuid.UUID) {
	r.Helper()
	r.exec(`UPDATE hal_charger_runtime SET connection_state = ?, observed_at = ? WHERE cms_charger_id IN ?`, state, r.now.Add(-time.Hour), chargers)
}

// round moves the clock, checks and delivers.
func (r *rig) round(later time.Duration) {
	r.Helper()
	r.now = r.now.Add(later)
	tenantfixture.Must(r.T, r.service.Check(ctx, r.tenant.CPOID))
	tenantfixture.Must(r.T, r.service.Deliver(ctx, r.tenant.CPOID))
}

func (r *rig) mails(who auth.Principal) (count int64) {
	r.Helper()
	tenantfixture.Must(r.T, r.database.Table("mail_outbox").Where("user_id = ? AND template = ?", who.UserID, cmsmail.NotificationTemplate).Count(&count).Error)
	return count
}

func (r *rig) popups(who auth.Principal) (titles []string) {
	for _, one := range r.screen.shown {
		if one.user == who.UserID {
			titles = append(titles, one.popup.Title)
		}
	}
	return titles
}

func (r *rig) list(who auth.Principal) PageView {
	r.Helper()
	page, err := r.service.List(ctx, who, nil, nil, nil)
	tenantfixture.Must(r.T, err)
	return page
}

func (r *rig) check(what string, got, want any) {
	r.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		r.Errorf("%s = %v, want %v", what, got, want)
	}
}

func refused(t *testing.T, err error, code string) {
	t.Helper()
	var apiErr *auth.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != code {
		t.Fatalf("error = %v, want %s", err, code)
	}
}

func TestProblemsAreToldOnceAndSolveThemselves(t *testing.T) {
	r := newRig(t)
	owner, viewer := r.tenant.Staff(t, constants.CPORoleOwner), r.tenant.Staff(t, constants.CPORoleViewer)
	old, a, b, c := r.charger("Old"), r.charger("A"), r.charger("B"), r.charger("C")
	r.set("OFFLINE", old)
	r.round(0)
	r.check("problems open at the first check", len(r.list(owner).Items), 0)

	r.set("OFFLINE", a, b)
	r.round(time.Minute)
	page := r.list(owner)
	if len(page.Items) != 1 || page.Items[0].Kind != "CHARGER_OFFLINE" || page.Items[0].Line != "2: A, B" || page.UnreadCount != 1 || page.Items[0].ResourceType != "ATTENTION" {
		t.Fatalf("bell = %+v", page)
	}
	r.check("viewer also sees it", len(r.list(viewer).Items), 1)
	r.check("owner mails", r.mails(owner), 1)
	r.check("viewer mails", r.mails(viewer), 0)
	r.check("owner pop-ups", r.popups(owner), "[Chargers offline]")
	r.round(time.Minute)
	r.check("still offline: mails", r.mails(owner), 1)

	// One back: still open. Both back: solved. One gone again within the hour:
	// the same entry opens again and nobody is told twice.
	r.set("ONLINE", a)
	r.round(time.Minute)
	r.check("one back, solved", r.list(owner).Items[0].SolvedAt == nil, true)
	r.set("ONLINE", b)
	r.round(time.Minute)
	r.check("both back, solved", r.list(owner).Items[0].SolvedAt != nil, true)
	r.set("OFFLINE", b)
	r.round(30 * time.Minute)
	r.check("back within the hour", len(r.list(owner).Items), 1)
	r.check("open again", r.list(owner).Items[0].SolvedAt == nil, true)
	r.check("no second mail", r.mails(owner), 1)
	r.set("ONLINE", b)
	r.round(time.Minute)
	r.set("OFFLINE", b)
	r.round(2 * time.Hour)
	r.check("back after two hours is new", len(r.list(owner).Items), 2)
	r.check("second mail", r.mails(owner), 2)

	// Mail of one topic shares after the first; pop-ups come at once.
	r.set("OFFLINE", c)
	r.round(time.Minute)
	r.check("within ten minutes: mails", r.mails(owner), 2)
	r.check("within ten minutes: pop-ups", len(r.popups(owner)), 3)
	var publicID string
	tenantfixture.Must(t, r.database.Raw(`SELECT charger_id FROM chargers WHERE id = ?`, c).Row().Scan(&publicID))
	single, popup := r.list(owner).Items[0], r.screen.shown[len(r.screen.shown)-1].popup
	r.check("one charger opens its page", single.ResourceType+" "+single.ResourceID, "CHARGER "+publicID)
	r.check("its pop-up too", popup.ResourceType+" "+popup.ResourceID, "CHARGER "+publicID)
	r.round(10 * time.Minute)
	r.check("after ten minutes: mails", r.mails(owner), 3)

	// Solved before its mail went out: no mail.
	d := r.charger("D")
	r.set("OFFLINE", d)
	r.round(time.Minute)
	r.set("ONLINE", d)
	r.round(time.Minute)
	r.round(20 * time.Minute)
	r.check("solved in time: mails", r.mails(owner), 3)
}

func TestTickBoxesAndPermissions(t *testing.T) {
	r := newRig(t)
	owner, viewer := r.tenant.Staff(t, constants.CPORoleOwner), r.tenant.Staff(t, constants.CPORoleViewer)
	stranger := tenantfixture.New(t, r.database).Staff(t, constants.CPORoleOwner)
	choices, err := r.service.Choices(ctx, owner)
	tenantfixture.Must(t, err)
	r.check("owner topics", len(choices.Topics), 5)
	for _, topic := range choices.Topics {
		if !topic.Email || (topic.Popup == nil) != (topic.Topic == TopicSummary) || (topic.Popup != nil && !*topic.Popup) {
			t.Errorf("owner default %+v", topic)
		}
	}
	tell := func() {
		t.Helper()
		r.now = r.now.Add(time.Hour)
		tenantfixture.Must(t, r.service.Tell(r.database, Message{CPOID: r.tenant.CPOID, Topic: TopicChargers, Kind: "TEST", Title: "T", Line: "L", ResourceType: "X", ResourceID: "1"}))
		tenantfixture.Must(t, r.service.Deliver(ctx, r.tenant.CPOID))
		tenantfixture.Must(t, r.service.Deliver(ctx, r.tenant.CPOID))
	}
	_, err = r.service.Choose(ctx, viewer, TopicChargers, true, false)
	tenantfixture.Must(t, err)
	_, err = r.service.Choose(ctx, owner, TopicChargers, false, true)
	tenantfixture.Must(t, err)
	tell()
	r.check("mails viewer, owner", []int64{r.mails(viewer), r.mails(owner)}, []int64{1, 0})
	r.check("pop-ups viewer, owner", []int{len(r.popups(viewer)), len(r.popups(owner))}, []int{0, 1})
	// Nobody takes the mail: owners and admins get it anyway.
	_, err = r.service.Choose(ctx, viewer, TopicChargers, false, false)
	tenantfixture.Must(t, err)
	tell()
	r.check("nobody ticked: owner mails", r.mails(owner), 1)

	_, err = r.service.Choose(ctx, owner, TopicAccount, false, false)
	refused(t, err, "notification_topic_not_found")
	r.check("another CPO's bell", len(r.list(stranger).Items), 0)

	// Without the permission the topic is gone everywhere.
	_, err = r.service.Choose(ctx, viewer, TopicChargers, true, true)
	tenantfixture.Must(t, err)
	r.exec(`INSERT INTO cpo_membership_permission_overrides (membership_id, permission, effect, created_by) SELECT id, ?, 'DENY', user_id FROM cpo_memberships WHERE user_id = ?`, cpopermissions.ChargersRead, viewer.UserID)
	r.check("bell without the permission", len(r.list(viewer).Items), 0)
	tell()
	r.check("mails without the permission", r.mails(viewer), 1)

	// Read marks are each person's own.
	first := r.list(owner).Items[0]
	read, err := r.service.MarkRead(ctx, owner, first.ID)
	tenantfixture.Must(t, err)
	if read.ReadAt == nil {
		t.Fatal("message is not read")
	}
	_, err = r.service.MarkRead(ctx, viewer, first.ID)
	refused(t, err, "message_not_found")
	all, err := r.service.MarkAllRead(ctx, owner)
	tenantfixture.Must(t, err)
	r.check("mark all read", all, ReadAllView{Marked: 2})
}

func TestDailySummary(t *testing.T) {
	r := newRig(t)
	owner, viewer := r.tenant.Staff(t, constants.CPORoleOwner), r.tenant.Staff(t, constants.CPORoleViewer)
	r.set("OFFLINE", r.charger("A"))
	summaries := func(who auth.Principal) int {
		return len(slices.DeleteFunc(r.list(who).Items, func(item MessageView) bool { return item.Kind != "DAILY_SUMMARY" }))
	}
	r.round(0) // 11 AM: the first one comes tomorrow
	r.round(6 * time.Hour)
	r.check("first day", summaries(owner), 0)
	r.round(15*time.Hour + 50*time.Minute) // 8:50 AM
	r.check("before 9", summaries(owner), 0)
	r.round(10 * time.Minute)
	r.round(time.Hour)
	r.check("after 9", summaries(owner), 1)
	r.check("mail", r.mails(owner), 1)
	r.check("viewer mail", r.mails(viewer), 0)
	r.check("no pop-up", len(r.popups(owner)), 0)
	if entry := r.list(owner).Items[0]; len(entry.Items) != 1 || entry.Items[0].Title != "Chargers offline: 1" || entry.Line != "1 thing needs a look today." {
		t.Fatalf("summary = %+v", entry)
	}
	r.exec(`UPDATE hal_charger_runtime SET connection_state = 'ONLINE' WHERE cpo_id = ?`, r.tenant.CPOID)
	r.round(24 * time.Hour)
	r.check("nothing open, no summary", summaries(owner), 1)
	// Off for everyone is really off.
	_, err := r.service.Choose(ctx, owner, TopicSummary, false, false)
	tenantfixture.Must(t, err)
	r.exec(`UPDATE hal_charger_runtime SET connection_state = 'OFFLINE' WHERE cpo_id = ?`, r.tenant.CPOID)
	before := r.mails(owner)
	r.round(24 * time.Hour)
	r.check("summary in the bell", summaries(owner), 2)
	var sent int64
	tenantfixture.Must(t, r.database.Table("office_messages").Where("cpo_id = ? AND kind <> 'DAILY_SUMMARY' AND mailed_at IS NOT NULL", r.tenant.CPOID).Count(&sent).Error)
	r.check("mails", r.mails(owner)-before, sent)
}
