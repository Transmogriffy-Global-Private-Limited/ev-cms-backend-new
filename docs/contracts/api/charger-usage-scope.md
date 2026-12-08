# Charger usage scope (CoW slice 11a)

Status: live. Migration `000092_charger_usage_scope`. OpenAPI operation count unchanged (schema fields and error codes only).

## Why

Some chargers are built for CoW vans and must never serve a hub; some hub chargers must never go into a van. The CPO tags each charger when registering it.

| `usage_scope` | Hub | CoW Unit | Customer hub network |
| --- | --- | --- | --- |
| `ANY` (default, every existing charger) | yes | yes | yes (when on a visible hub) |
| `HUB_ONLY` | yes | never | yes (when on a visible hub) |
| `COW_ONLY` | never | yes | never |

The database enforces it (`chk_chargers_usage_scope`, `chk_chargers_usage_scope_hub_only`: HUB_ONLY is never MOBILE, `chk_chargers_usage_scope_cow_only`: COW_ONLY has no hub and is never customer-visible). Every existing charger becomes `ANY`, so nothing changes for it. DOWN refuses once any charger is tagged `HUB_ONLY` or `COW_ONLY`.

## API changes (existing routes; no new operations)

| Route | Change |
| --- | --- |
| `POST /api/v1/cpo/chargers` (register, multipart `data`) | Optional `usage_scope` (`ANY` default, case-insensitive). 400 `invalid_usage_scope`. 409 `charger_cow_only` when `COW_ONLY` is combined with `hub_id`. |
| `PATCH /api/v1/cpo/chargers/{charger_id}` (edit, multipart `data`) | Optional `usage_scope`. It must fit where the charger is now: 409 `charger_on_hub` (COW_ONLY while on a hub or customer-visible), 409 `charger_in_cow_unit` (HUB_ONLY while in a live CoW Unit), 409 `charger_cow_only` (hub_id on a COW_ONLY charger, or hub_id together with COW_ONLY). Audit `changed_fields.usage_scope`. |
| Charger responses (`Charger` schema: register, edit, detail, list, status) | New `usage_scope` and read-only `deployment_mode` (`FIXED` / `MOBILE` = in a live CoW Unit). |
| `POST /api/v1/cpo/hubs` with `charger_ids`, `PUT /api/v1/cpo/hubs/{hub_id}/chargers/{charger_id}` | 409 `charger_cow_only` for a COW_ONLY charger (beside the existing `charger_mobile`). |
| `PATCH /api/v1/cpo/chargers/{charger_id}/customer-visibility` | No change: a COW_ONLY charger has no hub, so it already answers `charger_hub_required`. |
| `GET /api/v1/cpo/cow/pairable-chargers` | HUB_ONLY chargers are no longer listed; items carry `usage_scope`. |
| `POST /api/v1/cpo/cow/units`, `PATCH /api/v1/cpo/cow/units/{unit_id}` (pair or swap charger) | 409 `charger_hub_only` for a HUB_ONLY charger. Unit `charger` block carries `usage_scope`. |
| Unit retire / charger swap | Unchanged: the old charger returns to FIXED and keeps its tag (a COW_ONLY charger then simply waits for the next Unit). |
| Customer app, hub section | No change. Every hub-section route needs a customer-visible charger on a customer-visible hub, which a COW_ONLY charger can never be, so it never appears there and its ID answers 404 like an unknown charger. |

## Screens and clients to update (list for the portal / app teams)

1. **CPO portal, Register charger form**: add a "Usage" choice (Hub and CoW / Hub only / CoW only), default "Hub and CoW". When "CoW only" is picked, hide or disable the Hub picker.
2. **CPO portal, Edit charger form**: same choice; show the 409 messages (`charger_on_hub`, `charger_in_cow_unit`, `charger_cow_only`) as inline errors.
3. **CPO portal, Charger list and detail**: show the tag and "In CoW Unit" when `deployment_mode` is `MOBILE`. Optional server filter `?usage_scope=` (CPO API team, see below).
4. **CPO portal, Hub create / Hub "add chargers" picker**: leave COW_ONLY chargers out of the picker (or show them disabled); handle 409 `charger_cow_only`.
5. **CPO portal, Charger "assign to hub"**: handle 409 `charger_cow_only`.
6. **CPO portal, CoW Unit creation and Unit edit (charger swap)**: the charger picker uses `GET /cpo/cow/pairable-chargers`, which now leaves out HUB_ONLY chargers; show the tag on each item; handle 409 `charger_hub_only`.
   The picker can pass `include_paired=true` to also list chargers already paired in a live Unit (`in_unit: true`, `unit` summary populated).
7. **CPO portal, CoW Unit detail / fleet board**: show the charger's tag (from the Unit `charger` block).
8. **SuperAdmin views of chargers**: nothing required; the field appears where the charger model is returned.
9. **Customer app and Driver app**: nothing for the tag itself. The CoW charger page after scanning a Unit's QR comes with Fixed charging, see `cow-fixed-charging.md`.

## CPO API team (done)

`GET /api/v1/cpo/chargers` accepts `usage_scope` (one of `ANY`, `HUB_ONLY`, `COW_ONLY`, case-insensitive; `400 invalid_usage_scope` otherwise) to filter the list via `chargers.usage_scope = ?`, and documents the query parameter and error code in OpenAPI. Operation count unchanged.
