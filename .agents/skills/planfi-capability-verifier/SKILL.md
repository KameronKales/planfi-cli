---
name: planfi-capability-verifier
description: Independently verify that a decomposed PlanFi parent capability is complete against its original specification and approved ADR invariants, emitting a machine-readable completeness report and bounded corrective slices for blocking gaps. Use after all required child slices merge and the control plane selects verify_capability.
---

# Verify aggregate PlanFi capability completeness

Run this skill only when all required child slices of a parent capability have merged and the live Factory scheduler (`KameronKales/home-assistant-k3s/factory`) dispatches `stage:verify`. Never declare a capability complete solely because all child tickets are closed.

## Independent verification

Inspect the actual repository implementation, schemas, docs, examples, approved ADRs under `docs/adr/`, and test results at the current `main` commit SHA—do not rely solely on child issue status, PR descriptions, or prior agent summaries. Execute applicable end-to-end scenarios, targeted `go test` suites, and the conformance suite (`examples/financial-cases/check_conformance.py`).

Evaluate across all required acceptance criteria (`AC-*`) and all four architectural dimensions:

- **Approved ADR invariants (`adr_invariant`):** Verify every `INV-NNNN-XX` declared in every approved `ADR-NNNN` (from `docs/adr/` or trusted embedded `planfi-adr-draft` blocks). Confirm no governed ADR has been edited since verification or moved to `Superseded`, `Deprecated`, or `Rejected`.
- **Cross-domain composition (`cross_domain_composition`):** Verify persistence, replay, storage/engine composition, and canonical ownership across affected domains without duplicated calculations or schema drift.
- **Extension use cases (`extension_use_case`):** Verify CLI JSON, Go `planning` API, MCP (`planfi mcp`), and SDK/downstream extensibility rather than overfitting to one screen or hardcoded preset.
- **Trust boundaries (`trust_boundary`):** Verify security, read-only redaction vs. caller authentication/authorization, zero-existence-oracle guarantees, MCP read-only defaults, and exact-cent / `Observation[T]` financial correctness boundaries.

Classify every required parent acceptance criterion as one of: `implemented_and_verified`, `implemented_unverified`, `partially_implemented`, `not_implemented`, or `deferred_or_excluded`.

Classify every `architectural_checks` entry (`id`, `category`, `adr_id` when `category == "adr_invariant"`, `status`, `evidence`, optional `verified_sha` matching `verification_sha`) as one of: `verified`, `partial`, `violated`, `not_verified`, or `deferred_or_excluded`.

## Machine-readable completeness report

Persist a `CompletenessReport` (`<!-- planfi-completeness-report: {...} -->`) bound to both the verified `verification_sha` and the canonical `adr_ids` + `planfi-adr-digest/v1` `adr_digest_sha256` (compute via `go run ./cmd/factory-control spec-digest --fixture <snapshot.json> --issue <N> --root . --adr-ids <ADR-NNNN,...>`), listing `criteria_total`, `criteria_verified`, `criteria_partial`, `criteria_missing`, per-criterion concrete `evidence`, structured `architectural_checks`, any `blocking_gaps`, and any non-blocking `optional_improvements` / `non_blocking_gaps`.

Validate the report deterministically against repo-local ADRs and the parent snapshot:

```sh
go run ./cmd/factory-control validate-completeness --fixture <snapshot.json> --issue <N> --report <report.json> --head-sha <SHA> --root .
```

Use `--adr-dir DIR` to override `<root>/docs/adr`, `--adr-ids CSV` to assert required ADR IDs explicitly, `--expected-adr-digest SHA256` to assert a pinned ADR digest, or `--require-arch-checks` to enforce structural architectural checks even on zero-ADR capabilities.

## Blocking violations vs. optional improvements and escalation

- Never silently remove, redefine, or defer a required parent acceptance criterion, approved ADR invariant (`adr_invariant`), or trust boundary (`trust_boundary`).
- Never downgrade a violated `adr_invariant` (`INV-NNNN-XX`) or `trust_boundary` check to `severity: "non_blocking"`, `non_blocking_gaps`, or `optional_improvements`—`validate-completeness` fails closed with `blocking_violation_misclassified`.
- A `complete` verdict requires zero unresolved `blocking_gaps`, zero partial/missing criteria, concrete `verified` evidence for every required `AC-*`, every `INV-NNNN-XX` of every approved ADR, and at least one `verified` check in each of `cross_domain_composition`, `extension_use_case`, and `trust_boundary`, all bound to the current `head-sha` and current `planfi-adr-digest/v1` SHA-256.
- Optional architectural or DX suggestions (`optional_improvements` or valid `non_blocking_gaps` with `severity: "non_blocking"`) never block a `complete` verdict and flow into `RemediationPlan.NonBlockingFollowUps`.
- When `incomplete`, every non-verified blocking architectural check must have a matching `blocking_gaps` entry (with `category`, `adr_id`, and `remediation_action`):
  - For `remediation_action: "code_fix"` (default), keep the parent capability open and generate narrowly scoped, idempotent corrective child slices (`cap-<N>:fix-inv-<id>-v<attempt>`, `cap-<N>:fix-arch-<id>-v<attempt>`, or `cap-<N>:fix-<ac>-v<attempt>`) bounded by shared limits (`max_verification_attempts`, `max_follow_up_slices`, `max_capability_executions`, `max_capability_duration_seconds`). If any limit is exceeded, escalate the parent capability to `needs-human` with a concise decision request.
  - For `remediation_action: "adr_amendment"`, immediately escalate the parent capability to `needs-human` without generating autonomous code slices—Accepted ADRs are immutable in intent and may only be superseded via explicit maintainer decision (`INV-0000-02`).

## Single-repo enforcement boundary

Repo-local validators (`internal/factorycontrol` and `cmd/factory-control validate-completeness`) own deterministic report validation, ADR invariant extraction, digest freshness, bounded remediation planning, and escalation classification inside `KameronKales/planfi-cli`. Live K3s `stage:verify` worker prompt and post-verify hook wiring (invoking `validate-completeness --root <repo>`, applying `needs-human` on `adr_amendment`, and materializing non-blocking follow-ups) is tracked separately in `KameronKales/home-assistant-k3s/factory` (coordinated with `#1038`).
