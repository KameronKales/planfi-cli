# Architecture-Gate Rollout & Conflict Audit

This guide defines the deployment-agnostic contract for rolling out PlanFi's pre-decomposition architecture approval gate safely—holding new major capability decomposition while preserving already-approved in-flight work unless concrete blocking conflicts exist.

## 1. Control-Plane vs. Repo-Local Ownership Boundary

PlanFi keeps deterministic validation inside the repository and live scheduling inside the external orchestrator:

| Surface | Canonical Ownership |
| --- | --- |
| `planfi-cli` (`internal/factorycontrol`, `cmd/factory-control`, `docs/`) | Deterministic, strictly read-only validators (`spec-digest`, `validate-arch-approval`, `validate-decomposition`, `validate-completeness`, `rollout-audit`), structured marker parsing (`planfi-migration-target`), and deployment-agnostic guides. Zero runtime imports into `cmd/planfi`. |
| External orchestrator / live controller | Live scheduling, webhook handling, project board reconciliation, feature-flag configuration, worker prompts, retry state, and deployment-specific runbooks or rollback commands. |

`rollout-audit` never mutates GitHub issues, pull requests, or live orchestrator state.

## 2. Phased Rollout Model & Abstract Feature-Flag Contract

Avoid blanket shutdowns. Keep `ENABLE_CAPABILITIES=true` throughout every phase so child-slice dependency gating (`sliceBlockedBy`) and non-conflicting already-approved slices continue draining in deterministic order.

### Abstract Feature Flags

| Flag | Values | Role |
| --- | --- | --- |
| `ENABLE_CAPABILITIES` | `true` (invariant) | Keeps capability dependency gating and in-flight slice tracking active throughout rollout and rollback. |
| `HOLD_NEW_DECOMPOSITION` | `false` (default) \| `true` | Scoped hold that defers only `stage:decompose` dispatches (`DECOMPOSITION_HOLD_ACTIVE`) while allowing unblocked `stage:ready`, `stage:review`, `stage:verify`, and `stage:arch-review` work to proceed. |
| `ARCH_GATE_MODE` | `off` (default) \| `shadow` \| `enforce` | Controls mechanical invocation of `validate-arch-approval`: `off` disables the check, `shadow` records would-block telemetry without blocking dispatch, and `enforce` blocks unapproved work and routes cleanly to `stage:arch-review`, `stage:spec`, or `needs-human`. |

### Acyclic 3-Phase Readiness DAG

The rollout auditor evaluates three strictly ordered phases (`RolloutPolicy.SelfIssue` is always excluded from prerequisite lists so a rollout-tracking issue never circularly blocks itself):

1. **`phase0_prereqs` (Validators & Controller Flags Ready)**
   - **Ready when:** Every issue in `phase0_prereq_issues` (excluding `self_issue`) is closed in the snapshot **and** the operator attests `controller_flags_deployed: true`.
   - **Human sign-off required:** `false` (code deployment ships with `HOLD_NEW_DECOMPOSITION=false` and `ARCH_GATE_MODE=off` defaults for zero behavior change).
   - **Repo-wide `priority:p0` timing:** Other open `priority:p0` issues do not block `phase0_prereqs`. Keeping at least one `priority:p0` issue open holds non-P0 queued specs until Phase 1 activates.
2. **`phase1_hold_shadow` (Scoped Hold + Shadow Mode)**
   - **Ready when:** `phase0_prereqs` is ready, zero open `stage:decompose` issues are active, **and** `blocking_conflicts_count == 0`.
   - **Human sign-off required:** `true` (explicit operator decision before toggling live flags).
   - **Activation timing:** Activate `HOLD_NEW_DECOMPOSITION=true` + `ARCH_GATE_MODE=shadow` (keeping `ENABLE_CAPABILITIES=true`) **before** the final repo-wide open `priority:p0` issue closes (`open_priority_p0_count >= 1`). If zero `priority:p0` issues remain open, `rollout-audit` emits a warning note that the non-P0 gate has already lifted.
   - **Emergency hold-only note:** If an operator requires an emergency decomposition hold *without* shadow validation (`HOLD_NEW_DECOMPOSITION=true`, `ARCH_GATE_MODE=off`), only `controller_flags_deployed: true` is required; full Phase 1 (`hold + shadow`) requires `phase0_prereqs` because shadow mode invokes `validate-arch-approval`.
3. **`phase2_enforce` (Enforce Gate + Lift Decomposition Hold)**
   - **Ready when:** `phase1_hold_shadow` is ready, every issue in `phase2_prereq_issues` (excluding `self_issue`) is closed in the snapshot, **and** the operator attests `shadow_soak_verified: true` (confirming zero false positives in shadow-mode telemetry).
   - **Human sign-off required:** `true` (promotes `ARCH_GATE_MODE=enforce` and clears `HOLD_NEW_DECOMPOSITION=false`).

## 3. Structured Migration Declarations, `RolloutPolicy` & `rollout-audit`

### Structured Migration Target Marker

Slices that add a numbered SQLite/PostgreSQL storage migration declare their target file explicitly using a machine-readable HTML comment marker:

```html
<!-- planfi-migration-target: {"file":"024.sql"} -->
```

- **Schema:** `{"file": "024.sql", "version": 24}` (`file` matching `NNN.sql` or positive `version`; if both are supplied they must agree).
- **Trust & Override Semantics:** Parsed from the issue body and strictly trusted comments (`OWNER`, `MEMBER`, or `COLLABORATOR` author association; untrusted associations including `""`, `NONE`, and `CONTRIBUTOR` are ignored). The latest trusted declaration governs, allowing a maintainer remediation comment to retarget an obsolete body declaration (for example, `022.sql` → `024.sql`) and deterministically clear a blocking conflict.
- **`declared` vs. `heuristic` Conflicts:**
  - A structured `planfi-migration-target` marker targeting an already-occupied migration (`<= highest_storage_migration`) or containing invalid/contradictory metadata emits a **blocking** conflict (`confidence: "declared"`, `blocking: true`, `preserve_allowed: false`).
  - When an open in-flight issue has **no** structured marker and mentions an occupied `NNN.sql` file in non-excluded prose (outside `## Out of Scope`, `## Non-Goals`, or `## Exclusions`), `rollout-audit` emits an **advisory** hint (`confidence: "heuristic"`, `blocking: false`, `preserve_allowed: true`) recommending an explicit `planfi-migration-target` declaration.
  - Caller-supplied literal-substring `conflict_rules` default to advisory (`blocking: false`, `confidence: "heuristic"`) unless the policy explicitly marks `blocking: true` (`confidence: "declared"`).

### `RolloutPolicy` JSON Schema

All rollout-specific prerequisites, literal conflict rules, optional checklist documents, and attestations are supplied as input data rather than hardcoded in Go:

```json
{
  "self_issue": 1038,
  "phase0_prereq_issues": [1032, 1033],
  "phase2_prereq_issues": [1032, 1033, 1034, 1035],
  "checklist_doc_path": "docs/architecture-cohesion.md",
  "conflict_rules": [
    {
      "code": "superseded_contract_pattern",
      "pattern": "legacyDigestHelper",
      "exclude_issues": [1040],
      "recommended_action": "align_canonical_descriptors",
      "disposition": "Adopt canonical descriptor table",
      "blocking": true
    }
  ],
  "attestations": {
    "controller_flags_deployed": true,
    "shadow_soak_verified": false
  }
}
```

### Running `cmd/factory-control rollout-audit`

Run offline against a saved snapshot fixture or read-only against a GitHub repository:

```sh
go run ./cmd/factory-control rollout-audit \
  --fixture /path/to/snapshot.json \
  --root . \
  --policy /path/to/rollout-policy.json \
  --checklist-doc docs/architecture-cohesion.md \
  --controller-flags-deployed \
  --format json \
  --fail-on-conflicts
```

CLI flags (`--self-issue`, `--phase0-prereqs`, `--phase2-prereqs`, `--checklist-doc`, `--controller-flags-deployed`, `--shadow-soak-verified`) override matching fields loaded from `--policy`.

- **Output schema:** `"schema": "factory-rollout-audit/v1"`, `"dry_run": true`. Reports never copy raw comment text and escape special Markdown/HTML characters in external issue titles and author names.
- **Exit codes:**
  - `0`: Audit succeeded (and if `--fail-on-conflicts` is set, `summary.blocking_conflicts_count == 0`). Heuristic hints and unenrolled drafts never cause `--fail-on-conflicts` to fail.
  - `2`: Invalid CLI flags, unsupported `--format`, invalid policy rule, **or** `--fail-on-conflicts` is set while `summary.blocking_conflicts_count > 0`.
  - `1`: Snapshot loading, file I/O, or JSON parse failure.

## 4. Label-Driven Ticket Enrollment & Security Policy

1. **No Unlabeled Auto-Dispatch:** Open issues lacking any recognized enrollment label (`stage:research`, `stage:spec`, `stage:arch-review`, `stage:decompose`, `stage:ready`, `stage:review`, `stage:verify`, `needs-human`, `incident`, `type:capability`) must never auto-dispatch an autonomous worker. This protects maintainer drafts and prevents untrusted external issue authors from triggering compute.
2. **Read-Only Surfacing (`unenrolled_issues`):** `rollout-audit` reports all unlabeled open issues with `author`, `author_association`, and `trusted_author` (`true` strictly for `OWNER`, `MEMBER`, or `COLLABORATOR`; fail-closed `false` for empty or untrusted associations).
3. **Explicit Enrollment & Missed-Webhook Reconciliation:** Operators enroll user-created tickets explicitly by applying `stage:research`, `stage:spec`, `stage:ready`, or `needs-human`. Periodic board reconciliation in the external orchestrator heals missed webhooks by syncing labeled open issues into the board without auto-dispatching unlabeled issues.

## 5. Abstract Rollback Contract

Rollback must complete quickly with zero loss of in-flight pull requests or append-only factory state:

1. **Flag rollback:** Set `ARCH_GATE_MODE=shadow` (or `off`) and/or `HOLD_NEW_DECOMPOSITION=false` in the orchestrator configuration and reload the controller.
2. **Binary rollback:** Revert the orchestrator release to the prior known-good artifact if a controller defect is observed.
3. **Durability invariant:** Keep `ENABLE_CAPABILITIES=true` and preserve append-only controller event logs and open pull requests untouched so already-approved slices continue safely without losing dependency ordering.
