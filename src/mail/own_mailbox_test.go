package mail

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport/smtpsink"
	"github.com/google/uuid"
)

func TestMain(m *testing.M) { os.Exit(smtpsink.Trust(m)) }

type fakeMailboxes struct {
	sender  *SMTPSender
	err     error
	reports []error
}

func (boxes *fakeMailboxes) Sender(context.Context, uuid.UUID) (*SMTPSender, error) {
	return boxes.sender, boxes.err
}
func (boxes *fakeMailboxes) Report(_ context.Context, _ uuid.UUID, failure error) {
	boxes.reports = append(boxes.reports, failure)
}

func sinkSender(t *testing.T, sink *smtpsink.Sink, from string) *SMTPSender {
	t.Helper()
	sender, err := NewSMTPSender(config.Mail{Host: "localhost", Port: sink.Port, UseSSL: true, Username: "user", Password: "pass", FromAddress: from, FromName: "TransEV", DisplayLocation: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	return sender
}

func TestQueuedMailUsesTheOwnMailboxAndOursTakesOver(t *testing.T) {
	payload := MessagePayload{RecipientName: "Asha", Code: "123456", ExpiresAt: time.Now().Add(time.Minute), Brand: &Brand{Name: "Sunrise"}}
	for fault, want := range map[string]struct {
		done     bool
		reported int
		words    string
	}{
		"":                    {true, 1, ""},
		smtpsink.RefuseLogin:  {false, 1, "username or password"},
		smtpsink.RefuseSender: {false, 1, "sender address"},
		smtpsink.RefusePerson: {false, 0, ""},
		smtpsink.HangUp:       {false, 1, "did not accept"},
	} {
		sink := smtpsink.Start(t)
		sink.Break(fault)
		boxes := &fakeMailboxes{sender: sinkSender(t, sink, "hello@sunrise.example")}
		if done := sendOwn(context.Background(), boxes, uuid.New(), "asha@example.invalid", "CUSTOMER_LOGIN_OTP", payload); done != want.done {
			t.Errorf("fault %q: sent = %v, want %v", fault, done, want.done)
		}
		if len(boxes.reports) != want.reported {
			t.Errorf("fault %q: %d reports, want %d", fault, len(boxes.reports), want.reported)
		}
		if want.words != "" && !strings.Contains(ExplainFailure(boxes.reports[0]), want.words) {
			t.Errorf("fault %q: explained as %q (%v)", fault, ExplainFailure(boxes.reports[0]), boxes.reports[0])
		}
		if want.done && (boxes.reports[0] != nil || len(sink.Mails()) != 1 || !strings.Contains(sink.Mails()[0], `"Sunrise" <hello@sunrise.example>`)) {
			t.Errorf("own mailbox mail: %v %v", boxes.reports, sink.Mails())
		}
	}
	if sendOwn(context.Background(), &fakeMailboxes{err: errors.New("broken")}, uuid.New(), "a@example.invalid", "CUSTOMER_LOGIN_OTP", payload) {
		t.Error("an unreadable mailbox must leave the mail to ours")
	}
}

// An invoice goes out once: ours takes over only when the first try certainly
// did not send.
func TestInvoiceIsNeverSentTwice(t *testing.T) {
	for fault, want := range map[string]struct {
		own, ours int
		fails     bool
	}{
		"":                    {1, 0, false},
		smtpsink.RefuseLogin:  {0, 1, false},
		smtpsink.RefuseSender: {0, 1, false},
		smtpsink.RefusePerson: {0, 1, false},
		smtpsink.HangUp:       {0, 0, true},
	} {
		theirs, ours := smtpsink.Start(t), smtpsink.Start(t)
		theirs.Break(fault)
		sender := InvoiceSender{Ours: sinkSender(t, ours, "us@example.invalid"), Mailboxes: &fakeMailboxes{sender: sinkSender(t, theirs, "them@example.invalid")}}
		send, err := sender.PrepareInvoice(uuid.New(), "asha@example.invalid", "Invoice", "Attached.", []byte("%PDF-"), "invoice.pdf", "Sunrise")
		if err != nil {
			t.Fatal(err)
		}
		if err := send(context.Background()); (err != nil) != want.fails {
			t.Errorf("fault %q: error = %v, want failure %v", fault, err, want.fails)
		}
		if len(theirs.Mails()) != want.own || len(ours.Mails()) != want.ours {
			t.Errorf("fault %q: %d through theirs and %d through ours, want %d and %d", fault, len(theirs.Mails()), len(ours.Mails()), want.own, want.ours)
		}
	}
}

func TestOwnMailboxNeverReachesPrivateNetworks(t *testing.T) {
	sink := smtpsink.Start(t)
	sender, err := NewCPOSender(config.Mail{Host: "localhost", Port: sink.Port, UseSSL: true, Username: "u", Password: "p", FromAddress: "a@example.invalid", FromName: "x", DisplayLocation: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	err = sender.SendMessage(context.Background(), "b@example.invalid", NotificationTemplate, MessagePayload{Title: "t", Line: "l"})
	if !errors.Is(err, ErrPrivateAddress) || len(sink.Mails()) != 0 {
		t.Fatalf("local server: %v, want ErrPrivateAddress", err)
	}
	for address, want := range map[string]bool{"8.8.8.8": true, "10.1.2.3": false, "192.168.0.4": false, "127.0.0.1": false, "169.254.169.254": false, "100.64.1.1": false, "::1": false, "fd00::1": false, "2606:4700::1": true} {
		if got := isPublic(netip.MustParseAddr(address)); got != want {
			t.Errorf("isPublic(%s) = %v", address, got)
		}
	}
}

func TestNotificationMailShowsItsItems(t *testing.T) {
	_, text, html, err := renderSemanticMessage(NotificationTemplate, MessagePayload{Title: "Daily summary", Line: "2 things", Items: []NotificationItem{{Title: "Bill waiting: 3", NextStep: "Open billing"}, {Title: "<b>Other"}}}, config.Mail{FromName: "TransEV", DisplayLocation: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Bill waiting: 3", "Open billing"} {
		if !strings.Contains(text, want) || !strings.Contains(html, want) {
			t.Errorf("mail lacks %q", want)
		}
	}
	if strings.Contains(html, "<b>Other") {
		t.Error("item text is not escaped")
	}
}
