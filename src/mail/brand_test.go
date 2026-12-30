package mail

import (
	"bytes"
	"context"
	"errors"
	"net/mail"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
)

func TestCodesGoBeforeOtherMailAndNotificationsLast(t *testing.T) {
	t.Parallel()
	for template, want := range map[string]int{
		"LOGIN_OTP": 1, "PASSWORD_RESET_OTP": 1, "CUSTOMER_LOGIN_OTP": 1, "CUSTOMER_SIGNUP_OTP": 1,
		"CUSTOMER_PASSWORD_RESET_OTP": 1, "DRIVER_LOGIN_OTP": 1, "DRIVER_PASSWORD_RESET_OTP": 1,
		"CPO_STAFF_NEW_IDENTITY": 5, "CUSTOMER_ACCOUNT_DELETED": 5, "NOTIFICATION": 7,
	} {
		if got := templatePriority(template); got != want {
			t.Errorf("priority of %s = %d, want %d", template, got, want)
		}
	}
}

func TestOnlyCustomerAndDriverMailIsBranded(t *testing.T) {
	t.Parallel()
	cpoID, userID := uuid.New(), uuid.New()
	for name, test := range map[string]struct {
		job  models.MailOutbox
		want bool
	}{
		"customer code":          {models.MailOutbox{CPOID: &cpoID, Template: "CUSTOMER_LOGIN_OTP"}, true},
		"driver code":            {models.MailOutbox{CPOID: &cpoID, Template: "DRIVER_LOGIN_OTP"}, true},
		"support reply customer": {models.MailOutbox{CPOID: &cpoID, Template: "CUSTOMER_CPO_SUPPORT_TICKET_REPLY"}, true},
		"support reply staff":    {models.MailOutbox{CPOID: &cpoID, UserID: &userID, Template: "CUSTOMER_CPO_SUPPORT_TICKET_REPLY"}, false},
		"staff mail":             {models.MailOutbox{CPOID: &cpoID, Template: "CPO_STAFF_NEW_IDENTITY"}, false},
		"no CPO":                 {models.MailOutbox{Template: "CUSTOMER_LOGIN_OTP"}, false},
	} {
		if got := isCustomerFacing(test.job); got != test.want {
			t.Errorf("%s: branded = %v, want %v", name, got, test.want)
		}
	}
}

func TestBrandProblemNeverHoldsMailBack(t *testing.T) {
	t.Parallel()
	cpoID := uuid.New()
	job := models.MailOutbox{ID: uuid.New(), CPOID: &cpoID, Template: "CUSTOMER_LOGIN_OTP"}
	broken := errors.New("logo missing")
	worker := (&Worker{}).WithBrands(func(context.Context, uuid.UUID) (Brand, error) { return Brand{Name: "Sunrise"}, broken })
	if brand := worker.brandFor(context.Background(), job); brand == nil || brand.Name != "Sunrise" || brand.LogoPNG != nil {
		t.Fatalf("brand without a readable logo = %#v, want the name alone", brand)
	}
	worker.WithBrands(func(context.Context, uuid.UUID) (Brand, error) { return Brand{}, broken })
	if brand := worker.brandFor(context.Background(), job); brand != nil {
		t.Fatalf("unreadable brand = %#v, want our own name", brand)
	}
}

func composeTestMail(t *testing.T, template string, payload MessagePayload) string {
	t.Helper()
	sender, err := NewSMTPSender(config.Mail{Host: "smtp.example.invalid", Port: 465, UseSSL: true,
		FromAddress: "team@example.invalid", FromName: "TransEV CMS", DisplayLocation: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	subject, text, html, err := renderSemanticMessage(template, payload, sender.mailConfig)
	if err != nil {
		t.Fatal(err)
	}
	message, err := sender.compose("customer@example.invalid", subject, text, html, payload.Brand)
	if err != nil {
		t.Fatal(err)
	}
	var raw bytes.Buffer
	if _, err := message.WriteTo(&raw); err != nil {
		t.Fatal(err)
	}
	return raw.String()
}

func TestCustomerMailCarriesCPONameAndLogo(t *testing.T) {
	t.Parallel()
	payload := MessagePayload{RecipientName: "Asha", Code: "123456", ExpiresAt: time.Now(),
		Brand: &Brand{Name: `Sunrise "EV" \ Mobility` + "\r\nBcc: x@example.invalid", LogoPNG: []byte("png-bytes")}}
	raw := composeTestMail(t, "CUSTOMER_LOGIN_OTP", payload)
	parsed, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	from, err := mail.ParseAddress(parsed.Header.Get("From"))
	if err != nil || from.Address != "team@example.invalid" || !strings.HasPrefix(from.Name, "Sunrise EV Mobility") || parsed.Header.Get("Bcc") != "" {
		t.Fatalf("From = %#v, Bcc = %q, err = %v", from, parsed.Header.Get("Bcc"), err)
	}
	for _, want := range []string{"multipart/related", "Content-Id: <cpo-logo>", "cid:cpo-logo", "image/png"} {
		if !strings.Contains(raw, want) {
			t.Errorf("branded mail lacks %q", want)
		}
	}
}

func TestStaffMailStaysUnderOurName(t *testing.T) {
	t.Parallel()
	raw := composeTestMail(t, "LOGIN_OTP", MessagePayload{Code: "123456", ExpiresAt: time.Now()})
	if !strings.Contains(raw, `"TransEV CMS" <team@example.invalid>`) || strings.Contains(raw, "cpo-logo") {
		t.Fatalf("staff mail is branded: %s", raw)
	}
}

func TestSignInMailWithoutLinkShowsNoDeadButton(t *testing.T) {
	t.Parallel()
	_, text, html, err := renderSemanticMessage("CUSTOMER_LOGIN_OTP",
		MessagePayload{Code: "123456", ExpiresAt: time.Now()}, config.Mail{DisplayLocation: time.UTC})
	if err != nil || strings.Contains(html, "<a ") || strings.Contains(text, "Continue sign-in") {
		t.Fatalf("mail without a link still offers one: text %q html %q err %v", text, html, err)
	}
}

func TestNotificationMailUsesItsOwnText(t *testing.T) {
	t.Parallel()
	payload := MessagePayload{RecipientName: "Asha", Title: "Charger\noffline", Line: "Charger <12> is offline.",
		NextStep: "Check its internet.", ActionURL: "https://cms.example/alerts"}
	subject, text, html, err := renderSemanticMessage("NOTIFICATION", payload, config.Mail{DisplayLocation: time.UTC})
	if err != nil || subject != "Charger offline" {
		t.Fatalf("subject = %q, err = %v", subject, err)
	}
	for _, want := range []string{payload.Line, payload.NextStep, payload.ActionURL} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q: %q", want, text)
		}
	}
	if !strings.Contains(html, "Charger &lt;12&gt; is offline.") || !strings.Contains(html, ">Open</a>") {
		t.Errorf("html = %q", html)
	}
	payload.NextStep, payload.ActionURL = "", ""
	if _, text, html, err = renderSemanticMessage("NOTIFICATION", payload, config.Mail{DisplayLocation: time.UTC}); err != nil ||
		strings.Contains(text+html, "What to do next") || strings.Contains(text+html, "Open") {
		t.Errorf("optional parts are not optional: %q %q %v", text, html, err)
	}
}
