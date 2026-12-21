package support

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/inbox"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
)

// Staff replies and status changes on a customer ticket land in that
// customer's inbox with fixed wording and the customer's own subject; the
// customer's own actions and repeats add nothing; mail is unchanged.
func TestCustomerTicketInboxWithPostgreSQL(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	gormDB, sqlDB, err := db.Open(ctx, url)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	defer sqlDB.Close()
	if err := db.ApplyMigrations(ctx, sqlDB); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	box, err := security.NewSecretBox("customer-support-inbox-test", []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	events := operationalrealtime.New(gormDB, config.Platform{EventRetention: time.Hour})
	s := NewService(gormDB).WithNotificationDelivery(cmsmail.NewOutbox(box), nil, config.FrontendLinks{CPOCustomerSupportTicketTemplate: "https://cms.example.invalid/customer-support/tickets/{ticket_id}", CustomerSupportTicketTemplate: "https://app.example.invalid/support/tickets/{ticket_id}"}).WithInbox(inbox.NewWriter(events))
	s.now = func() time.Time { return now }
	cpo, cpoID := supportCPOPrincipal(t, gormDB, now, "inbox-channel")
	customer := supportCustomer(t, gormDB, cpoID, now, "inbox-"+strings.ReplaceAll(now.Format("150405.000000"), ".", ""))
	other := supportCustomer(t, gormDB, cpoID, now, "inbox-other-"+strings.ReplaceAll(now.Format("150405.000000"), ".", ""))
	messages := inbox.NewService(gormDB)
	count := func() int64 {
		t.Helper()
		page, err := messages.List(ctx, customer, inbox.Query{})
		if err != nil {
			t.Fatal(err)
		}
		return int64(len(page.Items))
	}

	ticket, err := s.CreateCustomer(ctx, customer, CreateRequest{Subject: "Charged twice", Body: "Please check"})
	if err != nil {
		t.Fatal(err)
	}
	if count() != 0 {
		t.Fatal("the customer's own ticket went to their inbox")
	}
	if _, err := s.ReplyCPOCustomer(ctx, cpo, ticket.ID, ReplyRequest{Body: "Staff typed text", IdempotencyKey: "staff-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReplyCPOCustomer(ctx, cpo, ticket.ID, ReplyRequest{Body: "Staff typed text", IdempotencyKey: "staff-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReplyCustomer(ctx, customer, ticket.ID, ReplyRequest{Body: "Thanks", IdempotencyKey: "customer-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetCPOCustomerStatus(ctx, cpo, ticket.ID, StatusRequest{Status: "RESOLVED", Reason: "Staff reason"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetCPOCustomerStatus(ctx, cpo, ticket.ID, StatusRequest{Status: "RESOLVED"}); err != nil {
		t.Fatal(err)
	}

	page, err := messages.List(ctx, customer, inbox.Query{})
	if err != nil || len(page.Items) != 2 || page.UnreadCount != 2 {
		t.Fatalf("inbox = %+v %v", page, err)
	}
	byType := map[string]inbox.MessageView{}
	for _, item := range page.Items {
		byType[item.Type] = item
		if item.ResourceType != "SUPPORT_TICKET" || item.ResourceID != ticket.ID.String() || strings.Contains(item.Body, "Staff") || strings.Contains(item.Title, "Staff") {
			t.Fatalf("inbox item = %+v", item)
		}
	}
	if reply := byType[InboxTicketReply]; reply.Title != "Support replied" || reply.Body != "New reply on: Charged twice" {
		t.Fatalf("reply item = %+v", reply)
	}
	if status := byType[InboxTicketStatus]; status.Title != "Ticket resolved" || status.Body != "Charged twice" {
		t.Fatalf("status item = %+v", status)
	}
	if otherPage, _ := messages.List(ctx, other, inbox.Query{}); len(otherPage.Items) != 0 {
		t.Fatal("another customer got the ticket's messages")
	}
	// Mail to the customer is still queued once per staff action.
	var mails int64
	gormDB.Model(&models.MailOutbox{}).Where("template IN ? AND cpo_id = ?", []string{"CUSTOMER_CPO_SUPPORT_TICKET_REPLY", "CUSTOMER_CPO_SUPPORT_TICKET_STATUS_CHANGED"}, cpoID).Count(&mails)
	if mails < 2 {
		t.Fatalf("customer mails = %d", mails)
	}
}
