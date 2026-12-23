---
name: planfi-capability-decomposer
description: Decompose a large PlanFi multi-slice capability specification into small, dependency-aware, independently shippable vertical slices and validate coverage before materializing child issues. Use only when scope assessment classifies a capability as multi-slice-capability.
---

# Decompose a PlanFi capability into vertical slices

Run this skill only when `planfi-product-manager` classifies a specification as `multi-slice-capability`. Do not invoke it for ordinary `single-slice` tickets.

## Inputs

Read the parent capability's shared research artifact, product specification, numbered acceptance criteria (`AC-*`), repository contracts, and existing implementation. Do not perform additional market research for each child; children inherit the parent research and architectural decisions. Do not rebuild primitives that already exist in the repository.

## Slice contract

Produce a JSON `DecompositionPlan` embedded in the parent capability (`<!-- planfi-decomposition: {...} -->`) where every slice specifies:

- `key`: unique slice identifier within the capability (for idempotent `cap-<N>:<key>` materialization).
- `title` and `outcome`: user-visible or independently verifiable outcome.
- `scope`: exact implementation scope targeting ~150–400 LOC and **at most ~8–10 modified production files (1–2 domains)** so each slice builds, runs targeted tests/conformance, and opens a PR comfortably within 20–25 minutes (well under the factory's 40-minute soft deadline). Split cross-cutting migrations (e.g., touching 20+ structs across multiple domains plus receipts/conformance/SDKs) into 2–3 sequential dependency-ordered slices rather than one mega-slice. Never force an unsafe or incomplete slice purely to hit a LOC target.
- `parent_capability`: parent issue number.
- `acceptance_criteria`: observable slice-level criteria.
- `shared_contracts` and `contract_versions`: shared contracts reused or introduced, with consistent versions across slices.
- `depends_on`: prerequisite slice keys (acyclic). **Prefer parallel DAG branches over strictly linear chains**: only add a `depends_on` edge when a slice truly depends on another slice's Go types, SQLite/PostgreSQL migration number, or shared helper contract. Independent engines, disjoint domains, and separate test/doc targets should fan out in parallel from their shared foundation slice so `factory-control` can schedule non-conflicting work concurrently while another PR is waiting on CI.
- `required_tests`: concrete unit, integration, or conformance tests required.
- `out_of_scope`: explicit exclusions owned by sibling slices or deferred.
- `satisfies_criteria`: parent `AC-*` IDs covered by this slice.

Prefer complete vertical slices over horizontal infrastructure layers. Shared prerequisites are permitted when genuinely necessary, provided they have concrete verification criteria.

## Deterministic validation & conditional review

Verify independent, digest-bound architecture approval (`stage:arch-review`) and validate the decomposition plan deterministically before materializing child GitHub issues:

```sh
go run ./cmd/factory-control spec-digest --fixture <snapshot.json> --issue <N> --root . --adr-ids <ADR-IDs>
go run ./cmd/factory-control validate-arch-approval --fixture <snapshot.json> --issue <N> --root . --spec-author <model-id> --expected-reviewer-group <group>
go run ./cmd/factory-control validate-decomposition --fixture <snapshot.json> --issue <N> --plan <plan.json> --root .
```

`validate-decomposition` and `PlanChildMaterialization` fail closed without a trusted, independent, digest-bound `<!-- planfi-arch-review: {...} -->` `APPROVE` verdict (`arch_approval_missing`, `arch_approval_stale`, `arch_approval_self_approved`, `arch_approval_rejected`, `arch_approval_needs_human`, `arch_approval_invalid`), while grandfathering already-materialized in-flight capabilities so partial restarts remain idempotent. Prompt-only rules are not live dispatch enforcement: live K3s `stage:arch-review` scheduling and dispatch blocking are enforced via the companion `KameronKales/home-assistant-k3s/factory` controller ticket (coordinated with `#1038`).

Fix any decomposition rejection (`missing_ac_coverage`, `circular_dependency`, `duplicate_responsibility`, `undefined_dependency`, `missing_test_requirements`, `missing_outcome`, `unowned_integration`, `contract_conflict`).

When `requires_independent_review` is true (high financial risk, multi-domain/jurisdiction complexity, or >= 8 slices), route the plan for a targeted independent decomposition review before materializing child issues. Materialize child issues idempotently using `PlanChildMaterialization` so retries or restarts never create duplicate children.
