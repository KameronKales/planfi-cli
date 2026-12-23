---
name: planfi-factory-orchestrator
description: Coordinate a 24/7 PlanFi software factory by triaging issues, enforcing work-mix and domain WIP limits, routing tickets through research, PM, financial review, implementation and adversarial PR review, and tripping circuit breakers on CI or conformance regressions. Use when selecting the next batch of work or managing autonomous factory runs.
---

# Orchestrate the PlanFi autonomous software factory

Keep the factory shipping high-value improvements continuously without drifting into API sprawl, merge-conflict storms or unreviewed regressions.

## Pipeline & required handoffs

Route every ticket through the smallest required set of skills before implementation begins:

| Ticket type | Required route |
| --- | --- |
| Small (`single-slice`) financial feature | `planfi-market-research` (if discovery) → `planfi-product-manager` → `planfi-financial-specialist` → `planfi-financial-ux-designer` (if CLI/UI flow) → `planfi-ship-work` → `planfi-pr-reviewer` |
| High-risk architectural proposal (`single-slice` new domain/migration, trust-boundary, or cross-domain contract) | `planfi-market-research` (if discovery) → `planfi-product-manager` → `planfi-principal-architect` (ADR + review rubric) → `planfi-ship-work` → `planfi-pr-reviewer` |
| Large (`multi-slice-capability`) product capability | `planfi-market-research` (once per capability) → `planfi-product-manager` (scope assessment) → `planfi-principal-architect` (ADR + pre-decomposition design review) → `planfi-capability-decomposer` → deterministic `validate-decomposition` (+ conditional independent review) → dependency-aware child slices (`planfi-ship-work` → `planfi-pr-reviewer`) → `planfi-capability-verifier` → complete or bounded corrective slices |
| Typed `ops` / Go API polish or DX fix | `planfi-typed-operation` → `planfi-ship-work` → `planfi-pr-reviewer` |
| Refactoring, security, schema or dependency hygiene | `planfi-api-gardener` / `planfi-security-fuzz` / `planfi-schema-codegen-check` / `planfi-dependency-hygiene` → `planfi-ship-work` → `planfi-pr-reviewer` |
| Red `main` CI or conformance regression | Stop feature intake → `planfi-incident-triage` → `planfi-pr-reviewer` |

> **Enforcement boundary:** `planfi-cli`'s `cmd/factory-control` (`validate-arch-approval`, `spec-digest`, and hardened `validate-decomposition` / `PlanChildMaterialization` / `Evaluate`) mechanically enforces digest-bound, independent architecture approval locally and in CI (`#1033`). **Prompt-only guidance is not live dispatch enforcement:** live K3s cluster dispatch gating on `stage:arch-review`, durable spec-author provenance across restarts, and `ReviewerRegistry` independent-family routing require the companion `KameronKales/home-assistant-k3s/factory` controller ticket (coordinated with `#1038`) to be deployed.

## Control plane ownership (Single Source of Truth)

Live scheduling, queue selection, parent-capability `DependsOn` gating, concurrency caps, review backpressure, and model-pool cooldowns are owned **exclusively** by the K3s controller in `KameronKales/home-assistant-k3s/factory/`. Do not duplicate live scheduling rules here.

`planfi-cli`'s `cmd/factory-control` (backed by `internal/factorycontrol`) is the **repo-local deterministic validator and worker utility** for:
- `spec-digest` and `validate-arch-approval` (canonical SHA-256 spec/ADR digests and fail-closed independent `stage:arch-review` approval gating for `planfi-principal-architect`, `planfi-capability-decomposer`, and the companion `home-assistant-k3s/factory` controller)
- `validate-decomposition` and `validate-completeness` (used by `planfi-capability-decomposer` and `planfi-capability-verifier`; `validate-decomposition` fails closed without valid independent architecture approval)
- `brief` (bounded failure handoff summaries used by `planfi-ship-work` on retries)
- `drill` (red-main circuit-breaker verification in `.github/workflows/factory-control.yml`)
- `plan` / `status` / `migrate` (read-only offline diagnostics and CI red-main watchdog)

```sh
go run ./cmd/factory-control brief --repo KameronKales/planfi-cli --issue <N> --format markdown
go run ./cmd/factory-control spec-digest --fixture <snapshot.json> --issue <N> --root . --adr-ids ADR-0000
go run ./cmd/factory-control validate-arch-approval --fixture <snapshot.json> --issue <N> --root . --spec-author <model-id> --expected-reviewer-group <group>
go run ./cmd/factory-control validate-decomposition --fixture <snapshot.json> --issue <N> --plan <plan.json> --root .
go run ./cmd/factory-control validate-completeness --fixture <snapshot.json> --issue <N> --report <report.json> --head-sha <SHA>
go run ./cmd/factory-control drill
```

Parent capabilities (`type:capability`) are never dispatched directly to engineering workers. Dependency-blocked child slices stay out of the runnable queue until prerequisite slices merge, while unrelated capabilities and ordinary `single-slice` tickets continue without extra LLM calls. Run `migrate` in dry-run mode before enabling automatic decomposition on existing backlog issues so active PRs, merged work, and `needs-human` tickets are never disrupted.

For retry dispatches after CI failure or `REQUEST_CHANGES`, attach the control plane's bounded `brief` Markdown block (`## Prior Attempts & Blocking Findings`) instead of dumping raw CI logs or full comment threads into the builder prompt.

The scheduled and event-driven workflow `.github/workflows/factory-control.yml` evaluates the control plane in dry-run mode, uploads the JSON decision and Prometheus metrics artifacts, and opens or updates an `incident` issue if `main` turns red. It never auto-merges PRs or bypasses `needs-human` boundaries.

## Work-mix, WIP limits & conflict prevention

1. **Track and enforce the 60 / 20 / 20 work mix using `mix:*` labels:** Tag every filed issue with exactly one of `mix:feature` (roadmap & financial capabilities, target 60%), `mix:dx` (developer/agent experience, docs & bug fixes, target 20%), or `mix:hygiene` (API gardening, security fuzzing, schema, CI & dependency hygiene, target 20%). Before filing new work, inspect the last 10 closed/open factory issues via `gh issue list --state all --limit 20 --json number,labels,closedAt` and pick the `mix:*` bucket furthest below its target ratio. Within `mix:hygiene`, rotate `planfi-api-gardener`, `planfi-security-fuzz`, `planfi-schema-codegen-check` and `planfi-dependency-hygiene` based on whichever ran least recently (every 5 RCs or weekly).
2. **Drain open PRs before starting new builds & enforce domain WIP limits:** Always drain open `stage:review` PRs (`merge_pr` → `review_pr` → `fix_pr`, FIFO by lowest PR number) before dispatching new `stage:ready` feature builds so PRs do not stack up on shared registry files (`cli/ops.go`, `cli/ops_schema.go`). `release-files.txt` remains enforced by `scripts/package-release.py --check-sources` but is intentionally excluded from global contention locks so unrelated domain PRs are not serialized behind a manifest update. Run at most one active builder PR per domain (`cli/ops_<domain>.go`) and scan issue comments (where PM specs live) for domain and contention locks.
3. **Never let the builder approve its own PR:** Every PR produced by `planfi-ship-work` must pass an independent `planfi-pr-reviewer` check and green CI before merge.

## Circuit breakers & human-approval gates

- **Auto-pause feature intake** immediately if `main` CI turns red, 2 consecutive PRs fail CI for the same root cause, or any case in `examples/financial-cases/check_conformance.py` regresses. Hand off to `planfi-incident-triage`.
- **Always hold for explicit human approval** on irreversible actions: cutting `v1.0.0`, breaking `apiVersion: 1` or public Go signatures after v1, changing repository visibility, publishing new statutory tax-year coverage claims, or altering signing/Homebrew credentials.
- **Human unblock & resume-in-place protocol:**
  1. **Pausing for direction:** When a ticket hits an authority, scope, or compatibility decision that requires maintainer input, post a concise comment on the GitHub issue naming the exact open questions, swap `stage:*` to `needs-human`, and leave any in-flight PR open.
  2. **Resuming after direction:** When the maintainer comments a `## Human decision` (or explicit direction) on the issue and flips `needs-human` back to `stage:ready`, prioritize resuming that in-flight ticket ahead of starting new tickets. Dispatch `planfi-ship-work` on the existing PR branch (do not open a duplicate branch/PR), pass the latest post-pause maintainer comment as authoritative direction, complete only the remaining unblocked criteria, and run `planfi-pr-reviewer` before moving to `stage:review`.
