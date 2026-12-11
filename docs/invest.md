# PlanFi Invest

Use the investing and retirement planner to create a financial plan, project net worth, compare scenarios and backtest retirement spending. Calculations run on your computer. The binary includes the calculation engine, input examples and monthly market history.

## Domain guides

Detailed retirement, tax, brokerage, and specialist calculator topics live in focused offline guides (also available via `planfi guide <topic>`):

| Guide (`planfi guide <topic>`) | Covers |
| --- | --- |
| [Retirement distributions, Social Security, healthcare and tax](invest-retirement-tax.md) (`invest-retirement-tax`) | RMDs, QCDs, Social Security claiming and earnings test, senior deductions, Marketplace credits and pre-65 healthcare bridges, Medicare IRMAA, state moves, spending floor |
| [Roth conversions, early withdrawals, workplace 401(k) and HSA](invest-roth-workplace.md) (`invest-roth-workplace`) | 2026 Roth conversion headroom, IRA basis, workplace 401(k)/HSA rules, early Roth withdrawals and exceptions, designated Roth payouts, 529-to-Roth rollovers |
| [Accounts, brokerage lots, performance and tax-loss harvesting](invest-brokerage.md) (`invest-brokerage`) | Account inventory, foreign-currency statements, performance attribution, trades, dividends, splits, wash sales, brokerage cash, transfers, benchmarks, tax-loss harvesting |
| [Specialist calculators (bonds, rebalancing, debt, annuities and PMI)](invest-calculators.md) (`invest-calculators`) | Mortgage prepayments and PMI, I/EE bonds, CD/bond ladders, rebalancing, safe-harbor estimated taxes, debt payoff, annuities, SEPP, life insurance |

## Start with the binary

These commands assume PlanFi is on your PATH. From an extracted ZIP, use `./planfi` on macOS or Linux and `.\planfi.exe` in PowerShell. [First session](README.md)

```sh
planfi invest
```

Enter your age, retirement horizon, balances and contributions. Enter an annual investment return after inflation. For example, type `5` for a 5% real return or `-20` for a 20% loss. Plan files express those percentages as `0.05` and `-0.20`. The starter projection reports balances and spending in today’s dollars. PlanFi prints projected net worth today, at retirement and at five-year intervals. Invest saves the scenario in the selected household store. Run the binary again to reopen it, or use `planfi invest start -plan second` to create another scenario. You can use Invest without entering any Budget data.

## Household reporting currency

Value cash, recorded liabilities and investments at closing rates, and compare native category budgets with spending converted on the posting date. [Household currency guide](household-currency.md)

## Find a calculator by input

Run `planfi invest calculators -search pension` to find calculators with “pension” in the name or an input path. Each match includes the input paths and an `exampleCommand` you can paste into a shell. For example, the `guaranteed-income` result includes `pensionMonthly`. Run `planfi invest fields guaranteed-income` to inspect its inputs. Run `planfi invest calculators` for the alphabetical list of names.

## Change assumptions and compare scenarios

```sh
planfi invest edit stocks.monthlyContribution '{"currency":"USD","amount":"450.00"}'
planfi invest edit -as higher-saving stocks.monthlyContribution '{"currency":"USD","amount":"600.00"}'
planfi invest compare @default @higher-saving
planfi invest forecast -monthly -months 24 @higher-saving
```

The first edit updates your saved plan. The second creates an independent scenario from the assumptions used by the current forecast. If cash is linked to Budget, the new scenario freezes the amount and records its source and date. `-out FILE` does the same for a JSON file. Editing the linked scenario itself keeps its link. `@default` selects the scenario named default. A bare `@` selects the default or the only scenario. Use `planfi data list` to find imported IDs. Compare reports annual net worth and the difference over the years both plans cover. Use dotted paths for nested objects and zero-based array positions. Values are JSON. Use `planfi invest fields` to list top-level inputs. Use `planfi invest fields -search stocks` or `planfi invest fields -search earners.0` for nested paths, types, units and examples. `planfi invest fields -schema` prints the full JSON schema description. Dollar balances use currency and a decimal string, for example `{"currency":"USD","amount":"450.00"}`. Annual account growth of `0.05` means 5%. The same plan file can be edited, forecast and sent to another application. [Sample input](../examples/plan.json)

## How much should I invest each month?

Pipe the bundled goal into the calculator. Change the opening balance, target or deadline to try your own goal.

```sh
planfi invest example investment-target | planfi --json ops investment-target
```

Starting with $1,000 and aiming for $2,000 in three months at 0% requires $333.34 at each month-end. The account closes at $2,000.02. Investing $333.33 would leave $1,999.99. Use the same dollar basis for your balance, target and return. For a target in today's dollars, enter a return after inflation. [Request fields and Go API](operations-forecasts.md#investment-target)

## Include a brokerage fee

Set `stocks.annualFee` to the effective annual fraction charged on invested assets. For example, run `planfi invest edit -as with-fee stocks.annualFee 0.01` for a 1% fee, then `planfi invest compare @default @with-fee`. Enter the investment return before this fee. If your return already includes all fees, leave this field at zero. Each month the forecast applies growth and the monthly equivalent of fee retention to the invested balance before adding the new contribution. On $10,000, a flat year with a 1% fee closes at $9,900. A 10% gross year closes at $10,890. The fee applies to both ongoing and year-specific stock returns. Use `portfolioStrategy.annualFee` separately for historical spending tests.

## Compare retirement decisions

Use a named scenario or a plan file for each side. Add `-text` for a readable report, or omit it to get JSON with the same results.

```sh
planfi invest compare -decision -text @default @higher-saving
planfi invest compare -decision @default @higher-saving
```

The report finds the first month with retirement spending left unpaid after withdrawals from investments and cash. It also shows the lowest monthly liquid net worth, including debt. Month 0 is the opening balance. At full retirement, the report compares recurring income plus liquid assets times the selected withdrawal rate with the annual spending goal. It also counts the subsequent months in which the household projection covered all planned retirement spending.

Individual goals show a dollar target and the amount the projection can cover. At each scheduled charge, the monthly model measures the brokerage balance after any preceding goal payments. For example, $1,000 can cover a $250 vehicle down payment, a $500 boat purchase and $250 of a subsequent $500 wedding. The vehicle target is the down payment. Its full purchase price appears separately. A separate cash account stays available for the purposes assigned to it in the plan.

A lifestyle purchase closes in its scheduled month when the brokerage covers the required cost or down payment. A skipped purchase leaves that money available for subsequent goals. For a vehicle or vacation property, net worth includes the acquired asset and its outstanding loan. The first installment comes due the following month. The projection uses available cash after retirement spending for installments and carries unpaid interest and past-due payments forward. A zero-interest loan repays principal in equal monthly installments. For purchases that predate the opening balance, the projection assumes scheduled installments were paid through the opening date.

Tuition reports separate amounts for the education account and the portfolio. Childcare separates modeled offsets from portfolio dollars. The emergency reserve compares entered savings with the crisis-spending target. When an advanced projection supplies no individual portfolio payment, or the event falls outside the horizon, the report explains the evidence available for that goal.

**Historical spending test.** Each window starts with projected liquid net worth at full retirement and uses the remaining modeled horizon. Annual portfolio withdrawals equal the first retirement year’s spending less its recurring retirement income, with a floor of zero. The test holds that inflation-adjusted withdrawal constant, applies asset returns, then pays the monthly withdrawal. The opening cash fraction, selected equity/bond target and annual fee stay fixed. Later changes in household expenses, income and asset allocation belong to the monthly household projection. The count covers every overlapping historical window of sufficient length. The hardest window funded the fewest months, with ending reserve breaking ties.

**Poor early returns.** Among those windows, the report also selects the weakest compounded opening twelve months, or the full opening period if shorter. It compares that actual sequence with equal monthly returns that compound to the same total before withdrawals. Different funded months or ending reserves show the effect of when returns arrived.

**Smallest change.** The tested lever is a reduction in annual portfolio withdrawals, in whole dollars, sufficient to fund every withdrawal in at least 95% of those historical windows. A zero means the current withdrawal already meets that criterion. A missing historical result includes the reason, such as a projection ending before full retirement or insufficient return history. All comparisons run without modifying the saved scenarios.

### Replay dated retirement withdrawals

Add `-household-history` to `invest compare -decision` to compare the constant-withdrawal test with the household’s changing needs. For a single downloadable request, run the typed operation from a source checkout:

```sh
planfi --json ops compare-plans examples/household-historical.json
```

The example starts with $18,000 invested and $1,000 monthly spending. The baseline spends its final $1,000 in month 18. Its hardest window has $18,000 unpaid. The alternative draws $12,000 before Social Security starts at 66. Benefits cover the next 24 payments. All 13 overlapping windows from the synthetic 48-month flat market end with $6,000. The fixed test uses the first year’s $12,000 annual withdrawal throughout and fails all 13 windows in both cases. The count describes these market sequences. It does not estimate a probability of success.

The household replay starts at full retirement with the forecast’s opening liquid balance. Each month, it applies the window's real return before meeting that month’s expense net of recurring income, using the household’s effective real cash yield, fixed opening cash share, target allocation and historical investment fee. Cash and invested weights rebalance monthly. Spending can change with a dated household event such as children leaving home. Social Security, pension and annuity income offset spending from their modeled payment dates. Income beyond monthly spending reduces the withdrawal to zero. Surplus income is not reinvested. The history substitutes for projected stock returns after full retirement.

An unsupported plan panel, including debt, tax elections or a changing glidepath, produces `householdHistoricalUnavailable` alongside the constant report. Short history or a horizon ending before retirement is explained by `historicalUnavailable`. Use the full forecast to evaluate account-specific payments and taxes. `householdHistorical.hardestPeriod.monthsFunded` measures consecutive months before the first shortfall. The USD `unfundedSpending` field on the typed household result totals the hardest window's unpaid spending.

## Use Budget cash in an Invest scenario

Invest uses the starting cash you enter until you explicitly choose a Budget source. A **copy** saves one balance as the scenario’s starting cash. A **link** refreshes that starting cash each time you open, forecast, compare or extract the stored scenario.

After a transfer between Budget and brokerage, choose a Budget balance that covers the posting. For example, a November 20 transfer needs the November closing balance or a later one. The October close still belongs in the saved October review. An opening balance precedes postings made on its date.

```sh
planfi invest use-budget-cash -month 2024-01
planfi invest use-budget-cash -plan higher-saving -month latest -link
planfi invest use-budget-cash -plan higher-saving -status
planfi invest use-budget-cash -plan higher-saving -unlink
# Conditional write when a client previously observed revision 4.
planfi invest use-budget-cash -plan higher-saving -revision 4 -month opening -link
```

| Month selector | Balance used |
| --- | --- |
| `2024-01` or another `YYYY-MM` | Confirmed closing cash for that month if reconciled, otherwise Budget’s projected month-end cash |
| `latest` (default) | Most recently reconciled month. Advances when you confirm a newer month. |
| `current` | Closing balance for the current local calendar month. Advances with the calendar. |
| `opening` | Budget’s dated opening cash |

The guided projection reports the amount, date and source. Effective plan JSON stores Budget evidence at `cash.budgetObservation`, including the selector, balance kind, date and amount in integer cents. Machine forecasts include it under `data.input.cash.budgetObservation`. Exports and forks use it as a dated snapshot. Manually replacing the cash amount clears that evidence. Budget tracks cents and Invest models dollars. A copied balance stays fixed until you edit it or copy another balance. A link keeps your independent assumption available for unlinking. Copying while linked replaces the link and saves the selected amount. A linked balance sets the starting point of the projection. Later months follow the scenario’s own growth and contribution assumptions. If a selected balance is unavailable or negative, PlanFi reports the problem. You can always unlink to use your independent assumption.

## Calculators and retirement backtests

Start with `planfi invest example NAME` for an editable input or inspect the accepted fields with `planfi invest fields NAME`. Calculator objects accept their documented field names, including within arrays. With `--json`, an unknown field produces exit status 1, `error.code` of `invalid_input`, and the rejected `error.path`. A mortgage prepayment entered as `extraMontly` fails at that field. Use `extraMonthly` for the monthly USD amount.

For a calculator with a tax-year selector, find its spelling in the field guide, including `tax_year` on some calculators. The result records `meta.tax_year` and `meta.rules_version`. An unsupported tax year fails before calculation. A state income-tax estimate uses a separately versioned fixed schedule. See [tax coverage and citations](data-sources.md#inspect-tax-coverage-and-citations).

```sh
planfi invest calculators
planfi invest example emergency-fund | planfi invest calculate emergency-fund
planfi invest fields emergency-fund
planfi invest routines debt-model.debtPayoffMonths
echo '[10000,0.06,250]' | planfi invest routine debt-model.debtPayoffMonths
echo '{"retirementBalance":500000,"annualSpending":20000,"currentAge":65,"lifeExpectancy":90}' | planfi --json invest backtest -
```

At a terminal, `planfi invest forecast` opens the default or only scenario and `planfi invest plans` lists saved IDs. Use `planfi invest plans -saved` in scripts to select the database explicitly. Supplying a JSON file, piping JSON, or passing `-` continues to read the supplied input.

Every one of the 61 calculators has an executable example. The 103 additional routines accept positional JSON arguments. Commands accept a file or read JSON from standard input. The historical backtest evaluates rolling monthly windows. It includes real equity returns and an approximation of real bond interest income. Projection results depend on the assumptions and tax years implemented by the selected model. The data source, date range and return calculations are described in THIRD-PARTY-NOTICES.

Each window applies the real monthly return, then pays one twelfth of annual spending. A month counts as funded when the full payment clears. For example, $1,200 with flat returns covers twelve $100 payments and ends with a $0 reserve. With $1,199.99, only eleven payments clear in full. The report gives the requested horizon, months funded, ending reserve and first unfunded month. The hardest tested window has the fewest fully funded months, then the lowest reserve, with the earliest start breaking ties. Its start and end months show the entire requested window. When the history is shorter than the horizon, the standalone backtest reports the required and available months. The ordinary forecast can still project balances.

The standalone report’s `medianYearsLasted` is the midpoint of the two central funded durations for an even number of windows. The fields `confidence95Years` and `confidence99Years` report lower-tail historical durations (the entries at zero-based ranks ⌊0.05 × count⌋ and ⌊0.01 × count⌋). These descriptive statistics use the selected windows. If you request maximum safe spending, that calculation uses all complete windows. A historical funding share describes the tested history and does not estimate a household’s future probability of success.

For a standalone backtest, enter nonnegative spending and balance. The effective annual asset fee ranges from 0 to 1. Each month the model deducts its monthly equivalent from invested assets after market returns and before withdrawals. Cash is exempt. A $10,000 fully invested portfolio with no spending, flat markets and a 1% fee ends the year at $9,900. Allocation fractions range from 0 to 1, so use 0.60 for 60% equity. The Go library and CLI reject out-of-range allocation fractions.

### Typed operations: `ops backtest` and `ops calculate`

Applications that integrate over typed `planning.USD` contracts and Draft 2020-12 schemas can run the same offline historical backtests and specialist calculators via `ops backtest` (`planning.Backtest`) and `ops calculate` (`planning.Calculate`) without creating or opening a household database:

```sh
planfi ops sample backtest | planfi --json ops backtest
planfi ops sample calculate | planfi --json ops calculate
```

`ops backtest` returns cent-rounded `planning.USD` shortfall, unfunded spending, reserve, and final-balance metrics matching `invest backtest` across bundled Shiller and custom return histories. `ops calculate` wraps any specialist calculator's structured output in `{calculator, output}` with exact parity to `invest calculate` and surfaces nested validation errors under RFC 6901 `/input/...` pointers. [Custom history, fee, bond and error-pointer examples](operations-forecasts.md#run-typed-historical-backtests-and-specialist-calculators)

## Individual holdings and existing plans

For plans using share counts, record a price in dollars for each symbol, for example `planfi invest quote EXAMPLE 25`. Prices are saved locally with a source and an observation time. Run `planfi data quotes -symbols EXAMPLE` to inspect them. A missing price for a nonzero holding stops the calculation and identifies the ticker. See the [market data guide](market-data.md) to import browser data, switch vendors or refresh in the foreground. You can also pass `-market FILE` before the calculator or routine name, or before a forecast or backtest input. A file containing only `{"prices":{"EXAMPLE":25}}` supplies the prices for that run and uses the active history. A custom history takes `monthlyReturns`, `yearlyDates` and optional `bondMonthlyReturns` and `prices`. Returns are fractions. Year labels start with the year of the first twelve-month block.

```sh
planfi invest plans backup.json
planfi invest extract -plan MODEL_ID backup.json > imported-plan.json
planfi invest forecast imported-plan.json
planfi invest records netWorthHistory backup.json
```

Use a fresh output filename when extracting. The other available backup sections are `strProperties` and `snapshots`. The selected household store retains imported backups.

Read the [account guide](accounts.md) to reconcile a brokerage statement or record a dated cash transfer.

## Cash deposits, debt payments and historical months

Invest credits growth to previously deposited cash, then posts the current month’s contribution. A retirement boundary stops future scheduled contributions. Money already deposited continues earning the cash account’s return. With a 12% effective annual return and twelve $100 month-end deposits starting from zero, the cash balance is $100 after month one and $1,264.65 after month twelve.

The `debt-payoff` calculator pays each active minimum and directs the rest of the household’s fixed monthly budget to the avalanche or snowball target. A paid-off account releases its payment for the remaining accounts. Each strategy's `status` is `paid_off`, `insufficient_payment` or `horizon_exceeded` (1,200 simulated months). Inspect `months_simulated` and `remaining_debts` when a strategy is incomplete. Its debt-free duration is null, and interest paid is reported through its simulated months in USD to the cent. The interest savings comparison requires two completed strategies.

An embedded historical result uses the displayed month’s balance, assumptions and remaining lifetime. A household with multiple earners uses its youngest earner’s attained age for this horizon. A flat series of twelve observed months has one twelve-month window and twelve one-month windows.
