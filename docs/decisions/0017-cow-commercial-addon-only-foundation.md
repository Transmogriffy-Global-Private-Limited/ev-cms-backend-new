# ADR 0017: CoW Commercial Child Add-on, C1 Non-authorizing Foundation

Status: Accepted for C1 (records only, `commercial_enforcement:false`); built and live since 2026-12-01. Commercial enforcement (C2) is not authorized and needs its own ADR.

## Context

Run 1 introduced independently audited CPO technical CoW grant. Existing Plan/Subscription catalog manages manual parent commercial periods but has no CoW terms. Owner decided CoW must be ONLY an add-on to a preexisting base Plan version and/or the existing CPO Subscription. It must not become an independent subscription. The original standalone Django design no longer governs the active implementation.

## Decision for C1

Introduce separate durable, audited child offerings/proposals with parent and period linkage. Preserve immutable published parent versions, existing authorized technical grant and CPO permission pathways. Make four Platform-only operations available for SuperAdmin commercial drafting/review, but do not apply their results to authorization or billing. Explicit field `commercial_enforcement:false` makes shadow status unmistakable. Never silently backfill grants, mark CPOs paid or auto-activate trials.

## Not decided

Plan-level included-vs-paid precedence; direct CPO override authority; money/trial/grace/partial period; external payment evidence and reversal; grandfathering; offboarding active charges; effective-access adoption. These need a separate approved policy/implementation ADR and complete tests before enforcement.

## Safety

A forward-only additive migration with guarded destructive DOWN; per-period link cannot be forged; parent row locks serialize period changes. Normal CMS charging, HAL, core customer, worker state, subscription idempotency and CoW manual enablement are untouched. The proposal layer is inert until a future explicit policy release.
