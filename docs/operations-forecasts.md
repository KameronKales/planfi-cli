# PlanFi Operations: Forecasts, Receipts, Retirement and Tax

Back to [Use PlanFi in your app](operations.md) (`planfi guide operations`).

## Locate an invalid field

For a field-specific failure, read the optional `error.pointer` as an RFC 6901 JSON Pointer into the submitted request. For example, submitting `{"date":"2026-01-01","amount":{"currency":"USD","amount":"10.007"}}` to `set-opening-cash` returns `invalid_input` with `pointer: "/amount/amount"`. An invalid second entry can point to `/entries/1/amount/amount`. Bare and wrapped forecast inputs use their respective roots. Preserve the error message for display and handle errors without a pointer at the form level. Existing schema errors may also carry the original display-oriented `path`.

### Locate a typo in a forecast request

Use the CLI to save a valid sample, validate it and inspect the forecast.

```sh
planfi ops example > forecast.json
planfi --json ops validate-forecast forecast.json
planfi --json ops forecast forecast.json
```

If an edit leaves malformed JSON, the error identifies the original file and position. For example, changing the opening stock amount from `"25000.00"` to `x25000.00` in the generated sample reports `source: "forecast.json"`, `line: 15`, and `column: 17` inside `error`. Restore `"25000.00"` and rerun the forecast. Net worth opens at $30,000.00 and closes at $36,187.26 after 12 months. Changing only `months` to `1` gives $30,506.00.

The same coordinates appear for `forecast-summary` and `validate-forecast`. With `planfi --json ops forecast - < forecast.json`, the source is `stdin`. Lines and columns start at one. Each Unicode code point and each tab counts as one column. The declaration from `planfi ops typescript forecast` exposes the source, line and column as optional fields on an error response. An unfinished document points to the position where input ended. Once the JSON parses, field errors use the existing `error.pointer` contract.


In Go use `pointer, ok := planning.InputPointer(err)`. The accessor supports wrapped errors. Use `errors.Is(err, planning.ErrInvalidInput)` to classify rejected inputs.




Use `planfi ops NAME --help` or `planfi help ops NAME` to see what an operation does, its household access, and its schema command. Try `planfi help ops investment-target` for a runnable savings example.

All typed operations accept one request filename or `-` after the operation name. Omitting it reads piped stdin. For example, `planfi --json ops forecast plan.json` runs the forecast directly from a downloaded plan. `ops schema`, `ops example`, `ops examples` and `ops catalog` retain their own command-line arguments.

## Recording the version of a result

The module tag identifies the official engine release. In Go, import the module root as `engine "github.com/KameronKales/planfi-cli"` and record `engine.Version()` alongside an ordinary forecast you persist. For a CLI integration, obtain the same release with `planfi version`. For standalone forecasts, keep the request you supplied along with the version and any external inputs your application supplied. For a household forecast, the returned monthly rows contain balances only. A later read of the household can see different quotes or a different scenario. When you need a reproducible dated household review, use `planfi review -save -as-of YYYY-MM-DD` and its `-replay` command. That snapshot captures the review’s effective inputs and reference data. Keep the matching release and tax rules for replay. To verify the rows of a saved-scenario forecast, capture a forecast receipt in the calculation that returns those rows. See [review and replay](review.md) and [calculation compatibility](releases.md#calculation-compatibility).

## Keep a forecast receipt

For a Budget cash link, copy or unlink, supply the revision returned by `create-scenario`, `get-scenario` or a previous `use-budget-cash`. A competing write returns `revision_conflict`. Inspect the latest selection before retrying. The `status` action takes only the scenario and action.

Use `saved-forecast-receipt` when the app needs to reproduce the precise rows it stored. Receipt format 4 stores the effective plan under `effectivePlan` in the same format as the input to either forecast command, with linked Budget cash resolved for this projection. The receipt also contains the scenario revision, frozen UTC calculation time, engine and tax rules versions, normalized return history, held-share prices and sources, and imported rental observations. It contains private household data. Saving is the caller's choice.

For a saved scenario that should refresh from January Budget cash, select the month before capturing the receipt. Use the same household for both commands. In this example the scenario is named `default` and Budget already has an opening balance.

```sh
echo '{"scenario":"default"}' | planfi --json --db household.sqlite ops get-scenario |
  jq -e '.result | {scenario, revision, action:"link", month:"2024-01"}' |
  planfi --json --db household.sqlite ops use-budget-cash
```

In Go, both scenario constructors return the saved `ScenarioInfo`. When creating a new scenario, pass its revision directly to the first edit or Budget selection.

```go
created, err := h.CreateScenario(ctx, "january", plan)
if err != nil { return err }
selection, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{
    Scenario: created.Scenario, Revision: created.Revision, Action: planning.LinkBudgetCash, Month: "2024-01",
})
if err != nil { return err }
if observation, known := selection.Observation.Value(); known {
    fmt.Println(observation.Kind, observation.AsOf, observation.Amount)
}
receipt, err := h.ForecastWithReceipt(ctx, created.Scenario, 12)
```

Choose `copy` for a one-time snapshot. A `link` refreshes on each forecast and preserves the stored independent assumption. Use `unlink` to resume the stored assumption or `status` to inspect the selection. Omit `month` for those two actions. For link or copy, a month can also be `opening`, `current` or `latest` (latest reconciled month, the default). A known observation supplies the selector, kind, as-of date and USD amount. An independent scenario without Budget evidence returns `{"status":"unknown"}`. Inspecting or unlinking an independent scenario works without setting up Budget.

**With `--json`, save the capture response’s `result` object.** It contains both the original rows and the inputs that replay needs. Replay reads that object on stdin and returns the verified rows in its own `result` array.

This shell example uses jq and the saved `default` scenario from above. Run it in a private working directory using a fresh receipt filename.

```sh
echo '{"scenario":"default","months":12}' |
  planfi --json --db household.sqlite ops saved-forecast-receipt |
  jq -e 'if .ok then .result else error(.error.message) end' > forecast-receipt.json

planfi --json ops replay-forecast < forecast-receipt.json |
  jq -e --slurpfile saved forecast-receipt.json 'if .ok then .result == $saved[0].rows else error(.error.message) end'
```

A successful comparison prints `true` for all 13 rows together. To capture without jq, omit `--json` from the capture command and redirect its stdout straight to the receipt file. Both capture forms yield the same receipt structure. [CLI capture and replay](integration.md#capture-and-replay-a-receipt)

Replay uses the captured inputs even after a quote, Budget balance or scenario changes. It checks the engine and rules versions and compares every monthly balance. The CLI accepts receipts up to 64 MiB. An application can also use `h.ForecastWithReceipt(ctx, id, months)`, serialize the returned `planning.ForecastReceipt`, and later call `planning.ReplayForecast(ctx, receipt)` without opening a store. The `integrityDigest` field binds the scenario label, revision, time, effective plan, market evidence and monthly rows using SHA-256. Replay checks this digest before recalculating. Whitespace and JSON object order may change.

For a trusted audit trail, record the digest separately at capture time in an access-controlled audit store. On replay, compare the receipt’s `integrityDigest` against that retained value, then call replay. In Go, compare `receipt.IntegrityDigest` with the saved string. From the CLI, read it with `jq -er .integrityDigest forecast-receipt.json`. A party able to replace the receipt can also recompute its digest. Applications that require proof of authorship must authenticate their retained digest or sign receipts with their own keys. Format 2 receipts require their original engine.

## Tax, Social Security, benefit and mortgage forecast ledgers

A worker’s FRA recomputation is available in `ops forecast`, saved forecasts and receipts. Run `planfi --json ops forecast examples/social-security-fra-adjustment.json` to compare a partial work deduction with a full one. July’s `rmd.incomeTax.socialSecurity.reductionFactorAdjustment` records the two credits and $1,480 monthly rate. [Inputs and rounding](invest-retirement-tax.md#recompute-the-monthly-award-at-full-retirement-age)

Run `planfi --json ops forecast examples/social-security-grace-year.json` for the 2026 initial grace-year decision. Read `rmd.incomeTax.socialSecurity.earningsTest.graceYear.status` and `benefitsPaid` in each completed month. The same ledger is captured by saved forecast receipts. [Worker inputs and limits](invest-retirement-tax.md#retiring-during-the-initial-social-security-grace-year)

The optional `MonthBalance.RMD` (JSON `rmd`) carries exact USD fields when a household elects traditional account distributions. Read `rmd.gross` for the month’s required distribution before tax, `rmd.grossToday` for its first-projection-year purchasing power, and `rmd.accounts` for individual balances and draws in an account lifecycle forecast. [Distribution and tax ledger](invest-retirement-tax.md#fund-retirement-spending-with-required-distributions) · [Contributions and voluntary withdrawals](invest-retirement-tax.md#project-contributions-withdrawals-and-each-owners-first-rmd)

A funded ordinary-income stream appears in `rows[m].RMD.IncomeTax` in Go and `result[m].rmd.incomeTax` in CLI JSON. The December row recognizes baseline federal liability. A saved receipt freezes the elected income basis, withholding, cash source and resulting tax ledger. [Funding example](invest-retirement-tax.md#pay-federal-tax-on-the-households-other-income)

The optional `RMD.IncomeTax.SocialSecurity` / `rmd.incomeTax.socialSecurity` ledger splits gross benefit cash and withholding from the annual taxability estimate. A receipt freezes the claim schedule and both amounts. [Social Security tax example](invest-retirement-tax.md#include-taxable-social-security-in-the-household-forecast)

Run `planfi --json ops forecast examples/roth-conversion-recapture.json` to inspect conversion-year principal and early-distribution tax in the named Roth IRA spending ledger. Saved forecast receipts replay the same per-year amounts.

Run `planfi --json ops forecast examples/roth-annual-order.json` for a January withdrawal before a December conversion. The conversion year in `orderedDraws[].rothTaxation.conversionLayers` identifies the principal used. The receiving account's `credited` field identifies when money actually moved. Use `./planfi guide example roth-annual-order` to compare $100, $40 and $0 actually converted and verify the one-month forecast against the 12-month result. Named conversions require sufficient cash on the conversion date for their federal income tax.

For named early Roth IRA spending, public Go and `ops forecast` accept an owner's dated `exceptions` alongside `penaltyException: "documented"`. Compare a partially eligible [education withdrawal](../examples/roth-exception-education.json) with [qualified first-home spending](../examples/roth-exception-home-seasoned.json). The public draw shows each qualified distribution, penalty-exempt amount and funded spending. [Inputs, codes and evidence](invest-roth-workplace.md#document-a-partial-early-roth-ira-distribution-exception)

Run `planfi --json ops forecast examples/spousal-hsa.json` to see each spouse’s 2026 HSA limit and remaining contribution room in `benefits.hsaContributionRoom`. Dated employee deposits spend household cash and employer deposits add outside funds. The annual ceiling uses both spouses’ first-day coverage and owner-specific catch-ups. The same rows are available in saved forecasts, replay and the public Go API.

Within `ops forecast`, `householdBenefits.accounts[].designatedRoth` splits one workplace 401(k) into its pre-tax and Roth portions. For `forecast-with-accounts`, the dated 401(k) inventory supplies `designatedRothBalance` as part of its published total. For a participant or beneficiary cash payout with documented basis, use a dated `rothCashPayout` election and inspect `benefits.accounts[].designatedRoth.payout` in the monthly response. [Workplace statement example](invest-roth-workplace.md#split-a-workplace-401k-statement-into-pre-tax-and-designated-roth-money) · [Designated Roth cash payouts](invest-roth-workplace.md#forecast-a-designated-roth-cash-payout) · [Inherited workplace account elections](inherited-workplace-roth.md)

For `ops forecast`, [the mortgage insurance example](../examples/mortgage-insurance.json) models a lender-quoted monthly premium within the property mortgage. Inspect each month's `privateMortgageInsurance` entries for effective billing, separate principal amounts and past-due premiums. The [Invest guide](invest-calculators.md#include-private-mortgage-insurance-in-a-home-payment) lists supported loans and cancellation criteria.

## Simulate retirement spending

Use `planfi --json ops simulate-spending-paths examples/retirement-sampling-months.json` to sample joint stock/bond observations and see the unpaid spending for each path. For a saved household scenario, use `planfi --json ops saved-spending-paths` (or `h.SimulateSpendingPaths(ctx, req)`) with optional `accountIds`, `expectedRevisions`, `expectedSourceVersion`, `withdrawalMode` (`"constant"` default, or `"scenario_net"` to extract dated retirement portfolio withdrawals net of Social Security and pension income), and optional `spendingPolicy` (`guardrails`, `vpw`, `percent_of_portfolio`, or age-banded `smile`, with `smile` auto-resolving `startAge` from the scenario's age when omitted); unset or zero spending in `constant` mode fails closed with `invalid_input` instead of silently running `$0.00` withdrawals, and the result reports `sources`, `sourceVersion`, `historySource`, and `quoteCount` provenance. The [sampling guide](retirement-sampling.md) covers monthly draws, moving blocks, dynamic spending policies, data provenance and the Go entry point.

For rolling chronological historical backtesting against a saved household scenario, use `planfi --json ops saved-backtest` (or `h.Backtest(ctx, req)`). It resolves opening liquid net worth from the saved scenario (incorporating linked Budget cash, saved quotes, and optional `accountIds` with `expectedRevisions`/`expectedSourceVersion` optimistic concurrency checks), reads stored household `data history` (falling back to the bundled Shiller series), and replays either constant annual spending (`withdrawalMode: "constant"`, defaulting to `desiredAnnualSpend` unless overridden by `annualSpending`, failing closed when unset or zero) or dated net retirement withdrawals (`withdrawalMode: "scenario_net"`, net of Social Security and pension income) into a typed `BacktestSummary`. Updating linked Budget cash, a saved quote, or `data history` updates the result on the next run.

## Investment target

Use `planning.InvestmentTarget(ctx, planning.InvestmentTargetRequest{...})` or `planfi --json ops investment-target` to solve for a constant monthly investment. Both return `monthlyContribution` and `projectedBalance` in USD. The operation runs offline and requires no household. Inspect its contract with `planfi --json ops schema investment-target`.

| Input | Meaning |
| --- | --- |
| `initialBalance`, `targetBalance` | Nonnegative USD amounts in the same dollar basis. |
| `months` | Number of month-end deposits, from 1 through 1,440. |
| `annualReturn` | Constant effective gross return from −1 to 1. Enter 0.05 for 5%. |
| `annualFee` | Optional effective annual fraction of assets charged, from 0 to 1. Defaults to zero. |

Each month the account compounds by the monthly equivalents of the gross return and fee retention, then receives the contribution. The solver finds the smallest whole-cent deposit that reaches the target when the final balance rounds to cents. An opening balance that reaches the target on its own requires $0.00 per month. The calculation assumes steady returns and excludes taxes, withdrawals and contribution limits. [Runnable three-month example](invest.md#how-much-should-i-invest-each-month)

For a savings goal with a known bonus, add `"scheduledDeposits":[{"month":2,"amount":{"currency":"USD","amount":"300.00"}}]` to the investment-target example. At zero return, a $1,000 opening balance and $2,000 three-month target then require $233.34 per month. Months start at 1. Deposits occur after that month's growth, and amounts scheduled together are added. The monthly contribution in the result is additional to these one-time deposits.

For a purchasing-power goal, enter the cost in today's dollars in `targetBalance`, a nominal investment return in `annualReturn`, and the expected annual price change in `annualInflation`. The result's `targetAtHorizon` is the needed nominal balance, rounded to cents. For example, a $1,000 bill in two years at 10% annual inflation requires $1,210. The regular and scheduled deposits remain nominal. If using real returns and real contributions throughout, leave inflation at zero to keep the calculation in today's dollars.

## Model a losing stock year

```sh
planfi ops example one-year-stock-loss | planfi --json ops forecast
```

The shared plan accepts an effective annual stock return from −100% to +100% inclusive. Set `stocks.annualAppreciationRate` to `-0.20` in JSON or `plan.Stocks.AnnualAppreciationRate = -0.20` in Go. With no deposits, $25,000 in stocks ends twelve months at $20,000. The sample has another $5,000 in cash, so closing net worth is $25,000. The rate applies to every projected year. Both forecast commands return `invalid_input` with the field path and accepted range when a return is out of bounds.

## Read outstanding debt

`result[month].debtBalance` (Go `MonthBalance.DebtBalance`) is total modeled debt, including outstanding property mortgages and unpaid move tax. The detailed report’s `_num.debtBalance` excludes the mortgages already reflected in property equity. Adding the typed total to the property mortgage balances would count mortgages twice.

Use `purchaseLoans` (Go `MonthBalance.PurchaseLoans`) to follow a financed purchase by its plan goal ID. A car appears when the purchase closes. It remains with a zero balance after payoff. Before closing, or if there are no financed purchases, the list is empty. Each entry contains `goalId`, `name`, and a typed USD `balance`.

```go
for _, loan := range rows[13].PurchaseLoans {
    if loan.GoalID == "car" {
        fmt.Println(loan.Balance.String()) // 7866.67 in retire-and-buy
    }
}
```

## Add a pension, debt or home to a typed forecast

A pension under `guaranteedIncome` supplies a monthly benefit, starting age and annual cost-of-living adjustment. Each item in `debts` supplies a balance, rate and monthly minimum payment. Each home under `realEstate` has its own value and mortgage. The same file works for both forecast reports. [Complete pension, debt and mortgage example](../examples/advanced-plan.json)

```sh
planfi ops example mortgage-and-pension > home.json
planfi --json ops forecast < home.json
planfi invest forecast home.json
```

For a pension or annuity paid to one household member, set `guaranteedIncome.earnerIndex` to that member’s zero-based position in `earners`. Payments start at the recipient’s specified start age and COLAs accrue on payment anniversaries. For example, a 64-year-old with a $500.25 monthly pension starting at 65 first receives it in month 13, even if the other member is already 70. Omitting the index uses the household age.

For a joint-and-survivor pension already in payment, set `guaranteedIncome.survivorEarnerIndex` to the beneficiary and `survivorPct` to the elected fraction (0 to 1). A $500 monthly pension with a 50% election pays $250 per month after the owner’s death while the beneficiary lives. COLAs continue on the original schedule. A linked single-life payment stops at the owner’s death. Model pre-commencement death benefits and annuity guarantees separately according to the contract.

For existing debts and an owner-occupied mortgage, include the scheduled payments in retirement spending and use contributions after required payments during working years. In the example, $1,000 monthly spending includes $100 principal on each of two zero-interest loans. A $500.25 pension reduces the brokerage draw to $499.75. Debt drops by $200, so net worth moves from $201,800.00 to $201,500.25. The financed vehicle in the [worked cases](financial-cases.md) uses a separate purchase schedule and charges its installment to cash.

For a future purchase under `realEstate`, PlanFi pays the difference between the purchase price and the new mortgage from household cash in the closing month. A $200,000 purchase with a $150,000 mortgage uses $50,000 of cash and leaves net worth unchanged at closing. An existing home enters at its opening equity. Supply any outside funds as a dated cash inflow. When a closing lacks cash, the forecast returns `invalid_input` with the property index, month, required equity and cash available. Unfunded net rental expenses and underwater sale proceeds also require household cash.

Within retirement spending, PlanFi allocates funded dollars to owner-occupied mortgage installments in property order. The working share of an installment is paid from earnings before contributions. Remaining cash can cover an installment or catch up on past-due payments. Payments cover outstanding interest first. Unpaid principal continues to accrue interest at the loan rate. The amount past due appears in `mortgageArrears` and is included in `debtBalance`. For a $12,000 zero-interest mortgage with $100 due monthly, a year with no payment leaves $12,000 owed, including $1,200 past due. This model excludes lender fees, foreclosure and loan modifications.

## Manage saved alternatives

Use `ops list-scenarios` to discover scenario IDs and revisions. Fetch a plan, fork an alternative, edit one assumption, compare the results and archive the alternative using either Go or JSON. The offline walkthrough is available with `planfi guide scenario-workflow`. [Saved scenario workflow](scenario-workflow.md)

## Retirement decisions and scenario editing

`ops compare-plans` accepts `options.householdHistory: true` to add `householdHistorical` to each retirement decision and `householdHistoricalFundingPercentagePoints` to the difference for comparable horizons. Omit `options.market` for the bundled series, or supply consecutive real monthly equity returns, optional matching bond returns, and the first month of each twelve-month block in `yearlyDates`. The Go entry point is `planning.ComparePlansWithOptions(ctx, baseline, alternative, options)`. See the [worked Social Security bridge](invest.md#replay-dated-retirement-withdrawals).

The `loanArrears` object in `forecast-summary` and each `compare-plans` scenario reports the first past-due month, peak past-due USD balance and closing past-due USD balance. A later cure preserves the first month and peak. See [how loan arrears relate to spending coverage](spending-funding.md#read-loan-arrears-alongside-spending-coverage).

Read `retirementSpending` and `workingCareSpending` on each forecast row or request `ops forecast-summary` for totals and the first missed month in each category. Use `ops compare-plans` for a full decision report on two supplied plans. Use `ops compare-scenarios` to compare saved assumptions and current household data over the same horizon. [Monthly spending and decision contracts](spending-funding.md) · [Saved scenario lifecycle](scenario-workflow.md) · [Staggered retirement after a 20% loss](staggered-retirement.md)

## Carry recurring Budget bills into retirement

With a development build, run `./planfi guide example linked-budget-expenses`. The sample setup creates a temporary household with $12,000 at the January close. Three monthly $100 bills leave $11,700 in April. Changing the bill to $150 lowers the April close to $11,550. The earlier receipt still replays the $11,700 result.

Set `budgetExpenseLinks` on an Invest plan when creating or editing the saved scenario. In Go, set `planning.Plan.BudgetExpenseLinks` and call `Household.Forecast` or `Household.ForecastWithAccounts`. Forecast month one is the named calendar month. A linked Budget close or selected brokerage statement must end immediately before it. A Budget opening must fall on its first day. For calendar-year retirement tax models, use January of their first modeled year.

```json
{"firstMonth":"2026-02","entries":[{"entryId":"dues","fromDate":"2026-02-01","throughDate":"2026-04-30"}]}
```

Choose existing recurring expenses by ID and inclusive posting dates. Selected amounts add to `desiredAnnualSpend` in their actual months. Enter only other spending in that manual amount. The forecast uses its usual retired spending share, portfolio draw policy and available recurring income. Working household members continue to use contributions after expenses. The annual spending indicator includes bills in the next twelve months from each row. Amounts follow the Budget schedule and any monthly overrides, including a zero-dollar override. Card-funded bills use the charge date for retirement spending. A matched bank debit replaces its scheduled occurrence. Card settlements, unmatched transactions and transfers do not add another bill. Overlapping selections for one ID are rejected.

Run `ops forecast-with-accounts` with `{"scenario":"with-dues","months":3}` to see each contributing bill, source revision, dates and amounts in `budgetExpenseSchedule`. With live bills selected, account IDs are optional. Submit the returned `sourceVersion` as `expectedSourceVersion` on `saved-forecast-receipt` to detect changes before accepting the forecast. Missing or deleted sources require fixing the link. Receipts, extracted plans and forks freeze the resolved schedule. Use a saved household to calculate live links.

## Estimate retirement spending from completed statements

Run `ops retirement-spending-baseline` or call `Household.RetirementSpendingBaseline` with inclusive `firstMonth`, `lastMonth`, exact mapped bank destinations and spending category IDs. The operation reads your current household in a single snapshot. Review each month's signed net and the statement coverage shown for each selected destination. The result is a nominal USD estimate for your chosen categories. Separately account for cash purchases outside the register, escrow disbursements, uncategorized debits, other accounts and costs expected to change in retirement.

A complete period includes all calendar days between the opening and closing statement evidence and requires its posted activity to have cleared. A signed bank correction or late posting can make an earlier month incomplete until a later reconciliation confirms it. Bank debits count attributable purchases and recorded lender interest. Refunds reduce spending. Bank-to-bank transfers, paired card settlements, lender principal, ordinary income and future scheduled bills contribute no spending. A known empty month counts; a partial or uncovered month suppresses the annual estimate. Net refunds across the selection yield `status: net-refunds` and no annual spending figure.

`desiredAnnualSpend` equals observed net spending times twelve divided by the number of selected months, rounded once to the nearest cent, half up. With January groceries of $600 and February groceries of $500 less a $50 refund, the estimate is $6,300 per year. An empty reconciled March changes it to $4,200. The operation assumes prices from the observation period are representative, with no adjustment for inflation or seasonality. Review the selected window and prices before using a long or unusual history.

Only a `complete` result supplies an amount to copy into the Invest plan's `desiredAnnualSpend`. Review overlapping linked bills, health care and other scheduled costs first. For an existing reconciled household, use its database path and choose the months, destinations and categories in the request.

```sh
./planfi --db household.sqlite --json ops retirement-spending-baseline < examples/retirement-spending/groceries.json
```

For a fresh sample household, follow the [complete spending walkthrough](walkthroughs/retirement-spending-baseline.md) or run `./planfi guide example retirement-spending-baseline`.

## Compare retirement spending

Run `ops compare-retirement-spending` or call `Household.CompareRetirementSpending` with a saved scenario, a horizon in months, a cash floor and up to 32 explicit annual amounts. Add `observedBaseline` with the calendar months, reconciled bank destinations and categories you expect to carry into retirement. Exclude expenses already modeled separately. A missing statement or a net refund can leave the annual estimate unavailable. The response identifies that condition and withholds a winner.

For a saved scenario named `retired`, save the following as `choices.json` and run `planfi --db household.sqlite --json ops compare-retirement-spending choices.json` against its household database. Omit `observedBaseline` to compare only the amounts you provide.

```json
{
  "scenario": "retired",
  "months": 24,
  "cashFloor": {"currency": "USD", "amount": "4000.00"},
  "annualSpending": [
    {"currency": "USD", "amount": "5700.00"},
    {"currency": "USD", "amount": "6000.00"}
  ],
  "observedBaseline": {
    "firstMonth": "2026-01", "lastMonth": "2026-02",
    "destinations": ["checking"], "categories": ["groceries"]
  }
}
```

The comparison checks opening cash at month zero and each monthly closing balance. The highest feasible choice must fund required spending and care while keeping cash at or above your floor. Each row shows the earliest month with the lowest cash, the first breach when present, unmet spending and terminal balances. Loan arrears, unpaid federal income or move tax, and unpaid Medicare or Marketplace premiums can also disqualify an amount, even if a later payment cures the liability. For a plan with a dynamic spending strategy, the operation substitutes the fixed annual amount on each temporary projection and returns the saved settings in `overriddenSpendingStrategy`. The saved plan keeps its strategy. Choose a horizon that includes at least one month with a positive retired spending share. The result reports the number of those months in `retirementSpendingMonths`. An amount between the tested choices may also work. These are deterministic monthly results under your saved assumptions. Intramonth balances and probabilities of success require separate analysis.

In the two-year example, the household starts with $16,000, earns zero and wants $4,000 available throughout. Reconciled groceries imply $6,300 per year. Spending $6,000 instead keeps exactly $4,000 when everything starts in cash. Putting $1,000 in a qualified Roth account that pays in month 24 leaves exactly the same ending cash but just $3,500 in month 23. Of the tested choices, $5,700 protects the reserve in that scenario. Run `./planfi guide example retirement-spending-choices` with a build that lists this operation. [CLI walkthrough](walkthroughs/retirement-spending-choices.md) · [Synthetic statement and assumptions](../examples/retirement-spending-baseline.json)

## Assess spending paths

Run `planfi --json ops assess-spending-paths examples/spending-return-paths.json` or call `planning.AssessSpendingPaths(ctx, request)`. The operation reads the request alone and needs no household or market database. Provide a USD starting balance, one nonnegative real USD withdrawal per month, and a nonempty array of named paths. Each path needs an `id` and one `equityReturns` observation per month. Supply matching `bondReturns` if any invested money is allocated to bonds. Returns are decimal real total returns, so −0.20 means a 20% loss. The first withdrawal occurs after the first month's return.

The optional portfolio inputs are `cashFraction` (default zero), `equityAllocation` (share of the invested portion, default one), `annualFee` (annual asset fee on the invested portion, default zero), and `cashAnnualRealReturn` (default zero). The historical backtest’s monthly allocation, fee retention and withdrawal timing apply to each path. Provide the desired withdrawals net of outside income. The request contains no tax account elections or random sampler.

Pass optional `spendingPolicy` to stress-test balance- or age-responsive withdrawal policies instead of fixed withdrawals (omitting `spendingPolicy` preserves fixed-schedule behavior byte-for-byte):

- `kind: "guardrails"`: Guyton-Klinger annual reset using `upperGuardrail` (default `0.20`, prosperity raise when withdrawal rate falls below `initialRate * (1 - upperGuardrail)`), `lowerGuardrail` (default `0.20`, capital-preservation cut when rate exceeds `initialRate * (1 + lowerGuardrail)`), `cutPct` (default `0.10`), `raisePct` (default `0.10`), real-dollar `inflationFreeze` (default `true`, dividing real spending by `1 + annualInflation` after a negative return year when rate exceeds initial rate), optional `horizonGateYears` (default `0`; set `15` for the classic Guyton-Klinger end-of-horizon cut sunset), and optional `floorMonthly` / `ceilingMonthly`.
- `kind: "vpw"`: Variable Percentage Withdrawal annual annuity-due recalculation over the remaining horizon using `vpwReturn` (default `0.05`) and optional `floorMonthly` / `ceilingMonthly`.
- `kind: "percent_of_portfolio"`: annual reset withdrawing `withdrawalRate` (required fraction in `(0, 1]`) of opening-year balance divided by 12, with optional `floorMonthly` / `ceilingMonthly`.
- `kind: "smile"`: age-banded spending smile multiplying each month's baseline withdrawal by the active `smileBands` multiplier for `startAge + floor(monthIndex / 12)` (defaulting to `<75: 1.00`, `75–84: 0.90`, `85+: 0.95`), with optional `floorMonthly` / `ceilingMonthly`.

When `spendingPolicy` is set, each path outcome also reports exact cent-rounded `minMonthlySpending`, `totalSpendingDelivered`, and `maxSpendingCutPct` (maximum fractional cut in `[0, 1]` below the baseline withdrawal schedule) so callers can inspect lifestyle-cut versus ruin tradeoffs directly.

Each supplied path counts once, including identical returns under distinct names. `distinctReturnSequences` counts distinct equity/bond inputs. `fundedShare` divides `fundedCount` by `pathCount` and uses 0–1. `meanUnpaidAll` uses every path and `meanUnpaidFailed` uses only `failedCount`; the latter is omitted if all paths fund spending. Monetary means use underlying losses before rounding to cents. `worstPathIds` includes failing paths tied at the largest reported unpaid amount; it is empty if none fail. `unpaidPercentiles` (`p50`, `p90`, `p95`) and `endingBalancePercentiles` (`p10`, `p50`, `p90`) report deterministic nearest-rank percentiles across all paths, and `firstShortfallMonth` (`earliest`, `p10`, `median`, `latest`, omitted when `failedCount` is zero) summarizes the 1-based first-unfunded-month distribution across failing paths. A fully paid last withdrawal can leave zero. `firstUnfundedMonth` uses one-based month numbers. These shares describe the chosen stresses. Assigning a real-world probability requires additional assumptions about how returns occur.

Run `./planfi guide example spending-paths` to check two sets with the same 50% funding share. Worst unpaid spending is $2.50 for the two-path set and $34.00 for the four-path set, with failed-only averages of $2.50 and $18.25. [Synthetic paths](../examples/spending-return-paths.json)

## Run typed historical backtests and specialist calculators

Use `planfi --json ops backtest` (`planning.Backtest(ctx, req)`) and `planfi --json ops calculate` (`planning.Calculate(ctx, req)`) to run rolling historical retirement backtests and PlanFi's 61 specialist calculators offline through the typed `ops` contract. Both operations declare `householdAccess: "none"` and never open or create a household database, even when `--db FILE` is passed. Inspect their Draft 2020-12 request and result schemas with `planfi --json ops schema backtest` and `planfi --json ops schema calculate`.

Run the bundled 25-year Shiller sample (`$1,000,000.00` balance, `$40,000.00` annual spending, ages 65–90):

```sh
planfi ops sample backtest | planfi --json ops backtest
```

Across all 1,570 overlapping 300-month historical windows, 1,559 fully fund spending; the hardest window (`1929-09` through `1954-08`) funds 200 months, first misses in `1946-05` with a `$1,945.94` withdrawal shortfall, and leaves `$331,945.94` unfunded. Raising spending from `$44,928.00` (`1,492 / 1,570 = 95.03%` funded) to `$44,929.00` (`1,491 / 1,570 = 94.97%` funded) crosses the 95% historical funding threshold.

To supply custom real monthly returns instead of the bundled Shiller series, pass `history` with `source`, `firstMonth`, `equityReturns`, and (whenever `equityAllocation < 1` and `cashFraction < 1`) paired `bondReturns`. Optional portfolio controls are `equityAllocation`, `cashFraction`, `cashAnnualRealReturn`, and `annualFee`:

```sh
planfi --json ops backtest <<'EOF'
{"retirementBalance":{"currency":"USD","amount":"1199.99"},"annualSpending":{"currency":"USD","amount":"1200.00"},"currentAge":65,"lifeExpectancy":66,"history":{"source":"synthetic-flat","firstMonth":"2000-09","equityReturns":[0,0,0,0,0,0,0,0,0,0,0,0]}}
EOF
```

On the 12-month flat series, `$1,200.00` funds all twelve `$100.00` withdrawals and ends with a `$0.00` reserve, whereas `$1,199.99` funds 11 months and reports a `$0.01` `firstWithdrawalShortfall` and `$0.01` `unfundedSpending` in `2001-08`. With `$0.00` spending and `annualFee: 0.01`, `$10,000.00` ends at `$9,900.00`; with `equityAllocation: 0.6`, `cashFraction: 0.25`, and a `+10%` month-1 bond return, `$1,000.00` ends at `$1,030.00`. Invalid fields return `invalid_input` with an RFC 6901 `error.pointer` such as `/retirementBalance`, `/equityAllocation`, `/annualFee`, or `/history/bondReturns`.

To invoke any named specialist calculator through the typed envelope with exact output parity to `planfi invest calculate`, pass `calculator` and `input` to `ops calculate`:

```sh
planfi ops sample calculate | planfi --json ops calculate
planfi --json ops calculate <<'EOF'
{"calculator":"debt-payoff","input":{"debts":[{"balance":1000,"rate":0.12,"min_payment":1010,"name":"Loan"}],"extraMonthlyPayment":0}}
EOF
```

The response returns `result.calculator` and `result.output` matching `invest calculate` (for the one-month 12% APR loan above, both `avalanche` and `snowball` report `months_to_debt_free: 1` and `total_interest_paid: 10`). Unknown calculator names return `invalid_input` at `/calculator`, and malformed calculator fields carry nested RFC 6901 pointers under `/input/...` (for example `/input/extraMontly` or `/input/debts/0/balance`). [Standalone Invest backtests and calculators](invest.md#calculators-and-retirement-backtests)

## Compare married Social Security claiming dates

Run `planfi ops sample compare-social-security-claiming | planfi --json ops compare-social-security-claiming` or call `planning.CompareSocialSecurityClaiming(ctx, req)` to compare one insured worker, a one-earner married couple (one `$0.00` PIA), or two insured spouses offline. Supply `spouses` with 1 worker (single retiree) or 2 spouses in A/B order, each with a Gregorian `birthDate` (YYYY-MM-DD), a constant-dollar `monthlyPia` in nonnegative whole dimes as USD, and a `deathMonth` (YYYY-MM) after birth and by age 120.

To read the same inputs from an existing saved scenario, run:

```sh
echo '{"scenario":"baseline"}' | planfi --db FILE --json ops compare-social-security-claiming
```

The corresponding Go call is `h.CompareSocialSecurityClaiming(ctx, req)`. The scenario supplies one or two `householdRmd.seniorDeductions.taxpayerBirthDates`, matching fixed `socialSecurity` entries (one per taxpayer, in positional order when `earnerIndex` is omitted; use an explicit `$0.00` entry at FRA for a non-earning spouse), and one `earner_death` life event per taxpayer. When a saved benefit’s name or spouse flag identifies an owner in a different position, supply an explicit `earnerIndex`. Death offsets must represent whole months from January of `householdRmd.firstCalendarYear`. Each `monthlyAmount` must represent the worker's own primary insurance amount at their full retirement age. For an early or delayed award, supply the statement PIAs using inline `spouses`. Incomplete or ambiguous saved inputs return `invalid_input` at `/scenario`.

Omit `claimPairs` to evaluate all 9 whole-year claiming ages (62–70) for a single worker or all 81 whole-year combinations from age 62 through 70 for a married couple, or pass 1–81 unique entries in integer months `744`–`840` (omitting `bAgeMonths` for single-worker requests and supplying both `aAgeMonths` and `bAgeMonths` for married couples). Pass optional `annualRealDiscountRate` in `[0, 1]` (default `0`) to rank by present value from `valuationMonth` (the worker's first legally eligible retirement month, the earlier of the two spouses' first legally eligible retirement months, or the first death month when an age-60+ survivor benefit from an insured spouse begins earlier).

Each complete row returns `aClaimMonth` (and `bClaimMonth` for two-spouse requests), `lifetimeBenefits`, `presentValue`, nullable `breakEvenVsEarliestMonth` (`YYYY-MM` for the first entitlement month where cumulative present value equals or overtakes the earliest-claiming baseline — age `62` for a single worker or `(62, 62)` for a couple — after any delay deficit, or `null` if it never overtakes before the later death month), and chronological constant-payment `periods[]` (inclusive `startMonth`, exclusive `endMonth`, split at each payment change and death). Each period lists `own`, `spousalExcess`, `survivorExcess` and `total` monthly payable USD for each recipient (1 entry for a single worker, 2 entries for a married couple). For a one-earner married couple where one spouse has `$0.00` PIA, the non-earning spouse receives pure spousal benefits (`50%` of the earner's PIA, reduced `25/36` of 1% per month for the first 36 months and `5/12` of 1% per additional month before FRA, gated on the earner's claim month) and pure survivor benefits after the earner's death. When a worker dies before their planned claiming month, the unreduced survivor base equals `PIA` (death before retirement FRA) or `PIA` plus delayed retirement credits accrued through the month before death, capped at age 70 (death at or after retirement FRA). Surviving spouses aged `60y0m` to below `survivorFRA` receive the statutory linear POMS RS 00615.301 reduction (`71.5%` to `100%`) capped by RIB-LIM (`max(deceased reduced RIB, 82.5% × PIA)`) when the deceased claimed early. When every requested entry is supported, the response reports `bestPair` (highest `presentValue` in cents, breaking ties by ascending A then B age) and `forecastInputs` (`status: "available"` with `originMonth`, `earners`, `socialSecurity` and `lifeEvents` — 1 earner and 1 `earner_death` without `ssSurvivorElection` for a single worker, or 2 earners and `ssSurvivorElection` for a couple — or `status: "unavailable", reason: "schedule_not_representable"` when the schedule exceeds Plan bounds such as a living-spouse step past age 75).

Unsupported elections — including `pre_deemed_filing_cohort` (birth before January 2, 1954), `no_own_record` (all supplied PIAs are `$0.00`), `death_before_claim` (single worker dies on or before first eligible retirement month), `survivor_below_min_age` (surviving spouse younger than age `60y0m` at first death of an insured spouse), `death_before_eligibility` (both spouses die before benefit eligibility), or any declared `specialCircumstances` (`restricted_application`, `divorced_or_remarried`, `disability`, `child_in_care_or_family_maximum`, `earnings_test`, `historical_wep_gpo`, `survivor_switching`) — exit `0` with `ok: true`, `status: "unsupported"` and named `reasons[]`, withholding `bestPair` and `forecastInputs` while preserving valid sibling rows. Malformed requests (missing or null PIA, non-dime precision, duplicate pairs, fractional ages, `bAgeMonths` supplied for a single worker or omitted for two spouses, unknown keys) exit `1` with `invalid_input` and an input pointer.

On the bundled two-earner sample (both born January 2, 1964, PIAs $3,000 and $1,000, deaths January 2044 and January 2055), claiming 70/62 pays $1,148,640.00 lifetime ($700/mo, then $4,920/mo joint, then $3,720/mo survivor) and breaks even against 62/62 in `2045-02` at 0% real discount (`2051-08` at 3%). Omitting `claimPairs` selects 70/66 at $1,154,052.00 ($3,719/mo survivor after per-component dollar rounding), breaking even in `2044-10` at 0% real discount (`2052-02` at 3%). For a one-earner couple with $3,000 and $0.00 PIAs on the same dates, 62/62 pays $990,900.00 ($2,100 own + $975 pure spousal, then $2,475 survivor), 67/67 pays $1,098,000.00 ($3,000 + $1,500, then $3,000), and 70/62 or 70/67 pays $1,117,440.00 ($0 until earner A claims at 70, then $3,720 + $1,500, then $3,720). For a single worker ($3,000 PIA, born January 2, 1964, death January 2044), claiming at 62, 66, 67, and 70 pays $453,600.00, $470,400.00 (9-age grid winner), $468,000.00, and $446,400.00. Merge `forecastInputs` into the synthetic base plan and replay every month directly through `ops validate-forecast` and `ops forecast`:

```sh
planfi ops sample compare-social-security-claiming | planfi --json ops compare-social-security-claiming > comparison.json
jq --slurpfile c comparison.json '{plan: (. + ($c[0].result.forecastInputs | {earners, socialSecurity, lifeEvents})), months: 349}' examples/social-security-claiming/base-plan.json > replay.json
planfi --json ops validate-forecast replay.json
planfi --json ops forecast replay.json | jq '[.result[0,1,96,97,216,217,348,349].retirementSpending.funded.amount]'
```

[Base plan](../examples/social-security-claiming/base-plan.json) · [Statutory rules and legacy routine scope](invest-retirement-tax.md#compare-married-social-security-claiming-dates)

## Compare annual RMDs with and without charitable distributions

Run `planfi ops sample compare-rmd-schedule | planfi --json ops compare-rmd-schedule` or call `planning.CompareRMDSchedule(ctx, req)` for standalone inline inputs without opening or creating `--db`. To read saved household retirement accounts, scenario beneficiary/return assumptions, and saved Qualified Charitable Distributions from `--db FILE` (or `PLANFI_DB`), call `(*planning.Household).CompareRMDSchedule(ctx, req)` or pass `scenarioId` and/or `accountIds` to `planfi --db FILE --json ops compare-rmd-schedule`. Supply one or more living original owners (`firstCalendarYear >= 2026`, whole-year horizon `years` from `1` through `50` with attained owner ages `0`–`120` throughout) using:

- **Inline accounts:** Either single-owner `ownerBirthDate` (`YYYY-MM-DD`) or multi-owner `owners[]` (`id`, `birthDate`, mutually exclusive with `ownerBirthDate` and `ownerId`), plus one or more named, fully pretax `accounts[]` (`id`, optional `ownerId` required when multiple owners are declared, `type` of `traditional_ira` or `workplace_pretax`, required nonnegative `priorDecemberBalance` in `USD`, optional `annualReturnBps` integer from `-10000` through `10000` defaulting to `0`, optional `soleSpouseBirthDate` in `YYYY-MM-DD`, and optional `deferFirstRmd` boolean). Pass optional `iraRmdMode: "aggregate"` (default `"per_account"`) and optional `iraFundingOrder` to aggregate Traditional IRA RMDs and QCD offsets per owner under 26 CFR §1.408-8 Q&A-9 (never aggregating across spouses) while keeping `workplace_pretax` plans strictly isolated per 26 CFR §1.401(a)(9)-8. Pass optional `deferFirstRmd: true` (at request or account level, or inherited from a saved scenario IRA) to model the IRC §401(a)(9)(C)(i) first-year April 1 RBD deferral (deferring each owner's Year 1 RMD into Year 2 while leaving the Year-1 closing balance unreduced for Year 2's divisor). Pass optional `actualDistributions[]` (`accountId`, `calendarYear`, nonnegative `amount`) to quantify IRC §4974(a) 25% standard and IRC §4974(e) 10% timely corrected shortfall excise penalties on both `baseline` and `withQcd` rows and `totals` (`shortfall`).
- **Saved inventory accounts (`accountIds`):** Either `ownerBirthDate` with active same-owner saved account IDs, or `owners[]` with active saved account IDs across listed spouses (`traditional-ira`, `401k`, `403b`, or `457b`, each with a single owner). Each account must have a known statement valuation on the exact prior December 31 (`(firstCalendarYear-1)-12-31`, breaking same-date ties by latest revision while ignoring newer statements such as `2026-06-30`). For `401k` statements with `designatedRothBalance`, PlanFi subtracts the RMD-exempt Roth balance (emitting a known `$0.00` pretax balance when 100% Roth).
- **Saved scenario (`scenarioId`, optional `ownerId`, optional `owners[]`, optional `includeSavedQcds`):** Resolves `householdRmd.accounts` (`traditional_ira`) followed by `householdBenefits.accounts` of kind `401k` (`workplace_pretax`, skipping HSAs and subtracting `designatedRoth.openingBalance`), `annualReturn` (exact basis points), sole-spouse beneficiary dates, and stored exact `YYYY-MM-DD` owner birth dates (never fabricating month/day from `birthYear` alone). Supplying `ownerId` filters a multi-owner scenario to one spouse; omitting `ownerId` evaluates all spouses in one unified household schedule (resolving each spouse's unambiguous exact birth date from the scenario or `owners[]`, and rejecting ambiguous owner-to-account or same-birth-year date mappings with `invalid_input`). Passing both `scenarioId` and `accountIds` uses inventory prior-December-31 balances as authoritative while inheriting matching scenario return, sole-spouse, and statutory guardrail metadata.
- **Hybrid:** Supplying `accountIds` or `scenarioId` together with inline `accounts` evaluates saved accounts first followed by inline accounts (rejecting duplicate IDs at `/accounts/<j>/id` and requiring explicit `accounts[j].ownerId` whenever multiple owners are present).

Supply optional `qcdElections[]` (or omit / pass `[]` for no inline charitable gifts). Each election names a `traditional_ira` `accountId`, a Gregorian `date` within the projection horizon on or after that account owner's age 70½ date (using month-end clamping), a positive `USD` `amount`, and `qualification: "direct_eligible_charity_no_offset"`. With `scenarioId`, omitted `includeSavedQcds` loads saved scenario QCDs (for all resolved owners, matching resolved traditional IRAs, within `[firstCalendarYear, firstCalendarYear+years-1]`) when `qcdElections` is omitted or empty, and uses inline `qcdElections` only when non-empty; set `includeSavedQcds: false` for a baseline-only or inline-only run, or `includeSavedQcds: true` to combine saved and inline QCDs under each owner's independent `$111,000.00` 2026 per-owner limit (`$222,000.00` combined for a married couple, rejecting `$111,000.01` for either spouse). A valid in-horizon gift in a later calendar year returns `status: "unsupported"` with `code: "qcd_year_unsupported"`, while later years with no charitable election remain projectable under the bundled lifetime tables.

Each complete response returns `status: "complete"`, `rows[]` ordered by ascending `calendarYear` then resolved account order, combined household `totals` (`baseline` and `withQcd`), and `unsupportedElections: []`. Each row includes `calendarYear`, optional `ownerId` (included when `owners[]` is supplied or multiple owners are resolved, omitted on single-owner requests for 100% backward compatibility), `ownerAge`, `accountId`, `table` (`"II"` or `"III"`) and `divisor` when at or above that owner's RMD start age (both omitted before RMD age), and both `baseline` and `withQcd` records (`priorDecemberBalance`, `grossRmd`, `paidToCharity`, `appliedQcd`, `excessQcd`, `taxableRmd`, `endingBalance`, and optional `shortfall`). Each account funds its own RMD in the distribution year (or aggregates per owner under `iraRmdMode: "aggregate"`): dated gifts process in date order (saved before inline on ties), `appliedQcd = min(paidToCharity, grossRmd)`, `excessQcd = paidToCharity - appliedQcd`, `taxableRmd = grossRmd - appliedQcd`, and annual growth applies once to the residual balance `priorDecemberBalance - paidToCharity - taxableRmd` rounded to nearest cent, half away from zero. Each path's `totals` sum the five distribution fields across all rows and sum only the final year's `endingBalance` across accounts.

Declared `specialCircumstances[]` (`inherited_account`, `still_working_deferral`, `first_year_april_deferral`, `mixed_ira_basis`, `post_70_5_deduction_offset`, `split_interest_qcd`, `ongoing_sep_simple`, `cross_account_rmd_funding`, `beneficiary_change`), scenario-stored guardrails (`openingNondeductibleBasis > 0`, current-employer `stillWorkingDeferral: true`, sole-spouse `beneficiary.throughYear < lastCalendarYear`), or an uncovered post-2026 gift year exit `0` with `ok: true`, `status: "unsupported"`, `rows: []`, omitted `totals`, and structured `unsupportedElections[]`. Missing or archived `scenarioId` and unknown `accountIds[i]` exit `1` with `error.code: "not_found"` and RFC 6901 `error.pointer` (`/scenarioId`, `/accountIds/<i>`); ineligible account kinds, missing/unknown prior-December-31 valuations, missing exact DOB, owner/year mismatches, cap breaches, and structural errors exit `1` with `invalid_input` and `error.pointer`.

```sh
# Standalone inline comparison (does not open or create --db):
planfi ops sample compare-rmd-schedule | planfi --json ops compare-rmd-schedule
planfi --json ops schema -example compare-rmd-schedule
planfi ops typescript compare-rmd-schedule

# Saved-household comparison against prior-December-31 statements (synthetic --db):
planfi --db /tmp/planfi-rmd-demo.sqlite --json ops save-investment-account <<'EOF'
{"account":{"id":"ira-main","name":"Main Traditional IRA","owners":["Juniper"],"institution":"Example Custodian","kind":"traditional-ira","asOf":"2025-12-31","balance":{"status":"known","value":{"currency":"USD","amount":"265010.07"}}}}
EOF
planfi --db /tmp/planfi-rmd-demo.sqlite --json ops save-investment-account <<'EOF'
{"account":{"id":"old-401k","name":"Former 401(k)","owners":["Juniper"],"institution":"Example Plan","kind":"401k","asOf":"2025-12-31","balance":{"status":"known","value":{"currency":"USD","amount":"100010.07"}},"designatedRothBalance":{"currency":"USD","amount":"15000.00"}}}
EOF
planfi --db /tmp/planfi-rmd-demo.sqlite --json ops compare-rmd-schedule <<'EOF'
{"accountIds":["ira-main","old-401k"],"ownerBirthDate":"1953-01-02","firstCalendarYear":2026,"years":2,"qcdElections":[{"accountId":"ira-main","date":"2026-01-01","amount":{"currency":"USD","amount":"4010.07"},"qualification":"direct_eligible_charity_no_offset"}]}
EOF
```

On the bundled sample (owner born `1953-01-02`, `$265,000.00` traditional IRA, `0` bps return, `$4,000.00` QCD on `2026-01-01`), 2026 uses Table `III` divisor `26.5` (`$10,000.00` gross RMD, `$4,000.00` applied QCD, `$6,000.00` taxable RMD, `$255,000.00` closing balance) and 2027 uses divisor `25.5` (`$10,000.00` gross RMD, `$245,000.00` closing balance), totaling `$20,000.00` baseline taxable RMD versus `$16,000.00` with the QCD. On the saved-household example above, `ira-main` (`$265,010.07`) produces `$10,000.38` gross RMD (`$5,990.31` taxable after the `$4,010.07` QCD) and `old-401k` (`$100,010.07` less `$15,000.00` exempt designated Roth = `$85,010.07` pretax) produces `$3,207.93` gross and taxable RMD in 2026. [Statutory rules and timing assumptions](invest-retirement-tax.md#compare-annual-rmds-with-and-without-charitable-distributions)

## Compare inherited IRA 10-year and EDB distribution schedules

Run `planfi ops sample compare-inherited-ira | planfi --json ops compare-inherited-ira` or call `planning.CompareInheritedIRA(ctx, req)` for standalone inline inputs without opening or creating `--db`. To resolve an active saved household `traditional-ira` or `roth-ira` statement balance on the exact prior December 31 (`(firstCalendarYear-1)-12-31`), call `(*planning.Household).CompareInheritedIRA(ctx, req)` or pass `accountId` with `--db FILE` / `PLANFI_DB`.

Supply either inline `accountType` (`traditional` or `roth`) + nonnegative `priorDecemberBalance` (`USD`), OR saved `accountId` (mutually exclusive with `priorDecemberBalance`), along with `ownerBirthDate`, `ownerDeathDate`, `beneficiaryClass` (`non_edb`, `surviving_spouse`, `disabled`, `chronically_ill`, `not_more_than_10_years_younger`, `minor_child`, `trust`, or `estate`), `beneficiaryBirthDate` (required for individual beneficiary classes), optional `annualReturnBps` (`-10000`..`10000`, default `0`), optional `firstCalendarYear` (defaults to `deathYear + 1`), optional `years` (`1`..`50`), and optional `specialCircumstances[]`.

Each complete response returns `status: "complete"`, `ruleSummary` (RBD determination, `annualRmdsRequired`, `recalculatesDivisor`, `firstRmdYear`, `majorityYear`, `mandatoryEmptyYear`, `tenYearDeadlineYear`), three `schedules[]` in fixed order (`minimum_only`, `level_10_year`, `lump_sum_year_10`) with exact integer-cent `USD` cash flows and IRS Pub. 590-B Table I divisors, and `unsupportedElections: []`. Pre-2020 deaths (`pre_2020_death`), trusts (`trust_beneficiary`), estates (`estate_beneficiary`), and declared `specialCircumstances[]` exit `0` with `ok: true`, `status: "unsupported"`, `schedules: []`, omitted `ruleSummary`, and structured `unsupportedElections[]`.

```sh
planfi ops sample compare-inherited-ira | planfi --json ops compare-inherited-ira
planfi --json ops schema -example compare-inherited-ira
planfi ops typescript compare-inherited-ira
planfi ops python compare-inherited-ira
```

For a minor child, both payout strategies target the year the child turns 31. For example, a child who inherits $69,000 in 2025 and turns 21 in 2031 has until 2041. At zero growth, `level_10_year` pays $4,312.50 each year from 2026 through 2041. With a starting Table I divisor of 69, `lump_sum_year_10` pays $1,000 each year through 2040 and the remaining $54,000 in 2041. For other eligible designated beneficiaries on a life-expectancy schedule, choosing to empty the account by the tenth year after the owner's death is voluntary. Both strategies still pay any required annual distribution.

On the bundled sample (`$316,000.00` Traditional IRA, `0` bps, owner born `1952-06-15`, died `2026-04-01` on RBD, `non_edb` beneficiary born `1972-06-15`), `minimum_only` and `lump_sum_year_10` take exact `$10,000.00` non-recalculated Table I RMDs (`31.6`–`23.6`) in years 1–9 (`2027`–`2035`) and empty `$226,000.00` in year 10 (`2036`), while `level_10_year` withdraws `$31,600.00` per year. [Inherited IRA statutory rules](invest-retirement-tax.md#compare-inherited-ira-10-year-and-edb-distribution-schedules)

## Compare Roth conversion headroom and cliff-capped candidates

Run `planfi ops sample compare-roth-conversions | planfi --json ops compare-roth-conversions` or call `planning.CompareRothConversions(ctx, req)` for an inline `plan` without opening a household store, or pass `"scenario": "baseline"` with `--db FILE` / `h.CompareRothConversions(ctx, req)` to evaluate a saved household scenario (including linked Budget cash). Supply either a conversion-free 2026 `plan` or a saved `scenario` ID (not both), same-owner traditional `sourceId` and Roth `destinationId`, conversion `month` (`1`–`12`), optional `amounts` (0–16 nonnegative USD values), optional `preferentialIncome` (nonnegative USD decision-year LTCG and qualified dividends stacked under 2026 Schedule D 0%/15%/20% thresholds: `$49,450`/`$545,500` single, `$98,900`/`$613,700` MFJ), optional `netInvestmentIncome` (nonnegative USD IRC §1411 NII evaluated at 3.8% above `$200,000` single / `$250,000` MFJ AGI/MAGI), optional 2026 state income tax inputs (`stateCode`: uppercase two-letter code, `stateTaxElection`: `"full_year_ma_ordinary_fully_taxable"` | `"full_year_fl"` | `"other"`, and `stateBaselineTaxableIncome` for `MA` including explicit `$0.00`), and optional `requiredTaxTreatments` (`state_tax`, `preferential_gains`, `niit`, `itemized_deductions`, `irmaa_appeal`).

When `preferentialIncome`, `netInvestmentIncome`, and state inputs are omitted, output and `exclusions[]` remain byte-identical to v1. Supplying `preferentialIncome` removes `"preferential_gains"` from `exclusions[]` (and satisfies `"preferential_gains"` in `requiredTaxTreatments`), adds `preferentialTax` and `deltaPreferentialTax` to evaluated candidates, includes preferential tax in `federalIncomeTax` and `deltaFederalIncomeTax`, and deducts incremental preferential tax from conversion-date cash sufficiency and projected cash. Supplying `netInvestmentIncome` similarly removes `"niit"` from `exclusions[]`, adds `niitMagi`, `niitTax`, and `deltaNiitTax` to evaluated candidates, includes NIIT in `federalIncomeTax` and `deltaFederalIncomeTax`, and tightens `cash_limited` headroom and projected cash accordingly. Because NII is a classification of investment income drawn from ordinary income and/or `preferentialIncome`, IRC §1411 `niitMagi` equals AGI (`grossOrdinary + taxableIRA + taxableSocialSecurity + preferentialIncome`) without double-counting `netInvestmentIncome`.

Supplying a supported, fully specified 2026 state election (`FL` with `full_year_fl`, or `MA` with `full_year_ma_ordinary_fully_taxable` and explicit nonnegative `stateBaselineTaxableIncome`) removes `"state_tax"` from `exclusions[]` (and satisfies `"state_tax"` in `requiredTaxTreatments`), emits `stateCode` and `stateRulesVersion: "us-state-income-2026.1"` on the `complete` result, adds `stateIncomeTax` and `deltaStateIncomeTax` (including explicit `$0.00`) to every evaluated candidate, and debits only `deltaStateIncomeTax` once in the conversion month during both headroom search and forecast replay so subsequent cash growth, spending, and 12-/36-month cash reflect the payment date (baseline MA liability is informational under the separately funded election). Unmodeled states (e.g., `"CA"`) return `status: "unsupported"` (`state_tax` at `/stateCode`), `stateTaxElection: "other"` (part-year residency, unrecovered MA IRA basis, or local taxes) returns `status: "unsupported"` (`state_tax` at `/stateTaxElection`), missing election or MA base returns `status: "insufficient_input"` (`missing_state_tax_election` or `missing_state_taxable_income`), and malformed inputs (lowercase/invalid `stateCode`, unknown/mismatched election, state fields without `stateCode`, negative base, or supplied `FL` base) exit `1` with `invalid_input` and the offending RFC 6901 pointer. Legacy plan-level state fields (`taxSettings.stateCode`, `householdBenefits.stateTax`, `multiStatePartYearTax`, `relocation`, `householdCashFlow.stateCode`) continue to fail closed as `unsupported/state_tax`.

```sh
planfi --json ops compare-roth-conversions examples/compare-roth-conversions-ma-2026.json
```

On [compare-roth-conversions-ma-2026.json](../examples/compare-roth-conversions-ma-2026.json) (2026 single age 65, `$55,000` ordinary income, `$10,000` cash, MA baseline taxable income `$50,000.00`), converting `$100.00` adds `$12.00` federal tax and `$5.00` MA tax (`stateIncomeTax: "2505.00"`, `deltaStateIncomeTax: "5.00"`), leaving `$6,529.00` December cash (`$6,534.00` under FL). Lowering opening cash to `$17.00` sets the cash-limited MA maximum to `$100.04` (`$12.00` federal + `$5.00` state = `$17.00`) while `$100.05` becomes `cash_limited`. Above the 2026 MA `$1,107,750.00` surtax threshold (`B = $1,107,650.00`), converting `$200.00` incurs `$14.00` incremental MA tax (`5%` on `$200` + `4%` surtax on `$100`).

When using a saved `scenario`, you may also pass optional `accountIds` (nonempty, unique saved investment account IDs) and optional `expectedRevisions` (`{ "<accountId>": <revision> }`, requiring `accountIds`) to overlay dated statements (such as `2025-12-31` `traditional-ira` and `roth-ira` statements for a 2026 scenario) in one read-only household snapshot without mutating stored state. Stale `expectedRevisions` fails fast with `revision_conflict` and RFC 6901 pointer `/expectedRevisions/<accountId>`; supplying `accountIds` or `expectedRevisions` without `scenario` (or `expectedRevisions` without `accountIds`) exits `1` with `invalid_input` and the exact JSON pointer (`/accountIds` or `/expectedRevisions`).

The operation evaluates 12 months, or 36 months when `householdRmd.medicareSurcharges` is configured so December of the 2028 two-year lookback premium year is included. `thresholds[]` reports `ordinary_bracket`, `marketplace_400_fpl`, and `medicare_irmaa` in fixed order with exact cent-accurate headroom (`at_threshold`, `source_limited`, `cash_limited`, `rmd_blocked`, `already_above`, `no_next_threshold`, or `not_applicable`). `candidates[]` deduplicates and sorts `$0.00`, each defined threshold maximum, the combined minimum (`all_caps`), and caller amounts, replaying every executable row through the standard forecast engine.

Missing required financial elections — opening nondeductible IRA basis per owner (including `$0.00`), decision-year `incomeTaxFunding` or `seniorDeductions`, `socialSecurityTax` when Social Security is modeled, or Medicare lookback `historicalIncome` / `futureTable` — return `ok: true` with `status: "insufficient_input"`, structured `issues[]`, and empty `thresholds` and `candidates`. Conversion-independent federal-only `householdBenefits` schedules (401(k)/HSA contributions, qualified reimbursements, and taxable workplace RMDs/withdrawals without `householdBenefits.stateTax`) and fixed 2026 `householdRmd.qualifiedCharitableDistributions` are supported with exact `ops forecast` replay parity—including later-month benefit cash-transfer limits, stacked workplace RMD taxation, reduced baseline taxable RMDs/MAGI, and RMD-first conversion limits. Nonempty `requiredTaxTreatments`, modeled exclusions (including `householdBenefits.stateTax`, which fails closed as `state_tax`), unsupported schedules (such as `withdrawalOrder`, overlapping voluntary IRA withdrawals, or nonzero basis with growth or contributions), or tax years outside 2026 return `ok: true` with `status: "unsupported"`. Every result lists `exclusions[]`. Existing 2026 conversion events, cross-owner IDs, invalid months, negative or excessive amounts, and malformed plans exit `1` with `invalid_input` and an RFC 6901 pointer.

```sh
planfi --json ops schema -compact compare-roth-conversions
planfi ops sample compare-roth-conversions | planfi --json ops compare-roth-conversions
```

On the bundled sample (single age 65, `$55,000` ordinary income, `$24,150` total deduction, `$30,850` baseline taxable income), exact 12% bracket headroom is `$19,550.00` (annual federal tax rises from `$3,454.00` to `$5,800.00`; month-12 cash `$4,200.00`). One more cent (`$19,550.01`) crosses into the 22% bracket while reported tax rounds to `$5,800.00`; `$19,551.00` raises tax to `$5,800.22`. [Roth conversion CLI walkthrough](walkthroughs/compare-roth-conversions.md) · [Roth conversion headroom rules and boundaries](invest-roth-workplace.md#compare-roth-conversion-headroom-for-tax-year-2026)

## Compare 529 college funding, SECURE 2.0 Roth rollover, and liquidation

Run `planfi --json ops compare-529-funding examples/compare-529-funding.json` (or pipe `planfi ops sample compare-529-funding`) or call `planning.Compare529Funding(ctx, req)` for standalone inline use; inline calls run completely offline without opening or creating `--db`. Pass `--db FILE` with `"accountId"` (reading a saved `kind: "529"` household investment account) via `h.Compare529Funding(ctx, req)` (`householdAccess: "read"`).

Supply either inline `asOf` and nonnegative `openingBalance`, or `"accountId"` (with optional `asOf` defaulting to the account's latest statement date and optional inline overrides for `openingBalance`, `openingBasis`, and `rollover.accountOpenedOn`, including observable `$0.00` overrides). When `"accountId"` is supplied, PlanFi reads the active `kind: "529"` account, retained statements, and `InvestmentFlow` history in one read-only snapshot, resolves opening basis from the newest verified statement `contributionBasis` or `$0.00` closing statement anchor plus strictly post-anchor external deposits in `(anchorDate, asOf]`, rejects stale pre-flow balances unless `openingBalance` is explicitly overridden, never infers `rollover.seasonedBalance` or `rollover.accountOpenedOn` from deposit dates, and returns provenance in `result.account` (`accountId`, `revision`, `asOf`, `statementAsOf`, `balanceSource`, `basisSource`, `openedOnSource`, `basisAnchorDate`, plus optional `beneficiary`, `siblingBeneficiaryAccountIds`, and `sharedBeneficiaryWarning` when active sibling `kind: "529"` accounts share the same beneficiary's `$35,000` lifetime Roth rollover cap). Also supply ordered `years` (`0`–`50`, each with nominal `contribution` and `qualifiedExpenseAtAsOfPrices`), optional `annualReturnBps` and `tuitionInflationBps` (`-10000` to `10000`, required when `years` is nonempty), optional `ordinaryFederalRateBps` (`0`–`10000`), optional `liquidationPenaltyWaiverAmount` (IRC §529(c)(6) scholarship waiver removing the 10% additional tax on proportional waived earnings while retaining ordinary federal income tax on all earnings), optional `hybridLiquidation` (`true` to model rolling over up to the scheduled SECURE 2.0 limit and taking a non-qualified liquidation of the unrollable remainder), optional `rollover` evidence (including provider-confirmed remaining `seasonedBalance` and optional `scheduleYears` `1`–`10` for multi-year annual rollover schedules), and optional `requiredTreatments` (`state_tax_recapture`, `state_penalty`, `niit`, `additional_tax_exception`, `beneficiary_change`).

Each completed year ends on the anniversary of `asOf` (February 29 normalizes to March 1 in non-leap years), posting growth, nominal contribution, and inflated expense `(1 + tuitionInflationBps/10000)^n` rounded once half away from zero. Optional per-year `k12ExpenseAtAsOfPrices` (inflated at `tuitionInflationBps`) enforces the statutory IRC §529(c)(7) annual K-12 cap (`$10,000.00` through 2025 under TCJA; `$20,000.00` starting 2026 under OBBBA Pub. L. 119-21 §70413), and optional nominal `studentLoanRepayment` (with optional request-level `priorLifetimeStudentLoanRepayments`) enforces the IRC §529(c)(9) `$10,000.00` per-beneficiary lifetime student-loan repayment cap; amounts above either cap are classified cleanly as `k12Excess`/`studentLoanExcess` and summarized in `capSummary` rather than silently qualified. Partial draws reduce basis pro rata using positive pre-draw earnings; full draws close the ledger and clear remaining basis. Both disposition branches start from the same `leftoverBalance`: `rollover` reports direct trustee-to-trustee transfer capacity under the 15-year gate, `$35,000` lifetime cap, `$7,500`/`$8,600` IRA limit, earned-income floor, and `seasonedBalance` (emitting cent-exact `rollover.schedule[]` tagged `limitBasis: "statutory"` in `2026` and `"projected_flat"` for `2027+` when `rollover.scheduleYears` is set), while `liquidation` reports full non-qualified ordinary federal tax, 10% additional federal tax (less any proportional scholarship waiver), and `netCash`. When `hybridLiquidation: true` is supplied, `hybridLiquidation` allocates pro-rata basis and earnings to the unrollable remainder (`rollover.retained529`), applies any `liquidationPenaltyWaiverAmount`, and reports `totalAfterTaxValue` (`rolloverTransferred + netCash`).

Missing evidence (including an unanchored saved 529 ledger, a post-anchor withdrawal without a subsequent custodian `contributionBasis` statement, or an inbound transfer with unrecorded carryover basis) returns `ok: true` with `status: "insufficient_input"`, RFC 6901 `issues[]`, unknown dependent `Balance` fields, and retained independently determined values (including proved binding zeros such as explicit `$0.00` compensation or an immature saved `openedOn`). Decision years outside `2026` preserve the economic funding ledger while declining federal disposition estimates (`unsupported_year`). Requesting `state_tax_recapture` or `state_penalty` marks both branches `unsupported`, retains federal transfer capacity, and withholds `liquidation.netCash`. Missing saved `accountId` exits `1` with `not_found` at `/accountId`; archived or non-`529` accounts, undated accounts without `asOf`, stale pre-flow balances without `openingBalance`, negative money inputs, invalid dates, opening after `asOf`, `seasonedBalance` above `leftoverBalance`, contradictory rollover history, unknown fields/treatments, or arithmetic overflow exit `1` with `invalid_input` and an RFC 6901 pointer.

```sh
planfi --json ops schema -compact compare-529-funding
planfi --json ops compare-529-funding examples/compare-529-funding.json
```

On [compare-529-funding.json](../examples/compare-529-funding.json) (`$10,000.00` opening, `$8,000.00` basis, 10% return, 5% tuition inflation, `$1,000.00` contribution, `$4,000.00` opening-price expense), July 1, 2026 funds the `$4,200.00` expense from `$12,000.00` available, leaving `$7,800.00` (`$5,850.00` basis, `$1,950.00` earnings). Full liquidation at 22% yields `$429.00` ordinary tax, `$195.00` additional tax, and `$7,176.00` net cash; the 15-year rollover transfers `$6,000.00` seasoned funds and retains `$1,800.00` in the 529. [529 rollover and funding walkthrough](walkthroughs/529-rollover-window.md) · [Statutory rules and exclusions](invest-roth-workplace.md#can-i-move-unused-529-funds-to-the-beneficiarys-roth-ira-today)

## Plan Form 709 5-year 529 superfunding

Run `planfi --json ops plan-529-superfunding examples/plan-529-superfunding.json` (or pipe `planfi ops sample plan-529-superfunding`) or call `planning.Plan529Superfunding(ctx, req)` to evaluate a Form 709 IRC §529(c)(2)(B) 5-year superfunding election completely offline without opening `--db` (`householdAccess: "none"`).

Supply `taxYear`, nonnegative `contributionPerBeneficiary`, optional `giftSplitting` (`false` for a single donor, `true` for a married couple electing IRC §2513 gift-splitting), optional `beneficiaryCount` (`1`–`50`, default `1`), optional `otherAnnualGiftsPerBeneficiary`, and optional `requiredTreatments` (`state_gift_tax`, `gst_tax_allocation`, `prior_five_year_election`, `non_us_spouse_gift_split`). Backed by the embedded `annual_gift_exclusion` table (`$19,000.00` per donor in 2026 under IRS Rev. Proc. 2025-32), the operation computes the `5x` ceiling (`$95,000.00` single / `$190,000.00` gift-splitting married), any immediate Year 1 excess above `5x`, years 1–5 remaining annual gift exclusions (`exclusionBasis: "statutory"` for year 1 and `"projected_flat"` for years 2–5), and the IRC §529(c)(4)(C) estate inclusion schedule if a donor dies during years 1–5.

```sh
planfi --json ops schema -compact plan-529-superfunding
planfi --json ops plan-529-superfunding examples/plan-529-superfunding.json
```

On [plan-529-superfunding.json](../examples/plan-529-superfunding.json) (2026 single donor contributing `$95,000.00` for one beneficiary), the 5-year election allocates `$19,000.00` per year across 2026–2030 with `$0.00` remaining annual exclusion and `$0.00` taxable gift; donor death in Year 3 (2028) pulls back `$38,000.00` (2/5 of the elected contribution) into the gross estate while `$57,000.00` remains a completed lifetime gift. [529 rollover, caps, and superfunding walkthrough](walkthroughs/529-rollover-window.md)

## Compare HSA spend-now versus invest-and-defer strategy

Run `planfi ops sample compare-hsa-strategy | planfi --json ops compare-hsa-strategy` or call `planning.CompareHSAStrategy(ctx, req)` to compare paying current qualified medical expenses (QMEs) from an HSA today (`spend_now`) against paying out-of-pocket and leaving the HSA invested for tax-free compounding and deferred reimbursement (`invest_and_defer`). Inline JSON inputs run completely offline without opening a household database. Pass `--db FILE` with `"hsaAccountId"` (reading a saved `kind: "hsa"` investment account) or `"scenario"` (reading a saved scenario's `householdBenefits` HSA account or `hsaRetirement`, optionally disambiguated by `"hsaAccountId"`) via `h.CompareHSAStrategy(ctx, req)` (`householdAccess: "read"`).

Both strategies conserve household cash flow: under `spend_now`, each year's HSA draw frees the same after-tax cash to invest in the alternative taxable side account (with annual yield taxed at `longTermCapitalGainsRate` for `qualified_dividend` or `currentOrdinaryMarginalRate` for `ordinary_interest`, stepping up `sideAccountCostBasis` by reinvested after-tax yield to prevent double-taxation); under `invest_and_defer`, QMEs are paid out-of-pocket and added nominally to `unreimbursedReceipts`. Annual contributions are capped identically to reviewed 2026 IRS statutory limits (`$4,400` self-only, `$8,750` family, `+$1,000` age 55+ catch-up, floor monthly proration, and Medicare enrollment stop). Opt-in `lastMonthRule` (`eligibleDec1`, `satisfiesTestingPeriod`) models the IRC §223(b)(8) full Year 1 limit and Year 2 testing-period recapture income plus 10% IRC §223(b)(8)(B)(i) additional tax (`testingPeriodRecapture`, `testingPeriodIncomeTax`, `testingPeriodPenalty`), and opt-in `medicarePartAEffectiveMonth` (`1`–`12`) applies the 6-month retroactive Medicare Part A lookback clamped at the age-65 month (omitting either preserves regular monthly proration byte-for-byte). Optional Section 125 payroll FICA savings (`contributionChannel: "payroll_section_125"` with `payrollFicaRate`) are tracked explicitly alongside federal income tax savings.

Terminal HSA valuation follows `terminalWithdrawalKind`: `qualified_medical` is tax- and penalty-free, while `shoebox_then_nonqualified` withdraws up to nominal `unreimbursedReceipts` tax-free and taxes the remainder at `horizonOrdinaryMarginalRate` plus the 20% IRC §223(f)(4) additional tax before age 65 (`0%` penalty at age 65+). Years outside `2026`, `state: "CA"` or `"NJ"` (state HSA non-conformity), or any requested exclusion in `requiredTaxTreatments` return `ok: true` with `status: "unsupported"` and RFC 6901 `issues[]`. Missing conditional elections (`coverage`, `contributionChannel`, `payrollFicaRate`, `horizonOrdinaryMarginalRate`, or an unknown saved HSA account balance) return `ok: true` with `status: "insufficient_input"`. Precedence is `invalid_input` (exit 1) → `unsupported` → `insufficient_input` → `complete`.

```sh
planfi --json ops schema -compact compare-hsa-strategy
planfi ops sample compare-hsa-strategy | planfi --json ops compare-hsa-strategy
```

On the bundled 10-year sample (`$10,000.00` opening HSA, `$2,000.00/yr` QME, 7% return, 2% qualified dividends, 15% LTCG, `qualified_medical`), Year 1 `netAdvantage` is `$21.00` (`breakEvenYear: 1`), the `spend_now` HSA depletes in Year 6 (`$1,718.93` draw, `$281.07` spillover), and Year 10 after-tax wealth is `$18,405.43` (`spend_now`) versus `$19,671.52` (`invest_and_defer`, `netAdvantage: "$1266.09"`). [HSA strategy walkthrough](walkthroughs/compare-hsa-strategy.md)

## Compare pre-65 healthcare bridges and ACA MAGI sensitivity

Run `planfi --json ops compare-healthcare-bridge examples/compare-healthcare-bridge.json` (or pipe `planfi ops sample compare-healthcare-bridge`) or call `planning.CompareHealthcareBridge(ctx, req)` to compare ACA Marketplace immediate enrollment (`aca_immediate`) against an optional COBRA-first then ACA bridge (`cobra_first`) before Medicare (`coverageStartMonth` through the month before `medicareStartMonth`, 1–180 months). Standalone inline JSON inputs run completely offline without opening or creating a household database. Pass `--db FILE` with `"scenario"` via `h.CompareHealthcareBridge(ctx, req)` (`householdAccess: "read"`) to read defaults (including linked Budget cash, scheduled bridge-year Roth conversions, gross Social Security benefits, and tax-exempt interest under IRC §36B(d)(2)(B)) from a saved scenario's `householdRmd.marketplaceCoverage`, optionally overriding individual fields such as `cobra`, `ordinaryIncome`, or `magiDeltas` inline. Saved scenarios with unmodeled MAGI drivers during the bridge (active RMDs, scheduled IRA withdrawals, non-zero IRA nondeductible basis with conversions, survivor Social Security life events, or retirement earnings-test elections) fail closed with `status: "unsupported"` at `/scenario`.

Calendar year `2026` uses enacted 2025 HHS Federal Poverty Level guidelines (contiguous 48/DC, `AK`, and `HI`), IRS Rev. Proc. 2025-25 applicable percentages, Form 8962 monthly installment rounding, and IRS Rev. Proc. 2025-32 federal ordinary income tax brackets (`ruleBasis: "enacted_2026"`). Bridges extending into `2027+` require an explicit `futureRulesPolicy: "freeze_2026"` election (`ruleBasis: "frozen_2026_schedule"`, with exact rational annual ACA premium compounding by `marketplace.annualPremiumInflationBps` and verbatim COBRA quotes); omitting `futureRulesPolicy` on a `2027+` bridge returns `ok: true` with `status: "insufficient_input"` (`missing_future_rules_policy` at `/futureRulesPolicy`). Pre-2026 start dates (`unsupported_tax_year`), `married_separate`/`head_of_household` filing statuses (`unsupported_filing_status`), or any excluded treatment requested in `requiredTreatments` return `ok: true` with `status: "unsupported"` and RFC 6901 `issues[]`.

For any calendar year with both COBRA and ACA months, full calendar-year MAGI governs the ACA applicable percentage applied strictly to the ACA-covered months (emitting `split_year_full_year_magi`). For split-age `married_joint` couples where one spouse turns 65 earlier, pass optional `spouseTransition` (`firstMedicareStartMonth` strictly between `coverageStartMonth` and `medicareStartMonth`, `postTransitionMarketplace`, and optional `postTransitionCobra.monthlyPremium`): starting at `firstMedicareStartMonth`, PlanFi keeps the tax-household FPL `householdSize` unchanged (IRC §36B(d)(1)) while switching monthly ACA/COBRA quotes to the single-spouse post-transition rates (including mid-year transitions and `magiSensitivity`) and satisfies `requiredTreatments: ["couple_split_age_medicare"]`. Optional `cashFlow` (`openingCash`, `annualOtherSpending`) tracks monthly pre-reconciliation cash balances assuming no advance PTC credits, reporting `lowestCash`, `lowestCashMonth`, `sufficient`, `maxShortfall`, and any partial final-year `unsettledFinalYearCredit` / `unsettledFinalYearFederalTax`. `magiSensitivity` reports the 7-tier FPL threshold table (`100`–`400%`), exact 1-cent `cliff400Fpl` subsidy loss, and signed ordinary-income delta points with integer basis-point marginal federal tax, ACA surtax, and combined effective rates.

```sh
planfi --json ops schema -compact compare-healthcare-bridge
planfi --json ops compare-healthcare-bridge examples/compare-healthcare-bridge.json
```

On [compare-healthcare-bridge.json](../examples/compare-healthcare-bridge.json) (single California household, 24-month bridge `2026-01`..`2028-01` under `freeze_2026`, `$45,000.00` ordinary income, `$1,221.30/mo` SLCSP and enrollment, `$800.00/mo` 18-month COBRA, `$25,000.00` opening cash), `aca_immediate` totals `$8,604.00` net premium (`$9,956.00` ending cash, `$4,043.70` lowest cash in `2027-11`) versus `$16,551.00` for `cobra_first` (`$2,009.00` ending cash, `$1,273.50` lowest cash in `2027-11`), saving `$7,947.00` with `aca_immediate`. An extra `+$1,000.00` of ordinary income at `$45,000.00` incurs `3030` bps combined (`1200` bps federal tax + `1830` bps ACA phase-out surtax, `+$303.00`), while raising baseline income to `$70,000.00` (`>400%` FPL) flips the lower-cost strategy to `cobra_first` by `$7,583.40`. [Marketplace coverage rules](invest-retirement-tax.md#model-federal-marketplace-premium-credits-in-2026)

## Compare multi-year charitable giving strategies

Run `planfi ops sample compare-charitable-giving | planfi --json ops compare-charitable-giving` or call `planning.CompareCharitableGiving(ctx, req)` (inline, offline with no database) or `(*planning.Household).CompareCharitableGiving(ctx, req)` (with `--db FILE`, `householdAccess: "read"`) to compare up to five charitable giving strategies side by side over an identical multi-year horizon (`1`–`10` calendar years, starting in `2026` or later): `annual_cash`, `appreciated_lots`, `cash_daf_bunching`, `appreciated_lots_daf_bunching`, and `qcd`. Every eligible strategy delivers the same `totalCharitableTarget` over the horizon so multi-year Donor-Advised Fund (DAF) bunching, appreciated-lot gifting, and annual Qualified Charitable Distributions (QCDs) are ranked on an equal footing.

Supply `firstCalendarYear` (`>= 2026`), `years` (`1`–`10`), positive `annualGiving`, nonnegative `ordinaryIncome`, and `filingStatus` (`single`, `married_joint`, `married_separate`, or `head_of_household`, unless hydrated from `scenarioId`). Optional fields cover `bunchYears` (`2`..`years`; defaults to `years`, or `2` when `years == 1` which marks bunching strategies `horizon_too_short_for_bunching`), `taxpayerBirthDates` (`YYYY-MM-DD`, needed for age-65+ standard/senior deductions, age-70½ QCDs, and automatic Medicare enrollee derivation), `longTermCapitalGains`, `otherNetInvestmentIncome`, `socialSecurityBenefits`, `stateAndLocalTaxesPaid`, `otherItemizedDeductions`, `priorCashCarryforward`, `priorLtcgLotCarryforward`, inflation and IRMAA settings (`inflationBps`, `givingInflationBps`, `incomeInflationBps`, `healthcareInflationBps`, `irmaaIndexing`: `"projected_indexed"` default or `"frozen_2027"`, `medicareEnrollees`), inline `appreciatedLots`, inline `traditionalIras` with `includeRmdInOrdinaryIncome` (`false` default adds computed RMDs to baseline `ordinaryIncome`; `true` treats `ordinaryIncome` as already including year-1 RMD), and `requiredTaxTreatments`.

To hydrate open long-term (`> 1 year` held) appreciated taxable brokerage lots, saved Traditional IRAs, or scenario birth/filing context from a saved household in one read-only snapshot (`--db FILE`), pass `asOf` (`YYYY-MM-DD`) with `includeHouseholdBrokerageLots: true` (or `brokerageAccountIds`), `iraAccountIds`, and/or `scenarioId`. Inline `appreciatedLots` and household brokerage hydration are mutually exclusive to prevent double-counting lots. When household brokerage hydration runs, `householdValuation` reports `valuationStatus` (`"complete"` or `"incomplete"`), `eligibleAppreciatedFmv` (with `status: "unknown"` whenever an open taxable lot lacks a same-day `asOf` saved quote or cost basis), `hydratedIraCount`, and structured `diagnostics[]`.

Each `complete` response returns `rulesBasis` (including `rulesVersion: "2026.7"`), `baseline` (no-giving federal tax and 2-year Medicare IRMAA schedule), `recommendedStrategy`, and deterministically ranked `strategies[]` (eligible strategies ranked by `totalTaxBenefit` descending, then `currentTaxSavings + irmaaSavings`, then canonical tie-breaker; ineligible strategies follow with `ineligibleReason` and omitted `rank`). Every eligible strategy satisfies `totalTaxBenefit == currentTaxSavings + irmaaSavings + avoidedCapitalGainsTax + avoidedEmbeddedIraTax`, `netAfterTaxCost == totalCharitableGiving - totalTaxBenefit`, and `totalCharitableGiving == totalCharitableTarget`, with per-year `agiFloorAmount`, `itemizedCharitableAllowed`, `section68Reduction`, `nonItemizerCashDeduction`, `seniorEnhancedDeduction`, `carryforwardUsed`, `carryforwardConsumedWithoutBenefit`, `carryforwardGenerated`, and `selectedLots`. Unsupported statutory elections in `requiredTaxTreatments` (`state_tax`, `private_foundation`, `short_term_appreciated_property`, `post_70_5_deduction_offset`, `split_interest_qcd`) or positive Social Security / Medicare IRMAA on `married_separate` or `head_of_household` return `ok: true` with `status: "unsupported"`, empty `strategies: []`, omitted `baseline` and `recommendedStrategy`, and structured `unsupportedElections[]`.

```sh
planfi --json ops schema -compact compare-charitable-giving
planfi ops sample compare-charitable-giving | planfi --json ops compare-charitable-giving
```

On the bundled 3-year married-filing-jointly sample (`$15,000.00/yr` target = `$45,000.00`, `$180,000.00` pre-RMD ordinary income, `$20,000.00` SALT, `$10,000.00` other itemized, `$60,000.00` `VTI` lot with `$20,000.00` basis, `$500,000.00` Traditional IRA), baseline 3-year federal tax is `$73,264.24` (`$0.00` IRMAA). `appreciated_lots_daf_bunching` ranks #1 with `$12,970.43` total tax benefit (`$8,470.43` current tax savings + `$4,500.00` avoided LTCG, `$32,029.57` net after-tax cost, `2882` bps), ahead of `qcd` (`$11,088.00`, `2464` bps), `appreciated_lots` (`$10,108.29`), `cash_daf_bunching` (`$8,470.43`), and `annual_cash` (`$5,608.29`).

Compare a 3-year married retiree household (both age 73, `$200,000.00` ordinary income including RMD, `$18,000.00` other itemized, `$10,000.00/yr` giving) directly via stdin:

```sh
planfi --json ops compare-charitable-giving <<'EOF'
{
  "firstCalendarYear": 2026,
  "years": 3,
  "bunchYears": 3,
  "filingStatus": "married_joint",
  "taxpayerBirthDates": ["1953-06-15", "1953-06-15"],
  "annualGiving": {"currency": "USD", "amount": "10000.00"},
  "ordinaryIncome": {"currency": "USD", "amount": "200000.00"},
  "otherItemizedDeductions": {"currency": "USD", "amount": "18000.00"},
  "medicareEnrollees": 0,
  "includeRmdInOrdinaryIncome": true,
  "traditionalIras": [
    {
      "id": "ira-a",
      "ownerBirthDate": "1953-06-15",
      "priorDecemberBalance": {"currency": "USD", "amount": "500000.00"}
    }
  ]
}
EOF
```

Over the equal 3-year `$30,000.00` horizon, baseline federal tax is `$72,882.00` (`$24,294.00/yr`). `qcd` ranks #1 with `$7,392.00` tax savings (`$2,464.00/yr` as the `$10,000.00/yr` AGI drop also restores `+$1,200.00/yr` of OBBBA senior deduction), beating `cash_daf_bunching` (`$2,530.00`, after the `$1,000.00` 0.5% AGI floor in Year 1) and `annual_cash` (`$1,320.00`, `$440.00/yr` from the `$2,000.00` IRC §170(p) non-itemizer cash deduction). [2026 OBBBA charitable and IRC §68 statutory rules](invest-retirement-tax.md#compare-charitable-giving-strategies-under-2026-obbba-rules)

## Compare defined-benefit pension elections

Run `planfi ops sample compare-pension-elections | planfi --json ops compare-pension-elections` or call `planning.ComparePensionElections(ctx, req)` to evaluate defined-benefit pension election tiers side by side completely offline without opening or creating `--db` (`domain: "forecast"`, `householdAccess: "read"`). The operation compares `1`–`8` caller-supplied monthly annuity options (Single-Life, Joint-and-Survivor `50%` / `75%` / `100%`, or custom `survivorPctBps` in `0..10000` with optional `colaBps` in `0..1000`), an automatic Traditional IRA direct lump-sum rollover (`lump_sum_ira_rollover` when `lumpSum` is supplied), and an opt-in direct taxable lump-sum cash-out (`lump_sum_taxable_cashout` when `includeTaxableCashOut: true`) across a `1`–`25` cell `(primaryDeathAge, spouseDeathAge)` longevity matrix.

Supply `commencementYear` (`2026`–`2100`), `primary` (`birthDate` in `YYYY-MM-DD`, `deathAge` in `40..120`), and `options[]` (unique non-reserved `id`, optional non-blank `label`, positive `monthlyBenefit` in `USD`, optional `survivorPctBps`, optional `colaBps`). Optional inputs include `spouse` (`birthDate`, `deathAge` in `18..120`), positive `lumpSum`, `includeTaxableCashOut`, `separatedAtOrAfterAge55` (Rule of 55 for direct taxable cash-out only — never exempts IRA draws), `benchmarkOptionId` (defaults to the first annuity option), `longevityPairs[]` (`1`–`25` unique pairs; omits `spouseDeathAge` for single filers and requires it for married couples), integer basis-point rates (`annualReturnBps` default `500`, `discountRateBps` default `400`, `inflationBps` default `0`, `terminalPretaxTaxRateBps` default `2200`), `otherOrdinaryIncome`, `survivorOtherOrdinaryIncome`, `otherOrdinaryIncomeIndexed`, `includeYearlySchedule`, and `specialCircumstances[]`.

Each `complete` response returns `ruleSummary` (`rulesVersion: "2026.7"`, commencement ages, SECURE 2.0 RMD start ages, and IRS Table 4 mortality table metadata), `actuarialSummary[]` (pre-tax IRS Table 4 expected present value `preTaxActuarialEpv` and `actuarialMoneysWorthBps` for every annuity option, strictly invariant across deterministic longevity pairs), `baseline` (evaluated at `(primary.deathAge, spouse.deathAge)`, with per-option `yearlyRows[]` when `includeYearlySchedule: true`), `longevityMatrix[]` (each cell reporting `widowTaxTransitionYear`, `bestOptionId`, `bestAfterTaxPresentValue`, and per-option after-tax cash flows, survivor income floor `firstYearSurvivorMonthlyGross` / `firstYearSurvivorAnnualAfterTax`, per-annuity `lumpSumComparison` with `preTaxImpliedIrrBps`, `iraReplicationReturnBps`, `cumulativePreTaxBreakEvenAge`, `lumpSumDepletionAge`/`Year`, matched-IRA terminal balance/bequest, and `afterTaxPvDeltaVsMatchedIra`, pairwise `breakEvenVsSingleLife`, and `cashOutDetails`), `forecastInputs` (`Plan`-ready `earners`, `lifeEvents`, and either `guaranteedIncome` or `lumpSumRolloverIraBalance` for the baseline winner, or `status: "unavailable"` when taxable cash-out wins), `assumptions[]`, and all five always-disclosed `exclusions[]` (`state_tax`, `itemized_deductions`, `social_security_and_irmaa_interaction`, `unisex_independent_mortality`, `credit_and_pbgc_risk`).

Declared `specialCircumstances[]` (`period_certain_guarantee`, `pop_up_provision`, `non_spousal_beneficiary`, `after_tax_pension_basis`, `sepp_72t_schedule`, `pbgc_guarantee_cap`, `qdro_benefit_split`, `qualifying_surviving_spouse`, `segment_rate_417e_recalculation`) fail closed with `ok: true`, `status: "unsupported"`, `longevityMatrix: []`, omitted `ruleSummary`/`actuarialSummary`/`baseline`/`forecastInputs`/`assumptions`/`exclusions`, and structured `unsupportedElections[]` carrying RFC 6901 pointers. Structural or domain violations (such as unknown keys, reserved option IDs, nonzero `survivorPctBps` without `spouse`, or `includeTaxableCashOut: true` without `lumpSum`) exit `1` with `invalid_input` and an exact `error.pointer`.

```sh
planfi --json ops schema -compact compare-pension-elections
planfi ops sample compare-pension-elections | planfi --json ops compare-pension-elections
```

On the bundled married-couple sample (ages 65 and 63 in 2026, `$400,000.00` lump sum, `$50,000.00` joint / `$35,000.00` survivor other income, `5%` IRA return, `4%` discount, `22%` terminal IRA tax; `single_life` `$2,400.00/mo`, `js_50` `$2,100.00/mo`, `js_100` `$1,900.00/mo`), invariant Table 4 actuarial EPVs are `$400,945.61` (`10024` bps), `$383,450.97` (`9586` bps), and `$376,448.39` (`9411` bps). In baseline cell `(85, 93)` (widow's tax transition in `2047`), `lump_sum_ira_rollover` wins at `$392,460.18` PV (`$50,869.24` terminal after-tax bequest) ahead of `single_life` (`$358,822.49`, `411` bps IRR), `js_100` (`$356,162.99`, `$1,900.00/mo` survivor floor, breaks even vs. single life in `2052` at survivor age `89`), and `js_50` (`$353,844.00`, `$1,050.00/mo` survivor floor). In early-death cell `(72, 72)`, annuity IRRs turn negative (`-1086`, `-992`, `-910` bps) and `lump_sum_ira_rollover` wins at `$355,961.05` PV (`$271,716.55` after-tax bequest); in extreme-longevity cell `(95, 95)`, the matched IRA depletes at age `89` (`2050`) and `single_life` (`603` bps IRR) wins at `$449,763.46` PV (`+$56,854.66` over the matched IRA).

Compare an age-56 early retiree (`1970-08-15`, turning 59½ on `2030-02-15`) weighing a `$1,500.00/mo` single-life annuity, a `$300,000.00` Traditional IRA rollover, and a Rule-of-55 direct taxable cash-out directly via stdin:

```sh
planfi --json ops compare-pension-elections <<'EOF'
{
  "commencementYear": 2026,
  "primary": {"birthDate": "1970-08-15", "deathAge": 85},
  "options": [
    {"id": "single_life", "label": "Single Life", "monthlyBenefit": {"currency": "USD", "amount": "1500.00"}}
  ],
  "lumpSum": {"currency": "USD", "amount": "300000.00"},
  "includeTaxableCashOut": true,
  "separatedAtOrAfterAge55": true,
  "annualReturnBps": 500,
  "discountRateBps": 400,
  "inflationBps": 0,
  "otherOrdinaryIncome": {"currency": "USD", "amount": "20000.00"},
  "includeYearlySchedule": true
}
EOF
```

Even with `separatedAtOrAfterAge55: true`, `lump_sum_ira_rollover` still pays the 10% IRC §72(t) penalty during `2026`–`2029` (`$20,307.69/yr` gross = `$2,266.92` tax + `$2,030.77` penalty + `$16,010.00` net; `$8,123.08` total penalties, raising `iraReplicationReturnBps` from `431` to `454` bps) and wins at `$292,957.63` PV vs. `single_life` (`$277,249.58` PV). Meanwhile `lump_sum_taxable_cashout` receives Rule-of-55 relief (`$0.00` penalty, `$74,744.25` tax, `$60,000.00` 20% withholding, `$14,744.25` filing settlement, `$225,255.75` net proceeds); flipping `separatedAtOrAfterAge55` to `false` adds a `$30,000.00` penalty (`$195,255.75` net proceeds) while leaving `lump_sum_ira_rollover` unchanged to the exact cent. [Widow's tax, Table II/III RMD, IRC §72(t), and Table 4 EPV rules](invest-retirement-tax.md#compare-pension-elections-under-federal-tax-rmd-and-irs-table-4-rules)

## Read a unified household opportunity brief

Run `planfi --db FILE --json ops household-opportunity-brief` (or call `(*planning.Household).OpportunityBrief(ctx, req)`) to evaluate saved household state inside a single read-only snapshot transaction (`householdAccess: "read"`). Supply Gregorian `asOf` (`YYYY-MM-DD`, 1900–2199) plus optional domain inputs (`cashCalendar`, `rothConversion`, `debtPayoff`, `mortgageRefinance`, `rmd`, `socialSecurity`, `education529`, `hsaStrategy`, and `healthcareBridge`). Live text runs of `planfi review` also render a concise `Household opportunities (as of YYYY-MM-DD)` summary unless `-no-brief` is passed.

The response returns `snapshotDigest` (matching `ops household-state` at the same transaction snapshot), 11 canonical `sections[]` in fixed order (`cash_calendar`, `bill_variance`, `tax_loss_harvesting`, `roth_conversion`, `debt_payoff`, `mortgage_refinance`, `rmd_qcd`, `social_security`, `education_529`, `hsa_strategy`, `healthcare_bridge`), and urgency-ranked `opportunities[]`. PlanFi composes each underlying engine calculator directly without duplicating formulas and never sums non-commensurable dollar metrics (such as a single-day overdraft gap, gross unrealized tax loss, and multi-year nominal interest savings) into a synthetic grand total.

Each section reports explicit completeness (`ready`, `incomplete`, `insufficient_input`, `unsupported`, or `not_applicable`), structured `diagnostics[]`, and a domain-native `headlineMetric` when defined:

- **Liquidity risk (`priorityRank: 1`, `cash_calendar` and `healthcare_bridge` shortfalls):** Closing balances strictly below `$0.00` (`cash_overdraft`) rank ahead of earlier non-overdraft reserve-floor breaches; an exact `$0.00` closing balance is not an overdraft and emits zero breaches under the default `$0.00` reserve floor. Opening cash that starts mid-month reports `status: "incomplete"` (`partial_calendar_coverage`) with an `unknown` `lowest_projected_cash` headline while still surfacing breaches inside the covered sub-window.
- **Statutory deadlines (`priorityRank: 2`, `rmd_qcd`):** Current-year RMD obligations rank ahead of routine cash-flow variance and tax optimization, with exact cent parity to `ops compare-rmd-schedule` and explicit `qcd_offset_applied` / `fully_satisfied_by_qcd` caveats.
- **Cash-flow variance (`priorityRank: 3`, `bill_variance`):** Past-due scheduled bills (`bill_missing_past_due`) rank ahead of changed-amount postings (`bill_amount_changed`). When due bills exist in the month but zero bank postings have been imported, PlanFi reports `status: "insufficient_input"` (`no_bank_postings_for_month`) and emits zero items instead of false-positive past-due alerts.
- **Tax optimization (`priorityRank: 4`, `roth_conversion`, `tax_loss_harvesting`, `social_security`, `education_529`, `hsa_strategy`, `healthcare_bridge`):** Roth conversion headroom caps at the tightest applicable threshold (including the 2026 400% FPL Marketplace cliff, or falling back to the ordinary bracket with `marketplace_400_fpl_already_above` when baseline income already exceeds the cliff) and ranks ahead of taxable loss lots. Within tax-loss harvesting, conflict-free lots rank ahead of larger lots carrying a 30-day same-symbol wash-sale conflict (`ira_permanent_disallowance_risk`), and stale quotes flip `tax_loss_harvesting` to `incomplete` with an `unknown` gross loss.
- **Debt optimization (`priorityRank: 5`, `debt_payoff`, `mortgage_refinance`):** Mortgage refinance opportunities are gated on positive nominal net-worth savings (`AtHorizon.NetWorthSavings > $0.00`): a term-extension offer with positive monthly cash-flow savings but negative horizon net-worth savings keeps `status: "ready"` with the signed negative `headlineMetric` and emits zero opportunity items.

Unsupported elections or missing optional inputs stay isolated to their own section with `ok: true` and structured diagnostics, while malformed inputs or missing referenced IDs exit `1` with `invalid_input` or `not_found` and an RFC 6901 `error.pointer` (such as `/asOf`, `/rothConversion/scenario`, or `/mortgageRefinance/loanId`).

```sh
# Inspect the contract schema:
planfi --json ops schema -compact household-opportunity-brief

# Seed a synthetic household in a temporary database and read a multi-domain brief:
rm -f /tmp/planfi-brief-demo.sqlite
planfi --db /tmp/planfi-brief-demo.sqlite --json ops set-opening-cash <<'EOF'
{"date":"2026-06-01","amount":{"currency":"USD","amount":"100.00"}}
EOF
planfi --db /tmp/planfi-brief-demo.sqlite --json ops save-entry <<'EOF'
{"entry":{"id":"coffee-sub","name":"Coffee Club","kind":"expense","frequency":"once","startDate":"2026-06-05","amount":{"currency":"USD","amount":"10.00"}}}
EOF
planfi --db /tmp/planfi-brief-demo.sqlite --json ops save-entry <<'EOF'
{"entry":{"id":"gym","name":"Gym","kind":"expense","frequency":"once","startDate":"2026-06-10","amount":{"currency":"USD","amount":"49.99"}}}
EOF
planfi --db /tmp/planfi-brief-demo.sqlite --json ops save-entry <<'EOF'
{"entry":{"id":"tax-draft","name":"Tax Draft","kind":"expense","frequency":"once","startDate":"2026-06-20","amount":{"currency":"USD","amount":"140.00"}}}
EOF
planfi --db /tmp/planfi-brief-demo.sqlite --json ops import-bank-statement <<'EOF'
{"bankId":"demo-bank","accountId":"checking-1","destination":"checking","csvMapping":{"accountType":"deposit","currency":"USD","dateFormat":"YYYY-MM-DD","dateColumn":"Date","payeeColumn":"Payee","referenceColumn":"Ref","amountColumn":"Amount"},"statement":"Date,Payee,Ref,Amount\n2026-06-05,Coffee Club,fit-coffee,-10.00\n"}
EOF
planfi --db /tmp/planfi-brief-demo.sqlite --json ops save-investment-account <<'EOF'
{"account":{"id":"juniper-ira","name":"Juniper Traditional IRA","owners":["Juniper"],"institution":"Example Custodian","kind":"traditional-ira","asOf":"2025-12-31","balance":{"status":"known","value":{"currency":"USD","amount":"265000.00"}}}}
EOF
planfi --db /tmp/planfi-brief-demo.sqlite --json ops save-investment-account <<'EOF'
{"account":{"id":"taxable-main","name":"Taxable Main","owners":["Alex"],"institution":"Example Brokerage","kind":"brokerage","asOf":"2026-06-15","balance":{"status":"known","value":{"currency":"USD","amount":"5000.00"}},"holdings":[{"name":"VTI","symbol":"VTI","assetClass":"us_equity","value":{"currency":"USD","amount":"2000.00"},"costBasis":{"currency":"USD","amount":"2500.00"},"lot":{"id":"lot-clean","acquired":"2024-01-10","shares":10}},{"name":"QQQ","symbol":"QQQ","assetClass":"us_equity","value":{"currency":"USD","amount":"3000.00"},"costBasis":{"currency":"USD","amount":"4000.00"},"lot":{"id":"lot-wash","acquired":"2024-02-10","shares":10}}]}}
EOF
planfi --db /tmp/planfi-brief-demo.sqlite --json ops save-investment-account <<'EOF'
{"account":{"id":"trad-ira","name":"Alex Traditional IRA","owners":["Alex"],"institution":"Example IRA","kind":"traditional-ira","asOf":"2026-06-15","balance":{"status":"known","value":{"currency":"USD","amount":"3000.00"}},"holdings":[{"name":"QQQ","symbol":"QQQ","assetClass":"us_equity","value":{"currency":"USD","amount":"3000.00"},"recentPurchaseDates":["2026-06-01"]}]}}
EOF
planfi --db /tmp/planfi-brief-demo.sqlite --json ops save-quotes <<'EOF'
{"items":[{"symbol":"VTI","price":{"currency":"USD","amount":"200.00"},"asOf":"2026-06-15T20:00:00Z","source":"synthetic-feed"},{"symbol":"QQQ","price":{"currency":"USD","amount":"300.00"},"asOf":"2026-06-15T20:00:00Z","source":"synthetic-feed"}]}
EOF
planfi --db /tmp/planfi-brief-demo.sqlite --json ops save-lender-loan <<'EOF'
{"id":"home-mortgage","date":"2026-01-01","principal":{"currency":"USD","amount":"300000.00"}}
EOF
planfi --db /tmp/planfi-brief-demo.sqlite --json ops household-opportunity-brief <<'EOF'
{"asOf":"2026-06-15","rmd":{"accountIds":["juniper-ira"],"ownerBirthDate":"1953-01-02"},"debtPayoff":{"extraMonthlyPayment":{"currency":"USD","amount":"400.00"},"inlineLoans":[{"id":"card-high","balance":{"currency":"USD","amount":"15000.00"},"apr":0.24,"minPayment":{"currency":"USD","amount":"350.00"}},{"id":"auto-low","balance":{"currency":"USD","amount":"10000.00"},"apr":0.05,"minPayment":{"currency":"USD","amount":"250.00"}}]},"mortgageRefinance":{"loanId":"home-mortgage","currentAnnualRate":0.06,"currentRemainingMonths":240,"newAnnualRate":0.0595,"newTermMonths":360,"closingCostMode":"upfront_cash","closingCosts":{"currency":"USD","amount":"8000.00"},"currentPMI":{"monthly":{"currency":"USD","amount":"0.00"},"months":0},"newPMI":{"monthly":{"currency":"USD","amount":"0.00"},"months":0},"horizonMonths":36}}
EOF
```

On this synthetic household, `opportunities[]` returns six urgency-ranked items: (1) `cash_calendar:breach:2026-06-20` (`$99.99` overdraft gap, rank 1), (2) `rmd_qcd:rmd:2026:juniper-ira` (`$10,000.00` RMD due `2026-12-31`, rank 2), (3) `bill_variance:missing:gym:2026-06-10` (`$49.99` past-due bill, rank 3), (4) `tax_loss_harvesting:lot:taxable-main:lot-clean` (`$500.00` clean `VTI` loss, rank 4) ahead of (5) `tax_loss_harvesting:lot:taxable-main:lot-wash` (`$1,000.00` `QQQ` loss flagged with `ira_permanent_disallowance_risk`, rank 4), and (6) `debt_payoff:avalanche` (`$15,171.06` lifetime nominal interest savings, rank 5). Meanwhile `mortgage_refinance` reports `status: "ready"`, `opportunityCount: 0`, and `headlineMetric: -$8,719.06` because extending the loan from 240 to 360 months at `5.95%` with `$8,000.00` upfront costs lowers monthly payments yet reduces 36-month net worth. [Household review summary](review.md#read-the-result)

## Check mid-year paycheck tax withholding and 401(k)/HSA pace

Run `planfi ops sample check-paycheck-pace | planfi --json ops check-paycheck-pace` or call `planning.CheckPaycheckPace(ctx, req)` to check mid-year U.S. W-2 federal withholding drift, IRC §6654 safe harbor, Form W-4 Step 4(c) per-paycheck adjustments, 401(k) deferral and employer-match cap-out pacing, and IRC §223 HSA contribution pacing completely offline without opening or creating `--db` (`domain: "forecast"`, `householdAccess: "read"`).

Supply `filingStatus` (`single`, `married_joint`, `married_separate`, or `head_of_household`), `earners[]` (1 earner for single/MFS/HoH, 1–2 earners for `married_joint`, each with unique nonblank `id`, `age`, `remainingPayPeriods` in `0..53`, `grossPerPaycheck`, `ytdGross`, `ytdFederalWithholding`, and `currentFederalWithholdingPerPaycheck`), and optional `taxYear` (defaults to `2026`). Per-earner optional inputs cover supplemental pay/withholding (`ytdSupplementalPay`, `expectedSupplementalPay`, `expectedSupplementalWithholding`), pre-tax Section 125 deductions (`ytdPreTaxSection125`, `preTaxSection125PerPaycheck`), `k401` (pre-tax/Roth YTD & per-paycheck elections, `priorYearEmployerFicaWages`, `planOffersRoth`, and tiered `employerMatch` with `hasTrueUp`), `hsa` (`coverage`, `eligibleMonths`, `lastMonthRule`, employee/employer YTD & per-paycheck amounts), and `priorEmployer` mid-year job-change totals. Household-level optional inputs cover `spouseAge` (single-earner MFJ senior deduction), `primarySpouseHsaFamilyShare`, other income/deductions/credits/estimated payments, `priorYear` (`returnFiled`, `totalTax`, `agi`), and fail-closed `requiredTaxTreatments[]`.

Each `complete` response returns `rulesVersion: "2026.7"`, `federalTax` (projected W-2 taxable wages, Medicare wages, AGI, standard/aged/OBBBA senior/itemized deductions with IRC §68 reduction, ordinary/LTCG/NIIT/Additional Medicare taxes, creditable income & employer Additional Medicare withholding, balance due, and signed `netAdditionalMedicareDrift`), `safeHarbor` (`safeHarborMet`, `bindingMethod`, 90% current-year and 100%/110% prior-year targets including the MFS `$75,000.00` high-income threshold, Section 31 withholding-only `taxMinusWithholding`, exact shortfall/surplus, and `recommendedW4AdjustmentEarnerId`), per-earner `earners[]` (exact-ceiling `w4Step4cExtraPerPaycheckForSafeHarbor` and `w4Step4cExtraPerPaycheckForZeroBalance`, plus `k401` and `hsa` exact-floor pace recommendations and remainder cents), optional `householdHsa`, deterministically sorted `warnings[]`, `assumptions[]`, and all six always-disclosed `exclusions[]` (`state_tax`, `amt`, `self_employment_tax`, `foreign_earned_income`, `non_calendar_payroll_year`, `hsa_mid_year_coverage_change`).

Declared `requiredTaxTreatments[]` fail closed with `ok: true`, `status: "unsupported"`, omitted numeric summaries, and structured `unsupportedElections[]` carrying exact RFC 6901 pointers. Structural or domain violations (unknown fields, unsupported `taxYear`, negative USD, invalid `filingStatus`, duplicate earner IDs, `spouseAge` on non-MFJ or 2-earner requests, or `primarySpouseHsaFamilyShare` above the shared cap) exit `1` with `invalid_input` and an exact `error.pointer`.

```sh
planfi --json ops schema -compact check-paycheck-pace
planfi ops sample check-paycheck-pace | planfi --json ops check-paycheck-pace
```

On the bundled single-earner sample (age `38`, `10` remaining paychecks × `$5,000.00`, `$75,000.00` YTD gross, `$6,000.00` YTD + `$400.00`/paycheck withholding, prior-year `$11,500.00` tax / `$110,000.00` AGI, 401(k) `$18,500.00` YTD + `$1,500.00`/paycheck with 100% match up to 4% and `hasTrueUp: false`, self-only HSA for `10` months with `$2,000.00` employee / `$500.00` employer YTD and `$100.00`/paycheck):

- **401(k) pace:** Caps at `$24,500.00` on remaining pay period `4` (`irsCapOutPayPeriod: 4`), earning `$800.00` remaining match instead of `$2,000.00` at an even `$600.00`/paycheck pace — flagging **`projectedForfeitedEmployerMatch: "1200.00"`** (`early_401k_cap_out_match_forfeiture`). Flipping `hasTrueUp` to `true` drops forfeited match to `$0.00` while leaving tax, safe harbor, and HSA identical.
- **HSA pace:** Pro-rated 10-month cap is `$3,666.66` (`floor($4,400 × 10 / 12)`), leaving `$166.66` unfilled room at `$3,500.00` projected (`recommendedEmployeePerPaycheck: "116.66"`, `recommendedEmployeeRemainderCents: 6`).
- **Federal tax & W-4 Step 4(c):** Taxable income `$81,400.00` → `$12,620.00` federal tax vs. `$10,000.00` projected withholding (`$2,620.00` balance due). Binding safe harbor is 90% current year (`$11,358.00` < 100% prior year `$11,500.00`), leaving a `$1,358.00` shortfall: **`$135.80`/paycheck** for safe harbor or **`$262.00`/paycheck** for `$0.00` balance due.

Check a two-earner married-joint couple with non-round pay (`$7,500.07`/paycheck), shared family HSA (`$8,750.00` split `$4,375.00` each + separate `$1,000.00` age-55+ catch-up on `spouse-a`), and `$915.76` Additional Medicare Tax drift directly via stdin:

```sh
planfi --json ops check-paycheck-pace <<'EOF'
{
  "taxYear": 2026,
  "filingStatus": "married_joint",
  "earners": [
    {
      "id": "spouse-a",
      "age": 56,
      "remainingPayPeriods": 8,
      "grossPerPaycheck": {"currency": "USD", "amount": "7500.07"},
      "ytdGross": {"currency": "USD", "amount": "120000.00"},
      "ytdFederalWithholding": {"currency": "USD", "amount": "18000.00"},
      "currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "1200.00"},
      "hsa": {
        "coverage": "family",
        "eligibleMonths": 12,
        "ytdEmployee": {"currency": "USD", "amount": "3000.00"},
        "ytdEmployer": {"currency": "USD", "amount": "1000.00"},
        "currentEmployeePerPaycheck": {"currency": "USD", "amount": "200.00"}
      }
    },
    {
      "id": "spouse-b",
      "age": 52,
      "remainingPayPeriods": 8,
      "grossPerPaycheck": {"currency": "USD", "amount": "7500.00"},
      "ytdGross": {"currency": "USD", "amount": "120000.00"},
      "ytdFederalWithholding": {"currency": "USD", "amount": "18000.00"},
      "currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "1200.00"},
      "hsa": {
        "coverage": "family",
        "eligibleMonths": 12,
        "ytdEmployee": {"currency": "USD", "amount": "2500.00"},
        "ytdEmployer": {"currency": "USD", "amount": "500.00"},
        "currentEmployeePerPaycheck": {"currency": "USD", "amount": "250.00"}
      }
    }
  ],
  "priorYear": {
    "returnFiled": true,
    "totalTax": {"currency": "USD", "amount": "58000.00"},
    "agi": {"currency": "USD", "amount": "320000.00"}
  }
}
EOF
```

Because each spouse earns under `$200,000.00` individually, employers withhold `$0.00` Additional Medicare Tax even though combined Medicare wages (`$351,750.56`) exceed the `$250,000.00` MFJ threshold by `$101,750.56` (`$915.76` liability). Total federal tax is `$62,803.89` (`$61,888.13` ordinary + `$915.76` Additional Medicare) against `$55,200.00` withholding (`$7,603.89` balance due, `$1,323.50` safe-harbor shortfall against 90% `$56,523.50`), recommending `spouse-a` add `$165.44`/paycheck for safe harbor or `$950.49`/paycheck for `$0.00` balance due while cutting both spouses' HSA payroll contributions to `$171.87`/paycheck (`4` cents remainder) to eliminate `$225.00` and `$625.00` projected HSA excesses. Run `./planfi guide example check-paycheck-pace` for additional SECURE 2.0 §603, mid-year job-change, and year-end examples. [Paycheck pacing statutory rules](invest-roth-workplace.md#check-mid-year-401k-hsa-and-federal-withholding-pace) · [CLI walkthrough](walkthroughs/check-paycheck-pace.md)
