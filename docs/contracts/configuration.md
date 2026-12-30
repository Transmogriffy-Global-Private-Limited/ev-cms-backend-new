# Configuration Contract

## Loading and Precedence

The service attempts to load `.env`; existing process environment values take
precedence because they are not overwritten. `.env.example` is the checked-in
inventory. Real secrets belong only in the ignored `.env`, process environment,
or deployment secret store.

Configuration is loaded and fully validated before database connection,
migrations, bootstrap, workers, or HTTP listening. A configuration error is a
startup failure; the server does not run partially.

`API_DOCS_ENABLED=true` exposes the embedded interactive Swagger UI and raw
authoritative OpenAPI contract. `false` leaves all ordinary API and health
routes available but does not register any documentation route, so each returns
the normal Gin `404`. The setting contains no secret but should normally be
disabled where exposing API shape is not operationally desired. Changes require
a process restart.

Customer-to-CPO support mail links use `CPO_CUSTOMER_SUPPORT_TICKET_URL_TEMPLATE`
and `CUSTOMER_SUPPORT_TICKET_URL_TEMPLATE`. Both must be absolute HTTP(S) URLs
containing only the required `{ticket_id}` placeholder. They are navigation
links, not authorization; opening one never replaces the required bearer and
matching CPO App ID.

`DRIVER_PASSWORD_RESET_URL_TEMPLATE` is optional and empty by default. The CoW
Driver password-reset mail always shows the six-digit code and the recovery ID
(the reset challenge ID, which `POST /api/v1/driver/auth/password/forgot` never
returns); when this template is set, the mail also carries a link built from it.
A set value must be an absolute HTTP(S) URL containing only `{challenge_id}`.

Safe JSON HTTP completion and panic logging is always enabled and writes to
stdout; the process supervisor owns capture and retention. `LOG_LEVEL` defaults
to `INFO` and accepts only `INFO` or `DEBUG`. `DEBUG` adds safe request-start
and handled-error type/classification/SQL-state events; it never enables bodies,
raw URLs, queries, headers, secrets, personal fields, or raw error values. A
change requires restart. The fields, proxy trust, and mandatory exclusions are
defined in `internal/http-request-logging.md`.

## Core and Bootstrap

| Variable | Requirement / default |
|---|---|
| `DATABASE_URL` | Required |
| `HTTP_ADDR` | Code and development example default `127.0.0.1:8080`; do not bind local development to a public interface. |
| `CORS_ALLOW_ALL` | Default and development example `false`; use an explicit approved origin when cross-origin development is required. |
| `API_DOCS_ENABLED` | Boolean, default `true`; controls registration of `/docs`, `/docs/`, and `/openapi.yaml` |
| `LOG_LEVEL` | Optional; `INFO` default. `DEBUG` enables additional safe developer diagnostics; no other value is accepted. |
| `SUPERADMIN_EMAIL` | Required valid email. A missing person is created at startup with a temporary password sent by email (needs `MAIL_ENABLED=true`); an existing one is never changed |
| `SUPERADMIN_FULL_NAME` | Default `Platform Superadmin` |

`SUPERADMIN_PASSWORD` is no longer read. An `.env` that still has it works;
delete the line.

## Home CPO

The platform owner's own company as a CPO (`src/homecpo`). With the switch on,
each start makes sure it exists with every module and a permanent
subscription. The behaviour is described in
[CPO onboarding](../guides/workflows/cpo-onboarding.md#the-platform-owners-own-company).

| Variable | Requirement / default |
|---|---|
| `HOME_CPO_SEED_ENABLED` | Boolean, default `false`; when `false` nothing below is read |
| `HOME_CPO_BUSINESS_NAME` | Required when on |
| `HOME_CPO_COMPANY_TYPE` | Required when on; `COMPANY` or `INDIVIDUAL` |
| `HOME_CPO_SLUG` | Required when on; lowercase words joined by hyphens |
| `HOME_CPO_GSTIN` | Required when on; valid checksum and same state as `HOME_CPO_STATE`. It is how later starts recognise the company |
| `HOME_CPO_ADDRESS`, `HOME_CPO_CITY`, `HOME_CPO_STATE`, `HOME_CPO_PINCODE` | Required when on; same rules as CPO creation |
| `HOME_CPO_ADMIN_EMAIL` | Required when on; must differ from `SUPERADMIN_EMAIL`, because one email is one login with one password |
| `HOME_CPO_ADMIN_FULL_NAME` | Required when on |

A missing or wrong value stops the start before the database is touched, and
the error names the setting but not its value.

## Authentication

| Variable | Default / validation |
|---|---|
| `AUTH_ISSUER` | `ev-cms` |
| `AUTH_AUDIENCE` | `ev-cms-api` |
| `AUTH_ACCESS_TTL` | `15m`, positive |
| `AUTH_SESSION_TTL` | `720h`, longer than access TTL |
| `AUTH_OTP_TTL` | `10m`, positive |
| `AUTH_OTP_RESEND_COOLDOWN` | `1m`, positive |
| `AUTH_LOGIN_MAX_ATTEMPTS` | `5`, positive |
| `AUTH_LOGIN_LOCK_DURATION` | `15m` |
| `AUTH_RATE_LIMIT_WINDOW` | `15m` |
| `AUTH_RATE_LIMIT_MAX` | `100`, positive |

Durations use Go duration syntax.

`AUTH_RATE_LIMIT_MAX` is how many tries of one kind (login, code, password
reset) one client address gets per `AUTH_RATE_LIMIT_WINDOW`; token refresh
gets the same number per signed-in session (`AUTHENTICATION.md`).

Invalid duration text is converted to a validation failure. Session TTL must be
strictly longer than access TTL. Attempt/rate limits and mail worker durations
must be positive.

## Platform Operations and Realtime

| Variable | Default / validation |
|---|---|
| `PLATFORM_EVENT_RETENTION` | `168h`; positive durable event retention |
| `PLATFORM_CHARGING_TRACE_RETENTION` | `720h`; positive retention for diagnostic charging-trace evidence only |
| `PLATFORM_REALTIME_POLL_INTERVAL` | `1s`; positive PostgreSQL catch-up interval |
| `PLATFORM_REALTIME_HEARTBEAT_INTERVAL` | `15s`; must exceed the polling interval |
| `PLATFORM_REALTIME_BATCH_SIZE` | `100`; integer from 1 through 500 |
| `PLATFORM_WORKER_STALE_AFTER` | `2m`; positive and longer than `PLATFORM_MAINTENANCE_INTERVAL` |
| `PLATFORM_MAINTENANCE_INTERVAL` | `1m`; positive event-cleanup and maintenance heartbeat interval |

The platform-maintenance worker deletes expired event rows and bounded expired
charging-trace evidence rows. Trace cleanup never deletes or changes charging
sessions, wallet state, commands, facts, or connector state. It reports a
durable heartbeat. The mail worker also reports durable heartbeats when mail is
enabled. At startup the application assigns one process-incarnation key per
enabled worker and readiness requires that exact key to have a fresh, healthy
current row. It is false while a required worker is missing, starting, stale,
degraded, or represented only by a previous process. One record that
cannot be processed (a bill, an invoice, a start, a charger command) does not
make its worker unhealthy: the worker's `metadata` shows `failing_items` and
`failing_since`, and the CPO sees the record in the analytics attention list.
Platform maintenance is
always required; HAL reconciliation is required only when the HAL integration is
enabled; mail is required only when `MAIL_ENABLED=true`; operational-event
retention is observed but does not block serving because it only cleans durable
replay history. Realtime and retention configuration is loaded at startup and
requires a restart to change.

## Charging-session invoices

| Variable | Default / validation |
|---|---|
| `INVOICE_STORAGE_ROOT` | `data/invoices`; non-blank controlled local filesystem root for private immutable PDFs. The process account must create/write it. No public static-file route uses this directory. |
| `INVOICE_WORKER_POLL_INTERVAL` | `10s`; positive bounded generation/discovery and delivery reconciliation interval. |
| `INVOICE_WORKER_BATCH_SIZE` | `20`; integer from 1 through 100 per worker pass. |

The always-required invoice worker is downstream of charging. Invoice eligibility
is exactly `charging_sessions.status = COMPLETED` and `settlement_status =
SETTLED`; a payment row is not required for a valid zero-value settlement. The
same authoritative settlement transition records `settled_at`. The durable
rollout row initialized by migration `000069` compares its automatic-email
cutoff against that fact, never against charging end time: historical settled
rows whose original finality time is unknown can receive artifacts through
reconciliation but are not automatically emailed. Enabling SMTP later also
does not create retroactive automatic delivery intents; a CPO may use the
explicit, audited delivery-recovery route when appropriate. Invoice generation
and email delivery are separate states; every setting requires restart.

## HAL diagnostic trace ingress

| Variable | Default / validation |
|---|---|
| `HAL_V1_TRACE_BEARER_TOKEN` | required, non-empty opaque service credential whenever `HAL_V1_BASE_URL` is configured; it authenticates only `POST /v1/hal-trace-events` and is independent from both `HAL_V1_CMS_BEARER_TOKEN` and `HAL_V1_CMS_FACT_BEARER_TOKEN` |

The token is supplied only by ignored local configuration, process environment,
or an approved secret store. It is never logged or sent to browser clients.

## Cryptographic Keys

| Variable | Requirement |
|---|---|
| `JWT_SIGNING_KEY_B64` | Standard base64 decoding to at least 32 bytes |
| `JWT_ENCRYPTION_KEY_B64` | Standard base64 decoding to exactly 32 bytes |
| `OTP_HMAC_KEY_B64` | Standard base64 decoding to at least 32 bytes |
| `MAIL_OUTBOX_ENCRYPTION_KEY_B64` | Standard base64 decoding to exactly 32 bytes |
| `MAIL_OUTBOX_ENCRYPTION_KEY_ID` | Default `v1` |
| `CREDENTIAL_ENCRYPTION_KEY_B64` | Standard base64 decoding to exactly 32 bytes |
| `CREDENTIAL_ENCRYPTION_KEY_ID` | Default `v1` |
| `DRIVER_DOCUMENT_ENCRYPTION_KEY_B64` | Optional. Standard base64 decoding to exactly 32 bytes. Empty: the server starts and CoW Driver document calls answer `503 driver_documents_unavailable`. Losing it makes every stored Driver document unreadable. |
| `DRIVER_DOCUMENT_ENCRYPTION_KEY_ID` | Default `v1`; recorded on every document row |
| `DRIVER_DOCUMENT_STORAGE_ROOT` | Default `data/driver-documents` (relative to the working directory); created with mode 0700, files 0600 |

Use independent random keys. A key ID is not a key. Existing encrypted rows
must be re-encrypted before an old key is removed; automatic rotation is not
implemented.

## OCPP HAL V1

| Variable | Requirement / default |
|---|---|
| `HAL_V1_BASE_URL` | Optional. Base URL for the independently deployed HAL; no trailing slash. Leave unset to keep customer charging unavailable rather than guessing a provider. Configure a loopback URL only when the approved v1 provider is running locally. |
| `HAL_V1_CMS_BEARER_TOKEN` | Secret. Required with `HAL_V1_BASE_URL`; CMS-to-HAL command and mapping bearer. |
| `HAL_V1_CMS_FACT_BEARER_TOKEN` | Secret. Required with `HAL_V1_BASE_URL`; HAL-to-CMS fact bearer, distinct from the command bearer. |
| `HAL_V1_REQUEST_TIMEOUT` | `5s`, positive HTTP client timeout. A timeout is reconciliation evidence, not permission to create another command. |
| `HAL_V1_METER_STALE_AFTER` | `30s`, positive CMS display freshness threshold; it never creates an inferred meter value. |
| `HAL_V1_CONNECTION_STALE_AFTER` | `15m`, positive CMS connection-liveness horizon. It must remain comfortably longer than HAL's requested Heartbeat cadence (v1 default `300s`); it never creates or infers `ONLINE`. |
| `HAL_V1_START_RECONCILE_AFTER` | `2m`, positive age before CMS queries HAL's exact `GET /v1/transactions?cms_start_intent_id={uuid}` recovery socket for an unmaterialized `ACCEPTED_FOR_DELIVERY`, `PROTOCOL_ACKNOWLEDGED`, or reconciliation-required start. A HAL 404 never creates a session. |

The `charger-operation-recovery` worker is enabled/required when HAL is configured.
Its bounded dispatch and reconciliation timing is defined in
[the recovery contract](../integrations/charger-operation-recovery.md#worker-and-failures);
no additional environment settings are required.

Changing any HAL setting requires restart. Never substitute a legacy HAL token,
customer bearer, staff bearer, or a shared database connection. See
`integrations/ocpp-hal-boundary.md` for ownership and recovery rules.

## Maps (ROAMING road distances)

| Variable | Requirement / default |
|---|---|
| `MAPS_REQUEST_TIMEOUT` | `5s`, positive, at most `1m`. HTTP timeout of every maps provider call. A timeout means no quote; a distance is never guessed. |
| `MAPS_<PROVIDER>_API_KEY` | Secret, optional. One key slot per maps provider, named after the provider in upper case (provider `acme` reads `MAPS_ACME_API_KEY`). Several may be set; only the selected provider's key is used. The `dummy` provider needs none. |
| `COW_ROAMING_SEARCH_REUSE_SECONDS` | `60`, whole seconds from `0` to `300`. How long the van booking list (`POST /api/v1/app/cow/roaming/searches`) reuses its last answer for the same customer, car and map pin instead of asking the maps provider again (the answer shows `reused: true`). `0` asks every time. Changing it needs a restart; a search can still be tapped for 2 minutes whatever the value. |

Which provider is called is not an environment setting: it is the
backend-only `maps_provider_setting` row, changed with
`go run ./cmd/maps-provider set ...` (see
`guides/operations/dev-hosting.md`). The server re-reads it every 30 seconds,
so a provider change needs no restart; a key or timeout change does. A
provider that is unknown to the build or has no key stops ROAMING quotes and
is logged; it never stops the server.

## Mail and Hostinger

| Variable | Requirement / current value |
|---|---|
| `MAIL_ENABLED` | Default false; must be true for administrative login and recovery |
| `SMTP_HOST` | Required when enabled; current `smtp.hostinger.com` |
| `SMTP_PORT` | 1-65535; current `465` |
| `SMTP_USERNAME` | Current `team@transev.in`; must be paired with password |
| `SMTP_PASSWORD` | Secret; required when username is set |
| `SMTP_FROM_ADDRESS` | Required valid email; current `team@transev.in` |
| `SMTP_FROM_NAME` | Default `TransEV CMS` |
| `SMTP_USE_SSL` | Implicit TLS from connection start |
| `SMTP_USE_TLS` | Mandatory STARTTLS |
| `MAIL_WORKER_POLL_INTERVAL` | Default `2s`, positive; how often the worker looks for due mail (it then sends all of it), and the pause after a failure |
| `MAIL_SEND_TIMEOUT` | Default `15s`, positive |

When mail is enabled, exactly one of `SMTP_USE_SSL` or `SMTP_USE_TLS` must be
true. The current Hostinger port-465 contract is:

```dotenv
SMTP_USE_TLS=false
SMTP_USE_SSL=true
```

`SMTP_TLS_MODE` is removed and ignored. Deployments must migrate to the two
explicit boolean flags. Plaintext SMTP is intentionally unavailable.

## Secret Handling

Never log, commit, document, or return:

- temporary, administrator or SMTP passwords;
- signing, encryption, or HMAC keys;
- OTPs, refresh tokens, or access tokens;
- Razorpay secrets.

The non-secret Hostinger username, sender address, host, port, and transport
selection may be checked in.

## Rotation and Deployment Procedure

- JWT signing/encryption key changes invalidate existing access tokens.
- Refresh tokens and durable sessions remain database records, but a client
  needs a newly issued access token under the available keys.
- Mail/credential encryption keys use key IDs stored beside ciphertext.
- Automatic multi-key lookup and re-encryption are not implemented.
- Do not remove an old encryption key until a reviewed re-encryption operation
  has migrated every referenced row.
- Restart is required for environment changes; configuration is not hot
  reloaded.

## Failure Reference

| Failure | Meaning |
|---|---|
| required variable error | Missing startup dependency |
| base64 error | Key is not standard base64 |
| decoded-length error | Cryptographic key has wrong byte length |
| TTL relationship error | Session lifetime cannot safely contain access lifetime |
| SMTP transport error | Neither or both encrypted modes selected |
| SMTP credential-pair error | Username/password only partly configured |
| email validation error | Bootstrap or sender address is not a normalized valid address |

## Local Development Network Safety

The checked-in development example binds `127.0.0.1:8080` and keeps CORS
restricted. Local dual-service acceptance also uses loopback addresses. Do not
change a local checkout to `0.0.0.0` or wildcard CORS merely for convenience.
