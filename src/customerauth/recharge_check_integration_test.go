package customerauth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/google/uuid"
	"github.com/razorpay/razorpay-go"
	razorpayerrors "github.com/razorpay/razorpay-go/errors"
	"gorm.io/gorm"
)

func TestNextRechargeCheckSchedule(t *testing.T) {
	created := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	var ages []time.Duration
	for at := nextRechargeCheck(created, created); at != nil; at = nextRechargeCheck(created, *at) {
		ages = append(ages, at.Sub(created))
		if len(ages) > 100 {
			t.Fatal("the schedule never ends")
		}
	}
	want := []time.Duration{2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour}
	for index, age := range want {
		if ages[index] != age {
			t.Fatalf("check %d after %s, want %s", index+1, ages[index], age)
		}
	}
	// 4 quick ones, 24 hourly ones, then every 6 hours for 6 more days.
	if len(ages) != 4+24+24 || ages[27] != 24*time.Hour || ages[28] != 30*time.Hour || ages[len(ages)-1] != 7*24*time.Hour {
		t.Fatalf("%d checks, last after %s", len(ages), ages[len(ages)-1])
	}
	// A check made late never plans one in the past.
	if next := nextRechargeCheck(created, created.Add(3*time.Hour+time.Minute)); next.Sub(created) != 4*time.Hour {
		t.Fatalf("late check plans %s", next.Sub(created))
	}
}

func TestRechargeRefundReason(t *testing.T) {
	for name, test := range map[string]struct {
		data map[string]interface{}
		want string
	}{
		"captured":                   {map[string]interface{}{"status": "captured", "captured": true, "amount": 500.0, "amount_refunded": 0.0, "refund_status": nil}, ""},
		"captured, refunded in full": {map[string]interface{}{"status": "captured", "captured": true, "amount": 500.0, "amount_refunded": 500.0}, constants.RechargeOfficeRefunded},
		"refunded status":            {map[string]interface{}{"status": "refunded", "captured": true, "amount": 500.0}, constants.RechargeOfficeRefunded},
		"partly refunded":            {map[string]interface{}{"status": "captured", "captured": true, "amount": 500.0, "amount_refunded": 100.0, "refund_status": "partial"}, constants.RechargeOfficePartlyRefunded},
		"failed":                     {map[string]interface{}{"status": "failed", "captured": false, "amount": 500.0, "amount_refunded": 0.0}, ""},
	} {
		if got := rechargeRefundReason(test.data); got != test.want {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
	}
}

func TestRazorpayClientReadsOrderPayments(t *testing.T) {
	body := `{"entity":"collection","count":1,"items":[{"id":"pay_1","order_id":"order_1","amount":50000,"status":"captured","captured":true}]}`
	status := http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/v1/orders/order_1/payments" {
			t.Errorf("path = %s", request.URL.Path)
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(status)
		_, _ = writer.Write([]byte(body))
	}))
	defer server.Close()
	sdk := razorpay.NewClient("key", "secret")
	sdk.Order.Request.BaseURL = server.URL
	client := &razorpaySDKClient{client: sdk}
	payments, err := client.FetchOrderPayments("order_1")
	if err != nil || len(payments) != 1 || providerString(payments[0], "id") != "pay_1" {
		t.Fatalf("payments = %v, %v", payments, err)
	}
	if amount, ok := providerInt64(payments[0], "amount"); !ok || amount != 50000 {
		t.Fatalf("amount = %d", amount)
	}
	status, body = http.StatusUnauthorized, `{"error":{"code":"BAD_REQUEST_ERROR","description":"Authentication failed"}}`
	var refused *razorpayerrors.BadRequestError
	if _, err := client.FetchOrderPayments("order_1"); !errors.As(err, &refused) {
		t.Fatalf("wrong keys = %v", err)
	}
}

// fakeRazorpay answers for the orders and payments a test puts in it.
type fakeRazorpay struct {
	mu     sync.Mutex
	orders map[string][]map[string]interface{}
	err    error
	asked  map[string]int
}

func (fake *fakeRazorpay) CreateOrder(data map[string]interface{}) (map[string]interface{}, error) {
	return map[string]interface{}{"id": "order_" + uuid.NewString(), "amount": data["amount"], "currency": "INR"}, nil
}

func (fake *fakeRazorpay) FetchPayment(id string) (map[string]interface{}, error) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	for _, payments := range fake.orders {
		for _, payment := range payments {
			if payment["id"] == id {
				return payment, nil
			}
		}
	}
	return nil, errors.New("no such payment")
}

func (fake *fakeRazorpay) FetchOrderPayments(id string) ([]map[string]interface{}, error) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.asked[id]++
	return fake.orders[id], fake.err
}

type rechargeFixture struct {
	t        *testing.T
	ctx      context.Context
	db       *gorm.DB
	service  *Service
	razorpay map[uuid.UUID]*fakeRazorpay
	saved    *savedMessages
	clock    time.Time
}

func newRechargeFixture(t *testing.T) *rechargeFixture {
	t.Helper()
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	database, sqlDB, err := db.Open(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.ApplyMigrations(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	service, err := NewService(database, config.Auth{}, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := &rechargeFixture{t: t, ctx: ctx, db: database, service: service, razorpay: map[uuid.UUID]*fakeRazorpay{}, saved: &savedMessages{}, clock: time.Now().UTC().Truncate(time.Second)}
	service.now = func() time.Time { return f.clock }
	service.WithNotifier(notify.New(operationalrealtime.New(database, config.Platform{EventRetention: time.Hour})).WithInbox(f.saved))
	// Orders other tests left in a shared database have no keys here.
	service.WithRazorpayCredentialResolver(func(_ context.Context, cpoID uuid.UUID) (RazorpayCredentials, error) {
		if f.razorpay[cpoID] == nil {
			return RazorpayCredentials{}, errors.New("no keys")
		}
		return RazorpayCredentials{KeyID: cpoID.String(), KeySecret: "secret"}, nil
	})
	service.razorpayFactory = func(credentials RazorpayCredentials) RazorpayClient {
		return f.razorpay[uuid.MustParse(credentials.KeyID)]
	}
	return f
}

func (f *rechargeFixture) customer() Principal {
	f.t.Helper()
	cpo := createActiveTestCPO(f.t, f.db)
	f.razorpay[cpo.ID] = &fakeRazorpay{orders: map[string][]map[string]interface{}{}, asked: map[string]int{}}
	return f.customerOf(cpo.ID)
}

func (f *rechargeFixture) customerOf(cpoID uuid.UUID) Principal {
	f.t.Helper()
	customer := models.Customer{ID: uuid.New(), CPOID: cpoID, Email: uuid.NewString() + "@example.com", PasswordHash: "x", FullName: "Asha Sen", IsVerified: true,
		Status: constants.CustomerStatusActive, PasswordChangedAt: f.clock, CreatedAt: f.clock, UpdatedAt: f.clock}
	wallet := models.Wallet{ID: uuid.New(), CPOID: cpoID, CustomerID: customer.ID, Currency: "INR", CreatedAt: f.clock, UpdatedAt: f.clock}
	for _, row := range []any{&customer, &wallet} {
		if err := f.db.Create(row).Error; err != nil {
			f.t.Fatal(err)
		}
	}
	return Principal{UserID: customer.ID, CustomerID: customer.ID, CPOID: cpoID, Wallet: WalletView{ID: wallet.ID}}
}

// order is an unfinished ₹500 top-up, as the order route leaves it.
func (f *rechargeFixture) order(principal Principal) models.WalletRechargeOrder {
	f.t.Helper()
	id := "order_" + uuid.NewString()
	order := models.WalletRechargeOrder{ID: uuid.New(), CPOID: principal.CPOID, CustomerID: principal.CustomerID, WalletID: principal.Wallet.ID, Provider: walletRechargeProvider,
		IdempotencyKey: uuid.NewString(), ProviderOrderID: &id, AmountMinor: 50000, Currency: "INR", Receipt: "r", Status: constants.WalletRechargeOrderStatusPaymentPending,
		ProviderOrderPayload: models.JSONB{}, NextCheckAt: nextRechargeCheck(f.clock, f.clock), CreatedAt: f.clock, UpdatedAt: f.clock}
	if err := f.db.Create(&order).Error; err != nil {
		f.t.Fatal(err)
	}
	return order
}

// pay puts a captured payment on the order, changed by the given fields.
func (f *rechargeFixture) pay(order models.WalletRechargeOrder, changes map[string]interface{}) string {
	id := "pay_" + uuid.NewString()
	payment := map[string]interface{}{"id": id, "order_id": *order.ProviderOrderID, "amount": 50000.0, "currency": "INR", "status": "captured", "captured": true, "amount_refunded": 0.0, "method": "upi"}
	for key, value := range changes {
		payment[key] = value
	}
	fake := f.razorpay[order.CPOID]
	fake.orders[*order.ProviderOrderID] = append(fake.orders[*order.ProviderOrderID], payment)
	return id
}

func (f *rechargeFixture) check() {
	// Errors about other tests' orders are expected; the asserts look at ours.
	_, _ = f.service.CheckDueRecharges(f.ctx)
}

func (f *rechargeFixture) reload(order models.WalletRechargeOrder) models.WalletRechargeOrder {
	f.t.Helper()
	var row models.WalletRechargeOrder
	if err := f.db.First(&row, "id = ?", order.ID).Error; err != nil {
		f.t.Fatal(err)
	}
	return row
}

func (f *rechargeFixture) want(what string, order models.WalletRechargeOrder, status constants.WalletRechargeOrderStatus, officeReason, balance string, credits int64) models.WalletRechargeOrder {
	f.t.Helper()
	row := f.reload(order)
	var wallet models.Wallet
	if err := f.db.First(&wallet, "id = ?", order.WalletID).Error; err != nil {
		f.t.Fatal(err)
	}
	var count int64
	f.db.Model(&models.WalletTransaction{}).Where("recharge_order_id = ?", order.ID).Count(&count)
	reason := ""
	if row.OfficeReason != nil {
		reason = *row.OfficeReason
	}
	if row.Status != status || reason != officeReason || wallet.Balance.StringFixed(2) != balance || count != credits {
		f.t.Fatalf("%s: status=%s reason=%q balance=%s credits=%d; want %s %q %s %d", what, row.Status, reason, wallet.Balance, count, status, officeReason, balance, credits)
	}
	if (status == constants.WalletRechargeOrderStatusPaid || officeReason != "") && row.NextCheckAt != nil {
		f.t.Fatalf("%s: still planned for %s", what, row.NextCheckAt)
	}
	return row
}

func (f *rechargeFixture) verify(principal Principal, order models.WalletRechargeOrder, paymentID string) error {
	mac := hmac.New(sha256.New, []byte("secret"))
	_, _ = mac.Write([]byte(*order.ProviderOrderID + "|" + paymentID))
	_, err := f.service.VerifyWalletRecharge(f.ctx, principal, CustomerRechargeVerifyRequest{RazorpayOrderID: *order.ProviderOrderID, RazorpayPaymentID: paymentID, RazorpaySignature: hex.EncodeToString(mac.Sum(nil))})
	return err
}

func (f *rechargeFixture) officeCredit(principal Principal, reason string) {
	f.t.Helper()
	user := models.User{ID: uuid.New(), Email: uuid.NewString() + "@example.com", PasswordHash: "x", FullName: "Office", PasswordChangedAt: f.clock, CreatedAt: f.clock, UpdatedAt: f.clock}
	if err := f.db.Create(&user).Error; err != nil {
		f.t.Fatal(err)
	}
	transaction := uuid.New()
	for _, statement := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO wallet_transactions (id, cpo_id, wallet_id, amount, transaction_type, status, created_at) VALUES (?, ?, ?, 500, 'CREDIT', 'COMPLETED', ?)`, []any{transaction, principal.CPOID, principal.Wallet.ID, f.clock}},
		{`INSERT INTO wallet_adjustments (id, cpo_id, customer_id, wallet_id, wallet_transaction_id, action, direction, amount, reason_category, note, created_by_user_id, created_at)
			VALUES (?, ?, ?, ?, ?, 'CREDIT_OFFICE', 'CREDIT', 500, ?, 'test note', ?, ?)`, []any{uuid.New(), principal.CPOID, principal.CustomerID, principal.Wallet.ID, transaction, reason, user.ID, f.clock}},
		{`UPDATE wallets SET balance = balance + 500 WHERE id = ?`, []any{principal.Wallet.ID}},
	} {
		if err := f.db.Exec(statement.sql, statement.args...).Error; err != nil {
			f.t.Fatal(err)
		}
	}
}

const pending, paid = constants.WalletRechargeOrderStatusPaymentPending, constants.WalletRechargeOrderStatusPaid

// The customer paid and the app closed: the money arrives once, with one
// message, and the app's own late confirmation changes nothing.
func TestRechargeCheckAddsMissedPaymentOncePostgres(t *testing.T) {
	f := newRechargeFixture(t)
	principal := f.customer()
	order := f.order(principal)
	paymentID := f.pay(order, nil)

	f.clock = order.CreatedAt.Add(time.Minute)
	f.check()
	f.want("before 2 minutes", order, pending, "", "0.00", 0)
	f.clock = order.CreatedAt.Add(2 * time.Minute)
	f.check()
	f.want("after 2 minutes", order, paid, "", "500.00", 1)
	f.check()
	if err := f.verify(principal, order, paymentID); err != nil {
		t.Fatalf("late confirmation by the app: %v", err)
	}
	f.want("after the app came back", order, paid, "", "500.00", 1)
	if len(f.saved.messages) != 1 || f.saved.messages[0].Title != "Your top-up has arrived" || f.saved.messages[0].ResourceID != order.ID.String() || strings.Contains(f.saved.messages[0].Body, "500") {
		t.Fatalf("messages = %+v", f.saved.messages)
	}
	var payment models.WalletRechargePayment
	if err := f.db.First(&payment, "provider_payment_id = ?", paymentID).Error; err != nil || payment.PaymentSignature != nil || payment.SignatureVerified {
		t.Fatalf("payment = %+v, %v", payment, err)
	}
	if got := f.razorpay[principal.CPOID].asked[*order.ProviderOrderID]; got != 1 {
		t.Fatalf("Razorpay was asked %d times", got)
	}
}

// The app confirms first: no message, and the re-check has nothing to do.
func TestRechargeCheckAfterNormalPaymentPostgres(t *testing.T) {
	f := newRechargeFixture(t)
	principal := f.customer()
	created, err := f.service.CreateWalletRechargeOrder(f.ctx, principal, uuid.NewString(), CustomerRechargeOrderRequest{Amount: "500.00"})
	if err != nil {
		t.Fatal(err)
	}
	order := f.reload(models.WalletRechargeOrder{ID: created.RechargeOrderID})
	if order.NextCheckAt == nil || !order.NextCheckAt.Equal(order.CreatedAt.Add(2*time.Minute)) {
		t.Fatalf("first check at %v", order.NextCheckAt)
	}
	if err := f.verify(principal, order, f.pay(order, nil)); err != nil {
		t.Fatal(err)
	}
	f.clock = f.clock.Add(time.Hour)
	f.check()
	f.want("normal payment", order, paid, "", "500.00", 1)
	if len(f.saved.messages) != 0 || f.razorpay[principal.CPOID].asked[*order.ProviderOrderID] != 0 {
		t.Fatalf("messages = %+v, asked = %v", f.saved.messages, f.razorpay[principal.CPOID].asked)
	}
}

// The release before this one marks a top-up paid without clearing its next
// check (after a failed deploy it runs on this schema). It must be able to,
// and the re-check must leave that top-up alone.
func TestRechargeCheckIgnoresPaidOrderWithCheckLeftPostgres(t *testing.T) {
	f := newRechargeFixture(t)
	principal := f.customer()
	order := f.order(principal)
	f.pay(order, nil)
	if err := f.db.Exec(`UPDATE wallet_recharge_orders SET status = 'PAID' WHERE id = ? AND next_check_at IS NOT NULL`, order.ID).Error; err != nil {
		t.Fatalf("old release marks the order paid: %v", err)
	}
	f.clock = order.CreatedAt.Add(time.Hour)
	f.check()
	if got := f.razorpay[principal.CPOID].asked[*order.ProviderOrderID]; got != 0 {
		t.Fatalf("Razorpay was asked %d times", got)
	}
	if got := f.reload(order); got.Status != paid || got.CheckCount != 0 {
		t.Fatalf("order = %+v", got)
	}
}

// The app and the re-check at the same moment add the money once.
func TestRechargeCheckRacesAppPostgres(t *testing.T) {
	f := newRechargeFixture(t)
	principal := f.customer()
	for range 5 {
		order := f.order(principal)
		paymentID := f.pay(order, nil)
		payments, _ := f.razorpay[principal.CPOID].FetchOrderPayments(*order.ProviderOrderID)
		var group sync.WaitGroup
		failures := make(chan error, 6)
		for index := range 6 {
			group.Add(1)
			go func() {
				defer group.Done()
				if index%2 == 0 {
					failures <- f.verify(principal, order, paymentID)
					return
				}
				_, err := f.service.applyRechargeCheck(f.ctx, order, payments)
				failures <- err
			}()
		}
		group.Wait()
		close(failures)
		for err := range failures {
			if err != nil {
				t.Fatal(err)
			}
		}
		var credits int64
		f.db.Model(&models.WalletTransaction{}).Where("recharge_order_id = ?", order.ID).Count(&credits)
		if credits != 1 {
			t.Fatalf("credits = %d", credits)
		}
	}
	var wallet models.Wallet
	if err := f.db.First(&wallet, "id = ?", principal.Wallet.ID).Error; err != nil || wallet.Balance.StringFixed(2) != "2500.00" {
		t.Fatalf("balance = %s, %v", wallet.Balance, err)
	}
}

// Money that is not safe to add is left for the office, by the re-check and by
// the app's confirmation alike.
func TestRechargeCheckLeavesUnsafeMoneyForOfficePostgres(t *testing.T) {
	f := newRechargeFixture(t)
	principal := f.customer()
	refunded := map[string]interface{}{"amount_refunded": 50000.0, "refund_status": "full"}
	for _, test := range []struct {
		what    string
		changes map[string]interface{}
		reason  string
	}{
		{"refunded but still called captured", refunded, constants.RechargeOfficeRefunded},
		{"partly refunded", map[string]interface{}{"amount_refunded": 100.0, "refund_status": "partial"}, constants.RechargeOfficePartlyRefunded},
		{"wrong amount", map[string]interface{}{"amount": 40000.0}, constants.RechargeOfficeAmountMismatch},
		{"wrong currency", map[string]interface{}{"currency": "USD"}, constants.RechargeOfficeAmountMismatch},
	} {
		order := f.order(principal)
		f.pay(order, test.changes)
		f.clock = f.clock.Add(2 * time.Minute)
		f.check()
		f.want(test.what, order, pending, test.reason, "0.00", 0)
	}
	order := f.order(principal)
	wantAPICode(t, f.verify(principal, order, f.pay(order, refunded)), "payment_refunded")
	f.want("app confirms a refunded payment", order, pending, constants.RechargeOfficeRefunded, "0.00", 0)

	// A failed try followed by a good one is a normal paid top-up.
	order = f.order(principal)
	f.pay(order, map[string]interface{}{"status": "failed", "captured": false})
	f.pay(order, nil)
	f.clock = f.clock.Add(2 * time.Minute)
	f.check()
	f.want("paid on the second try", order, paid, "", "500.00", 1)
	if len(f.saved.messages) != 1 {
		t.Fatalf("messages = %+v", f.saved.messages)
	}
}

func TestRechargeCheckRespectsOfficeAndAccountPostgres(t *testing.T) {
	f := newRechargeFixture(t)

	credited := f.customer()
	order := f.order(credited)
	paymentID := f.pay(order, nil)
	f.clock = f.clock.Add(time.Minute)
	f.officeCredit(credited, constants.WalletReasonPaidNotCredited)
	f.clock = f.clock.Add(time.Minute)
	f.check()
	f.want("office added it by hand", order, pending, constants.RechargeOfficeCredited, "500.00", 0)
	wantAPICode(t, f.verify(credited, order, paymentID), "recharge_needs_office")
	f.want("app comes back after the office", order, pending, constants.RechargeOfficeCredited, "500.00", 0)
	// A later top-up of the same customer is not held back by that credit.
	f.clock = f.clock.Add(time.Minute)
	later := f.order(credited)
	f.pay(later, nil)
	f.clock = f.clock.Add(2 * time.Minute)
	f.check()
	f.want("next top-up", later, paid, "", "1000.00", 1)

	goodwill := f.customer()
	order = f.order(goodwill)
	f.pay(order, nil)
	f.officeCredit(goodwill, "GOODWILL")
	f.clock = f.clock.Add(2 * time.Minute)
	f.check()
	f.want("unrelated office credit", order, paid, "", "1000.00", 1)

	blocked := f.customer()
	order = f.order(blocked)
	f.pay(order, nil)
	if err := f.db.Exec(`UPDATE cpos SET status = 'SUSPENDED' WHERE id = ?`, blocked.CPOID).Error; err != nil {
		t.Fatal(err)
	}
	f.clock = f.clock.Add(2 * time.Minute)
	f.check()
	f.want("company suspended after the payment", order, paid, "", "500.00", 1)

	deleted := f.customer()
	order = f.order(deleted)
	f.pay(order, nil)
	if err := f.db.Exec(`UPDATE customers SET status = 'DELETED', deleted_at = now() WHERE id = ?`, deleted.CustomerID).Error; err != nil {
		t.Fatal(err)
	}
	f.clock = f.clock.Add(2 * time.Minute)
	f.check()
	f.want("account deleted", order, pending, constants.RechargeOfficeAccountDeleted, "0.00", 0)
}

func TestRechargeCheckEndsAndSurvivesOutagesPostgres(t *testing.T) {
	f := newRechargeFixture(t)
	principal := f.customer()
	start := f.clock

	unpaid := f.order(principal)
	f.clock = start.Add(2 * time.Minute)
	f.check()
	if row := f.want("not paid yet", unpaid, pending, "", "0.00", 0); row.CheckCount != 1 || !row.NextCheckAt.Equal(start.Add(5*time.Minute)) {
		t.Fatalf("plan = %d %v", row.CheckCount, row.NextCheckAt)
	}
	f.clock = start.Add(7 * 24 * time.Hour)
	f.check()
	if row := f.want("7 days later", unpaid, pending, "", "0.00", 0); row.NextCheckAt != nil {
		t.Fatalf("still planned for %v", row.NextCheckAt)
	}

	// Razorpay is down for one company: one call, its others wait, and the
	// other company's top-up is added in the same pass.
	fake := f.razorpay[principal.CPOID]
	fake.err = errors.New("timeout")
	first, second := f.order(principal), f.order(principal)
	other := f.customer()
	fine := f.order(other)
	f.pay(fine, nil)
	f.clock = f.clock.Add(2 * time.Minute)
	f.check()
	f.want("other company", fine, paid, "", "500.00", 1)
	if asked := fake.asked[*first.ProviderOrderID] + fake.asked[*second.ProviderOrderID]; asked != 1 {
		t.Fatalf("a company that is down was asked %d times in one pass", asked)
	}
	fake.err = nil
	f.pay(first, nil)
	f.pay(second, nil)
	f.clock = f.clock.Add(5 * time.Minute)
	f.check()
	f.want("after the outage", first, paid, "", "1000.00", 1)
	f.want("after the outage", second, paid, "", "1000.00", 1)

	// Keys that never work: after the last try the office is asked to look.
	lost := f.order(principal)
	fake.err = &razorpayerrors.BadRequestError{Message: "Authentication failed"}
	if err := f.db.Exec(`UPDATE wallet_recharge_orders SET check_count = 50, next_check_at = ? WHERE id = ?`, f.clock.Add(7*24*time.Hour), lost.ID).Error; err != nil {
		t.Fatal(err)
	}
	f.clock = f.clock.Add(7 * 24 * time.Hour)
	f.check()
	f.want("never answered", lost, pending, constants.RechargeOfficeNotChecked, "1000.00", 0)

	// A slow answer about an uncaptured payment never reopens a paid order.
	fake.err = nil
	payment := buildRechargePayment(first, map[string]interface{}{"id": "pay_late", "status": "authorized"}, "pay_late", "sig", constants.WalletRechargePaymentStatusAuthorized, true, f.clock)
	if err := f.service.storeUncapturedRechargePayment(f.ctx, first, payment); err != nil {
		t.Fatal(err)
	}
	f.want("late uncaptured answer", first, paid, "", "1000.00", 1)
}
