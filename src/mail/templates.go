package mail

import (
	"bytes"
	"embed"
	"fmt"
	"html/template"
	"strings"
	texttemplate "text/template"
)

//go:embed templates/message.html.tmpl templates/message.txt.tmpl templates/semantic.html.tmpl templates/semantic.txt.tmpl
var messageTemplates embed.FS

type renderedMessage struct {
	RecipientName string
	Body          string
	mailLayout
}

// mailLayout is what the shared mail layout needs from every message.
type mailLayout struct {
	BrandName string
	// Branded is true for customer and Driver mail sent under a CPO's name.
	Branded bool
	HasLogo bool
}

func layoutFor(brand *Brand, defaultName string) mailLayout {
	if brand != nil {
		return mailLayout{BrandName: brand.Name, Branded: true, HasLogo: len(brand.LogoPNG) > 0}
	}
	if strings.TrimSpace(defaultName) == "" {
		defaultName = "TransEV CMS"
	}
	return mailLayout{BrandName: defaultName}
}

type semanticMessage struct {
	RecipientName     string
	Code              string
	ExpiresAt         string
	OccurredAt        string
	TemporaryPassword string
	CPOName           string
	Role              string
	ActionURL         string
	// RecoveryID is shown only in DRIVER_PASSWORD_RESET_OTP: the Driver app
	// has no browser reset page by default, so the Driver types it in.
	RecoveryID     string
	SupportSubject string
	SupportStatus  string
	Title          string
	Line           string
	NextStep       string
	Items          []NotificationItem
	ActionLabel    string
	mailLayout
}

// notificationTemplate is the one mail for every notification: the text comes
// with the job, so a new kind of notification needs no new template.
const notificationTemplate = "NOTIFICATION"

// durableTemplateCatalog is the single application source for template names
// that may be persisted in mail_outbox. The database CHECK in migration 000118
// (000110 plus NOTIFICATION) deliberately carries the
// same catalogue for the durable boundary.
var durableTemplateCatalog = []string{
	"LOGIN_OTP",
	"PASSWORD_RESET_OTP",
	"CUSTOMER_LOGIN_OTP",
	"CUSTOMER_SIGNUP_OTP",
	"CUSTOMER_PASSWORD_RESET_OTP",
	"CPO_ADMIN_WELCOME",
	"CPO_MEMBERSHIP_ASSIGNED",
	"PASSWORD_CHANGE_REMINDER",
	"PLATFORM_ADMIN_INVITE",
	"PLATFORM_ADMIN_GRANTED",
	"CPO_STAFF_NEW_IDENTITY",
	"CPO_STAFF_EXISTING_IDENTITY",
	"CPO_ONBOARDING_RESENT",
	"CPO_STAFF_ROLE_CHANGED",
	"CPO_STAFF_SUSPENDED",
	"CPO_STAFF_REACTIVATED",
	"CPO_STAFF_REVOKED",
	"CPO_SUBSCRIPTION_EXPIRY_WARNING",
	"CPO_SUBSCRIPTION_EXPIRED",
	"CPO_SUPPORT_TICKET_CREATED",
	"CPO_SUPPORT_TICKET_PLATFORM_REPLY",
	"CPO_SUPPORT_TICKET_RESOLVED",
	"CPO_SUPPORT_TICKET_CLOSED",
	"CPO_SUPPORT_TICKET_REOPENED",
	"CUSTOMER_CPO_SUPPORT_TICKET_CREATED",
	"CUSTOMER_CPO_SUPPORT_TICKET_REPLY",
	"CUSTOMER_CPO_SUPPORT_TICKET_STATUS_CHANGED",
	"DRIVER_SIGNUP_OTP",
	"DRIVER_LOGIN_OTP",
	"DRIVER_PASSWORD_RESET_OTP",
	"CUSTOMER_ACCOUNT_DELETED",
	notificationTemplate,
}

var legacyTemplateNames = map[string]struct{}{
	"CPO_ADMIN_WELCOME":        {},
	"CPO_MEMBERSHIP_ASSIGNED":  {},
	"PASSWORD_CHANGE_REMINDER": {},
	"PLATFORM_ADMIN_INVITE":    {},
	"PLATFORM_ADMIN_GRANTED":   {},
}

var durableTemplateNames = func() map[string]struct{} {
	names := make(map[string]struct{}, len(durableTemplateCatalog))
	for _, name := range durableTemplateCatalog {
		names[name] = struct{}{}
	}
	return names
}()

// SupportedDurableTemplateNames returns a copy so callers cannot mutate the
// authoritative application catalogue.
func SupportedDurableTemplateNames() []string {
	names := make([]string, len(durableTemplateCatalog))
	copy(names, durableTemplateCatalog)
	return names
}

func isSupportedDurableTemplate(templateName string) bool {
	_, ok := durableTemplateNames[templateName]
	return ok
}

var semanticSubjects = map[string]string{
	"LOGIN_OTP": "Your TransEV CMS sign-in code", "PASSWORD_RESET_OTP": "Reset your TransEV CMS password",
	"CUSTOMER_LOGIN_OTP": "Your charging app sign-in code", "CUSTOMER_SIGNUP_OTP": "Verify your charging account", "CUSTOMER_PASSWORD_RESET_OTP": "Reset your charging account password",
	"CPO_STAFF_NEW_IDENTITY": "Your CPO access", "CPO_STAFF_EXISTING_IDENTITY": "You have CPO access", "CPO_ONBOARDING_RESENT": "Your CPO access reminder",
	"CPO_STAFF_ROLE_CHANGED": "Your CPO role has changed", "CPO_STAFF_SUSPENDED": "Your CPO access has been suspended", "CPO_STAFF_REACTIVATED": "Your CPO access has been restored", "CPO_STAFF_REVOKED": "Your CPO access has been removed",
	"CPO_SUBSCRIPTION_EXPIRY_WARNING": "Your CPO subscription is ending soon", "CPO_SUBSCRIPTION_EXPIRED": "Your CPO subscription has expired",
	"CPO_SUPPORT_TICKET_CREATED": "Support ticket received", "CPO_SUPPORT_TICKET_PLATFORM_REPLY": "Support replied to your ticket", "CPO_SUPPORT_TICKET_RESOLVED": "Support ticket resolved", "CPO_SUPPORT_TICKET_CLOSED": "Support ticket closed", "CPO_SUPPORT_TICKET_REOPENED": "Support ticket reopened",
	"CUSTOMER_CPO_SUPPORT_TICKET_CREATED": "New customer support ticket", "CUSTOMER_CPO_SUPPORT_TICKET_REPLY": "Customer support ticket updated", "CUSTOMER_CPO_SUPPORT_TICKET_STATUS_CHANGED": "Customer support ticket status changed",
	"DRIVER_SIGNUP_OTP": "Verify your CoW driver account", "DRIVER_LOGIN_OTP": "Your CoW driver sign-in code", "DRIVER_PASSWORD_RESET_OTP": "Reset your CoW driver password",
	"CUSTOMER_ACCOUNT_DELETED": "Your charging account was deleted",
}

func renderSemanticTemplates(templateName string, data semanticMessage) (string, string, string, error) {
	subject, ok := semanticSubjects[templateName]
	if templateName == notificationTemplate {
		subject, ok = strings.Join(strings.Fields(data.Title), " "), true
	}
	if !ok {
		return "", "", "", fmt.Errorf("render semantic mail template: unknown template %q", templateName)
	}
	text, err := texttemplate.ParseFS(messageTemplates, "templates/semantic.txt.tmpl")
	if err != nil {
		return "", "", "", fmt.Errorf("parse semantic text mail template: %w", err)
	}
	html, err := template.ParseFS(messageTemplates, "templates/semantic.html.tmpl")
	if err != nil {
		return "", "", "", fmt.Errorf("parse semantic HTML mail template: %w", err)
	}
	var textBody, htmlBody bytes.Buffer
	if err := text.ExecuteTemplate(&textBody, templateName, data); err != nil {
		return "", "", "", fmt.Errorf("render semantic text mail template: %w", err)
	}
	if err := html.ExecuteTemplate(&htmlBody, templateName, data); err != nil {
		return "", "", "", fmt.Errorf("render semantic HTML mail template: %w", err)
	}
	return subject, textBody.String(), htmlBody.String(), nil
}

func renderMessageTemplates(recipientName, body string, layout mailLayout) (string, string, error) {
	if strings.TrimSpace(recipientName) == "" {
		recipientName = "there"
	}
	data := renderedMessage{RecipientName: recipientName, Body: body, mailLayout: layout}
	text, err := texttemplate.ParseFS(messageTemplates, "templates/message.txt.tmpl")
	if err != nil {
		return "", "", fmt.Errorf("parse text mail template: %w", err)
	}
	html, err := template.ParseFS(messageTemplates, "templates/message.html.tmpl", "templates/semantic.html.tmpl")
	if err != nil {
		return "", "", fmt.Errorf("parse HTML mail template: %w", err)
	}
	var textBody, htmlBody bytes.Buffer
	if err := text.Execute(&textBody, data); err != nil {
		return "", "", fmt.Errorf("render text mail template: %w", err)
	}
	if err := html.Execute(&htmlBody, data); err != nil {
		return "", "", fmt.Errorf("render HTML mail template: %w", err)
	}
	return textBody.String(), htmlBody.String(), nil
}
