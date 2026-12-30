package mail

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"net/textproto"
	"syscall"
	"time"

	"crypto/tls"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/google/uuid"
	gomail "github.com/wneessen/go-mail"
)

// ownTimeout is how long a CPO's own mailbox may take before ours sends.
const ownTimeout = 12 * time.Second

// Mailboxes gives a CPO's own mailbox and hears how it did (src/cpomailbox).
type Mailboxes interface {
	// Sender is nil when the CPO has none, or none that works.
	Sender(ctx context.Context, cpoID uuid.UUID) (*SMTPSender, error)
	// Report records one try; failure is nil when it worked.
	Report(ctx context.Context, cpoID uuid.UUID, failure error)
}

// NewCPOSender sends through a CPO's own mailbox. It never connects to a
// private or local address: the host is typed in by a CPO, and our own network
// is not theirs to reach.
func NewCPOSender(cfg config.Mail) (*SMTPSender, error) {
	sender, err := NewSMTPSender(cfg)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Control: func(_, address string, _ syscall.RawConn) error {
		target, err := netip.ParseAddrPort(address)
		if err != nil {
			return err
		}
		if ip := target.Addr().Unmap(); !isPublic(ip) {
			return ErrPrivateAddress
		}
		return nil
	}}
	dial := dialer.DialContext
	if cfg.UseSSL {
		// go-mail leaves TLS to a custom dialer.
		dial = (&tls.Dialer{NetDialer: dialer, Config: &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12}}).DialContext
	}
	if err := gomail.WithDialContextFunc(dial)(sender.client); err != nil {
		return nil, fmt.Errorf("guard SMTP dialer: %w", err)
	}
	return sender, nil
}

// ErrPrivateAddress: the mail server's name points into a private network.
var ErrPrivateAddress = errors.New("the mail server is not on the public internet")

var sharedAddresses = netip.MustParsePrefix("100.64.0.0/10")

func isPublic(ip netip.Addr) bool {
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !sharedAddresses.Contains(ip)
}

// outcome of one try with a CPO's own mailbox.
type outcome int

const (
	sent outcome = iota
	// notSent: the server never took the mail, so it is safe to send again.
	notSent
	// unclear: the connection broke after the text was on its way.
	unclear
)

func judge(message *gomail.Msg, err error) outcome {
	if err == nil || message.IsDelivered() {
		return sent
	}
	var failure *gomail.SendError
	if !errors.As(err, &failure) {
		return notSent // could not connect or sign in
	}
	switch failure.Reason {
	case gomail.ErrGetSender, gomail.ErrGetRcpts, gomail.ErrSMTPMailFrom, gomail.ErrSMTPRcptTo, gomail.ErrSMTPData, gomail.ErrConnCheck, gomail.ErrNoUnencoded:
		return notSent
	case gomail.ErrSMTPDataClose:
		// The server answered the finished mail with a refusal.
		if failure.ErrorCode() >= 400 {
			return notSent
		}
	}
	return unclear
}

// recipientRefused: the address is the problem, not the mailbox.
func recipientRefused(err error) bool {
	var failure *gomail.SendError
	return errors.As(err, &failure) && failure.Reason == gomail.ErrSMTPRcptTo
}

func (sender *SMTPSender) try(ctx context.Context, message *gomail.Msg) (outcome, error) {
	ctx, cancel := context.WithTimeout(ctx, ownTimeout)
	defer cancel()
	err := sender.client.DialAndSendWithContext(ctx, message)
	result := judge(message, err)
	if result == sent {
		err = nil
	}
	return result, err
}

// ownSender loads a CPO's own mailbox. A mailbox that can't be read never holds
// the mail back: ours sends it.
func ownSender(ctx context.Context, mailboxes Mailboxes, cpoID uuid.UUID) *SMTPSender {
	own, err := mailboxes.Sender(ctx, cpoID)
	if err != nil {
		log.Printf("CPO %s: own mailbox can't be used: %v", cpoID, err)
		return nil
	}
	return own
}

func report(ctx context.Context, mailboxes Mailboxes, cpoID uuid.UUID, err error) {
	if ctx.Err() != nil || (err != nil && recipientRefused(err)) {
		return
	}
	mailboxes.Report(ctx, cpoID, err)
}

// sendOwn sends a queued mail through the CPO's own mailbox and says whether
// it did. On any doubt ours sends it too: a sign-in code that comes twice is
// better than one that never comes.
func sendOwn(ctx context.Context, mailboxes Mailboxes, cpoID uuid.UUID, toEmail, template string, payload MessagePayload) bool {
	own := ownSender(ctx, mailboxes, cpoID)
	if own == nil {
		return false
	}
	message, err := own.build(toEmail, template, payload)
	if err != nil {
		return false // ours meets the same error and records it
	}
	result, err := own.try(ctx, message)
	report(ctx, mailboxes, cpoID, err)
	return result == sent
}

// InvoiceSender sends invoices through the CPO's own mailbox when it has one,
// else through ours. Ours takes over only when the first try certainly did not
// send: an invoice is never sent twice by itself.
type InvoiceSender struct {
	Ours      *SMTPSender
	Mailboxes Mailboxes
}

func (sender InvoiceSender) PrepareInvoice(cpoID uuid.UUID, toEmail, subject, textBody string, pdf []byte, filename, issuerDisplayName string) (func(context.Context) error, error) {
	ours, err := sender.Ours.PrepareInvoice(toEmail, subject, textBody, pdf, filename, issuerDisplayName)
	if err != nil || sender.Mailboxes == nil {
		return ours, err
	}
	return func(ctx context.Context) error {
		if own := ownSender(ctx, sender.Mailboxes, cpoID); own != nil {
			if message, err := own.invoiceMessage(toEmail, subject, textBody, pdf, filename, issuerDisplayName); err == nil {
				result, err := own.try(ctx, message)
				report(ctx, sender.Mailboxes, cpoID, err)
				switch result {
				case sent:
					return nil
				case unclear:
					return fmt.Errorf("send through the CPO's mailbox: %w", err)
				}
			}
		}
		return ours(ctx)
	}, nil
}

// ExplainFailure says in plain words why a mailbox did not send.
func ExplainFailure(err error) string {
	var (
		failure     *gomail.SendError
		unknownHost *net.DNSError
		certificate *tls.CertificateVerificationError
		refused     *textproto.Error
	)
	switch {
	case errors.Is(err, ErrPrivateAddress), errors.As(err, &unknownHost):
		return "The mail server was not found. Check its name."
	case errors.As(err, &certificate):
		return "The mail server's security certificate is not valid for that name."
	case errors.As(err, &failure):
		switch failure.Reason {
		case gomail.ErrSMTPMailFrom:
			return "The mail server refused the sender address. Use an address that belongs to this mailbox."
		case gomail.ErrSMTPRcptTo:
			return "The mail server refused to send to your own email address."
		}
		return "The mail server did not accept the email."
	case errors.As(err, &refused) && refused.Code >= 530 && refused.Code <= 539:
		return "The mail server refused the username or password. Some providers need an app password."
	case errors.Is(err, context.DeadlineExceeded):
		return "The mail server did not answer in time. Check its name and port."
	}
	return "We could not connect to the mail server. Check its name, port and password."
}
