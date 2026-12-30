// Package webpush shows office pop-ups in staff browsers, also while the portal
// is closed (migration 000123). It uses the browsers' own push services with
// our own key pair; no other account is needed. The text is encrypted for the
// one browser it goes to.
package webpush

import (
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/SherClockHolmes/webpush-go"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/office"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	// maxBrowsers per person and CPO; the oldest makes room.
	maxBrowsers = 10
	// keepFor is how long a push service holds a pop-up for a browser that is
	// off. Later than that it is old news; the bell list has it.
	keepFor     = 4 * time.Hour
	sendTimeout = 10 * time.Second
)

var keyAAD = []byte("ev-cms-web-push-key")

type keyRow struct {
	ID                int16 `gorm:"primaryKey"`
	PublicKey         string
	PrivateCiphertext []byte
	EncryptionKeyID   string
	CreatedAt         time.Time
}

func (keyRow) TableName() string { return "web_push_keys" }

type subscriptionRow struct {
	ID        uuid.UUID `gorm:"primaryKey"`
	CPOID     uuid.UUID `gorm:"column:cpo_id"`
	UserID    uuid.UUID
	Endpoint  string
	P256dh    string `gorm:"column:p256dh"`
	Auth      string
	CreatedAt time.Time
}

func (subscriptionRow) TableName() string { return "staff_push_subscriptions" }

type Service struct {
	database            *gorm.DB
	client              webpush.HTTPClient
	contact             string
	publicKey, private  string
	now                 func() time.Time
	allowedPushServices func(host string) bool
}

// NewService loads the key pair, making it at the first start. contact is the
// address a push service may write to about our traffic.
func NewService(ctx context.Context, database *gorm.DB, box *security.SecretBox, contact string) (*Service, error) {
	private, public, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		return nil, fmt.Errorf("make web push keys: %w", err)
	}
	sealed, err := box.Seal([]byte(private), keyAAD)
	if err != nil {
		return nil, fmt.Errorf("encrypt web push key: %w", err)
	}
	database = database.WithContext(ctx)
	if err := database.Clauses(clause.OnConflict{DoNothing: true}).Create(&keyRow{ID: 1, PublicKey: public, PrivateCiphertext: sealed, EncryptionKeyID: box.KeyID(), CreatedAt: time.Now().UTC()}).Error; err != nil {
		return nil, fmt.Errorf("save web push keys: %w", err)
	}
	var row keyRow
	if err := database.First(&row, "id = 1").Error; err != nil {
		return nil, fmt.Errorf("load web push keys: %w", err)
	}
	if row.EncryptionKeyID != box.KeyID() {
		return nil, fmt.Errorf("web push encryption key %q unavailable", row.EncryptionKeyID)
	}
	plain, err := box.Open(row.PrivateCiphertext, keyAAD)
	if err != nil {
		return nil, fmt.Errorf("open web push key: %w", err)
	}
	return &Service{database: database.WithContext(context.Background()), contact: contact, publicKey: row.PublicKey, private: string(plain),
		// Push services never redirect; following one would leave their hosts.
		client: &http.Client{Timeout: sendTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		now:    func() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }, allowedPushServices: knownPushService}, nil
}

// knownPushService: the address comes from the browser, so we only ever call
// the push services browsers really use.
func knownPushService(host string) bool {
	return host == "fcm.googleapis.com" || host == "web.push.apple.com" ||
		strings.HasSuffix(host, ".push.apple.com") || strings.HasSuffix(host, ".push.services.mozilla.com") || strings.HasSuffix(host, ".notify.windows.com")
}

func apiError(status int, code, message string) error {
	return &auth.APIError{Status: status, Code: code, Message: message}
}

var (
	errDenied  = apiError(http.StatusForbidden, "cpo_permission_denied", "You do not have access to pop-ups.")
	errBrowser = apiError(http.StatusBadRequest, "invalid_subscription", "This browser's pop-up details are not valid. Turn pop-ups off and on again.")
)

func (service *Service) authorize(ctx context.Context, principal auth.Principal) (uuid.UUID, error) {
	if principal.Scope != constants.AuthScopeCPO || principal.CPOID == nil {
		return uuid.Nil, errDenied
	}
	if _, err := auth.EvaluateCPOAccess(ctx, service.database.WithContext(ctx), principal); err != nil {
		return uuid.Nil, auth.CPOAuthorizationError(err)
	}
	return *principal.CPOID, nil
}

// KeyView is the public key a browser needs to turn pop-ups on.
type KeyView struct {
	PublicKey string `json:"public_key"`
}

func (service *Service) Key(ctx context.Context, principal auth.Principal) (KeyView, error) {
	if _, err := service.authorize(ctx, principal); err != nil {
		return KeyView{}, err
	}
	return KeyView{PublicKey: service.publicKey}, nil
}

// Subscription is what the browser's pushManager.subscribe() answers.
type Subscription struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
}

func decode(text string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(text, "="))
}

func (service *Service) valid(subscription Subscription) bool {
	target, err := url.Parse(subscription.Endpoint)
	if err != nil || target.Scheme != "https" || target.User != nil || target.Port() != "" || len(subscription.Endpoint) > 2000 || !service.allowedPushServices(target.Hostname()) {
		return false
	}
	point, err := decode(subscription.Keys.P256dh)
	if err != nil {
		return false
	}
	if _, err := ecdh.P256().NewPublicKey(point); err != nil {
		return false
	}
	secret, err := decode(subscription.Keys.Auth)
	return err == nil && len(secret) == 16
}

// Subscribe turns pop-ups on for this person in this browser. The browser
// belongs to whoever did it last, so a shared computer never shows one
// person's pop-ups to the next.
func (service *Service) Subscribe(ctx context.Context, principal auth.Principal, subscription Subscription) error {
	cpoID, err := service.authorize(ctx, principal)
	if err != nil {
		return err
	}
	if !service.valid(subscription) {
		return errBrowser
	}
	return service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row := subscriptionRow{ID: uuid.New(), CPOID: cpoID, UserID: principal.UserID, Endpoint: subscription.Endpoint, P256dh: subscription.Keys.P256dh, Auth: subscription.Keys.Auth, CreatedAt: service.now()}
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "endpoint"}}, DoUpdates: clause.AssignmentColumns([]string{"cpo_id", "user_id", "p256dh", "auth", "created_at"})}).
			Create(&row).Error; err != nil {
			return fmt.Errorf("save browser: %w", err)
		}
		if err := tx.Exec(`DELETE FROM staff_push_subscriptions WHERE id IN (SELECT id FROM staff_push_subscriptions WHERE cpo_id = ? AND user_id = ? ORDER BY created_at DESC, id OFFSET ?)`,
			cpoID, principal.UserID, maxBrowsers).Error; err != nil {
			return fmt.Errorf("drop oldest browser: %w", err)
		}
		return nil
	})
}

// Unsubscribe turns pop-ups off in this browser. Doing it twice is fine.
func (service *Service) Unsubscribe(ctx context.Context, principal auth.Principal, endpoint string) error {
	cpoID, err := service.authorize(ctx, principal)
	if err != nil {
		return err
	}
	if err := service.database.WithContext(ctx).Where("cpo_id = ? AND user_id = ? AND endpoint = ?", cpoID, principal.UserID, endpoint).Delete(&subscriptionRow{}).Error; err != nil {
		return fmt.Errorf("remove browser: %w", err)
	}
	return nil
}

// Pop shows a pop-up in every browser of this person (office.Popper). A
// browser that is gone is forgotten; other failures are not tried again,
// because the bell list and the email carry the message anyway.
func (service *Service) Pop(ctx context.Context, cpoID, userID uuid.UUID, popup office.Popup) error {
	var rows []subscriptionRow
	if err := service.database.WithContext(ctx).Where("cpo_id = ? AND user_id = ?", cpoID, userID).Order("created_at").Find(&rows).Error; err != nil {
		return fmt.Errorf("load browsers: %w", err)
	}
	if len(rows) == 0 {
		return nil
	}
	body, err := json.Marshal(popup)
	if err != nil {
		return fmt.Errorf("encode pop-up: %w", err)
	}
	failures := make([]error, len(rows))
	var group sync.WaitGroup
	for index, row := range rows {
		group.Go(func() { failures[index] = service.send(ctx, row, body) })
	}
	group.Wait()
	return errors.Join(failures...)
}

func (service *Service) send(ctx context.Context, row subscriptionRow, body []byte) error {
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	response, err := webpush.SendNotificationWithContext(ctx, body, &webpush.Subscription{Endpoint: row.Endpoint, Keys: webpush.Keys{Auth: row.Auth, P256dh: row.P256dh}},
		&webpush.Options{HTTPClient: service.client, Subscriber: service.contact, VAPIDPublicKey: service.publicKey, VAPIDPrivateKey: service.private,
			TTL: int(keepFor.Seconds()), Urgency: webpush.UrgencyHigh})
	if err != nil {
		// The error text of an HTTP call holds the browser's secret address.
		var failed *url.Error
		if errors.As(err, &failed) {
			err = failed.Err
		}
		return fmt.Errorf("send pop-up: %w", err)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
	switch {
	case slices.Contains([]int{http.StatusNotFound, http.StatusGone}, response.StatusCode):
		if err := service.database.WithContext(ctx).Where("id = ? AND created_at = ?", row.ID, row.CreatedAt).Delete(&subscriptionRow{}).Error; err != nil {
			return fmt.Errorf("forget browser: %w", err)
		}
	case response.StatusCode >= 300:
		return fmt.Errorf("send pop-up: push service answered %d", response.StatusCode)
	}
	return nil
}

var _ office.Popper = (*Service)(nil)
