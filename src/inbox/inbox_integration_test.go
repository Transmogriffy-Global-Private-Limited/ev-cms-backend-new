package inbox

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func openDatabase(t *testing.T) *gorm.DB {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	gormDB, sqlDB, err := db.Open(ctx, url)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.ApplyMigrations(ctx, sqlDB); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	return gormDB
}

func newCPO(t *testing.T, database *gorm.DB, now time.Time) uuid.UUID {
	t.Helper()
	cpo := models.CPO{ID: uuid.New(), Slug: "inbox-" + uuid.NewString()[:8], BusinessName: "Inbox CPO", CompanyType: constants.CPOCompanyTypeCompany,
		GSTIN: testsupport.ValidGSTIN("19"), Address: "1 Test Road", City: "Kolkata", State: "West Bengal", Pincode: "700001",
		Status: constants.CPOStatusActive, StatusReason: "Integration test", StatusChangedAt: now, AppID: "cpo_dummy_" + uuid.NewString(),
		AppIDMode: constants.CPOAppIDModeDummy, AppIDUpdatedAt: now, CreatedAt: now, UpdatedAt: now}
	if err := database.Create(&cpo).Error; err != nil {
		t.Fatalf("create CPO: %v", err)
	}
	return cpo.ID
}

func newCustomer(t *testing.T, database *gorm.DB, cpoID uuid.UUID, now time.Time) customerauth.Principal {
	t.Helper()
	customer := models.Customer{ID: uuid.New(), CPOID: cpoID, Email: uuid.NewString() + "@example.invalid", PasswordHash: "test-only", FullName: "Inbox customer",
		IsVerified: true, PasswordChangedAt: now, Status: constants.CustomerStatusActive, CreatedAt: now, UpdatedAt: now}
	if err := database.Create(&customer).Error; err != nil {
		t.Fatalf("create customer: %v", err)
	}
	return customerauth.Principal{UserID: customer.ID, CustomerID: customer.ID, CPOID: cpoID, SessionID: uuid.New()}
}

// Only customer messages with a title and line reach the inbox, in the
// publishing transaction, each with one live badge event for that customer.
func TestPublishedCustomerMessagesLandInInboxWithPostgreSQL(t *testing.T) {
	database := openDatabase(t)
	now := time.Now().UTC()
	cpoID := newCPO(t, database, now)
	customer := newCustomer(t, database, cpoID, now)
	events := operationalrealtime.New(database, config.Platform{EventRetention: time.Hour})
	publisher := notify.New(events).WithInbox(NewWriter(events))
	booking := uuid.NewString()
	publish := func(notice notify.Notice) error {
		return database.Transaction(func(tx *gorm.DB) error { return publisher.Publish(tx, notice) })
	}

	if err := publish(notify.Notice{Type: notify.CustomerBookingAccepted, CPOID: cpoID, CustomerID: &customer.CustomerID, ResourceID: booking}); err != nil {
		t.Fatalf("publish customer message: %v", err)
	}
	// No title and line (the app just reads the booking again): no inbox row.
	if err := publish(notify.Notice{Type: notify.CustomerBookingChanged, CPOID: cpoID, CustomerID: &customer.CustomerID, ResourceID: booking}); err != nil {
		t.Fatalf("publish booking changed: %v", err)
	}
	// Office-only message: no inbox row.
	if err := publish(notify.Notice{Type: notify.OfficeBookingProblem, CPOID: cpoID, ResourceID: booking}); err != nil {
		t.Fatalf("publish office message: %v", err)
	}
	// A failed transaction leaves no inbox row behind.
	_ = database.Transaction(func(tx *gorm.DB) error {
		if err := publisher.Publish(tx, notify.Notice{Type: notify.CustomerBookingClosed, CPOID: cpoID, CustomerID: &customer.CustomerID, ResourceID: booking}); err != nil {
			return err
		}
		return gorm.ErrInvalidTransaction
	})

	service := NewService(database)
	page, err := service.List(context.Background(), customer, Query{})
	if err != nil || len(page.Items) != 1 || page.UnreadCount != 1 {
		t.Fatalf("inbox = %+v %v", page, err)
	}
	message := page.Items[0]
	if message.Type != notify.CustomerBookingAccepted || message.Title != "Driver on the way" || message.Body != "Your Driver accepted the booking." ||
		message.ResourceType != notify.ResourceBooking || message.ResourceID != booking || message.ReadAt != nil {
		t.Fatalf("inbox message = %+v", message)
	}
	var badge []models.OperationalEvent
	if err := database.Where("cpo_id = ? AND event_type = ?", cpoID, EventNewMessage).Find(&badge).Error; err != nil {
		t.Fatal(err)
	}
	if len(badge) != 1 || badge[0].CustomerID == nil || *badge[0].CustomerID != customer.CustomerID || badge[0].ResourceType != ResourceMessage ||
		badge[0].ResourceID != message.ID.String() || badge[0].Data["message_type"] != notify.CustomerBookingAccepted {
		t.Fatalf("badge events = %+v", badge)
	}
	// The badge event is on this customer's feed only.
	other := newCustomer(t, database, cpoID, now)
	feed, err := events.ListCustomer(context.Background(), cpoID, other.CustomerID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range feed.Events {
		if event.EventType == EventNewMessage {
			t.Fatal("badge event reached another customer's feed")
		}
	}
}

func TestInboxPagesAndReadMarksWithPostgreSQL(t *testing.T) {
	database := openDatabase(t)
	now := time.Now().UTC()
	cpoID := newCPO(t, database, now)
	customer := newCustomer(t, database, cpoID, now)
	neighbour := newCustomer(t, database, cpoID, now)
	foreignCPO := newCPO(t, database, now)
	writer := NewWriter(nil)
	clock := now.Add(-time.Hour)
	writer.now = func() time.Time { clock = clock.Add(time.Second); return clock }
	save := func(principal customerauth.Principal, title string) {
		t.Helper()
		if err := database.Transaction(func(tx *gorm.DB) error {
			return writer.SaveInbox(tx, notify.InboxMessage{CPOID: principal.CPOID, CustomerID: principal.CustomerID, Type: "support.ticket_reply",
				Title: title, Body: "New reply on: Billing", ResourceType: "SUPPORT_TICKET", ResourceID: uuid.NewString()})
		}); err != nil {
			t.Fatalf("save: %v", err)
		}
	}
	for i := 0; i < PageSize+2; i++ {
		save(customer, "Support replied")
	}
	save(neighbour, "Neighbour message")
	long := strings.Repeat("a", 200)
	save(customer, long)

	// The writer refuses a message without text or scope.
	if err := database.Transaction(func(tx *gorm.DB) error {
		return writer.SaveInbox(tx, notify.InboxMessage{CPOID: cpoID, CustomerID: customer.CustomerID, Type: "x", Title: " ", Body: "b", ResourceType: "R", ResourceID: "1"})
	}); err == nil {
		t.Fatal("message without a title saved")
	}
	// A message must belong to a customer of its own CPO.
	if err := database.Transaction(func(tx *gorm.DB) error {
		return writer.SaveInbox(tx, notify.InboxMessage{CPOID: foreignCPO, CustomerID: customer.CustomerID, Type: "x", Title: "t", Body: "b", ResourceType: "R", ResourceID: "1"})
	}); err == nil {
		t.Fatal("message for another CPO's customer saved")
	}

	service := NewService(database)
	ctx := context.Background()
	first, err := service.List(ctx, customer, Query{})
	if err != nil || len(first.Items) != PageSize || !first.HasMore || first.UnreadCount != PageSize+3 || first.NextBefore == nil {
		t.Fatalf("first page = %d items, more %v, unread %d, %v", len(first.Items), first.HasMore, first.UnreadCount, err)
	}
	if got := first.Items[0].Title; len([]rune(got)) != 120 || !strings.HasSuffix(got, "…") {
		t.Fatalf("long title kept as %q", got)
	}
	second, err := service.List(ctx, customer, Query{Before: first.NextBefore, BeforeID: first.NextBeforeID})
	if err != nil || len(second.Items) != 3 || second.HasMore || second.NextBefore != nil {
		t.Fatalf("second page = %+v %v", second, err)
	}
	for _, item := range append(first.Items, second.Items...) {
		if item.Title == "Neighbour message" {
			t.Fatal("another customer's message listed")
		}
	}
	_, err = service.List(ctx, customer, Query{Before: first.NextBefore})
	if apiErr, ok := err.(*customerauth.APIError); !ok || apiErr.Status != http.StatusBadRequest || apiErr.Code != "invalid_cursor" {
		t.Fatalf("half cursor = %v", err)
	}

	// Mark one read; again keeps the first read time.
	target := first.Items[3].ID
	read, err := service.MarkRead(ctx, customer, target)
	if err != nil || read.ReadAt == nil {
		t.Fatalf("mark read = %+v %v", read, err)
	}
	service.now = func() time.Time { return now.Add(time.Hour) }
	again, err := service.MarkRead(ctx, customer, target)
	if err != nil || again.ReadAt == nil || !again.ReadAt.Equal(*read.ReadAt) {
		t.Fatalf("mark read again = %+v %v", again, err)
	}
	// Another customer's message and an unknown id are not found.
	neighbourPage, _ := service.List(ctx, neighbour, Query{})
	for _, id := range []uuid.UUID{neighbourPage.Items[0].ID, uuid.New()} {
		_, err := service.MarkRead(ctx, customer, id)
		if apiErr, ok := err.(*customerauth.APIError); !ok || apiErr.Status != http.StatusNotFound || apiErr.Code != "message_not_found" {
			t.Fatalf("mark foreign read = %v", err)
		}
	}
	if page, _ := service.List(ctx, customer, Query{}); page.UnreadCount != PageSize+2 {
		t.Fatalf("unread after one read = %d", page.UnreadCount)
	}

	all, err := service.MarkAllRead(ctx, customer)
	if err != nil || all.Marked != PageSize+2 || all.UnreadCount != 0 {
		t.Fatalf("read all = %+v %v", all, err)
	}
	if again, err := service.MarkAllRead(ctx, customer); err != nil || again.Marked != 0 {
		t.Fatalf("read all again = %+v %v", again, err)
	}
	if page, _ := service.List(ctx, customer, Query{}); page.UnreadCount != 0 {
		t.Fatalf("unread after read all = %d", page.UnreadCount)
	}
	if page, _ := service.List(ctx, neighbour, Query{}); page.UnreadCount != 1 {
		t.Fatalf("neighbour unread = %d", page.UnreadCount)
	}
}
