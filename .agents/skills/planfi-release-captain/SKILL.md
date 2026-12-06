---
name: planfi-release-captain
description: Manage PlanFi release promotion from changeset-release/main through pre-release quality gates, human sign-off boundaries, archive/Homebrew verification and post-release DX loops. Use when evaluating a pending release PR, promoting an RC or preparing a stable v1 release.
---

# Promote and verify a PlanFi release

Bridge the Changesets release PR (`changeset-release/main`) and post-release verification so releases ship reliably in a 24/7 factory without bypassing human sign-off on irreversible milestones.

## Pre-promotion gate

Follow the [candidate dispatch and recovery procedure](../../../docs/releases.md#verify-a-changesets-release-candidate) for the open same-repository release PR. Run `python3 scripts/verify-rc-evidence.py --repo OWNER/REPO --pr NUMBER` from a reviewed checkout. Record the full SHA and Actions attempt URL in the independent review, inspect the case and schema artifacts and configured required checks, and rerun the verifier immediately before promotion. Hold on missing, stale, failed or expired evidence. Refresh the candidate and dispatch a complete run after a head change.

For a worked example, trace the private Changesets candidate through the commit checks and attempt-specific reports recorded on the implementation PR. [Rehearsal candidate](https://github.com/KameronKales/planfi-rc-evidence-401/pull/1) · [Verification evidence](https://github.com/KameronKales/planfi-cli/pull/404)

Before merging a `changeset-release/main` PR, verify all of the following on the exact candidate head:

1. **Green `main` CI** across contributor checks, federal tax reference, and `python3 scripts/package-release.py --check-sources`.
2. **Conformance & benchmarks pass:** `examples/financial-cases/check_conformance.py`, `scripts/test-conformance-gate.py`, `scripts/check-cli-examples.py`, `scripts/check-agent-integration.py` and `examples/benchmarks/verify.py`.
3. **Schema compatibility:** Run `planfi-schema-codegen-check` to confirm all Draft 2020-12 full and `-compact` schemas, `$ref` URNs and `exampleRequest` payloads are valid and backward-compatible under `apiVersion: 1`.
4. **Release notes accuracy:** Inspect the generated `CHANGELOG.md` entry in the release PR. Confirm every calculation change includes a concrete `Calculation impact:` paragraph and every breaking change is clearly labeled per `docs/releases.md#calculation-compatibility`.
5. **Follow-up completeness:** Check open `Follows #PR` follow-up issues (in-repo benchmarks/extensions and `holdequity/planfi-app` companion website tickets) for features included in the release candidate; verify each is either closed or explicitly accounted for in the release PR before promoting.

## Autonomous vs human-gated promotion

- **Autonomous promotion allowed:** Non-breaking prerelease RCs (`v0.1.0-rc.*`) where every gate above is green and no open incident exists.
- **Hold for explicit human approval:** Exiting prerelease (`changeset pre exit` / `v1.0.0`), any post-v1 breaking bump, changes to repository visibility, signing/notarization changes, or Homebrew tap failures.

## Post-release verification loop

After the Release CLI workflow publishes the GitHub Release and `SHA256SUMS`:

1. Run `planfi-release-audit` on the published candidate archives and verify Homebrew tap hashes when updated.
2. Run `planfi-onboarding-trial` on a clean download and trigger `planfi-dx-review-loop` against the newly published tag to feed verified DX findings back into `planfi-factory-orchestrator`.
3. If any post-release smoke check fails, immediately invoke `planfi-incident-triage` and pause further promotions.
