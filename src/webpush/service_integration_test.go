package webpush

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/office"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport/tenantfixture"
)

// browser is a browser with its own keys, which decrypts as RFC 8291 says.
type browser struct {
	key    *ecdh.PrivateKey
	secret []byte
	Subscription
}

func newBrowser(t *testing.T, endpoint string) browser {
	t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	tenantfixture.Must(t, err)
	made := browser{key: key, secret: make([]byte, 16)}
	_, _ = rand.Read(made.secret)
	made.Endpoint = endpoint
	made.Keys.P256dh = base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes())
	made.Keys.Auth = base64.RawURLEncoding.EncodeToString(made.secret)
	return made
}

func (browser browser) open(t *testing.T, body []byte) office.Popup {
	t.Helper()
	salt, senderKey, sealed := body[:16], body[21:21+int(body[20])], body[21+int(body[20]):]
	sender, err := ecdh.P256().NewPublicKey(senderKey)
	tenantfixture.Must(t, err)
	shared, err := browser.key.ECDH(sender)
	tenantfixture.Must(t, err)
	derive := func(secret, salt []byte, info string, size int) []byte {
		out, err := hkdf.Key(sha256.New, secret, salt, info, size)
		tenantfixture.Must(t, err)
		return out
	}
	input := derive(shared, browser.secret, "WebPush: info\x00"+string(browser.key.PublicKey().Bytes())+string(senderKey), 32)
	block, err := aes.NewCipher(derive(input, salt, "Content-Encoding: aes128gcm\x00", 16))
	tenantfixture.Must(t, err)
	gcm, err := cipher.NewGCM(block)
	tenantfixture.Must(t, err)
	plain, err := gcm.Open(nil, derive(input, salt, "Content-Encoding: nonce\x00", 12), sealed, nil)
	tenantfixture.Must(t, err)
	var popup office.Popup
	tenantfixture.Must(t, json.Unmarshal([]byte(strings.TrimRight(strings.TrimRight(string(plain), "\x00"), "\x02")), &popup))
	return popup
}

// pushService stands in for the browsers' push services.
type pushService struct {
	mutex   sync.Mutex
	answers map[string]int
	got     map[string][]byte
}

func (service *pushService) Do(request *http.Request) (*http.Response, error) {
	if service.answers[request.URL.String()] == -1 {
		return nil, &url.Error{Op: "Post", URL: request.URL.String(), Err: errors.New("no route")}
	}
	body, _ := io.ReadAll(request.Body)
	service.mutex.Lock()
	defer service.mutex.Unlock()
	service.got[request.URL.String()] = body
	status := service.answers[request.URL.String()]
	if status == 0 {
		status = http.StatusCreated
	}
	if !strings.HasPrefix(request.Header.Get("Authorization"), "vapid t=") {
		status = http.StatusForbidden
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(""))}, nil
}

func TestPopupsReachTheRightBrowsers(t *testing.T) {
	database := tenantfixture.OpenDatabase(t)
	ctx, tenant := context.Background(), tenantfixture.New(t, database)
	box, err := security.NewSecretBox("test", []byte(strings.Repeat("k", 32)))
	tenantfixture.Must(t, err)
	service, err := NewService(ctx, database, box, "us@example.invalid")
	tenantfixture.Must(t, err)
	again, err := NewService(ctx, database, box, "us@example.invalid")
	tenantfixture.Must(t, err)
	if service.publicKey == "" || again.publicKey != service.publicKey || again.private != service.private {
		t.Fatal("the key pair must stay the same after a restart")
	}
	push := &pushService{answers: map[string]int{}, got: map[string][]byte{}}
	service.client = push
	first, second := tenant.Staff(t, constants.CPORoleOwner), tenant.Staff(t, constants.CPORoleViewer)
	base := "https://fcm.googleapis.com/fcm/send/" + tenant.CPOID.String()
	desk, laptop := newBrowser(t, base+"-desk"), newBrowser(t, base+"-laptop")
	popup := office.Popup{Title: "Charger offline", Line: "Hub 1 / A", Topic: office.TopicChargers}

	for name, change := range map[string]func(*Subscription){
		"other host": func(s *Subscription) { s.Endpoint = "https://internal.example/x" }, "lookalike": func(s *Subscription) { s.Endpoint = "https://fcm.googleapis.com.evil.example/x" },
		"http": func(s *Subscription) { s.Endpoint = "http://fcm.googleapis.com/x" }, "port": func(s *Subscription) { s.Endpoint = "https://fcm.googleapis.com:8443/x" },
		"key": func(s *Subscription) { s.Keys.P256dh = "AAAA" }, "secret": func(s *Subscription) { s.Keys.Auth = "AAAA" },
	} {
		bad := desk.Subscription
		change(&bad)
		var apiErr *auth.APIError
		if err := service.Subscribe(ctx, first, bad); !errors.As(err, &apiErr) || apiErr.Code != "invalid_subscription" {
			t.Errorf("%s: %v", name, err)
		}
	}
	tenantfixture.Must(t, service.Subscribe(ctx, first, desk.Subscription))
	tenantfixture.Must(t, service.Subscribe(ctx, first, laptop.Subscription))
	tenantfixture.Must(t, service.Pop(ctx, tenant.CPOID, first.UserID, popup))
	for _, each := range []browser{desk, laptop} {
		if got := each.open(t, push.got[each.Endpoint]); got != popup {
			t.Fatalf("browser shows %+v, want %+v", got, popup)
		}
	}

	// The desk computer is now used by the second person.
	tenantfixture.Must(t, service.Subscribe(ctx, second, desk.Subscription))
	push.got, push.answers[laptop.Endpoint] = map[string][]byte{}, http.StatusGone
	tenantfixture.Must(t, service.Pop(ctx, tenant.CPOID, first.UserID, popup))
	if push.got[desk.Endpoint] != nil {
		t.Fatal("the first person's pop-up reached the second person")
	}
	var left []string
	tenantfixture.Must(t, database.Table("staff_push_subscriptions").Where("cpo_id = ?", tenant.CPOID).Pluck("endpoint", &left).Error)
	if !slices.Equal(left, []string{desk.Endpoint}) {
		t.Fatalf("browsers left = %v, want only the desk", left)
	}

	// The secret address never lands in an error, which is logged.
	push.answers[desk.Endpoint] = -1
	if err := service.Pop(ctx, tenant.CPOID, second.UserID, popup); err == nil || strings.Contains(err.Error(), "fcm") {
		t.Fatalf("error = %v, want one without the address", err)
	}
	tenantfixture.Must(t, service.Unsubscribe(ctx, first, desk.Endpoint)) // not theirs: nothing happens
	tenantfixture.Must(t, service.Unsubscribe(ctx, second, desk.Endpoint))
	for range maxBrowsers + 2 {
		tenantfixture.Must(t, service.Subscribe(ctx, first, newBrowser(t, base+"-"+rand.Text()).Subscription))
	}
	var count int64
	tenantfixture.Must(t, database.Table("staff_push_subscriptions").Where("cpo_id = ?", tenant.CPOID).Count(&count).Error)
	if count != maxBrowsers {
		t.Fatalf("%d browsers kept, want %d", count, maxBrowsers)
	}
}
