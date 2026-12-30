package broadcast

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/inbox"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/office"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport/tenantfixture"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

var ctx = context.Background()

type rig struct {
	*testing.T
	database *gorm.DB
	service  *Service
	tenant   tenantfixture.Tenant
	owner    auth.Principal
	now      time.Time
}

// newRig starts at 11 AM Indian time.
func newRig(t *testing.T) *rig {
	database := tenantfixture.OpenDatabase(t)
	events := operationalrealtime.New(database, config.Platform{EventRetention: time.Hour})
	year, month, day := time.Now().In(india).Date()
	r := &rig{T: t, database: database, tenant: tenantfixture.New(t, database), now: time.Date(year, month, day, 11, 0, 0, 0, india).UTC()}
	r.owner = r.tenant.Staff(t, constants.CPORoleOwner)
	r.service = NewService(database, notify.New(events).WithInbox(inbox.NewWriter(events)), office.NewService(database, events, nil, nil))
	r.service.now = func() time.Time { return r.now }
	return r
}

func (r *rig) group(name string, customers ...uuid.UUID) uuid.UUID {
	r.Helper()
	id := uuid.New()
	tenantfixture.Must(r.T, r.database.Exec(`INSERT INTO user_groups (id, cpo_id, name) VALUES (?, ?, ?)`, id, r.tenant.CPOID, name).Error)
	r.join(id, customers...)
	return id
}

func (r *rig) join(group uuid.UUID, customers ...uuid.UUID) {
	r.Helper()
	for _, customer := range customers {
		tenantfixture.Must(r.T, r.database.Exec(`UPDATE customers SET user_group_id = ? WHERE id = ?`, group, customer).Error)
	}
}

func (r *rig) got(customer uuid.UUID) (count int64) {
	r.Helper()
	tenantfixture.Must(r.T, r.database.Table("customer_inbox_messages").Where("customer_id = ?", customer).Count(&count).Error)
	return count
}

func (r *rig) create(request Request) View {
	r.Helper()
	view, err := r.service.Create(ctx, r.owner, request)
	tenantfixture.Must(r.T, err)
	return view
}

func (r *rig) send() {
	r.Helper()
	tenantfixture.Must(r.T, r.service.SendDue(ctx))
}

func (r *rig) status(id uuid.UUID, want string, sent int) View {
	r.Helper()
	view, err := r.service.Get(ctx, r.owner, id)
	tenantfixture.Must(r.T, err)
	if view.Status != want || view.SentCount != sent {
		r.Fatalf("message = %s sent %d, want %s sent %d", view.Status, view.SentCount, want, sent)
	}
	return view
}

func refused(t *testing.T, err error, code string) {
	t.Helper()
	var apiErr *auth.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != code {
		t.Fatalf("error = %v, want %s", err, code)
	}
}

func TestMessageReachesItsGroupsAsTheyAreWhenItIsSent(t *testing.T) {
	r := newRig(t)
	a, b, c := r.tenant.Customer(t), r.tenant.Customer(t), r.tenant.Customer(t)
	group := r.group("Fleet", a)
	empty := r.group("Empty")
	at := r.now.Add(time.Hour)
	count, err := r.service.Count(ctx, r.owner, false, []uuid.UUID{group})
	if err != nil || count.Customers != 1 {
		t.Fatalf("count = %+v %v", count, err)
	}
	view := r.create(Request{Title: " Diwali\noffer ", Line: "10% off this week.", GroupIDs: []uuid.UUID{group, group}, SendAt: &at})
	if view.Title != "Diwali offer" || len(view.Groups) != 1 || !view.CanChange || view.CreatedBy == nil {
		t.Fatalf("created %+v", view)
	}
	r.send()
	r.status(view.ID, StatusScheduled, 0)
	if err := r.database.Exec(`DELETE FROM user_groups WHERE id = ?`, group).Error; err == nil {
		t.Fatal("a group in use by a waiting message was deleted")
	}
	r.join(group, b) // joins before it goes out
	r.now = at
	r.send()
	r.send()
	r.status(view.ID, StatusSent, 2)
	if r.got(a) != 1 || r.got(b) != 1 || r.got(c) != 0 {
		t.Fatalf("messages: %d %d %d, want 1 1 0", r.got(a), r.got(b), r.got(c))
	}
	_, err = r.service.Cancel(ctx, r.owner, view.ID)
	refused(t, err, "message_already_sent")
	tenantfixture.Must(t, r.database.Exec(`UPDATE customers SET user_group_id = NULL WHERE user_group_id = ?`, group).Error)
	tenantfixture.Must(t, r.database.Exec(`DELETE FROM user_groups WHERE id = ?`, group).Error)
	if view = r.status(view.ID, StatusSent, 2); view.Groups[0].Name != "Fleet" || view.Groups[0].ID != nil {
		t.Fatalf("groups after deletion = %+v", view.Groups)
	}
	nobody := r.create(Request{Title: "T", Line: "L", GroupIDs: []uuid.UUID{empty}})
	r.send()
	r.status(nobody.ID, StatusSent, 0)
}

func TestCrashNeitherRepeatsNorSkips(t *testing.T) {
	r := newRig(t)
	customers := []uuid.UUID{}
	for range 5 {
		customers = append(customers, r.tenant.Customer(t))
	}
	r.service.batch = 2
	view := r.create(Request{Title: "T", Line: "L", AllCustomers: true})
	if more, err := r.service.sendBatch(ctx, view.ID); !more || err != nil {
		t.Fatalf("first batch: %v %v", more, err)
	}
	r.status(view.ID, StatusSending, 2) // the server stops here and starts again
	_, err := r.service.Cancel(ctx, r.owner, view.ID)
	refused(t, err, "message_already_sent")
	r.send()
	r.status(view.ID, StatusSent, 5)
	for _, customer := range customers {
		if r.got(customer) != 1 {
			t.Fatalf("a customer got %d messages, want 1", r.got(customer))
		}
	}
}

func TestLateMessageIsMissedAndTheOfficeTold(t *testing.T) {
	r := newRig(t)
	customer := r.tenant.Customer(t)
	at := r.now.Add(time.Hour)
	slightly := r.create(Request{Title: "T", Line: "L", AllCustomers: true, SendAt: &at})
	r.now = at.Add(lateBy)
	r.send()
	r.status(slightly.ID, StatusSent, 1)

	at = time.Date(at.In(india).Year(), at.In(india).Month(), at.In(india).Day(), 20, 30, 0, 0, india)
	evening := r.create(Request{Title: "T", Line: "L", AllCustomers: true, SendAt: &at})
	r.now = at.Add(31 * time.Minute) // 9:01 PM
	r.send()
	r.send()
	r.status(evening.ID, StatusMissed, 0)
	if r.got(customer) != 1 {
		t.Fatal("a missed message was sent")
	}
	var told int64
	tenantfixture.Must(t, r.database.Table("office_messages").Where("cpo_id = ? AND kind = 'NEWS_MISSED'", r.tenant.CPOID).Count(&told).Error)
	if told != 1 {
		t.Fatalf("office told %d times, want 1", told)
	}
}

func TestWritingRules(t *testing.T) {
	r := newRig(t)
	at := func(hour, minute int) *time.Time {
		day := r.now.In(india).AddDate(0, 0, 1)
		moment := time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, india)
		return &moment
	}
	far, past := r.now.Add(farthest+time.Hour), r.now.Add(-time.Hour)
	for name, test := range map[string]struct {
		request Request
		code    string
	}{
		"no title":     {Request{Line: "L", AllCustomers: true}, "invalid_message"},
		"long line":    {Request{Title: "T", Line: fmt.Sprintf("%0201d", 1), AllCustomers: true}, "invalid_message"},
		"nobody":       {Request{Title: "T", Line: "L"}, "invalid_message"},
		"both":         {Request{Title: "T", Line: "L", AllCustomers: true, GroupIDs: []uuid.UUID{uuid.New()}}, "invalid_message"},
		"unknown":      {Request{Title: "T", Line: "L", GroupIDs: []uuid.UUID{uuid.New()}}, "user_group_not_found"},
		"other CPO's":  {Request{Title: "T", Line: "L", GroupIDs: []uuid.UUID{newRig(t).group("Theirs")}}, "user_group_not_found"},
		"7:59 AM":      {Request{Title: "T", Line: "L", AllCustomers: true, SendAt: at(7, 59)}, "outside_sending_hours"},
		"9 PM":         {Request{Title: "T", Line: "L", AllCustomers: true, SendAt: at(21, 0)}, "outside_sending_hours"},
		"too far away": {Request{Title: "T", Line: "L", AllCustomers: true, SendAt: &far}, "invalid_message"},
		"in the past":  {Request{Title: "T", Line: "L", AllCustomers: true, SendAt: &past}, "invalid_message"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := r.service.Create(ctx, r.owner, test.request)
			refused(t, err, test.code)
		})
	}
	_, err := r.service.Create(ctx, r.tenant.Staff(t, constants.CPORoleViewer), Request{Title: "T", Line: "L", AllCustomers: true})
	refused(t, err, "cpo_permission_denied")

	view := r.create(Request{Title: "T", Line: "L", AllCustomers: true, SendAt: at(8, 0)})
	group := r.group("G")
	view, err = r.service.Update(ctx, r.owner, view.ID, Request{Title: "New", Line: "L", GroupIDs: []uuid.UUID{group}, SendAt: at(20, 59)})
	if err != nil || view.Title != "New" || view.AllCustomers || len(view.Groups) != 1 {
		t.Fatalf("updated %+v %v", view, err)
	}
	if view, err = r.service.Cancel(ctx, r.owner, view.ID); err != nil || view.Status != StatusCancelled || view.CanChange {
		t.Fatalf("cancelled %+v %v", view, err)
	}
	r.now = *at(20, 59)
	r.send()
	r.status(view.ID, StatusCancelled, 0)
	page, err := r.service.List(ctx, r.owner, nil, nil)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("list %+v %v", page, err)
	}
}
