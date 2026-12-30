package mail

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"net/netip"
	"slices"
	"strings"
	"unicode"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	gomail "github.com/wneessen/go-mail"
)

type SMTPSender struct {
	// connect makes a client for one send: the way to sign in keeps its place in
	// the talk with the server, so two sends at once can't share it.
	connect     func() (*gomail.Client, error)
	fromAddress string
	fromName    string
	mailConfig  config.Mail
}

func NewSMTPSender(cfg config.Mail) (*SMTPSender, error) {
	return newSender(cfg, nil)
}

// newSender: allowed, when set, says which addresses may be reached.
func newSender(cfg config.Mail, allowed func(netip.Addr) bool) (*SMTPSender, error) {
	options := []gomail.Option{
		gomail.WithPort(cfg.Port),
		gomail.WithDialContextFunc(dialer(cfg.Host, cfg.UseSSL, allowed)),
	}
	if cfg.SendTimeout > 0 {
		options = append(options, gomail.WithTimeout(cfg.SendTimeout))
	}
	switch {
	case cfg.UseSSL && !cfg.UseTLS:
		options = append(options, gomail.WithSSL())
	case cfg.UseTLS && !cfg.UseSSL:
		options = append(options, gomail.WithTLSPortPolicy(gomail.TLSMandatory))
	default:
		return nil, errors.New(
			"exactly one SMTP transport must be enabled: STARTTLS or implicit SSL",
		)
	}
	connect := func() (*gomail.Client, error) {
		all := slices.Clone(options)
		if cfg.Username != "" {
			all = append(all, gomail.WithSMTPAuthCustom(&signIn{username: cfg.Username, password: cfg.Password, host: cfg.Host}))
		}
		client, err := gomail.NewClient(cfg.Host, all...)
		if err != nil {
			return nil, fmt.Errorf("create SMTP client: %w", err)
		}
		client.SetLogAuthData(false)
		return client, nil
	}
	if _, err := connect(); err != nil {
		return nil, err
	}
	return &SMTPSender{
		connect:     connect,
		fromAddress: cfg.FromAddress,
		fromName:    cfg.FromName,
		mailConfig:  cfg,
	}, nil
}

func (sender *SMTPSender) deliver(ctx context.Context, message *gomail.Msg) error {
	client, err := sender.connect()
	if err != nil {
		return err
	}
	return client.DialAndSendWithContext(ctx, message)
}

func (sender *SMTPSender) SendMessage(
	ctx context.Context,
	toEmail string,
	template string,
	payload MessagePayload,
) error {
	message, err := sender.build(toEmail, template, payload)
	if err != nil {
		return err
	}
	if err := sender.deliver(ctx, message); err != nil {
		return fmt.Errorf("send SMTP message: %w", err)
	}
	return nil
}

// build renders one mail.
func (sender *SMTPSender) build(toEmail, template string, payload MessagePayload) (*gomail.Msg, error) {
	var subject, textBody, htmlBody string
	var err error
	if isLegacyTemplate(template) {
		subject, textBody, err = renderMessageContent(template, payload)
		if err == nil {
			textBody, htmlBody, err = renderMessageTemplates(payload.RecipientName, textBody, layoutFor(payload.Brand, sender.fromName))
		}
	} else {
		subject, textBody, htmlBody, err = renderSemanticMessage(template, payload, sender.mailConfig)
	}
	if err != nil {
		return nil, err
	}
	return sender.compose(toEmail, subject, textBody, htmlBody, payload.Brand)
}

// compose builds the mail. Under a CPO's brand the visible sender is the CPO;
// the address stays ours.
func (sender *SMTPSender) compose(toEmail, subject, textBody, htmlBody string, brand *Brand) (*gomail.Msg, error) {
	fromName := sender.fromName
	if brand != nil {
		fromName = visibleFromName(brand.Name, sender.fromName)
	}
	message := gomail.NewMsg()
	if err := message.FromFormat(fromName, sender.fromAddress); err != nil {
		return nil, fmt.Errorf("set mail sender: %w", err)
	}
	if err := message.To(toEmail); err != nil {
		return nil, fmt.Errorf("set mail recipient: %w", err)
	}

	message.Subject(subject)
	message.SetBodyString(gomail.TypeTextPlain, textBody)
	message.AddAlternativeString(gomail.TypeTextHTML, htmlBody)
	if brand != nil && len(brand.LogoPNG) > 0 {
		if err := message.EmbedReader("logo.png", bytes.NewReader(brand.LogoPNG),
			gomail.WithFileContentID("<"+logoContentID+">"), gomail.WithFileContentType("image/png")); err != nil {
			return nil, fmt.Errorf("embed mail logo: %w", err)
		}
	}
	return message, nil
}

// PreparedInvoice is already fully MIME-validated before an SMTP connection is
// attempted. A later Send error remains intentionally ambiguous to callers.
type PreparedInvoice struct {
	sender  *SMTPSender
	message *gomail.Msg
}

func (prepared *PreparedInvoice) Send(ctx context.Context) error {
	if err := prepared.sender.deliver(ctx, prepared.message); err != nil {
		return fmt.Errorf("send SMTP message: %w", err)
	}
	return nil
}

// PrepareInvoice completes all deterministic recipient, MIME, HTML escaping,
// and attachment work before the caller crosses the irreversible SMTP boundary.
func (sender *SMTPSender) PrepareInvoice(
	toEmail string,
	subject string,
	textBody string,
	pdf []byte,
	filename string,
	issuerDisplayName string,
) (func(context.Context) error, error) {
	message, err := sender.invoiceMessage(toEmail, subject, textBody, pdf, filename, issuerDisplayName)
	if err != nil {
		return nil, err
	}
	prepared := &PreparedInvoice{sender: sender, message: message}
	return prepared.Send, nil
}

func (sender *SMTPSender) invoiceMessage(toEmail, subject, textBody string, pdf []byte, filename, issuerDisplayName string) (*gomail.Msg, error) {
	if len(pdf) == 0 || !strings.HasSuffix(strings.ToLower(filename), ".pdf") {
		return nil, errors.New("invoice attachment is invalid")
	}
	message := gomail.NewMsg()
	if err := message.FromFormat(visibleFromName(issuerDisplayName, sender.fromName), sender.fromAddress); err != nil {
		return nil, fmt.Errorf("set mail sender: %w", err)
	}
	if err := message.To(toEmail); err != nil {
		return nil, fmt.Errorf("set mail recipient: %w", err)
	}
	message.Subject(subject)
	message.SetBodyString(gomail.TypeTextPlain, textBody)
	message.AddAlternativeString(gomail.TypeTextHTML, "<p>"+strings.ReplaceAll(html.EscapeString(textBody), "\n", "<br>"+"\n")+"</p>")
	if err := message.AttachReader(filename, bytes.NewReader(pdf)); err != nil {
		return nil, fmt.Errorf("attach invoice PDF: %w", err)
	}
	return message, nil
}

// visibleFromName keeps the authenticated SMTP address unchanged while using
// the CPO's commercial identity in clients that display a sender name. Quotes,
// backslashes and control characters would make the From header invalid and
// stop the mail, so they are left out.
func visibleFromName(cpoName, transportFromName string) string {
	cleaned := strings.Map(func(r rune) rune {
		switch {
		case r == '"' || r == '\\' || r == unicode.ReplacementChar:
			return -1
		case unicode.IsControl(r):
			return ' '
		}
		return r
	}, cpoName)
	if name := strings.Join(strings.Fields(cleaned), " "); name != "" {
		return name
	}
	return transportFromName
}

// renderMessageContent is retained solely for previously queued legacy jobs
// and older unit callers. New SMTP delivery uses renderSemanticMessage.
func renderMessageContent(template string, payload MessagePayload) (string, string, error) {
	if err := validateMessagePayload(template, payload); err != nil {
		return "", "", err
	}
	subject := "Your TransEV CMS verification code"
	body := ""
	switch template {
	case "LOGIN_OTP":
		subject = "Your TransEV CMS sign-in code"
		body = fmt.Sprintf(
			"Use %s to sign in to your TransEV CMS account. It expires at %s.",
			payload.Code,
			payload.ExpiresAt.UTC().Format("02 Jan 2006 15:04 UTC"),
		)
	case "CUSTOMER_LOGIN_OTP":
		subject = "Your charging app sign-in code"
		body = fmt.Sprintf(
			"Use %s to sign in to your charging account. It expires at %s.",
			payload.Code,
			payload.ExpiresAt.UTC().Format("02 Jan 2006 15:04 UTC"),
		)
	case "CUSTOMER_PASSWORD_RESET_OTP":
		subject = "Reset your charging account password"
		body = fmt.Sprintf(
			"Use code %s and recovery ID %s to reset your charging account password. They expire at %s.",
			payload.Code,
			payload.ChallengeID,
			payload.ExpiresAt.UTC().Format("02 Jan 2006 15:04 UTC"),
		)
	case "CUSTOMER_SIGNUP_OTP":
		subject = "Verify your charging account"
		body = fmt.Sprintf(
			"Use %s to verify your charging account. It expires at %s.",
			payload.Code,
			payload.ExpiresAt.UTC().Format("02 Jan 2006 15:04 UTC"),
		)
	case "PASSWORD_RESET_OTP":
		subject = "Reset your TransEV CMS password"
		body = fmt.Sprintf(
			"Use code %s and recovery ID %s to reset your password. They expire at %s.",
			payload.Code,
			payload.ChallengeID,
			payload.ExpiresAt.UTC().Format("02 Jan 2006 15:04 UTC"),
		)
	case "CPO_ADMIN_WELCOME":
		subject = "Your TransEV CMS CPO administrator account"
		body = fmt.Sprintf(
			"You have been assigned as an administrator for %s.\n\nCPO ID: %s\nTemporary password: %s\nOnboarding app ID: %s\n\nThis password does not expire, but you must change it after signing in before using tenant operations.",
			payload.CPOName,
			payload.CPOID,
			payload.TemporaryPassword,
			payload.CPOAppID,
		)
	case "PLATFORM_ADMIN_INVITE":
		subject = "Your TransEV CMS platform administrator account"
		body = fmt.Sprintf(
			"You have been invited as a platform administrator for TransEV CMS.\n\nTemporary password: %s\n\nChange this password after signing in.",
			payload.TemporaryPassword,
		)
	case "PLATFORM_ADMIN_GRANTED":
		subject = "TransEV CMS platform administrator access granted"
		body = "Platform administrator authority has been granted to your existing TransEV CMS identity. Sign in with your existing password."
	case "CPO_MEMBERSHIP_ASSIGNED":
		subject = "You were added to a TransEV CMS CPO"
		body = fmt.Sprintf(
			"Your existing TransEV CMS identity was assigned as an administrator for %s.\n\nCPO ID: %s\nOnboarding app ID: %s\nUse your existing password to sign in after the CPO is activated.",
			payload.CPOName,
			payload.CPOID,
			payload.CPOAppID,
		)
	case "CPO_ONBOARDING_RESENT":
		subject = "Your TransEV CMS CPO access details"
		body = fmt.Sprintf(
			"Your administrator access details for %s are below.\n\nCPO ID: %s\nCurrent app ID: %s\n\nUse your existing TransEV CMS password. If you do not know it, use the password-recovery flow; passwords are never resent by email.",
			payload.CPOName,
			payload.CPOID,
			payload.CPOAppID,
		)
	case "PASSWORD_CHANGE_REMINDER":
		subject = "Change your temporary TransEV CMS password"
		body = "Your account is still using its temporary password. Change it now from the authenticated password-change screen before using tenant operations."
	default:
		return "", "", fmt.Errorf("render mail template: unknown template %q", template)
	}
	return subject, body, nil
}

func renderSemanticMessage(template string, payload MessagePayload, cfg config.Mail) (string, string, string, error) {
	if err := validateMessagePayload(template, payload); err != nil {
		return "", "", "", err
	}
	name := strings.TrimSpace(payload.RecipientName)
	if name == "" {
		name = "there"
	}
	expires := payload.ExpiresAt.In(cfg.DisplayLocation).Format("02 Jan 2006, 3:04 PM MST")
	occurred := payload.OccurredAt.In(cfg.DisplayLocation).Format("02 Jan 2006, 3:04 PM MST")
	link := payload.ActionURL
	if link == "" && payload.ChallengeID != "" {
		var err error
		switch template {
		case "LOGIN_OTP":
			link, err = config.BuildActionURL(cfg.Frontend.AdminLoginVerifyTemplate, map[string]string{"challenge_id": payload.ChallengeID}, "challenge_id")
		case "PASSWORD_RESET_OTP":
			link, err = config.BuildActionURL(cfg.Frontend.AdminPasswordResetTemplate, map[string]string{"challenge_id": payload.ChallengeID}, "challenge_id")
		case "CUSTOMER_LOGIN_OTP":
			link, err = config.BuildActionURL(cfg.Frontend.CustomerLoginVerifyTemplate, map[string]string{"challenge_id": payload.ChallengeID}, "challenge_id")
		case "CUSTOMER_SIGNUP_OTP":
			link, err = config.BuildActionURL(cfg.Frontend.CustomerSignupVerifyTemplate, map[string]string{"challenge_id": payload.ChallengeID}, "challenge_id")
		case "CUSTOMER_PASSWORD_RESET_OTP":
			link, err = config.BuildActionURL(cfg.Frontend.CustomerPasswordResetTemplate, map[string]string{"challenge_id": payload.ChallengeID}, "challenge_id")
		case "DRIVER_PASSWORD_RESET_OTP":
			// The link is optional: without DRIVER_PASSWORD_RESET_URL_TEMPLATE
			// the Driver types the recovery ID shown in the mail.
			if strings.TrimSpace(cfg.Frontend.DriverPasswordResetTemplate) != "" {
				link, err = config.BuildActionURL(cfg.Frontend.DriverPasswordResetTemplate, map[string]string{"challenge_id": payload.ChallengeID}, "challenge_id")
			}
		}
		if err != nil {
			return "", "", "", err
		}
	}
	if link == "" && (template == "CPO_SUBSCRIPTION_EXPIRY_WARNING" || template == "CPO_SUBSCRIPTION_EXPIRED") {
		link = cfg.Frontend.CPOSubscriptionURL
	}
	actionLabel := "Continue"
	if template == notificationTemplate {
		actionLabel = "Open"
	}
	return renderSemanticTemplates(template, semanticMessage{
		mailLayout: layoutFor(payload.Brand, cfg.FromName), ActionLabel: actionLabel,
		Title: payload.Title, Line: payload.Line, NextStep: payload.NextStep, Items: payload.Items,
		RecipientName: name, Code: payload.Code, ExpiresAt: expires, OccurredAt: occurred,
		TemporaryPassword: payload.TemporaryPassword, CPOName: payload.CPOName,
		Role: roleName(payload.Role), ActionURL: link, SupportSubject: payload.SupportSubject,
		RecoveryID:    driverRecoveryID(template, payload.ChallengeID),
		SupportStatus: payload.SupportStatus,
	})
}

// driverRecoveryID keeps the challenge ID out of every mail except the Driver
// reset mail, which must show it (the Driver reset API needs it and
// /driver/auth/password/forgot never returns it).
func driverRecoveryID(template, challengeID string) string {
	if template != "DRIVER_PASSWORD_RESET_OTP" {
		return ""
	}
	return challengeID
}

func isLegacyTemplate(template string) bool {
	_, ok := legacyTemplateNames[template]
	return ok
}

func roleName(role string) string {
	switch strings.ToUpper(strings.TrimSpace(role)) {
	case "OPERATOR":
		return "Operator"
	case "VIEWER":
		return "Viewer"
	case "OWNER":
		return "Owner"
	default:
		return "Administrator"
	}
}
