# ADR 0019: CPO-Managed CoW Driver Onboarding

Status: Accepted by the owner on 2026-12-11. Built with migration `000098`.

## Context

CoW Drivers used to sign themselves up in the Driver app, fill in a fixed
application (personal details plus four document types), and wait for CPO
staff to review it (start-review, request-changes, approve, reject, and a
verify or reject step per document). Approval put the Driver on the roster.
In practice a CPO hires its Drivers first and enters them itself, so the
self-service path and the review queue were work with no user.

## Decision

1. CPO staff create Drivers. `POST /api/v1/cpo/cow/drivers` (`cow.drivers.manage`)
   writes the Driver account and the roster row in one transaction. Email is the
   required login ID (unique per CPO); phone is optional.
2. There is no Driver signup, no Driver application and no review. Those 21
   operations are removed. Nothing activates a Driver automatically.
3. Staff never handle a Driver password. A new account has no usable password;
   the Driver sets the first one with the existing forgot-password OTP. The
   reset email carries the code and the recovery ID (`challenge_id`), and a
   link when `DRIVER_PASSWORD_RESET_URL_TEMPLATE` is set. The forgot route
   still returns no challenge in its body (no account enumeration).
4. Active or inactive is a manual staff choice. Create picks the starting state
   (active by default; inactive means SUSPENDED with a reason). After that only
   the existing suspend and reinstate change it. An inactive Driver can sign in
   but cannot start duty.
5. Driver details are optional and kept in `cow_driver_profiles`, edited with
   `PUT /drivers/{driver_id}/details` behind a profile version.
6. Documents are labelled by staff: up to 20 per Driver, a free-text label, an
   optional number and expiry date, a required front file and an optional back
   file, stored encrypted. The four old types (driving licence, EPIC, Aadhaar,
   PAN) stay as optional presets with their number checks; Aadhaar keeps only
   the last four digits. Documents are added and deleted, never edited or
   verified.
7. The old application, document and review tables stay untouched and are no
   longer written. Drivers approved through the old flow keep their roster row
   and `application_id`; accounts left from the old signup with no roster row
   stay unable to start duty. A later cleanup may drop the old tables.
8. One-off exception to the CPO-routes split: the six new CPO routes were built
   in the main line together with their machinery.

## Consequences

- `cow_driver_workforce.application_id` is nullable; a row has either an
  application or a staff activator (`chk_cow_driver_workforce_origin`).
- A binary older than `000098` cannot read a roster row without an
  application, so rolling back the code is safe only before the first
  Driver is created by staff. The `000098` down migration refuses once such
  data exists.
- Driver sign-in depends on working mail delivery for the first password.
