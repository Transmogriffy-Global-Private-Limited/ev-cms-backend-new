# User App Frontend Handoff

## 2026-12-04 CoW Fixed charging supplement

When a scanned charger ID answers 404 on `GET /api/v1/app/chargers/{charger_id}`,
call `GET /api/v1/app/cow/chargers/{charger_id}` (tag `App User CoW`). It returns
the CoW Unit's charger with the usual `can_charge` / `chargeability_reason`,
connectors, the Unit code, its Zone, the Unit's last GPS position and the Zone
price. Start with the normal `POST /api/v1/app/charging/start`; new 409 codes
`cow_unit_not_available` and `zone_gst_unavailable`. New chargeability reasons
are listed in the contract. See
[CoW Fixed charging](contracts/api/cow-fixed-charging.md). Source Swagger is 368
operations.

## 2026-12-04 CoW availability supplement

New customer app operation `GET /api/v1/app/cow/availability` (customer bearer +
`X-CPO-App-ID`) returns `200 {"module":"cow","available":true|false}`. Use it to
show or hide the CoW section: `true` only while the CPO and customer are ACTIVE
and Platform has switched CoW on for this CPO. CoW off is `200 false`, never
`403`. See [CoW customer availability](contracts/api/cow-customer-availability.md).
Swagger lists it under Customers, tag `App User CoW`. Source Swagger is 367
operations.

## 2026-11-27 CoW customer EV compatibility supplement (source + focused PG17 accepted)

The same five `/api/v1/app/vehicles` customer routes now support optional
customer-declared battery capacity (Wh), connector labels, AC/DC support and
AC/DC intake ceilings (W), plus response `version` and optional PATCH
`expected_version`. Omitted/null is unknown; no plug match, booking, charging
or HAL action is implied. Existing customer auth/tenant and old vehicle fields
are retained. The saved/temporary service-context builder copies these
values internally, but it does not persist a job. Use the standalone
[Run 2B vehicle compatibility guide]
(contracts/api/cow-customer-vehicle-compatibility.md) and current OpenAPI;
VPS2 deployment and authenticated customer E2E are **not verified** by the
local source/PG17 results.

## 2026-11-26 CoW saved service addresses supplement (source `77d2d85885d2fa4db8559ccbeb7c8049a0d9f974`)

Six new customer app operations: `GET`/`POST /api/v1/app/addresses`, `GET`/`PATCH`/`DELETE /api/v1/app/addresses/{address_id}`, and `POST /api/v1/app/addresses/{address_id}/make-default`. All require customer bearer + correct `X-CPO-App-ID`, active CPO and CoW grant; `403 cow_unavailable` means the module cannot be used. List returns cursor-paginated addresses; create 201; detail/edit/default 200; soft-remove 204 empty. Mutations require current positive `expected_version`; 409 requires refetch and deliberate reapply. Initial address becomes default; default replacement is serialized and constrained. Create does not have a durable idempotency key, so inspect list before retrying an ambiguous request. The previous profile/vehicle APIs remain unchanged. Saved/temporary service-context snapshots are internal only, not job/quote endpoints. **Implement from the standalone contract** [CoW Run 2A address FE guide](contracts/api/cow-customer-service-addresses.md) rather than inventing fields or workflows. Source Swagger is 269 operations; VPS2 version is not implied.

This is the complete implementation and operations handoff for the
customer-facing User App HTTP surface: customer identity and credential
lifecycle, published-network discovery, favorites, informational pricing,
wallet/recharge, charging start/stop/recovery, sessions/invoices/ratings, and
operational realtime. It is written for a frontend engineer, QA engineer, or
operator who has no prior EV-CMS context.

## 0. Scope, evidence, and how to use this document

This document is the standalone behavioral reference for the User App. It
describes the checked-out backend source at
`a1f8717bf2346ed63277ca871f994faf25851b8e` and the route/OpenAPI contract in
this repository. It does **not** claim that this checkout is deployed, that a
named remote host serves this revision, that a configured payment provider is
live, or that a physical charger completed an OCPP action. Those are separate
runtime facts requiring the verification procedure below.

Evidence labels used here are deliberate:

| Label | Meaning |
| --- | --- |
| Source-verified | Confirmed in the checked-out routes, handlers, OpenAPI, configuration, and tests. |
| Prior deployment record | Recorded in `docs/PROJECT_STATE.md`; useful history, but not evidence of a currently running revision. |
| Runtime-verified | Directly exercised against the intended running deployment during the current release procedure. This document makes no new runtime-verified claim. |
| Unverified | Requires credentials, a disposable database, payment sandbox, HAL, or charger not supplied to the reader. |

The embedded OpenAPI file is the exact machine-readable schema and is served
at `/openapi.yaml` only when docs are enabled. This document contains all
frontend ownership, sequencing, security, state, recovery, and verification
rules; generate types from the matching served/schema revision rather than
copying a stale browser model. A frontend built from another API revision must
stop at contract verification rather than assuming compatibility.

### 0.1 System model and non-negotiable boundaries

```text
User App browser
  -> CMS /api/v1/app (customer identity, admission, wallet, sessions, views)
  -> Razorpay browser/provider flow (only after CMS creates an order)
CMS <-> HAL service boundary (CMS command/fact contract, never browser access)
HAL <-> charge point (OCPP and raw meter/protocol truth)
```

The CMS PostgreSQL database is authoritative for customer identity, wallet,
commercial admission, durable start intents, materialized charging sessions,
settlement, ratings, and CMS projections. HAL is authoritative for OCPP
connection/protocol activity, raw meter communication, and exact OCPP
transaction identifiers. The browser is never authoritative: it must not
calculate wallet admission, invent meter values, create a session after a
command acknowledgement, send a CPO/customer ID to select ownership, or call
HAL directly.

### 0.2 Prerequisites and safe local preparation

This repository contains the Go CMS backend, not a User App frontend project.
There is therefore no source-verified `npm`, `pnpm`, mobile build, or browser
deployment command to run here. Obtain the frontend repository and its own
approved build/run instructions separately; do not fabricate one from this Go
repository.

To prepare a local CMS only, install Go 1.25+ and PostgreSQL, then from the
repository root run:

```powershell
Copy-Item .env.example .env
go mod download
go run .
```

Populate the ignored `.env` with valid database, bootstrap, crypto, and mail
configuration before starting. Never commit it or copy its values into a
frontend environment. The process applies pending **up** migrations at startup
and bootstraps the configured initial SuperAdmin; it does not create customer
data, CPOs, or a charge point. The default listener is `127.0.0.1:8080`.

For browser testing from a distinct origin, the current source offers only the
global `CORS_ALLOW_ALL=true` switch, which emits wildcard CORS headers. It is
off by default. Enable it only for an explicitly approved non-production test
environment; the current backend has no configured origin allowlist. Never
work around a blocked preflight by moving credentials/app IDs into URLs or by
disabling the required headers.

Before using any endpoint, establish all of the following:

1. The intended CMS origin responds to `GET /health/live` with `200`.
2. `GET /health/ready` returns `200`; otherwise PostgreSQL or a required worker
   is not ready and workflow results are not trustworthy.
3. If the environment exposes docs, fetch `{API_ORIGIN}/openapi.yaml` and
   verify it contains the endpoint before integrating it. A docs `404` can be
   intentional when `API_DOCS_ENABLED=false`; it is not evidence that the
   business route is absent.
4. Configure the correct public CPO App ID out of customer-editable state.
   It is required even before authentication and cannot be recovered from a
   customer token belonging to another CPO.
5. For charging, use an environment with the approved HAL integration and a
   test account/charger. If HAL configuration is absent, a truthful
   `hal_unavailable`/mapping/availability result is expected; do not test by
   bypassing CMS or writing database rows.

## 1. Identity and CPO Rules

- An app account is one `customers` row owned by exactly one CPO.
- Account uniqueness is `(cpo_id, normalized email)`, not email alone.
- The same person may register the same email and password under CPO A and CPO
  B. Those are separate accounts with separate customer IDs, profiles,
  passwords, wallets, challenges, and sessions.
- A customer cannot move an account between CPOs. They sign up separately in
  the other CPO app.
- `users` is reserved for Superadmin and CPO staff. The app never receives or
  authenticates a global administrative user ID.
- Every `/api/v1/app/...` request must carry the current
  `X-CPO-App-ID`, including signup, login, refresh, recovery, and protected
  calls.
- The app ID selects a CPO before authentication. It is routing metadata, not a
  secret and not authority. Protected calls additionally require a validated
  customer bearer token and the supplied app ID must match that customer's
  current CPO app ID.
- The backend can replace a CPO's dummy app ID with its live app ID. Treat the
  app ID as deploy-time app configuration, not customer state.

## 2. Base URL, Environment Selection, Headers, and API Explorer

The frontend uses one configured CMS API base for the selected environment.
Do not invent a second origin per endpoint, and do not put the CPO app ID into
the URL. The shared base stops at `/api/v1`; each route group appends its own
path.

| Environment | API origin (`API_ORIGIN`) | Shared API base (`API_BASE_URL`) | User App root (`USER_APP_ROOT`) | Credential root (`USER_APP_AUTH_ROOT`) |
| --- | --- | --- | --- | --- |
| Local backend on the same development machine | `http://127.0.0.1:8080` | `http://127.0.0.1:8080/api/v1` | `http://127.0.0.1:8080/api/v1/app` | `http://127.0.0.1:8080/api/v1/app/auth` |
| Current shared development deployment | `https://dev-evcmsnew.transev.site` | `https://dev-evcmsnew.transev.site/api/v1` | `https://dev-evcmsnew.transev.site/api/v1/app` | `https://dev-evcmsnew.transev.site/api/v1/app/auth` |
| Another approved deployment | `<configured-https-origin>` | `<configured-https-origin>/api/v1` | `<configured-https-origin>/api/v1/app` | `<configured-https-origin>/api/v1/app/auth` |

The repository does not define a separate production hostname. A frontend or
AI agent must receive that deployment origin through its environment
configuration; it must not guess one.

Frontend environment examples:

```dotenv
# local frontend configuration
VITE_EV_CMS_API_ORIGIN=http://127.0.0.1:8080

# shared development frontend configuration
VITE_EV_CMS_API_ORIGIN=https://dev-evcmsnew.transev.site
```

Store the origin without a trailing slash. `API_ORIGIN` is only the scheme,
host, and optional port; it must not contain a path, `/api/v1`, or a route-group
path. `API_BASE_URL` must contain `/api/v1` exactly once and must not contain
`/app/auth`, `/cpo`, or `/platform`.
The backend server listen address `0.0.0.0:8080` is not a browser base URL;
use `127.0.0.1`, `localhost`, or the explicitly approved host/IP that resolves
to the backend.

For an AI coding agent, the deterministic selection rule is:

1. Read the frontend environment's `VITE_EV_CMS_API_ORIGIN` (or the
   framework-equivalent public runtime variable).
2. If developing against the local backend and no override is supplied, use
   `http://127.0.0.1:8080`.
3. If using the shared development deployment, use
   `https://dev-evcmsnew.transev.site`.
4. If neither applies, ask for the approved API origin; never infer a URL from
   a database name, CPO app ID, frontend host, mockup, or old documentation.

The CPO app ID is a separate trusted frontend configuration value. The API
origin selects the CMS deployment; `X-CPO-App-ID` selects the CPO application
within that deployment. One white-label CPO build may therefore use the same
API base with its own app-ID value.

Route-group derivation for an AI agent or shared frontend client is:

```ts
const API_BASE_URL = `${API_ORIGIN.replace(/\/+$/, "")}/api/v1`;
const USER_APP_ROOT = `${API_BASE_URL}/app`;
const USER_APP_AUTH_ROOT = `${USER_APP_ROOT}/auth`;
const CPO_ROOT = `${API_BASE_URL}/cpo`;
const PLATFORM_ROOT = `${API_BASE_URL}/platform`;
```

`USER_APP_ROOT` owns current customer-facing app resources. Use it for `me`,
profile, hubs, chargers, pricing, favorites, wallet, and recharge endpoints;
for example, call `GET ${USER_APP_ROOT}/chargers`.

`USER_APP_AUTH_ROOT` owns credential and session operations only: signup,
login, refresh, password recovery/change, session list/revocation, and logout.
`CPO_ROOT` and `PLATFORM_ROOT` are administrative route groups and must not be
called by the customer app.

This is a route migration, not an alias arrangement. The former resource URLs
under `/api/v1/app/auth` (for example, `/api/v1/app/auth/chargers`) are no
longer registered. Update the frontend and backend together to the canonical
`/api/v1/app/...` resource URLs; do not retry a `404` by calling an undocumented
legacy path.

The shared-development hostname identifies a deployment, not a source checkout.
Use these new resource paths against it only after this source revision has
been deployed there. Until then, obtain that deployment's served
`/openapi.yaml` (when enabled) or deploy the matching backend and frontend
together; do not assume an unpublished local route migration is live.

Headers on every currently callable User App API request under
`USER_APP_ROOT` (including its `/auth` child):

```http
X-CPO-App-ID: <configured-current-cpo-app-id>
Accept: application/json
```

Add `Content-Type: application/json` when sending JSON. Add this header on
protected requests:

```http
Authorization: Bearer <access_token>
```

Do not send an access token to signup, login, OTP verification, refresh, or
forgot/reset-password endpoints. Refresh uses the refresh token in its JSON
body. Health and documentation URLs are not User App API calls and do not
require `X-CPO-App-ID`. The backend does not use authentication cookies, so
frontend requests do not need `credentials: "include"`.

If browser access is cross-origin, the deployment must set
`CORS_ALLOW_ALL=true`; the current permissive mode accepts requested headers,
including `Authorization` and `X-CPO-App-ID`. CORS is disabled when that setting
is false.

Health and API documentation use the same origin, without the User App API
prefix:

```text
GET {API_ORIGIN}/health/live
GET {API_ORIGIN}/health/ready
GET {API_ORIGIN}/docs/
GET {API_ORIGIN}/openapi.yaml
```

`/docs/` and `/openapi.yaml` require `API_DOCS_ENABLED=true`; they are not User
App business endpoints.

## 3. Canonical Error Envelope

Every handled error uses:

```json
{
  "error": {
    "code": "invalid_credentials",
    "message": "The supplied credentials are invalid."
  }
}
```

Branch on `error.code`, not the English message.

| HTTP | Code | Frontend action |
| --- | --- | --- |
| `400` | `invalid_request` | Fix malformed/unknown fields or oversized body. |
| `400` | `missing_cpo_app_id` | Treat as app configuration failure. |
| `401` | `invalid_credentials` | Show one generic email/password failure. |
| `401` | `invalid_challenge` | Discard that challenge; restart or resend only when allowed. |
| `401` | `unauthorized` | Attempt one refresh, then clear auth if refresh fails. |
| `401` | `invalid_refresh_token` | Clear tokens, session, and cached `me`; return to login. |
| `403` | `signup_unavailable` | App ID is unknown or its CPO is not active. |
| `403` | `cpo_app_id_mismatch` | Clear auth and report app/account configuration mismatch. |
| `409` | `customer_already_registered` | Offer login or recovery for this CPO. |
| `429` | `rate_limited` | Stop automatic retries and ask the user to wait. |
| `503` | `mail_unavailable` | Email authentication is unavailable; do not show false success. |
| `500` | `internal_error` | Show a retryable generic failure and retain safe user input. |

HTTP success only proves that the challenge and encrypted mail job committed;
it does not prove that SMTP delivery has already finished.

## 4. Shared Types

```ts
export type ApiError = {
  error: { code: string; message: string };
};

export type ChallengeResponse = {
  challenge_id: string;
  expires_at: string;            // UTC RFC 3339
  resend_available_at: string;   // UTC RFC 3339
};

export type CustomerTokenResponse = {
  access_token: string;
  access_token_expires_at: string;
  refresh_token: string;
  session_expires_at: string;
  token_type: "Bearer";
  customer_id: string;
  cpo_id: string;
  cpo_app_id: string;
};

export type CustomerMe = {
  user: {
    id: string;
    email: string;
    full_name: string;
    phone?: string;
    is_verified: boolean;
    last_login_at?: string;
  };
  customer: {
    id: string;
    status: "ACTIVE" | "BLOCKED";
    user_group_id?: string;
  };
  cpo: {
    id: string;
    business_name: string;
    app_id: string;
    app_id_mode: "DUMMY" | "LIVE";
  };
  wallet: {
    id: string;
    balance: string; // exact decimal; use a decimal/money library
    currency: string;
  };
};

export type UpdateCustomerProfileRequest = {
  full_name: string;
  phone?: string | null; // omit to preserve; null to clear
};

export type CustomerUser = CustomerMe["user"];

export type CustomerSession = {
  id: string;
  ip_address?: string;
  user_agent: string;
  created_at: string;
  last_seen_at: string;
  expires_at: string;
  is_current: boolean;
};

export type CustomerHubSummary = {
  id: string;
  name: string;
  address: string;
  latitude: number;
  longitude: number;
  open_24_hours: boolean;
  customer_visible: true;
  charger_count: number;
  is_favorite: boolean;
};

export type CustomerNetworkStatus =
  | "ACTIVE"
  | "INACTIVE"
  | "SUSPENDED"
  | "UNDERMAINTENANCE"
  | "DECOMMISSIONED";

export type CustomerConnector = {
  id: string;
  connector_number: number;
  connector_type: string;
  connector_total_capacity: number;
  status: CustomerNetworkStatus;
  availability: "UNKNOWN";
  can_charge: boolean;
  chargeability_reason: CustomerChargeabilityReason;
};

export type CustomerChargeabilityReason =
  | "AVAILABLE"
  | "NO_CHARGEABLE_CONNECTOR"
  | "CPO_NOT_ACTIVE"
  | "COMMERCIAL_ADMISSION_BLOCKED"
  | "HAL_UNAVAILABLE"
  | "CHARGER_NOT_AVAILABLE"
  | "CONNECTOR_NOT_AVAILABLE"
  | "CHARGER_OFFLINE"
  | "CHARGER_STATE_UNKNOWN"
  | "CHARGER_STALE"
  | "CONNECTOR_STATE_UNKNOWN"
  | "CONNECTOR_STALE"
  | "CONNECTOR_FAULTED"
  | "START_IN_PROGRESS"
  | "CONNECTOR_OCCUPIED"
  | "MAPPING_UNAVAILABLE"
  | "NO_ELIGIBLE_TARIFF"
  | "UNSUPPORTED_TARIFF_PRICING"
  | "HUB_GST_UNAVAILABLE"
  | "WALLET_MINIMUM_BALANCE_NOT_MET"
  | "INSUFFICIENT_WALLET_BALANCE";

export type CustomerCharger = {
  id: string;
  hub_id: string;
  charger_id: string; // six-character public ID
  charger_name?: string;
  vendor?: string;
  model?: string;
  max_power_kw: number;
  ocpp_version: string;
  status: CustomerNetworkStatus;
  charger_image_url?: string; // authenticated relative API path
  charger_type?: string;
  segment?: string;
  sub_segment?: string;
  charger_use_type?: string;
  parking?: string;
  hub_name?: string;
  hub_address?: string;
  hub_latitude?: number;
  hub_longitude?: number;
  twenty_four_seven_open_status: boolean;
  hub_open_24_hours?: boolean;
  distance_km?: number;
  average_rating?: number; // 1.00-5.00, rounded to at most two decimals; absent when no ratings
  rating_count: number; // session-owned overall-rating rows contributing to average_rating
  availability: "UNKNOWN";
  can_charge: boolean;
  chargeability_reason: CustomerChargeabilityReason;
  is_favorite: boolean;
  connectors: CustomerConnector[];
};

export type CustomerChargerList = {
  chargers: CustomerCharger[];
  next_before?: string;
  next_before_id?: string;
  next_cursor_value?: string;
  next_cursor_id?: string;
  has_more: boolean;
};

export type CustomerSessionRating = {
  id: string;
  session_id: string;
  overall_rating: 1 | 2 | 3 | 4 | 5;
  station_rating?: 1 | 2 | 3 | 4 | 5;
  charger_rating?: 1 | 2 | 3 | 4 | 5;
  reason?: string; // untrusted plain text, never HTML
  created_at: string;
  updated_at: string;
};

export type CustomerSessionRatingRequest = {
  overall_rating: 1 | 2 | 3 | 4 | 5;
  station_rating?: 1 | 2 | 3 | 4 | 5;
  charger_rating?: 1 | 2 | 3 | 4 | 5;
  reason?: string;
};

export type CustomerRatingHistoryItem = {
  rating: CustomerSessionRating;
  session: {
    id: string;
    state: string;
    started_at: string;
    completed_at?: string;
    consumed_wh?: number;
    total_kwh?: string;
    total_amount?: string;
    currency: string;
    settlement_status: string;
    charger: { id: string; charger_id: string; name?: string; hub?: { id: string; name: string; address?: string } };
    connector: { id: string; number: number; type: string };
    invoice: { state: "NOT_AVAILABLE" | "PENDING" | "READY" | "FAILED"; download_available?: boolean };
  };
};

export type CustomerRatingHistoryResponse = {
  ratings: CustomerRatingHistoryItem[];
  next_before?: string;
  next_before_id?: string;
  next_cursor_value?: string;
  next_cursor_id?: string;
  has_more: boolean;
};

export type CustomerChargeability = {
  as_of: string;
  chargers: Array<{
    charger_id: string;
    can_charge: boolean;
    chargeability_reason: CustomerChargeabilityReason;
    connectors: Array<{
      connector_id: string;
      connector_number: number;
      can_charge: boolean;
      chargeability_reason: CustomerChargeabilityReason;
    }>;
  }>;
};

export type CustomerChargerLocation = {
  charger_name: string;
  latitude: number;
  longitude: number;
};

export type CustomerChargerLocationList = {
  chargers: CustomerChargerLocation[];
  next_before?: string;
  next_before_id?: string;
  has_more: boolean;
};

export type CustomerWalletDetails = {
  id: string;
  balance: string; // actual ledger balance, exact decimal
  usable_balance: string; // max(balance - wallet_buffer_min_balance, 0)
  minimum_recharge_amount: string; // amount to reach wallet_min_balance; does not include buffer
  wallet_min_balance: number; // CPO whole-currency start threshold
  wallet_buffer_min_balance: number; // CPO whole-currency reservation buffer
  currency: string;
  updated_at: string;
};

export type CustomerWalletTransaction = {
  id: string;
  amount: string;
  transaction_type: "CREDIT" | "DEBIT";
  description: string;
  session_id?: string;
  status: "PENDING" | "COMPLETED" | "FAILED" | "REVERSED";
  created_at: string;
};

export type CustomerWalletTransactionList = {
  wallet: CustomerWalletDetails;
  transactions: CustomerWalletTransaction[];
  next_before?: string;
  next_before_id?: string;
  has_more: boolean;
};

export type CustomerVehicle = {
  id: string;
  vehicle_number: string;
  vehicle_type?: string;
  vehicle_make?: string;
  vehicle_model?: string;
  last_charged?: string;
  date_added: string;
  created_at: string;
  updated_at: string;
};

export type CreateCustomerVehicleRequest = {
  vehicle_number: string; // trimmed, 1–50 characters
  vehicle_type?: string | null; // trimmed; blank/null persist as absent metadata
  vehicle_make?: string | null;
  vehicle_model?: string | null;
};

export type UpdateCustomerVehicleRequest = Partial<CreateCustomerVehicleRequest>;

export type CustomerVehicleList = {
  vehicles: CustomerVehicle[];
  has_more: boolean;
  next_before?: string;
  next_before_id?: string;
};

export type CustomerRechargeOrder = {
  recharge_order_id: string;
  provider: "RAZORPAY";
  provider_order_id: string;
  amount: string;
  amount_minor: number;
  currency: "INR";
  provider_key_id?: string; // present when creating the checkout order
  status: "PAYMENT_PENDING" | "PAID";
  created_at: string;
};

export type CustomerRechargeVerifyRequest = {
  razorpay_order_id: string;
  razorpay_payment_id: string;
  razorpay_signature: string;
};

export type CustomerHub = CustomerHubSummary & {
  chargers: CustomerCharger[];
};

export type CustomerFavorites = {
  hubs: CustomerHubSummary[];
  chargers: CustomerCharger[];
  next_hub_before?: string;
  next_hub_before_id?: string;
  has_more_hubs: boolean;
  next_charger_before?: string;
  next_charger_before_id?: string;
  has_more_chargers: boolean;
};

export type CustomerPriceResponse = {
  status: "AVAILABLE" | "UNAVAILABLE";
  effective_at: string;
  currency?: string;
  price_per_unit?: string;
  tariff_type?: "fixed";
  price_type?: "sessions" | "time" | "energy";
  units?: "minutes" | "kwh";
  gst?: {
    sgst_rate: string;
    cgst_rate: string;
    igst_rate: string;
  };
  unavailable_reason?: "no_eligible_tariff" | "hub_gst_unavailable" | "unsupported_tariff_pricing";
};
```

For an `AVAILABLE` price, render `price_per_unit` only with its declared
`price_type` and `units`: `energy` is per `kwh`, `time` is per `minutes`, and
`sessions` is one fixed session amount with `units` omitted. `price_per_unit`
for energy is always the exact commercial price per kWh (meter values arrive in
Wh and are divided by 1000 server-side). Idle billing is not supported, so the
customer price contract intentionally has no idle-fee field. This does not
alter the separate customer-selected time-bounded-session cutoff workflow.

`me.user` is a compatibility presentation object. `me.user.id` always equals
`me.customer.id`; both are the CPO-local `customer_id`.

## 5. Endpoint Matrix

| Method and path | Bearer | Success | Purpose |
| --- | --- | --- | --- |
| `POST /auth/signup` | No | `202 ChallengeResponse` | Start verified signup. |
| `POST /auth/signup/verify` | No | `201 SignupResponse` | Create customer and wallet. |
| `POST /auth/signup/resend` | No | `202 ChallengeResponse` | Replace signup OTP challenge. |
| `POST /auth/login` | No | `202 ChallengeResponse` | Verify password and start mail OTP. |
| `POST /auth/login/verify` | No | `200 CustomerTokenResponse` | Create authenticated session. |
| `POST /auth/login/resend` | No | `202 ChallengeResponse` | Replace login OTP challenge. |
| `POST /auth/refresh` | No | `200 CustomerTokenResponse` | Rotate refresh and renew access. |
| `POST /auth/password/forgot` | No | `202 MessageResponse` | Enumeration-safe recovery start. |
| `POST /auth/password/reset/resend` | No | `202 ChallengeResponse` | Replace recovery ID/code pair. |
| `POST /auth/password/reset` | No | `200 MessageResponse` | Replace forgotten password. |
| `GET /me` | Yes | `200 CustomerMe` | Bootstrap authenticated app state. |
| `PATCH /profile` | Yes | `200 CustomerUser` | Update this account's name or phone. |
| `POST /vehicles` | Yes | `201 CustomerVehicle` | Create a vehicle owned by this customer. |
| `GET /vehicles` | Yes | `200 CustomerVehicleList` | List this customer's vehicles with search, filters, and cursor pagination. |
| `GET /vehicles/{vehicle_id}` | Yes | `200 CustomerVehicle` | Read one vehicle owned by this customer. |
| `PATCH /vehicles/{vehicle_id}` | Yes | `200 CustomerVehicle` | Partially update one owned vehicle. |
| `DELETE /vehicles/{vehicle_id}` | Yes | `204` | Hard-delete one owned vehicle. |
| `GET /hubs` | Yes | `200 CustomerHubList` | List published hubs in this CPO. |
| `GET /hubs/{hub_id}` | Yes | `200 CustomerHub` | Read one published hub and attached chargers. |
| `GET /chargers` | Yes | `200 CustomerChargerList` | Search/filter published chargers, including optional near-me results. |
| `GET /chargers/locations` | Yes | `200 CustomerChargerLocationList` | Same filters, but only charger name and map coordinates. |
| `GET /chargers/{charger_id}` | Yes | `200 CustomerCharger` | Read one attached charger by public ID. |
| `GET /chargers/{charger_id}/image` | Yes | `200 image/*` | Download one uploaded charger image by public ID. |
| `GET /favorites` | Yes | `200 CustomerFavorites` | List current published favorites. |
| `PUT /favorite-hubs/{hub_id}` | Yes | `204` | Idempotently save a published hub. |
| `DELETE /favorite-hubs/{hub_id}` | Yes | `204` | Idempotently remove a hub favorite. |
| `PUT /favorite-chargers/{charger_id}` | Yes | `204` | Idempotently save an attached published charger by its public `charger_id`, never its UUID `id`. |
| `DELETE /favorite-chargers/{charger_id}` | Yes | `204` | Idempotently remove a charger favorite by its public `charger_id`, never its UUID `id`. |
| `GET /hubs/{hub_id}/price` | Yes | `200 CustomerPriceResponse` | Resolve the current informational hub price. |
| `GET /chargers/{charger_id}/price` | Yes | `200 CustomerPriceResponse` | Resolve the current informational charger price. |
| `GET /wallet` | Yes | `200 CustomerWalletResponse` | Read current balance, usable balance, CPO minimum/buffer, and threshold recharge shortfall. |
| `GET /wallet/transactions` | Yes | `200 CustomerWalletTransactionList` | Read bounded ledger history with the same current wallet-policy projection. |
| `POST /wallet/recharge/orders` | Yes | `201 CustomerRechargeOrder` | Create an idempotent Razorpay checkout order; an expired CPO subscription returns `403 cpo_subscription_expired`. |
| `POST /wallet/recharge/verify` | Yes | `200 CustomerRechargeOrder` | Verify a captured Razorpay payment and credit the wallet once. |
| `POST /charging-sessions` | Yes | `202 ChargingStartResponse` | Admit only a fresh `AVAILABLE` connector for a non-expired CPO subscription, then persist a customer-owned start intent, commercial hold, and HAL command request; it is not an active session. |
| `GET /charging-start-intents/{start_intent_id}` | Yes | `200 ChargingStartResponse` | Poll owned start progress and its materialized `session_id` when actual charging begins. |
| `GET /charging-sessions` | Yes | `200 ChargingSessionHistoryResponse` | List this customer's actual materialized sessions with bounded history-card data. |
| `GET /charging-sessions/{session_id}` | Yes | `200 ChargingSessionResponse` | Read owned durable active/completed session, exact projected meter, connection, connector, and freshness fields. |
| `GET /charging-sessions/{session_id}/rating` | Yes | `200 CustomerSessionRating` | Read this customer's existing session-owned feedback; an owned session without feedback returns `404 rating_not_found`. |
| `PUT /charging-sessions/{session_id}/rating` | Yes | `201/200 CustomerSessionRating` | Create or replace one rating only when the owned durable session state is `COMPLETED`; `409 session_not_rateable` means it is still incomplete or reconciling. |
| `GET /charging-session-ratings` | Yes | `200 CustomerRatingHistoryResponse` | List only this customer's session-owned ratings, each paired with durable session, charger, hub, and connector context. |
| `GET /charging-sessions/{session_id}/invoice` | Yes | `200 application/pdf` | Download the immutable invoice for this owned financially-final session. Treat `409 invoice_not_eligible`, `invoice_pending`, and `invoice_unavailable` as distinct UI states. |
| `POST /charging-sessions/{session_id}/stop` | Yes | `202` | Persist/request an owned stop; actual charger completion remains asynchronous. |
| `GET /operations/events` | Yes | `200 OperationalEventPage` | Recover retained, scoped charging/availability invalidations. |
| `GET /operations/realtime/stream` | Yes | `200 text/event-stream` | One long-lived authenticated SSE invalidation stream for the app shell. |
| `GET /operations/live-sessions` | Yes | `200 text/event-stream` | Primary full-state stream for this customer's complete current live-session collection. |
| `GET /operations/live-sessions/snapshot` | Yes | `200 CustomerLiveChargingSessionListResponse` | JSON read/recovery surface with the same complete live-session projection. |
| `GET /operations/live-sessions/realtime/stream` | Yes | `200 text/event-stream` | Deprecated alias of the primary live-session stream. |
| `GET /operations/charger-availability?charger_id={public_id}` | Yes | `200 text/event-stream` | Full-state stream for one customer-visible charger's current connector availability. |
| `GET /operations/charger-chargeability?charger_ids={public_id}[,...]` | Yes | `200 CustomerChargeability` | Compact current default/AUTO-start decision for 1–100 public charger IDs. |
| `GET /operations/charger-chargeability/stream?charger_ids={public_id}[,...]` | Yes | `200 text/event-stream` | One batch full-replacement chargeability stream for 1–100 public charger IDs. |
| `GET /auth/sessions` | Yes | `200 SessionList` | List this account's active sessions. |
| `DELETE /auth/sessions/{session_id}` | Yes | `204` | Revoke one owned session. |
| `POST /auth/logout` | Yes | `204` | Revoke current session. |
| `POST /auth/logout-all` | Yes | `204` | Revoke all sessions for this CPO account. |
| `POST /auth/password/change` | Yes | `200 MessageResponse` | Change password and revoke all sessions. |

Every listed path is relative to `USER_APP_ROOT` (`/api/v1/app`). Only rows
whose path starts with `/auth` use `USER_APP_AUTH_ROOT`.

### 5.0.1 Session-owned feedback

Customer ratings belong to one completed charging session, not directly to a
charger, hub, or CPO. Send only `overall_rating` (required 1–5), optional
`station_rating`/`charger_rating` (each 1–5), and optional plain-text `reason`
(maximum 1000 characters) to the session-rating PUT path. Do not send tenant,
customer, charger, hub, or session identity in JSON. A repeated equivalent PUT
returns the same resource rather than creating feedback history. Omitted
optional fields replace and clear prior optional values. Escape `reason` as
text in every renderer.

### 5.1 Published Network Discovery

The discovery endpoints are read-only and use the same customer auth plus
matching app-ID header as `/me`. The backend derives CPO and customer scope
from the validated session. The frontend must never send a customer ID or CPO
ID to select ownership.

`GET /hubs` uses bounded keyset pagination. Preserve both `next_before` and
`next_before_id` together; discard them when `q` changes. A `customer_visible`
hub is explicitly published by a CPO ADMIN. Chargers also have a separate
`customer_visibility` publication gate controlled by CPO ADMIN. Unpublished
hubs, unpublished chargers, independent chargers, and cross-CPO resources are
not returned.

The DB-backed `status` on chargers and connectors is the CPO's static CMS
administrative lifecycle (`ACTIVE`, `INACTIVE`, `SUSPENDED`,
`UNDERMAINTENANCE`, or `DECOMMISSIONED`). It is not a live OCPP/HAL state.
`connector_total_capacity` is the connector capacity value; the obsolete
`max_current` and `max_voltage` fields are not returned.

`CustomerHubSummary.open_24_hours` is the hub's opening-hours flag.
`CustomerCharger.twenty_four_seven_open_status` is the charger's own opening
flag, while `CustomerCharger.hub_open_24_hours` is the attached hub's flag.
They are distinct fields and may have different values. The `open_24_hours`
charger-list query filter applies to the hub field.

`GET /chargers/locations` accepts the same discovery filters, including
`min_average_rating`, `max_average_rating`, and `has_ratings`; it does not add
rating fields to a marker. It applies the same published-hub and current-CPO
scope, pagination, ordering, and validation. Each `chargers` item has exactly
`charger_name`, `latitude`, and `longitude`; the coordinates are from the
attached hub because chargers do not have independent coordinate fields. Do
not infer live availability, a charger ID, a hub ID, or any other inventory
detail from this compact map response.

Every full charger response—charger list, hub detail, single charger detail,
and favorite charger list—overlays the committed CMS HAL projection in one
batch capability read. It never contacts HAL synchronously. The compact map
response deliberately remains only name and coordinates. Treat `STALE`,
`OFFLINE`, and unknown parent connection as unavailable; static CMS
inactive/suspended/maintenance/decommissioned charger or connector status also
means unavailable even if retained runtime evidence says otherwise. Use the
detail or charging-session REST response as recovery truth rather than
inferring state from the CMS administrative `status`.

The safe projection includes display-safe charger metadata (`charger_name`,
`charger_type`, `segment`, `sub_segment`, `charger_use_type`, and `parking`).
It omits OCPP identity, serial number, last-seen timestamps, charger-host
contact details, connection URLs, sanctioned load, CPO notes, and audit data.
Favorite flags are present in the same safe projection used by the favorite
list.

When present, `charger_image_url` is a relative path such as
`/api/v1/app/chargers/a1b2c3/image`; it is not the storage path. The image
route requires the normal Bearer and `X-CPO-App-ID` headers, so a browser
`<img>` tag cannot call it directly. Fetch it as a blob with the app's normal
authenticated client, then use a temporary object URL:

```ts
const response = await fetch(`${origin}${charger.charger_image_url}`, {
  headers: {
    Authorization: `Bearer ${accessToken}`,
    "X-CPO-App-ID": cpoAppID,
  },
});
if (!response.ok) throw new Error("charger image unavailable");
const imageURL = URL.createObjectURL(await response.blob());
```

`404 charger_image_not_found` means the published charger has no safe uploaded
image (or its stored file is unavailable). The API only serves JPEG, PNG, GIF,
and WebP content from the existing upload directory.

Favorite mutations are now callable. `PUT` is idempotent and accepts no body;
`DELETE` is idempotent and returns `204` when the favorite is absent. For
`/favorite-chargers/{charger_id}`, pass `CustomerCharger.charger_id`: it is the
six-character lowercase public ID. Never pass `CustomerCharger.id`, which is
the internal UUID. A hub or charger must be published and in the current CPO
when it is added. If a CPO later unpublishes the resource, `GET /favorites`
omits it while the durable favorite may remain until the customer removes it.
This preserves the saved intent without leaking unpublished inventory.

`GET /favorites` uses independent bounded cursors for hubs and chargers:
preserve each `next_*` pair together and send it back as the corresponding
`hub_before`/`hub_before_id` or `charger_before`/`charger_before_id` pair.

`GET /hubs` accepts `q`, `limit`, `before`, and `before_id`. `q` is a
case-insensitive name/address search with a maximum of 255 characters. The
default page size is 25 and the maximum is 100; cursor timestamp and ID must
always be sent as a pair.

`GET /chargers` accepts the following query parameters. All ordinary list
queries default to `limit=25` and reject a limit above 100.

| Parameter | Meaning and validation |
| --- | --- |
| `q` | Case-insensitive public charger ID, vendor, model, hub name, or hub address search; maximum 255 characters. |
| `connector_type` | Case-insensitive connector-type match; maximum 50 characters. |
| `min_power_kw`, `max_power_kw` | Non-negative numbers; minimum cannot exceed maximum. |
| `open_24_hours` | Boolean hub opening-hours filter. |
| `before`, `before_id` | Ordinary descending `(created_at, id)` keyset cursor; both are required together. |
| `lat`, `lng` | Customer location for a near-me query; both are required together (`-90..90`, `-180..180`). |
| `radius_km` | Only valid with `lat` and `lng`; greater than 0 and at most 100; defaults to 10. |
| `min_average_rating`, `max_average_rating` | Inclusive canonical overall-rating bounds, each `1..5`; a charger with no session-owned ratings does not match either bound. The minimum cannot exceed the maximum. |
| `has_ratings` | `true` selects `rating_count > 0`; `false` selects only `rating_count = 0`. Do not combine `false` with an average-rating bound. |
| `sort_by` | `created_at` (legacy default), `average_rating`, or `rating_count`. A rating sort defaults to descending order. |
| `sort_order` | `asc` or `desc`. |
| `cursor_value`, `cursor_id` | Required together only for `average_rating` or `rating_count` traversal. Preserve the original sort and every filter. `cursor_id` is the deterministic charger UUID tie-breaker. Average values are finite 1–5 decimals or literal `null` for the final unrated segment; counts are non-negative integers. |

Near-me results are ordered by calculated distance and are intentionally
bounded without a continuation cursor (`has_more` is false and no `next_*`
cursor is returned). A location query cannot include `before`/`before_id`.
Rating filters may narrow a near-me result, but an explicit rating `sort_by`
with `lat`/`lng` is rejected because distance remains the ordering authority.
For non-geographic average ordering, unrated chargers are always `NULLS LAST`,
including ascending order. Never reproduce this order with client-side sorting
or offset pagination; send the returned keyset cursor unchanged.
All results remain limited to attached chargers whose own publication gate and
hub publication gate are both true in the authenticated CPO. Stored CMS status is not live availability, but it is a
customer-safety gate: full response availability combines it with committed
HAL evidence. Compact map markers intentionally expose no availability.

### 5.2 Wallet Reads

`GET /wallet` returns the authenticated customer’s CPO-local wallet with an
exact two-decimal balance string, currency, durable wallet update time, and the
current CPO charging-admission policy. `usable_balance` is
`max(balance - wallet_buffer_min_balance, 0)`. It is a display/recharge aid,
not a guarantee that a new start will succeed: `balance` must separately be at
least `wallet_min_balance`. When it is below that threshold,
`minimum_recharge_amount` is exactly `wallet_min_balance - balance`; it is zero
when the threshold is already met and never adds the buffer. For example,
balance `499`, minimum `500`, buffer `20` returns usable `479` and minimum
recharge `1`; at balance `500`, usable is `480` and minimum recharge is `0`.
`GET /wallet/transactions` returns the same current wallet-policy projection
plus only that wallet’s transactions in
descending `(created_at, id)` keyset order. It accepts `limit` (default 25,
maximum 100) plus the paired `before` and `before_id` cursor. Preserve
`next_before` and `next_before_id` together when fetching the next page. The
response does not expose internal idempotency keys, recharge-order IDs, or
provider credentials.

`CustomerWalletTransaction.session_id` is nullable. A completed wallet `DEBIT`
with a non-null `session_id` may be a charging settlement debit and can offer
“View charging session” via `GET /charging-sessions/{session_id}`. Use that
persisted relation, never the English `description`, to form the link. The
session-detail `financial` object is the reverse relation only when its
payment, debit, CPO, and session IDs all agree.

Wallet recharge is implemented through the two Razorpay routes below. A
successful verified recharge appears as a completed `CREDIT` ledger entry.
Charging completion can settle an implemented session through the linked wallet
ledger and session detail. Refund execution, charging bills/invoices,
payment-provider history, webhook ingestion, settlement reconciliation, and
general transaction history beyond this wallet ledger are not implemented.

`POST /wallet/recharge/orders` requires an `Idempotency-Key` header (1–120
characters; CR, LF, and NUL are rejected) and a body such as `{"amount":"500.00"}`.
`amount` is a positive INR decimal with at most two decimal places. Reuse the
same key only for the same amount. The response supplies the public Razorpay
`provider_key_id`, `provider_order_id`, `amount_minor`, and `currency` for a
checkout SDK while the order is `PAYMENT_PENDING`; an idempotent replay of an
already `PAID` order can omit `provider_key_id`. The frontend must never
receive or store the CPO key secret.

If the CPO subscription is explicitly `EXPIRED`, or its recorded current
period has elapsed, creating a new recharge order returns
`403 cpo_subscription_expired`. Render a commercial-unavailable state and do
not retry automatically. Continue `/wallet/recharge/verify` for an order
created before expiry so a captured payment is credited instead of stranded.

After checkout succeeds, send the provider-returned order ID, payment ID, and
signature to `POST /wallet/recharge/verify`. The backend verifies the signature,
fetches the payment through Razorpay, requires captured status and exact order
amount/currency matches, then atomically credits the wallet. Do not treat an
authorized-but-not-captured response as funded. Repeating a successful verify
with the same payment ID is safe; a different payment ID for an already paid
order returns `409 recharge_already_completed`.

Treat `400 invalid_idempotency_key`, `400 invalid_amount`,
`400 invalid_payment_signature`, `404 recharge_order_not_found`, and the
`409` payment/idempotency errors as user- or checkout-flow errors rather than
generic retry candidates. If order creation returns
`502 payment_provider_unavailable`, retry creation only after recovery and
with a **new** idempotency key: the failed key is durably terminal. If
verification returns that `502`, retry `/wallet/recharge/verify` with the same
provider-returned IDs and signature. `503 payment_provider_not_configured`
means this CPO cannot currently offer wallet recharge.

### 5.3 Informational Price Display

The price routes are authenticated, CPO-scoped reads. The server chooses the
tariff at `effective_at`; the frontend must not reconstruct precedence from CPO
tariff rows. Scope precedence for a charger read is:

1. matching UserGroup tariff;
2. generic charger tariff;
3. generic hub tariff.

In the current backend schema, “UserGroup tariff” is the tariff whose sole
`user_group_id` target matches the authenticated customer's existing group
assignment. Every tariff has exactly one target, so no composite row combines a
group target with a charger or hub target. A customer without a group uses only charger
then hub tariffs. Within the winning exact target, the server chooses the
deepest bounded `[start_date,end_date)` override matching the instant, else the
latest started open-ended fallback, else the unbounded root. A UserGroup root
still outranks a Charger or Hub override. A hub-price read has no charger
context: it resolves a matching UserGroup tariff, then the hub tariff. Start
admission uses this exact same selector before it freezes its tariff/tax
snapshot. These tariff dates are commercial applicability only and do not
configure the separate customer-selected session-duration cutoff.
`AVAILABLE` includes exact
decimal strings for currency, energy price, idle fee, and GST when referenced;
`UNAVAILABLE` is a valid `200` response with `unavailable_reason` and never a
zero-price fallback. The response is informational and is not a charging or
payment commitment. HAL is not called.

### 5.4 Charging lifecycle, history, and receipt detail

`POST /charging-sessions` accepts `{"charger_id":"a1b2c3","connector_id":"uuid"}`
or an optional execution limit, for example:

```json
{"charger_id":"a1b2c3","connector_id":"uuid","limit":{"type":"MONEY","amount":"250.00"}}
```

`ENERGY` uses `energy_kwh` (up to three decimals), `TIME` uses whole
`duration_minutes`, and `MONEY` uses a two-decimal tariff-currency `amount`.
Exactly one matching value is required. Customer execution intent never alters
the tariff or has to match its billing dimension: all ENERGY, TIME, and MONEY
selections are valid for energy, time, and fixed-session tariffs. A fixed
session tariff treats MONEY as an admission ceiling only, because it has no
continuous physical amount threshold. The response carries the durable
customer `type`/requested value and two independent effective bounds:
`energy_limit_wh` with `energy_limit_source`, and
`max_duration_seconds` with `duration_limit_source`. Source is one of
`CUSTOMER_ENERGY`, `CUSTOMER_TIME`, `CUSTOMER_MONEY`, `WALLET`, or `NONE`.
Zero means that enforcement dimension is absent.

| Customer limit | Energy tariff | Time tariff | Session tariff |
| --- | --- | --- | --- |
| AUTO | wallet Wh | wallet duration | fixed-charge admission only |
| ENERGY | customer Wh (tighter than wallet Wh) | customer Wh + wallet duration | customer Wh |
| TIME | wallet Wh + customer duration | customer duration (tighter than wallet duration) | customer duration |
| MONEY | customer-money Wh | customer-money duration | fixed-charge admission only |

When two bounds exist in one dimension CMS sends the tighter one and records
the truthful source. The table is an execution-boundary matrix, not a billing
conversion table: the final amount always follows the selected frozen tariff.

CMS independently derives wallet safety in the tariff billing dimension only:
energy tariff to Wh, time tariff to duration, and session tariff to its fixed
admission charge. It never estimates energy from time or vice versa using
charger power. A cross-dimensional customer limit therefore produces both
constraints when the wallet has a finite metered bound (for example, customer
ENERGY plus wallet duration on a time tariff). CMS holds the known metered
charge plus the CPO wallet buffer exactly once. The buffer deliberately covers
bounded MeterValues/RemoteStop interval overshoot; it is not a bill cap and a
MONEY selection is not an exact final-settlement guarantee. Final billing still
uses actual energy/time and the frozen tariff and tax snapshots.

The endpoint returns `202 ChargingStartResponse`. For a **new** start, the CMS first
requires its committed connector live projection to be `availability=AVAILABLE`
and `freshness=FRESH`, then validates the authenticated customer, active CPO,
published active charger/connector, tariff, wallet, and one pending intent per
connector. It first requires exact charger/connector mapping synchronization;
`503 charger_mapping_unavailable` means this prerequisite failed before any
customer start intent or hold was created. It then freezes tariff/tax, holds
the durable hold, derives the selected or wallet-backed effective limit, and
requests HAL delivery through the existing command. The response status may be `REQUESTED`,
`ACCEPTED_FOR_DELIVERY`, `PROTOCOL_ACKNOWLEDGED`, `ACTUALLY_STARTED`,
`REJECTED`, `EXPIRED`, or `RECONCILIATION_REQUIRED`. Treat all but
`ACTUALLY_STARTED` as start-progress, not a charging session.

For a new start, an explicitly expired CPO subscription or an elapsed current
subscription period returns `403 cpo_subscription_expired`; disable the Start
control and present a provider-subscription-unavailable state. Existing active
start-intent replay remains readable, and this restriction never blocks
`POST /charging-sessions/{session_id}/stop` for an already active session.

`RECONCILIATION_REQUIRED` means the original HAL request was invoked but its
delivery outcome is unknown; keep polling that same intent and do not issue a
replacement request. If HAL's exact command lookup later proves the command is
absent, CMS releases the unspent hold and moves the intent to `REJECTED` (or
`EXPIRED` after command expiry). That terminal intent no longer blocks the
connector, so a later Start creates a fresh intent and credential. The appv1
credential is never persisted or replayed by CMS.

Only enable the normal Start button when the charger detail reports the chosen
connector as `AVAILABLE` and `FRESH`; the backend remains authoritative because
the state can change between the detail read and the request. On
`409 connector_not_available`, do not auto-retry or create a new request
identity: refetch `GET /chargers/{charger_id}` and render the returned live
state. Reusing the same start request for an active intent owned by the same
customer returns that existing intent even when the live projection has since
changed; another customer receives the same generic `409` without owner
details. Existing SSE/replay behavior is unchanged and remains only an
invalidation hint.

Poll `GET /charging-start-intents/{start_intent_id}` for the same progress and
the nullable materialized `session_id`. Only charger-originated
`transaction.started` evidence creates that session. Then use
`GET /charging-sessions/{session_id}` as the authoritative snapshot: `state`
(`START_PENDING`, `ACTIVE`, `STOP_PENDING`, `COMPLETED`, or `FAILED`), start
progress, nullable exact latest/consumed Wh, meter observation/freshness,
connection state/time, connector OCPP status/time/freshness, stop progress, and
completion time. Values are committed actual evidence; never interpolate power,
current, voltage, SOC, or meter data.

Do not leave the charging screen indefinitely in an optimistic "starting"
state. `ACCEPTED_FOR_DELIVERY` and `PROTOCOL_ACKNOWLEDGED` mean delivery or
protocol acknowledgement, not charging. If the same intent becomes
`RECONCILIATION_REQUIRED`, show that CMS is confirming charger truth and keep
polling it; do not submit another start. Only `ACTUALLY_STARTED` with a
`session_id` transitions to the active-session screen. `REJECTED` and
`EXPIRED` are terminal and require a fresh customer action.

`POST /charging-sessions/{session_id}/stop` accepts optional 200-character
`reason` and returns `202` after durable stop request creation. It means
STOPPING/requested, not completion. `transaction.completed` is the only
completion/settlement evidence. The HAL enforces the CMS-derived energy and
time limits using actual meter/start facts; it does not receive wallet logic.
Handle `503 hal_unavailable` or `charger_mapping_unavailable`, `409` resource/session conflicts, and
`cpo_not_active` as explicit workflow state, rather than retrying with a new
start identity.

`GET /charging-sessions` is the history resource, not a start-intent list. It
returns only sessions materialized from charger-originated start evidence for
the current CPO-local customer; failed, rejected, expired, or merely delivered
start intents never appear. It is ordered `started_at DESC, id DESC` and uses
the same paired `before`/`before_id` cursor convention as wallet history:
default `limit=25`, maximum `100`, and both cursor fields are required together.
On `has_more=true`, send both `next_before` and `next_before_id` unchanged.

Each history card also exposes optional `initial_soc_percent`,
`final_soc_percent`, and `soc_observed_at` when charger-provided OCPP SoC was
observed. `final_soc_percent` means the last observed charger value, not a
guaranteed stop-time reading. A missing field is unknown—never render it as
`0%` or estimate it from consumed energy. Each history card already contains the CMS session UUID, state, start/end
times when known, committed consumed Wh, final `total_kwh` and `total_amount`
only after `COMPLETED`, currency, settlement status, public charger ID/name,
optional hub identity/name/address, and connector ID/number/type. Active and
stop-pending rows deliberately omit final totals rather than presenting stored
zeroes as a final bill. This is a bounded database read with charger, hub, and
connector data preloaded; the frontend should not make per-card inventory calls.

Completed-session detail and history may include an additive `stop` object:
`requested_initiator`, `requested_reason`, and `ocpp_reason`. The first two
describe an actual CMS/HAL stop request when one existed; `ocpp_reason` is the
charger-reported OCPP `StopTransaction.reason`. For example, an energy-limit
request can have `requested_reason="energy_limit_reached"` and
`ocpp_reason="Remote"`; `Remote` describes the protocol outcome, not the
business reason. Missing requested fields are valid for spontaneous
charger-originated stops. Retain existing `stop_reason` handling as a legacy
compatibility field; do not infer missing stop provenance or turn these codes
into user-facing prose in the client without product-owned presentation rules.

`GET /charging-sessions/{session_id}` remains the canonical active and
historical detail route. In addition to its existing live projection fields, it
returns `started_at`, meter start/final meter values, final totals when
completed, currency, settlement status, optional stop reason, safe charger/
hub/connector presentation data, and frozen `pricing`/`tax` snapshots. The

Session feedback is a separate private resource, not an additive session-detail
field. First call `GET /charging-sessions/{session_id}/rating`; show the
no-rating state only for `404 rating_not_found`, while any other `404` means the
session is unavailable to this customer. Submit a full replacement through
`PUT /charging-sessions/{session_id}/rating` with required `overall_rating`
and optional `station_rating`, `charger_rating`, and `reason`. Scores are
integers 1-5, review text is at most 1,000 Unicode characters and must be
rendered as text, and omitted optional fields clear prior values. Enable the
control only for a detail projection whose durable `state` is `COMPLETED`, but
still handle `409 session_not_rateable` as authoritative because state can
change before submission. The app never sends customer, CPO, charger, hub, or
session identity in the body; it does not offer delete, direct station/charger
review, aggregate, or public review UI.

### 5.4.1 Rating and review history

`GET /charging-session-ratings` is the authenticated customer's private,
durable review-history collection. It returns only ratings with a non-null
`session_id` whose joined session belongs to the same authenticated customer
and CPO. It never calls HAL and does not require the charger or hub to remain
customer-visible, so it is the correct source for a "My reviews" screen.

Each item is `{ rating, session }`. `rating` is the existing
`CustomerSessionRating` shape (`id`, `session_id`, overall/optional dimension
scores, optional plain-text `reason`, `created_at`, `updated_at`). `session`
uses the safe history shape: durable state and times, persisted energy/totals
when final, currency, settlement status, plus the materialized charger/public
charger ID/name, optional hub, and connector ID/number/type. Do not fetch one
session per row, make a live request, or reconstruct a session from charger
discovery state.

The collection accepts `limit` (default 25, maximum 100), inclusive
`min_overall_rating`/`max_overall_rating` (1 through 5), `has_review`, public
six-character `charger_id`, hub UUID `hub_id`, `sort_by`, and `sort_order`.
`has_review=true` means nonblank persisted review text; `false` means absent or
historically blank text. Supported sort fields are `created_at` (default),
`updated_at`, `overall_rating`, and `session_start_time`.

For `created_at`, continue with `next_before` and `next_before_id`. For every
other sort, continue with `next_cursor_value` and `next_cursor_id`. The client
must retain its filters and sorting unchanged while continuing a page, never
mix the two cursor styles, and never use offsets. A `403`/`401` means the
authentication/app-ID context is invalid; an empty `ratings` array is a valid
no-history state, not an error.

Generic cursor values remain sort-specific: `overall_rating` is an integer
from 1 through 5, while `updated_at` and `session_start_time` are RFC3339
timestamps. These history sort values are non-null; use the two exact values
returned by the previous response rather than converting them locally.

Keep the query and its continuation as one immutable client value. A filter,
sort, or CPO-app change discards the current rows and both cursor pairs; it
never appends a new query's first page to an old query's rows. For example, an
updated-time view continues only with its generic pair:

```text
GET /api/v1/app/charging-session-ratings?has_review=true&sort_by=updated_at&sort_order=desc&cursor_value=2026-09-22T10%3A15%3A00Z&cursor_id=3e1c...
```

The default newest-first view instead uses only its legacy pair:

```text
GET /api/v1/app/charging-session-ratings?min_overall_rating=4&before=2026-09-22T10%3A15%3A00Z&before_id=3e1c...
```

Do not manufacture either cursor from a visible timestamp or rating. Use the
two values returned by the immediately preceding page exactly as strings. A
missing `next_*` pair with `has_more=false` is the end of that immutable query.

The screen has four distinct states: initial loading, a valid empty history,
loaded rows, and a continuation failure. On `400`, preserve the last valid
rows but reset an invalid local filter to its documented range; on `401`, use
the normal one-at-a-time refresh flow; on `403`, remove the private screen
after re-bootstrap rather than treating it as an empty history; and on `500`
or a network failure, retain already loaded rows with a retry control that
repeats the same request. Do not retry a rating write automatically: a user
may have changed the replacement values before a delayed retry is sent.

For a feedback form, `PUT` is a complete replacement, not a patch. Send only
the fields the user currently chose, for example:

```json
{
  "overall_rating": 5,
  "station_rating": 4,
  "reason": "Easy to find and use."
}
```

Omitting `station_rating`, `charger_rating`, or `reason` clears an existing
value. Reject a client-side score outside 1 through 5 or review text over
1,000 Unicode characters before sending, but still render server `400` as the
authoritative validation outcome. On `200` or `201`, replace the detail/form
rating with the returned resource and re-fetch any visible charger list whose
aggregate may have changed.

Its additive `invoice` object is customer-safe: it contains artifact readiness,
number, timestamps, and `download_available`, but never email-delivery state.
When it is `READY`, download with
`GET /charging-sessions/{session_id}/invoice`; do not construct an invoice-ID
URL. `invoice_not_eligible` means the session has not reached both `COMPLETED`
and `SETTLED`; `invoice_pending` means the downstream artifact worker has not
finished; `invoice_unavailable` is a terminal integrity state for operator
recovery. The app cannot request an email resend.
price fields describe the tariff captured for this session; never replace them
with the current hub or charger price. A completed historical detail still
works when the charger has no current runtime row: current connection and
connector fields can be `UNKNOWN`, while durable session/receipt data remains
available. When settlement is consistently linked, `financial` contains only
the payment ID, wallet debit ID, amount, currency, method, and status.

### 5.5 Operational Event Recovery and Full-State SSE

SSE is one ordinary HTTP `GET` whose response stays open. The server writes
`text/event-stream` frames over time instead of completing a JSON response, so
browser DevTools correctly shows the request as **Pending** while it is healthy.
It is not a WebSocket, not a polling loop, and not a second source of charger
or billing truth.

`GET /operations/events` and `GET /operations/realtime/stream` remain the
legacy/general retained-event feed. Use them only where the app shell needs
generic durable invalidation/replay behavior. They are not the state contract
for the two dedicated operational views below.

For that legacy feed, use one stream owned by the authenticated app shell—not
one per screen, card, charger, or component:

1. Bootstrap durable REST state (`/me`, discovery, active/detail/history as
   needed) and restore the last processed event ID from durable client storage.
2. Call `GET /operations/events?after_id=<last-id>&limit=100` until caught up;
   events are increasing numeric IDs and may be redelivered.
3. Open exactly one `GET /operations/realtime/stream` with `Authorization` and
   `X-CPO-App-ID`. Use `fetch()` plus `ReadableStream`; native `EventSource`
   cannot attach those required headers.
4. For each complete SSE frame, deduplicate its numeric `id`, persist it only
   after handling, and use the event as an invalidation hint. Do not increment
   meters locally, calculate a bill, or infer availability from its data.
5. Refetch the authoritative REST resource: for
   `resource_type=CHARGING_SESSION`, `resource_id` is the actual materialized
   CMS session UUID and is valid in `GET /charging-sessions/{resource_id}`.
   `charging.meter_changed`, `charging.telemetry_changed`, and
   `charging.session_changed` use this relation. Detail returns optional
   `soc_percent` and `soc_observed_at` plus independent `soc_freshness`; never
   treat fresh energy as fresh SoC.
   Refresh the appropriate charger detail/list after safe charger/connector
   availability events.
6. On network close, token refresh, tab resume, or cursor-expiry recovery,
   reconnect with the last handled ID. The query `after_id` wins when supplied;
   otherwise the server accepts `Last-Event-ID`. On `409 realtime_cursor_expired`,
   discard the old cursor, refresh REST snapshots, then start from the current
   retained range.

The stream uses `Cache-Control: no-cache, no-store`, `Connection: keep-alive`,
and `X-Accel-Buffering: no`; it sends comment heartbeats and revalidates the
customer bearer session at each heartbeat. A revoked, expired, CPO-mismatched,
or app-ID-mismatched session is closed. Both REST replay and SSE include only
customer-specific charging events plus safe CPO-wide charger/connector
availability events.

#### Current live sessions: replace the whole collection

Open `GET /operations/live-sessions` using authenticated `fetch()` streaming
with `Authorization` and `X-CPO-App-ID`; native `EventSource` cannot send those
headers. The first frame is `event: snapshot`. Later frames are
`event: live_sessions`. Every frame's data is a complete
`CustomerLiveChargingSessionListResponse`:

```ts
type CustomerLiveChargingSessionListResponse = {
  sessions: ChargingSessionResponse[];
  as_of: string;
};
```

Apply it directly: `state.liveSessions = frame.data.sessions`. Do not merge
meter patches, replay the operational-event log, or refetch per-session REST.
The collection can validly contain zero, one, or multiple concurrent sessions
owned by the same customer. It contains only materialized `ACTIVE`,
`STOP_PENDING`, and still-open `RECONCILIATION_REQUIRED` sessions; completed
sessions disappear from the next frame. Each unfinished session's
`projected_amount` is calculated by CMS from its immutable tariff/tax snapshots
using the frame-wide `as_of`; it is not final `total_amount`.

Every session `charger` comes from the persisted materialized session charger.
For a historical read where that direct relation was not preloaded, CMS may use
only the matching same-CPO persisted connector-to-charger relation for the
same charger key. A valid session must therefore return its actual charger UUID,
public `charger_id`, and name consistently in detail/history, the JSON live
snapshot, and both live-session SSE frame types. The client must not treat a
blank charger object as an alternate charger state.

Reconnect without a historical cursor: every new connection begins with the
current full snapshot. The server also reprojections on heartbeats so meter,
connection, and connector freshness can age, and time-priced projected amounts
can advance even when no new HAL fact arrives. The matching JSON read is
`GET /operations/live-sessions/snapshot`. The `/realtime/stream` alias is
deprecated and has exactly the same frames.

#### Customer chargeability: render the server decision, never reconstruct it

Every full `CustomerCharger` (charger list, detail, hub detail, favorites, and
selected-charger SSE) includes `can_charge` and `chargeability_reason` on the
charger and each connector. Connector `can_charge` is the actual answer.
Charger `can_charge` is true when any connector is true; a fully blocked
charger reports `NO_CHARGEABLE_CONNECTOR` even when connector reasons differ.

The same full projections include customer-visible session-feedback summary
fields. `average_rating` is the rounded (at most two decimal places) arithmetic
mean of mandatory `overall_rating` across this charger's session-owned ratings
within the current CPO; `rating_count` is the number of those rows. When the
count is zero, `average_rating` is absent and `rating_count` is `0`. Do not
substitute `charger_rating` or `station_rating`, and do not combine their
optional dimensions with `overall_rating`. A later session-rating PUT replaces
its existing row, so a client obtains the current aggregate by reading the
ordinary charger projection again; no separate aggregate endpoint exists.

`GET /chargers/locations` deliberately remains the compact map-marker payload
of charger name and hub coordinates only. It does not include rating fields.

This decision uses committed customer/CPO commercial state, wallet and held
funds, tariff/GST eligibility, administrative status, mapping/readiness,
HAL-derived connection and connector state/freshness, and durable unresolved
start/session occupancy. It is separate from `availability`: a connector can
be operationally `AVAILABLE` while `can_charge=false` because an `ACTIVE`,
`STOP_PENDING`, or `RECONCILIATION_REQUIRED` CMS session occupies it. A fresh,
online OCPP `Preparing` connector can be chargeable because CMS-controlled
start intentionally supports that state.

Do not collapse the reason codes into a presentation availability label:
`CHARGER_OFFLINE` asserts the currently materialized parent state is offline,
whereas `CHARGER_STATE_UNKNOWN`, `CHARGER_STALE`,
`CONNECTOR_STATE_UNKNOWN`, and `CONNECTOR_STALE` preserve the distinct lack or
age of current live evidence. This endpoint consumes the existing `liveops`
state and `AllowsCMSControlledStart` predicate; it does **not** redefine the
underlying HAL/CMS `OFFLINE`/`UNKNOWN`/`STALE` operational-state semantics.

`can_charge=true` is **not a reservation**. It means current committed state
permits normal AUTO/default charging. `POST /charging-sessions` rechecks every
gate under locks, performs mapping delivery, protects races, and separately
validates a selected ENERGY, TIME, or MONEY limit. Render `can_charge`
directly; do not reimplement business rules from availability, status, wallet,
or the reason code.

For card/list batches use one request, never one detail request per charger:

```text
GET /operations/charger-chargeability?charger_ids=8d2bd0,abc123
```

The query accepts repeated or comma-separated public IDs, trims/lowercases/
deduplicates them, and accepts at most 100. Unknown, cross-CPO, unpublished,
or no-longer-visible IDs are omitted intentionally; omission does not prove
inventory existence. The compact response has no charger metadata, so retain
the existing list/detail payload for display fields.

For many visible cards use exactly one authorized fetch-SSE connection:

```text
GET /operations/charger-chargeability/stream?charger_ids=8d2bd0,abc123
```

Initial `snapshot` and later `charger_chargeability` frames are complete
`CustomerChargeability` replacements. Index the array by public `charger_id`;
never apply deltas or infer state from event payloads. The server wakes from
committed CPO operational events and periodically reprojects, covering wallet,
session, administrative, commercial, mapping, and freshness changes without a
new OCPP StatusNotification. Reconnect starts with a new snapshot.

#### Selected charger availability: replace the whole charger object

When a charger detail screen is active, open one additional stream for that
screen only:

```text
GET /operations/charger-availability?charger_id=8d2bd0
```

`charger_id` is the same public lowercase ID accepted by `GET /chargers/{id}`;
never send the internal UUID. The initial event is `snapshot`; later changes
are `charger_availability`. Every data value is the complete existing
`CustomerCharger` object, including static safe fields, `is_favorite`, parent
availability/freshness, chargeability, and every connector. Apply it directly:
`state.selectedCharger = frame.data`. Do not invent browser availability rules
or refetch REST after a frame. Connection/connector freshness is periodically
reprojected, and the stream closes if the token, app scope, or customer
visibility of the charger is no longer valid. A clean close does not reveal
whether a now-hidden charger exists.

### 5.6 Deferred physical acceptance

**DEFERRED — physical charger unavailable.** This CMS-side contract does not
prove BootNotification, live RemoteStart/RemoteStop delivery, actual
StartTransaction/MeterValues/StopTransaction, device fault behavior, or a full
CMS-to-HAL-to-charger acceptance path. When hardware is available, verify:
create/publish/mapping; physical connection and connector status; start;
materialized session; committed meter and `charging.meter_changed`; stop;
exactly-once settlement/payment/debit linkage; history and receipt agreement;
and reconnect/restart/outage reconciliation.

## 6. Signup Flow

### 6.1 Start signup

`POST /auth/signup`

```json
{
  "email": "driver@example.com",
  "password": "<10-to-128-character-password>",
  "full_name": "Example Driver",
  "phone": "+919876543210"
}
```

`phone` is optional. Email is normalized to lowercase. Full name must contain
1–255 characters. Phone must contain 7–15 digits with an optional leading `+`.
Unknown JSON fields, multiple JSON objects, and bodies over 32 KiB fail with
`400 invalid_request`.

On `202`, open the OTP screen and retain the complete `ChallengeResponse`.
Drive resend from `resend_available_at` and expiry from `expires_at`; use server
UTC timestamps rather than a hardcoded duration.

### 6.2 Verify signup

`POST /auth/signup/verify`

```json
{
  "challenge_id": "5cef4c95-a1da-448e-bd7c-19d570cd4497",
  "code": "123456"
}
```

`201 Created`:

```json
{
  "customer_id": "e8a751ff-d7d4-4ce8-ab30-cdd8c8111363",
  "cpo_id": "c821a013-5041-42f7-80c8-aa153cf9d455",
  "wallet_id": "5bd431a7-63f0-4df7-a2f5-1b55112df560"
}
```

Signup creates the account and zero-balance INR wallet. It does not log the
customer in. Navigate to login after success.

### 6.3 Resend signup OTP

`POST /auth/signup/resend`

```json
{"challenge_id":"<current-signup-challenge-id>"}
```

On `202`, atomically replace the stored challenge and timing values. The old
challenge and OTP are invalid immediately.

## 7. Login, OTP, and Token Bootstrap

### 7.1 Password step

`POST /auth/login`

```json
{
  "email": "driver@example.com",
  "password": "<password>"
}
```

Missing account, wrong password, blocked account, and lockout intentionally
share `401 invalid_credentials`. On `202`, show the login OTP screen and retain
the returned challenge/timestamps.

### 7.2 Verify login OTP

`POST /auth/login/verify`

```json
{
  "challenge_id": "<current-login-challenge-id>",
  "code": "123456"
}
```

On `200`, replace the complete local token bundle with the returned
`CustomerTokenResponse`, then immediately call `GET /me`. Do not decode the
encrypted access token in the frontend; the response and `/me` are the client
contract.

### 7.3 Resend login OTP

`POST /auth/login/resend`

```json
{"challenge_id":"<current-login-challenge-id>"}
```

On `202`, replace the prior challenge and timing fields. The prior code cannot
complete login.

## 8. Refresh and Request Serialization

`POST /auth/refresh`

```json
{"refresh_token":"<current-opaque-refresh-token>"}
```

Refresh tokens are one-time rotating credentials. A successful response
contains both a new access token and a new refresh token. Replace both together
before releasing queued API requests. Reusing an already consumed refresh
token is treated as possible theft and revokes that session.

Use one refresh promise/mutex per app instance:

```ts
let refreshInFlight: Promise<CustomerTokenResponse> | null = null;

async function refreshOnce(): Promise<CustomerTokenResponse> {
  if (!refreshInFlight) {
    refreshInFlight = postRefresh(currentRefreshToken)
      .then(next => {
        replaceTokenBundleAtomically(next);
        return next;
      })
      .finally(() => { refreshInFlight = null; });
  }
  return refreshInFlight;
}
```

For a protected request returning `401 unauthorized`, perform at most one
serialized refresh and replay that request once. Never refresh recursively. On
`invalid_refresh_token`, clear authentication state and route to login.

## 9. Authenticated Bootstrap and Sessions

### 9.1 Current account

`GET /me` returns the canonical `CustomerMe`. Use it to initialize the
customer, CPO branding identity, and wallet summary. Optional fields are
omitted rather than returned as `null`.

The backend revalidates the durable session, active customer, active CPO,
wallet ownership, and current CPO app ID. A token alone is not durable
authority.

### 9.2 Edit profile

`PATCH /profile` updates the authenticated CPO-local account only:

```json
{
  "full_name": "Asha Das",
  "phone": "+919876543210"
}
```

`full_name` is required and must be 1–255 trimmed characters. `phone` is
optional and must contain 7–15 digits with an optional leading `+`. Omit
`phone` to preserve the current value; send JSON `null` to clear it. Email,
password, status, group, wallet, sessions, CPO, and identifiers cannot be
changed by this route.

The response is the canonical `CustomerUser` projection. Treat it as the new
local profile state and do not replace the complete `CustomerMe` bootstrap
object with it. The backend returns `Cache-Control: no-store` and records only
changed field names in the CPO-scoped audit event.

Errors are `400 invalid_request`, `400 invalid_full_name`,
`400 invalid_phone`, `401 unauthorized`, or `403 cpo_app_id_mismatch`.

### 9.3 Vehicles

All vehicle calls use `USER_APP_ROOT` and therefore require the standard
`X-CPO-App-ID` and bearer headers. The backend derives the CPO and customer
from those credentials. Do not send `cpo_id`, `customer_id`, timestamps, or
`last_charged`; they are not writable request fields. A vehicle outside the
current `(cpo_id, customer_id)` scope returns `404 vehicle_not_found`, not a
cross-tenant indication.

The customer HTTP names are intentionally descriptive: `vehicle_type`,
`vehicle_make`, and `vehicle_model`. They are API aliases for the established
storage fields `type`, `make`, and `model`; frontend clients must not use the
storage names.

Create with `POST /vehicles`:

```json
{
  "vehicle_number": "KA01AB1234",
  "vehicle_type": "Hatchback",
  "vehicle_make": "Tata",
  "vehicle_model": "Tiago EV"
}
```

`vehicle_number` is required, trimmed, and limited to 50 characters.
`vehicle_type`, `vehicle_make`, and `vehicle_model` are optional, trimmed, and
limited to 50, 100, and 100 characters respectively. On create, `null` or a
blank optional value is stored as absent metadata. Unknown fields and malformed
JSON return `400 invalid_request`.

`GET /vehicles` returns `CustomerVehicleList`, ordered by
`date_added DESC, id DESC`. `limit` defaults to 50 and is at most 100. Continue
only with the paired `next_before` and `next_before_id` values from the prior
response; do not send one cursor component alone. `search` is a case-insensitive
substring search across number, type, make, and model. `vehicle_type`,
`vehicle_make`, and `vehicle_model` are trimmed, case-insensitive exact filters;
all supplied filters compose. Invalid cursors, limits, and oversized filters
return their documented `400` error code.

`PATCH /vehicles/{vehicle_id}` accepts at least one of the four create fields.
Omitted fields remain unchanged. Sending `null` or a blank value clears optional
metadata; `vehicle_number` cannot be cleared or blank. A valid no-op returns the
current `CustomerVehicle` unchanged. `DELETE /vehicles/{vehicle_id}` returns
`204` with no body. Keep a deleted vehicle out of local lists and detail caches.

### 9.4 Session list

`GET /auth/sessions`

```json
{
  "sessions": [
    {
      "id": "5cef4c95-a1da-448e-bd7c-19d570cd4497",
      "ip_address": "127.0.0.1",
      "user_agent": "Example Mobile App",
      "created_at": "2026-08-04T09:00:00Z",
      "last_seen_at": "2026-08-04T09:05:00Z",
      "expires_at": "2026-09-03T09:00:00Z",
      "is_current": true
    }
  ]
}
```

Only active, unexpired sessions for this exact `(cpo_id, customer_id)` are
returned.

### 9.5 Revoke one session

`DELETE /auth/sessions/{session_id}` returns `204`. The customer may revoke their
current session; if `is_current` was true, clear local authentication state
immediately. `404 session_not_found` means the session is not owned by this
account or does not exist.

### 9.6 Logout

- `POST /auth/logout` returns `204` and revokes the current session.
- `POST /auth/logout-all` returns `204` and revokes all sessions for only this
  CPO-local account.

Clear local tokens even if logout fails due to an already invalid session.
Logout-all does not affect a same-email account under another CPO and does not
affect Superadmin/CPO-staff sessions.

## 10. Password Recovery and Change

### 10.1 Forgot password

`POST /auth/password/forgot`

```json
{"email":"driver@example.com"}
```

For an active CPO, malformed, unknown, and eligible emails deliberately return
the same `202` response:

```json
{"message":"If the customer account is eligible, a password reset code will be sent."}
```

An eligible email contains all three values needed by recovery:
`challenge_id`, six-digit `code`, and expiry. The generic HTTP response does
not contain the challenge ID. Support an email deep link or manual entry of the
recovery ID/code.

### 10.2 Resend recovery

`POST /auth/password/reset/resend`

```json
{"challenge_id":"<current-recovery-id>"}
```

On `202`, the mail contains a replacement recovery ID and OTP. Replace the
stored pair; the old pair is unusable.

### 10.3 Complete recovery

`POST /auth/password/reset`

```json
{
  "challenge_id": "<current-recovery-id>",
  "code": "123456",
  "new_password": "<10-to-128-character-password>"
}
```

`200` returns:

```json
{"message":"Password reset. Sign in again."}
```

Success clears lockout, revokes every session for this one CPO account, and
invalidates its other outstanding login/reset challenges. Route to login and
clear any existing token bundle.

### 10.4 Authenticated password change

`POST /auth/password/change`

```json
{
  "current_password": "<current-password>",
  "new_password": "<different-10-to-128-character-password>"
}
```

`200` returns:

```json
{"message":"Password changed. All sessions were revoked; sign in again."}
```

The current session is revoked too. Clear auth state and route to login. Handle
`400 password_reused`, `400 invalid_password`, and
`401 invalid_current_password` inline.

## 11. Minimal Fetch Client

```ts
const API_ORIGIN = getRequiredPublicEnv("VITE_EV_CMS_API_ORIGIN");
const API_BASE_URL = `${API_ORIGIN.replace(/\/+$/, "")}/api/v1`;
const USER_APP_ROOT = `${API_BASE_URL}/app`;
const USER_APP_AUTH_ROOT = `${USER_APP_ROOT}/auth`;
const CPO_APP_ID = "<configured-app-id>";

async function api<T>(
  path: string,
  init: RequestInit = {},
  accessToken?: string,
): Promise<T> {
  const headers = new Headers(init.headers);
  headers.set("Accept", "application/json");
  headers.set("X-CPO-App-ID", CPO_APP_ID);
  if (init.body) headers.set("Content-Type", "application/json");
  if (accessToken) headers.set("Authorization", `Bearer ${accessToken}`);

  const response = await fetch(`${USER_APP_ROOT}${path}`, { ...init, headers });
  if (response.status === 204) return undefined as T;

  const body = await response.json().catch(() => undefined);
  if (!response.ok) {
    const failure = body as ApiError | undefined;
    throw Object.assign(new Error(failure?.error?.message ?? "Request failed"), {
      status: response.status,
      code: failure?.error?.code ?? "unknown_error",
    });
  }
  return body as T;
}
```

Keep the CPO app ID outside editable customer input. For a white-label app,
compile or deploy one trusted app-ID value per branded CPO distribution.
Keep `API_ORIGIN` outside editable customer input as well. The frontend must
not let a customer change the backend host or CPO app ID from a profile form,
query parameter, or deep link.

## 12. Frontend State and Security Rules

- Model signup OTP, login OTP, and password recovery as different state
  machines even though their challenge shapes are similar.
- Prefer OS-protected mobile storage for refresh tokens. Avoid browser
  `localStorage` when a safer same-origin or native secure store exists.
- Never log passwords, OTPs, access tokens, refresh tokens, or recovery IDs.
- Never put tokens or OTPs in analytics, URLs, crash reports, or screenshots.
- Treat timestamps as UTC instants and format them in the user's locale.
- Preserve exact decimal wallet strings until using a decimal/money library.
- Disable duplicate submit buttons while each command is in flight.
- After resend, verification, password reset/change, or logout, delete
  superseded client state immediately.
- Do not infer ownership from IDs in app storage. The server derives trusted
  scope from the token and current app ID.

## 13. Currently Unsupported Customer UI

The authentication boundary and the listed read-only discovery/wallet surfaces
are ready. These customer-product surfaces are not part of the currently
routed contract and the frontend must not invent calls for them:

- edit email;
- RFID/access-token management;
- refunds, charging bills, or payment-provider history beyond the recharge
  order/verification flow;
- customer notifications beyond the documented operational event and live
  charging feeds.

Authenticated name and phone editing is now available through `PATCH /profile`.
Keep email editing and the other listed customer-product surfaces disabled
until their routes appear in the same OpenAPI document.

## 14. Frontend Acceptance Checklist

- Every User App request carries the configured `X-CPO-App-ID`.
- Signup finishes at account creation, then explicitly enters login.
- Login creates no local authenticated state until OTP verification succeeds.
- The token bundle is replaced atomically on login and every refresh.
- Only one refresh runs at a time; consumed refresh tokens are never retried.
- `/me` is fetched after login and its IDs are treated as opaque UUIDs.
- `user.id === customer.id` is understood as one CPO-local account.
- Password change/reset and logout clear the appropriate local state.
- Session revocation handles current-session revocation.
- Errors branch on stable codes and handle `429`/`503` without retry loops.
- No unsupported customer-product endpoint is assumed.
- Charger discovery preserves rating filters, sort order, and the matching
  keyset cursor; geographic search retains distance ordering.
- The private rating-history screen renders paired durable session context,
  does not depend on current charger visibility, and renders review text as
  plain text.

## 15. Verification: source, API, browser, and workflow evidence

Use the smallest test that proves the property in question, and state the
result at its real strength. A TypeScript compile does not prove an API route;
a `202` charging response does not prove charging started; a successful
Razorpay browser return does not prove the CMS wallet was credited until the
CMS verification/read response says so.

### 15.1 Backend-contract verification for a frontend change

From this repository root, run the following before publishing a frontend that
depends on a changed User App contract:

```powershell
.\scripts\verify-docs.ps1
go test ./src/customerauth -count=1
go test ./src/routes -run TestOpenAPIContractMatchesRuntimeRoutesAndServesUI -count=1
go test ./...
go vet ./...
git diff --check
```

The first command checks documentation/contract consistency; the route test
checks runtime path and OpenAPI parity in a local test server; package and
repository tests check source behavior. They do not select a PostgreSQL test
database, invoke Razorpay, send email, call HAL, or control a charge point.
If Go linking exhausts Windows resources, retry the Go commands with bounded
parallelism, for example `GOMAXPROCS=2 go test -p 1 ./...`; report that as the
actual command used.

Database lifecycle/concurrency verification is opt-in only. Set
`TEST_DATABASE_URL` to a disposable database you own, inspect it first, then
run the relevant package tests. Never point it at a development/shared/live
database merely to obtain a green result.

### 15.2 Runtime and contract-match gate

Use an explicitly selected origin, never a remembered hostname:

```powershell
$cmsOrigin = 'http://127.0.0.1:8080' # replace only with an approved target
Invoke-WebRequest "$cmsOrigin/health/live" -UseBasicParsing
Invoke-WebRequest "$cmsOrigin/health/ready" -UseBasicParsing
Invoke-WebRequest "$cmsOrigin/openapi.yaml" -UseBasicParsing
```

Expected liveness/readiness result is HTTP `200`. The OpenAPI request is also
`200` only when `API_DOCS_ENABLED=true`; a `404` in a docs-disabled deployment
is expected and must be resolved by obtaining the exact deployed contract by
an approved release artifact, not by assuming local source matches it. Compare
the operation paths and schemas consumed by the frontend before releasing it.
Never paste a bearer, refresh token, OTP, App ID, customer email, or payment
payload into a shared terminal transcript, test script, browser console log,
or issue.

### 15.3 End-to-end User App acceptance matrix

Run this only in an authorized non-production tenant with a test mailbox,
test customer, test provider configuration, and where charging is included, a
test charger/HAL topology. Record request IDs and safe status/code outcomes,
not credentials or bodies.

| Journey | Pass condition | Failure/recovery condition |
| --- | --- | --- |
| Signup/login/refresh | Account/login OTP completes; `me` has the expected CPO-local customer identity; a single refresh replaces the token pair. | Expired/invalid challenge, reused refresh, or app mismatch clears the appropriate local state and never switches CPO context. |
| Discovery/favorites | Only current-CPO, published inventory is shown; filters/cursors reproduce the server page; favorite toggle survives refetch. | Empty is valid. A `404`/omitted item is not an existence disclosure or a reason to use an internal UUID. |
| Wallet/recharge | Exact string balances and CMS transaction/order state agree after CMS verification. | Provider redirect/callback alone is insufficient; preserve the order and invoke only the documented verification flow. |
| Start/stop/session | A start intent becomes an active session only after `ACTUALLY_STARTED` plus `session_id`; stop remains pending until durable completion. | `RECONCILIATION_REQUIRED`, HAL timeout, conflict, or stale availability keeps the user in an inspectable/polling state, never sends a duplicate start/stop. |
| Invoice/rating | Invoice readiness and session rating reflect the owned completed session. | Pending/unavailable invoice and `session_not_rateable` are explicit states; no delete/direct-public-review UI is invented. |
| Realtime/reconnect | REST catch-up precedes one authenticated stream; full live-session frames replace their collection. | On disconnect/cursor expiry/token rotation, refetch/catch up then reconnect; do not merge guessed deltas. |

### 15.4 Troubleshooting and safe recovery

| Symptom | Evidence to collect | Safe action | Do not do |
| --- | --- | --- | --- |
| Browser preflight/header failure | Browser network status, origin, response headers, no tokens | Confirm approved CORS/environment configuration and required headers. | Put credentials/App ID in a URL or relax production CORS without approval. |
| Repeated `401` | Safe status/code, current app build/version, whether one refresh ran | Clear customer state after one failed serialized refresh and re-authenticate. | Run parallel refresh loops or reuse a consumed token. |
| `403 cpo_app_id_mismatch` | Configured App ID and safe `me` context if available | Clear state; correct deploy-time App ID; sign in again. | Guess another App ID or send a CPO UUID. |
| Start never materializes | Start-intent ID, state, safe request ID, session poll result | Continue the documented poll/reconciliation path; report the IDs to CMS/HAL operators. | Create a session locally, resubmit a new start, or call HAL. |
| Charging data stale/unknown | Returned freshness/state/time, not a browser clock | Render uncertainty and refresh the CMS projection/stream. | Turn stale into offline/available or extrapolate meter/SoC values. |
| Payment appears captured but wallet unchanged | CMS recharge order ID/state and safe request ID | Use the documented CMS verification/read flow once the provider result is available. | Manually credit a wallet, replay verification blindly, or trust provider UI alone. |
| Invoice not downloadable | Session ID and returned invoice state | Show pending/unavailable semantics and retry the documented owned download only when ready. | Guess an asset path or request an email resend from the customer app. |

## 16. Customer support with the owning CPO

The callable customer-support channel is `CUSTOMER_CPO`, never Platform support.
Every request below requires the ordinary customer bearer and matching
`X-CPO-App-ID`; do not send CPO/customer IDs in request bodies. REST is the
durable recovery source, and mail is only a notification.

```ts
type SupportStatus = "OPEN" | "IN_PROGRESS" | "RESOLVED" | "CLOSED";
type SupportMessage = { id: string; author_scope: "CUSTOMER" | "CPO"; body: string; created_at: string };
type SupportEvent = { id: string; event_type: "CREATED" | "MESSAGE_ADDED" | "STATUS_CHANGED"; actor_scope: "CUSTOMER" | "CPO"; previous_status?: SupportStatus; next_status?: SupportStatus; created_at: string };
type CustomerSupportTicket = { id: string; cpo_id: string; customer_id: string; subject: string; status: SupportStatus; closed_at?: string; created_at: string; updated_at: string; messages: SupportMessage[]; events: SupportEvent[] };
type CustomerSupportPage = { tickets: Array<Pick<CustomerSupportTicket, "id" | "customer_id" | "subject" | "status" | "created_at" | "updated_at">>; next_before?: string; next_before_id?: string; has_more: boolean };
```

- `GET /api/v1/app/support/tickets?limit=20&before=<RFC3339>&before_id=<UUID>&status=<status>` lists only the authenticated customer's tickets, newest `(updated_at, id)` first. `limit` is 1-100; send both cursor fields together and preserve filters for the next page.
- `POST /api/v1/app/support/tickets` accepts `{ subject, body }` with trimmed nonblank limits of 200/10,000 characters.
- `GET /api/v1/app/support/tickets/{ticket_id}` reads one owned ticket.
- `POST /api/v1/app/support/tickets/{ticket_id}/replies` accepts `{ body, idempotency_key }`; generate a UUID once per click and reuse it after timeout/reload. Do not retry with a new key.

Show `CUSTOMER` and `CPO` as author labels only. Do not assume or render a CPO staff name, ID, email, permission, or event reason: none is returned to this surface. A 404 covers another customer's or another CPO's ticket. A customer reply reopens RESOLVED/CLOSED to OPEN; replies to OPEN/IN_PROGRESS preserve status. Recommended UI: queue -> detail -> compose, refetching detail after a successful or ambiguous mutation. For 400 repair client input/cursor, 401 refresh once then sign in, 404 return to queue, and 409 refetch the lifecycle before presenting another action.

## 17. Maintenance and safe contract evolution

The User App and CMS must change as one compatibility slice. For any route,
payload, state, authorization, pagination, realtime, or configuration change:

1. Trace every route producer and consumer: handler, service, persistence
   projection, OpenAPI, this document, tests/fixtures, and deployed frontend
   builds.
2. Preserve the ownership model. A client-provided CPO/customer/session ID,
   browser-calculated money, or HAL result cannot replace server authority.
3. Keep historical session/tariff/GST/rating identity immutable. New current
   inventory must not rewrite a finished session card or invoice.
4. Preserve keyset compatibility. Never silently reinterpret legacy
   `before`/`before_id` as generic cursor fields or change ordering without a
   versioned consumer plan.
5. Additive fields may be absent on older deployments. A breaking removal,
   enum/state change, request validation tightening, or authorization change
   requires an explicit rollout/compatibility decision and synchronized client
   release, not a documentation-only note.
6. Update the OpenAPI source, source tests, this document, project state, and
   active work record together. Regenerate frontend types from the exact
   contract and run the verification gate above.

Do not change frontend configuration to point at a new origin/App ID, enable
wildcard CORS, run migrations, restart/deploy CMS, alter a wallet, or control a
real charger as part of a frontend release unless separately authorized. If a
release must be rolled back, first determine whether its CMS API change was
additive and whether any persisted operation/session/payment state exists.
Frontend rollback is safe only when it continues to understand the already
persisted server state; database and charger-operation recovery are
forward-fix domains, not browser rollback actions.

## 18. Known limits and explicit non-goals

- This repository supplies no User App build artifact or frontend deployment
  procedure; those must come from the actual frontend project.
- Physical charger/OCPP, real payment-provider, real SMTP, and disposable
  PostgreSQL lifecycle acceptance are not proven by this document or its
  source checks.
- The browser has no direct HAL, raw OCPP, provider-secret, wallet-adjustment,
  customer email-edit, RFID/access-token, refund, direct review moderation, or
  public-review authority.
- Documentation disabled at runtime prevents Swagger/OpenAPI retrieval but
  does not disable ordinary API routes. Do not treat docs availability as a
  health/authorization signal.
