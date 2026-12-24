# CoW Driver authentication

**Status:** live. Migration `000084`.

The CoW Driver plane is a fourth principal plane, separate from Platform staff, CPO staff and customers. A Driver account belongs to exactly one CPO. The same email can hold an independent Driver account at another CPO, and a Driver account is never a customer or staff identity (and vice versa), even for the same human.

This is only the login plane. Driver accounts are created by CPO staff (`driverduty.CreateDriver`, see `cow-driver-duty.md`); there is no Driver self-signup and no Driver application. A new Driver sets the first password through `password/forgot` and `password/reset`. Duty, Unit and charging authority are checked separately from login.

## Tenant and CoW gate

All routes live under `/api/v1/driver` and need `X-CPO-App-ID`. The header is routing metadata only; it never authenticates.

| Operation class | Rule |
|---|---|
| Login, login verify/resend, forgot/reset password | The app ID must resolve an `ACTIVE` CPO whose `cow` grant (`cpo_module_entitlements`) is enabled. Unknown app, inactive CPO and disabled grant all return `403 cow_driver_unavailable`. |
| Credential and session issuance (login verify, refresh, password reset/change) | Recheck inside the transaction under a CPO-row `FOR SHARE` lock, ordered against the Run 1 grant change. |
| `GET /me`, `GET /auth/sessions`, `POST /auth/password/change` | Bearer + matching `X-CPO-App-ID`. CPO `ACTIVE`, grant enabled, Driver account `ACTIVE` and not locked, checked on **every** request. A disabled grant answers `403 cow_driver_unavailable`. |
| `POST /auth/refresh` | If the CPO is no longer `ACTIVE`, the grant is disabled or the account is not usable, the session is **revoked** and `401 invalid_refresh_token` returned. A disabled CPO cannot reissue a Driver session. |
| `POST /auth/logout`, `POST /auth/logout-all`, `DELETE /auth/sessions/{session_id}` | Termination exception: any unrevoked, unexpired Driver session may end itself or its siblings even after CoW is disabled, the CPO is suspended or the account is held. |

## Operations (13)

| Method and path | Auth | Success |
|---|---|---|
| POST `/api/v1/driver/auth/login` | public | 202 `ChallengeResponse` |
| POST `/api/v1/driver/auth/login/verify` | public | 200 `DriverTokenResponse`; 409 `other_device_active` when asked to check first |
| POST `/api/v1/driver/auth/login/resend` | public | 202 `ChallengeResponse` |
| POST `/api/v1/driver/auth/refresh` | refresh token | 200 `DriverTokenResponse` |
| POST `/api/v1/driver/auth/password/forgot` | public | 202 message (same answer whether or not the account exists) |
| POST `/api/v1/driver/auth/password/reset/resend` | public | 202 `ChallengeResponse` |
| POST `/api/v1/driver/auth/password/reset` | public | 200 message; all Driver sessions revoked |
| GET `/api/v1/driver/me` | Driver bearer | 200 `{driver, cpo}` |
| GET `/api/v1/driver/auth/sessions` | Driver bearer | 200 `{sessions}` |
| POST `/api/v1/driver/auth/password/change` | Driver bearer | 200 message; all Driver sessions revoked |
| DELETE `/api/v1/driver/auth/sessions/{session_id}` | Driver bearer (termination) | 204 |
| POST `/api/v1/driver/auth/logout` | Driver bearer (termination) | 204 |
| POST `/api/v1/driver/auth/logout-all` | Driver bearer (termination) | 204 |

Request and response shapes are in the canonical OpenAPI (`DriverLoginRequest`, `DriverLoginVerificationRequest`, `DriverOtherDeviceEnvelope`, `DriverTokenResponse`, `DriverMeResponse`, `DriverSessionListResponse`, plus the shared `ChallengeResendRequest`, `ChallengeResponse`, `RefreshRequest`, `ForgotPasswordRequest`, `ResetPasswordRequest`, `ChangePasswordRequest`).

## Tokens and isolation

- Access tokens use the CMS signed-then-encrypted format and keys, scope `DRIVER`, the Driver CPO in `cpo_id`, no role, and the audience `AUTH_AUDIENCE + ":cow-driver"`. Driver tokens therefore fail staff and customer parsing (audience mismatch), and staff/customer tokens fail Driver parsing. `DRIVER` is not accepted as a staff login scope.
- Refresh tokens are 32 random bytes, stored only as SHA-256, single use, rotated on every refresh. Reuse of a spent token revokes the session.
- Sessions, refresh tokens and challenges live in `cow_driver_auth_*` tables. Customer (`customer_auth_*`) and staff (`auth_sessions`, `auth_challenges`) rows are never read or written.

## One device at a time

A Driver is logged in on one device. `login/verify` looks for other live sessions after the code is found correct, under the account lock, so two devices take turns:

| `log_out_other_devices` | Another device is logged in | Nobody is logged in |
|---|---|---|
| `false` | `409 other_device_active` with `other_device.last_active_at` (accurate to about five minutes); nothing changes and the code stays usable until it expires | logged in |
| `true`, `null` or not sent | logged in; every older session is revoked with reason `LOGGED_IN_ELSEWHERE` | logged in |

- A wrong or expired code answers `401 invalid_challenge` and never reveals or ends another login.
- Not sending the field logs the older devices out, so a Driver with a lost phone is never locked out by an app that does not know the question.
- A replaced device gets `401 logged_in_elsewhere` on every Driver route, logout included, and on `refresh`. Its live stream closes at the next heartbeat. Other ends of a session keep `unauthorized` and `invalid_refresh_token`.
- Shift, van, mode and booking belong to the Driver, not to the session, so a switch in the middle of a job changes nothing there. The office is not told; the audit row records it.
- Sessions opened on several devices before this rule stay until the Driver's next login.

## Accounts, login and recovery

- Accounts: CPO staff enter email (the login ID, normalized to lower case, unique per CPO), full name (1 to 255) and an optional phone (`^\+?[0-9]{7,15}$`). `cow_driver_signup_challenges` is no longer written (kept until a cleanup migration).
- Login: wrong password, unknown account, lockout and non-`ACTIVE` status all return `401 invalid_credentials`. `LOGIN_MAX_ATTEMPTS` wrong passwords lock the account for `LOGIN_LOCK_DURATION`. The password is rechecked under the account lock before a challenge is issued.
- OTPs: six digits, HMAC-SHA256 with `OTP_HMAC_KEY` bound to challenge ID and purpose, `OTP_EXPIRY`, `OTP_RESEND_COOLDOWN`, five attempts. At most one open challenge per Driver and purpose (DB partial unique index).
- Recovery: lockout from failed logins does not block a password reset; a non-`ACTIVE` account does. Reset and change revoke every Driver session and open challenge. `password/forgot` never returns the challenge ID (it answers the same whether or not the account exists); the reset mail shows it as the recovery ID, and the Driver app sends it as `challenge_id` with the code to `password/reset`.
- Accounts created by CPO staff (`driverauth.CreateAccountTx`, called by `driverduty.CreateDriver`; see `cow-driver-duty.md`) start `ACTIVE` with an unusable random password. The Driver's first sign-in is `password/forgot`, then `password/reset`, then the normal login.
- Rate limits use the shared `auth_rate_limits` table with Driver-only action keys (`DRIVER_LOGIN`, `VERIFY_DRIVER_LOGIN`, `RESEND_DRIVER_LOGIN_2FA`, `DRIVER_REFRESH`, `DRIVER_PASSWORD_FORGOT`, `DRIVER_PASSWORD_RESET`, `RESEND_DRIVER_PASSWORD_RESET`). They count per client address; `DRIVER_REFRESH` counts per signed-in session, and per client address for a token that matches no session.

## Mail

Two durable outbox templates are sent: `DRIVER_LOGIN_OTP` and `DRIVER_PASSWORD_RESET_OTP` (the last carries `challenge_id`). `DRIVER_SIGNUP_OTP` stays in the template catalogue and the `mail_outbox` CHECK (migration `000084`) but is no longer enqueued. They are encrypted like every outbox payload, correlated to the CPO, and are excluded from Platform mail metrics like the customer OTP templates. The reset mail shows the code and the recovery ID (`challenge_id`); it is the only mail that shows a challenge ID. It carries a link only when `DRIVER_PASSWORD_RESET_URL_TEMPLATE` is set; the login mail never carries one. Mail disabled answers `503 mail_unavailable` before any challenge is stored.

## Audit

`audit_logs` rows with the CPO, `details.actor_driver_id` and no `user_id`: `COW_DRIVER_LOGIN_SUCCEEDED`, `COW_DRIVER_LOGOUT`, `COW_DRIVER_LOGOUT_ALL`, `COW_DRIVER_SESSION_REVOKED`, `COW_DRIVER_OTHER_DEVICES_LOGGED_OUT` (a new login ended the older ones), `COW_DRIVER_PASSWORD_RESET`, `COW_DRIVER_PASSWORD_CHANGED`. Accounts written by CPO staff add `COW_DRIVER_ACCOUNT_CREATED` and `COW_DRIVER_ACCOUNT_UPDATED` with the staff `user_id` and `details.actor` `CPO_STAFF`. No email, phone, OTP, token or password material is audited or logged.

## Schema (migration 000084)

`cow_driver_accounts` (unique `(cpo_id, email)`, normalized lowercase email, status `ACTIVE|SUSPENDED|CLOSED`), `cow_driver_signup_challenges`, `cow_driver_auth_challenges`, `cow_driver_auth_sessions`, `cow_driver_auth_refresh_tokens`, and the mail template CHECK widened by the three Driver templates. `SUSPENDED` and `CLOSED` are reserved for the CPO-side Driver actions slice; this slice only creates `ACTIVE` accounts. DOWN refuses while any Driver account, signup challenge or Driver mail intent exists.

## Not in this slice

CPO staff Driver views and actions (`cow.drivers.*`), invites, application lifecycle, documents (DL + EPIC or Aadhaar mandatory, PAN optional, dummy PDFs only until legal sign-off), profile, eligibility, duty/GPS/battery inputs, schedules, policies and dispatch.
