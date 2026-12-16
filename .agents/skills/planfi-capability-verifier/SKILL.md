---
name: planfi-capability-verifier
description: Independently verify that a decomposed PlanFi parent capability is complete against its original specification, emitting a machine-readable completeness report and bounded corrective slices for blocking gaps. Use after all required child slices merge and the control plane selects verify_capability.
---

# Verify aggregate PlanFi capability completeness

Run this skill only when all required child slices of a parent capability have merged and the live Factory scheduler (`KameronKales/home-assistant-k3s/factory`) dispatches `stage:verify`. Never declare a capability complete solely because all child tickets are closed.

## Independent verification

Inspect the actual repository implementation, schemas, docs, examples, and test results at the current `main` commit SHA—do not rely solely on child issue status, PR descriptions, or prior agent summaries. Execute applicable end-to-end scenarios, `go test ./...`, and the conformance suite (`examples/financial-cases/check_conformance.py`).

Evaluate across all required dimensions:

- Product completeness and end-to-end user outcomes
- Financial correctness, boundary conditions, and regression safety
- Cross-domain integration, persistence, and replay behavior
- API, SDK, CLI usability, schema consistency, and backward compatibility
- Error and unsupported-input handling, documentation, examples, and promised competitive parity

Classify every required parent acceptance criterion as one of: `implemented_and_verified`, `implemented_unverified`, `partially_implemented`, `not_implemented`, or `deferred_or_excluded`.

## Machine-readable completeness report

Persist a `CompletenessReport` (`<!-- planfi-completeness-report: {...} -->`) bound to the verified `verification_sha`, listing `criteria_total`, `criteria_verified`, `criteria_partial`, `criteria_missing`, per-criterion concrete `evidence`, and any `blocking_gaps` or `non_blocking_gaps`.

Validate the report deterministically:

```sh
go run ./cmd/factory-control validate-completeness --fixture <snapshot.json> --issue <N> --report <report.json> --head-sha <SHA>
```

Rules:
- Never silently remove, redefine, or defer a required parent acceptance criterion to close a capability.
- A `complete` verdict requires zero unresolved blocking gaps, zero partial/missing criteria, and concrete evidence for every required criterion at the current `head-sha`.
- When `incomplete`, keep the parent capability open and generate narrowly scoped corrective child slices (bounded by `max_verification_attempts`, `max_follow_up_slices`, and `max_capability_executions`). If any limit is exceeded, move the parent capability to `needs-human` with a concise decision request. Non-blocking enhancements become ordinary follow-up tickets without blocking completion.
