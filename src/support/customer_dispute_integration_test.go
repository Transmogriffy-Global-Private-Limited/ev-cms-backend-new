package support

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerauth"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// disputeItems are one charging session, one van booking and one wallet row
// of a single customer.
type disputeItems struct {
	session, booking, walletRow uuid.UUID
}

func mustExec(t *testing.T, database *gorm.DB, query string, args ...any) {
	t.Helper()
	if err := database.Exec(query, args...).Error; err != nil {
		t.Fatalf("fixture: %v", err)
	}
}

func makeDisputeItems(t *testing.T, database *gorm.DB, cpoID, userID uuid.UUID, customer customerauth.Principal, now time.Time) disputeItems {
	t.Helper()
	items := disputeItems{session: uuid.New(), booking: uuid.New(), walletRow: uuid.New()}
	charger, connector, wallet, gst, zone := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	publicID := strings.ReplaceAll(uuid.NewString(), "-", "")[:6]
	mustExec(t, database, `INSERT INTO chargers (id,cpo_id,charger_id,ocpp_identity) VALUES (?,?,?,?)`, charger, cpoID, publicID, "dispute-"+publicID)
	mustExec(t, database, `INSERT INTO connectors (id,cpo_id,charger_id,connector_number,connector_type) VALUES (?,?,?,1,'CCS2')`, connector, cpoID, charger)
	tariff := uuid.New()
	mustExec(t, database, `INSERT INTO tariffs (id,cpo_id,price_per_unit,assigned_to,charger_id) VALUES (?,?,10,'charger',?)`, tariff, cpoID, charger)
	mustExec(t, database, `INSERT INTO charging_sessions (id,cpo_id,transaction_id,customer_id,charger_id,connector_id,tariff_id,start_time,meter_start_wh) VALUES (?,?,?,?,?,?,?,?,0)`, items.session, cpoID, now.UnixNano()%1000000000+1, customer.CustomerID, charger, connector, tariff, now)
	mustExec(t, database, `INSERT INTO wallets (id,cpo_id,customer_id) VALUES (?,?,?)`, wallet, cpoID, customer.CustomerID)
	mustExec(t, database, `INSERT INTO wallet_transactions (id,cpo_id,wallet_id,amount,transaction_type,status) VALUES (?,?,?,100,'DEBIT','COMPLETED')`, items.walletRow, cpoID, wallet)
	mustExec(t, database, `INSERT INTO gsts (id,cpo_id,name,state) VALUES (?,?,'GST','West Bengal')`, gst, cpoID)
	mustExec(t, database, `INSERT INTO cow_zones (id,cpo_id,name,center_latitude,center_longitude,radius_meters,state,gst_id,status,version,created_by_user_id,updated_by_user_id,created_at,updated_at) VALUES (?,?,'Zone',22.5,88.3,5000,'West Bengal',?,'ACTIVE',1,?,?,?,?)`, zone, cpoID, gst, userID, userID, now, now)
	mustExec(t, database, `INSERT INTO cow_roaming_bookings (id,cpo_id,customer_id,wallet_id,zone_id,kind,status,status_changed_at,vehicle_snapshot,address_snapshot,service_latitude,service_longitude,version,created_at,updated_at,closed_at,close_reason) VALUES (?,?,?,?,?,'NOW','CANCELLED',?,'{}','{}',22.5,88.3,1,?,?,?,'CUSTOMER_CANCELLED')`, items.booking, cpoID, customer.CustomerID, wallet, zone, now, now, now, now)
	return items
}

// A dispute is a customer ticket about one of the customer's own items:
// ownership is checked (404), one open dispute per item (409 with the open
// ticket), a resolved dispute frees the item, reopening a second open dispute
// is refused, and kind, reason and link show on every view and filter.
func TestCustomerDisputesWithPostgreSQL(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	gormDB, sqlDB, err := db.Open(ctx, url)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	defer sqlDB.Close()
	if err := db.ApplyMigrations(ctx, sqlDB); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	s := NewService(gormDB)
	s.now = func() time.Time { return now }
	label := strings.ReplaceAll(now.Format("150405.000000"), ".", "")
	cpo, cpoID := supportCPOPrincipal(t, gormDB, now, "dispute")
	customer := supportCustomer(t, gormDB, cpoID, now, "dispute-"+label)
	other := supportCustomer(t, gormDB, cpoID, now, "dispute-other-"+label)
	items := makeDisputeItems(t, gormDB, cpoID, cpo.UserID, customer, now)
	otherCPO, otherCPOID := supportCPOPrincipal(t, gormDB, now, "dispute-foreign")
	foreignCustomer := supportCustomer(t, gormDB, otherCPOID, now, "dispute-foreign-"+label)
	foreignItems := makeDisputeItems(t, gormDB, otherCPOID, otherCPO.UserID, foreignCustomer, now)

	create := func(who customerauth.Principal, linkType string, id uuid.UUID, reason string) (CustomerTicketView, error) {
		return s.CreateCustomer(ctx, who, CreateRequest{Subject: "Charge problem", Body: "Please check", Link: &DisputeLink{Type: linkType, ID: id}, DisputeReason: reason})
	}
	apiCode := func(err error) string {
		var api *auth.APIError
		if errors.As(err, &api) {
			return api.Code
		}
		return ""
	}

	// Bad bodies are 400 invalid_dispute.
	for name, request := range map[string]CreateRequest{
		"link without reason": {Subject: "x", Body: "y", Link: &DisputeLink{Type: LinkChargingSession, ID: items.session}},
		"reason without link": {Subject: "x", Body: "y", DisputeReason: "WRONG_AMOUNT"},
		"unknown reason":      {Subject: "x", Body: "y", Link: &DisputeLink{Type: LinkChargingSession, ID: items.session}, DisputeReason: "ANGRY"},
		"unknown type":        {Subject: "x", Body: "y", Link: &DisputeLink{Type: "INVOICE", ID: items.session}, DisputeReason: "OTHER"},
		"nil id":              {Subject: "x", Body: "y", Link: &DisputeLink{Type: LinkChargingSession}, DisputeReason: "OTHER"},
	} {
		if _, err := s.CreateCustomer(ctx, customer, request); apiCode(err) != "invalid_dispute" {
			t.Fatalf("%s: got %v, want invalid_dispute", name, err)
		}
	}
	// Another customer's item, another CPO's item and a missing item are 404.
	for name, attempt := range map[string]func() error{
		"other customer": func() error { _, err := create(other, LinkChargingSession, items.session, "WRONG_AMOUNT"); return err },
		"other customer wallet row": func() error {
			_, err := create(other, LinkWalletTransaction, items.walletRow, "WRONG_AMOUNT")
			return err
		},
		"other customer booking": func() error { _, err := create(other, LinkRoamingBooking, items.booking, "OTHER"); return err },
		"other CPO session": func() error {
			_, err := create(customer, LinkChargingSession, foreignItems.session, "OTHER")
			return err
		},
		"other CPO wallet row": func() error {
			_, err := create(customer, LinkWalletTransaction, foreignItems.walletRow, "OTHER")
			return err
		},
		"missing": func() error { _, err := create(customer, LinkRoamingBooking, uuid.New(), "OTHER"); return err },
	} {
		if err := attempt(); apiCode(err) != "dispute_item_not_found" {
			t.Fatalf("%s: got %v, want dispute_item_not_found", name, err)
		}
	}
	var stray int64
	if err := gormDB.Table("support_tickets").Where("customer_id IN ? AND dispute_reason IS NOT NULL", []uuid.UUID{customer.CustomerID, other.CustomerID}).Count(&stray).Error; err != nil || stray != 0 {
		t.Fatalf("refused disputes left rows: %d %v", stray, err)
	}

	// One dispute per item type, each shown with its link.
	session, err := create(customer, LinkChargingSession, items.session, "charged_twice")
	if err != nil {
		t.Fatal(err)
	}
	if session.Kind != KindDispute || session.DisputeReason == nil || *session.DisputeReason != "CHARGED_TWICE" || session.Link == nil || session.Link.Type != LinkChargingSession || session.Link.ID != items.session {
		t.Fatalf("session dispute view = %+v", session)
	}
	booking, err := create(customer, LinkRoamingBooking, items.booking, "REFUND_NOT_RECEIVED")
	if err != nil || booking.Link == nil || booking.Link.Type != LinkRoamingBooking {
		t.Fatalf("booking dispute = %+v %v", booking, err)
	}
	walletRow, err := create(customer, LinkWalletTransaction, items.walletRow, "WRONG_AMOUNT")
	if err != nil || walletRow.Link == nil || walletRow.Link.Type != LinkWalletTransaction {
		t.Fatalf("wallet dispute = %+v %v", walletRow, err)
	}
	general, err := s.CreateCustomer(ctx, customer, CreateRequest{Subject: "Question", Body: "Hello"})
	if err != nil || general.Kind != KindGeneral || general.Link != nil || general.DisputeReason != nil {
		t.Fatalf("general ticket = %+v %v", general, err)
	}

	// A second open dispute on the same item is 409 with the open ticket.
	_, err = create(customer, LinkChargingSession, items.session, "OTHER")
	var open *DisputeOpenError
	if !errors.As(err, &open) || open.TicketID != session.ID {
		t.Fatalf("second open dispute: %v", err)
	}
	// Still open while staff work on it.
	if _, err := s.SetCPOCustomerStatus(ctx, cpo, session.ID, StatusRequest{Status: "IN_PROGRESS"}); err != nil {
		t.Fatal(err)
	}
	if _, err = create(customer, LinkChargingSession, items.session, "OTHER"); !errors.As(err, &open) || open.TicketID != session.ID {
		t.Fatalf("dispute while in progress: %v", err)
	}
	// Resolved frees the item for a new dispute.
	if _, err := s.SetCPOCustomerStatus(ctx, cpo, session.ID, StatusRequest{Status: "RESOLVED"}); err != nil {
		t.Fatal(err)
	}
	second, err := create(customer, LinkChargingSession, items.session, "WRONG_AMOUNT")
	if err != nil {
		t.Fatalf("new dispute after resolve: %v", err)
	}
	// The old one cannot become open again while the new one is open: not by
	// a customer reply (the reply is not saved) and not by staff.
	_, err = s.ReplyCustomer(ctx, customer, session.ID, ReplyRequest{Body: "Still wrong", IdempotencyKey: "reopen-1"})
	if !errors.As(err, &open) || open.TicketID != second.ID {
		t.Fatalf("customer reopen: %v", err)
	}
	old, err := s.GetCustomer(ctx, customer, session.ID)
	if err != nil || old.Status != "RESOLVED" || len(old.Messages) != 1 {
		t.Fatalf("refused reopen changed the ticket: %+v %v", old, err)
	}
	if _, err = s.SetCPOCustomerStatus(ctx, cpo, session.ID, StatusRequest{Status: "OPEN"}); !errors.As(err, &open) || open.TicketID != second.ID {
		t.Fatalf("staff reopen: %v", err)
	}
	// A general ticket reopens as before.
	if _, err := s.SetCPOCustomerStatus(ctx, cpo, general.ID, StatusRequest{Status: "RESOLVED"}); err != nil {
		t.Fatal(err)
	}
	if reopened, err := s.ReplyCustomer(ctx, customer, general.ID, ReplyRequest{Body: "More", IdempotencyKey: "general-1"}); err != nil || reopened.Status != "OPEN" {
		t.Fatalf("general reopen = %+v %v", reopened, err)
	}

	// Kind filter on customer and CPO lists; CPO detail shows the link.
	disputes, err := s.ListCustomer(ctx, customer, ListQuery{Kind: KindDispute})
	if err != nil || len(disputes.Tickets) != 4 {
		t.Fatalf("customer dispute list = %d %v", len(disputes.Tickets), err)
	}
	for _, ticket := range disputes.Tickets {
		if ticket.Kind != KindDispute || ticket.Link == nil || ticket.DisputeReason == nil {
			t.Fatalf("dispute summary = %+v", ticket)
		}
	}
	generalOnly, err := s.ListCPOCustomer(ctx, cpo, ListQuery{Kind: KindGeneral, CustomerID: &customer.CustomerID})
	if err != nil || len(generalOnly.Tickets) != 1 || generalOnly.Tickets[0].ID != general.ID || generalOnly.Tickets[0].Kind != KindGeneral {
		t.Fatalf("CPO general list = %+v %v", generalOnly.Tickets, err)
	}
	staffView, err := s.GetCPOCustomer(ctx, cpo, booking.ID)
	if err != nil || staffView.Link == nil || staffView.Link.ID != items.booking || *staffView.DisputeReason != "REFUND_NOT_RECEIVED" {
		t.Fatalf("CPO detail = %+v %v", staffView, err)
	}

	// CPO-to-platform tickets cannot carry a dispute.
	if _, err := s.Create(ctx, cpo, CreateRequest{Subject: "x", Body: "y", DisputeReason: "OTHER"}); apiCode(err) != "invalid_request" {
		t.Fatalf("platform ticket with dispute: %v", err)
	}
	// The database refuses a dispute on another customer's session, and a
	// second open dispute even without the service check.
	if err := gormDB.Exec(`INSERT INTO support_tickets (id,cpo_id,channel,customer_id,subject,status,dispute_reason,charging_session_id,created_at,updated_at) VALUES (?,?,'CUSTOMER_CPO',?,'x','OPEN','OTHER',?,?,?)`, uuid.New(), cpoID, other.CustomerID, items.session, now, now).Error; err == nil {
		t.Fatal("database accepted a dispute on another customer's session")
	}
	if err := gormDB.Exec(`INSERT INTO support_tickets (id,cpo_id,channel,customer_id,subject,status,dispute_reason,charging_session_id,created_at,updated_at) VALUES (?,?,'CUSTOMER_CPO',?,'x','OPEN','OTHER',?,?,?)`, uuid.New(), cpoID, customer.CustomerID, items.session, now, now).Error; !isOpenDisputeViolation(err) {
		t.Fatalf("database second open dispute: %v", err)
	}

	// The 409 body names the open ticket on both routers.
	gin.SetMode(gin.TestMode)
	for name, writer := range map[string]func(*gin.Context, int, any, error){"customer": customerWrite, "cpo": write} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		writer(c, http.StatusCreated, nil, &DisputeOpenError{TicketID: second.ID})
		var body struct {
			Error struct {
				Code         string    `json:"code"`
				OpenTicketID uuid.UUID `json:"open_ticket_id"`
			} `json:"error"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil || recorder.Code != http.StatusConflict || body.Error.Code != "dispute_already_open" || body.Error.OpenTicketID != second.ID {
			t.Fatalf("%s 409 body = %d %s", name, recorder.Code, recorder.Body.String())
		}
	}
}
