---
name: planfi-pr-reviewer
description: Perform an independent, adversarial pre-merge review of a PlanFi pull request before shipping. Use on every factory or contributor PR to catch API drift, cross-platform traps, missing manifest entries, weak tests and financial or compatibility regressions that self-review misses.
---

# Review a PlanFi pull request before merge

Act as an independent gatekeeper—not the author of the PR. Read the linked GitHub issue, the full PR diff, the Changeset, and the PR's test evidence. Never approve on trust alone; verify risky claims directly against the branch code and tests.

## Context loading & verification efficiency

Load context in this priority order before expanding further:

1. The linked issue specification and numbered acceptance criteria.
2. Parent capability criteria relevant to the slice (when reviewing a `type:slice` PR).
3. The exact PR diff (`gh pr diff`).
4. Changed files and their directly related dependencies.
5. Relevant tests and independent reference calculations.
6. Previous review findings on the PR, if applicable.

Avoid broad unrelated repository traversal or redundant full-repo test runs when targeted package tests, conformance cases, and green CI evidence suffice. Specifically, when GitHub Actions `Contributor checks` (`check-go-coverage`, `check-go-race`, `check-conformance`, `check-policy-release`) is already green on the exact PR head SHA, **do NOT re-run `go build`, `go test ./...`, TS/Python SDK e2e suites, `package-release.py`, or `check-schema-codegen.py` locally**—spend review tokens inspecting the diff, acceptance criteria, edge cases, and targeted reproduction tests only when you suspect a defect. Always expand your investigation when you suspect a cross-cutting correctness, schema, storage, or financial defect—never skip checking a suspected defect to save tokens.

## Review checklist

| Area | What to verify | Common failure modes to catch |
| --- | --- | --- |
| Scope & ticket fit | Diff satisfies every numbered acceptance criterion without unrelated edits or silent scope cuts. For child slices of a parent capability, verify slice completeness, shared contract consistency, and that claimed parent AC coverage is backed by concrete test evidence—do not demand implementation of unrelated sibling slices. | Missing negative/edge tests, unimplemented error codes, unsupported parent AC claims, or silent workarounds. |
| Typed API & money contracts | USD uses `planning.USD`, native currency uses `planning.CurrencyAmount`, unknown vs zero uses `Observation[T]`, field errors carry RFC 6901 `error.pointer` (`contractjson.At`), and `apiVersion: 1` stays backward-compatible. | Raw `float64` leaking into `ops`/`planning`, missing `contractjson.At`, inconsistent revision types, or breaking Go/JSON changes not called out in the Changeset. |
| Schema & catalog alignment | New/edited operations are registered in `cli/ops_schema.go`, wired in `cli/ops.go`, covered in `TestOperationContracts`, and reflected in `docs/operations.md` and `opsUsage`. | Missing `ops schema` registration, unresolvable `-compact` `$ref` URNs, or stale doc tables/counts. |
| Financial & storage integrity | Calculations stay in their owning package; failed/malformed writes roll back atomically; stale revisions return `revision_conflict`; memory, SQLite and PostgreSQL contracts hold. | Partial writes surviving an error, mutated prior observations on rejected import, or unverified calculation changes. |
| Cross-platform & packaging | New distributable source files, docs, examples, skills and fixtures are listed in `release-files.txt`. CLI/test code handles UTF-8 without BOM issues, OS path separators and PowerShell/POSIX quoting. | Forgotten `release-files.txt` entries, hardcoded `/` paths or Unix-only shell assumptions in Windows-executed checks. |
| Evidence & release notes | PR includes actual command outputs for local checks (`go test`, `go vet` / `scripts/pre-push-check.sh`, `package-release.py --check-sources`, `npm run lint:agents` for agent files) plus green GitHub Actions `Contributor checks` (`check-go-coverage`, `check-go-race`, `check-conformance`) when heavy/Python conformance suites are offloaded to CI on `pi1` factory workers, and a Changeset with numerical calculation impact when applicable. | Claimed checks not actually run, or real household data/credentials appearing in fixtures or logs. |

## Output format

Return a structured review with:

1. **Verdict:** `Verdict: APPROVE` or `Verdict: REQUEST_CHANGES` bound to the exact reviewed head commit SHA (machine-checked by `scripts/check-pr-review-gate.py` and `.github/workflows/pr-reviewer-gate.yml`; plain author self-approvals and stale SHAs are rejected). In a single-operator autonomous factory where builder and reviewer share one GitHub login, submit a `COMMENTED` PR review containing both `Independent-Reviewer: <agent/model>` (for example, `Independent-Reviewer: agy/claude-sonnet-5-5-high`) and `Verdict: APPROVE` bound to the head SHA.
2. **Blocking findings:** Exact file path, line range, concrete failure mode and minimal fix required.
3. **Non-blocking suggestions:** Optional follow-ups (never block merge on style nits).
4. **Verification gaps:** Any required check or platform matrix item not yet evidenced on the current head commit.

To enforce this gate in GitHub branch protection rules on `main`, require the `PR reviewer gate / policy` status check (`.github/workflows/pr-reviewer-gate.yml`), which runs the deterministic policy verifier and uploads `pr-review-gate-result.json` on every pull request without requiring external API keys.

If requesting changes, keep every finding reproducible and actionable so the implementing agent can fix and re-verify in one pass. When a blocking finding recurs across PRs, propose a 1-line entry for `docs/factory-learnings.md` or promote it into the automated PR reviewer gate so future sessions catch it deterministically.
