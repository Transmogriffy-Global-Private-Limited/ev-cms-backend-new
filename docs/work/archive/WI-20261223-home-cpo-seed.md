# WI-20261223 Home CPO seed and emailed first SuperAdmin password

- Status: Done, live 2026-12-23. Owner: Anubhab (built by a Claude thread). Started 2026-12-23.
- Development-plan reference: SuperAdmin control plane, CPO administration.
- Outcome: on a database without CPOs, one start creates the platform owner's own company as an active CPO with its admin, every module and a permanent subscription (`src/homecpo`, settings `HOME_CPO_*`, off by default). On a database that has the company (same GSTIN) a start only adds what is missing. The first SuperAdmin gets a temporary password by email instead of one from `.env`.
- Owner decisions (2026-12-23): the switch is off by default, so the platform can be handed to another owner; existing companies only have gaps filled; a module switched off by hand stays off; an ended or shorter subscription becomes permanent again; both first passwords are temporary and emailed; a SuperAdmin is reminded but never blocked by a temporary password; one neutral app ID per CPO, shared by its customer and Driver apps, so app ID rules do not change.
- Claimed surfaces: `src/homecpo/`, `db/seed.go`, `main.go`, `src/config/config.go`, `src/superadmin/service.go` (`BootstrapInvite`), `src/cpo/service.go` (`ValidateCreateRequest`), `src/testsupport/superadmin.go`, `.env.example`, configuration, sign-in, onboarding and hosting docs.
- Data impact: no migration, no route (431 operations). With the switch off a start writes nothing new.
- Consumers: SuperAdmin portal shows a reminder, not a block, for `must_change_password`.
- Verification: PostgreSQL tests on private databases for every row of the onboarding table, concurrent starts, a forced failure at 12 steps, choices made by hand, subscription states, mail off and the module list; settings tests.
