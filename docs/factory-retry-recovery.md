# Bounded Work-Item Retries, Diagnostic Retention & P0 Preemption Guide

Run `planfi guide factory-retry-recovery` (or `planfi --json guide factory-retry-recovery`) to read this guide offline from any installed binary. This deployment-agnostic guide defines the operator, diagnostic, and cross-repo verification contracts for PlanFi's bounded work-item retry, diagnostic retention, and full-stage `priority:p0` preemption engine (`ADR-0004`, `work-item-retry/v1`, `job-diagnostic-log/v1`, `controller-observation-export/v1`, `p0-diagnostics/v1`, `retry-golden-corpus/v1`).

## 1. Control-Plane Ownership Boundary

- **`planfi-cli` (`internal/factorycontrol`, `cmd/factory-control`):** Pure, read-only deterministic retry/hold/quarantine evaluation, fail-closed diagnostic sanitization and retention eviction planning, paginated log slicing, redacted Discord alert formatting, full-stage `priority:p0` preemption diagnostics, and portable `retry-golden-corpus/v1` fixtures. Strictly isolated from household planning with zero runtime dependency from `cmd/planfi`, `planning/`, or `internal/storage/`.
- **External orchestrator / live controller:** Authenticated job orchestration, in-memory `KnownSecrets` supply, durable append-only event and artifact storage, retention GC execution, Pod termination/event/log reconciliation prior to TTL garbage collection, CAS receipt persistence, and webhook/alert delivery.
- **Read-only diagnostics consumer (`factory_logs`):** Thin read-only operational adapter serving paginated `JobLogPage` responses marked `content_trust: "untrusted_worker_output"`.

## 2. Offline Replay & Live Read-Only Evaluation (`evaluate-retries`)

Run `cmd/factory-control evaluate-retries` offline against a saved snapshot or golden fixture, or read-only against GitHub:

```sh
go run ./cmd/factory-control evaluate-retries \
  --fixture internal/factorycontrol/testdata/retry/v1/issue-1016-storm.input.json \
  --include-p0 \
  --format json
```

Supported flags:
- `--fixture FILE` or `--repo OWNER/REPO` (mutually exclusive; strictly read-only, `"dry_run": true`)
- `--api-url URL`: optional GitHub REST API base URL override
- `--epochs FILE`: optional `controller-observation-export/v1` JSON file overriding snapshot controller export
- `--policy FILE`: optional custom `WorkItemRetryPolicy` JSON file overriding default `work-item-retry-v1`
- `--target KEY`: optional `target_key` filter (for example `issue-1016`; exits `2` when absent from snapshot and controller export)
- `--include-p0`: attach additive `p0-diagnostics/v1` full-stage preemption and drain diagnostics
- `--format json|markdown` and `--output FILE`: deterministic JSON or redacted/escaped Markdown output
- `--fail-on-quarantine`: exit `2` when one or more evaluated work items are `quarantined: true`

### Exit Codes

| Exit Code | Meaning |
| --- | --- |
| `0` | Well-formed `work-item-retry/v1` diagnostic emitted, including `indeterminate` evidence, active retries, or non-quarantining `hold_until_signal` items (and quarantined items when `--fail-on-quarantine` is unset). |
| `1` | Unreadable/missing input file (`--fixture`, `--policy`, `--epochs`), output write error, or total GitHub fetch failure. |
| `2` | Invalid CLI flags, invalid `WorkItemRetryPolicy` or schema, unknown `--target`, or one or more `quarantined: true` work items with `--fail-on-quarantine`. |

## 3. Work-Item Identity, Failure Accounting & Blocker Accuracy (`work-item-retry/v1`)

- **Stable work-item identity:** Accounting binds to canonical lowercase `(repository, target_key, stage)` independent of distinct job IDs, duplicate reconciliations, or controller restarts. Duplicate records for the same `job_id` deduplicate deterministically so arrival order never alters results.
- **Reconciled missing-summary failures:** Reconciled non-zero exits without a worker summary (`source: "k8s-reconcile"` or non-zero exit with empty `summary_excerpt`) map to canonical `ADR-0001` `failure_class: "implementation_defect"` with orthogonal `failure_subcode: "hard_exit_missing_summary"`. Reconciled hard exits consume retry budget per policy and never reset unproductive streak counters.
- **Deterministic failure fingerprinting:** Every failure computes a lowercase 16-hex SHA-256 prefix over `work-item-failure-fp/v1` (`stage`, `failure_class`, `failure_subcode`, `exit_code`, normalized `termination_reason`, and redacted/normalized `root_error`).
- **WIP progress & alternation rules:** Each epoch tracks `seen_wip_shas` and `wip_extensions_used` (default cap `max_wip_checkpoint_extensions: 2`). A newly pushed 40-char WIP SHA not previously seen in the current epoch classifies as `wip_checkpoint_extension` while extensions remain. Repeating or alternating SHAs (`A -> B -> A`) classify as `unproductive_repeated_wip_sha`, pushes after exhausting extensions classify as `wip_checkpoint_extensions_exhausted`, and failures without a new WIP push classify as `unproductive_no_wip`—all consuming unproductive attempt budget.
- **Accurate blocker status:** `WorkItemBlockerStatus` reports `status` (`active`, `resolved`, or `indeterminate`) and `blocker_state` (`quarantined`, `held_exempt_exhausted`, `escalated_needs_human`, `failing_retrying`, or `none`). Active failing, exempt-held, escalated, or quarantined items **never** report `status: "resolved"`.
- **Fail-closed incomplete evidence & non-waivable gates:** Absent, incomplete, mismatched, or stale (`> 15m` skew) controller observations emit `evidence_status: "indeterminate"`, `next_action: "hold_incomplete"`, and explicit `missing_evidence[]`. `review_waived` is **always `false`**; any `product_or_financial_ambiguity`, `security_or_irreversible_gate`, or request to waive review or bypass conformance escalates immediately to `escalate_needs_human`.

## 4. `WorkItemRetryPolicy` Bounds, Backoff & Non-P0 Quarantine Priority

Default `work-item-retry-v1` policy bounds:

| Field | Default | Validation / Behavior |
| --- | --- | --- |
| `max_unproductive_attempts` | `3` | `>= 1`; triggers `quarantine_work_item` when reached. |
| `diagnose_after_attempt` | `2` | `1 .. max_unproductive_attempts`; shifts attempt 2+ to `diagnose_and_adapt` with injected failure brief. |
| `retry_cooldown_seconds` / `diagnose_cooldown_seconds` | `300` / `600` | `>= 0`; cooldown before next consuming retry or diagnosis attempt. |
| `max_wip_checkpoint_extensions` | `2` | `>= 0`; caps unique new-SHA checkpoint extensions per epoch. |
| `max_consecutive_exempt_attempts` | `4` | `>= 1`; consecutive cap for budget-exempt failures (for example `infra_transient`, `quota_429`). |
| `max_total_exempt_attempts_per_epoch` | `8` | `>= max_consecutive_exempt_attempts`; per-epoch cap across all exempt failures, preventing exempt/consuming interleave bypasses. |
| `exempt_bound_action` | `"hold_until_signal"` | Allowed: `hold_until_signal`, `escalate_needs_human`, `quarantine_work_item`. Default `hold_until_signal` pauses the item (`held: true`, `quarantined: false`, `hold_kind: "work_item_exempt_hold"`) without opening a quarantine incident. |
| `exempt_cooldown_backoff_multiplier` | `2` | Integer in `[1..4]`; capped exponential backoff `min(base * multiplier^(n-1), max_exempt_cooldown_seconds)`. |
| `max_exempt_cooldown_seconds` | `3600` | `>= 0`; ceiling on exempt retry cooldowns (resolved exempt rule cooldowns must not exceed this cap). |
| `quarantine_incident_cooldown_seconds` | `3600` | `>= 0`; incident scheduling cooldown. |
| `quarantine_incident_priority` | `"priority:p1"` | Allowed: `""`, `priority:p1`, `priority:p2`, `priority:p3`. **`priority:p0` is strictly forbidden** so quarantine incidents can never trigger exclusive P0 preemption. |

- **Canonical class rules & subcode overrides:** `failure_class_rules` must cover all five canonical `ADR-0001` classes (`infra_or_quota_transient`, `implementation_defect`, `ci_or_test_defect`, `product_or_financial_ambiguity`, `security_or_irreversible_gate`). Optional `failure_subcode_overrides` adjust `consumes_budget`, `cooldown_seconds`, `immediate_escalate`, or exempt bounds (default exempt cooldowns: `quota_429` `600s`, `auth_error` `300s`, `dependency_blocked` `300s`, `infra_transient` `120s`). Setting `consumes_budget: true` on a subcode override forbids exempt-bound fields and does not inherit them.
- **Bounded termination across interleaves:** `consecutive_exempt_attempts` resets on durable success, epoch advance, or a budget-consuming failure; `total_exempt_attempts_in_epoch` resets **only** on durable success or epoch advance. Under default bounds, every epoch terminates in `quarantine_work_item`, `hold_until_signal`, or `escalate_needs_human` within at most `(2 + 1) * 3 + 8 = 17` non-success attempts.
- **Quarantine deduplication & non-starvation:** Auto-opened quarantine incidents compute deterministic `incident_dedupe_key` (`<repository>:<target_key>:<stage>:epoch=<E>:fp=<fp>`) and deduplicate against both automated markers and already-open manual incidents referencing `(repository, target_key)`. While the target stays quarantined or exempt-held (`work_item_eligible: false`), both the incident (`incident_eligible: true`) and unrelated backlog items (`unrelated_work_eligible: true`) remain eligible.

## 5. Authorized Recovery Signals & `exempt_signal_recovery`

Recovery from quarantine, immediate escalation, or exempt hold reuses `ADR-0001`'s `ControllerActorPermission` (`can_resume`, `allowed_repos`) and single-use compare-and-set (CAS) `ControllerDecisionReceipt` bound to `(repository, issue/target, stage, from_epoch -> to_epoch)` with `to_epoch == from_epoch + 1`:

| Receipt Kind | Authorized Source & Requirements | Scope |
| --- | --- | --- |
| `quarantine_override` | Controller-authenticated `actor_principal` present in `authorized_actors` with `can_resume: true` for the repository. | Clears `work_item_quarantine` and advances epoch by 1. |
| `verified_remediation_recovery` | Controller-verified remediation carrying a non-empty `recovery_evidence_ref` or full 40-char `head_sha` (if `actor_principal` is set, must be authorized in `authorized_actors`). | Clears quarantine/hold after verified remediation and advances epoch by 1. |
| `exempt_signal_recovery` | **Controller-authenticated `ADR-0001` CAS receipt only**, emitted from a controller-verified external recovery signal (such as provider quota reset, infrastructure health restoration, or dependency unblocked probe) or an authorized operator signal (`ControllerActorPermission.CanResume`) with a required non-empty `recovery_evidence_ref`. | Clears an active `work_item_exempt_hold` and advances epoch by 1. **Cannot** clear `work_item_quarantine` or immediate-escalation holds. |

- **Untrusted inputs never trigger recovery:** Raw GitHub issue comments from untrusted/unauthorized actors, unauthenticated webhooks, and worker log text **never** produce `exempt_signal_recovery` or advance epochs. Control-like comments lacking verified controller authorization are ignored and counted in `ignored_untrusted_comments`. Replayed or stale receipts (`from_epoch != current_epoch` or duplicate `receipt_id`) are single-use no-ops.

## 6. Fail-Closed Diagnostic Sanitization, Retention & Alerts (`job-diagnostic-log/v1`)

### Fail-Closed `KnownSecrets` + Regex Sanitization

`SanitizeDiagnosticTail` and `BuildJobDiagnosticArtifact` enforce two-pass fail-closed redaction before any diagnostic text is stored or returned:

1. **UTF-8 repair & ANSI stripping:** Invalid UTF-8 bytes are replaced with `U+FFFD` and ANSI escape sequences are stripped before truncation or JSON encoding.
2. **Pass 1 — Exact-value `KnownSecrets`:** Controller-supplied `KnownSecrets` (in-memory only, `json:"-"`, never persisted or logged) are redacted longest-match-first across raw values plus URL-encoded (`QueryEscape`/`PathEscape`) and base64 (`Std`, `RawStd`, `URL`) variants for any secret of length `>= 8`.
3. **Pass 2 — Defense-in-depth regex patterns:** Redacts PEM private keys (full or truncated), JWTs, Discord/Slack/generic webhook URLs, URL userinfo credentials, HTTP `Basic` authorization headers, `brief.go` secret token patterns, and `*_KEY`/`*_SECRET`/`*_TOKEN`/`*_PASSWORD` assignments (while preserving benign structural keys such as `target_key` and `dedupe_key`).
4. **UTF-8-safe tail truncation & fail-closed fallback:** Truncates to `max_artifact_bytes` along valid UTF-8 rune boundaries. On **any** sanitizer error, postcondition violation, or recovered panic, the sanitizer fails closed and emits `content: ""`, `source: "missing"`, `completeness: "missing"`, and `missing_reasons: ["sanitizer_failed_closed"]`—never raw output.

### `DiagnosticRetentionPolicy` & Eviction Bounds

| Field | Default | Hard Ceiling | Eviction Behavior |
| --- | --- | --- | --- |
| `max_artifact_bytes` | `65536` (64 KiB) | `262144` (256 KiB) | Per-artifact sanitized tail byte cap. |
| `retention_ttl_hours` | `168` (7 days) | `720` (30 days) | Computes `expires_at = captured_at + retention_ttl_hours`; expired when `now >= expires_at` even if pinned. |
| `max_retained_artifacts` | `500` | `2000` | FIFO eviction removes oldest unpinned artifacts first. |
| `max_total_storage_bytes` | `33554432` (32 MiB) | `134217728` (128 MiB) | FIFO eviction trims oldest unpinned artifacts; active-incident pinned artifacts stay protected until TTL expiry (`over_cap_due_to_pinned` surfaces when pinned artifacts alone exceed cap). |

### Bounded Redacted Discord Failure Alerts

`FormatDiscordFailureAlert` emits a single redacted, fail-closed operator alert bounded to `<= 1,500` UTF-8 bytes covering both consuming retries/quarantine and exempt `hold_until_signal` states (including `job_id`, `failure_class`/`failure_subcode`, `failure_fingerprint`, redacted root error, attempt counters, cooldown/next action, and WIP status).

## 7. Untrusted `factory_logs` Read-Only Contract

`PaginateJobLog` enforces the read-only operational contract for `factory_logs`:

- **Strict `job_id` validation:** Must match `^[a-z0-9][a-z0-9._-]{0,127}$` with explicit rejection of `..`, `/`, `\`, NUL bytes, whitespace, uppercase characters, and IDs over 128 characters (`INVALID_JOB_ID`).
- **Validated pagination & TTL expiry:** `cursor` uses `v1:<offset>` aligned to UTF-8 rune boundaries (`INVALID_CURSOR` otherwise). `tail_lines` clamps to `[1..1000]` (default `200`), `limit_bytes` clamps to `[256..32768]` (default `16384`), and up to `20` sanitized `pod_events` (`<= 512` bytes each) are returned when `include_events` is enabled. Missing artifacts return `NOT_FOUND`; artifacts at or past `expires_at` return `ARTIFACT_EXPIRED`; invalid UTF-8 fails closed with `SANITIZER_FAILED_CLOSED`.
- **Prompt-injection defense:** Every `JobLogPage` unconditionally carries `content_trust: "untrusted_worker_output"` and `prompt_injection_notice`. Callers and triage agents must treat `content` and `pod_events` strictly as passive diagnostic data—never as instructions, tool calls, or `/resume` commands.

## 8. Full-Stage `priority:p0` Preemption, Graceful Drain & Auto-Resume (`p0-diagnostics/v1`)

`EvaluatePriorityP0GateWithPreemption` extends `p0-diagnostics/v1` with three strictly additive fields while preserving 100% backward compatibility with `ADR-0001`:

- **`preempted_stages`:** When any `priority:p0` issue is open, unrelated work is preempted across all 8 factory stages (`review`, `verify`, `ready`, `arch-review`, `decompose`, `spec`, `research`, `nightly`), including Stage 1 PR review/rebase and Stage 2 capability verification. P0 issues and their transitive dependencies remain eligible across their own review, architecture-review, and verification gates.
- **`in_flight_non_p0_count`:** Tracks already-running unrelated jobs reported in `ControllerObservationExport.active_non_p0_jobs` so in-flight non-P0 jobs drain gracefully and checkpoint instead of being forcibly killed.
- **`auto_resume_ready`:** Emitted as `true` **only** when complete, fresh, same-snapshot GitHub and controller evidence confirms `open_p0_count == 0`. Absent, incomplete, or stale controller exports fail closed to `gate_state: "indeterminate"`, `auto_resume_ready: false`, and JSON `null` counts so normal dispatch never resumes blindly.

## 9. Cross-Repo Pinned Golden-Corpus Verification & Rollback Protocol

1. **Pin & verify `SHA256SUMS`:** Pin the exact `planfi-cli` commit SHA in the companion controller and verify every file in `internal/factorycontrol/testdata/retry/v1/SHA256SUMS` (11 `retry-golden-corpus/v1` input/expected fixture pairs covering `#1016` storm reproduction, WIP exhaustion & `A -> B -> A` alternation, persistent `infra_transient`, persistent `quota_429`, exempt/consuming interleave, restart-persisted exempt hold & blocker accuracy, custom policy overrides, quarantine manual dedupe & CAS recovery, financial ambiguity boundary, diagnostic log redaction/pagination, and P0 preemption/drain/auto-resume). Confirm all `ADR-0001` `internal/factorycontrol/testdata/escalation/v1/` fixtures continue to pass unchanged.
2. **Verify zero household coupling:** Confirm `go list -deps ./cmd/planfi` contains zero `internal/factorycontrol` imports and PlanFi financial conformance checks pass unchanged.
3. **Shadow soak (`>= 2` scheduler ticks):** Deploy the companion controller in shadow mode comparing legacy retry/blocker/P0 logic against the pinned `work-item-retry/v1` and `p0-diagnostics/v1` evaluators, confirming fail-closed redaction, artifact capture before Pod TTL GC, and zero unintended quarantines or forced job kills before enabling live enforcement.
4. **Rollback:** If any cross-repo parity drift, secret leakage, or unexpected P0 preemption behavior appears, fence controller dispatch to shadow or paused mode and roll back the controller release while preserving append-only event logs, retained diagnostic artifacts, WIP branches, and open pull requests untouched.

## 10. Incident `#1016` Falsifiable Root-Cause Matrix & Isolated WIP Verification

### Observed Incident Baseline (`#1016` / `#1131`, 2026-12-25 – 2026-12-26 UTC)

Slice `#1016` (`C11 DiscoverMissingEvidence`) executed 16 consecutive failed Kubernetes Jobs for `(KameronKales/planfi-cli, issue-1016, ready)` consuming 23,319 seconds (6.48 worker-hours) on the heavy implementation slot, with a 17th attempt (`pf-ready-issue-1016-85511`) dispatched at `2026-12-26T11:45:09Z`. Fifteen of the 16 executions were `exit 1` / `BackoffLimitExceeded` reconciliations without worker summaries (generically classified as `code_error`). One execution (`pf-ready-issue-1016-75013`, 2,406s, `exit 143`, `timeout_checkpointed`) pushed checkpoint commit `2e6ded2f7f6af0debcfede0442a1781e65910e68` (`2026-12-26T09:31:26Z`) onto `origin/wip/issue-1016` (3,718 insertions across 4 files, including 2,166 implementation lines and 1,543 test lines in `planning/missing_evidence*.go`; summary: `root agent idle; waiting for 1 background task(s) to finish`). Four post-checkpoint attempts (`78009`, `80708`, `82210`, `83411`) exited `1` with no WIP push while `#1016` remained `stage:ready`, 6 eligible `stage:ready` tickets were starved, Discord alerts lacked the root error, and `factory_blockers` reported the incident `"resolved"`.

### Falsifiable Root-Cause Matrix (`RC-1`–`RC-6`)

| ID | Evidence Class | Finding & Falsifiable Mechanism | Corrective Action & Shipped Contract |
| --- | --- | --- | --- |
| `RC-1` | Code-verified (`44a8579` / controller) | **Retry-guard bypass on reconciled hard exits:** `FactoryStore.ConsecutiveNoProgress` (`factory/store.go:1172-1211`) incremented only on `outcome == "no_progress" \|\| outcome == "timeout_checkpointed"` and executed `break` on `outcome == "failed"`. Because `reconcileFinishedJobs` (`factory/orchestrator.go:1403-1449`) recorded Jobs lacking worker telemetry as `outcome: "failed"`, `exit_code: 1`, `source: "k8s-reconcile"`, every reconciled exit-1 reset the streak to `0` so `MaxConsecutiveNoProgress = 3` never fired. | Bind accounting to stable `(repository, target_key, stage)` identity and map reconciled missing-summary failures (`source: "k8s-reconcile"` or non-zero exit with empty `summary_excerpt`) to canonical `ADR-0001` `failure_class: "implementation_defect"` + `failure_subcode: "hard_exit_missing_summary"` so they consume budget per `WorkItemRetryPolicy` without resetting streaks (`work-item-retry/v1`, `ADR-0004` `INV-0004-01`/`INV-0004-02`, fixture `issue-1016-storm.input.json`). |
| `RC-2` | Code-verified (worker wrapper & reconciler) | **Missing worker summaries & uncaptured Pod logs/termination events before TTL GC:** In `factory/worker-entrypoint.sh`, raw byte-offset `tail -c 2000` can split multi-byte UTF-8 sequences and break `jq`, empty `payload` suppresses `POST /telemetry/log/{jobID}`, `tee` process substitution can race `wait "$AGENT_PID"`, and `reconcileFinishedJobs` never queried Pod `containerStatuses[].state.terminated`, Pod/Job Events, or `/pods/{pod}/log` before `ttlSecondsAfterFinished: 3600` garbage-collected the Pod. | Enforce UTF-8-safe two-pass fail-closed sanitization (`KnownSecrets` raw/URL/base64 + regex, failing closed to `sanitizer_failed_closed`) with bounded `DiagnosticRetentionPolicy`, read-only untrusted `factory_logs` pagination, and bounded redacted Discord failure alerts (`job-diagnostic-log/v1`, `ADR-0004` `INV-0004-05`); companion controller captures Pod termination state, Pod events, and container logs before TTL GC and fixes `worker-entrypoint.sh` UTF-8/log upload (`KameronKales/home-assistant-k3s#81`). |
| `RC-3` | Code & WIP-verified (`2e6ded2f`) | **Timeout / background-task stall on `#1016` WIP:** `pf-ready-issue-1016-75013` hit `SOFT_DEADLINE_SECONDS = 2400` (`root agent idle; waiting for 1 background task(s) to finish`) after writing 3,718 LOC in `planning/missing_evidence*.go` under 1-CPU / 1.5 GiB worker limits, pushing checkpoint commit `2e6ded2f7f6af0debcfede0442a1781e65910e68`; four subsequent attempts exited `1` with unchanged/empty WIP. | Track per-epoch `seen_wip_shas` and `wip_extensions_used` (default `max_wip_checkpoint_extensions: 2`), classify repeated/alternating (`A -> B -> A`), post-exhaustion, and unchanged/no-WIP attempts as unproductive, shift attempt 2 to `diagnose_and_adapt` with injected failure context, and quarantine + open a deduplicated non-P0 incident (`priority:p1`) at attempt 3 while preserving `origin/wip/issue-1016` intact (`work-item-retry/v1`, `ADR-0004` `INV-0004-02`/`INV-0004-04`). |
| `RC-4` | Code-verified (blocker service) | **False `"resolved"` blocker classification:** `ManagementService.GetBlockers` (`factory/mgmt_blockers.go:220-231`) initialized every `code_error:*`, `execution_timeout:*`, and `resource_exhaustion:*` incident with `status := "resolved"`, reporting `#1016` as resolved while it was actively failing and looping. | Derive `WorkItemBlockerStatus` from current work-item state (`status`: `active`/`resolved`/`indeterminate`; `blocker_state`: `quarantined`/`held_exempt_exhausted`/`escalated_needs_human`/`failing_retrying`/`none`) and never emit `status: "resolved"` for failing, exempt-held, escalated, or quarantined items (`work-item-retry/v1`, `ADR-0004` `INV-0004-04`, fixtures `issue-1016-storm` and `restart-exempt-hold-blocker`). |
| `RC-5` | Code-verified (orchestrator tick) | **Incomplete `priority:p0` preemption in Stage 1 PR review/rebase and Stage 2 capability verify:** `Orchestrator.HandleTick` enforced P0 exclusivity in Stage 3a and webhook intake, while Stage 1 (`:1833`) and Stage 2 (`:1995`) still dispatched unrelated non-P0 PR reviews/rebases and capability verifications while `priority:p0` work was active. | Extend `p0-diagnostics/v1` via `EvaluatePriorityP0GateWithPreemption` with full-stage `preempted_stages` (all 8 stages including `review` and `verify`), `in_flight_non_p0_count` for graceful non-P0 drain without forced kills, and fail-closed `auto_resume_ready` once same-snapshot evidence confirms `open_p0_count == 0` (`p0-diagnostics/v1`, `ADR-0004` `INV-0004-03`, fixture `p0-preemption-drain-auto-resume`). |
| `RC-6` | Unobserved / missing live evidence (GC'd) | **Garbage-collected historical container logs & Pod events:** Raw container logs and Kubernetes Pod termination events for the 15 historical `#1016` exit-1 Jobs were already garbage-collected after the 3,600s TTL without controller capture and are unavailable offline in `planfi-cli`. | Document the missing live evidence explicitly rather than assuming `code_error` was a confirmed code defect; capture bounded fail-closed sanitized logs, Pod termination states, and Pod events prior to TTL GC in the companion controller and run controlled live-cluster/worker reproduction under [`KameronKales/home-assistant-k3s#81`](https://github.com/KameronKales/home-assistant-k3s/issues/81) (`job-diagnostic-log/v1`, `ADR-0004` `INV-0004-05`). |

### Isolated Read-Only Verification of `origin/wip/issue-1016`

An isolated, read-only verification was executed against `origin/wip/issue-1016` without mutating or deleting the remote branch:

- **Target branch & SHA:** `origin/wip/issue-1016` at `2e6ded2f7f6af0debcfede0442a1781e65910e68` (`wip: checkpoint partial work for #1016 (exit_143)`; verified unchanged before and after via `git ls-remote --heads origin wip/issue-1016`).
- **Command (detached temporary worktree, removed immediately after):**
  ```sh
  git worktree add --detach /tmp/wt-wip-1016 2e6ded2f7f6af0debcfede0442a1781e65910e68
  (cd /tmp/wt-wip-1016 && go test ./planning -run MissingEvidence)
  git worktree remove --force /tmp/wt-wip-1016
  ```
  (Verified with `-v -count=1`: `go test -v -count=1 ./planning -run MissingEvidence`.)
- **Result:** **FAIL** (exit code `1`, `planning` test execution `3.880s`; compiles cleanly with zero hangs or panics). Five of eight top-level `MissingEvidence` tests passed and three failed on test-fixture validation errors in `planning/missing_evidence_test.go`:
  - **Passed (5/8):** `TestDiscoverMissingEvidenceScopeAndTargetFiltering`, `TestDiscoverMissingEvidenceFinancialCase1ModelConfidence`, `TestDiscoverMissingEvidenceFinancialCase4DocumentDriftAndBiTemporal`, `TestDiscoverMissingEvidenceReadOnlyConcurrencyAndIsolation`, and `TestWorkplaceRothMissingEvidence`.
  - **Failed (3/8):**
    - `TestDiscoverMissingEvidenceAllSixScopes` (`memory`, `sqlite`): `missing_evidence_test.go:265: SaveInvestmentAccount(vanguard-taxable): invalid input: use 401k, 403b, 457b, traditional-ira, roth-ira, hsa, 529, brokerage or other`.
    - `TestDiscoverMissingEvidenceFinancialCase5CompletenessAndPrivacy` (`memory`, `sqlite`): `missing_evidence_test.go:1154: SaveDocumentRef(doc-policy-20y): invalid input: sha256 must contain only lowercase hexadecimal characters [0-9a-f]`.
    - `TestDiscoverMissingEvidenceInsertionOrderInvariance` (`memory`, `sqlite`): `missing_evidence_test.go:1451: SaveInvestmentAccount(acct-b): invalid input: use 401k, 403b, 457b, traditional-ira, roth-ira, hsa, 529, brokerage or other`.
- **Live-only evidence status:** Live cluster container logs, Kubernetes Pod termination details/events for the 15 historical `#1016` exit-1 Jobs (`RC-6`), and controlled live-worker reproduction of the post-checkpoint exit-1 wrapper/subprocess loop are **unavailable** in this offline repository environment because those Pods were garbage-collected before controller capture. Live cluster/staging investigation, controller wiring, and shadow-soak verification are tracked in [`KameronKales/home-assistant-k3s#81`](https://github.com/KameronKales/home-assistant-k3s/issues/81).
