# Mail Outbox Internal Contract

## Producer Contract

Mail-producing application transactions call the outbox with a normalized
recipient, template name, and structured payload. The encrypted outbox row is
committed in the same database transaction as the state that requires the
message.

Supported templates and payload fields:

| Template | Required meaningful fields |
|---|---|
| `LOGIN_OTP` | recipient name, code, expiry |
| `PASSWORD_RESET_OTP` | recipient name, recovery challenge ID, code, expiry |
| `CUSTOMER_LOGIN_OTP` | recipient name, code, expiry |
| `CUSTOMER_SIGNUP_OTP` | recipient name, code, expiry |
| `CUSTOMER_PASSWORD_RESET_OTP` | recipient name, recovery challenge ID, code, expiry |
| `CPO_ADMIN_WELCOME` | recipient name, temporary password, CPO name |
| `CPO_MEMBERSHIP_ASSIGNED` | recipient name, CPO name |
| `PASSWORD_CHANGE_REMINDER` | recipient name |
| `PLATFORM_ADMIN_INVITE` | recipient name, temporary password |
| `PLATFORM_ADMIN_GRANTED` | recipient name |
| `CPO_STAFF_NEW_IDENTITY` | recipient name, temporary password, CPO name, actual role, onboarding action URL |
| `CPO_STAFF_EXISTING_IDENTITY` | recipient name, CPO name, actual role, onboarding action URL |
| `CPO_ONBOARDING_RESENT` | recipient name, CPO name, onboarding action URL |
| `CPO_STAFF_ROLE_CHANGED` | recipient name, CPO name, actual role, CPO-access action URL |
| `CPO_STAFF_SUSPENDED` | recipient name, CPO name, CPO-access action URL |
| `CPO_STAFF_REACTIVATED` | recipient name, CPO name, CPO-access action URL |
| `CPO_STAFF_REVOKED` | recipient name, CPO name, CPO-access action URL |
| `CPO_SUBSCRIPTION_EXPIRY_WARNING` | recipient name, CPO name, authoritative expiry |
| `CPO_SUBSCRIPTION_EXPIRED` | recipient name, CPO name, authoritative expiry |
| `CPO_SUPPORT_TICKET_CREATED` | recipient name, CPO name, ticket subject, current status, occurred time, support action URL |
| `CPO_SUPPORT_TICKET_PLATFORM_REPLY` | recipient name, CPO name, ticket subject, current status, occurred time, support action URL |
| `CPO_SUPPORT_TICKET_RESOLVED` | recipient name, CPO name, ticket subject, current status, occurred time, support action URL |
| `CPO_SUPPORT_TICKET_CLOSED` | recipient name, CPO name, ticket subject, current status, occurred time, support action URL |
| `CPO_SUPPORT_TICKET_REOPENED` | recipient name, CPO name, ticket subject, current status, occurred time, support action URL |
| `CUSTOMER_CPO_SUPPORT_TICKET_CREATED` | recipient name, CPO name, ticket subject, current status, occurred time, CPO customer-support action URL |
| `CUSTOMER_CPO_SUPPORT_TICKET_REPLY` | recipient name, CPO name, ticket subject, current status, occurred time, recipient-channel action URL |
| `CUSTOMER_CPO_SUPPORT_TICKET_STATUS_CHANGED` | recipient name, CPO name, ticket subject, current status, occurred time, User App action URL |
| `CUSTOMER_ACCOUNT_DELETED` | recipient name, CPO name, occurred time (sent to the old address when a customer deletes their own account) |

Migration `000058_reconcile_mail_outbox_template_catalog` first made the
catalogue the `chk_mail_outbox_template` rule for every newly inserted or
updated row; later migrations replaced it with the current list (`000084` added
the Driver OTP templates `DRIVER_SIGNUP_OTP`, `DRIVER_LOGIN_OTP` and
`DRIVER_PASSWORD_RESET_OTP`, see `contracts/api/cow-driver-authentication.md`;
`000110` added `CUSTOMER_ACCOUNT_DELETED`). Each is added `NOT VALID` only to
preserve historical rows that were accepted by the obsolete catalogues; the
migrations neither delete nor rewrite those rows. Historical stale names cannot
be newly enqueued by the current application, which validates against the same
31-name catalogue (`src/mail/templates.go`) before encrypting and inserting a
job.

The JSON payload is encrypted with AES-256-GCM and authenticated using:

```text
ev-cms-mail:<template>:<normalized-recipient>
```

The database retains ciphertext and an encryption key ID, not payload
plaintext.

Credential-bearing payloads fail closed before enqueue and are validated again
before SMTP rendering. Administrative/customer reset mail requires a parseable
recovery challenge ID plus code and expiry; the ID is carried only in the
configured frontend action URL. New staff identity mail requires the generated
temporary password and onboarding action URL. Missing required credentials or
the action URL therefore roll back the producing transaction instead of
committing an unusable message.

OTP producers must call the canonical enqueue operation with the complete
`MessagePayload`. There is intentionally no OTP-only mapper that can reconstruct
a template-specific subset: recovery templates depend on `challenge_id` in
addition to the login-OTP fields. Database-free validation covers complete
payloads for both reset templates.

## Stored Job Fields

Each row records job ID, normalized recipient, template, encrypted payload,
encryption key ID, status, attempts, maximum attempts, availability, lock time,
bounded last error, sent time, and creation/update timestamps. The recipient
and template remain queryable operational metadata; sensitive message content
does not.

## State Machine

```text
PENDING -> PROCESSING -> SENT
              |
              +-> PENDING (retry available later)
              |
              +-> FAILED (attempt limit reached)
              |
              +-> CANCELED (explicit platform-superadmin cancellation)
```

- New jobs permit eight attempts.
- Workers claim one eligible job using `FOR UPDATE SKIP LOCKED`.
- A `PROCESSING` lock older than five minutes can be reclaimed.
- Retry begins at one minute, doubles per attempt, and caps at one hour.
- `SENT`, `FAILED`, and `CANCELED` are terminal in the current worker.
- Stored delivery errors are truncated to 500 characters.

Attempt count increments at claim time, not after SMTP failure. A process crash
during an attempt therefore still consumes an attempt when the job is later
reclaimed.

## Delivery Semantics

The contract is at-least-once, not exactly-once. If SMTP accepts a message and
the worker crashes before recording `SENT`, the stale job can be reclaimed and
sent again. Templates and consuming workflows must tolerate duplicate email.
OTP and recovery authority remains in the single-use database challenge, not
in the email itself.

The worker decrypts only after claiming a row and holds plaintext only in
memory for rendering and sending. Missing or wrong encryption-key IDs fail
closed.

## Producer Transaction Rule

A producer must receive the caller's active GORM transaction and insert the job
before that transaction commits. Enqueuing after the business commit would
permit durable challenges/onboarding without durable delivery intent; sending
before commit would permit email for state that later rolled back.

## Worker Concurrency

Multiple application processes may run workers. `FOR UPDATE SKIP LOCKED` and
the atomic status update ensure one live claim at a time. The five-minute stale
threshold is recovery, not a lease-renewal protocol; `MAIL_SEND_TIMEOUT` must
remain materially below it.

## Template Compatibility

Template name and payload fields form an internal message contract. Producers,
the Go durable-template catalogue, the database CHECK, renderer, tests, and
this document must change together. The five legacy template names remain
renderable only for queued-job compatibility; all current semantic templates
have source-controlled text and HTML rendering.

## Operational Gaps

There is no administrative replay endpoint, separate dead-letter store, or
automated re-encryption workflow. Operators may inspect safe metadata but must
not expose encrypted payloads, SMTP passwords, OTPs, or temporary passwords.
The platform-superadmin mail operations are safe metadata commands:

- retry FAILED or CANCELED jobs;
- cancel PENDING or FAILED jobs with an audited reason;
- requeue PROCESSING jobs locked for more than five minutes;
- aggregate counts by template/status; and
- delete only SENT or CANCELED jobs older than an explicitly supplied cutoff
  that is at least 30 days old, with an audited reason.

These commands never decrypt or return the stored message payload.

## CoW Driver OTP templates

`DRIVER_SIGNUP_OTP` and `DRIVER_LOGIN_OTP` require code and expiry; `DRIVER_PASSWORD_RESET_OTP` also requires `challenge_id`. `DRIVER_SIGNUP_OTP` is no longer enqueued (Drivers are created by CPO staff) but stays in the catalogue. The other two are enqueued through the canonical enqueue operation with the Driver CPO as context and are excluded from Platform mail metrics. Only `DRIVER_PASSWORD_RESET_OTP` shows its `challenge_id` (as the recovery ID) and carries a link, and the link only when `DRIVER_PASSWORD_RESET_URL_TEMPLATE` is set. Migration 000084 owns the widened database catalogue. See `contracts/api/cow-driver-authentication.md`.
