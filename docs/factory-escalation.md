# Evidence-Bound Factory Escalation & Operator Guide

Run `planfi guide factory-escalation` (or `planfi --json guide factory-escalation`) to read this guide offline from any installed binary. This deployment-agnostic guide defines the operator and cross-repo verification contract for PlanFi's evidence-bound review/CI escalation engine (`ADR-0001`, `factory-escalation/v1`, `factory-adjudication/v1`, `p0-diagnostics/v1`, `operator-resume-command/v1`).

## 1. Control-Plane Ownership Boundary

- **`planfi-cli` (`internal/factorycontrol`, `cmd/factory-control`):** Pure, read-only deterministic attribution, retry/adjudication budget evaluation, `priority:p0` gate diagnostics, and portable `escalation-golden-corpus/v1` fixtures. Zero runtime dependency from `cmd/planfi`.
- **External orchestrator / live controller:** Durable epoch state, action-key reservation, worker dispatch, label writes, `/resume` webhook handling, and deployment-specific rollout controls.

## 2. Offline Replay & Live Read-Only Evaluation

Run `cmd/factory-control evaluate-escalation` offline against a saved snapshot/golden fixture or read-only against GitHub:

```sh
go run ./cmd/factory-control evaluate-escalation \
  --fixture internal/factorycontrol/testdata/escalation/v1/incident.input.json \
  --include-p0 \
  --format json
```

Supported flags:
- `--fixture FILE` or `--repo OWNER/REPO` (mutually exclusive; strictly read-only, `"dry_run": true`)
- `--api-url URL`: optional GitHub REST API base URL override
- `--issue N`: filter output to one issue (exits `2` if `#N` is absent from the snapshot)
- `--epochs FILE`: optional `controller-observation-export/v1` JSON file
- `--policy FILE`: optional custom `EscalationPolicy` JSON file (overrides default `adaptive-v3` budgets)
- `--include-p0`: attach `p0-diagnostics/v1` gate diagnostics
- `--format json|markdown` and `--output FILE`: deterministic JSON or redacted/escaped Markdown output
- `--fail-on-deadlock`: exit `2` only when complete same-snapshot evidence confirms a `deadlocked` `priority:p0` gate

### Exit Codes

| Exit Code | Meaning |
| --- | --- |
| `0` | Well-formed diagnostic emitted, including `indeterminate` evidence or `indeterminate` P0 gate states. |
| `1` | Unreadable/missing input file (`--fixture`, `--policy`, `--epochs`), output write error, or total GitHub fetch failure. |
| `2` | Invalid CLI flags, invalid policy/schema, unknown `--issue N`, or confirmed `deadlocked` P0 gate with `--fail-on-deadlock`. |

## 3. Evidence Gaps, `indeterminate` States & Redaction

- **Fail-closed on incomplete observations:** Missing, truncated, stale, or mismatched controller/GitHub observations yield `evidence_status: "indeterminate"`, named `missing_evidence[]`, and JSON `null` for unknown counts rather than fabricating zeros or triggering automatic escalation.
- **Independent review invariant:** `review_waived` is **always `false`** on every `factory-escalation/v1` decision row and provenance record. Any request to waive independent review routes immediately to `escalate_needs_human` under `security_or_irreversible_gate`.
- **Financial & security boundaries:** `product_or_financial_ambiguity` and `security_or_irreversible_gate` escalate immediately on bounce 1 with verified provenance; routine `implementation_defect` and `ci_or_test_defect` failures use bounded retries.
- **Redacted & bounded findings:** All `actionable_findings` are secret-redacted, ANSI-stripped, bounded in count and byte length, and Markdown/HTML-escaped in rendered reports.

## 4. Default `adaptive-v3` & Custom Policy Budgets

Default `adaptive-v3` budgets:
- `max_corrective_retries`: `2`
- `max_adjudication_cycles`: `1`
- `max_pr_lifecycles_per_epoch`: `3`

Operators may supply any validated custom policy via `--policy FILE` (all budgets must be positive integers `>= 1`). Transient infra/quota failures route to `retry_transient` consuming `0` corrective retries and `0` bounces. Duplicate or out-of-order replays of already-reserved attempts emit `routing_action: "none"` with `reason_code: "already_reserved"`.

## 5. Operator `/resume` Command Contract (`operator-resume-command/v1`)

To reset an escalation epoch cleanly without affecting sibling issues or unreviewed commits, authorized operators post a targeted `/resume` command bound to the exact target state:

- **PR-backed target:** `/resume issue=N pr=M epoch=E head=FULL_SHA`
- **PR-less target:** `/resume issue=N pr=none epoch=E head=none`

Separate operator actions (such as independent adjudication verdicts, manual label edits, or `needs-human` triage comments) remain distinct from `/resume` CAS epoch resets.

## 6. Staged Rollout, Shadow Mode & Rollback Protocol

1. **Cross-repo contract parity:** Verify the external orchestrator passes every fixture in `internal/factorycontrol/testdata/escalation/v1/` against pinned `SHA256SUMS`.
2. **Shadow soak (`>= 2` scheduler ticks):** Run the live controller in shadow mode comparing legacy vs. canonical attribution and verifying zero unintended escalations or false deadlocks.
3. **Read-only pre-resume verification:** Run `evaluate-escalation --repo OWNER/REPO --include-p0` before lifting holds to confirm `active_runnable` or explicit operator actions for every blocked P0 item.
4. **Rollback:** If any controller parity discrepancy appears during rollout, switch back to shadow/observation mode or revert the controller release while preserving append-only event logs and open pull requests untouched.
