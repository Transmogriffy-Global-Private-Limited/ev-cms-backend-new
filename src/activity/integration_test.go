package activity

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpo"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

var bg = context.Background()

type fixture struct {
	t   *testing.T
	db  *gorm.DB
	log *Service
	cpo uuid.UUID
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	database, sqlDB, err := db.Open(bg, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.ApplyMigrations(bg, sqlDB); err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, db: database, log: NewService(database)}
	f.cpo = f.newCPO()
	return f
}

func (f *fixture) create(row any) {
	f.t.Helper()
	if err := f.db.Create(row).Error; err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) newCPO() uuid.UUID {
	f.t.Helper()
	now, id := time.Now().UTC(), uuid.New()
	f.create(&models.CPO{ID: id, Slug: "activity-" + uuid.NewString()[:8], BusinessName: "Activity CPO", CompanyType: constants.CPOCompanyTypeCompany,
		GSTIN: testsupport.ValidGSTIN("19"), Address: "1 Test Road", City: "Kolkata", State: "West Bengal", Pincode: "700001", Status: constants.CPOStatusActive,
		StatusReason: "Integration test", StatusChangedAt: now, AppID: "cpo_dummy_" + uuid.NewString(), AppIDMode: constants.CPOAppIDModeDummy, AppIDUpdatedAt: now,
		CreatedAt: now, UpdatedAt: now})
	return id
}

func (f *fixture) user(name string) uuid.UUID {
	f.t.Helper()
	now, id := time.Now().UTC(), uuid.New()
	f.create(&models.User{ID: id, Email: uuid.NewString() + "@example.com", PasswordHash: "not-used", FullName: name, IsActive: true, IsVerified: true,
		PasswordChangedAt: now, CreatedAt: now, UpdatedAt: now})
	return id
}

func (f *fixture) staff(cpoID uuid.UUID, name string, role constants.CPORole) auth.Principal {
	f.t.Helper()
	now, user := time.Now().UTC(), f.user(name)
	f.create(&models.CPOMembership{ID: uuid.New(), CPOID: cpoID, UserID: user, Role: role, Status: constants.MembershipStatusActive, CreatedAt: now, UpdatedAt: now})
	return auth.Principal{UserID: user, Scope: constants.AuthScopeCPO, CPOID: &cpoID, Role: &role}
}

func (f *fixture) permission(principal auth.Principal, permission, effect string) {
	f.t.Helper()
	if err := f.db.Exec(`INSERT INTO cpo_membership_permission_overrides (membership_id, permission, effect, created_by)
        SELECT id, ?, ?, user_id FROM cpo_memberships WHERE cpo_id = ? AND user_id = ?`, permission, effect, *principal.CPOID, principal.UserID).Error; err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) row(cpoID uuid.UUID, user *uuid.UUID, at time.Time, action, entity string, entityID *uuid.UUID, details models.JSONB) uuid.UUID {
	f.t.Helper()
	if details == nil {
		details = models.JSONB{}
	}
	id := uuid.New()
	f.create(&models.AuditLog{ID: id, CPOID: &cpoID, UserID: user, Action: action, Entity: entity, EntityID: entityID, Details: details, CreatedAt: at})
	return id
}

func (f *fixture) list(principal auth.Principal, query Query) Page {
	f.t.Helper()
	page, err := f.log.List(bg, principal, query)
	if err != nil {
		f.t.Fatal(err)
	}
	return page
}

func wantError(t *testing.T, err error, status int, code string) {
	t.Helper()
	var apiErr *auth.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != status || apiErr.Code != code {
		t.Fatalf("error = %v, want %d %s", err, status, code)
	}
}

func TestActivityLogWithPostgreSQL(t *testing.T) {
	f := newFixture(t)
	riya := f.staff(f.cpo, "Riya Das", constants.CPORoleOwner)
	amit := f.staff(f.cpo, "Amit Roy", constants.CPORoleAdmin)
	superAdmin := f.user("Hidden Person")
	now := time.Now().UTC()
	customer := models.Customer{ID: uuid.New(), CPOID: f.cpo, Email: uuid.NewString() + "@example.com", PasswordHash: "x", FullName: "Asha Sen", IsVerified: true,
		PasswordChangedAt: now, Status: constants.CustomerStatusActive, CreatedAt: now, UpdatedAt: now}
	f.create(&customer)
	charger := models.Charger{ID: uuid.New(), CPOID: f.cpo, ChargerID: "abc123", OCPPIdentity: uuid.NewString(), Status: constants.ChargerStatusInactive,
		ChargerName: "Front gate", NumberOfConnectors: 1, CreatedAt: now, UpdatedAt: now}
	f.create(&charger)

	at := func(minutes int) time.Time {
		return now.Add(-time.Hour + time.Duration(minutes)*time.Minute).Truncate(time.Microsecond)
	}
	f.row(f.cpo, &superAdmin, at(0), "CPO_STATUS_SUSPENDED", "CPO", &f.cpo, models.JSONB{"reason": "Unpaid platform bill", "status": "SUSPENDED"})
	f.row(f.cpo, &riya.UserID, at(1), "AUTH_LOGIN_SUCCEEDED", "AUTH_SESSION", nil, nil)
	f.row(f.cpo, nil, at(2), "CUSTOMER_LOGIN_SUCCEEDED", "CUSTOMER_AUTH_SESSION", nil, models.JSONB{"actor_customer_id": customer.ID})
	f.row(f.cpo, &amit.UserID, at(3), "CUSTOMER_BLOCKED", "CUSTOMER", &customer.ID, models.JSONB{"reason": "Damaged a cable"})
	f.row(f.cpo, &amit.UserID, at(4), "CHARGER_UPDATED", "CPO", &f.cpo, models.JSONB{"charger_id": "abc123", "changed_fields": models.JSONB{"vendor": "ABB"}})
	f.row(f.cpo, &amit.UserID, at(5), "CHARGER_COMMAND_SENT", "CPO", &f.cpo, models.JSONB{"charger_id": charger.ID, "charger_code": "abc123", "kind": "RESET", "connector_number": 0})
	f.row(f.cpo, &riya.UserID, at(6), "COW_DRIVER_ACCOUNT_CREATED", "COW_DRIVER_ACCOUNT", nil, nil)
	f.row(f.cpo, &riya.UserID, at(7), "SOMETHING_NEW_DONE", "CPO", nil, nil)
	otherCPO := f.newCPO()
	other := f.staff(otherCPO, "Other Owner", constants.CPORoleOwner)
	f.row(otherCPO, &other.UserID, at(8), "HUB_CREATED", "CPO", nil, models.JSONB{"name": "Theirs"})

	texts := func(page Page) []string {
		result := []string{}
		for _, item := range page.Items {
			result = append(result, item.Text)
		}
		return result
	}
	want := []string{
		"Riya Das did: something new done",
		"Amit Roy sent a restart to charger abc123 (Front gate)",
		"Amit Roy changed charger abc123 (vendor)",
		"Amit Roy blocked Asha Sen",
		"TransEV platform suspended this account",
	}
	page := f.list(riya, Query{})
	if got := texts(page); !slices.Equal(got, want) {
		t.Fatalf("log = %q", got)
	}
	if platform := page.Items[4]; platform.Who.ID != nil || platform.Who.Type != WhoPlatform || platform.Reason != nil {
		t.Fatalf("platform action shows who or why: %+v", platform)
	}
	if blocked := page.Items[3]; blocked.Reason == nil || *blocked.Reason != "Damaged a cable" || blocked.Subject == nil || *blocked.Subject.ID != customer.ID || *blocked.Who.ID != amit.UserID {
		t.Fatalf("block = %+v", blocked)
	}

	from, to := at(4), at(5)
	for name, tc := range map[string]struct {
		query Query
		want  []string
	}{
		"dates":                 {Query{From: &from, To: &to}, want[2:3]},
		"staff":                 {Query{StaffID: &amit.UserID}, want[1:4]},
		"area":                  {Query{Areas: []string{"customers"}}, want[3:4]},
		"platform":              {Query{Areas: []string{AreaPlatform}}, want[4:]},
		"other":                 {Query{Areas: []string{AreaOther}}, want[:1]},
		"empty area":            {Query{Areas: []string{AreaReports}}, []string{}},
		"sign-ins":              {Query{Areas: []string{AreaSignIns}}, []string{"Riya Das signed in"}},
		"charger":               {Query{ChargerID: &charger.ID}, want[1:3]},
		"customer":              {Query{CustomerID: &customer.ID}, want[3:4]},
		"SuperAdmin not named":  {Query{StaffID: &superAdmin}, []string{}},
		"van without an action": {Query{VanID: &charger.ID}, []string{}},
		"Driver without one":    {Query{DriverID: &charger.ID}, []string{}},
	} {
		if got := texts(f.list(riya, tc.query)); !slices.Equal(got, tc.want) {
			t.Errorf("%s = %q, want %q", name, got, tc.want)
		}
	}

	seen, query := []string{}, Query{Limit: 2}
	for {
		part := f.list(riya, query)
		seen = append(seen, texts(part)...)
		if !part.HasMore {
			break
		}
		query.Before, query.BeforeID = part.NextBefore, part.NextBeforeID
	}
	if !slices.Equal(seen, want) {
		t.Fatalf("paged = %q", seen)
	}

	// Who may read it: Owner and Admin, and anyone the Owner lets.
	operator := f.staff(f.cpo, "Operator", constants.CPORoleOperator)
	_, err := f.log.List(bg, operator, Query{})
	wantError(t, err, 403, "forbidden")
	f.permission(operator, cpopermissions.ActivityRead, "ALLOW")
	if got := f.list(operator, Query{}); len(got.Items) != len(want) {
		t.Fatalf("allowed operator sees %d actions", len(got.Items))
	}
	f.permission(amit, cpopermissions.CustomersRead, "DENY")
	if got := texts(f.list(amit, Query{Areas: []string{AreaCustomers}})); !slices.Equal(got, []string{"Amit Roy blocked a customer"}) {
		t.Fatalf("customer named without customers.read: %q", got)
	}
	f.permission(amit, cpopermissions.ActivityRead, "DENY")
	_, err = f.log.List(bg, amit, Query{})
	wantError(t, err, 403, "forbidden")
	_, err = f.log.List(bg, auth.Principal{UserID: superAdmin, Scope: constants.AuthScopePlatform}, Query{})
	wantError(t, err, 403, "forbidden")
	for _, bad := range []Query{{Areas: []string{"LOST"}}, {Limit: 101}, {Limit: -1}, {Before: &now}, {From: &to, To: &from}} {
		_, err := f.log.List(bg, riya, bad)
		wantError(t, err, 400, "invalid_query")
	}
	if got := texts(f.list(other, Query{})); !slices.Equal(got, []string{"Other Owner created hub Theirs"}) {
		t.Fatalf("the other CPO's log = %q", got)
	}
}

// A real price change, written by the CPO service, reads with both prices.
func TestActivityLogPriceChangeWithPostgreSQL(t *testing.T) {
	f := newFixture(t)
	riya := f.staff(f.cpo, "Riya Das", constants.CPORoleOwner)
	box, err := security.NewSecretBox("activity", bytes.Repeat([]byte{8}, 32))
	if err != nil {
		t.Fatal(err)
	}
	service := cpo.NewService(f.db, cmsmail.NewOutbox(box), true, "dummy.connection.url")
	latitude, longitude := 22.55, 88.35
	hub, err := service.CreateHub(bg, riya, cpo.CreateHubRequest{Name: "Salt Lake", Address: "1 Sector V", State: constants.WestBengal, Latitude: &latitude, Longitude: &longitude})
	if err != nil {
		t.Fatal(err)
	}
	kind, by, unit := constants.TariffTypeFixed, constants.PriceTypeEnergy, constants.UnitKWh
	tariff, err := service.CreateHubTariff(bg, riya, hub.ID, cpo.CreateTariffRequest{PricePerUnit: decimal.RequireFromString("18"), TariffType: &kind, PriceType: &by, Units: &unit})
	if err != nil {
		t.Fatal(err)
	}
	price := decimal.RequireFromString("20")
	if _, err := service.UpdateHubTariff(bg, riya, hub.ID, tariff.ID, cpo.UpdateTariffRequest{PricePerUnit: &price}); err != nil {
		t.Fatal(err)
	}
	if err := service.DeleteHubTariff(bg, riya, hub.ID, tariff.ID); err != nil {
		t.Fatal(err)
	}
	page := f.list(riya, Query{Areas: []string{AreaPrices}})
	if len(page.Items) != 3 || page.Items[0].Text != "Riya Das deleted the price ₹20.00 of hub Salt Lake" ||
		page.Items[1].Text != "Riya Das changed the price of hub Salt Lake from ₹18.00 to ₹20.00" || page.Items[2].Text != "Riya Das added a price for hub Salt Lake" {
		t.Fatalf("price log = %+v", page.Items)
	}
	change := page.Items[1]
	if len(change.Changes) != 1 || *change.Changes[0].From != "₹18.00" || change.Changes[0].To != "₹20.00" || change.Subject.Type != "HUB" || *change.Subject.ID != hub.ID {
		t.Fatalf("price change = %+v", change)
	}
}

// Customers' own rows are most of the table; a page of staff actions must not
// read them.
func TestActivityLogUsesItsIndexWithPostgreSQL(t *testing.T) {
	f := newFixture(t)
	riya := f.staff(f.cpo, "Riya Das", constants.CPORoleOwner)
	if err := f.db.Exec(`INSERT INTO audit_logs (cpo_id, user_id, action, entity, created_at)
        SELECT ?::uuid, CASE WHEN n % 100 = 0 THEN ?::uuid END, CASE WHEN n % 100 = 0 THEN 'HUB_CREATED' ELSE 'CUSTOMER_LOGIN_SUCCEEDED' END, 'CPO', now() - n * interval '1 minute'
        FROM generate_series(1, 60000) n`, f.cpo, riya.UserID).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Exec(`ANALYZE audit_logs`).Error; err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if page := f.list(riya, Query{Limit: 100}); len(page.Items) != 100 || !page.HasMore {
		t.Fatalf("page = %d rows", len(page.Items))
	}
	if took := time.Since(started); took > time.Second {
		t.Fatalf("a page took %s", took)
	}
	var plan []string
	if err := f.db.Raw(`EXPLAIN SELECT * FROM audit_logs WHERE cpo_id = ? AND user_id IS NOT NULL ORDER BY created_at DESC, id DESC LIMIT 101`, f.cpo).Scan(&plan).Error; err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(plan, func(line string) bool { return bytes.Contains([]byte(line), []byte("ix_audit_logs_cpo_activity")) }) {
		t.Fatalf("plan = %q", plan)
	}
}
