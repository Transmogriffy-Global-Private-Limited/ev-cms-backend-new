package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	netmail "net/mail"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

const defaultHTTPAddress = "127.0.0.1:8080"

type LogLevel string

const (
	LogLevelDebug LogLevel = "DEBUG"
	LogLevelInfo  LogLevel = "INFO"
)

type Config struct {
	DatabaseURL          string
	HTTPAddress          string
	CORSAllowAll         bool
	APIDocsEnabled       bool
	LogLevel             LogLevel
	Superadmin           Superadmin
	HomeCPO              HomeCPO
	Auth                 Auth
	Mail                 Mail
	Invoice              Invoice
	Frontend             FrontendLinks
	Platform             Platform
	Credentials          Encryption
	DriverDocuments      DriverDocuments
	ChargerConnectionURL string
	HAL                  HAL
	Maps                 Maps
	Roaming              Roaming
}

// Roaming holds the CoW ROAMING van booking settings that are server
// settings, not CPO settings. SearchReuse is how long a customer's van search
// result is reused for the same car and pin instead of a new maps lookup
// (COW_ROAMING_SEARCH_REUSE_SECONDS, 0 to 300, default 60; 0 = always look
// up again, still protected by the maps cache and the customer lookup limit).
type Roaming struct {
	SearchReuse time.Duration
}

// Maps configures the server-side maps calls used for ROAMING road
// distances. Which provider is called is not configured here: it is the
// backend-only maps_provider_setting row (see src/maps). This holds only the
// HTTP timeout and one API key slot per provider, read from
// MAPS_<PROVIDER>_API_KEY (for example MAPS_ACME_API_KEY for provider "acme").
// Keys are never logged and never leave the server.
type Maps struct {
	RequestTimeout time.Duration
	APIKeys        map[string]string
}

// FrontendLinks is the explicit, validated browser handoff used by email. The
// backend never treats visiting one of these URLs as an authenticated action.
type FrontendLinks struct {
	AdminLoginVerifyTemplate      string
	AdminPasswordResetTemplate    string
	CustomerLoginVerifyTemplate   string
	CustomerSignupVerifyTemplate  string
	CustomerPasswordResetTemplate string
	// DriverPasswordResetTemplate is optional; empty means the Driver reset
	// mail carries no link, only the code and recovery ID.
	DriverPasswordResetTemplate      string
	CPOOnboardingTemplate            string
	CPOSupportTicketTemplate         string
	CPOCustomerSupportTicketTemplate string
	CustomerSupportTicketTemplate    string
	CPOSubscriptionURL               string
}

type Superadmin struct {
	Email    string
	FullName string
}

// HomeCPO describes the platform owner's own company. When Enabled, startup
// makes sure it exists with every module and a permanent subscription
// (src/homecpo). It is off by default and then nothing else here is read.
type HomeCPO struct {
	Enabled       bool
	BusinessName  string
	CompanyType   string
	Slug          string
	GSTIN         string
	Address       string
	City          string
	State         string
	Pincode       string
	AdminEmail    string
	AdminFullName string
}

type Encryption struct {
	KeyID string
	Key   []byte
}

// DriverDocuments configures the encrypted CoW Driver document store. With
// no key the server still starts and document calls answer 503.
type DriverDocuments struct {
	StorageRoot string
	KeyID       string
	Key         []byte
}

type Auth struct {
	Issuer            string
	Audience          string
	AccessTTL         time.Duration
	SessionTTL        time.Duration
	OTPExpiry         time.Duration
	OTPResendCooldown time.Duration
	SigningKey        []byte
	EncryptionKey     []byte
	OTPHMACKey        []byte
	MailOutbox        Encryption
	LoginMaxAttempts  int
	LoginLockDuration time.Duration
	RateLimitWindow   time.Duration
	RateLimitMax      int
}

type Mail struct {
	Enabled         bool
	Host            string
	Port            int
	Username        string
	Password        string
	FromAddress     string
	FromName        string
	UseTLS          bool
	UseSSL          bool
	WorkerPoll      time.Duration
	SendTimeout     time.Duration
	DisplayLocation *time.Location
	Frontend        FrontendLinks
}

// Invoice controls the downstream invoice artifact workers.  It intentionally
// does not participate in charging admission or settlement.
type Invoice struct {
	StorageRoot string
	WorkerPoll  time.Duration
	BatchSize   int
}

type Platform struct {
	EventRetention    time.Duration
	TraceRetention    time.Duration
	RealtimePoll      time.Duration
	RealtimeHeartbeat time.Duration
	RealtimeBatchSize int
	WorkerStaleAfter  time.Duration
	MaintenanceEvery  time.Duration
}

// HAL contains the two independently authenticated directions of the v1
// service boundary. Empty values intentionally leave charging unavailable.
type HAL struct {
	BaseURL              string
	CMSBearerToken       string
	FactBearerToken      string
	TraceBearerToken     string
	RequestTimeout       time.Duration
	MeterStaleAfter      time.Duration
	ConnectionStaleAfter time.Duration
	StartReconcileAfter  time.Duration
}

func Load() (Config, error) {
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return Config{}, fmt.Errorf("load .env: %w", err)
	}
	mailEnabled, err := boolOrDefault("MAIL_ENABLED", false)
	if err != nil {
		return Config{}, err
	}
	corsAllowAll, err := boolOrDefault("CORS_ALLOW_ALL", false)
	if err != nil {
		return Config{}, err
	}
	apiDocsEnabled, err := boolOrDefault("API_DOCS_ENABLED", true)
	if err != nil {
		return Config{}, err
	}
	homeCPOEnabled, err := boolOrDefault("HOME_CPO_SEED_ENABLED", false)
	if err != nil {
		return Config{}, err
	}
	smtpUseTLS, err := boolOrDefault("SMTP_USE_TLS", false)
	if err != nil {
		return Config{}, err
	}
	smtpUseSSL, err := boolOrDefault("SMTP_USE_SSL", false)
	if err != nil {
		return Config{}, err
	}

	cfg := Config{
		DatabaseURL:    strings.TrimSpace(os.Getenv("DATABASE_URL")),
		HTTPAddress:    envOrDefault("HTTP_ADDR", defaultHTTPAddress),
		CORSAllowAll:   corsAllowAll,
		APIDocsEnabled: apiDocsEnabled,
		LogLevel:       LogLevel(strings.ToUpper(envOrDefault("LOG_LEVEL", string(LogLevelInfo)))),
		Superadmin: Superadmin{
			Email:    normalizeEmail(os.Getenv("SUPERADMIN_EMAIL")),
			FullName: envOrDefault("SUPERADMIN_FULL_NAME", "Platform Superadmin"),
		},
		HomeCPO: homeCPOFromEnvironment(homeCPOEnabled),
		Auth: Auth{
			Issuer:            envOrDefault("AUTH_ISSUER", "ev-cms"),
			Audience:          envOrDefault("AUTH_AUDIENCE", "ev-cms-api"),
			AccessTTL:         durationOrDefault("AUTH_ACCESS_TTL", 15*time.Minute),
			SessionTTL:        durationOrDefault("AUTH_SESSION_TTL", 30*24*time.Hour),
			OTPExpiry:         durationOrDefault("AUTH_OTP_TTL", 10*time.Minute),
			OTPResendCooldown: durationOrDefault("AUTH_OTP_RESEND_COOLDOWN", time.Minute),
			LoginMaxAttempts:  intOrDefault("AUTH_LOGIN_MAX_ATTEMPTS", 5),
			LoginLockDuration: durationOrDefault("AUTH_LOGIN_LOCK_DURATION", 15*time.Minute),
			RateLimitWindow:   durationOrDefault("AUTH_RATE_LIMIT_WINDOW", 15*time.Minute),
			RateLimitMax:      intOrDefault("AUTH_RATE_LIMIT_MAX", 100),
		},
		Mail: Mail{
			Enabled:     mailEnabled,
			Host:        strings.TrimSpace(os.Getenv("SMTP_HOST")),
			Port:        intOrDefault("SMTP_PORT", 587),
			Username:    os.Getenv("SMTP_USERNAME"),
			Password:    os.Getenv("SMTP_PASSWORD"),
			FromAddress: normalizeEmail(os.Getenv("SMTP_FROM_ADDRESS")),
			FromName:    envOrDefault("SMTP_FROM_NAME", "TransEV CMS"),
			UseTLS:      smtpUseTLS,
			UseSSL:      smtpUseSSL,
			WorkerPoll:  durationOrDefault("MAIL_WORKER_POLL_INTERVAL", 2*time.Second),
			SendTimeout: durationOrDefault("MAIL_SEND_TIMEOUT", 15*time.Second),
		},
		Invoice: Invoice{
			StorageRoot: envOrDefault("INVOICE_STORAGE_ROOT", "data/invoices"),
			WorkerPoll:  durationOrDefault("INVOICE_WORKER_POLL_INTERVAL", 10*time.Second),
			BatchSize:   intOrDefault("INVOICE_WORKER_BATCH_SIZE", 20),
		},
		Frontend: FrontendLinks{
			AdminLoginVerifyTemplate:         envOrDefault("ADMIN_LOGIN_VERIFY_URL_TEMPLATE", "https://cms.example.invalid/auth/verify#challenge_id={challenge_id}"),
			AdminPasswordResetTemplate:       envOrDefault("ADMIN_PASSWORD_RESET_URL_TEMPLATE", "https://cms.example.invalid/auth/reset-password#challenge_id={challenge_id}"),
			CustomerLoginVerifyTemplate:      envOrDefault("CUSTOMER_LOGIN_VERIFY_URL_TEMPLATE", "https://app.example.invalid/auth/verify#challenge_id={challenge_id}"),
			CustomerSignupVerifyTemplate:     envOrDefault("CUSTOMER_SIGNUP_VERIFY_URL_TEMPLATE", "https://app.example.invalid/auth/verify-signup#challenge_id={challenge_id}"),
			CustomerPasswordResetTemplate:    envOrDefault("CUSTOMER_PASSWORD_RESET_URL_TEMPLATE", "https://app.example.invalid/auth/reset-password#challenge_id={challenge_id}"),
			DriverPasswordResetTemplate:      strings.TrimSpace(os.Getenv("DRIVER_PASSWORD_RESET_URL_TEMPLATE")),
			CPOOnboardingTemplate:            envOrDefault("CPO_ONBOARDING_URL_TEMPLATE", "https://cms.example.invalid/login#cpo_id={cpo_id}"),
			CPOSupportTicketTemplate:         envOrDefault("CPO_SUPPORT_TICKET_URL_TEMPLATE", "https://cms.example.invalid/support/tickets/{ticket_id}"),
			CPOCustomerSupportTicketTemplate: envOrDefault("CPO_CUSTOMER_SUPPORT_TICKET_URL_TEMPLATE", "https://cms.example.invalid/customer-support/tickets/{ticket_id}"),
			CustomerSupportTicketTemplate:    envOrDefault("CUSTOMER_SUPPORT_TICKET_URL_TEMPLATE", "https://app.example.invalid/support/tickets/{ticket_id}"),
			CPOSubscriptionURL:               envOrDefault("CPO_SUBSCRIPTION_URL", "https://cms.example.invalid/subscription"),
		},
		Platform: Platform{
			EventRetention:    durationOrDefault("PLATFORM_EVENT_RETENTION", 7*24*time.Hour),
			TraceRetention:    durationOrDefault("PLATFORM_CHARGING_TRACE_RETENTION", 30*24*time.Hour),
			RealtimePoll:      durationOrDefault("PLATFORM_REALTIME_POLL_INTERVAL", time.Second),
			RealtimeHeartbeat: durationOrDefault("PLATFORM_REALTIME_HEARTBEAT_INTERVAL", 15*time.Second),
			RealtimeBatchSize: intOrDefault("PLATFORM_REALTIME_BATCH_SIZE", 100),
			WorkerStaleAfter:  durationOrDefault("PLATFORM_WORKER_STALE_AFTER", 2*time.Minute),
			MaintenanceEvery:  durationOrDefault("PLATFORM_MAINTENANCE_INTERVAL", time.Minute),
		},
		ChargerConnectionURL: envOrDefault("CHARGER_CONNECTION_URL", "localhost:8080"),
		HAL: HAL{
			BaseURL:              strings.TrimRight(strings.TrimSpace(os.Getenv("HAL_V1_BASE_URL")), "/"),
			CMSBearerToken:       strings.TrimSpace(os.Getenv("HAL_V1_CMS_BEARER_TOKEN")),
			FactBearerToken:      strings.TrimSpace(os.Getenv("HAL_V1_CMS_FACT_BEARER_TOKEN")),
			TraceBearerToken:     strings.TrimSpace(os.Getenv("HAL_V1_TRACE_BEARER_TOKEN")),
			RequestTimeout:       durationOrDefault("HAL_V1_REQUEST_TIMEOUT", 5*time.Second),
			MeterStaleAfter:      durationOrDefault("HAL_V1_METER_STALE_AFTER", 30*time.Second),
			ConnectionStaleAfter: durationOrDefault("HAL_V1_CONNECTION_STALE_AFTER", 15*time.Minute),
			StartReconcileAfter:  durationOrDefault("HAL_V1_START_RECONCILE_AFTER", 2*time.Minute),
		},
	}
	cfg.Maps = mapsFromEnvironment()
	cfg.Roaming = Roaming{SearchReuse: time.Duration(intOrDefault("COW_ROAMING_SEARCH_REUSE_SECONDS", 60)) * time.Second}
	locationName := envOrDefault("APP_DISPLAY_TIMEZONE", "Asia/Kolkata")
	location, err := time.LoadLocation(locationName)
	if err != nil {
		return Config{}, fmt.Errorf("APP_DISPLAY_TIMEZONE: %w", err)
	}
	cfg.Mail.DisplayLocation = location
	cfg.Mail.Frontend = cfg.Frontend

	if cfg.Auth.SigningKey, err = decodeKey("JWT_SIGNING_KEY_B64", 32, false); err != nil {
		return Config{}, err
	}
	if cfg.Auth.EncryptionKey, err = decodeKey("JWT_ENCRYPTION_KEY_B64", 32, true); err != nil {
		return Config{}, err
	}
	if cfg.Auth.OTPHMACKey, err = decodeKey("OTP_HMAC_KEY_B64", 32, false); err != nil {
		return Config{}, err
	}
	if cfg.Auth.MailOutbox.Key, err = decodeKey("MAIL_OUTBOX_ENCRYPTION_KEY_B64", 32, true); err != nil {
		return Config{}, err
	}
	cfg.Auth.MailOutbox.KeyID = envOrDefault("MAIL_OUTBOX_ENCRYPTION_KEY_ID", "v1")
	if cfg.Credentials.Key, err = decodeKey("CREDENTIAL_ENCRYPTION_KEY_B64", 32, true); err != nil {
		return Config{}, err
	}
	cfg.Credentials.KeyID = envOrDefault("CREDENTIAL_ENCRYPTION_KEY_ID", "v1")
	cfg.DriverDocuments.StorageRoot = envOrDefault("DRIVER_DOCUMENT_STORAGE_ROOT", "data/driver-documents")
	cfg.DriverDocuments.KeyID = envOrDefault("DRIVER_DOCUMENT_ENCRYPTION_KEY_ID", "v1")
	if strings.TrimSpace(os.Getenv("DRIVER_DOCUMENT_ENCRYPTION_KEY_B64")) != "" {
		if cfg.DriverDocuments.Key, err = decodeKey("DRIVER_DOCUMENT_ENCRYPTION_KEY_B64", 32, true); err != nil {
			return Config{}, err
		}
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func homeCPOFromEnvironment(enabled bool) HomeCPO {
	if !enabled {
		return HomeCPO{}
	}
	value := func(name string) string { return strings.TrimSpace(os.Getenv(name)) }
	return HomeCPO{
		Enabled:       true,
		BusinessName:  value("HOME_CPO_BUSINESS_NAME"),
		CompanyType:   strings.ToUpper(value("HOME_CPO_COMPANY_TYPE")),
		Slug:          value("HOME_CPO_SLUG"),
		GSTIN:         value("HOME_CPO_GSTIN"),
		Address:       value("HOME_CPO_ADDRESS"),
		City:          value("HOME_CPO_CITY"),
		State:         value("HOME_CPO_STATE"),
		Pincode:       value("HOME_CPO_PINCODE"),
		AdminEmail:    normalizeEmail(os.Getenv("HOME_CPO_ADMIN_EMAIL")),
		AdminFullName: value("HOME_CPO_ADMIN_FULL_NAME"),
	}
}

func (cfg Config) Validate() error {
	switch {
	case cfg.DatabaseURL == "":
		return errors.New("DATABASE_URL is required")
	case cfg.LogLevel != LogLevelDebug && cfg.LogLevel != LogLevelInfo:
		return errors.New("LOG_LEVEL must be DEBUG or INFO")
	case cfg.Superadmin.Email == "":
		return errors.New("SUPERADMIN_EMAIL is required")
	case !validEmail(cfg.Superadmin.Email):
		return errors.New("SUPERADMIN_EMAIL must be a valid email address")
	case cfg.Auth.Issuer == "" || cfg.Auth.Audience == "":
		return errors.New("AUTH_ISSUER and AUTH_AUDIENCE must not be blank")
	case cfg.Auth.AccessTTL <= 0 || cfg.Auth.SessionTTL <= cfg.Auth.AccessTTL:
		return errors.New("AUTH_SESSION_TTL must be longer than positive AUTH_ACCESS_TTL")
	case cfg.Auth.OTPExpiry <= 0 || cfg.Auth.OTPResendCooldown <= 0:
		return errors.New("OTP durations must be positive")
	case cfg.Auth.LoginMaxAttempts < 1 || cfg.Auth.RateLimitMax < 1:
		return errors.New("authentication attempt limits must be positive")
	case cfg.Mail.WorkerPoll <= 0 || cfg.Mail.SendTimeout <= 0:
		return errors.New("mail worker durations must be positive")
	case strings.TrimSpace(cfg.Invoice.StorageRoot) == "" || cfg.Invoice.WorkerPoll <= 0 || cfg.Invoice.BatchSize < 1 || cfg.Invoice.BatchSize > 100:
		return errors.New("invoice storage root must be nonblank, worker interval must be positive, and batch size must be between 1 and 100")
	case cfg.Mail.DisplayLocation == nil:
		return errors.New("APP_DISPLAY_TIMEZONE must resolve to an IANA location")
	case cfg.Platform.EventRetention <= 0:
		return errors.New("PLATFORM_EVENT_RETENTION must be positive")
	case cfg.Platform.TraceRetention <= 0:
		return errors.New("PLATFORM_CHARGING_TRACE_RETENTION must be positive")
	case cfg.Platform.RealtimePoll <= 0 ||
		cfg.Platform.RealtimeHeartbeat <= cfg.Platform.RealtimePoll:
		return errors.New("PLATFORM_REALTIME_HEARTBEAT_INTERVAL must be longer than positive PLATFORM_REALTIME_POLL_INTERVAL")
	case cfg.Platform.RealtimeBatchSize < 1 || cfg.Platform.RealtimeBatchSize > 500:
		return errors.New("PLATFORM_REALTIME_BATCH_SIZE must be between 1 and 500")
	case cfg.Platform.WorkerStaleAfter <= 0:
		return errors.New("PLATFORM_WORKER_STALE_AFTER must be positive")
	case cfg.Platform.MaintenanceEvery <= 0:
		return errors.New("PLATFORM_MAINTENANCE_INTERVAL must be positive")
	case cfg.Platform.WorkerStaleAfter <= cfg.Platform.MaintenanceEvery:
		return errors.New("PLATFORM_WORKER_STALE_AFTER must be longer than PLATFORM_MAINTENANCE_INTERVAL")
	case cfg.Maps.RequestTimeout <= 0 || cfg.Maps.RequestTimeout > time.Minute:
		return errors.New("MAPS_REQUEST_TIMEOUT must be positive and at most 1m")
	case cfg.Roaming.SearchReuse < 0 || cfg.Roaming.SearchReuse > 300*time.Second:
		return errors.New("COW_ROAMING_SEARCH_REUSE_SECONDS must be a whole number from 0 to 300")
	}
	if err := cfg.Frontend.Validate(); err != nil {
		return err
	}
	if cfg.HAL.BaseURL != "" && (cfg.HAL.CMSBearerToken == "" || cfg.HAL.FactBearerToken == "" || cfg.HAL.TraceBearerToken == "") {
		return errors.New("HAL_V1_CMS_BEARER_TOKEN, HAL_V1_CMS_FACT_BEARER_TOKEN, and HAL_V1_TRACE_BEARER_TOKEN are required when HAL_V1_BASE_URL is set")
	}
	if cfg.HAL.BaseURL != "" && (cfg.HAL.RequestTimeout <= 0 || cfg.HAL.MeterStaleAfter <= 0 || cfg.HAL.ConnectionStaleAfter <= 0 || cfg.HAL.StartReconcileAfter <= 0) {
		return errors.New("HAL v1 durations must be positive")
	}

	if cfg.Mail.Enabled {
		switch {
		case cfg.Mail.Host == "":
			return errors.New("SMTP_HOST is required when MAIL_ENABLED=true")
		case cfg.Mail.Port < 1 || cfg.Mail.Port > 65535:
			return errors.New("SMTP_PORT must be between 1 and 65535")
		case cfg.Mail.FromAddress == "":
			return errors.New("SMTP_FROM_ADDRESS is required when MAIL_ENABLED=true")
		case !validEmail(cfg.Mail.FromAddress):
			return errors.New("SMTP_FROM_ADDRESS must be a valid email address")
		case cfg.Mail.UseTLS == cfg.Mail.UseSSL:
			return errors.New("exactly one of SMTP_USE_TLS or SMTP_USE_SSL must be true")
		case (cfg.Mail.Username == "") != (cfg.Mail.Password == ""):
			return errors.New("SMTP_USERNAME and SMTP_PASSWORD must be set together")
		}
	}
	return nil
}

// LoadMaps reads only the maps settings (from .env, then the process
// environment) for tools such as cmd/maps-provider that need no other
// configuration.
func LoadMaps() (Maps, error) {
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return Maps{}, fmt.Errorf("load .env: %w", err)
	}
	maps := mapsFromEnvironment()
	if maps.RequestTimeout <= 0 || maps.RequestTimeout > time.Minute {
		return Maps{}, errors.New("MAPS_REQUEST_TIMEOUT must be positive and at most 1m")
	}
	return maps, nil
}

func mapsFromEnvironment() Maps {
	return Maps{
		RequestTimeout: durationOrDefault("MAPS_REQUEST_TIMEOUT", 5*time.Second),
		APIKeys:        mapsAPIKeys(os.Environ()),
	}
}

// mapsAPIKeys collects MAPS_<PROVIDER>_API_KEY values (non-empty only),
// keyed by the lower-case provider name.
func mapsAPIKeys(environ []string) map[string]string {
	keys := map[string]string{}
	for _, entry := range environ {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || !strings.HasPrefix(name, "MAPS_") || !strings.HasSuffix(name, "_API_KEY") {
			continue
		}
		provider := strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(name, "MAPS_"), "_API_KEY"))
		if provider == "" || strings.TrimSpace(value) == "" {
			continue
		}
		keys[provider] = strings.TrimSpace(value)
	}
	return keys
}

func validEmail(value string) bool {
	if len(value) > 320 {
		return false
	}
	address, err := netmail.ParseAddress(value)
	return err == nil && strings.EqualFold(address.Address, value)
}

func normalizeEmail(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func envOrDefault(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func durationOrDefault(name string, fallback time.Duration) time.Duration {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		return -1
	}
	return parsed
}

func intOrDefault(name string, fallback int) int {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return -1
	}
	return parsed
}

func boolOrDefault(name string, fallback bool) (bool, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return false, fmt.Errorf("%s must be true or false", name)
	}
	return parsed, nil
}

func decodeKey(name string, minimum int, exact bool) ([]byte, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return nil, fmt.Errorf("%s is required", name)
	}
	key, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return nil, fmt.Errorf("%s must be standard base64: %w", name, err)
	}
	if exact && len(key) != minimum {
		return nil, fmt.Errorf("%s must decode to exactly %d bytes", name, minimum)
	}
	if !exact && len(key) < minimum {
		return nil, fmt.Errorf("%s must decode to at least %d bytes", name, minimum)
	}
	return key, nil
}
