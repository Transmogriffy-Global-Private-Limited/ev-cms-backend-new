# Development VPS Hosting

## 2026-12-01 - VPS2 CoW C1 + Issue clock fix deployed; Run 2B confirmed live
- Environment: `dev-evcmsnew.transev.site`, VPS2 `srv1232811`, `/root/ev-cms-backend-new` on `main` at `27187fd9d868b5d6d9c3c74553178b4ddcb19714` (fast-forward from `bb44ad6`). This is the running code revision. The existing `evcmsnew-dev.service`, `builds/evcmsnew` and `devevcmsnewdb` (PostgreSQL 19) were reused. The release was driven phase by phase over SSH (preflight, prepare, hot backup, stop and cold backup, migrate and start, postflight). New service active since 2026-12-01 17:33:05 IST, `NRestarts=0`.
- Pre-release ledger latest `000082_cow_vehicle_compatibility.up.sql`: **the 2026-11-27 Run 2B release was live on VPS2**, contrary to the earlier "VPS2 pending" notes. Only `000083_cow_commercial_foundation.up.sql` was applied, with the separately built migrator (`go build ./cmd/migrate`), while the service was stopped.
- VPS2 `go vet` and full `go test -p 1 -count=1` passed before cutover. Backups: `/root/evcmsnew-backups/pre-cow-c1-27187fd-<UTC stamp>/` holds `evcmsnew.before`, `env.before`, `devevcmsnewdb.hot.dump` and the stopped-state `devevcmsnewdb.cold.dump`, each with a catalog and SHA-256 sums. The hot dump, cold dump and old executable were copied to the owner's Windows PC and SHA-256 matched; the cold-dump match is recorded in `OFFSITE_COLD_SHA256_CONFIRMED`.
- Postflight: running/installed/prebuilt executable SHA-256 equal; four C1 tables and four guard triggers present; public `/health/live`, `/health/ready`, `/docs/` and `/openapi.yaml` passed with **273** operations, including `getPlanCowAddons`, `setDraftPlanCowAddon`, `getSubscriptionCowAddonProposal` and `setSubscriptionCowAddonProposal`; the new Platform routes return 401 without credentials; the required workers that were healthy before cutover were healthy and fresh after it.
- 2026-12-02 06:36:30 and 06:37:51 IST: `unattended-upgrade` (libicu74, git, python3.12, libsasl2, libexpat, jq) restarted `postgresql@19-main` twice, about 4 s each. The backend logged `57P03`/`57P01`/connection-refused lines and reconnected without restarting. Expect the same during future automatic library upgrades unless needrestart is configured to skip PostgreSQL.
- Remaining separate gates: authenticated SuperAdmin Issue without `starts_at`, authenticated C1 workflows, SMTP delivery and physical OCPP/HAL charging.

## 2026-11-26 - VPS2 CoW Run 1 + Run 2A deployed and operational checks passed
- Environment: `dev-evcmsnew.transev.site`, VPS2 `srv1232811`, `/root/ev-cms-backend-new` (`main` release source `2a28228fa04aee365b5a93e7c812419102f84d95`). This is a record of **the running code revision**; the later documentation-only release commit is not part of this binary.
- Existing `evcmsnew-dev.service`, `builds/evcmsnew`, `devevcmsnewdb` (PostgreSQL 19) and `rehost-evcmsnew -t 0 --no-tail` were reused. No second database, new systemd unit, separate HAL service or additional hosting stack was created. Full VPS2 Go tests, vet, build and separate migrator build passed; the final executable was compiled into the existing `builds/` path.
- PostgreSQL forward migrations `000075` through `000081` applied successfully to the **populated existing DB**. Ledger `75 -> 82`, latest `000081_cow_customer_service_addresses.up.sql`; three historical-only migration records retained. Pre-migration data-integrity reconnaissance returned 20 zero-violation checks. Postflight: 18/18 named foreign keys validated, 5 expected unique indexes present, 2 notification triggers enabled, and 5 required new tables present. No DOWN migration was run.
- The stopped-state custom-format backup and archive catalog were SHA-256 verified at `/root/evcmsnew-backups/pre-cow-vps2-20261126T102718Z-Lm0KKIU9/devevcmsnewdb.final.dump`. The earlier pre-maintenance database dump and old binary were also verified on Windows at `Downloads/TransEV-VPS2-PreCoW-Backup`. **Independent off-VPS verification of the final stopped-state dump was not evidenced in the supplied output**; confirm that separately before relying upon it for recovery. Existing binary backup hash: `28b6de6c028c4ccc44ad83d352e2904dba1173d7e7d8f381b3d0b7fe5bd215cc`.
- New running/installed executable SHA-256 `2f72b0ab063c6468c543cf3ead8622728ed539c24affd367ca312d8f0211b3da`, PID `14273`; systemd `ActiveState=active`, `SubState=running`, `Result=success`, `NRestarts=0`. A previous old-process shutdown reached its 10-second HTTP deadline and recorded `exit-code`; the controlled rehost recovered successfully.
- Public HTTPS `/health/live`, `/health/ready`, `/docs/` and `/openapi.yaml` passed. **269 live OpenAPI operations**; all five CoW path groups present, including all nine Run 1/2A methods. The server's embedded contract is now deployed, not merely present in source.
- All **seven required** workers reported `HEALTHY` with heartbeats 0–25 seconds old in the owner's check. Optional `billing-maintenance` was `DISABLED` and not required. Subscription state shifted from `TRIAL=3, EXPIRED=1, CANCELLED=1` before cutover to `TRIAL=2, EXPIRED=2, CANCELLED=1`; lifecycle event aggregate: one `EXPIRED`, one each `EXPIRY_WARNING_1D`, `EXPIRY_WARNING_3D`, `EXPIRY_WARNING_7D`; pending lifecycle queue `0`. The journal filter since `2026-11-26 17:07:00 IST` reported no matching `panic|fatal|SQLSTATE|subscription lifecycle failed|ERROR:` entries. This is bounded observation, not long-term proof of all worker paths.
- Remaining separate gates: authenticated SuperAdmin entitlement and customer address end-to-end tests, future subscription recovery/concurrency scenarios, SMTP delivery, physical OCPP/HAL charging, and future Run 2B vehicle charging compatibility. Never claim those passed solely from HTTP 200, migration output, or worker heartbeat. Historical September deployment entries below are superseded as *current runtime state* but remain valid records of those earlier dates.

## 2026-11-26 source versus VPS2 runtime

The `anubhab-work` source at `77d2d85885d2fa4db8559ccbeb7c8049a0d9f974` contains CoW Run 1 and 2A, migrations `000080` and `000081` and 269 OpenAPI operations. This is **not evidence that the hosted binary or `devevcmsnewdb` has these changes**. Historical release entries below remain dated historical facts. Swagger is `https://dev-evcmsnew.transev.site/docs/`, raw OpenAPI `https://dev-evcmsnew.transev.site/openapi.yaml`, when `API_DOCS_ENABLED=true`. `rehost-evcmsnew -t 0 --no-tail` restarts the already built binary; it does not fetch/build new source. For future migration-bearing deployment: verify on-host revision, validate/source-build, preserve binary and database backups, review populated-DB upgrade, then activate and verify live Swagger/health/readiness/workers/migrations. Disposable PG17 test results must never be treated as a live database upgrade or physical HAL acceptance.

## Deployment Shape

The development deployment for `dev-evcmsnew.transev.site` uses:

```text
HTTPS client
→ Caddy on ports 80/443
→ EV CMS on 127.0.0.1:18080
→ PostgreSQL database devevcmsnewdb on 127.0.0.1:5432
```

The application is managed by `evcmsnew-dev.service`. The service runs the
repository-local `builds/evcmsnew` binary with the ignored `.env` as its
environment file. The HTTP application is deliberately not exposed directly
on a public interface.

The SMTP outbox worker is part of the application process. It must not be
started as a second systemd service because that would create an unnecessary
duplicate worker.

`CHARGER_CONNECTION_URL` is the public OCPP WebSocket host used to construct
the charger connection fields returned by the CPO charger APIs. On this
development host it is set in the ignored service environment to
`dev-ocpphal.transev.site`, whose established Caddy route serves plain
`ws://`. The current application also derives a `wss://` companion field from
that setting; it must not be used until the OCPP host is explicitly configured
with TLS/WebSocket support.

The current deployment was rehosted on September 23, 2026 from source commit
`ea0f8fe5d5a3c99370be3e86963408b475ee15f7`. The active binary SHA-256 is
`28b6de6c028c4ccc44ad83d352e2904dba1173d7e7d8f381b3d0b7fe5bd215cc`; the
previous binary is retained at
`/root/evcmsnew-backups/pre-customer-cpo-support-ea0f8fe-20260923T112639Z/evcmsnew.before`
(SHA-256
`1a2819c96224d1016e3d2655b591993f405954cbe153faa71cfd6735e4e8d4b0`). The
pre-migration custom-format dump is at
`/root/evcmsnew-backups/pre-customer-cpo-support-ea0f8fe-20260923T112639Z/devevcmsnewdb.dump`
(mode `0600`, SHA-256
`cf5e3ae8f82e2092ac2b68239a5be8d68e9edf47051c5aa2d9b2418c1ab4b4cd`).
Migrations 72, 73, and 74 are applied, with migration 74 current. The service
is active on PID 62535 with zero restarts and matching process/install hashes.
Local and HTTPS liveness, readiness, Swagger, and OpenAPI return 200; source
and live OpenAPI each expose 210 paths. The new App Customer and CPO
customer-support routes return 401 without credentials. Caddy validates, and
the seven required/current workers are healthy; billing-maintenance is
separately disabled. The `.env` key set matches `.env.example` exactly, with
the two customer-support URL template keys present and no blank entries.
Full Go tests, vet, module verification, production build, and diff checks
passed. `TEST_DATABASE_URL` is unset and `pwsh` is unavailable, so the
disposable PostgreSQL integration gate and PowerShell docs verifier were not
run. SMTP delivery, HAL, and physical-charger acceptance remain unverified.

The current deployment was updated on September 22, 2026 to source commit
`b924cae84fa35a2168e6e545550fc243257ff9b5` (rating discovery/history and
cursor validation). The active binary SHA-256 is
`1a2819c96224d1016e3d2655b591993f405954cbe153faa71cfd6735e4e8d4b0`; PID
225852 is active with zero restarts and matching process/install hashes. The
replaced binary is retained at
`/root/evcmsnew-backups/pre-rating-cursor-validation-fbcfc39-20260922T115310+0530/evcmsnew`
(SHA-256
`85fcdad6285df7759f0438ab1949cb701b3b74f2a38d44473dd0c2925ab8af7a`).
Migration `000071_customer_ratings` remains current and the live API has 250
operations. No schema or runtime configuration change was needed, so no
database dump or migration was performed. The seven required/current workers
are healthy; mail remains 518 SENT. Caddy validates; loopback and HTTPS
liveness, readiness, Swagger, and OpenAPI return 200. The customer rating
history and CPO customer-rating paths return 401 without credentials. `.env`
remains mode `0600`; its key names match `.env.example` (64/64), with no
blank entries; no new environment fields were needed. Post-start
error/panic/fatal log match count is zero. Focused rating tests, OpenAPI route
parity, full Go tests, vet, production build, and diff checks passed.
PostgreSQL-gated tests remain skipped (`TEST_DATABASE_URL`
unset); `pwsh` is unavailable for the docs verifier. Physical OCPP and SMTP
acceptance remain unverified.

The immediately preceding deployment, before rating discovery/history, was
source revision `9e2940c` (customer session ratings and charger-rating
aggregate), with binary SHA-256
`85fcdad6285df7759f0438ab1949cb701b3b74f2a38d44473dd0c2925ab8af7a`. Its
immediately preceding binary is retained at
`/root/evcmsnew-backups/pre-customer-ratings-9e2940c-20260922T102358+0530/evcmsnew`
(SHA-256
`c072ae5bbf8e5d7d108af59960a776f9ce45a99ce9c96987747cb797293af850`). This
API/projection-only release was rehosted and verified as recorded in the
September 22 release work item.

For the prior migration-71 schema release, the immediately preceding binary is retained at
`/root/evcmsnew-backups/pre-000071-customer-ratings-20260916T110548Z/evcmsnew`
(SHA-256
`7eccc0689da5b796ca8f4b4b9cecafd79a214fb805429924ba4d54542e7657d5`). The
pre-migration custom-format dump is
`/root/evcmsnew-backups/pre-000071-customer-ratings-20260916T110548Z/devevcmsnewdb.dump`
(mode `0600`, SHA-256
`0f5a336ddec48c581b03428b0bdc527f7c94a80abf404a148ba33f4e8006fce7`). The
service was stopped before migration 71; the preflight found no duplicate
non-empty `(cpo_id, serial_number)` values. After rehost PID 16348 is active
with zero restarts and matching process/install hashes; loopback and HTTPS
liveness/readiness/docs return 200, all seven required workers are healthy,
Caddy validates, and no new-process error entries exist. The ratings table is
empty, and mail remains 508 SENT with zero pending/processing rows. The `.env`
file is mode `0600` with exactly 64/64 example keys; no key values are recorded.

For the prior migration-70 release, the replaced binary is retained at
`/root/evcmsnew-backups/pre-000070-20260916T094521Z/evcmsnew`
(SHA-256
`7c31c0eb25ad0531bd87a18725e6d4376779825d77f485094156947bc9b0c587`). The
pre-migration custom-format database dump is
`/root/evcmsnew-backups/pre-000070-20260916T094521Z/devevcmsnewdb.dump`
(mode `0600`, SHA-256
`13e88a6e6c4573fde80af23d528de8558805199a9b4715cefa61b41b238f8883`). The
preceding invoice tariff-basis binary is retained at
`/root/evcmsnew-backups/pre-invoice-tariff-basis-cb4056f-20260915T143959+0530/evcmsnew`
(SHA-256
`6b7e076549b13e503f8eab5c90f01106b8a330421842ea14aef5f8023b6190c5`). The
pre-`000069` database dump is
`/root/evcmsnew-backups/devevcmsnew-before-000069-20260914T110817+0530.dump`
(mode `0600`, SHA-256
`d9619ffc18615f7af1e7e80ddc6268171f44d87349c1c93246bb50e0a41f7a26`).

For the September 16 durable charger-operation recovery release, the old CMS
writer was stopped before applying migration 70. The pre-migration ledger
ended at `000069`; the live table held 30 operations (18 OCPP_CONFIRMED, eight
CONFIRMED_ABSENT, four RECONCILIATION_REQUIRED, and no PERSISTED rows). Migration
70 preserved all records and cleared `completed_at` on the four nonterminal
reconciliation rows. The new required recovery worker then performed exact-ID
HAL lookups: three became `HAL_ACCEPTED`, one `CONFIRMED_ABSENT`; none was
redispatched. These states do not claim a physical charger effect. Post-rehost,
PID 10093 was active with zero restarts and matching binary/install hashes;
local and HTTPS liveness/readiness/docs/OpenAPI returned 200, all seven required
workers were healthy/fresh, Caddy validated, and new-process error/panic/fatal
checks were clear. Invoice and mail aggregates were unchanged (83 READY
invoices, 13 SENT invoice deliveries, 508 SENT outbox rows). The down migration
refuses while operation records exist; keep migration 70 and use a forward fix
rather than the previous executable if recovery is needed. `TEST_DATABASE_URL`
and `pwsh` were unavailable; physical OCPP and SMTP acceptance remain
unverified.

Invoice PDFs are stored privately at `/var/lib/evcmsnew/invoices` (directories
`0750`, files `0600`). The ignored service environment sets
`INVOICE_STORAGE_ROOT=/var/lib/evcmsnew/invoices`; the systemd drop-in
`/etc/systemd/system/evcmsnew-dev.service.d/invoice-storage.conf` grants write
access only to this path in addition to the pre-existing `uploads` path.
`ProtectHome=read-only` remains enabled. The default relative path in
`.env.example` is suitable only when the process sandbox permits it; for this
VPS use the absolute `/var/lib` path. All 70 historical settled sessions have
integrity-verified READY PDFs. Their original settlement timestamps are
unknown, so no historical invoice email intents were created. At the
presentation-update rehost, all 71 existing invoice artifacts remained READY
and integrity-verified; they are immutable and were not regenerated. The
database had one already-SENT delivery; no message was sent or retried during
that rehost. SMTP attachment acceptance has not been tested.

The subsequent hydration/issuer rehost made no migration or API change.
Future issuance now validates its authoritative tenant-owned inputs, includes
the CPO commercial identity in the visible invoice-email sender/subject, and
imports valid historical logo files into controlled storage; prior READY
invoices remain immutable. At post-rehost verification, aggregate state was 72
READY invoices and two already-SENT deliveries; this rehost sent or retried no
email. Process/install hashes matched, restart count was zero, local and HTTPS
health/readiness/docs endpoints returned 200, required current workers were
healthy, Caddy validated, and no new service error entries were found. SMTP
acceptance remains untested.

The subsequent PDF redesign changed only future Canvas composition. New
issuance records renderer `canvas-noto-v2`; the prior Canvas v1 layout remains
available for rows already stamped v1. At verification all 74 invoice rows
were READY and four deliveries already SENT; the rehost changed none of them
and sent/retried no email. Process/install hashes matched, restart count was
zero, local and HTTPS health/readiness/docs routes returned 200, all required
workers were healthy, Caddy validated, and no new service error entries were
found. Focused/full tests, vet, OpenAPI parity, and build passed. Strict
`pdfcpu` validation was recorded by the upstream work item but could not be
independently rerun here because the tool is not installed; visual inspection
is not claimed.

The subsequent PDF-presentation polish rehost is source revision `16edaff`
and changes only future invoice PDF output plus its Canvas writer dependencies.
The charge-table header labels use explicit white/bold faces and measured
vertical alignment; pagination keeps a session-details heading with its first
detail line. Migration `000069` and the 245-operation API remain unchanged.
The immediately preceding binary is retained at
`/root/evcmsnew-backups/pre-invoice-pdf-polish-16edaff-20260914T115128Z/evcmsnew`;
its SHA and the active candidate SHA are recorded above. Post-rehost, the
service was active with zero restarts and matching process/install hashes;
loopback and HTTPS health/readiness/docs/OpenAPI returned 200, all six
required current workers were healthy with fresh heartbeats, Caddy validated,
and no error/panic entries appeared for the new process. Database aggregates
were 75 READY invoices and five already-SENT deliveries; deployment changed no
invoice artifact and sent or retried no mail. Focused/full tests, vet, module
verification, route parity, and build passed. Generated samples were
recognized as PDF 1.7 with one and three pages and mode `0600`; strict
`pdfcpu` validation is recorded in the upstream work item but was unavailable
for an independent local rerun, and no visual inspection is claimed.
`TEST_DATABASE_URL`, `pwsh`, and SMTP acceptance remain unavailable or
unverified.

The subsequent invoice-breakdown rehost corrects visible Charges-header
centering and displays net session charges and frozen GST amounts, with an
explicit rounding adjustment where required. It does not reprice sessions,
rewrite READY artifacts, send/retry mail, alter schema/migrations, or change
the HTTP payload. Post-rehost the service was active at PID 171693 with zero
restarts and matching process/install hashes; local and HTTPS liveness,
readiness, docs, and OpenAPI returned 200, the 245-operation contract and
migration 000069 remained current, all six required current workers were
healthy/fresh, Caddy validated, and no new-process error/fatal/panic entries
were found. Aggregates were 76 READY invoices, six already-SENT deliveries,
and 474 already-SENT mail jobs. Ghostscript rasterized the one- and three-page
samples and the normal sample was visually inspected; `pdfcpu` and `pwsh` were
unavailable, `TEST_DATABASE_URL` was unset, and SMTP acceptance remains
unverified.

The subsequent V3 renderer rehost uses padded, aspect-preserving logos and
keeps invoice identity, parties, charging summary, financial rows, complete
session references, and supplier note on one continuous page. Ordinary PDFs
are A4; unusually long text extends that page vertically rather than being
truncated or shrunk. V1/V2 renderer dispatch remains available for stamped
work, and READY artifacts remain immutable. No migration, billing, delivery,
or API payload change was made. Post-rehost, PID 177170 is active with zero
restarts and matching process/install SHA; local and HTTPS health/readiness/docs/
OpenAPI return 200, migration 000069 and the 245-operation API remain current,
all six required workers are healthy/fresh, Caddy validates, and the new-process
error/panic/fatal scan is clear. Database aggregates were 77 READY invoices,
seven already-SENT invoice deliveries, and 474 already-SENT mail jobs; no
invoice or mail data was changed. Focused/full Go tests, vet, module verification,
route parity, production build, and visual inspection passed. `pwsh`,
`TEST_DATABASE_URL`, and SMTP acceptance remain unavailable or unverified.

The subsequent CPO administrative-login rehost is source revision `2440378`.
Initial CPO login now selects the active tenant context with
`X-CPO-App-ID`; the internal CPO UUID remains bound through OTP and session
flows. No migration was required. The active binary SHA-256 is
`7c31c0eb25ad0531bd87a18725e6d4376779825d77f485094156947bc9b0c587`, and the
replaced binary is retained at
`/root/evcmsnew-backups/pre-auth-appid-2440378-20260916T1450+0530/evcmsnew`
(SHA-256
`4a836493a7fc3197decfeb1d09d29a55f324fb600e306fb79394b447410aff70`).
Post-rehost, the service is active with zero restarts and matching
process/install hashes; local and HTTPS liveness, readiness, docs, and
OpenAPI returned 200, migration `000069` remained current, all six required
current workers were healthy with fresh heartbeats, Caddy validated, and the
new-process error/panic/fatal scan was clear. Invoice and mail aggregates were
unchanged. Database-gated tests and SMTP acceptance remain unverified.

The subsequent tariff-basis follow-up makes the V3 Basis column reflect the
frozen tariff's actual billing measure (delivered kWh, exact elapsed time, or
one session), independent of AUTO/ENERGY/TIME/MONEY stop selection. Monetary
rows remain the frozen settled-total breakdown; requested limits remain in
Session details. Historical per-kWh/per-Wh snapshots remain explicit and
incomplete/invalid facts show unavailable. No migration, settlement, delivery,
machine API route/schema, or existing READY artifact changed. Post-rehost,
service PID 190918 is active with zero restarts and matching process/install SHA;
local and HTTPS health/readiness/docs/OpenAPI return 200, migration 000069 and
the 245-operation API remain current, all six required workers are healthy/fresh,
Caddy validates, and the new-process log scan is clear. Aggregates were 79 READY
invoices, nine already-SENT invoice deliveries, and 475 already-SENT mail jobs;
no invoice or mail data was changed. Focused/full Go tests, vet, module
verification, route parity, production build and visual review passed. `pwsh`,
`TEST_DATABASE_URL`, and SMTP acceptance remain unavailable or unverified.
The pre-migration binary and database dump for migrations 49 through 53 are
retained under `/root/evcmsnew-backups/` and
`builds/evcmsnew.pre-162b3be-20260825-135452` and the newer
`builds/evcmsnew.pre-aa44e4b-20260825-150135` and the newer
`builds/evcmsnew.pre-0fd9774-20260825-151917` and the newer
`builds/evcmsnew.pre-849d80b-20260825-153252` and the newer
`builds/evcmsnew.pre-d3ac043-20260825-160754` and the newer
`builds/evcmsnew.pre-f432f45-20260825-162920` and the newer
`builds/evcmsnew.pre-e6c0ebb-20260825-164521` and the newer
`builds/evcmsnew.pre-a085f29-20260826-111224` and
`builds/evcmsnew.pre-e8ff810-20260826-150844` and the newer
`builds/evcmsnew.pre-265eba6-20260828-103844` and
`builds/evcmsnew.pre-342d65a-20260828-104113` and the newer
`builds/evcmsnew.pre-b6b723d-20260828-111541` and the newer
`builds/evcmsnew.pre-d635446-20260828-142326`. The prior active binary for this
rehost is additionally retained at
`builds/evcmsnew.pre-deployed-d635446-20260828-164259` (SHA-256
`bab0d777d3d0e2f467ba4cdbf939a8913b43bf18ae4f4cf813fb550d640cc338`). The intermediate pre-contract-fix
binary is retained at `builds/evcmsnew.pre-openapi-fix-20260828-142638`.
The immediately preceding deployed binary is retained at
`builds/evcmsnew.pre-deployed-632ec13-20260831-141003` (SHA-256
`5595f05de08736f7e7b7e509b9092fe16592e3eda0308f500614b4eb46b33b47`), and the
pre-migration-058 database dump is
`/root/evcmsnew-backups/devevcmsnew-before-000058-20260831-140835.dump`.
The immediately preceding binary for this rehost is additionally retained at
`builds/evcmsnew.pre-deployed-320d489-20260901-095905` (SHA-256
`37e6397a939ca16b8fb903147b5d7ee80e2f8e1ffa4c21acee448e66af4b413a`). No new
migration was required for the capability-authority release. The immediately
preceding trace-release binary is retained at
`/root/evcmsnew-backups/pre-3037c46-20260901T093716Z` (SHA-256
`dbbc77ff75ca46ed95fa1f3a774bbcabcfe3fad52157f386decf39e46100668`), and the
pre-000059 database dump is
`/root/evcmsnew-backups/pre-000059-20260901T093435Z.dump`.
Migration 59 adds opaque charging trace correlation and a bounded diagnostic
trace-event table; it does not change charging, settlement, wallet, connector,
or OCPP authority.
Migration 58 reconciles the mail-outbox template catalogue with the
application-supported templates using a `NOT VALID` check so historical rows
remain untouched.
Migration 54 adds
customer-selected charging-limit metadata and validation to charging start
intents; migration 55 adds independent threshold provenance. The pre-change
database dump for migration 55 is retained at
`/root/evcmsnew-backups/devevcmsnew-before-000055-20260826-150844.dump`.
Migrations 56 and 57 expand the CPO permission catalog and add support-ticket
lifecycle events; the pre-change database dump for both is retained at
`/root/evcmsnew-backups/devevcmsnew-before-000056-000057-20260828-103844.dump`.
Migration 53 installs GSTIN,
GSTIN-state, and PIN checks as `NOT VALID`, preserving three existing legacy
CPO rows while enforcing the rules for new and updated rows. Migrations 45
through 48 remain applied with their earlier backups retained. Migration 48
adds the durable initial/latest charger SoC telemetry fields and ordering
constraints used by the CMS and User App charging-session projections. The
latest release also exposes enriched CPO charging-session projections, active-
session live kWh overlays, connector→charger fallback hydration for incomplete
session relations, and the SuperAdmin CPO customer-intelligence route; no new
migration was required for those changes. The CPO live-session snapshot,
filtered replay, and SSE routes are also deployed without a new migration. The
CPO wallet transaction read is deployed without a new migration. Migration 44 enables temporal tariff fallback and its
database guards. The two requested hubs were removed with their hub tariffs and
links; five downstream chargers/connectors were retained as unassigned,
hidden, inactive inventory. No charging sessions were present for them. No
migration was required for the CPO analytics,
hub-scoped charger-list, charger-transaction, or tariff PATCH/frozen-settlement
changes.
Migration thirty-three adds the CPO/customer-scoped `operational_events`
ledger used for durable operational-notification recovery; its four indexes
support CPO and customer cursor replay plus retention. Migration twenty-seven
replaces the legacy charger/connector protocol-style
status values with static CMS administrative states (`ACTIVE`, `INACTIVE`,
`SUSPENDED`, `UNDERMAINTENANCE`, and `DECOMMISSIONED`). Migration thirteen keeps
feature-key/entitlement tables retired pending a
defined module catalog, migration fourteen completes the Superadmin authority,
mail, announcement, notification, and status surface, and migration fifteen
adds tariff effective-date enforcement. Migration sixteen adds sanctioned load
and independent charger inventory; migration nineteen reconciles databases
that had already recorded later hub constraints. Migration twenty makes customer
accounts CPO-local with dedicated auth lineage. Migrations 21 and 22 add
customer-visible network discovery and Razorpay wallet recharge ledger tables.
Migration 23 reconciles the charger connector-field upgrade, migration 24
makes charger vendor/model persistence nullable for incomplete projections, and
migration 25 removes charger-level `total_capacity`; connector-level capacity
remains supported. Charger vendor/model metadata is optional and is preserved as
null when omitted. Migration 26 removes obsolete connector current/voltage
columns; `connector_total_capacity` remains the connector capacity field.
CPO connector create/update requests and responses use
`connector_total_capacity`.
Migration twenty-eight adds the CMS-owned charging start-intent, wallet-hold,
HAL-command, fact-receipt, mapping, and runtime-projection tables. The current
CMS environment leaves the optional HAL v1 base URL and credentials unset, so
customer charging reports `hal_unavailable` until an approved independent HAL
provider is configured.
Migration twenty-nine adds tariff metadata fields `tariff_type`, `price_type`,
and `units`. Migration forty renames the durable tariff price column to
`price_per_unit` without changing stored numeric values. New tariff writes
must select a supported fixed energy/watt-hour, time/minutes, or per-session
pricing basis; incomplete legacy rows are not guessed for new charging.
Migration forty-one adds zero-default wallet minimum and buffer settings for
each CPO settings row. Migration forty-two changes the persisted energy unit
from `watt/hour` to `kwh` without changing numeric prices and enforces unique
CPO/GST hub assignment. Migration forty-three backfills missing CPO settings
rows with zero wallet-policy defaults. The SuperAdmin administrator list binds its
platform-admin model explicitly.
Migration thirty adds one tenant-scoped `settings` row per CPO for invoice-note
and invoice-logo metadata. Its UUID and CPO foreign key follow the existing
`gen_random_uuid()` and `cpos` conventions.
Migration thirty-one adds the nullable GST `state` column and allows legacy GST
rates to remain null; newly created GST profiles still validate required state
and all three rates at the API boundary.
Migration thirty-two adds required hub `state` persistence with an empty-string
default for existing rows; CPO hub create/update/list/detail contracts expose
the field, and the User App charger-location projection is available at
`GET /api/v1/app/chargers/locations` behind customer authentication.
Migration thirty-four adds nullable `tariffs.assigned_to` using the
`tariff_assignment_type` enum; current tariff APIs leave it null.
Migration thirty-five adds nullable `hubs.gst_id` with a same-CPO foreign key;
the CPO API exposes assign, retrieve, replace, and unassign routes.
Migration thirty-six adds the charger-level `customer_visibility` publication
gate. User App charger discovery, detail, pricing, and favorite paths require
both this gate and the attached hub's `customer_visible` gate.
Migration thirty-seven normalizes tariffs to exactly one durable target,
derives that target from nested CPO routes, and enforces matching
`assigned_to` plus same-CPO charger ownership. User App pricing and charging
start use explicit `USERGROUP > CHARGER > HUB` precedence.
Migration thirty-eight removes legacy tariff GST ownership only when no legacy
association remains, normalizes hubless chargers to hidden/inactive, and adds
database checks requiring a hub for active or customer-visible chargers.
Migration thirty-nine adds the explicit `worker_instances.is_current` projection
and partial unique index. Historical process rows remain durable, while exactly
one current incarnation per logical worker name drives worker status and
readiness.
The HAL runtime GORM models explicitly map to the singular migration tables
`hal_charger_runtime` and `hal_connector_runtime`. The User App charging-history
route and session-detail
projections remain active, and state-aware GST-to-hub assignment validation is
active in revision `4377383`; no migration was required.
GSTIN and complete address identity
are database-required for CPOs, the
authenticated platform slug-availability route is live, and known uniqueness
races return field- or relationship-specific conflict codes. Safe structured
HTTP request diagnostics are active with `LOG_LEVEL=DEBUG`; recovery OTP mail
payloads retain their challenge IDs for the reset handler. Seven retired
commercial prototype tables remain recoverable in the `retired_commercial`
schema; four manually managed subscription tables are active in `public` and
their automatic lifecycle workers remain disabled.

## Files and Ownership

| Purpose | Location |
|---|---|
| Repository and working directory | `/root/ev-cms-backend-new` |
| Ignored deployment environment | `/root/ev-cms-backend-new/.env` |
| Compiled binary | `/root/ev-cms-backend-new/builds/evcmsnew` |
| systemd unit | `/etc/systemd/system/evcmsnew-dev.service` |
| Caddy configuration | `/etc/caddy/Caddyfile` |
| PostgreSQL database | `devevcmsnewdb`, owned by `postgres` |

The `.env` file must remain mode `0600`. It contains the superadmin bootstrap
password, SMTP password, database password, and encryption material and must
never be committed or printed.

## Configuration

The deployment copies `.env.example` to `.env`, then overrides:

- `DATABASE_URL` to use `devevcmsnewdb`;
- `HTTP_ADDR=127.0.0.1:18080`;
- the initial superadmin identity;
- five independently generated 32-byte base64 cryptographic keys.

`DATABASE_URL` and `SMTP_PASSWORD` contain deployment secrets only in the
ignored environment file. The service is enabled and active, all fifty-eight forward
migrations are recorded, and startup idempotently retained the configured
platform superadmin.

The deployment environment explicitly records `API_DOCS_ENABLED=true` and the
documented platform event, realtime, worker-staleness, and maintenance defaults.
`PLATFORM_WORKER_STALE_AFTER=2m` intentionally exceeds the `1m` maintenance
heartbeat so readiness does not oscillate between worker updates.

`CORS_ALLOW_ALL=true` remains enabled for the current cross-origin development
frontend integration. This is not the intended permanent production CORS
policy.

## Build and Activation

Build without starting the service:

```bash
cd /root/ev-cms-backend-new
mkdir -p builds
GOCACHE=/tmp/evcmsnew-go-cache go build -trimpath -o builds/evcmsnew .
```

After any future secret or binary update, validate the environment without
printing secret values. Restart through `rehost-evcmsnew`, or activate a
deliberately disabled instance with:

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now evcmsnew-dev.service
sudo systemctl status evcmsnew-dev.service --no-pager
curl --fail --silent --show-error https://dev-evcmsnew.transev.site/health/live
curl --fail --silent --show-error https://dev-evcmsnew.transev.site/health/ready
```

Application startup remains an idempotent migration and bootstrap boundary. A
healthy `/health/live` alone is insufficient; `/health/ready` must also report
database readiness. The active deployment passed both checks over loopback and
public HTTPS. One real platform-login OTP reached `SENT` through Hostinger on
its first delivery attempt.

## CI Deploy Gate

Since 2026-12-07 a VPS2 deploy may only take a `main` commit on which GitHub
Actions CI (`.github/workflows/ci.yml`) passed. There are two locks, both in
VPS2's checkout and both using the same check
(`scripts/deploy/require-green-ci.sh <commit>`):

1. Every deploy package calls `.git/hooks/require-green-ci.sh "$TARGET"` in its
   read-only checks, right after it fetches GitHub `main` and before it changes
   anything. Exit `0` = CI passed, `2` = CI still running (wait, then re-run),
   `1` = refuse (CI failed or was cancelled, no CI run for that commit, or
   GitHub could not be asked).
2. The Git `reference-transaction` hook refuses any forward move of VPS2's local
   `main` (deploy package, `git pull`, `git merge`, `git reset`) unless the same
   check passes. When it refuses a fast-forward it puts the files back, so the
   checkout stays clean. Moving `main` back to an older commit (rollback) and
   `git fetch` are allowed without asking GitHub. Deleting `main` is refused.

Rules: only runs on `main` started by a push or the "Run workflow" button
count; a docs-only run whose PostgreSQL jobs were skipped counts (its code
already passed); a failed run that later passed on re-run counts. There is no
override: if GitHub cannot be reached, deploys wait. The repository is public,
so no token is needed. Deploy packages no longer run `go vet` or `go test` on
VPS2 (CI covers them on PostgreSQL 19 and 17); they still run `go build`.

Install or update the gate once, as root on VPS2 (needs Git 2.28+, `curl`,
`jq`; changes nothing except the two files in `.git/hooks`):

```bash
cd /root/ev-cms-backend-new && git fetch -q origin main \
  && git show FETCH_HEAD:scripts/deploy/install-vps2-ci-gate.sh | bash -s -- --source-ref FETCH_HEAD
```

Hooks are never stored on GitHub, so a fresh clone of the checkout needs this
again. `git -c core.hooksPath=/dev/null` bypasses the hook on purpose; do not
use it for deploys. Self-test (fake GitHub API, throwaway repositories; also
run by CI): `bash scripts/deploy/test-ci-gate.sh`.

## Migration Rehearsal On A Database Copy

Since 2026-12-07 a deploy whose target commit has migrations the live database
has not applied first rehearses them on a copy, while the site keeps running:
`scripts/deploy/rehearse-migrations.sh`. CI only proves migrations on an empty
database; the rehearsal proves them on VPS2's real data.

Deploy packages call it in `prepare`, after the hot dump and after building the
new migrate tool, and stop (source reset, service and live database untouched)
unless it prints `REHEARSAL=PASS` or `REHEARSAL=NOT_NEEDED`:

```bash
bash scripts/deploy/rehearse-migrations.sh --dump "$B/devevcmsnewdb.hot.dump" \
  --migrate-bin builds/evcmsnew-migrate.next --target "$TARGET" \
  [--allow-row-changes table1,table2]
```

What it does: lists pending migrations (none: `NOT_NEEDED`, nothing created);
refuses unless free disk on the PostgreSQL data filesystem is at least 2 x the
live database size + 3 GiB; creates `devevcmsnewdb_rehearsal` (same owner,
marked by a database comment) and restores the dump into it; runs the NEW
migrate tool against the copy only, as the app's own database user
(`DATABASE_URL` from `.env` with the database name swapped; refuses if that URL
does not name `devevcmsnewdb`); checks the copy's ledger gained exactly the
pending migrations and no existing table changed row count (tables a migration
backfills on purpose are listed with `--allow-row-changes`); prints how long the
migrations took, which is roughly the migration part of the real downtime;
always drops the copy, also after a failure or interruption. A leftover copy
without the marker comment is never dropped (`REFUSED`).

Exit codes: `0` pass or not needed, `1` fail, `3` refused before anything ran.
Read-only report (sizes, free disk, pending migrations, `pg_hba` rules):
`bash scripts/deploy/rehearse-migrations.sh --check --target <commit>`.
Self-test on a throwaway cluster (root, `postgres` OS user, Go):
`sudo bash scripts/deploy/test-rehearse-migrations.sh /usr/lib/postgresql/19/bin`.

## Rehosting and Logs

After rebuilding `builds/evcmsnew`, an interactive root shell can use:

```bash
rehost-evcmsnew
show-logs evcmsnew-dev
```

`rehost-evcmsnew` delegates to the shared `/usr/local/bin/rehost-service`
handler: it stops the service, reloads systemd, waits with a skippable
countdown, starts it, and tails its journal. It does not rebuild the binary.

Source revisions containing the request logger emit one JSON
`http_request_completed` line to stdout after every Gin request finishes. Use
the response `X-Request-ID` to locate the record. The schema and mandatory
content exclusions are defined in
`docs/contracts/internal/http-request-logging.md`. Long-lived SSE requests are
recorded when they disconnect. A recovered panic first emits a correlated safe
JSON stack diagnostic without Gin's request dump or the panic value. The
currently deployed `6d9d15a`-based binary includes this logger. The stale prior
binary is retained at
`/root/evcmsnew-backups/pre-990170f-20260911T110518+0530/evcmsnew`
(SHA-256 `8b360821c82bb8c6f8a0baf292c4b32afa4cc1a363a2eea8eb88073ed4b43cc0`).

The platform realtime SSE route is long-lived. If a browser holds that stream
during a rehost, the application may log `shut down HTTP server: context
deadline exceeded` at the bounded graceful-shutdown deadline; the enabled unit
automatically restarts the process. Confirm the new process with local and
public readiness checks before treating the rehost as complete.

For a developer diagnostic session, set `LOG_LEVEL=DEBUG` in the ignored
deployment environment and rehost. This adds request-start and handled-error
component/type events under the same request ID. Return it to `INFO` for concise
normal operation. Neither mode logs payloads, raw URLs/queries, credentials,
personal fields, or raw errors.

## Safe Diagnostics

```bash
systemctl status evcmsnew-dev.service --no-pager
journalctl -u evcmsnew-dev.service -n 120 --no-pager
journalctl -u evcmsnew-dev.service --since '10 minutes ago' --no-pager
ss -ltnp | grep ':18080'
sudo -u postgres psql -X -Atqc \
  "SELECT datname, pg_get_userbyid(datdba) FROM pg_database WHERE datname = 'devevcmsnewdb';"
caddy validate --config /etc/caddy/Caddyfile
```

Do not paste `.env`, tokens, OTPs, or journal lines containing sensitive
request data into tickets or chat.
