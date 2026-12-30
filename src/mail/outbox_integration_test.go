package mail

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/google/uuid"
)

type senderStub struct {
	to       string
	template string
	payload  MessagePayload
}

func (sender *senderStub) SendMessage(
	_ context.Context,
	to string,
	template string,
	payload MessagePayload,
) error {
	sender.to = to
	sender.template = template
	sender.payload = payload
	return nil
}

func TestMailWorkerClaimsDecryptsAndCompletesJobWithPostgreSQL(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	gormDB, sqlDB, err := db.Open(ctx, databaseURL)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	defer sqlDB.Close()
	if err := db.ApplyMigrations(ctx, sqlDB); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	box, err := security.NewSecretBox(
		"mail-worker-test-v1",
		[]byte(strings.Repeat("w", 32)),
	)
	if err != nil {
		t.Fatalf("create mail secret box: %v", err)
	}
	recipient := "worker-" + uuid.NewString() + "@example.com"
	payload := MessagePayload{
		RecipientName: "Worker Test",
		Code:          "846201",
		ExpiresAt:     time.Now().UTC().Add(10 * time.Minute),
	}
	outbox := NewOutbox(box)
	if err := outbox.EnqueueMessage(
		gormDB,
		recipient,
		"LOGIN_OTP",
		payload,
	); err != nil {
		t.Fatalf("enqueue mail: %v", err)
	}
	var job models.MailOutbox
	if err := gormDB.Where("to_email = ?", recipient).First(&job).Error; err != nil {
		t.Fatalf("load queued mail: %v", err)
	}
	if err := gormDB.Model(&models.MailOutbox{}).
		Where("id = ?", job.ID).
		Update("available_at", time.Now().UTC().Add(-24*time.Hour)).Error; err != nil {
		t.Fatalf("prioritize test mail: %v", err)
	}

	sender := &senderStub{}
	worker := NewWorker(gormDB, box, sender, time.Second, 5*time.Second)
	if _, err := worker.processNext(ctx); err != nil {
		t.Fatalf("process mail job: %v", err)
	}
	if sender.to != recipient ||
		sender.template != "LOGIN_OTP" ||
		sender.payload.Code != payload.Code {
		t.Fatalf("unexpected delivered mail: %#v", sender)
	}
	if err := gormDB.First(&job, "id = ?", job.ID).Error; err != nil {
		t.Fatalf("reload mail job: %v", err)
	}
	if job.Status != "SENT" || job.SentAt == nil || job.Attempts != 1 {
		t.Fatalf("unexpected completed mail state: %#v", job)
	}
}

type orderSender struct {
	sent []string
	fail string
}

func (sender *orderSender) SendMessage(_ context.Context, to, _ string, _ MessagePayload) error {
	sender.sent = append(sender.sent, to)
	if to == sender.fail {
		return errors.New("mail server refused")
	}
	return nil
}

func TestMailWorkerDrainsQueueWithCodesFirstWithPostgreSQL(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	gormDB, sqlDB, err := db.Open(ctx, databaseURL)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	defer sqlDB.Close()
	if err := db.ApplyMigrations(ctx, sqlDB); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	box, err := security.NewSecretBox("mail-worker-test-v1", []byte(strings.Repeat("w", 32)))
	if err != nil {
		t.Fatal(err)
	}
	// The queue is shared by the whole test database: leave only our mail due.
	if err := gormDB.Exec(`UPDATE mail_outbox SET status = 'CANCELED', locked_at = NULL WHERE status IN ('PENDING', 'PROCESSING')`).Error; err != nil {
		t.Fatal(err)
	}
	outbox, mark := NewOutbox(box), uuid.NewString()
	add := func(name, template string, payload MessagePayload) string {
		to := name + "-" + mark + "@example.com"
		if err := outbox.EnqueueMessage(gormDB, to, template, payload); err != nil {
			t.Fatal(err)
		}
		return to
	}
	note := MessagePayload{Title: "Charger offline", Line: "Charger 12 is offline."}
	note1 := add("note1", "NOTIFICATION", note)
	note2 := add("note2", "NOTIFICATION", note)
	account := add("account", "PASSWORD_CHANGE_REMINDER", MessagePayload{})
	code := add("code", "CUSTOMER_LOGIN_OTP", MessagePayload{Code: "123456", ExpiresAt: time.Now().Add(time.Minute)})
	// Queued by the database clock, which may be slightly behind ours.
	if err := gormDB.Exec(`UPDATE mail_outbox SET available_at = available_at - interval '1 minute' WHERE to_email LIKE ?`, "%"+mark+"%").Error; err != nil {
		t.Fatal(err)
	}

	sender := &orderSender{fail: account}
	worker := NewWorker(gormDB, box, sender, time.Second, 5*time.Second)
	worker.drain(ctx)
	if got, want := strings.Join(sender.sent, " "), code+" "+account; got != want {
		t.Fatalf("first round sent %q, want the code, then stop at the failure %q", got, want)
	}
	worker.drain(ctx)
	if got, want := strings.Join(sender.sent[2:], " "), note1+" "+note2; got != want {
		t.Fatalf("second round sent %q, want %q", got, want)
	}
	var waiting models.MailOutbox
	if err := gormDB.First(&waiting, "to_email = ?", account).Error; err != nil {
		t.Fatal(err)
	}
	if waiting.Status != "PENDING" || waiting.Priority != 5 || !waiting.AvailableAt.After(time.Now()) {
		t.Fatalf("failed mail is not waiting for its retry: %#v", waiting)
	}
}
