---
name: planfi-family-journey
description: Run and extend PlanFi's 12-month end-to-end synthetic household lifecycle audit across SQLite, CLI, HTML review, and read-only MCP surfaces. Use before minor/major releases, after adding a new persisted household domain, or during periodic cross-feature hygiene audits.
---

# PlanFi Family Journey Audit

Run this audit to verify that every persisted PlanFi household domain interoperates cleanly over a sequential 12-month family financial lifecycle inside one persistent SQLite database and reflects consistently across `ops household-state`, `ops verify-household`, `ops household-opportunity-brief`, `planfi review --html`, and read-only `planfi mcp`—without manual inline re-entry of saved database records or silent cross-surface drift.

## When to run

- Before cutting a minor or major release (as part of `planfi-release-captain` readiness checks).
- After adding or modifying a persisted household domain, SQLite migration, `household-opportunity-brief` auto-hydration path, `review --html` section, or read-only `planfi mcp` tool.
- During periodic cross-feature hygiene audits to catch regressions that single-operation unit tests and isolated conformance cases do not exercise together.

## Run the automated lifecycle suite

Always use `t.TempDir()` (built into the test) or an explicit temporary `--db FILE` for any manual follow-up commands. Never point audit commands at the default household database path.

```sh
go test -count=1 ./cmd/planfi -run '^TestFamilyJourney'
```

## 6-phase lifecycle and cross-surface inventory

`cmd/planfi/family_journey_test.go` (`TestFamilyJourney12MonthLifecycle`) seeds a 100% synthetic household ("Rivera Family", owner `"Jordan"`, `2026-01` through `2026-12`, final review `asOf = "2026-12-15"`) in a single `t.TempDir()` SQLite database and verifies:

1. **Phase 1 — Budget, merchant rules, 12-month OFX + CSV bank imports, and splits**: Opening cash (`$15,000.00`), recurring bills/income, XSS sentinel and out-of-window bills, merchant rule auto-attribution, 12 consecutive months of alternating OFX SGML and CSV imports with explicit category splits, duplicate-import idempotency, category spending totals, and cent-exact 12-month `MonthlyBudget` balances (`$67,069.60` opening -> `$71,742.77` closing in `2026-12`).
2. **Phase 2 — Chained bank reconciliations and bill variance**: 12 chained monthly bank reconciliations (with an off-by-`$1.00` preview/commit negative control on month 12) and `bill-variance` detection (`+$15.43` on `fiber-internet`).
3. **Phase 3 — Brokerage lifecycle, quotes, and TLH screening**: Taxable brokerage CSV statement import (`opening_lot`, `buy`, `dividend`, `interest`, `spec_id` `sell`), direct `PostBrokerageTrade`, direct `PostBrokerageDividend`, saved market quotes (`VTI`, `VXUS`, `BND`), and `ScreenTaxLossHarvesting` (`-$6,000.00` unrealized loss on `lot-vti-open`).
4. **Phase 4 — Loans, equity grants, 529, HSA receipts, and real estate**: Lender loans (including elapsed-month loan/PMI adjustment), employer RSU equity grant + read-only `ProjectEquityComp`, 529 account + `SaveInvestmentFlow`, HSA account + unreimbursed receipt, and primary residence property linked to `mortgage-home` + read-only `ProjectRealEstate`.
5. **Phase 5 — Linked scenario, forecast receipt replay, and integrity verification**: Default scenario with `UseBudgetCash` overlap negative control and opening-cash link, `saved-forecast-receipt` capture, offline Go + CLI `replay-forecast` parity, 1-cent tamper negative control, and `ops verify-household` (`valid: true`, zero issues, `schemaVersion: 12`, and non-zero counts across all persisted collections).
6. **Phase 6 — Cross-surface parity and zero-mutation verification**: Snapshots exact SQLite bytes before running all read-only surfaces and asserts byte-for-byte parity across Go API, CLI JSON, and MCP for `household-state`, DB-native `household-opportunity-brief` (all 11 canonical sections), `planfi review --html` (strict CSP, XSS escaping, zero `<script`/external URLs, exact USD metrics), and read-only `planfi mcp` (5 curated tools, read-only `planfi_run_op` domain queries, `write_not_permitted` negative control, clean EOF exit, and byte-for-byte unchanged SQLite file + `StateSummary.Digest`).

## Extending the suite for a new persisted domain

Whenever a new persisted household domain or cross-surface view lands, extend `cmd/planfi/family_journey_test.go` in order:

1. **Seed a synthetic record** in the appropriate lifecycle phase with independently derived cent-exact expectations.
2. **Verify `ops verify-household`** reports the expected exact record count and zero integrity issues.
3. **Verify `ops household-state`** reflects the domain count/revision digest where covered by the canonical `HouseholdState` contract.
4. **Verify auto-hydration** in DB-native `ops household-opportunity-brief` (`{"asOf":"2026-12-15"}` with no manual inline re-entry) and `planfi review --html` (including escaping and CSP).
5. **Verify read-only `planfi mcp`** exposes the domain via `planfi_household_review`, `planfi_opportunity_brief`, or read-only `planfi_run_op`, and confirm zero SQLite byte mutation.

## Handling real cross-surface hydration gaps

Never weaken assertions, inline-supply records that should auto-hydrate from SQLite, or delete checks to make the family journey test pass. If extending the audit for a new persisted domain exposes a real cross-surface hydration, digest, or escaping gap:

- Keep the existing passing invariants intact.
- File a focused follow-up GitHub issue in `KameronKales/planfi-cli` describing the missing hydration or parity path, affected surfaces (`household-state`, `household-opportunity-brief`, `review --html`, or `mcp`), and exact reproduction steps.
- Link the follow-up issue in the PR body and assign the appropriate risk label (`risk:high` if it changes public JSON Schemas, `HouseholdState` digests, or `OpportunityBrief` completeness contracts).
