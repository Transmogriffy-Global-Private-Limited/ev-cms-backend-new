// Package cpomailbox owns a CPO's own SMTP mailbox (migration 000122).
// Customer and Driver mail goes out through it. When it fails, ours sends the
// mail at once; after failLimit failures in a row it is set aside, the office
// is told once, and ours sends everything until staff test it again.
package cpomailbox

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/mail"
	"regexp"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/office"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	// failLimit is how many failures in a row set a mailbox aside.
	failLimit   = 3
	testTimeout = 20 * time.Second

	portSSL      = 465
	portSTARTTLS = 587
)

type mailboxRow struct {
	CPOID              uuid.UUID `gorm:"column:cpo_id;primaryKey"`
	Host               string
	Port               int
	Username           string
	FromAddress        string
	PasswordCiphertext []byte
	EncryptionKeyID    string
	IsWorking          bool
	FailureCount       int
	FailedAt           *time.Time
	FailureReason      string
	UpdatedByUserID    *uuid.UUID
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

func (mailboxRow) TableName() string { return "cpo_mailboxes" }

// Request connects a mailbox. An empty password keeps the saved one, but only
// for the same server and username.
type Request struct {
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Username    string `json:"username"`
	Password    string `json:"password"`
	FromAddress string `json:"from_address"`
}

// View is the settings screen. The password is never shown. Connected false
// means every mail goes out from our mailbox. Working false means theirs
// stopped and ours has taken over; Problem says why in plain words.
type View struct {
	Connected   bool       `json:"connected"`
	Working     bool       `json:"working"`
	Host        string     `json:"host"`
	Port        int        `json:"port"`
	Username    string     `json:"username"`
	FromAddress string     `json:"from_address"`
	Problem     string     `json:"problem"`
	FailedAt    *time.Time `json:"failed_at"`
	UpdatedAt   *time.Time `json:"updated_at"`
}

// OfficeTeller puts a message in the office's bell list (src/office).
type OfficeTeller interface {
	Tell(tx *gorm.DB, message office.Message) error
}

type Service struct {
	database *gorm.DB
	box      *security.SecretBox
	office   OfficeTeller
	base     config.Mail
	now      func() time.Time
	// connect is replaced in tests only: a real mailbox is on the internet.
	connect func(config.Mail) (*cmsmail.SMTPSender, error)
}

// NewService builds the service. base is our own mail setup: its layout and
// links stay the same whoever sends.
func NewService(database *gorm.DB, box *security.SecretBox, base config.Mail, teller OfficeTeller) *Service {
	return &Service{database: database, box: box, office: teller, base: base, connect: cmsmail.NewCPOSender, now: func() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }}
}

func apiError(status int, code, message string) error {
	return &auth.APIError{Status: status, Code: code, Message: message}
}

var (
	errDenied  = apiError(http.StatusForbidden, "cpo_permission_denied", "You do not have access to the mailbox settings.")
	errNone    = apiError(http.StatusNotFound, "mailbox_not_connected", "No mailbox is connected.")
	errMailOff = apiError(http.StatusServiceUnavailable, "mail_unavailable", "Email is switched off on this server.")
)

func (service *Service) authorize(ctx context.Context, principal auth.Principal, permission string) (uuid.UUID, error) {
	if principal.Scope != constants.AuthScopeCPO || principal.CPOID == nil {
		return uuid.Nil, errDenied
	}
	_, allowed, err := auth.EvaluateCPOPermission(ctx, service.database.WithContext(ctx), principal, permission)
	if err != nil {
		return uuid.Nil, auth.CPOAuthorizationError(err)
	}
	if !allowed {
		return uuid.Nil, errDenied
	}
	return *principal.CPOID, nil
}

func (service *Service) load(ctx context.Context, cpoID uuid.UUID) (*mailboxRow, error) {
	var rows []mailboxRow
	if err := service.database.WithContext(ctx).Where("cpo_id = ?", cpoID).Limit(1).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load CPO mailbox: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return &rows[0], nil
}

func toView(row *mailboxRow) View {
	if row == nil {
		return View{}
	}
	updated := row.UpdatedAt.UTC()
	view := View{Connected: true, Working: row.IsWorking, Host: row.Host, Port: row.Port, Username: row.Username, FromAddress: row.FromAddress, UpdatedAt: &updated}
	if !row.IsWorking {
		view.Problem = row.FailureReason
		if row.FailedAt != nil {
			at := row.FailedAt.UTC()
			view.FailedAt = &at
		}
	}
	return view
}

// Get answers the settings screen.
func (service *Service) Get(ctx context.Context, principal auth.Principal) (View, error) {
	cpoID, err := service.authorize(ctx, principal, cpopermissions.SettingsRead)
	if err != nil {
		return View{}, err
	}
	row, err := service.load(ctx, cpoID)
	return toView(row), err
}

var hostName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

func bare(address string) bool {
	parsed, err := mail.ParseAddress(address)
	return err == nil && parsed.Address == address && len(address) <= 254
}

func checked(request Request) (Request, error) {
	request.Host = strings.ToLower(strings.TrimSpace(request.Host))
	request.Username, request.FromAddress = strings.TrimSpace(request.Username), strings.TrimSpace(request.FromAddress)
	invalid := func(message string) (Request, error) {
		return Request{}, apiError(http.StatusBadRequest, "invalid_mailbox", message)
	}
	switch {
	case len(request.Host) > 253 || !hostName.MatchString(request.Host):
		return invalid("Enter the mail server's name, such as smtp.example.com.")
	case request.Port != portSSL && request.Port != portSTARTTLS:
		return invalid("Use port 465 or 587. Your mail provider's help page says which.")
	case request.Username == "" || len(request.Username) > 254 || strings.ContainsAny(request.Username, "\r\n"):
		return invalid("Enter the mailbox username. It is usually the full email address.")
	case len(request.Password) > 500:
		return invalid("The password is too long.")
	case !bare(request.FromAddress):
		return invalid("Enter the address the emails should come from.")
	}
	return request, nil
}

func aad(cpoID uuid.UUID) []byte { return []byte("ev-cms-cpo-mailbox:" + cpoID.String()) }

// Put connects or changes the mailbox. A test mail goes to the person's own
// address first; when that fails nothing is saved and the answer says why.
func (service *Service) Put(ctx context.Context, principal auth.Principal, request Request) (View, error) {
	cpoID, err := service.authorize(ctx, principal, cpopermissions.SettingsManage)
	if err != nil {
		return View{}, err
	}
	if request, err = checked(request); err != nil {
		return View{}, err
	}
	old, err := service.load(ctx, cpoID)
	if err != nil {
		return View{}, err
	}
	if request.Password == "" {
		// The saved password never goes to another server than the one it is for.
		if old == nil || old.Host != request.Host || old.Port != request.Port || old.Username != request.Username {
			return View{}, apiError(http.StatusBadRequest, "invalid_mailbox", "Enter the mailbox password.")
		}
		if request.Password, err = service.password(*old); err != nil {
			return View{}, err
		}
	}
	if err := service.test(ctx, cpoID, principal, request); err != nil {
		return View{}, err
	}
	ciphertext, err := service.box.Seal([]byte(request.Password), aad(cpoID))
	if err != nil {
		return View{}, fmt.Errorf("encrypt mailbox password: %w", err)
	}
	now := service.now()
	row := mailboxRow{CPOID: cpoID, Host: request.Host, Port: request.Port, Username: request.Username, FromAddress: request.FromAddress, PasswordCiphertext: ciphertext,
		EncryptionKeyID: service.box.KeyID(), IsWorking: true, UpdatedByUserID: &principal.UserID, CreatedAt: now, UpdatedAt: now}
	err = service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "cpo_id"}}, DoUpdates: clause.AssignmentColumns([]string{"host", "port", "username", "from_address",
			"password_ciphertext", "encryption_key_id", "is_working", "failure_count", "failed_at", "failure_reason", "updated_by_user_id", "updated_at"})}).Create(&row).Error; err != nil {
			return fmt.Errorf("save CPO mailbox: %w", err)
		}
		return service.audit(tx, principal, "CPO_MAILBOX_CONNECTED", row)
	})
	if err != nil {
		return View{}, err
	}
	return toView(&row), nil
}

// TestAgain tries the saved mailbox and, when it works, sends through it
// again.
func (service *Service) TestAgain(ctx context.Context, principal auth.Principal) (View, error) {
	cpoID, err := service.authorize(ctx, principal, cpopermissions.SettingsManage)
	if err != nil {
		return View{}, err
	}
	row, err := service.load(ctx, cpoID)
	if err != nil {
		return View{}, err
	}
	if row == nil {
		return View{}, errNone
	}
	password, err := service.password(*row)
	if err != nil {
		return View{}, err
	}
	if err := service.test(ctx, cpoID, principal, Request{Host: row.Host, Port: row.Port, Username: row.Username, Password: password, FromAddress: row.FromAddress}); err != nil {
		return View{}, err
	}
	// Only if nobody changed it meanwhile.
	if err := service.database.WithContext(ctx).Model(&mailboxRow{}).Where("cpo_id = ? AND updated_at = ?", cpoID, row.UpdatedAt).
		Updates(map[string]any{"is_working": true, "failure_count": 0, "failed_at": nil, "failure_reason": ""}).Error; err != nil {
		return View{}, fmt.Errorf("restore CPO mailbox: %w", err)
	}
	row, err = service.load(ctx, cpoID)
	return toView(row), err
}

// Delete disconnects the mailbox: ours sends everything again.
func (service *Service) Delete(ctx context.Context, principal auth.Principal) error {
	cpoID, err := service.authorize(ctx, principal, cpopermissions.SettingsManage)
	if err != nil {
		return err
	}
	return service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var rows []mailboxRow
		if err := tx.Clauses(clause.Returning{}).Where("cpo_id = ?", cpoID).Delete(&rows).Error; err != nil {
			return fmt.Errorf("remove CPO mailbox: %w", err)
		}
		if len(rows) == 0 {
			return errNone
		}
		return service.audit(tx, principal, "CPO_MAILBOX_REMOVED", rows[0])
	})
}

func (service *Service) audit(tx *gorm.DB, principal auth.Principal, action string, row mailboxRow) error {
	if err := tx.Create(&models.AuditLog{ID: uuid.New(), CPOID: principal.CPOID, UserID: &principal.UserID, Action: action, Entity: "CPO_MAILBOX", EntityID: &row.CPOID,
		Details: models.JSONB{"host": row.Host}, CreatedAt: service.now()}).Error; err != nil {
		return fmt.Errorf("audit CPO mailbox: %w", err)
	}
	return nil
}

func (service *Service) password(row mailboxRow) (string, error) {
	if row.EncryptionKeyID != service.box.KeyID() {
		return "", fmt.Errorf("mailbox encryption key %q unavailable", row.EncryptionKeyID)
	}
	plain, err := service.box.Open(row.PasswordCiphertext, aad(row.CPOID))
	return string(plain), err
}

func (service *Service) sender(request Request) (*cmsmail.SMTPSender, error) {
	cfg := service.base
	cfg.Host, cfg.Port, cfg.Username, cfg.Password, cfg.FromAddress = request.Host, request.Port, request.Username, request.Password, request.FromAddress
	cfg.UseSSL, cfg.UseTLS = request.Port == portSSL, request.Port != portSSL
	return service.connect(cfg)
}

func (service *Service) test(ctx context.Context, cpoID uuid.UUID, principal auth.Principal, request Request) error {
	if !service.base.Enabled {
		return errMailOff
	}
	var user models.User
	if err := service.database.WithContext(ctx).Select("email", "full_name").First(&user, "id = ?", principal.UserID).Error; err != nil {
		return fmt.Errorf("load mailbox tester: %w", err)
	}
	var cpo models.CPO
	if err := service.database.WithContext(ctx).Select("business_name").First(&cpo, "id = ?", cpoID).Error; err != nil {
		return fmt.Errorf("load mailbox CPO: %w", err)
	}
	sender, err := service.sender(request)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()
	if err := sender.SendMessage(ctx, user.Email, cmsmail.NotificationTemplate, cmsmail.MessagePayload{RecipientName: user.FullName, Title: "Your mailbox works",
		Line: "This test came through your own mailbox. Emails to your customers and Drivers now go out from this address.", Brand: &cmsmail.Brand{Name: cpo.BusinessName}}); err != nil {
		return apiError(http.StatusUnprocessableEntity, "mailbox_test_failed", cmsmail.ExplainFailure(err)+" Nothing was changed.")
	}
	return nil
}

// Sender is the CPO's own mailbox, nil when there is none that works
// (cmsmail.Mailboxes).
func (service *Service) Sender(ctx context.Context, cpoID uuid.UUID) (*cmsmail.SMTPSender, error) {
	row, err := service.load(ctx, cpoID)
	if err != nil || row == nil || !row.IsWorking {
		return nil, err
	}
	password, err := service.password(*row)
	if err != nil {
		return nil, err
	}
	return service.sender(Request{Host: row.Host, Port: row.Port, Username: row.Username, Password: password, FromAddress: row.FromAddress})
}

// Report counts failures in a row and sets the mailbox aside at failLimit
// (cmsmail.Mailboxes). It only logs its own trouble: the mail matters more.
func (service *Service) Report(ctx context.Context, cpoID uuid.UUID, failure error) {
	if err := service.report(ctx, cpoID, failure); err != nil {
		log.Printf("CPO %s: note mailbox result: %v", cpoID, err)
	}
}

func (service *Service) report(ctx context.Context, cpoID uuid.UUID, failure error) error {
	database := service.database.WithContext(ctx)
	if failure == nil {
		return database.Model(&mailboxRow{}).Where("cpo_id = ? AND is_working AND failure_count > 0", cpoID).
			Updates(map[string]any{"failure_count": 0, "failed_at": nil, "failure_reason": ""}).Error
	}
	return database.Transaction(func(tx *gorm.DB) error {
		var rows []mailboxRow
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("cpo_id = ? AND is_working", cpoID).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		row, reason := rows[0], cmsmail.ExplainFailure(failure)
		row.FailureCount++
		row.IsWorking = row.FailureCount < failLimit
		if err := tx.Model(&mailboxRow{}).Where("cpo_id = ?", cpoID).Updates(map[string]any{"failure_count": row.FailureCount, "is_working": row.IsWorking,
			"failed_at": service.now(), "failure_reason": reason}).Error; err != nil {
			return err
		}
		if row.IsWorking {
			return nil
		}
		return service.office.Tell(tx, office.Message{CPOID: cpoID, Topic: office.TopicAccount, Kind: "MAILBOX_STOPPED", Title: "Your mailbox stopped working",
			Line: reason + " We are sending your emails from our own address for now, so customers still get them.", NextStep: "Open the mailbox settings, fix it and press Test again.",
			ResourceType: "CPO_MAILBOX", ResourceID: cpoID.String()})
	})
}

var _ cmsmail.Mailboxes = (*Service)(nil)
