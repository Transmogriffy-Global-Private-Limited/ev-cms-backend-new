# CoW customer availability (customer app)

`GET /api/v1/app/cow/availability` tells the customer app whether to show its
CoW (Charger on Wheels) section for the signed-in customer.

## Request

- `Authorization: Bearer <customer access token>`
- `X-CPO-App-ID: <the CPO app ID the customer signed in with>`
- No body, no query parameters.

## Response

`200 OK`

```json
{ "module": "cow", "available": true }
```

`available` is `true` only when all of these hold at request time:

1. the customer's CPO is `ACTIVE`;
2. the customer is `ACTIVE`;
3. Platform SuperAdmin has switched the CoW module on for that CPO
   (`cpo_module_entitlements`, `module_key = 'cow'`, `enabled = true`).

Otherwise it is `false`. CoW being off is **never** a `403 cow_unavailable`
here; that code stays on the CoW feature routes (for example
`/api/v1/app/addresses`), which use the same check. One CPO's switch never
affects another CPO's customers. Nothing is cached: switching CoW off is
visible on the next call.

## Errors

Only the ordinary customer-session errors apply:

| Status | Code | When |
| --- | --- | --- |
| 400 | `missing_cpo_app_id` | `X-CPO-App-ID` missing |
| 401 | `unauthorized` | missing, expired or revoked token; CPO suspended |
| 403 | `cpo_app_id_mismatch` | app ID is not the customer's CPO |
| 500 | `internal_error` | server fault; retry later |

## Frontend guidance

- Call after login and on app resume; hide the CoW section when `false`.
- If a CoW feature route later answers `403 cow_unavailable`, re-call this
  endpoint and hide the section.
- Do not store the answer beyond the app session.
