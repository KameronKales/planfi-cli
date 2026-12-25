---
name: planfi-ship-work
description: Ship a PlanFi change from a GitHub ticket with acceptance criteria through implementation, passing tests, documentation, website updates and a linked pull request. Use for every piece of PlanFi development work, including fixes, features and contributor workflows.
---

# Ship a PlanFi change

## 1. Write the ticket

For discovery, use [market research](../planfi-market-research/SKILL.md) to answer a competitor question in a standalone brief. When a build spec is requested, give the [product manager](../planfi-product-manager/SKILL.md) the selected opportunity and evidence, or the direct feature request. Carry the spec's scope, contracts, numbered criteria and open questions into the implementation ticket. When the ticket includes a [financial UX design](../planfi-financial-ux-designer/SKILL.md), verify its labeled states and financial examples against the same acceptance criteria. A research-only, spec-only or design-only request ends with its deliverable.

Find the existing GitHub issue or open one before implementation. Describe the decision or problem from the caller's perspective. Write observable acceptance criteria. Include a runnable example, expected outcome and relevant failure cases. For a financial change specify amounts, units, timing and rounding. Identify affected interfaces, offline docs and pages on planfi.app. Give each ticket its own branch, acceptance evidence and PR. Honor requests to take tickets in order. Within a ticket, run independent investigations and checks concurrently. When the maintainer asks for a parallel batch, independent tickets can use separate worktrees. Identify actual dependencies before deciding merge order.

When a change expands public capabilities, check the README coverage summary, downstream integration route in AGENTS.md and website entry point against the installed operation catalog.

## 2. Implement the criteria

For changes to a household decision or formula, have the [financial specialist](../planfi-financial-specialist/SKILL.md) identify controlling assumptions, expected amounts and a boundary before implementation. Carry that review into the model audit and attach any first divergent date or amount to the PR evidence.

Use a topic branch. When working on a child slice (`type:slice`) of a parent capability, implement all assigned slice acceptance criteria, reuse existing financial primitives, integrate with applicable shared public contracts, add regression and conformance tests, and explicitly document remaining parent-level requirements owned by sibling slices or final verification—relying on relevant contract excerpts and artifact references rather than duplicating the entire parent spec. When resuming a ticket that already has an open PR after a `needs-human` pause or a prior failed CI/review attempt, check out and update that existing PR branch rather than creating a duplicate branch or PR, treat the latest maintainer `## Human decision` comment on the issue as authoritative direction, consume the control plane's bounded `brief` summary (`go run ./cmd/factory-control brief --issue <N> --format markdown`) rather than raw CI logs, and complete only the remaining unblocked criteria. Follow AGENTS.md and CONTRIBUTING.md. Keep calculations in their owning package and use the same implementation at public CLI and library entry points. Use the repository's specialist workflows for model audits, typed operations, data, migrations and releases when applicable.

Update the affected CLI help, Go API documentation, offline guides, examples, `release-files.txt`, and release note inside the CLI PR. For companion website updates in [the website repository](https://github.com/holdequity/planfi-app) or heavy external peer-benchmark installs (`pip install`), do not bundle `npm ci` or scientific Python wheel installs into a `planfi-cli` implementation PR on autonomous factory workers: instead, file a linked follow-up GitHub issue referencing `Follows KameronKales/planfi-cli#<PR>` (in `holdequity/planfi-app` for website walkthroughs, or in `KameronKales/planfi-cli` labeled `stage:ready` + `mix:dx` for in-repo benchmarks/extensions) and link that issue in the PR body. When working interactively on a local workstation, you may open the linked `planfi-app` PR directly in parallel. For an internal change with no website impact, record which surface you checked and why its published instructions still hold. Publish the CLI operation and directly usable requests in reader-facing walkthroughs. Keep financial assertions and contributor verification scripts in the test tooling. Match public availability claims to the released version. Keep preview work at the repository visibility selected for it.

## 3. Verify before opening the PR

Map each acceptance criterion to a test or a reproducible check. Exercise the normal public entry points end to end, including a changed assumption and relevant errors. For a calculation, derive at least one numerical expectation independently. Run the repo's full test suite and applicable generation, vet, lint, migration and packaging checks. Run `python3 scripts/package-release.py --check-sources` to check every release target's CLI build inputs against the reviewed source archive manifest. Add new examples, documentation and applicable tests to that manifest as well. For a docs-only change, validate links and run the documented commands or appropriate linter. Exercise updated website examples against the built binary, run the site's checks and verify the rendered page when available. Fix failures and rerun the affected checks.

Run the planning conformance suite for every CLI repository shipment, including documentation and tooling changes. Build the candidate and exercise its public entry points:

```sh
go build -o ./planfi ./cmd/planfi
python3 examples/financial-cases/check_conformance.py ./planfi --report /tmp/planfi-conformance.json
python3 scripts/test-conformance-gate.py ./planfi
```

Use a temporary report path suitable for the host OS. Include the binary revision, pass/fail counts, unsupported cases, and insufficient-input results in the PR evidence. A supported mismatch or a negative control that succeeds blocks shipment. Investigate differences before changing expected values. Review and explain any change in coverage. Release smoke tests must run the same checks against the executable and cases extracted from the candidate archive.

For a change to a financial decision, follow `planfi-model-audit`. Add or update a bench case with an independently derived expectation, a dated source or explicit household instruction, and a neighboring input that distinguishes the intended behavior. For a financial refactor, identify the existing cases establishing equivalence. Check the independent federal reference job when tax cases overlap the modeled filing unit. For other changes, run the existing cases. When shipping website financial examples, run the published inputs against the advertised engine edition, compare the displayed decisions to the relevant bench evidence, and identify any capability available only on a development build.

Run `python3 examples/benchmarks/verify.py ./planfi` against the development binary. When a change affects bank postings, conversion funding or Budget-to-Invest linking, check the affected external anchor and disclose any difference in tax scope or cash timing in the PR. Keep the observed peer result pinned to its version.

Run heavy Go, conformance, and verification checks sequentially in memory-constrained factory workers so builds do not compete for RAM. On autonomous factory workers (`pi1`, 1.5 GiB RAM / 45m cap, 39-bit VMA arm64 kernel), **NEVER run `go test -race`** (ThreadSanitizer always crashes with `unsupported VMA range` after wasting 10+ minutes compiling), **do NOT burn 15–20 minutes running `go test -tags planfi_nosqlite` or serial `go test -p 1 ./...` across untouched packages**, and **do NOT run `go build ./cmd/planfi`, `check_conformance.py`, `test-conformance-gate.py`, or `examples/benchmarks/verify.py` on `pi1` unless the PR directly edits `examples/financial-cases/` or `examples/benchmarks/`**—GitHub Actions parallel CI (`Contributor checks`) runs the full coverage, `-race`, `planfi_nosqlite`, conformance, and benchmark matrix on every PR. Instead, run targeted `go test -count=1` on all modified and directly dependent packages and always run `scripts/pre-push-check.sh /tmp/pr-body.md` before pushing. Give writable tests separate databases, report files, and build outputs. After deployment, independent download checks can share a read-only binary and run against separate temporary households.

Before opening or updating the PR, run the fast pre-push check script (which enforces `gofmt -l`, scoped `go vet` on changed packages, `package-release.py --check-sources`, and `check-pr-review-gate.py` against `origin/main` using your draft PR body file) and fix any blocking finding (`gofmt_unformatted`, `float64_contract`, `unregistered_op`, `missing_ticket_link`, `missing_release_files`, `missing_changeset`, `secret_or_household_leak`) before pushing:

```sh
scripts/pre-push-check.sh /tmp/pr-body.md
```

## 4. Open and follow the PR

After local checks pass, open a focused PR that closes the ticket. Include the user-visible outcome, acceptance evidence, test commands and results, documentation changes, and the companion website PR or the reason existing pages remain accurate. Identify any unavailable check or dependency and keep its status visible. Request an independent [PR review](../planfi-pr-reviewer/SKILL.md) before merge (never rely on self-review alone) bound to the exact head commit SHA (`Verdict: APPROVE`), and verify the `PR reviewer gate / policy` check (`.github/workflows/pr-reviewer-gate.yml`) is green. Follow CI and review feedback, fix failures, and verify the current commit before marking the work ready. Merge when authorized, verify the merge, and report the actual status of the code, docs and website. If `main` CI or conformance fails after merge, immediately hand off to [incident triage](../planfi-incident-triage/SKILL.md).

When a new request arrives during a batch, retain the earlier tickets and their checks. Report which tickets have merged, which are deployed, and which live examples have passed. Recheck the tested merge contents after dependent work lands.
