package cpomailbox

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/office"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport/smtpsink"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport/tenantfixture"
	"gorm.io/gorm"
)

func TestMain(m *testing.M) { os.Exit(smtpsink.Trust(m)) }

func refused(t *testing.T, err error, code string) {
	t.Helper()
	var apiErr *auth.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != code {
		t.Fatalf("error = %v, want %s", err, code)
	}
}

func setup(t *testing.T) (*Service, *smtpsink.Sink, *gorm.DB) {
	database := tenantfixture.OpenDatabase(t)
	box, err := security.NewSecretBox("test", []byte(strings.Repeat("k", 32)))
	tenantfixture.Must(t, err)
	teller := office.NewService(database, operationalrealtime.New(database, config.Platform{EventRetention: time.Hour}), nil, nil)
	service := NewService(database, box, config.Mail{Enabled: true, FromName: "TransEV", DisplayLocation: time.UTC}, teller)
	sink := smtpsink.Start(t)
	service.connect = func(cfg config.Mail) (*cmsmail.SMTPSender, error) {
		cfg.Host, cfg.Port, cfg.UseSSL, cfg.UseTLS = "localhost", sink.Port, true, false
		return cmsmail.NewSMTPSender(cfg)
	}
	return service, sink, database
}

func TestMailboxIsTestedBeforeItIsSaved(t *testing.T) {
	service, sink, database := setup(t)
	ctx, tenant := context.Background(), tenantfixture.New(t, database)
	owner, viewer := tenant.Staff(t, constants.CPORoleOwner), tenant.Staff(t, constants.CPORoleViewer)
	request := Request{Host: " SMTP.Sunrise.example ", Port: 465, Username: "hello@sunrise.example", Password: "secret one", FromAddress: "hello@sunrise.example"}

	_, err := service.Put(ctx, viewer, request)
	refused(t, err, "cpo_permission_denied")
	for name, change := range map[string]func(*Request){
		"port": func(r *Request) { r.Port = 25 }, "ip": func(r *Request) { r.Host = "10.0.0.1:25" }, "from": func(r *Request) { r.FromAddress = "Me <me@x.example>" },
		"no password": func(r *Request) { r.Password = "" }, "username": func(r *Request) { r.Username = " " },
	} {
		bad := request
		change(&bad)
		if _, err := service.Put(ctx, owner, bad); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	sink.Break(smtpsink.RefuseLogin)
	_, err = service.Put(ctx, owner, request)
	refused(t, err, "mailbox_test_failed")
	if view, err := service.Get(ctx, owner); err != nil || view.Connected {
		t.Fatalf("after a failed test: %+v %v, want nothing saved", view, err)
	}
	sink.Break("")
	view, err := service.Put(ctx, owner, request)
	tenantfixture.Must(t, err)
	if !view.Connected || !view.Working || view.Host != "smtp.sunrise.example" || len(sink.Mails()) != 1 || !strings.Contains(sink.Mails()[0], "Your mailbox works") {
		t.Fatalf("saved %+v, mails %d", view, len(sink.Mails()))
	}

	// The saved password is reused only for the same server and username.
	request.Password, request.FromAddress = "", "info@sunrise.example"
	if view, err = service.Put(ctx, owner, request); err != nil || view.FromAddress != "info@sunrise.example" {
		t.Fatalf("change of address: %+v %v", view, err)
	}
	request.Host = "smtp.elsewhere.example"
	_, err = service.Put(ctx, owner, request)
	refused(t, err, "invalid_mailbox")

	tenantfixture.Must(t, service.Delete(ctx, owner))
	refused(t, service.Delete(ctx, owner), "mailbox_not_connected")
	if sender, err := service.Sender(ctx, tenant.CPOID); sender != nil || err != nil {
		t.Fatalf("after removal: %v %v", sender, err)
	}
}

func TestBrokenMailboxIsSetAsideAndTheOfficeToldOnce(t *testing.T) {
	service, sink, database := setup(t)
	ctx, tenant := context.Background(), tenantfixture.New(t, database)
	owner := tenant.Staff(t, constants.CPORoleOwner)
	_, err := service.Put(ctx, owner, Request{Host: "smtp.sunrise.example", Port: 587, Username: "u", Password: "p", FromAddress: "u@sunrise.example"})
	tenantfixture.Must(t, err)

	told := func() (count int64) {
		tenantfixture.Must(t, database.Table("office_messages").Where("cpo_id = ? AND kind = 'MAILBOX_STOPPED'", tenant.CPOID).Count(&count).Error)
		return count
	}
	broken := errors.New("no answer")
	// A success in between starts the count again.
	for _, failure := range []error{broken, broken, nil, broken, broken} {
		service.Report(ctx, tenant.CPOID, failure)
	}
	if sender, err := service.Sender(ctx, tenant.CPOID); sender == nil || err != nil || told() != 0 {
		t.Fatalf("too early: %v %v told %d", sender, err, told())
	}
	service.Report(ctx, tenant.CPOID, broken)
	service.Report(ctx, tenant.CPOID, broken)
	if sender, err := service.Sender(ctx, tenant.CPOID); sender != nil || err != nil || told() != 1 {
		t.Fatalf("after 3 failures: %v %v told %d", sender, err, told())
	}
	view, err := service.Get(ctx, owner)
	if err != nil || view.Working || view.Problem == "" || view.FailedAt == nil {
		t.Fatalf("view = %+v %v", view, err)
	}
	sink.Break(smtpsink.RefuseLogin)
	_, err = service.TestAgain(ctx, owner)
	refused(t, err, "mailbox_test_failed")
	sink.Break("")
	if view, err = service.TestAgain(ctx, owner); err != nil || !view.Working || view.Problem != "" {
		t.Fatalf("test again: %+v %v", view, err)
	}
	if sender, err := service.Sender(ctx, tenant.CPOID); sender == nil || err != nil {
		t.Fatalf("restored mailbox: %v %v", sender, err)
	}
}
