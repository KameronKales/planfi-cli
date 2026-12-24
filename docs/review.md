# Household reviews

Run `planfi review` to see the current scenario's net worth, cash and investments, changes since the previous check-in, goals and decisions to consider. It uses the local database and works with an Invest scenario alone. Start with `planfi invest start` if you have no scenario. Use `-plan ID` when working with several scenarios.

## Save two monthly reviews

The following examples use an existing scenario called `default`. Use your own dates and balances. Preview a date before saving it.

```sh
planfi review -plan default -as-of 2026-10-31 -cash 5000
planfi review -plan default -as-of 2026-10-31 -cash 5000 -save
planfi review -plan default -as-of 2026-11-30 -cash 5250 -save
planfi review -plan default -list
planfi review -plan default -show 2026-10-31
planfi review -plan default -replay 2026-10-31
```

A preview leaves the scenario balances alone. Saving an independent cash observation updates the scenario’s opening cash and dates the amount. A backdated cash entry cannot replace a newer saved observation. To use a reconciled Budget amount for one review, substitute `-budget-month latest` or `-budget-month 2026-11` for `-cash 5250`. With `latest`, PlanFi selects the latest closed month ending on or before the review date. A stored Budget link is used automatically when you choose neither flag. A projected balance is labeled as such. For an in-progress review month, the live projection stops on the review date. A later month’s closing balance cannot supply opening cash for an earlier review. If a Budget transfer has already increased brokerage, select a Budget balance that includes the same posting. Your saved independent assumption survives a Budget-based review.

Gather the household’s balances for the same date. Enter a brokerage statement with `planfi invest accounts` and record transfers with `planfi invest transfer`. Review uses the scenario’s currently recorded age, retirement date, assets, liabilities and goals. Update these when circumstances change. A newly entered backdated review uses the current scenario assumptions and the available history edition. Use a saved review to see what was actually recorded on a previous date.

## Read the result

- **Balances.** Opening net worth and liquid net worth are the forecast’s month-zero values. The screen shows the origin of the cash balance. Undated balances and prices are flagged. Cash and statement evidence older than 90 days is flagged. The default age threshold for a quote is 30 calendar days, adjustable with `-max-quote-days`.
- **Changes.** Each review compares with the most recent earlier review for that scenario. It identifies changes in balance categories, prices, plan inputs, transfers and goals. If at least one whole model month elapsed, the report also compares today's net worth with the previous plan’s projection at that month. This comparison requires matching engine and rules versions and a date within the earlier projection.
- **Goals.** The monthly baseline counts funded retirement spending months and identifies the first shortfall and minimum liquid net worth. A separate historical withdrawal test gives the number of fully funded windows and dates of the hardest window. The report shows dedicated funding where available and identifies goals that still need assessment. See the [Invest guide](invest.md) for calculation assumptions and scenario comparisons.
- **Decisions.** The review highlights any modeled spending gap, a tested annual withdrawal change when applicable, and data worth updating before making a decision. The command never adjusts projected spending automatically.
- **Household opportunities.** On live text reviews, PlanFi runs a read-only `Household.OpportunityBrief` as of the review date and appends a concise `Household opportunities (as of YYYY-MM-DD)` summary after **Decisions to consider** (showing up to 5 urgency-ranked items across all 13 canonical domains—including cash runway, reconciled bills, taxable lots, household risk, and `goal_feasibility`—plus explicit completeness lines for incomplete, unconfigured or not-yet-connected sections). HTML digests (`planfi review --html`) render the **Live 13-Domain Opportunity Brief** with the `Goal Planning` tier (`goal_feasibility`). Pass `-no-brief` to omit this section.

Add `-format json` to inspect the effective plan, assumptions with defaults, held-share prices with sources and dates, history fingerprint, active tax rules version, scenario revision and PlanFi version. Saved reviews (`-save`), `-show`, `-replay`, `-list`, `-format json` and `--json review` keep their existing formats unchanged.

## Reopen or reproduce a saved result

Each scenario can save one immutable review per date. A second save for that date returns an error. A saved review records its own results plus the inputs used to compute them. A later change to a quote, cash link, scenario, or historical dataset cannot rewrite that record. Historical returns used in a review end on or before its date. A quote or already-posted account transaction dated after the check-in prevents creating a backdated valuation from the current balance.

`-show` reads the stored result. `-replay` runs the calculation against the frozen inputs and verifies the balances and decision results. Replay requires the recorded release and tax rules version. Replay compares USD amounts at cent precision (decimal half away from zero), rates and coverage percentages within 1e-12 in their reported units, and all other fields exactly, including dates, decisions and counts. A saved review from an older release still requires its matching engine and rules to recalculate. Use `-show` to read the original recorded result. The snapshot includes the history series it used. Identical history content is stored once per database. `planfi data backup` and `planfi data verify` cover household reviews, account records and their datasets.

## Whole-household monthly close, net worth bridge, and compliance deadlines

While `planfi review -save` freezes one Invest scenario's forecast and historical dataset as of a date, applications running a complete monthly household close can unify Budget reconciliation, bank and credit-card reconciliation, quote freshness, `month-end-sweep-review`, `evaluate-mandate`, and an optional scenario `reviewSummary` through the `close` operation domain (`schema v20`):

- **Readiness and immutable close:** Run `planfi --json ops monthly-close-status` to inspect the 4-state readiness machine (`open`, `needs_reconciliation`, `ready`, `closed`), the fixed 6-gate checklist, and the exact-cent 5-sleeve `balanceSheet`. Once `canClose` is `true`, run `planfi --json ops close-month` to persist an immutable revision-1 `VersionedEnvelope[MonthlyClose]` snapshot (`already_exists` on duplicate calls; subsequent household edits surface as `changedSinceClose` and `changedDomainsSinceClose` without mutating the closed record).
- **Exact-cent net worth waterfall:** Run `planfi --json ops net-worth-bridge` across two civil dates (`fromDate`/`toDate`) or two closed months (`fromCloseMonth`/`toCloseMonth`) to decompose net worth change strictly to the integer cent into `netCashSavings`, `marketReturn`, `debtPrincipalPaydown`, `assetValuationDelta`, `-taxesAndFees`, and sleeve-attributed `unexplainedResidual`.
- **Unified compliance calendar:** Run `planfi --json ops household-deadlines` to aggregate overdue and upcoming deadlines across all 10 statutory and household categories (Budget bills, IRC § 6654/7503 quarterly estimated taxes, SECURE 2.0 RMDs, equity vesting/ISO expiry, ACA/Medicare open enrollment, insurance renewals/term expiry, property taxes, LLC filings, document expirations, and triennial estate reviews) with explicit `missingInputs` for unconfigured schedules and zero document URI leakage.

See the [close operation reference](operations.md#close) and the [monthly close and net worth bridge walkthrough](walkthroughs/monthly-close-net-worth-bridge.md) (`planfi guide example monthly-close-net-worth-bridge`).

## Role-scoped household graphs and offline spouse/advisor packets (`planfi packet`)

Extend the offline `planfi review --html` digest workflow to spouses, executors, CPAs, estate attorneys, and insurance brokers with zero external URLs, zero `<script>` tags, and deterministic least-privilege redaction (`ViewScope`):

- **Five self-contained offline packets (`planfi packet` / `ops export-packet`):**
  - `spouse` (default scope `spouse`, HTML/JSON): 1-page executive briefing uniting exact-cent `BalanceSheet` (preserving known `$0.00` vs. `Unavailable` without substituting purchase price), 7-term `NetWorthBridge`, `EvaluateMandate` status, top 2–3 priority decisions, and 30-day deadlines.
  - `continuity` (default scope `executor`, HTML/JSON): "Hit-by-a-Bus" emergency binder covering accounts/liabilities, per-property utilities and autopay (`portalUrl` rendered strictly as escaped plain text inside `<code>`), insurance policies (with employer-portability warnings), fiduciary appointments, document vault index, advisor contacts, and scoped graph health flags.
  - `ownership` (default scope `estate_attorney`, HTML/JSON/SVG): pure-Go deterministic 4-column `<svg>` entity/trust/beneficiary graph, exact-bps tables, and `AuditHouseholdOwnership` findings.
  - `cpa` (default scope `cpa`, HTML/JSON): tax-year organizer covering realized brokerage lots (annotated *"before wash-sale adjustments"*, preserving IRC §1223(9) inherited long-term treatment), dividends/interest, Roth/529/401(k) flows, HSA QME shoebox carryforward, equity vests/ESPP, property §121/§1016 cost basis/escrow, and CPA-allowed documents—strictly stripped of medical POAs, daily bank/card swipes, policy numbers, and local URIs.
  - `estate` (default scope `estate_attorney`, HTML/JSON/SVG): inline `<svg>` titling topology, trust-funding audit, fiduciary succession, deeds/titling, policy ownership/beneficiaries (without `policyNumber`), and estate documents/counsel contacts.
- **Canonical graph export (`ops household-graph`):** Emits typed nodes, referentially intact edges, scoped C1/C2/C4/C5 health flags, completeness metadata, and a post-redaction SHA-256 `graphDigest` inside one read-only snapshot.
- **Redaction vs. authorization boundary:** `ViewScope` (`full`, `spouse`, `cpa`, `estate_attorney`, `insurance_broker`, `executor`) is strictly read-only **output redaction**, never caller authentication, household isolation, or write authorization. Process-level read-only vs. `--allow-writes` gating (`planfi mcp`), C6 staging fences, and embedding-app actor auth enforce authorization separately.

See the [packets operation reference](operations.md#packets), [integration boundary notes](integration.md#viewscope-redaction-and-offline-advisor-packets), and the [offline walkthrough](walkthroughs/view-scope-graph-packets.md) (`planfi guide example view-scope-graph-packets`).

## Household goals, life events, and maintained baseline plans

While scenario reviews track one saved Invest plan over time, applications managing competing family objectives across accounts can persist versioned `HouseholdGoal`, `HouseholdLifeEvent`, and `BaselineFinancialPlan` records in domain `goals` (`schema v22`, 15 typed CLI operations):

- **Competing goals & exact-cent feasibility (`evaluate-goal-feasibility`):** Prioritizes active goals (`essential` > `important` > `aspirational`), caps shared funding sources at `10000` bps in priority order (`overallocated_funding_source`), detects monthly savings-capacity deficits (`savings_capacity_deficit`) and prerequisite blockers (`dependency_shortfall`), models multi-year recurring schedules (such as 4-year inflating college tuition), and evaluates hypothetical life-event shocks and assumption sensitivity (`returnDeltaBps`, `inflationDeltaBps`, `monthlySavingsDelta`) without mutating stored data.
- **Maintained baseline plan (`evaluate-baseline-plan`):** Separates authoritative household observations from user-selected forward assumptions so balance refreshes update `observedBalanceSheet` and `observationsDigest` while preserving `planRevision` and `assumptionsDigest` byte-for-byte, flags stale assumptions beyond `maxAssumptionAgeDays`, and emits revision-linked `BaselinePlanReceipt` records.
- **Mandate & Opportunity Brief integration:** `evaluate-mandate` attaches additive `goalAlignment` cross-checks whenever active goals exist (leaving its 5 canonical rules unchanged), and `household-opportunity-brief` (plus `planfi review --html`) surfaces goal shortfalls, conflicts, and stale baseline assumptions in canonical section 13 (`sections[12]` = `goal_feasibility`) with `quietMode` and `ExceptionState` suppression support.

See the [goals operation reference](operations.md#goals), [C10 storage schema v22](storage.md#c10-household-goals-life-events-and-baseline-financial-plans-schema-v22), and the [worked offline walkthrough](walkthroughs/household-goals-baseline-plan.md) (`planfi guide example household-goals-baseline-plan`).
