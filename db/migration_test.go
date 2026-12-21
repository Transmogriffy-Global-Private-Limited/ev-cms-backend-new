package db

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
)

func TestEmbeddedMigrationsArePresentAndOrdered(t *testing.T) {
	t.Parallel()

	names, err := embeddedMigrationNames()
	if err != nil {
		t.Fatalf("discover embedded migrations: %v", err)
	}
	if len(names) == 0 {
		t.Fatal("expected at least one embedded migration")
	}
	if !slices.IsSorted(names) {
		t.Fatalf("migrations are not ordered: %v", names)
	}

	for _, name := range names {
		body, err := migrationFiles.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatalf("read migration %q: %v", name, err)
		}
		if len(body) == 0 {
			t.Fatalf("migration %q is empty", name)
		}

		downName, err := matchingDownMigration(name)
		if err != nil {
			t.Fatalf("find down migration for %q: %v", name, err)
		}
		downBody, err := migrationFiles.ReadFile("migrations/" + downName)
		if err != nil {
			t.Fatalf("read down migration %q: %v", downName, err)
		}
		if len(downBody) == 0 {
			t.Fatalf("down migration %q is empty", downName)
		}
	}
}

func TestCustomerCPOChangeMigrationPreservesHistoricalSupportAndRefusesUnsafeRollback(t *testing.T) {
	t.Parallel()
	upBody, err := migrationFiles.ReadFile("migrations/000072_customer_cpo_support.up.sql")
	if err != nil {
		t.Fatalf("read customer CPO support migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000072_customer_cpo_support.down.sql")
	if err != nil {
		t.Fatalf("read customer CPO support rollback migration: %v", err)
	}
	upSQL, downSQL := string(upBody), string(downBody)
	for _, required := range []string{
		"DEFAULT 'CPO_PLATFORM'",
		"fk_support_tickets_customer_cpo FOREIGN KEY (cpo_id, customer_id)",
		"chk_support_tickets_channel_actor",
		"author_customer_id uuid",
		"actor_customer_id uuid",
		"CUSTOMER_CPO_SUPPORT_TICKET_CREATED",
	} {
		if !strings.Contains(upSQL, required) {
			t.Errorf("customer CPO support migration missing %q", required)
		}
	}
	for _, required := range []string{
		"cannot roll back migration 72 while CUSTOMER_CPO support history exists",
		"cannot roll back migration 72 while customer support mail intents exist",
	} {
		if !strings.Contains(downSQL, required) {
			t.Errorf("customer CPO support rollback does not preserve history: missing %q", required)
		}
	}
}

func TestCustomerCPOActorOwnershipHardeningMigrationBindsActorsToTicketOwner(t *testing.T) {
	t.Parallel()
	upBody, err := migrationFiles.ReadFile("migrations/000073_harden_customer_cpo_support_actor_ownership.up.sql")
	if err != nil {
		t.Fatalf("read customer actor ownership migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000073_harden_customer_cpo_support_actor_ownership.down.sql")
	if err != nil {
		t.Fatalf("read customer actor ownership rollback migration: %v", err)
	}
	upSQL, downSQL := string(upBody), string(downBody)
	for _, required := range []string{
		"uq_support_tickets_id_customer UNIQUE (id, customer_id)",
		"FOREIGN KEY (ticket_id, author_customer_id)",
		"FOREIGN KEY (ticket_id, actor_customer_id)",
		"REFERENCES support_tickets (id, customer_id)",
		"actor ownership does not match its ticket",
	} {
		if !strings.Contains(upSQL, required) {
			t.Errorf("customer actor ownership migration missing %q", required)
		}
	}
	if regexp.MustCompile(`(?mi)^\s*(DELETE\s+FROM|UPDATE\s+support_ticket)`).MatchString(upSQL) {
		t.Fatal("customer actor ownership migration must not rewrite or delete support history")
	}
	for _, required := range []string{
		"DROP CONSTRAINT fk_support_ticket_events_ticket_customer",
		"DROP CONSTRAINT fk_support_ticket_messages_ticket_customer",
		"DROP CONSTRAINT uq_support_tickets_id_customer",
		"FOREIGN KEY (actor_customer_id) REFERENCES customers(id)",
		"FOREIGN KEY (author_customer_id) REFERENCES customers(id)",
	} {
		if !strings.Contains(downSQL, required) {
			t.Errorf("customer actor ownership rollback missing %q", required)
		}
	}
}

func TestCustomerCPOOwnerImmutabilityMigrationPreventsActorHistoryRewrite(t *testing.T) {
	t.Parallel()
	upBody, err := migrationFiles.ReadFile("migrations/000074_harden_customer_support_owner_immutability.up.sql")
	if err != nil {
		t.Fatalf("read customer owner immutability migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000074_harden_customer_support_owner_immutability.down.sql")
	if err != nil {
		t.Fatalf("read customer owner immutability rollback migration: %v", err)
	}
	upSQL, downSQL := string(upBody), string(downBody)
	for name, actorColumn := range map[string]string{
		"fk_support_ticket_messages_ticket_customer": "author_customer_id",
		"fk_support_ticket_events_ticket_customer":   "actor_customer_id",
	} {
		upConstraint := regexp.MustCompile(`(?is)ADD\s+CONSTRAINT\s+` + name + `\s+FOREIGN\s+KEY\s*\(\s*ticket_id\s*,\s*` + actorColumn + `\s*\)\s+REFERENCES\s+support_tickets\s*\(\s*id\s*,\s*customer_id\s*\)\s+ON\s+UPDATE\s+RESTRICT\s+ON\s+DELETE\s+CASCADE`)
		if !upConstraint.MatchString(upSQL) {
			t.Errorf("migration 74 does not make %s restrict ticket-owner updates while preserving cascade delete", name)
		}
		downConstraint := regexp.MustCompile(`(?is)ADD\s+CONSTRAINT\s+` + name + `\s+FOREIGN\s+KEY\s*\(\s*ticket_id\s*,\s*` + actorColumn + `\s*\)\s+REFERENCES\s+support_tickets\s*\(\s*id\s*,\s*customer_id\s*\)\s+ON\s+UPDATE\s+CASCADE\s+ON\s+DELETE\s+CASCADE`)
		if !downConstraint.MatchString(downSQL) {
			t.Errorf("migration 74 rollback does not restore migration 73 behavior for %s", name)
		}
	}
	if regexp.MustCompile(`(?mi)^\s*(DELETE\s+FROM|UPDATE\s+support_ticket)`).MatchString(upSQL) || regexp.MustCompile(`(?mi)^\s*(DELETE\s+FROM|UPDATE\s+support_ticket)`).MatchString(downSQL) {
		t.Fatal("migration 74 must be schema-only and must not rewrite or delete support history")
	}
}

func TestMatchingDownMigrationRejectsInvalidVersion(t *testing.T) {
	t.Parallel()

	if _, err := matchingDownMigration("000001_cms_schema.sql"); err == nil {
		t.Fatal("expected invalid up migration name to fail")
	}
}

func TestChargerOperationGetConfigurationMigrationPreservesBoundedKindCatalog(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile("migrations/000065_allow_get_configuration_charger_operation.up.sql")
	if err != nil {
		t.Fatalf("read charger-operation kind up migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000065_allow_get_configuration_charger_operation.down.sql")
	if err != nil {
		t.Fatalf("read charger-operation kind down migration: %v", err)
	}
	upSQL, downSQL := string(upBody), string(downBody)
	if !strings.Contains(upSQL, "DROP CONSTRAINT charger_operations_kind_check") || !strings.Contains(upSQL, "ADD CONSTRAINT charger_operations_kind_check") || !strings.Contains(upSQL, "CHECK (kind IN") {
		t.Fatal("up migration does not replace the bounded charger-operation kind constraint")
	}
	for _, kind := range []string{"RESET", "UNLOCK_CONNECTOR", "CHANGE_AVAILABILITY", "CLEAR_CACHE", "CHANGE_CONFIGURATION", "TRIGGER_MESSAGE", "GET_CONFIGURATION"} {
		if !strings.Contains(upSQL, "'"+kind+"'") {
			t.Errorf("up migration does not permit %q", kind)
		}
	}
	if !strings.Contains(downSQL, "WHERE kind = 'GET_CONFIGURATION'") || !strings.Contains(downSQL, "RAISE EXCEPTION") || !strings.Contains(downSQL, "cannot rollback charger operation kind constraint while GET_CONFIGURATION rows exist") {
		t.Fatal("down migration does not fail safely when GET_CONFIGURATION history exists")
	}
	restoredAt := strings.LastIndex(downSQL, "ADD CONSTRAINT charger_operations_kind_check")
	if restoredAt < 0 {
		t.Fatal("down migration does not restore charger_operations_kind_check")
	}
	restoredConstraint := downSQL[restoredAt:]
	if strings.Contains(restoredConstraint, "'GET_CONFIGURATION'") {
		t.Fatal("down migration must restore the original six-kind constraint")
	}
	for _, kind := range []string{"RESET", "UNLOCK_CONNECTOR", "CHANGE_AVAILABILITY", "CLEAR_CACHE", "CHANGE_CONFIGURATION", "TRIGGER_MESSAGE"} {
		if !strings.Contains(restoredConstraint, "'"+kind+"'") {
			t.Errorf("down migration does not restore %q", kind)
		}
	}
}

func TestMailOutboxTemplateCatalogMigrationMatchesApplication(t *testing.T) {
	t.Parallel()

	// Migration 110 is the latest catalogue owner (migration 84 plus the
	// customer account-deleted mail); the rollback guards of migrations 72,
	// 84 and 110 still apply.
	upBody, err := migrationFiles.ReadFile("migrations/000110_wallet_accounts.up.sql")
	if err != nil {
		t.Fatalf("read mail outbox template-catalog up migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000072_customer_cpo_support.down.sql")
	if err != nil {
		t.Fatalf("read mail outbox template-catalog down migration: %v", err)
	}
	driverDownBody, err := migrationFiles.ReadFile("migrations/000084_cow_driver_auth.down.sql")
	if err != nil {
		t.Fatalf("read driver mail template-catalog down migration: %v", err)
	}
	accountsDownBody, err := migrationFiles.ReadFile("migrations/000110_wallet_accounts.down.sql")
	if err != nil {
		t.Fatalf("read account-deleted mail template-catalog down migration: %v", err)
	}
	for _, required := range []string{
		"cannot roll back migration 110 while deleted customers, office wallet actions or account-deleted mails exist",
		"template = 'CUSTOMER_ACCOUNT_DELETED'",
		"'DRIVER_SIGNUP_OTP','DRIVER_LOGIN_OTP','DRIVER_PASSWORD_RESET_OTP')) NOT VALID",
	} {
		if !strings.Contains(string(accountsDownBody), required) {
			t.Errorf("migration 110 down is missing %q", required)
		}
	}
	upSQL, downSQL := string(upBody), string(downBody)
	for _, required := range []string{
		"cannot roll back migration 84 while CoW Driver accounts, signup challenges or Driver mail intents exist",
		"'DRIVER_SIGNUP_OTP','DRIVER_LOGIN_OTP','DRIVER_PASSWORD_RESET_OTP'",
	} {
		if !strings.Contains(string(driverDownBody), required) {
			t.Errorf("migration 84 down is missing %q", required)
		}
	}
	for _, required := range []string{"DROP CONSTRAINT IF EXISTS chk_mail_outbox_template", "ADD CONSTRAINT chk_mail_outbox_template", "NOT VALID"} {
		if !strings.Contains(upSQL, required) {
			t.Errorf("up migration is missing %q", required)
		}
	}
	expected := make(map[string]struct{})
	for _, template := range cmsmail.SupportedDurableTemplateNames() {
		expected[template] = struct{}{}
	}
	mailConstraintAt := strings.Index(upSQL, "ALTER TABLE mail_outbox ADD CONSTRAINT chk_mail_outbox_template")
	if mailConstraintAt < 0 {
		t.Fatal("up migration does not add the mail outbox template constraint")
	}
	actual := mailOutboxTemplateNames(upSQL[mailConstraintAt:])
	if len(actual) != len(expected) {
		t.Errorf("up migration template count = %d, want %d; got %#v", len(actual), len(expected), actual)
	}
	for template := range expected {
		if _, ok := actual[template]; !ok {
			t.Errorf("up migration is missing supported template %q", template)
		}
	}
	for template := range actual {
		if _, ok := expected[template]; !ok {
			t.Errorf("up migration permits non-application template %q", template)
		}
	}
	for _, staleTemplate := range []string{"CPO_SUBSCRIPTION_CHANGED", "CPO_PLATFORM_INVOICE_ISSUED"} {
		if strings.Contains(upSQL, "'"+staleTemplate+"'") {
			t.Errorf("up migration still permits stale template %q", staleTemplate)
		}
	}
	for _, required := range []string{
		"cannot roll back migration 72 while customer support mail intents exist",
		"CPO_SUPPORT_TICKET_CREATED",
		"CPO_SUPPORT_TICKET_REOPENED",
		"CUSTOMER_CPO_SUPPORT_TICKET_CREATED",
		"CUSTOMER_CPO_SUPPORT_TICKET_REPLY",
		"CUSTOMER_CPO_SUPPORT_TICKET_STATUS_CHANGED",
	} {
		if !strings.Contains(downSQL, required) {
			t.Errorf("down migration is missing %q", required)
		}
	}
}

var quotedMailOutboxTemplate = regexp.MustCompile(`'([A-Z_]+)'`)

func mailOutboxTemplateNames(sql string) map[string]struct{} {
	templates := make(map[string]struct{})
	for _, match := range quotedMailOutboxTemplate.FindAllStringSubmatch(sql, -1) {
		templates[match[1]] = struct{}{}
	}
	return templates
}

func TestCommercialTaxAndChargerHubPrerequisiteMigrationIsGuarded(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile("migrations/000038_separate_tariff_gst_and_require_charger_hub.up.sql")
	if err != nil {
		t.Fatalf("read commercial-tax migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000038_separate_tariff_gst_and_require_charger_hub.down.sql")
	if err != nil {
		t.Fatalf("read commercial-tax rollback migration: %v", err)
	}
	upSQL, downSQL := string(upBody), string(downBody)
	for _, required := range []string{
		"WHERE gst_id IS NOT NULL",
		"DROP COLUMN gst_id",
		"chargers_customer_visibility_requires_hub",
		"chargers_active_requires_hub",
		"ALTER COLUMN customer_visibility SET DEFAULT FALSE",
	} {
		if !strings.Contains(upSQL, required) {
			t.Errorf("migration is missing %q", required)
		}
	}
	if !strings.Contains(downSQL, "ADD COLUMN gst_id uuid") || !strings.Contains(downSQL, "fk_tariffs_gst") {
		t.Error("rollback does not restore the nullable legacy tariff GST shape")
	}
}

func TestHubSanctionLoadMigrationPreservesNonNegativeInvariant(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile("migrations/000016_add_sanction_load_to_hubs.up.sql")
	if err != nil {
		t.Fatalf("read sanction-load migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000016_add_sanction_load_to_hubs.down.sql")
	if err != nil {
		t.Fatalf("read sanction-load rollback migration: %v", err)
	}

	if !strings.Contains(string(upBody), "chk_hubs_sanction_load") ||
		!strings.Contains(string(upBody), "CHECK (sanction_load >= 0)") {
		t.Fatal("sanction-load migration does not enforce a non-negative value")
	}
	if !strings.Contains(string(downBody), "DROP COLUMN sanction_load") {
		t.Fatal("sanction-load rollback does not remove the added column")
	}
	if !strings.Contains(string(upBody), "ALTER COLUMN hub_id DROP NOT NULL") {
		t.Fatal("sanction-load migration does not enable independent charger creation")
	}
	if !strings.Contains(string(downBody), "ALTER COLUMN hub_id SET NOT NULL") ||
		!strings.Contains(string(downBody), "independent chargers exist") {
		t.Fatal("sanction-load rollback does not protect independent chargers")
	}
}

func TestInitialMigrationContainsCompleteCMSDomain(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile("migrations/000001_cms_schema.up.sql")
	if err != nil {
		t.Fatalf("read initial up migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000001_cms_schema.down.sql")
	if err != nil {
		t.Fatalf("read initial down migration: %v", err)
	}

	tables := []string{
		"users",
		"user_settings",
		"platform_admins",
		"cpos",
		"cpo_memberships",
		"user_groups",
		"customers",
		"hubs",
		"chargers",
		"connectors",
		"user_group_hubs",
		"user_group_chargers",
		"customer_favorite_hubs",
		"customer_favorite_chargers",
		"gsts",
		"tariffs",
		"wallets",
		"charging_sessions",
		"wallet_transactions",
		"payments",
		"audit_logs",
	}

	upSQL := strings.ReplaceAll(string(upBody), "\r\n", "\n")
	downSQL := strings.ReplaceAll(string(downBody), "\r\n", "\n")
	for _, table := range tables {
		if !strings.Contains(upSQL, "CREATE TABLE "+table) {
			t.Errorf("up migration does not create table %q", table)
		}
		if !strings.Contains(downSQL, "DROP TABLE IF EXISTS "+table) {
			t.Errorf("down migration does not drop table %q", table)
		}
	}
	if !strings.Contains(upSQL, "hub_id uuid,\n    charger_id varchar(6)") {
		t.Fatal("initial migration does not allow a charger to be created without a hub")
	}
}

func TestWalletRazorpayRechargeMigrationContainsDurableProviderRecords(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile("migrations/000022_wallet_razorpay_recharge.up.sql")
	if err != nil {
		t.Fatalf("read Razorpay recharge up migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000022_wallet_razorpay_recharge.down.sql")
	if err != nil {
		t.Fatalf("read Razorpay recharge down migration: %v", err)
	}
	upSQL := string(upBody)
	downSQL := string(downBody)
	for _, table := range []string{
		"wallet_recharge_orders",
		"wallet_recharge_payments",
		"wallet_recharge_refunds",
	} {
		if !strings.Contains(upSQL, "CREATE TABLE "+table) {
			t.Errorf("up migration does not create table %q", table)
		}
		if !strings.Contains(downSQL, "DROP TABLE IF EXISTS "+table) {
			t.Errorf("down migration does not drop table %q", table)
		}
	}
	for _, column := range []string{
		"provider_order_id",
		"provider_payment_id",
		"provider_refund_id",
		"provider_payload",
		"payment_signature",
		"recharge_order_id",
	} {
		if !strings.Contains(upSQL, column) {
			t.Errorf("up migration does not retain provider field %q", column)
		}
	}
}

func TestAuthMigrationContainsCredentialBoundary(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile("migrations/000002_auth_credentials.up.sql")
	if err != nil {
		t.Fatalf("read auth up migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000002_auth_credentials.down.sql")
	if err != nil {
		t.Fatalf("read auth down migration: %v", err)
	}

	tables := []string{
		"auth_challenges",
		"auth_sessions",
		"auth_refresh_tokens",
		"mail_outbox",
		"auth_rate_limits",
		"cpo_integrations",
	}
	upSQL := string(upBody)
	downSQL := string(downBody)
	for _, table := range tables {
		if !strings.Contains(upSQL, "CREATE TABLE "+table) {
			t.Errorf("up migration does not create table %q", table)
		}
		if !strings.Contains(downSQL, "DROP TABLE IF EXISTS "+table) {
			t.Errorf("down migration does not drop table %q", table)
		}
	}

	for _, column := range []string{
		"mfa_enabled",
		"password_changed_at",
		"failed_login_attempts",
		"locked_until",
		"last_login_at",
	} {
		if !strings.Contains(upSQL, "ADD COLUMN "+column) {
			t.Errorf("up migration does not add users.%s", column)
		}
		if !strings.Contains(downSQL, "DROP COLUMN IF EXISTS "+column) {
			t.Errorf("down migration does not remove users.%s", column)
		}
	}
}

func TestCompleteSuperadminMigrationContainsAuthorityMailAndNotifications(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile("migrations/000014_complete_superadmin_surface.up.sql")
	if err != nil {
		t.Fatalf("read complete Superadmin up migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000014_complete_superadmin_surface.down.sql")
	if err != nil {
		t.Fatalf("read complete Superadmin down migration: %v", err)
	}
	upSQL := string(upBody)
	downSQL := string(downBody)
	for _, table := range []string{"platform_announcements", "platform_notifications"} {
		if !strings.Contains(upSQL, "CREATE TABLE "+table) {
			t.Errorf("up migration does not create %s", table)
		}
		if !strings.Contains(downSQL, "DROP TABLE IF EXISTS "+table) {
			t.Errorf("down migration does not remove %s", table)
		}
	}
	for _, column := range []string{"is_active", "status_reason", "status_changed_at", "status_changed_by_user_id", "updated_at"} {
		if !strings.Contains(upSQL, "ADD COLUMN "+column) {
			t.Errorf("up migration does not add platform_admins.%s", column)
		}
		if !strings.Contains(downSQL, "DROP COLUMN "+column) {
			t.Errorf("down migration does not remove platform_admins.%s", column)
		}
	}
	for _, required := range []string{"PLATFORM_ADMIN_INVITE", "PLATFORM_ADMIN_GRANTED", "CANCELED", "ix_platform_notifications_recipient_created"} {
		if !strings.Contains(upSQL, required) {
			t.Errorf("up migration is missing %q", required)
		}
	}
}

func TestTariffEffectiveDatesMigrationUsesTenantScopedTimestamptzExclusion(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile("migrations/000015_tariff_effective_dates.up.sql")
	if err != nil {
		t.Fatalf("read tariff effective-dates up migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000015_tariff_effective_dates.down.sql")
	if err != nil {
		t.Fatalf("read tariff effective-dates down migration: %v", err)
	}
	upSQL := string(upBody)
	downSQL := string(downBody)
	for _, required := range []string{
		"start_date timestamptz",
		"end_date timestamptz",
		"btree_gist",
		"tstzrange",
		"tariffs_active_effective_period_exclusion",
		"charger_id IS NOT DISTINCT FROM older.charger_id",
		"user_group_id IS NOT DISTINCT FROM older.user_group_id",
	} {
		if !strings.Contains(upSQL, required) {
			t.Errorf("up migration is missing %q", required)
		}
	}
	for _, required := range []string{
		"tariffs_active_effective_period_exclusion",
		"tariffs_effective_dates_check",
		"DROP COLUMN IF EXISTS end_date",
		"DROP COLUMN IF EXISTS start_date",
	} {
		if !strings.Contains(downSQL, required) {
			t.Errorf("down migration is missing %q", required)
		}
	}
}

func TestTariffTargetingCorrectionMigrationMakesOneExplicitTarget(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile("migrations/000037_correct_tariff_targeting.up.sql")
	if err != nil {
		t.Fatalf("read tariff-targeting migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000037_correct_tariff_targeting.down.sql")
	if err != nil {
		t.Fatalf("read tariff-targeting rollback migration: %v", err)
	}
	upSQL := string(upBody)
	downSQL := string(downBody)
	for _, required := range []string{
		"ALTER COLUMN hub_id DROP NOT NULL",
		"assigned_to = 'usergroup'::tariff_assignment_type",
		"assigned_to = 'charger'::tariff_assignment_type",
		"assigned_to = 'hub'::tariff_assignment_type",
		"tariffs_exactly_one_target",
		"tariffs_target_matches_assigned_to",
		"FOREIGN KEY (cpo_id, charger_id)",
		"REFERENCES chargers(cpo_id, id)",
		"tariffs_active_effective_period_exclusion",
	} {
		if !strings.Contains(upSQL, required) {
			t.Errorf("up migration is missing %q", required)
		}
	}
	for _, required := range []string{
		"cannot roll back tariff targeting",
		"ALTER COLUMN hub_id SET NOT NULL",
		"FOREIGN KEY (cpo_id, hub_id, charger_id)",
		"tariffs_exactly_one_target",
		"tariffs_target_matches_assigned_to",
	} {
		if !strings.Contains(downSQL, required) {
			t.Errorf("down migration is missing %q", required)
		}
	}
}

func TestTemporalTariffFallbackMigrationGuardsHierarchyAndPublishedHubFloor(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile("migrations/000044_temporal_tariff_fallback.up.sql")
	if err != nil {
		t.Fatalf("read temporal tariff fallback migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000044_temporal_tariff_fallback.down.sql")
	if err != nil {
		t.Fatalf("read temporal tariff fallback rollback migration: %v", err)
	}
	upSQL := string(upBody)
	downSQL := string(downBody)
	for _, required := range []string{
		"DROP CONSTRAINT IF EXISTS tariffs_active_effective_period_exclusion",
		"tariffs_temporal_dates_check",
		"uq_tariffs_enabled_target_root",
		"uq_tariffs_enabled_target_open_start",
		"ix_tariffs_enabled_target_temporal",
		"validate_temporal_tariff_target",
		"tariffs_temporal_target_guard",
		"guard_tariff_target_immutable",
		"tariffs_target_immutable_guard",
		"NEW.cpo_id IS DISTINCT FROM OLD.cpo_id",
		"NEW.assigned_to IS DISTINCT FROM OLD.assigned_to",
		"NEW.hub_id IS DISTINCT FROM OLD.hub_id",
		"NEW.charger_id IS DISTINCT FROM OLD.charger_id",
		"NEW.user_group_id IS DISTINCT FROM OLD.user_group_id",
		"hubs_customer_visible_tariff_root_guard",
		"customer-visible hub requires one enabled unbounded hub tariff",
		"strictly nested",
	} {
		if !strings.Contains(upSQL, required) {
			t.Errorf("up migration is missing %q", required)
		}
	}
	hubRootGuardStart := strings.Index(upSQL, "CREATE OR REPLACE FUNCTION guard_customer_visible_hub_tariff_root()")
	if hubRootGuardStart < 0 {
		t.Fatal("up migration is missing guard_customer_visible_hub_tariff_root")
	}
	hubRootGuardEnd := strings.Index(upSQL[hubRootGuardStart:], "$$;")
	if hubRootGuardEnd < 0 {
		t.Fatal("could not isolate guard_customer_visible_hub_tariff_root body")
	}
	hubRootGuard := upSQL[hubRootGuardStart : hubRootGuardStart+hubRootGuardEnd]
	hubLock := "pg_advisory_xact_lock(hashtextextended('tariff:' || NEW.cpo_id::text || ':hub:' || NEW.id::text, 0))"
	hubLockIndex := strings.Index(hubRootGuard, hubLock)
	rootFloorCheckIndex := strings.Index(hubRootGuard, "IF NOT EXISTS (")
	if hubLockIndex < 0 {
		t.Errorf("Hub root guard does not acquire the tariff Hub advisory lock %q", hubLock)
	}
	if rootFloorCheckIndex < 0 {
		t.Error("Hub root guard is missing its root-floor check")
	} else if hubLockIndex >= rootFloorCheckIndex {
		t.Error("Hub root guard must acquire the tariff Hub advisory lock before its root-floor check")
	}
	for _, required := range []string{
		"cannot roll back temporal tariff fallback",
		"DROP TRIGGER IF EXISTS tariffs_temporal_target_guard",
		"DROP TRIGGER IF EXISTS tariffs_target_immutable_guard",
		"DROP FUNCTION IF EXISTS guard_tariff_target_immutable",
		"DROP INDEX IF EXISTS uq_tariffs_enabled_target_root",
		"tariffs_effective_dates_check",
		"tariffs_active_effective_period_exclusion",
	} {
		if !strings.Contains(downSQL, required) {
			t.Errorf("down migration is missing %q", required)
		}
	}
}

func TestCPOProvisioningMigrationContainsAppIdentityAndOnboarding(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile("migrations/000003_cpo_provisioning.up.sql")
	if err != nil {
		t.Fatalf("read CPO provisioning up migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000003_cpo_provisioning.down.sql")
	if err != nil {
		t.Fatalf("read CPO provisioning down migration: %v", err)
	}
	upSQL := string(upBody)
	downSQL := string(downBody)
	for _, column := range []string{
		"must_change_password",
		"app_id",
		"app_id_mode",
		"app_id_updated_at",
	} {
		if !strings.Contains(upSQL, "ADD COLUMN "+column) {
			t.Errorf("up migration does not add %s", column)
		}
		if !strings.Contains(downSQL, "DROP COLUMN IF EXISTS "+column) {
			t.Errorf("down migration does not remove %s", column)
		}
	}
	for _, template := range []string{
		"CPO_ADMIN_WELCOME",
		"CPO_MEMBERSHIP_ASSIGNED",
		"PASSWORD_CHANGE_REMINDER",
	} {
		if !strings.Contains(upSQL, template) {
			t.Errorf("up migration does not allow mail template %s", template)
		}
	}
}

func TestCustomerSignupMigrationContainsDurableChallenge(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile("migrations/000004_customer_signup.up.sql")
	if err != nil {
		t.Fatalf("read customer signup up migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000004_customer_signup.down.sql")
	if err != nil {
		t.Fatalf("read customer signup down migration: %v", err)
	}
	upSQL := string(upBody)
	downSQL := string(downBody)
	if !strings.Contains(upSQL, "CREATE TABLE customer_signup_challenges") {
		t.Error("up migration does not create customer_signup_challenges")
	}
	if !strings.Contains(downSQL, "DROP TABLE IF EXISTS customer_signup_challenges") {
		t.Error("down migration does not drop customer_signup_challenges")
	}
	if !strings.Contains(upSQL, "CUSTOMER_SIGNUP_OTP") {
		t.Error("up migration does not allow CUSTOMER_SIGNUP_OTP")
	}
}

func TestCustomerAuthenticationMigrationContainsSessionScope(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile("migrations/000005_customer_authentication.up.sql")
	if err != nil {
		t.Fatalf("read customer authentication up migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000005_customer_authentication.down.sql")
	if err != nil {
		t.Fatalf("read customer authentication down migration: %v", err)
	}
	upSQL := string(upBody)
	downSQL := string(downBody)
	for _, required := range []string{
		"ADD COLUMN customer_id",
		"scope = 'CUSTOMER'",
		"CUSTOMER_LOGIN_2FA",
		"CUSTOMER_PASSWORD_RESET",
		"CUSTOMER_LOGIN_OTP",
		"CUSTOMER_PASSWORD_RESET_OTP",
	} {
		if !strings.Contains(upSQL, required) {
			t.Errorf("customer authentication up migration missing %q", required)
		}
	}
	if !strings.Contains(downSQL, "DROP COLUMN customer_id") {
		t.Error("customer authentication down migration does not remove customer_id")
	}
}

func TestCPOScopedCustomerAccountMigrationSeparatesAdministrativeIdentity(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile("migrations/000020_cpo_scoped_customer_accounts.up.sql")
	if err != nil {
		t.Fatalf("read CPO-local customer account migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000020_cpo_scoped_customer_accounts.down.sql")
	if err != nil {
		t.Fatalf("read CPO-local customer rollback migration: %v", err)
	}
	upSQL := string(upBody)
	downSQL := string(downBody)
	for _, required := range []string{
		"requires an empty customers table",
		"DROP COLUMN IF EXISTS user_id",
		"CREATE UNIQUE INDEX uq_cpo_customer_email",
		"CREATE UNIQUE INDEX uq_customers_cpo_id_identity ON customers (cpo_id, id)",
		"chk_customers_failed_login_attempts",
		"CREATE TABLE customer_auth_challenges",
		"CREATE TABLE customer_auth_sessions",
		"CREATE TABLE customer_auth_refresh_tokens",
		"fk_customer_auth_challenge_account",
		"fk_customer_auth_session_account",
	} {
		if !strings.Contains(upSQL, required) {
			t.Errorf("CPO-local customer account migration missing %q", required)
		}
	}
	if !strings.Contains(downSQL, "CPO-local credentials cannot be reconstructed") {
		t.Fatal("customer-account rollback does not fail safely when customer data exists")
	}
}

func TestPlatformOperationsMigrationContainsDurableEventsAndWorkers(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile("migrations/000006_platform_operations.up.sql")
	if err != nil {
		t.Fatalf("read platform operations up migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000006_platform_operations.down.sql")
	if err != nil {
		t.Fatalf("read platform operations down migration: %v", err)
	}
	upSQL := string(upBody)
	downSQL := string(downBody)
	for _, table := range []string{"platform_events", "worker_instances"} {
		if !strings.Contains(upSQL, "CREATE TABLE "+table) {
			t.Errorf("platform operations up migration does not create %s", table)
		}
		if !strings.Contains(downSQL, "DROP TABLE IF EXISTS "+table) {
			t.Errorf("platform operations down migration does not remove %s", table)
		}
	}
	for _, required := range []string{
		"GENERATED ALWAYS AS IDENTITY",
		"expires_at",
		"last_heartbeat_at",
		"uq_worker_instances_identity",
	} {
		if !strings.Contains(upSQL, required) {
			t.Errorf("platform operations migration missing %q", required)
		}
	}
}

func TestWorkerCurrentInstanceMigrationPreservesHistoryAndOneCurrentProjection(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile("migrations/000039_make_worker_current_instance_explicit.up.sql")
	if err != nil {
		t.Fatalf("read worker-current migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000039_make_worker_current_instance_explicit.down.sql")
	if err != nil {
		t.Fatalf("read worker-current rollback: %v", err)
	}
	upSQL, downSQL := string(upBody), string(downBody)
	for _, required := range []string{
		"ADD COLUMN is_current boolean NOT NULL DEFAULT false",
		"PARTITION BY worker_name",
		"uq_worker_instances_current_worker",
		"WHERE is_current = true",
	} {
		if !strings.Contains(upSQL, required) {
			t.Errorf("worker-current migration missing %q", required)
		}
	}
	if !strings.Contains(downSQL, "DROP INDEX IF EXISTS uq_worker_instances_current_worker") ||
		!strings.Contains(downSQL, "DROP COLUMN IF EXISTS is_current") {
		t.Error("worker-current rollback does not remove only the new projection shape")
	}
}

func TestAuthChallengeAndGSTInvariantMigrationIsGuardedAndReversible(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile("migrations/000046_auth_challenge_and_readiness_invariants.up.sql")
	if err != nil {
		t.Fatalf("read auth-invariant migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000046_auth_challenge_and_readiness_invariants.down.sql")
	if err != nil {
		t.Fatalf("read auth-invariant rollback: %v", err)
	}
	upSQL, downSQL := string(upBody), string(downBody)
	for _, required := range []string{
		"000046 refuses duplicate current auth challenges",
		"uq_auth_challenges_current_identity_purpose",
		"uq_customer_auth_challenges_current_identity_purpose",
		"uq_customer_signup_challenges_current_identity",
		"ALTER TABLE gsts ALTER COLUMN state SET NOT NULL",
		"cannot require gsts.state while NULL GST state rows exist",
	} {
		if !strings.Contains(upSQL, required) {
			t.Errorf("auth-invariant migration missing %q", required)
		}
	}
	for _, required := range []string{
		"DROP INDEX IF EXISTS uq_auth_challenges_current_identity_purpose",
		"DROP INDEX IF EXISTS uq_customer_auth_challenges_current_identity_purpose",
		"DROP INDEX IF EXISTS uq_customer_signup_challenges_current_identity",
		"ALTER TABLE gsts ALTER COLUMN state DROP NOT NULL",
	} {
		if !strings.Contains(downSQL, required) {
			t.Errorf("auth-invariant rollback missing %q", required)
		}
	}
}

func TestTariffPriceRenameMigrationPreservesTheExistingColumn(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile("migrations/000040_rename_tariff_price_per_unit.up.sql")
	if err != nil {
		t.Fatalf("read tariff-price rename migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000040_rename_tariff_price_per_unit.down.sql")
	if err != nil {
		t.Fatalf("read tariff-price rename rollback: %v", err)
	}
	upSQL, downSQL := string(upBody), string(downBody)
	for _, required := range []string{
		"RENAME COLUMN price_per_kwh TO price_per_unit",
		"RENAME CONSTRAINT chk_tariffs_price TO chk_tariffs_price_per_unit",
	} {
		if !strings.Contains(upSQL, required) {
			t.Errorf("tariff-price migration missing %q", required)
		}
	}
	if strings.Contains(upSQL, "DROP COLUMN") ||
		!strings.Contains(downSQL, "RENAME COLUMN price_per_unit TO price_per_kwh") {
		t.Error("tariff-price migration is not a reversible data-preserving rename")
	}
}

func TestTariffEnergyUnitAndHubGSTMigrationPreservesStoredValues(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile("migrations/000042_correct_tariff_energy_unit_and_hub_gst_uniqueness.up.sql")
	if err != nil {
		t.Fatalf("read tariff-energy migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000042_correct_tariff_energy_unit_and_hub_gst_uniqueness.down.sql")
	if err != nil {
		t.Fatalf("read tariff-energy rollback: %v", err)
	}
	upSQL, downSQL := string(upBody), string(downBody)
	for _, required := range []string{
		"ALTER TYPE units RENAME VALUE 'watt/hour' TO 'kwh'",
		"uq_hubs_cpo_gst_id",
		"WHERE gst_id IS NOT NULL",
	} {
		if !strings.Contains(upSQL, required) {
			t.Errorf("tariff-energy migration missing %q", required)
		}
	}
	if strings.Contains(upSQL, "UPDATE tariffs") || strings.Contains(upSQL, "price_per_unit =") {
		t.Error("tariff-energy migration must not rewrite stored commercial prices")
	}
	if !strings.Contains(downSQL, "ALTER TYPE units RENAME VALUE 'kwh' TO 'watt/hour'") ||
		!strings.Contains(downSQL, "DROP INDEX IF EXISTS uq_hubs_cpo_gst_id") {
		t.Error("tariff-energy rollback does not restore only the prior enum and uniqueness shape")
	}
}

func TestDefaultCPOSettingsBackfillMigrationPreservesExistingSettings(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile("migrations/000043_backfill_default_cpo_settings.up.sql")
	if err != nil {
		t.Fatalf("read default-settings migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000043_backfill_default_cpo_settings.down.sql")
	if err != nil {
		t.Fatalf("read default-settings rollback: %v", err)
	}
	upSQL, downSQL := string(upBody), string(downBody)
	for _, required := range []string{
		"INSERT INTO settings",
		"LEFT JOIN settings ON settings.cpo_id = cpos.id",
		"WHERE settings.cpo_id IS NULL",
		"wallet_min_balance",
		"wallet_buffer_min_balance",
	} {
		if !strings.Contains(upSQL, required) {
			t.Errorf("default-settings migration missing %q", required)
		}
	}
	if strings.Contains(downSQL, "DELETE FROM settings") {
		t.Error("default-settings rollback must not delete potentially edited settings")
	}
}

func TestSubscriptionMigrationContainsVersionedLifecycle(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile("migrations/000007_subscriptions.up.sql")
	if err != nil {
		t.Fatalf("read subscriptions up migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000007_subscriptions.down.sql")
	if err != nil {
		t.Fatalf("read subscriptions down migration: %v", err)
	}
	upSQL := string(upBody)
	downSQL := string(downBody)
	for _, table := range []string{
		"subscription_plans",
		"subscription_plan_versions",
		"subscription_plan_entitlements",
		"cpo_subscriptions",
		"cpo_subscription_history",
		"cpo_entitlement_overrides",
	} {
		if !strings.Contains(upSQL, "CREATE TABLE "+table) {
			t.Errorf("subscription up migration does not create %s", table)
		}
		if !strings.Contains(downSQL, "DROP TABLE IF EXISTS "+table) {
			t.Errorf("subscription down migration does not remove %s", table)
		}
	}
	for _, required := range []string{
		"uq_cpo_subscriptions_current",
		"reject_published_subscription_version_mutation",
		"reject_published_entitlement_mutation",
		"CPO_SUBSCRIPTION_CHANGED",
		"idempotency_key",
	} {
		if !strings.Contains(upSQL, required) {
			t.Errorf("subscription migration missing %q", required)
		}
	}
}

func TestPlatformBillingMigrationContainsExactImmutableRecords(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile("migrations/000008_platform_billing.up.sql")
	if err != nil {
		t.Fatalf("read platform billing up migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000008_platform_billing.down.sql")
	if err != nil {
		t.Fatalf("read platform billing down migration: %v", err)
	}
	upSQL := string(upBody)
	downSQL := string(downBody)
	for _, table := range []string{
		"cpo_billing_accounts",
		"platform_invoices",
		"platform_invoice_lines",
		"platform_payments",
		"platform_payment_allocations",
	} {
		if !strings.Contains(upSQL, "CREATE TABLE "+table) {
			t.Errorf("platform billing up migration does not create %s", table)
		}
		if !strings.Contains(downSQL, "DROP TABLE IF EXISTS "+table) {
			t.Errorf("platform billing down migration does not remove %s", table)
		}
	}
	for _, required := range []string{
		"unit_amount_minor",
		"protect_issued_platform_invoice",
		"protect_platform_invoice_line",
		"uq_platform_invoices_idempotency",
		"uq_platform_payments_idempotency",
		"CPO_PLATFORM_INVOICE_ISSUED",
	} {
		if !strings.Contains(upSQL, required) {
			t.Errorf("platform billing migration missing %q", required)
		}
	}
}

func TestCommercialRetirementMigrationArchivesWithoutDeletingData(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile(
		"migrations/000009_retire_subscriptions_and_platform_billing.up.sql",
	)
	if err != nil {
		t.Fatalf("read commercial retirement up migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile(
		"migrations/000009_retire_subscriptions_and_platform_billing.down.sql",
	)
	if err != nil {
		t.Fatalf("read commercial retirement down migration: %v", err)
	}
	upSQL := string(upBody)
	downSQL := string(downBody)
	if !strings.Contains(upSQL, "CREATE SCHEMA retired_commercial") {
		t.Error("commercial retirement must preserve tables in an archive schema")
	}
	for _, table := range []string{
		"subscription_plans",
		"cpo_subscriptions",
		"cpo_entitlement_overrides",
		"cpo_billing_accounts",
		"platform_invoices",
		"platform_payments",
	} {
		if !strings.Contains(upSQL, "ALTER TABLE "+table) ||
			!strings.Contains(upSQL, "SET SCHEMA retired_commercial") {
			t.Errorf("retirement migration does not archive %s", table)
		}
		if !strings.Contains(
			downSQL,
			"ALTER TABLE retired_commercial."+table,
		) || !strings.Contains(downSQL, "SET SCHEMA public") {
			t.Errorf("retirement down migration does not restore %s", table)
		}
	}
	for _, required := range []string{
		"status IN ('PENDING', 'PROCESSING')",
		"'subscription-lifecycle', 'billing-maintenance'",
		"reported_status = 'DISABLED'",
	} {
		if !strings.Contains(upSQL, required) {
			t.Errorf("commercial retirement migration missing %q", required)
		}
	}
	if strings.Contains(upSQL, "DROP TABLE") {
		t.Error("commercial retirement must not drop historical data tables")
	}
}

func TestCPOSuperadminDependencyMigrationContainsRecoveryInvariants(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile(
		"migrations/000010_cpo_superadmin_dependency.up.sql",
	)
	if err != nil {
		t.Fatalf("read CPO Superadmin dependency up migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile(
		"migrations/000010_cpo_superadmin_dependency.down.sql",
	)
	if err != nil {
		t.Fatalf("read CPO Superadmin dependency down migration: %v", err)
	}
	upSQL := string(upBody)
	downSQL := string(downBody)
	for _, required := range []string{
		"status_reason",
		"status_changed_at",
		"status_changed_by_user_id",
		"is_primary_admin",
		"uq_cpo_memberships_primary_admin",
		"ix_mail_outbox_cpo_user_created",
		"CPO_ONBOARDING_RESENT",
	} {
		if !strings.Contains(upSQL, required) {
			t.Errorf("CPO Superadmin dependency migration missing %q", required)
		}
	}
	for _, required := range []string{
		"cannot roll back CPO Superadmin dependency",
		"DROP COLUMN IF EXISTS is_primary_admin",
		"DROP COLUMN IF EXISTS status_reason",
	} {
		if !strings.Contains(downSQL, required) {
			t.Errorf(
				"CPO Superadmin dependency down migration missing %q",
				required,
			)
		}
	}
}

func TestCPORequiredRegistrationFieldsMigrationContainsDurableInvariants(t *testing.T) {
	t.Parallel()

	initialBody, err := migrationFiles.ReadFile("migrations/000001_cms_schema.up.sql")
	if err != nil {
		t.Fatalf("read initial CPO uniqueness migration: %v", err)
	}
	upBody, err := migrationFiles.ReadFile(
		"migrations/000011_cpo_required_registration_fields.up.sql",
	)
	if err != nil {
		t.Fatalf("read required CPO registration fields up migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile(
		"migrations/000011_cpo_required_registration_fields.down.sql",
	)
	if err != nil {
		t.Fatalf("read required CPO registration fields down migration: %v", err)
	}

	upSQL := string(upBody)
	downSQL := string(downBody)
	initialSQL := string(initialBody)
	for _, required := range []string{
		"CREATE UNIQUE INDEX uq_cpos_slug_normalized ON cpos (lower(slug))",
		"CREATE UNIQUE INDEX uq_cpos_gstin_normalized",
		"ON cpos (upper(gstin))",
	} {
		if !strings.Contains(initialSQL, required) {
			t.Errorf("CPO uniqueness migration missing %q", required)
		}
	}
	for _, required := range []string{
		"cannot require CPO GSTIN and address fields",
		"ALTER COLUMN gstin SET NOT NULL",
		"chk_cpos_address_not_blank",
		"chk_cpos_city_not_blank",
		"chk_cpos_state_not_blank",
		"chk_cpos_pincode_not_blank",
	} {
		if !strings.Contains(upSQL, required) {
			t.Errorf("required CPO registration fields migration missing %q", required)
		}
	}
	for _, required := range []string{
		"ALTER COLUMN gstin DROP NOT NULL",
		"ALTER COLUMN address SET DEFAULT ''",
		"gstin IS NULL OR gstin ~ '^[0-9A-Z]{15}$'",
	} {
		if !strings.Contains(downSQL, required) {
			t.Errorf("required CPO registration fields down migration missing %q", required)
		}
	}
}

func TestManualSubscriptionRestoreMigrationPreservesBillingRetirement(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile(
		"migrations/000012_restore_manual_subscriptions.up.sql",
	)
	if err != nil {
		t.Fatalf("read manual subscription restore up migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile(
		"migrations/000012_restore_manual_subscriptions.down.sql",
	)
	if err != nil {
		t.Fatalf("read manual subscription restore down migration: %v", err)
	}

	upSQL := strings.ReplaceAll(string(upBody), "\r\n", "\n")
	downSQL := strings.ReplaceAll(string(downBody), "\r\n", "\n")
	for _, table := range []string{
		"subscription_plans",
		"subscription_plan_versions",
		"subscription_plan_entitlements",
		"cpo_subscriptions",
		"cpo_subscription_history",
		"cpo_entitlement_overrides",
	} {
		if !strings.Contains(upSQL, "ALTER TABLE retired_commercial."+table) ||
			!strings.Contains(upSQL, "SET SCHEMA public") {
			t.Errorf("manual subscription restore does not restore %s", table)
		}
		if !strings.Contains(downSQL, "ALTER TABLE "+table+" SET SCHEMA retired_commercial") {
			t.Errorf("manual subscription restore down migration does not retire %s", table)
		}
	}
	for _, forbidden := range []string{
		"platform_invoices",
		"platform_payments",
		"cpo_billing_accounts",
		"required = TRUE",
	} {
		if strings.Contains(upSQL, forbidden) {
			t.Errorf("manual subscription restore must not reactivate billing or workers: %s", forbidden)
		}
	}
	for _, required := range []string{
		"trg_subscription_plan_versions_immutable",
		"trg_subscription_plan_entitlements_immutable",
		"manual_subscription_management_has_no_automatic_lifecycle",
	} {
		if !strings.Contains(upSQL, required) {
			t.Errorf("manual subscription restore migration missing %q", required)
		}
	}
}

func TestDormantEntitlementRetirementMigrationPreservesSubscriptionTables(t *testing.T) {
	t.Parallel()

	upBody, err := migrationFiles.ReadFile(
		"migrations/000013_retire_dormant_subscription_entitlements.up.sql",
	)
	if err != nil {
		t.Fatalf("read dormant entitlement retirement up migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile(
		"migrations/000013_retire_dormant_subscription_entitlements.down.sql",
	)
	if err != nil {
		t.Fatalf("read dormant entitlement retirement down migration: %v", err)
	}

	upSQL := strings.ReplaceAll(string(upBody), "\r\n", "\n")
	downSQL := strings.ReplaceAll(string(downBody), "\r\n", "\n")
	for _, table := range []string{
		"subscription_plan_entitlements",
		"cpo_entitlement_overrides",
	} {
		if !strings.Contains(upSQL, "ALTER TABLE "+table+"\n    SET SCHEMA retired_commercial") {
			t.Errorf("dormant entitlement retirement does not retire %s", table)
		}
		if !strings.Contains(downSQL, "ALTER TABLE retired_commercial."+table+"\n    SET SCHEMA public") {
			t.Errorf("dormant entitlement retirement down migration does not restore %s", table)
		}
	}
	for _, activeTable := range []string{
		"subscription_plans",
		"subscription_plan_versions",
		"cpo_subscriptions",
		"cpo_subscription_history",
	} {
		if strings.Contains(upSQL, "ALTER TABLE "+activeTable) {
			t.Errorf("dormant entitlement retirement must keep %s active", activeTable)
		}
	}
}

func TestChargingSessionStopMetadataMigrationIsAdditiveAndReversible(t *testing.T) {
	t.Parallel()
	upBody, err := migrationFiles.ReadFile("migrations/000068_add_charging_session_stop_metadata.up.sql")
	if err != nil {
		t.Fatalf("read stop metadata up migration: %v", err)
	}
	downBody, err := migrationFiles.ReadFile("migrations/000068_add_charging_session_stop_metadata.down.sql")
	if err != nil {
		t.Fatalf("read stop metadata down migration: %v", err)
	}
	upSQL, downSQL := string(upBody), string(downBody)
	for _, column := range []string{"requested_stop_initiator varchar(50)", "requested_stop_reason varchar(100)", "ocpp_stop_reason varchar(50)"} {
		if !strings.Contains(upSQL, column) {
			t.Errorf("stop metadata migration missing %q", column)
		}
	}
	if strings.Contains(upSQL, "UPDATE charging_sessions") || strings.Contains(upSQL, "stop_reason =") {
		t.Fatal("stop metadata migration must not fabricate historical provenance")
	}
	for _, column := range []string{"ocpp_stop_reason", "requested_stop_reason", "requested_stop_initiator"} {
		if !strings.Contains(downSQL, "DROP COLUMN IF EXISTS "+column) {
			t.Errorf("stop metadata rollback missing %q", column)
		}
	}
}
