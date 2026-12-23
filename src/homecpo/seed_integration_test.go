package homecpo

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cow"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpo"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/platformops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/subscriptions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/superadmin"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const ownerEmail = "owner@example.test"

// server stands for one installation: its own empty database plus the parts
// main.go hands to the seed.
type server struct {
	t        *testing.T
	database *gorm.DB
	box      *security.SecretBox
	deps     Dependencies
	home     config.HomeCPO
}

// newServer creates an empty, migrated database of its own, because the seed
// behaves differently on a database that already has CPOs.
func newServer(t *testing.T) *server {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	admin, adminSQL, err := db.Open(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	name := "homecpo_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err := admin.Exec(fmt.Sprintf("CREATE DATABASE %q", name)).Error; err != nil {
		adminSQL.Close()
		t.Fatalf("create empty database: %v", err)
	}
	target, err := url.Parse(base)
	if err != nil {
		t.Fatal("parse TEST_DATABASE_URL")
	}
	target.Path = "/" + name
	database, sqlDB, err := db.Open(ctx, target.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		sqlDB.Close()
		if err := admin.Exec(fmt.Sprintf("DROP DATABASE IF EXISTS %q", name)).Error; err != nil {
			t.Errorf("drop test database: %v", err)
		}
		adminSQL.Close()
	})
	if err := db.ApplyMigrations(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	box, err := security.NewSecretBox("home-cpo-test", []byte(strings.Repeat("h", 32)))
	if err != nil {
		t.Fatal(err)
	}
	return &server{
		t: t, database: database, box: box, home: validHome(),
		deps: Dependencies{
			Outbox: cmsmail.NewOutbox(box), MailEnabled: true,
			Events:   platformops.NewService(database, config.Platform{EventRetention: time.Hour}),
			Frontend: config.FrontendLinks{CPOOnboardingTemplate: "https://portal.example.test/login#cpo_id={cpo_id}"},
		},
	}
}

// start does what main.go does at one start: SuperAdmin first, then the home CPO.
func (s *server) start() (Outcome, error) {
	s.t.Helper()
	ctx := context.Background()
	var invite db.SuperadminInvite
	if s.deps.MailEnabled {
		invite = superadmin.BootstrapInvite(s.deps.Outbox)
	}
	if err := db.SeedSuperadmin(ctx, s.database, config.Superadmin{Email: ownerEmail, FullName: "Owner"}, invite); err != nil {
		s.t.Fatalf("seed SuperAdmin: %v", err)
	}
	return Seed(ctx, s.database, s.home, ownerEmail, s.deps)
}

func (s *server) mustStart(want Outcome) {
	s.t.Helper()
	got, err := s.start()
	if err != nil || got != want {
		s.t.Fatalf("start: outcome=%q err=%v, want %q", got, err, want)
	}
}

func (s *server) platform() auth.Principal {
	s.t.Helper()
	principal, ok, err := actor(s.database, ownerEmail)
	if err != nil || !ok {
		s.t.Fatalf("load SuperAdmin: ok=%v err=%v", ok, err)
	}
	return principal
}

func (s *server) count(query string, args ...any) int64 {
	s.t.Helper()
	var value int64
	if err := s.database.Raw(query, args...).Scan(&value).Error; err != nil {
		s.t.Fatal(err)
	}
	return value
}

func (s *server) exec(query string, args ...any) {
	s.t.Helper()
	if err := s.database.Exec(query, args...).Error; err != nil {
		s.t.Fatal(err)
	}
}

func (s *server) company() models.CPO {
	s.t.Helper()
	var company models.CPO
	if err := s.database.Where("gstin = ?", s.home.GSTIN).Take(&company).Error; err != nil {
		s.t.Fatal(err)
	}
	return company
}

func (s *server) subscription(cpoID uuid.UUID) models.CPOSubscription {
	s.t.Helper()
	view, err := subscriptions.NewService(s.database, s.deps.Events).GetCurrent(context.Background(), s.platform(), cpoID)
	if err != nil {
		s.t.Fatalf("current subscription: %v", err)
	}
	return view.Subscription
}

func (s *server) requirePermanent(cpoID uuid.UUID) {
	s.t.Helper()
	current := s.subscription(cpoID)
	if current.Status != "ACTIVE" || current.CurrentPeriodEndsAt.Before(time.Now().AddDate(119, 0, 0)) {
		s.t.Fatalf("subscription is not permanent: status=%s ends=%s", current.Status, current.CurrentPeriodEndsAt)
	}
}

func (s *server) mail(email, template string) cmsmail.MessagePayload {
	s.t.Helper()
	var job models.MailOutbox
	if err := s.database.Where("to_email = ? AND template = ?", email, template).Take(&job).Error; err != nil {
		s.t.Fatalf("load %s mail: %v", template, err)
	}
	plain, err := s.box.Open(job.PayloadCiphertext, []byte("ev-cms-mail:"+template+":"+email))
	if err != nil {
		s.t.Fatal(err)
	}
	var payload cmsmail.MessagePayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		s.t.Fatal(err)
	}
	return payload
}

// snapshot fingerprints every table, so a test can prove which ones changed.
func (s *server) snapshot() map[string]string {
	s.t.Helper()
	var tables []string
	if err := s.database.Raw(`SELECT tablename FROM pg_tables WHERE schemaname = 'public' ORDER BY 1`).Scan(&tables).Error; err != nil {
		s.t.Fatal(err)
	}
	if len(tables) < 50 {
		s.t.Fatalf("only %d tables found; the snapshot would prove nothing", len(tables))
	}
	result := make(map[string]string, len(tables))
	for _, table := range tables {
		var sum string
		if err := s.database.Raw(fmt.Sprintf(`SELECT count(*) || ':' || coalesce(md5(string_agg(r::text, '|' ORDER BY r::text)), '') FROM %q r`, table)).Scan(&sum).Error; err != nil {
			s.t.Fatal(err)
		}
		result[table] = sum
	}
	return result
}

func changedTables(before, after map[string]string) []string {
	var changed []string
	for table, sum := range after {
		if before[table] != sum {
			changed = append(changed, table)
		}
	}
	slices.Sort(changed)
	return changed
}

// createByHand makes a CPO the way a SuperAdmin does in the portal.
func (s *server) createByHand(request cpo.CreateRequest) uuid.UUID {
	s.t.Helper()
	ctx := context.Background()
	service := cpo.NewService(s.database, s.deps.Outbox, true, "").WithPlatformEvents(s.deps.Events).WithFrontendLinks(s.deps.Frontend)
	created, err := service.Create(ctx, s.platform(), request)
	if err != nil {
		s.t.Fatal(err)
	}
	if _, err := service.Activate(ctx, s.platform(), created.CPO.ID, cpo.LifecycleRequest{Reason: "Activated by hand"}); err != nil {
		s.t.Fatal(err)
	}
	return created.CPO.ID
}

func otherCompany() cpo.CreateRequest {
	request := createRequest(validHome())
	request.Slug, request.BusinessName = "another-operator", "Another Operator"
	request.GSTIN, request.Admin.Email = testsupport.ValidGSTIN("19"), "admin@another.example.test"
	return request
}

func TestSeedCreatesCompleteCompanyOnEmptyDatabasePostgres(t *testing.T) {
	s := newServer(t)
	s.mustStart(OutcomeCreated)

	company := s.company()
	if company.Status != constants.CPOStatusActive || company.AppIDMode != constants.CPOAppIDModeDummy ||
		!regexp.MustCompile(`^cpo_dummy_[0-9a-f]{32}$`).MatchString(company.AppID) || company.Slug != s.home.Slug {
		t.Fatalf("unexpected company: status=%s mode=%s slug=%s", company.Status, company.AppIDMode, company.Slug)
	}
	s.requirePermanent(company.ID)
	for _, item := range modules {
		if s.count(`SELECT count(*) FROM cpo_module_entitlements WHERE cpo_id = ? AND module_key = ? AND enabled`, company.ID, item.key) != 1 {
			t.Fatalf("module %s is not on", item.key)
		}
	}
	if s.count(`SELECT count(*) FROM cpo_memberships m JOIN users u ON u.id = m.user_id WHERE m.cpo_id = ? AND m.is_primary_admin AND m.role = 'ADMIN' AND m.status = 'ACTIVE' AND u.email = ? AND u.must_change_password`, company.ID, s.home.AdminEmail) != 1 {
		t.Fatal("the admin is missing or need not change the temporary password")
	}
	invitation := s.mail(s.home.AdminEmail, "CPO_STAFF_NEW_IDENTITY")
	if invitation.TemporaryPassword == "" || invitation.CPOAppID != company.AppID {
		t.Fatal("the admin's invitation lacks the temporary password or app ID")
	}
	if s.mail(ownerEmail, "PLATFORM_ADMIN_INVITE").TemporaryPassword == "" {
		t.Fatal("the SuperAdmin's invitation lacks the temporary password")
	}

	before := s.snapshot()
	s.mustStart(OutcomeComplete)
	if changed := changedTables(before, s.snapshot()); len(changed) != 0 {
		t.Fatalf("a second start changed %v", changed)
	}
}

func TestSeedSwitchedOffChangesNothingPostgres(t *testing.T) {
	s := newServer(t)
	s.home = config.HomeCPO{}
	s.mustStart(OutcomeOff)
	if s.count(`SELECT count(*) FROM cpos`) != 0 {
		t.Fatal("a switched-off seed created a CPO")
	}
	before := s.snapshot()
	s.mustStart(OutcomeOff)
	if changed := changedTables(before, s.snapshot()); len(changed) != 0 {
		t.Fatalf("a switched-off start changed %v", changed)
	}
}

func TestSeedOnlyFillsGapsOfExistingCompanyPostgres(t *testing.T) {
	s := newServer(t)
	home := s.home
	s.home.Enabled = false
	s.mustStart(OutcomeOff)
	request := createRequest(home)
	request.BusinessName, request.Slug, request.Address = "Name Set By Hand", "slug-set-by-hand", "Address set by hand"
	request.Admin.Email = "existing-admin@example.test"
	existing := s.createByHand(request)
	other := s.createByHand(otherCompany())

	s.home = home
	before := s.snapshot()
	s.mustStart(OutcomeFilled)
	want := []string{
		"audit_logs", "cow_plan_addon_offering_events", "cow_plan_addon_offerings",
		"cpo_module_entitlement_events", "cpo_module_entitlements",
		"cpo_subscription_history", "cpo_subscriptions",
		"platform_events", "subscription_plan_versions", "subscription_plans",
	}
	got := changedTables(before, s.snapshot())
	if !slices.Equal(got, want) {
		t.Fatalf("changed tables = %v, want %v", got, want)
	}
	s.requirePermanent(existing)
	if s.count(`SELECT (SELECT count(*) FROM cpo_module_entitlements WHERE cpo_id = ?) + (SELECT count(*) FROM cpo_subscriptions WHERE cpo_id = ?)`, other, other) != 0 {
		t.Fatal("another CPO received a module or subscription")
	}
	s.mustStart(OutcomeComplete)
}

func TestSeedNeverCreatesSecondCompanyPostgres(t *testing.T) {
	t.Run("two starts at once", func(t *testing.T) {
		s := newServer(t)
		s.home.Enabled = false
		s.mustStart(OutcomeOff)
		s.home.Enabled = true
		outcomes := make([]Outcome, 4)
		var group sync.WaitGroup
		for index := range outcomes {
			group.Add(1)
			go func() {
				defer group.Done()
				outcome, err := Seed(context.Background(), s.database, s.home, ownerEmail, s.deps)
				if err != nil {
					t.Errorf("concurrent start: %v", err)
				}
				outcomes[index] = outcome
			}()
		}
		group.Wait()
		slices.Sort(outcomes)
		if !slices.Equal(outcomes, []Outcome{OutcomeComplete, OutcomeComplete, OutcomeComplete, OutcomeCreated}) {
			t.Fatalf("outcomes = %v", outcomes)
		}
		if s.count(`SELECT count(*) FROM cpos`) != 1 || s.count(`SELECT count(*) FROM cpo_subscriptions`) != 1 || s.count(`SELECT count(*) FROM subscription_plans`) != 1 {
			t.Fatal("concurrent starts duplicated something")
		}
	})
	t.Run("GSTIN changed in the portal", func(t *testing.T) {
		s := newServer(t)
		s.mustStart(OutcomeCreated)
		s.exec(`UPDATE cpos SET gstin = ?`, testsupport.ValidGSTIN("19"))
		before := s.snapshot()
		s.mustStart(OutcomeNoMatch)
		if changed := changedTables(before, s.snapshot()); len(changed) != 0 {
			t.Fatalf("changed %v", changed)
		}
	})
}

func TestSeedLeavesHandMadeChoicesAlonePostgres(t *testing.T) {
	s := newServer(t)
	s.mustStart(OutcomeCreated)
	ctx, company := context.Background(), s.company()

	off, version := false, int64(1)
	if _, err := cow.SetPlatformEntitlement(ctx, s.database, s.platform(), company.ID, cow.ChangeRequest{Enabled: &off, ExpectedVersion: &version, Reason: "Switched off by hand"}); err != nil {
		t.Fatal(err)
	}
	service := cpo.NewService(s.database, s.deps.Outbox, true, "").WithPlatformEvents(s.deps.Events)
	if _, err := service.Suspend(ctx, s.platform(), company.ID, cpo.LifecycleRequest{Reason: "Suspended by hand"}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SetLiveAppID(ctx, s.platform(), company.ID, cpo.SetAppIDRequest{AppID: "home-cpo-live-0001"}); err != nil {
		t.Fatal(err)
	}
	if _, err := subscriptions.NewService(s.database, s.deps.Events).Pause(ctx, s.platform(), company.ID, subscriptions.TransitionRequest{Reason: "Paused by hand", IdempotencyKey: "pause"}); err != nil {
		t.Fatal(err)
	}
	s.exec(`UPDATE users SET email = 'new-mailbox@example.test', password_hash = 'chosen-by-the-admin', must_change_password = false WHERE email = ?`, s.home.AdminEmail)

	before := s.snapshot()
	s.mustStart(OutcomeComplete)
	if changed := changedTables(before, s.snapshot()); len(changed) != 0 {
		t.Fatalf("a restart undid choices made by hand in %v", changed)
	}
}

func TestSeedMakesSubscriptionPermanentPostgres(t *testing.T) {
	setup := func(t *testing.T, trialDays int) (*server, uuid.UUID, *subscriptions.Service) {
		s := newServer(t)
		home := s.home
		s.home.Enabled = false
		s.mustStart(OutcomeOff)
		company := s.createByHand(createRequest(home))
		s.home = home
		ctx, service := context.Background(), subscriptions.NewService(s.database, s.deps.Events)
		plan, err := service.CreatePlan(ctx, s.platform(), subscriptions.CreatePlanRequest{Code: "monthly", Name: "Monthly", Terms: subscriptions.PlanTermsInput{Currency: "INR", PriceMinor: 100, BillingInterval: "MONTHLY", IntervalCount: 1, TrialDays: trialDays}})
		if err != nil {
			t.Fatal(err)
		}
		if plan, err = service.PublishPlan(ctx, s.platform(), plan.Plan.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := service.Issue(ctx, s.platform(), company, subscriptions.IssueRequest{PlanVersionID: plan.Published[0].ID, Reason: "By hand", IdempotencyKey: "issue"}); err != nil {
			t.Fatal(err)
		}
		return s, company, service
	}
	end := subscriptions.TransitionRequest{Reason: "By hand", IdempotencyKey: "end"}

	t.Run("shorter", func(t *testing.T) {
		s, company, _ := setup(t, 0)
		s.mustStart(OutcomeFilled)
		s.requirePermanent(company)
		if s.count(`SELECT count(*) FROM cpo_subscriptions`) != 1 {
			t.Fatal("a second subscription was issued")
		}
		s.mustStart(OutcomeComplete)
	})
	t.Run("trial", func(t *testing.T) {
		s, company, _ := setup(t, 14)
		s.mustStart(OutcomeFilled)
		s.requirePermanent(company)
		s.mustStart(OutcomeComplete)
	})
	t.Run("period already over", func(t *testing.T) {
		s, company, _ := setup(t, 0)
		s.exec(`UPDATE cpo_subscriptions SET starts_at = now() - interval '3 months', current_period_starts_at = now() - interval '2 months', current_period_ends_at = now() - interval '1 month'`)
		s.mustStart(OutcomeFilled)
		s.requirePermanent(company)
	})
	t.Run("expired", func(t *testing.T) {
		s, company, service := setup(t, 0)
		if _, err := service.Expire(context.Background(), s.platform(), company, end); err != nil {
			t.Fatal(err)
		}
		s.mustStart(OutcomeFilled)
		s.requirePermanent(company)
	})
	t.Run("permanent one cancelled and its plan archived", func(t *testing.T) {
		s := newServer(t)
		s.mustStart(OutcomeCreated)
		ctx, company, service := context.Background(), s.company().ID, subscriptions.NewService(s.database, s.deps.Events)
		if _, err := service.Cancel(ctx, s.platform(), company, end); err != nil {
			t.Fatal(err)
		}
		s.mustStart(OutcomeFilled)
		s.requirePermanent(company)
		if s.count(`SELECT count(*) FROM subscription_plans`) != 1 {
			t.Fatal("the existing permanent plan was not reused")
		}
		end.IdempotencyKey = "end-again"
		if _, err := service.Cancel(ctx, s.platform(), company, end); err != nil {
			t.Fatal(err)
		}
		plans, err := service.ListPlans(ctx, s.platform())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := service.ArchivePlan(ctx, s.platform(), plans[0].Plan.ID); err != nil {
			t.Fatal(err)
		}
		s.mustStart(OutcomeFilled)
		s.requirePermanent(company)
		s.mustStart(OutcomeComplete)
	})
}

// A crash or error at any step must leave nothing behind, and the next start
// must still create the whole company.
func TestSeedCreatesAllOrNothingPostgres(t *testing.T) {
	s := newServer(t)
	home := s.home
	s.home.Enabled = false
	s.mustStart(OutcomeOff)
	s.home = home
	s.exec(`CREATE FUNCTION refuse_write() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'forced failure'; END $$`)
	before := s.snapshot()
	for _, step := range []struct{ table, event string }{
		{"cpos", "INSERT"}, {"settings", "INSERT"}, {"users", "INSERT"}, {"mail_outbox", "INSERT"},
		{"cpo_memberships", "INSERT"}, {"cpos", "UPDATE"}, {"cpo_module_entitlements", "INSERT"},
		{"subscription_plans", "INSERT"}, {"cow_plan_addon_offerings", "INSERT"},
		{"subscription_plans", "UPDATE"}, {"cpo_subscriptions", "INSERT"}, {"cpo_subscription_history", "INSERT"},
	} {
		s.exec(fmt.Sprintf(`CREATE TRIGGER refuse_write BEFORE %s ON %s FOR EACH ROW EXECUTE FUNCTION refuse_write()`, step.event, step.table))
		if outcome, err := s.start(); err == nil {
			t.Fatalf("%s on %s: the start succeeded with %q", step.event, step.table, outcome)
		}
		s.exec(fmt.Sprintf(`DROP TRIGGER refuse_write ON %s`, step.table))
		if changed := changedTables(before, s.snapshot()); len(changed) != 0 {
			t.Fatalf("%s on %s left something behind in %v", step.event, step.table, changed)
		}
	}
	s.mustStart(OutcomeCreated)
}

func TestFailedRepairDoesNotStopTheServerPostgres(t *testing.T) {
	s := newServer(t)
	s.mustStart(OutcomeCreated)
	s.exec(`DELETE FROM cpo_module_entitlement_events`)
	s.exec(`DELETE FROM cpo_module_entitlements`)
	s.exec(`CREATE FUNCTION refuse_write() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'forced failure'; END $$`)
	s.exec(`CREATE TRIGGER refuse_write BEFORE INSERT ON cpo_module_entitlements FOR EACH ROW EXECUTE FUNCTION refuse_write()`)
	s.mustStart(OutcomeNotRepaired)
	s.exec(`DROP TRIGGER refuse_write ON cpo_module_entitlements`)
	s.mustStart(OutcomeFilled)
}

func TestSeedWaitsForMailPostgres(t *testing.T) {
	s := newServer(t)
	s.deps.MailEnabled = false
	s.mustStart(OutcomeNoAdmin) // nobody could receive a password, so no SuperAdmin either
	if s.count(`SELECT (SELECT count(*) FROM users) + (SELECT count(*) FROM cpos)`) != 0 {
		t.Fatal("a start without mail created someone")
	}
	s.deps.MailEnabled = true
	home := s.home
	s.home.Enabled = false
	s.mustStart(OutcomeOff)
	s.home, s.deps.MailEnabled = home, false
	s.mustStart(OutcomeMailOff)
	s.deps.MailEnabled = true
	s.mustStart(OutcomeCreated)
}

func TestSeedUsesAnotherSuperAdminWhenConfiguredOneIsDeactivatedPostgres(t *testing.T) {
	s := newServer(t)
	s.mustStart(OutcomeCreated)
	ctx := context.Background()
	if err := db.SeedSuperadmin(ctx, s.database, config.Superadmin{Email: "second@example.test"}, superadmin.BootstrapInvite(s.deps.Outbox)); err != nil {
		t.Fatal(err)
	}
	s.exec(`UPDATE platform_admins SET is_active = false WHERE user_id = (SELECT id FROM users WHERE email = ?)`, ownerEmail)
	s.exec(`DELETE FROM cpo_module_entitlement_events`)
	s.exec(`DELETE FROM cpo_module_entitlements`)
	s.mustStart(OutcomeFilled)
	if s.count(`SELECT count(*) FROM platform_admins p JOIN users u ON u.id = p.user_id WHERE u.email = ? AND p.is_active`, ownerEmail) != 0 {
		t.Fatal("the seed reactivated a deactivated SuperAdmin")
	}
}

// Every module key PostgreSQL accepts must be in the shared list, so a new
// module cannot be added without the home company receiving it.
func TestModuleListMatchesDatabase(t *testing.T) {
	s := newServer(t)
	var definition string
	if err := s.database.Raw(`SELECT string_agg(pg_get_constraintdef(oid), ' ') FROM pg_constraint
		WHERE conrelid = 'cpo_module_entitlements'::regclass AND contype = 'c' AND pg_get_constraintdef(oid) LIKE '%module_key%'`).Scan(&definition).Error; err != nil {
		t.Fatal(err)
	}
	var allowed, listed []string
	for _, match := range regexp.MustCompile(`'([a-z0-9_]+)'`).FindAllStringSubmatch(definition, -1) {
		allowed = append(allowed, match[1])
	}
	for _, item := range modules {
		listed = append(listed, item.key)
	}
	slices.Sort(allowed)
	slices.Sort(listed)
	if len(allowed) == 0 || !slices.Equal(allowed, listed) {
		t.Fatalf("database accepts modules %v, the shared list has %v: add the missing one to modules.go", allowed, listed)
	}
}
