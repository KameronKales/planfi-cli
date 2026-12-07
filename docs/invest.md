# PlanFi Invest

Use the investing and retirement planner to create a financial plan, project net worth, compare scenarios and backtest retirement spending. Calculations run on your computer. The binary includes the calculation engine, input examples and monthly market history.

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

Starting with $1,000 and aiming for $2,000 in three months at 0% requires $333.34 at each month-end. The account closes at $2,000.02. Investing $333.33 would leave $1,999.99. Use the same dollar basis for your balance, target and return. For a target in today's dollars, enter a return after inflation. [Request fields and Go API](operations.md#investment-target)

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

## Retirement spending and required distributions

The spending strategy sets the household’s consumption target. It uses the selected withdrawal policy and portfolio balance. Turning 73 does not turn a required minimum distribution (RMD) into an additional living expense. For example, a retired household electing a fixed $20,000 annual withdrawal spends $20,000 over a flat year when its portfolio can fund that amount.

Use `planfi invest calculate rmd-projection` to project required distributions and estimated federal tax for an owner’s traditional retirement balance. For a first-year estimate, enter the eligible prior December 31 balance. At age 73, a $265,000 eligible balance divided by 26.5 produces a $10,000 RMD under the Uniform Lifetime Table. A separate taxable brokerage balance is outside that calculation. To post those transfers and taxes to a household forecast, supply the separate traditional IRA accounts described below. [IRS Publication 590-B](https://www.irs.gov/publications/p590b)

## Selling tax lots

Run `planfi invest example tax-lots` for a complete sale. Each entry in `lots` describes shares of the same asset, with total `costBasis` in USD and its calendar `acquireDate`. Supply `saleDate` explicitly for reproducible holding periods. An exact one-year anniversary counts as short term. The following day starts long-term treatment. The calculator rejects future acquisitions, invalid calendar dates and sales that exceed the available shares. With `method: "SPECIFIC"`, supply enough shares in `specificLotIds`, in disposal order.

Set `ordinaryTaxableIncome` to ordinary taxable income before the sale. The federal estimate taxes a net short-term gain across the applicable income brackets and stacks a net long-term gain above ordinary income and the net taxable short-term gain. For the net investment income tax, supply post-sale `magi` when available. Otherwise the estimate uses ordinary taxable income plus net taxable gains as a proxy. [IRS Publication 505](https://www.irs.gov/publications/p505)

For wash-sale analysis, list substantially identical replacement shares under `recentPurchases`, with a date, quantity and optional total purchase `costBasis` in USD. Include purchases through 30 days after the sale. The calculator matches purchases in acquisition order. Each `replacementAdjustments` row identifies the purchase index and matched quantity. For a taxable replacement, the disallowed loss increases basis. A purchase cost of $800 plus a $250 disallowed loss produces `adjustedReplacementBasis` of $1,050. [IRS Publication 550](https://www.irs.gov/publications/p550)

Use `recentPurchases[].account` for the same investor's `taxable`, `traditional_ira` or `roth_ira` account. Omitted accounts default to taxable. Selling ten shares at a $10 loss per share and replacing four in taxable and six in an IRA disallows $100. The taxable purchase gets a $40 `basisAdjustment`. The other $60 appears in `permanentlyDisallowedLoss` and leaves IRA basis unchanged. The optional crypto scenario applies the same treatment when the securities-rule assumption is enabled. [IRS Revenue Ruling 2008-5](https://www.irs.gov/pub/irs-drop/rr-08-05.pdf)

## Fund retirement spending with required distributions

```sh
planfi ops example household-rmd | planfi --json ops forecast
```

The sample starts January 2026 with $265,000 in a traditional IRA, zero cash, zero investment return and $500 monthly spending. The owner turns 73 that year. Dividing the previous December balance by 26.5 produces a $10,000 January distribution. With $55,000 of other ordinary income before the standard deduction, the additional federal tax is $1,200. January spending uses $500 and the remaining $8,300 enters cash. December closes with $255,000 in the IRA and $2,800 in cash. In this example the other income sets the tax bracket. To receive that income and fund its tax, use the income tax funding election below.

Supply `householdRmd.firstCalendarYear`, `filingStatus` (`single` or `married_joint`), `otherOrdinaryIncome` and one entry in `accounts` per account. Each account takes its owner's birth year, its prior December 31 balance and a decimal annual return. Enter each balance and contribution once. For example, enter only separate brokerage assets and deposits under `stocks`. Read `result[month].rmd` for the closing retirement balance, gross required distribution, estimated federal tax, spending paid directly and excess cash deposited. The account contributes to household net worth.

To change income or filing status for a particular year, add an entry to `householdRmd.annualTaxAssumptions`. Each entry has a unique `year` and can supply `filingStatus`, `otherOrdinaryIncome`, `seniorDeductions`, or `incomeTaxFunding` in any combination. Each field falls back to the household assumption for years without an override. In the example above, adding `{"year":2027,"otherOrdinaryIncome":{"currency":"USD","amount":"0.00"}}` to the array reduces the modeled tax on the second $10,000 distribution from $1,200 to $0. Without an income tax funding election, the override changes only the tax calculation. Choose the applicable filing status for each year, including the year of a death and later survivor years. [2026 federal brackets and base deductions](https://www.irs.gov/pub/irs-drop/rp-25-32.pdf)

This election models fully taxable, owner-held traditional balances using the Uniform Lifetime Table. Each January, PlanFi calculates each eligible owner's RMD from that account’s previous December close. By default the federal estimate uses the bundled 2026 ordinary brackets and base standard deduction throughout the projection. To include deductions for eligible seniors, supply the filing unit as described below. Inherited accounts, basis, joint-life tables, workplace-plan deferrals, early-distribution penalties and state tax require separate treatment. [IRS lifetime distribution tables](https://www.irs.gov/publications/p590b)

### Pay federal tax on the household’s other income

A single filer who turns 65 in 2026 starts with $10,000 cash and $100,000 in a traditional IRA. Income and spending are each $55,000. The $24,150 deduction leaves $30,850 taxable. Federal ordinary tax is $3,454, leaving $6,546 cash. Converting $10,000 in January adds $1,200 of tax and leaves $5,346 cash, $90,000 traditional and $10,000 Roth. [Complete forecast request](../examples/baseline-income-tax.json)

```sh
planfi --json ops forecast examples/baseline-income-tax.json
```

Set `householdRmd.incomeTaxFunding.incomeBasis` to `gross` when `otherOrdinaryIncome` is before federal withholding. With `net`, enter take-home income after federal withholding only. Supply `annualFederalWithholding` in USD, including an explicit zero. For example, $55,000 gross and $52,000 net with $3,000 withheld give the same $55,000 gross ordinary income and $454 December settlement. Enter this stream once and start with actual cash before projected tax payments. A Budget link or copy can supply a close before the forecast year or the opening observation on January 1. Later observations may already include the modeled income or tax payments, so the forecast rejects the overlap. A previously configured deposit, spending adjustment or tax reserve for the same stream would count it twice.

The election credits net income in monthly installments. In retirement it first funds required spending. The remainder enters cash. The forecast recognizes baseline federal ordinary liability in December and applies withholding once. It pays the remaining amount after scheduled spending and debt payments, or credits any refund. Unpaid tax appears in `rmd.incomeTax.unpaidBalance` and household debt and is paid as cash becomes available. December settlement is a planning convention. Actual filing dates and estimated-payment penalties require separate assumptions.

Read `rmd.incomeTax` for each month’s gross income, withholding, net income, baseline liability, cash settlement, refund and unpaid balance. Sum `totalLiability` over the calendar year to include the incremental IRA tax already reported in `rmd.federalTax`. Withholding and settlements are payments toward that liability. Omit the election to keep other income as a tax-bracket assumption. A dated `annualTaxAssumptions` entry can replace the election for one year. See the [Owl comparison](../examples/benchmarks/README.md#retirement-conversion).

### Include taxable Social Security in the household forecast

A single 65-year-old receives $24,000 in benefits and $21,000 in other gross ordinary income. With zero tax-exempt interest, provisional income is $33,000. Of the benefits, $4,000 is taxable. After $24,150 of deductions the baseline federal income tax is $85. A $1,000 pretax Roth conversion increases provisional income to $34,000 and taxable benefits to $4,500. Federal tax rises by $150 to $235. With $45,000 spending and $10,000 opening cash, year-end cash falls from $9,915 to $9,765.

```sh
planfi --json ops forecast examples/social-security-tax.json
```

Set `householdRmd.incomeTaxFunding.socialSecurityTax` to an object with `annualTaxExemptInterest` in USD and a `withholdingRate` between zero and one. Keep benefit income out of `otherOrdinaryIncome`. The forecast uses the household’s existing benefit and survivor schedule, rounds each benefit payment and withholding to cents, and credits net benefits once. Available income covers retirement spending first, with surplus entering cash. Federal withholding on benefits is credited in December alongside other withholding. Tax-exempt interest is an input to the taxability calculation; book its cash separately when needed.

Read `rmd.incomeTax.socialSecurity.grossBenefits` and `withholding` as monthly flows. `annualBenefits`, `provisionalIncome` and `taxableBenefits` are projected full-year amounts using the scheduled benefits for the calendar year and taxable withdrawals and conversions through the reported month. Read December for the final estimate. The available filing statuses are single and married filing jointly. The estimate covers ordinary benefits for the current year. It does not model lump-sum elections for prior years, benefit repayments, married filing separately or foreign-income adjustments. [Download the comparison](../examples/social-security-tax.json) · [IRS Publication 915, Worksheet 1](https://www.irs.gov/publications/p915)

### Working after an early Social Security claim

Run `planfi --json ops forecast examples/social-security-earnings.json` for a worker who already claimed a $1,200 monthly retirement benefit. With $38,880 of gross wages the worker receives $7,200 during 2026. Change both the worker’s annual salary and `householdRmd.otherOrdinaryIncome` to $24,480 to receive all $14,400. The second input supplies the ordinary income for federal tax. [Run the example](../examples/social-security-earnings.json)

Elect `householdRmd.retirementEarningsTest` for the supported year, 2026, with an explicit `earnerIndex` on both the election and the worker’s own benefit, the worker’s birth date, `benefitBasis: gross_entitlement`, `claimStatus: prior_entitlement_no_grace_months` and the year’s `incomeTaxFunding.socialSecurityTax` election. Use `earningsSource: modeled_payroll` for this worker’s level wages. For irregular earnings, a midyear pay change, or self-employment, select `monthly_countable_earnings` and enter twelve USD amounts in `monthlyCountableEarnings`. Supply countable wages and net self-employment earnings in the months SSA attributes them to this worker, excluding pensions, investments and other family members’ wages. If the monthly input already reflects work withholding, omit the election.

The yearly limit is $24,480 below full retirement age (FRA), with $1 assessed per $2 above it. In the year of FRA, $65,160 and a $1-per-$3 assessment apply only to earnings before the attainment month. The limit applies in full even for a shorter period. The annual assessment rounds down to whole dollars. The monthly `earningsTest` ledger under `rmd.incomeTax.socialSecurity` shows the worker’s gross entitlement, work withholding capped by the available benefit, and payment before federal withholding. The household’s outer `grossBenefits` reports benefits paid before federal income tax. Paid benefits feed cash, taxable Social Security and applicable MAGI calculations.

The 2026 annual estimate allocates the assessment to the earliest available entitlement, including a partial monthly reduction as needed. SSA’s actual check suspension, later refund, and dependent benefits can produce a different payment schedule. The original benefit resumes after the work test unless the plan elects the reduction-factor adjustment. [SSA earnings limits](https://www.ssa.gov/cola/factsheets/2026.html) · [SSA work and benefits](https://www.ssa.gov/benefits/retirement/planner/whileworking.html) · [SSA rounding procedure](https://secure.ssa.gov/apps10/poms.nsf/lnx/0302501080)


### Retiring during the initial Social Security grace year

In SSA’s 2026 example a worker retires June 30 after earning $37,000. The worker earns another $3,000 while substantially self-employed in October through December. With a $1,200 monthly award starting in July, July through September each pay $1,200. January through June have no entitlement. The $7,760 annual assessment takes the three $1,200 service-month checks, so $3,600 is actually withheld. The household receives $3,600 and includes $3,060 in federal taxable benefits. [Run the 12-month forecast](../examples/social-security-grace-year.json) · [SSA special earnings limit rule](https://www.ssa.gov/benefits/retirement/planner/rule.html)

Select `claimStatus: initial_grace_year` and `earningsSource: monthly_grace_year_work` for one worker’s first year with an entitled nonservice month before FRA. An earlier entitlement can qualify if the worker has had no previous grace year. Enter twelve `monthlyWork` records. Supply wages earned and net self-employment earnings attributable to each month in USD, plus the worker’s `substantialSelfEmployment` determination. SSA considers the actual services, including hours and skill. The records determine the earnings test. Enter household taxable income separately in the existing tax election.

The fixed `socialSecurity[].startAge` identifies the claim to the nearest whole month of age. A first-of-month birthday reaches a later claiming age in the preceding calendar month. At 62, the worker must be 62 throughout the month. If every entitled pre-FRA month has substantial services or wages above its limit, the annual test applies and `graceYear.established` is false. The initial grace year is still available in a later qualifying year. Read the dated award and monthly wage evidence in `rmd.incomeTax.socialSecurity.earningsTest.graceYear`. Wages strictly above $2,040 or substantial self-employment make an entitled month a service month. The monthly limit is $5,430 before the FRA month in the attainment year. The annual excess still caps the deduction, so a service month can receive a full or partial payment. Work from FRA onward leaves checks intact. The projection uses entitlement months and covers one calendar year. Break-in-entitlement and termination grace years, auxiliary benefits and actual check delivery require independent estimates. [SSA initial grace-year determination](https://secure.ssa.gov/poms.nsf/lnx/0302501030) · [SSA claiming dates](https://www.ssa.gov/help/iClaim_startBenefits.html)

### Recompute the monthly award at full retirement age

A worker born September 2, 1959 claims at 64 in September 2023, 34 months before FRA in July 2026. A $1,800 primary insurance amount (PIA) gives a gross award of $1,460. Wages of $69,543 before FRA produce a $1,461 assessment. January’s full $1,460 deduction and February’s $1 deduction each earn one credit. Applying 32 reduction months gives $1,480 from July onward. Lowering pre-FRA wages by $3 leaves one $1,460 deduction and one credit, giving $1,470 a month. [Run the 13-month forecast](../examples/social-security-fra-adjustment.json) · [SSA crediting months](https://secure.ssa.gov/poms.nsf/lnx/0300615482)

Elect `householdRmd.retirementEarningsTest.reductionFactorAdjustment` for one worker’s own reduced retirement benefit. Enter the current unreduced `primaryInsuranceAmount` in dimes, the gross monthly award before premiums and withholding, the worker’s date of birth and the actual claiming age in whole months of age. The engine checks that the PIA and original reduction months reproduce the award. Enter `priorCreditingMonths` for creditable pre-2026 months and `post2026CreditingMonths` for expected creditable months after 2026 but before FRA. Both counts are required, including explicit zeros. Supply actual work-deduction months under SSA’s allocation before any proration. The 2026 work test supplies its own count, including partial checks and excluding protected nonservice months. Later-year counts price the FRA award only. Separate estimates are needed for later-year work deductions, future COLAs or earnings-record changes, dual entitlement and disability conversions.

Read `rmd.incomeTax.socialSecurity.reductionFactorAdjustment` for the original and adjusted rates, effective month, projected 2026 credit count and credits through the reported month. The projection uses the FRA entitlement month and holds the entered PIA constant. Early benefit reductions use 1/180 of the PIA for each of the first 36 months and 1/240 for each additional month, rounded down to the dime with the final payment rounded down to the dollar. The adjusted award flows into covered months, household benefit cash, taxable benefits and applicable MAGI. Keep the existing Social Security tax election active for the monthly income-tax ledger. [SSA adjustment procedure](https://secure.ssa.gov/poms.nsf/lnx/0300615490) · [SSA reduction formula](https://secure.ssa.gov/poms.nsf/lnx/0300615101) · [SSA rounding](https://secure.ssa.gov/poms.nsf/lnx/0300601020)

### Defer the first distribution until April 1

Set `householdRmd.accounts[].deferFirstRmd` to `true` for each participating owner-held traditional IRA. Omit it or set it to `false` for the usual January payments. Start the forecast by the year the owner reaches the applicable age (73 for the eligible cohorts born before 1960, 75 for those born in 1960 or later). A later start cannot reconstruct an unpaid first RMD. Each account meets its own requirement. Cross-IRA aggregation, excise taxes and waivers are outside this model. [IRS required beginning date and subsequent deadlines](https://www.irs.gov/retirement-plans/plan-participant-employee/retirement-topics-required-minimum-distributions-rmds)

Save the bundled request with `planfi ops example household-rmd > rmd.json`. Set `plan.householdRmd.accounts[0].deferFirstRmd` to `true`, change `months` to 17, and run `planfi --json ops forecast < rmd.json`. Row 1 closes January 2026. Row 16 closes April 2027.

| Distribution year | Prior December balance | Divisor | Required | Federal deadline | Modeled payment |
| --- | ---: | ---: | ---: | --- | --- |
| 2026 | $265,000 | 26.5 | $10,000.00 | April 1, 2027 | April 1, 2027 |
| 2027 | $265,000 | 25.5 | $10,392.16 | December 31, 2027 | April 1, 2027 |

PlanFi pays both remaining amounts at the start of April, before growth or new deposits. Paying the second amount in April is a scheduling assumption. Later years return to January. Earlier voluntary draws from the same IRA count toward its oldest open requirement. No surplus carries forward to a future distribution year. If the balance runs short, subsequent months retry the unpaid amount. An outstanding amount after its deadline identifies a shortfall.

Read `rmd.obligations` for the account index, distribution year, due date, required amount, amount applied this month and remaining balance. The detailed Invest report calls this list `rmdObligations` and sums payments over the displayed period. An applied amount allocates a payment already in `gross` or `voluntaryWithdrawal`. Count it once in cash flow. The forecast taxes each payment in the calendar year received. Under the sample’s fixed 2026 brackets and base deduction, $0 is paid in 2026 and April 2027 adds $3,336.28 in federal tax ($11,500 at 12% and $8,892.16 at 22%). The estimate excludes age-based deductions and future changes in tax law.

## Project contributions, withdrawals and each owner's first RMD

Two spouses each begin 2032 with $30,000 in a traditional account. They work through December, putting $4,800 of employee contributions and $1,800 of employer contributions into each account. They then draw $12,000 a year as a household. What will the older spouse have to distribute at age 75?

```sh
planfi ops example retirement-account-lifecycle | planfi --json ops forecast
```

This example uses zero investment return, inflation and other income. Row 0 opens the plan, row 1 closes January 2032, and row 12 closes December 2032. The example runs through January 2036 so you can see both spouses become eligible.

| Forecast row | What to look for |
| --- | --- |
| 12 · December 2032 | Both accounts close at $36,600 after twelve monthly deposits. |
| 36 · December 2034 | After two years of $1,000 monthly household withdrawals, each account holds $24,600. |
| 37 · January 2035 | The older spouse turns 75 that year. Their $24,600 prior December balance and the age-75 divisor of 24.6 produce a $1,000 RMD. The younger spouse’s RMD is zero. The required distribution covers the household’s $1,000 January target. |
| 49 · January 2036 | The older owner’s RMD is $768.53 and the younger owner’s first RMD is $771.79. Of the $1,540.32 household total, $1,000 funds January spending and $540.32 moves to cash. |

If you have `jq`, this prints the engine’s per-owner results for just the two January rows.

```sh
planfi ops example retirement-account-lifecycle | planfi --json ops forecast |
  jq '.result[37,49] | {month, owners: [.rmd.accounts[] | {id, gross, grossToday}]}'
```

**Try changing one assumption.** Save the request with `planfi ops example retirement-account-lifecycle > example.json`. Change `annualGrossTarget.amount` to `"0.00"` and rerun `planfi --json ops forecast < example.json`. With no voluntary draws in 2033 or 2034, the older spouse enters 2035 with $36,600 and their first RMD rises to $1,487.80. The original spending goal is still $12,000. You can also run the [example plan](../examples/retirement-account-lifecycle.json) directly with `planfi invest forecast`.

**Contributions.** Give accounts distinct `id` values so your app can identify them in a result. In each account’s `contributions` array, set inclusive `startYear` and `endYear`, and enter `annualEmployee` and `annualEmployer` as USD. PlanFi credits the amounts in monthly installments. The optional `annualIncreaseRate` compounds from the first projection year by default. If you know the amount for a later year, use `amountBaseYear` to specify that year and begin the schedule in that year or later. Omit the rate for fixed nominal amounts. To model an additional pre-tax catch-up, add an overlapping schedule for its applicable years.

For a “max contributions” scenario, specify the limits you expect for the account type and the portion that enters a traditional account. Workplace 401(k) deferrals and IRA contributions have different limits. Future inflation, catch-up eligibility, any required Roth treatment and employer matching terms are inputs to your scenario. For separate employee and match growth assumptions, use one schedule for each and set the other amount to zero. [IRS workplace plan contribution limits](https://www.irs.gov/retirement-plans/plan-participant-employee/retirement-topics-401k-and-profit-sharing-plan-contribution-limits) · [IRS IRA contribution limits](https://www.irs.gov/retirement-plans/plan-participant-employee/retirement-topics-ira-contribution-limits)

**Using an existing workplace plan.** A plan with `earners[].taxAdvantagedAccounts` can already include workplace employee and employer contributions in the aggregate investment balance. To route one earner’s 401(k) deposits into a traditional account, set that account’s `sourceEarnerId` to the earner’s unique `earners[].id`. With the original contribution schedule, this link moves their employee deferrals and match into the owner’s account once. To replace that forecast, add explicit `contributions` to the linked account. The replacement applies to the full horizon, including years outside the new schedules. Linked deposits stop at retirement, death or loss of wages. For an unlinked account, set the schedule’s end year to the final contribution year yourself. Separate HSA, IRA and after-tax contributions keep their existing treatment. If a previous plan included the retirement account’s opening value under `stocks.initialValue`, move that opening balance into `priorDecemberBalance` as well. Also remove any duplicate manual payroll deposits from `stocks.monthlyContribution`.

**Withdrawals.** Set `householdRmd.withdrawals.annualGrossTarget` in first-projection-year USD and choose inclusive start and end years. PlanFi indexes the target each January using the plan’s `inflationRate`. Required distributions count toward the household’s annual target. For additional withdrawals, PlanFi draws proportionally from the available account balances. Set `desiredAnnualSpend` separately for household spending needs. A $12,000 gross withdrawal may fund less than $12,000 of expenses once federal tax applies.

For an early retirement, check which account will supply the withdrawal. Before age 59½, a distribution may also incur a 10% additional federal tax. One exception covers a qualifying workplace-plan distribution after separation from service in or after the year the employee turns 55. That exception applies to the employer plan and does not extend to IRAs. The household forecast estimates ordinary federal income tax only. [IRS instructions for Form 5329, exception 01](https://www.irs.gov/instructions/i5329)

**Results.** On each monthly row, read `rmd.grossToday` for the required distribution in the first projection year’s purchasing power and `rmd.gross` for the nominal distribution before tax. Use `rmd.calendarYear` and `rmd.accounts[].age` to identify the year and each owner’s attained age. Each account reports its share and remaining balance. Read `rmd.voluntaryWithdrawal` for gross draws above the required distribution and `rmd.unmetWithdrawalTarget` for any scheduled gross draw the accounts could not fund. Use `rmd.federalTax`, `rmd.spending` and `rmd.cashDeposit` to follow where distributed dollars went.

### Mortgage prepayment interest

The mortgage-prepay calculator charges interest on the outstanding balance before each monthly payment. The last installment clears only the amount due. For a $201 loan over two months at 12% APR, a $50 extra first payment lowers final-month interest from $1.01 to $0.51 and saves $0.50. An opening lump sum reduces principal before the first month.

### Annual I bond purchases

The 2026 I-bond ladder caps electronic purchases at $10,000 per individual owner per calendar year. One owner targeting $15,000 has $5,000 over the limit. Treasury ended paper refund purchases on January 1, 2025. [TreasuryDirect purchase limits](https://www.treasurydirect.gov/savings-bonds/i-bonds/)

### I bond redemption proceeds

Both bond calculators hold the assumed composite rate constant, floor it at zero and compound semiannually. At a 4% composite rate a $1,000 electronic I bond accrues $1,040.40 after twelve months. It can then be redeemed for $1,030.10 after forfeiting the last three months of interest. The penalty ends after five years and accrual ends at 30. In the I-bond ladder, `redeemAtYear` overrides `holdYears` for taxes on the interest actually received. In the cash ladder, `valueAtHold` shows gross accrual and `redemptionValueNet` shows spendable proceeds before tax. [TreasuryDirect](https://www.treasurydirect.gov/savings-bonds/i-bonds/) · [31 CFR Part 359](https://www.ecfr.gov/current/title-31/subtitle-B/chapter-II/subchapter-B/part-359)

### Compare a bond ladder with a portfolio draw

For `bond-ladder`, the market comparison uses the first year's scheduled spending. A $90,000 ladder paying $30,000 in year one covers 8.33 times the $3,600 available with a 4% withdrawal rate. Year-one interest is an approximation based on each rung's starting cost. On a TIPS rung the model combines real yield and assumed inflation, while a nominal Treasury rung uses its nominal yield. [TreasuryDirect on TIPS](https://www.treasurydirect.gov/marketable-securities/tips/)

### Enter portfolio rebalancing instructions

Give each asset class one target weight. A band of `0.05` allows five percentage points on either side of the target. Both endpoints are included. At a 50/50 target, 55/45 stays within policy. With $55,001 in stocks and $44,999 in bonds, both positions cross their bands. List its holdings separately when they belong to different accounts or tax lots. Use `YYYY-MM-DD` dates for `rebalanceDate` and a lot’s `recentPurchaseDates` so the calculator can check the wash-sale window. `planfi invest example portfolio-rebalance` prints a complete request with separate lots and distinct targets.

Sale-funded buys in `portfolio-rebalance` use cash in the selling account. With $8,000 in IRA equities and $2,000 in taxable bonds, moving to 50/50 sells $3,000 of equity and buys $3,000 of bonds inside the IRA. `remaining_sale_proceeds` lists unused sale dollars by account. The specialist reports trades in whole dollars and lists new deposits separately under `contributions_directed`.

### Rebalance with new money

`portfolio-rebalance` applies `newContributions` before testing trading bands. With $6,000 in stocks and $4,000 in bonds, a $2,000 deposit directed to bonds reaches a 50/50 target without a sale. At a 60/40 target, a $1,000 deposit splits $600/$400. `drift` describes the opening holdings. `post_contribution_value` and `post_contribution_drift` show the position after the deposit and before trades. `needs_rebalancing` applies to that position. Deposit directions use cents and suggested trades use whole dollars. Check account eligibility and available contribution room before acting.

### Check a CD ladder's deposit insurance

Run `planfi invest calculate cash-ladder -` with `{"vehicle":"cd","rungs":3,"amountPerRung":100000,"otherDepositsAtBank":60000}`. At one insured issuing bank, the $60,000 of other deposits leaves $190,000 of coverage for $300,000 of new CD principal. Read `fdicCoverage.insuredPrincipal` and `uninsuredPrincipal` ($110,000). The estimate treats all rungs as one depositor in a single ownership category. Include other deposits and their accrued interest at the same bank. Interest accruing after purchase can increase exposure. Brokered CDs require qualifying pass-through coverage at the issuing bank. Treasury savings bonds are excluded and a savings-bonds-only ladder returns null coverage. [Federal Deposit Insurance Act, 12 USC § 1821(a)](https://www.govinfo.gov/link/uscode/12/1821)

In an embedded household plan, supply `cashLadder.otherDepositsAtBank` as a tagged USD amount, for example `{"currency":"USD","amount":"60000.00"}`.

### Export the investment calculator catalog

`planfi --json invest calculators -catalog` returns every specialist with its public input paths and a runnable example. For a smaller result, use `planfi --json invest calculators -search holdings.0.recentPurchaseDates`. The `portfolio-rebalance` result identifies the lot's replacement-purchase dates. Array index `0` represents the first item. The [web directory](https://planfi.app/tools/) also accepts input paths.

### Compare actual mortgage prepayments with investing

`mortgage-prepay` reports `prepaidPrincipal` for the lump sum and extra installments actually applied. `investmentGrowthOnPrepayments` compounds those same dollars until the original maturity, starting on their respective payment dates. `opportunityCost` reports the positive portion of this growth. A $5,000 lump-sum offer on a $1,000 balance puts only $1,000 into this comparison. Regular payments freed after payoff are outside this calculation.

### Estimate taxes on rebalancing sales

Supply `ordinaryTaxableIncome` and `magi` **before** the proposed sales. The rebalancer nets recognized short- and long-term gains and losses across taxable lots, stacks gains on ordinary income, and adds taxable gains to MAGI for the net investment income tax (NIIT). A later loss can reduce a previous trade's estimated tax. Wash-sale-deferred losses and sales inside retirement accounts contribute zero. The estimate excludes other household investment income, capital loss carryforwards and the ordinary-income deduction for net capital losses. Read `estimated_tax_cost` for the combined estimate, rounded once. [Net investment income tax](https://www.irs.gov/individuals/net-investment-income-tax)

### Measure historical portfolio drawdown

In `invest backtest`, each scenario's `maxMarketDrawdown` is the largest fall from a previous peak during the full window, after investment fees and before withdrawals. Two successive 20% declines give a 36% drawdown. A later recovery does not erase the recorded loss. `worstMarketDrawdown` is the largest drawdown in the requested scenario sample. Read funding outcomes separately to see whether spending could continue.

### Read a missed withdrawal in dollars

A historical window with $250 available for three $100 monthly withdrawals funds two months and $50 of the third. It reports `firstWithdrawalShortfall: 50` and `unfundedSpending: 50`. With only $50 at the start and flat returns it reports $50 for the first shortfall and $250 unfunded over the three months. The model has no subsequent deposits. When windows fail in the same month, the larger dollar shortfall determines the hardest window.

### Choose the historical funding standard

Set `options.includeMaxSafeSpending` to true and `options.safeSpendingFundingShare` to 1 to find the highest whole-dollar annual spending funded in every complete observed window. The default is 0.95. The result reports the share it used. Reducing `scenarioCount` changes the displayed sample, while the spending calculation uses the full set of windows. Historical coverage describes this data and horizon.

### Earn a return on the historical portfolio's cash allocation

Set `options.cashFraction` to the share in cash and `options.cashAnnualRealReturn` to its expected effective annual return after inflation. For a 5% nominal yield and 2% inflation, use `1.05/1.02 - 1`, approximately 0.02941. The model converts this assumption to a monthly rate, reapplies portfolio weights each month and charges the investment fee only on the stock and bond allocation. The default cash return is zero in real terms.

### Interpret rental-property annualized returns

`property-return` uses annual cash flows including the initial cash investment, each year's net rent and the final sale proceeds. For conventional cash flows, `annualizedMethod: "IRR"` identifies the discount rate that makes their net present value zero. It is also the index rate that breaks even if rents are reinvested. An investment of $100 followed by $200 and $300 at successive year ends has a 200% IRR. When the cash flows lack a unique conventional root, the index breakeven is null and the annualized result uses its labeled CAGR fallback.

## Compare estimated-tax safe harbors

Run `planfi invest example estimated-quarterly-tax | planfi --json invest calculate estimated-quarterly-tax -`. Without prior-return details the example returns a $19,746 current-year target. To compare against a qualifying full-year prior return, supply `priorYearReturnFiled: true`, `priorYearTotalTax` and `priorYearAGI`. A known zero tax can give a zero target. An unavailable prior-year target appears as null. The annualized calculator uses the same eligibility inputs. [IRS Form 2210](https://www.irs.gov/instructions/i2210)

## Project an inherited IRA minimum

For the ten-year inherited-IRA specialist, enter `balance` as the prior December 31 close and `beneficiaryAge` in the first distribution year. The model calculates the minimum before applying the current return, then pays the selected strategy at year end. For an age-55 beneficiary using Table I, $316,000 ÷ 31.6 gives $10,000 whether the year gains or loses 10%. In each strategy schedule, `priorDecemberBalance` is the valuation basis, `beginningBalance` is available after growth, `withdrawal` is actually paid and `unmetRmd` is any unfunded minimum. Year ten distributes the remaining assets. [IRS Publication 590-B](https://www.irs.gov/publications/p590b)

## Resell a wash-sale replacement

Supply the acquisition cost for each taxable replacement. Copy its `replacementAdjustments[].replacementLots` into the next sale’s `lots`. Each segment keeps its actual `acquireDate`, its adjusted basis, and any earlier `holdingPeriodStart` used for gain character. Partial purchases can produce several segments. IRA replacements continue to report a permanently disallowed loss. [IRS Publication 550, wash sales](https://www.irs.gov/publications/p550)

## Check estimated payments by their due dates

Supply `estimatedPayments` as an array of dated USD payments (numeric dollars in the specialist). Each installment reports its full `date`, cumulative estimated target and `shortfallAtDeadline`. Four $2,000 timely payments meet an $8,000 target. One $8,000 January payment leaves gaps of $2,000, $4,000 and $6,000 at the earlier deadlines. With only aggregate `paymentsMade`, `annualCovered` can be true while `timeliness` is unknown and `covered` is null. Withholding is spread evenly. For uneven income, use the separate `estimated-tax-annualized` calculator. [Form 2210 instructions](https://www.irs.gov/instructions/i2210)

## Enter the total Social Security survivor entitlement

On an `earner_death` event, put `ssSurvivorElection` in `parameters` with the surviving `earnerIndex`, their full `monthlyEntitlement` as USD, and their elected `startAge`. Payments start after both the death and elected age, stop at recipient death and retain the higher of their own benefit and the entered entitlement. Enter a zero entitlement for an explicit no-payment case. The legacy `ssSurvivorAnnualBenefit` is an annual supplement; choose one representation. Decision comparisons flag an unspecified election for a multi-earner Social Security scenario with a death. Eligibility and the statement amount are household inputs. [SSA survivor payments](https://www.ssa.gov/survivor/amount)

## Compare married Social Security claiming dates

Use `planfi --json ops compare-social-security-claiming` or `planning.CompareSocialSecurityClaiming` to evaluate married-couple claiming pairs (ages 62–70) under U.S. Title II rules as reviewed December 6, 2026: separate retirement and survivor full retirement ages by cohort (including January 1 births and transitional cohorts), early retirement reductions (`5/9` of 1% per month for the first 36 months, then `5/12` of 1%), delayed retirement credits (`2/3` of 1% per month through age 70 with following-January effective timing before 70), deemed-filing spousal excess reductions (`25/36` of 1% then `5/12` of 1%) with dual-entitlement DRC offset, immediate survivor step-up at or above survivor FRA with RIB-LIM (`max(reduced worker award, 82.5% × PIA)`) and 100% DRC carry-through, and per-component SSA rounding (dime-down entitlement rates, separate final dollar-down payments with the sub-dollar exception).

When all requested pairs are supported, copy `forecastInputs.earners`, `forecastInputs.socialSecurity` and `forecastInputs.lifeEvents` (including `ssSurvivorElection`) into a Plan and verify with `ops validate-forecast` and `ops forecast`. Elections outside this two-insured-worker slice — such as pre-January 2, 1954 births, `$0.00` own PIA, death before both claims, a survivor younger than survivor FRA at first death, earnings-test withholding, historical pre-2024 WEP/GPO months, or survivor switching — return `status: "unsupported"` with structured `reasons[]` rather than a winner. WEP and GPO were repealed for benefits payable from January 2024 under the Social Security Fairness Act. [Operations contract and replay example](operations.md#compare-married-social-security-claiming-dates) · [SSA benefit rounding](https://secure.ssa.gov/poms.nsf/lnx/0300601020)

> **Legacy internal routine:** `invest routine social-security-optimizer.optimizeClaiming` evaluates simplified single-earner claiming schedules and hardcodes unreduced FRA survivor values without modeling claiming-age pairs, deemed-filing start timing, spousal early reductions, delayed retirement credit carry-through, RIB-LIM, or longevity pairs. Use `ops compare-social-security-claiming` for married-couple claiming comparisons.

## Compare annual RMDs with and without charitable distributions

Use `planfi --json ops compare-rmd-schedule` or `planning.CompareRMDSchedule` to compare multi-year baseline required minimum distributions against dated Qualified Charitable Distributions (QCDs) without authoring a full monthly Invest plan. The operation models one living original owner across fully pretax `traditional_ira` and former-employer `workplace_pretax` accounts under IRS Pub. 590-B Uniform Lifetime Table III and Joint and Last Survivor Table II (selected when an account's `soleSpouseBirthDate` is more than 10 years younger on attained ages in the distribution year).

RMD start ages follow PlanFi's bundled SECURE 2.0 convention: age 73 for owners born in 1951–1959 (aligned with Treasury's proposed regulation clarifying the 1959 cohort) and age 75 for owners born in 1960 or later, with older cohorts already active from 2026. QCD eligibility requires an exact transfer date on or after age 70½ (using month-end clamping when the target month has fewer days), a `traditional_ira` source account, and `qualification: "direct_eligible_charity_no_offset"`. The bundled QCD statutory cap covers tax year 2026 only (`$111,000.00` per owner across all IRAs under IRS Notice 2025-67). Valid in-horizon gifts after 2026 and declared `specialCircumstances` (such as `first_year_april_deferral`, `inherited_account`, `still_working_deferral`, `mixed_ira_basis`, or `cross_account_rmd_funding`) return `status: "unsupported"` with empty `rows`, omitted `totals`, and structured `unsupportedElections[]`.

Each account funds its own RMD at year end after processing dated charitable transfers in date order; annual net return (`annualReturnBps`) is credited once on the residual balance after distributions. The operation compares pre-tax distributions and balances only—use `ops forecast` with `householdRmd` when you also need monthly cash flow, federal income tax brackets, MAGI, or senior deductions. The legacy `invest calculate rmd-projection` specialist remains unchanged for single-account untyped projections without QCDs. [Operations contract and runnable sample](operations.md#compare-annual-rmds-with-and-without-charitable-distributions) · [IRS Pub. 590-B](https://www.irs.gov/publications/p590b) · [IRS Notice 2025-67](https://www.irs.gov/pub/irs-drop/n-25-67.pdf)

## Include senior deductions in household IRA tax

In `householdRmd.seniorDeductions`, enter `taxpayerBirthDates` for everyone filing the return (one for single, two for married filing jointly). Use ISO dates such as `1953-06-15`. Enter each filer once regardless of how many IRAs they own. This assumes eligible filers with valid SSNs who use the standard deduction. For MAGI that differs from ordinary income before distributions, enter `otherMagi` as a USD amount. An annual override can replace this object, including when filing status changes. Each projection year otherwise inherits the household inputs.

For 2026 a qualifying single filer age 65 or older gets an additional $2,050 standard deduction, or $1,650 per eligible married filer. Someone born January 1 qualifies in the preceding year. For tax years 2025–2028 each eligible filer also gets up to $6,000. That amount declines by 6% of MAGI over $75,000 single or $150,000 joint per eligible person. Each distribution increases both ordinary income and MAGI. In 2029 only the additional age-based standard deduction continues under these rules. The forecast holds ordinary brackets and standard deduction amounts at 2026 values.

For a single 73-year-old with $60,000 other ordinary income, a $10,000 taxable IRA payment adds $1,200 federal tax under `age_aware_2026` or $1,550 under the default `base_only_2026`. Read `rmd.taxTreatment` in forecast rows and receipts. Replay archived receipts with the rules edition that produced them. [IRS 2026 standard deduction](https://www.irs.gov/pub/irs-drop/rp-25-32.pdf) · [IRS senior deduction](https://www.irs.gov/newsroom/one-big-beautiful-bill-provisions-individuals-and-workers)

## Compare Roth conversion headroom for tax year 2026

Use `planfi --json ops compare-roth-conversions` or `planning.CompareRothConversions` to find the largest executable 2026 same-owner traditional IRA to Roth IRA conversion that stays within each active ceiling:

- **Federal ordinary bracket (`ordinary_bracket`):** Compares the exact unrounded ordinary taxable base (after standard deduction, aged deduction, Pub. L. 119-21 §70103 enhanced senior deduction phaseout, Social Security provisional-income taxability, and year-end Form 8606 pro-rata IRA basis) against the first 2026 bracket upper bound at or above baseline taxable income. Inside the 6% single senior deduction phaseout (`$75,000`–`$175,000`), each converted dollar adds `$1.06` to the taxable base (`$80,000` single age 65 has `$46,745.28` exact 22% headroom rather than naive `$49,550.00`).
- **ACA Marketplace 400% FPL cliff (`marketplace_400_fpl`):** Uses the eligible policy’s regional 2025 HHS poverty guideline (`4 × $15,650 = $62,600` for one person in CA) and household MAGI including full Social Security benefits. At `$60,000` baseline income, `$2,600.00` preserves the `$8,420.64` federal credit (`$6,234.96` net premium) while `$2,600.01` drops the credit to `$0.00` (`$14,655.60` net premium).
- **Medicare IRMAA two-year lookback (`medicare_irmaa`):** Requires explicit `householdRmd.medicareSurcharges` with at least one covered Part B or Part D month in 2028 (`premiumYear: 2028`, `tableEdition: "frozen_CMS_2027"` under `futureTable: "freeze_2027"`), projecting 36 months so December 2028 cash reflects the surcharge. Never inferred from age.

Execution limits take precedence in order **RMD obligation**, **source IRA balance**, then **conversion-date cash** (`rmd_blocked`, `source_limited`, `cash_limited`). State tax, preferential capital gains, NIIT, itemized deductions, and Medicare IRMAA appeals are always reported in `exclusions[]`. [Operations contract and runnable CLI command](operations.md#compare-roth-conversion-headroom-and-cliff-capped-candidates)

## Identify an unreachable debt payoff

When every supplied payoff option is unreachable, the recommendation has option `none` and a null total cost. A $12 payment on $1,200 at 12% APR covers the monthly interest. After one interest-free payment on a transfer, 24% APR charges $23.76 on the remaining $1,188. Run `planfi invest fields debt-consolidation` for the input contract.

## Separate plan appreciation from investment income

On a qualifying employer-stock sale, only appreciation after distribution enters net investment income. Enter otherSaleYearMagi before the modeled distribution and sale income; the default uses the entered ordinary income as a proxy. A zero holding period assumes both occur in the same tax year. An immediate sale of $1 million with $100,000 plan basis has $900,000 of plan appreciation and $0 NIIT. At a later sale for $1.01 million, the maximum NIIT on the extra $10,000 is $380. Run `planfi invest fields nua-employer-stock` for the input contract.

## Account for separation in the year a worker turns 55

For a distribution from the former employer’s qualified plan, enter the age reached during the separation calendar year. Before age 59½, an unknown separation year retains the conservative penalty estimate. Special public-safety exceptions and IRA distributions are outside this election. On $10,000 of taxable basis at age 57, separation in the age-55 year gives $0 additional tax. Separation in the age-54 year gives $1,000. Run `planfi invest fields nua-employer-stock` for the input contract.



## Tax the stock sale in its payment year

The plan basis adds ordinary income in the distribution year. Plan appreciation realized on sale receives long-term treatment; additional gains use the post-distribution holding period. A zero holding period means the same tax year. For a fractional year, set saleInDistributionYear explicitly if the sale occurs that year. Enter saleYearOrdinaryTaxableIncome before the modeled basis and gains to override the income assumption. With $60,000 taxable basis, a $70,000 immediate sale and $0 other taxable income, the $10,000 gain adds $1,500 of federal tax for a single filer. Run `planfi invest fields nua-employer-stock` for the input contract.

## Reconcile a guaranteed annuity withdrawal to its benefit base

For a variable annuity with a guaranteed lifetime withdrawal benefit, benefitBase is the contractual base used at payout. rollupBase preserves the amount before an applicable step-up. The account value remains separately available. At a 5% withdrawal rate, stepping up from $100,000 to $125,000 raises annual guaranteed income from $5,000 to $6,250. Run `planfi invest fields annuity-products` for the input contract.

## Calculate fixed annuitization using IRS mortality rates

The default single-life annuity uses Table 4 mortality for the attained whole age and discounts end-of-year payments at the chosen rate. A supplied annuity factor overrides that table. The factor is displayed to four decimals and the payment uses the unrounded factor. The IRS age-50 example at 4% gives factor 18.1568 and an annual payment of $22,030 to the nearest dollar on $400,000. Run `planfi invest fields 72t-sepp` for the input contract.

## Check a fixed SEPP election against both eligible monthly rates

Enter the published 120% federal mid-term rates for each of the two months before the first distribution. The fixed-method ceiling is the greatest of 5% and those rates. A known rate can establish eligibility even if the other is missing. An exact ceiling requires both months. RMD has no rate election. A 6% election qualifies with eligible rates of 5.5% and 6.25%. With both months at 5.5%, the same election exceeds the limit. Run `planfi invest fields 72t-sepp` for the input contract.

## Estimate EE bond accrual and early redemption separately

For an electronic fixed-rate Series EE bond issued since May 2005, enter its issue rate. Interest compounds semiannually. Redemption before five years forfeits the last three months. Treasury guarantees doubling at 20 years and interest stops at 30. An optional extension rate can model a change after original maturity. At a 2% issue rate, the $12.50 base unit reaches $12.76 after one year and $12.69 after the redemption penalty. A $1,000 purchase therefore accrues to $1,020.80 and can be redeemed for $1,015.20. Run `planfi invest fields cash-ladder` for the input contract.

## Measure the spending floor across the entire bond ladder

Annual real floor is the minimum purchasing power covered in every modeled year by inflation-protected rungs held to maturity. A nominal-only year contributes zero to that contractual floor. First-year planned spending and the share of spending covered by TIPS are separate outputs. A two-year TIPS schedule of $60,000 then $10,000 secures $10,000 each year. With a $70,000 cost and 4% withdrawal assumption, the comparison uses $10,000 divided by $2,800. Run `planfi invest fields bond-ladder` for the input contract.

## Distinguish zero spending from a finite emergency runway

Current runway months are null when the corresponding monthly spending is zero. Use runwayStatusCrisis and runwayStatusNormal to distinguish no_spending from finite. Positive spending with no liquid savings has zero months of coverage. With $12,000 saved, zero essential expenses and $1,000 in discretionary monthly spending, crisis runway has no spending denominator and normal runway is 12 months. A household with $999 and $1 of monthly spending has exactly 999 finite months. Run `planfi invest fields emergency-fund` for the input contract.

## Check the 2026 federal Marketplace credit before retirement

The 2026 edition uses the 2025 regional poverty guideline and the enacted federal contribution table. The example assumes full-year eligibility and enrollment in the modeled benchmark silver plan. State subsidies, Medicaid and special eligibility exceptions are excluded. Later projection rows hold this rule edition fixed. Set assumeSubsidyExtension to true only for the hypothetical enhanced schedule. For a single Californian aged 60, $62,600 equals four times $15,650. The annual benchmark premium is $14,655.60 and the contribution is $62,600 × 9.96% = $6,234.96. The federal credit is $8,420.64; another dollar of income eliminates it. Run `planfi invest fields healthcare-calculator` for the input contract.

### Carry Marketplace premiums into household cash

The development CLI and Go library accept `householdRmd.marketplaceCoverage` with `incomeTaxFunding`. The example starts a single Californian age 60 with $100,000 cash, $62,600 gross ordinary income, and $62,600 of other spending. The enrolled premium and local benchmark premium are both $1,221.30 per eligible month.

```sh
planfi --json ops forecast < examples/marketplace-household.json
```

Read the last month's `marketplacePremiums.annual`. A $1 taxable Roth conversion gives $62,601 of federal ACA MAGI, $14,655.60 gross premium, zero credit, $5,332.12 federal income tax and $80,012.28 ending cash. Remove the conversion and MAGI falls to $62,600. The credit becomes $8,420.64, the net premium $6,234.96, income tax $5,332.00 and ending cash $88,433.04. The same fields are available through `planning.Forecast` and `MonthBalance.MarketplacePremiums`.

Set inclusive `startMonth` and `endMonth` for a single constant-premium coverage period within 2026. If Medicare begins during the window, set `medicareStartMonth` to its first month and Marketplace billing stops before it. Use the tax family's size and state. Supply the monthly enrolled and second-lowest-cost silver benchmark premiums for the eligible covered people. A family whose premiums or eligible members change midyear requires separate monthly premium data beyond this single-window model. Use `eligible_federal_coverage` for months independently determined eligible, or `no_federal_credit` for gross coverage costs. State subsidies, qualification for Medicaid or employer coverage, exceptions to the federal income range, special marriage elections and other credit eligibility determinations are outside the model.

The income ledger uses gross other ordinary income, taxable IRA distributions and conversions after excluded basis or qualified charity, taxable workplace benefits, full elected Social Security benefits and its tax-exempt interest election. Include any remaining ACA MAGI in `additionalAnnualMagi`, such as taxable gains, untallied wages, foreign income add-backs or required dependent income. Count each amount once. This input affects ACA MAGI only. The federal income-tax figure covers the inputs modeled in the existing ordinary-income tax ledger.

With `charge_gross`, premiums are additional monthly bills. The model assumes enrollment continues, records a missed bill in debt, and applies available cash to it later. It assumes no advance premium credit and posts the calculated year's credit to cash in December, a planning convention. Actual advance credits lower bills during the year and IRS reconciliation occurs on filing. If gross premiums already appear in spending, select `gross_in_spending` to apply only the credit. If spending already includes the net premiums, select `net_in_spending` to show the annual calculation with no extra cash posting; update that spending amount when assumptions change. Omit the coverage election for a forecast without premium modeling.

[IRS applicable percentages](https://www.irs.gov/irb/2025-32_IRB) · [HHS poverty guidelines](https://www.govinfo.gov/content/pkg/FR-2025-01-17/pdf/2025-01218.pdf) · [IRS Form 8962](https://www.irs.gov/forms-pubs/about-form-8962)


## Size a conversion at a Medicare income threshold

The 2026 Medicare estimate uses 2024 MAGI and assumes twelve months of both Part B and Part D for one single filer or two joint filers. Reported surcharges exclude standard and plan-specific premiums. Headroom is the additional income possible before the surcharge rises. At $109,000 a single filer has zero headroom. At $109,001 the extra monthly cost is $81.20 for Part B and $14.50 for Part D, or $1,148.40 per year. Run `planfi invest fields irmaa-tiers` for the input contract.

## Separate prior-year IRA basis from taxable withdrawals

In the development household forecast, identify every owner and enter each owner’s complete prior-year nondeductible basis once across all their traditional, SEP and SIMPLE IRA balances. Enter zero explicitly for a fully pretax owner. The fraction uses modeled December balances and distributions, even for a shorter report. Results are projections. Current-year nondeductible contributions, unlisted IRAs, outstanding rollovers, charitable and HSA transfers require separate treatment. A $10,000 withdrawal and $255,000 December balance recover $2,000 of $53,000 opening basis. Federal tax falls from $1,200 to $960 and $51,000 of basis carries forward.

## Compare a Roth conversion with leaving the IRA untouched

The development forecast transfers a specified amount at month end between named IRAs belonging to the same owner. Enter year, month and cash as the tax source. The converted amount stays invested. Required payments must be satisfied first. Unavailable principal is reported as unconverted. Insufficient cash for the incremental tax produces an error. Estimates include federal ordinary tax only. At age 65 with $55,000 of other income, converting $10,000 leaves $90,000 traditional, $10,000 Roth and $8,800 cash. Omitting the transfer leaves $100,000 traditional and $10,000 cash.

## Where are our investment accounts held?

Use `planfi invest accounts list` to see each account's owner, custodian, type, balance and statement date, followed by totals by custodian. Create accounts with names your family recognizes. When two accounts share a name, `show` reports both IDs so you can choose one. The ID stays stable when a display name changes. The inventory is household-wide and available to every scenario.

Start with a fresh database and a development build. These examples use invented accounts.

```sh
export PLANFI_DB=./inventory-example.sqlite
planfi invest accounts example > former.json
planfi invest accounts save former.json
planfi invest accounts add current --name "Current employer plan" --owner Finch --custodian "Cinder Custody" --kind 401k --employer "Birch Studio" --balance 2100.10 --as-of 2026-01-31
planfi invest accounts add river-hsa --name "Health savings" --owner River --custodian "Pine Custody" --kind hsa
planfi invest accounts list
planfi invest accounts list --custodian "Cinder Custody" --owner Finch
planfi invest accounts show "Former employer plan"
```

The former plan's $5,400.07 statement includes two synthetic funds worth $1,400.05 in total. The remaining $4,000.02 is unitemized. The two Cinder accounts hold $7,500.17. River's HSA appears with an unknown balance until a statement is available. Enter `--balance 0 --as-of YYYY-MM-DD` to record an observed zero. A joint account takes repeated `--owner` flags and contributes its balance once. Valid kinds are `401k`, `403b`, `457b`, `traditional-ira`, `roth-ira`, `hsa`, `brokerage` and `other`.

Holdings are optional USD market values on the account's statement date. A symbol is optional. You can enter a fund, company stock or cash line by name. When holdings exceed the recorded balance, inspect the negative difference and the statement before using the numbers. A household total uses known statement balances and reports how many are missing. Dates can differ between statements.

To change a balance or holdings, export the account, edit its fields and save. Export includes the revision. If another writer saved a newer version, export again and reapply your change.

```sh
planfi invest accounts export finch-former > former-update.json
# Edit account.asOf, account.balance.value.amount and any holdings for that date.
planfi invest accounts save former-update.json
```

### Use recorded balances in a forecast

Create a saved scenario and explicitly select the accounts for this projection. These commands use the same database as above. The example scenario starts with $25,000 in stocks and $5,000 in cash. The two brokerage statements replace its opening stock amount with $700.01. Opening net worth for this projection is $5,700.01.

```sh
planfi invest example plan > inventory-plan.json
{ printf '%s' '{"scenario":"baseline","plan":'; cat inventory-plan.json; printf '}\n'; } | planfi --json ops create-scenario
planfi invest accounts add joint-main --name "Joint brokerage" --owner Finch --owner River --custodian "Cinder Custody" --kind brokerage --balance 550.03 --as-of 2026-01-31
planfi invest accounts add second --name "Second brokerage" --owner Finch --custodian "Pine Custody" --kind brokerage --balance 149.98 --as-of 2026-01-31
printf '%s\n' '{"scenario":"baseline","accountIds":["joint-main","second"],"months":1}' | planfi --json invest accounts forecast -
```

Inspect `result.sources` for each account ID, date, revision, amount and destination field. Each selected statement needs a known balance at the same close as the other accounts and any observed Budget cash. [Capture and replay the combined forecast](operations.md#capture-selected-accounts-and-budget-cash-together). Brokerage balances replace the aggregate opening stocks in a scenario without separately tracked stock positions. For a modeled traditional or Roth IRA, the inventory ID, owner and IRA type must match the plan's retirement account. Use the December 31 statement preceding its first projection year. A development build also maps pretax 401(k)s and HSAs to matching accounts in `householdBenefits`. To project the scenario with its saved assumptions, run `ops saved-forecast`. [Operation contracts](operations.md)

### Project workplace accounts and medical savings

The [four-account example](../examples/household-benefits.json) belongs to an invented household. It begins with $250 cash and $37,000 spread across a current employer’s pretax 401(k), a former employer’s pretax 401(k), and two HSAs. A January medical reimbursement moves $100 from one HSA into cash. Contributions to the other HSA and current 401(k) reduce household cash for the employee portion and add employer contributions. In December the former 401(k) pays a $1,000 RMD. A permitted still-working election defers the current plan’s RMD. At the assumed 22% marginal rate the four accounts and cash close the year at $37,280. Opening household net worth is $37,250. The $30 increase comprises $250 in employer contributions less $220 tax.

```sh
planfi --json ops forecast examples/household-benefits.json
planfi --json invest forecast examples/household-benefits.json
```

In Go, `planning.Forecast` accepts `Plan.HouseholdBenefits`. Each `MonthBalance.Benefits.Accounts` entry reports its closing balance, employee and employer deposits, required distributions, medical reimbursements, other payouts, taxable income, ordinary income tax, additional tax, and net cash movement. Annual Invest reports use the same monthly settlements, sum that year’s flows, and retain December closing balances. A selected employer plan’s balance contributes once to household net worth. Cash and taxable brokerage remain the sources in the liquid-net-worth measure.

Enter each account’s stable ID, owner ID, birth date, opening balance and assumed annual return. For a 401(k), also supply the sponsor and current or former employment. On a current plan, enter an optional `retirementDate` to end the still-working exception in the retirement year and update contribution and distribution eligibility at separation. Without a date, the projection keeps its current-employment assumption throughout. For an HSA, certify the character of each withdrawal. Use either named HSA accounts or the earlier aggregate `hsaRetirement` election for the scenario. The earlier election projects an HSA amount to retirement and transfers it into portfolio wealth at that transition. Named accounts track the statement balance from month zero. Provide coverage and eligible months for contributions. Amounts settle at month end, following growth. Qualified reimbursements return cash for already-paid eligible expenses. Employee contributions transfer available household cash, and employer deposits increase assets. Enter ordinary income and payroll cash after any applicable contribution exclusions or deductions. An unfunded elected contribution or a withdrawal above the account balance returns an error. The [tax source notes](data-sources.md) describe the supported elections, 2026 statutory limits and exclusions.

#### Share a family HSA allowance with a spouse

For a married couple with separate HSAs in 2026, add `householdBenefits.spousalHsaAllocation`. Identify the spouses in the order you intend for allocation. For each, enter every month's actual first-day eligibility as contiguous periods of `self`, `family`, `medicare` or `ineligible`. If both are eligible and either has family HDHP coverage, they share the $8,750 annual family limit prorated for those months. The default assigns half to each. To agree on another split, enter the first spouse's dollar share of that joint portion in `firstSpouseFamilyShare`. Other individually eligible months add the person's applicable self ($4,400 annual) or family limit. Each person who reaches age 55 by the end of 2026 adds up to $1,000 to their own HSA allowance, prorated over their eligible months. Medicare months earn zero allowance. For an established HSA, a later deposit in the same year may still fill room earned before Medicare enrollment. The forecast carries fractional cents through the month and allocation calculations before rounding each final owner ceiling down to cents.

From $100,000 of cash, $4,375 per spouse or an agreed $6,000/$2,750 leaves $91,250 after deposits. Two age-55 owners can each deposit $5,375, leaving $89,250. A $1,000 employer deposit toward either person's allowance raises ending cash by $1,000 if it replaces a $1,000 employee contribution. Include employee and employer deposits through dated HSA events across all of each spouse's HSAs. Enter income and pay after any payroll tax exclusion, before these modeled cash transfers. A second payroll election for the same owner's HSA would duplicate that funding.

Run `planfi --json ops forecast examples/spousal-hsa.json` or compare the cases with `./planfi guide example spousal-hsa`. Read `benefits.hsaContributionRoom` for each spouse's annual limit, contributions through the row and remaining room. This regular monthly method uses the submitted 2026 coverage and contributions, including changes later than a short forecast. The last-month rule, its testing period, Archer MSA contributions and qualified IRA-to-HSA funding distributions require their separate tax treatment. [IRS Publication 969](https://www.irs.gov/publications/p969) · [Form 8889 lines 3, 6 and 7](https://www.irs.gov/instructions/i8889) · [2026 HSA limits, Rev. Proc. 2025-19](https://www.irs.gov/pub/irs-drop/rp-25-19.pdf)


With a saved scenario, select individual accounts using `ops forecast-with-accounts` or `invest accounts forecast`. Match the ID, owner and kind. For a workplace plan, match its employer as well. Select a known December 31 balance immediately preceding the first calendar year. Include an optional `expectedRevisions` map to require the reviewed statements. A stale revision identifies which account to review. The projection returns the actual revisions and paths without changing saved assumptions.

```json
{"scenario":"family","accountIds":["spruce-401k","pine-401k","maple-hsa","aspen-hsa"],"expectedRevisions":{"spruce-401k":1,"pine-401k":1,"maple-hsa":1,"aspen-hsa":1},"months":12}
```

Standalone benefit projections require an explicit incremental ordinary tax rate, including an intentional zero. When the plan contains `householdRmd`, omit that rate and use the same opening year. The filing unit then calculates ordinary tax across IRA, workplace and taxable HSA distributions using a single set of progressive brackets, the supplied ordinary income and the elected senior deductions. In each month IRA distributions and conversions precede benefit accounts in their listed order. The HSA and early-workplace additional taxes remain separately visible. Keep these distributions out of `otherOrdinaryIncome`.

### Show a foreign statement in USD

A US household with EUR 100.00 at a custodian and USD 10.00 in a domestic account has USD 120.00 at a rate of 1.10 USD per EUR. A later statement of the same EUR 100.00 at 1.20 brings the total to USD 130.00. Recording the valuation leaves cash flows, dividend income and taxable transaction ledgers unchanged. [Statement input](../examples/native-currency-statement.json) · [Runnable comparison](walkthroughs/native-currency-valuation.md)

```sh
planfi --db household.sqlite invest accounts save examples/native-currency-statement.json
planfi --db household.sqlite invest accounts show euro-reserve
planfi --db household.sqlite invest accounts list --as-of 2026-01-31
planfi --db household.sqlite invest accounts history euro-reserve
```

Use the account's `asOf` for its statement date. Beside `account`, enter `nativeStatement.currency`, the original decimal-string `amount`, and an optional `quote`. Enter the two currencies in the order printed by the custodian. The positive decimal `rate` is the number of `quoteCurrency` units per one `baseCurrency` unit. The pair must contain both USD and the native currency. Include its `date` on or before the statement close and its `source`. An older quote keeps its original date visible. The caller selects any maximum quote age. Start with `account.balance: {"status":"unknown"}` so PlanFi computes the USD amount. If you also supply a known USD balance it must equal the translation. Optional holdings use USD and are already included in the account total.

A nonzero native quantity without a quote has an unknown USD balance. The inventory returns the sum of known accounts in `knownBalanceTotal` and counts unpriced and other unknown accounts in `unknownBalanceCount`. A native zero has a known USD value of zero even without a quote. PlanFi retains the original quantity string, the rate string, and the supplied source and dates. It converts with exact decimal arithmetic and rounds once to the nearest USD cent, rounding a half cent up.

Use `invest accounts export ID` to edit a statement. For a later observation, update the account date, quote date, rate and source, then save the exported request with its revision. An as-of inventory selects the newest retained dated observation through that day for each account. It shows the date actually used and applies any filters to the historical owner, account kind and institution. Undated accounts and accounts first observed later have no dated evidence in that view. A correction entered later for the same statement date wins for that date; history retains each original revision. The USD difference between statements can appear as a valuation gain or loss in performance. This workflow records market values. Use explicit transactions and applicable tax records for exchanges and dispositions.


### When the custodian quotes euros per U.S. dollar

A January quote of 0.80 EUR per USD values EUR 100.00 at $125.00. Enter USD as the base and EUR as the quote currency. PlanFi divides the euro amount by 0.80 and retains the source rate. At 0.90 the same statement units are worth $111.11. With $10 in the domestic account, the $130 reserve target is met in January ($135.00) and missed in February ($121.11).

For an existing household with these observations, run `planfi --json invest accounts list --as-of 2026-01-31`. To reproduce the example from the source checkout, use a fresh database.

```sh
scratch=$(mktemp -d)
planfi --db "$scratch/plan.sqlite" invest accounts save examples/fx-reserve-usd.json
planfi --db "$scratch/plan.sqlite" invest accounts save examples/fx-reserve-jan.json
planfi --db "$scratch/plan.sqlite" invest accounts save examples/fx-reserve-feb.json
planfi --db "$scratch/plan.sqlite" --json invest accounts list --as-of 2026-01-31
planfi --db "$scratch/plan.sqlite" --json invest accounts list --as-of 2026-02-28
```

Inspect `result.knownBalanceTotal` and each account’s saved quote. Both closes report USD and round once to the nearest cent, rounding half a cent up.

## How much of my balance growth came from investing?

Use dated statements for each named account. Save balances with `invest accounts save`, supplying the current revision when editing. Corrections for an earlier date create a new revision and preserve the more recent statement used for forecasting. `invest accounts history ID` includes earlier entries. A history upgraded from older versions starts with the last observation available to PlanFi.

Record each actual cash movement once. Supply `toAccount` for a deposit, `fromAccount` for a withdrawal, and both IDs for a transfer. An identical flow ID and payload can be retried safely. Use statements that include all held investments and retained cash. Reinvested dividends and trades within the account already appear in its closing balance. Record all external movements before measuring performance.

```sh
planfi invest accounts flow deposit.json
planfi invest accounts performance period.json
```

For the period request, supply `{"accountIds":["birch"],"from":"2025-12-31","through":"2026-02-28"}`. An account opens with $1,000, closes January at $1,100, receives $500 on February 1 and closes February at $1,760. Investment gain is $1,760 − $1,000 − $500 = $260. Linking January's 10% and February's 10% gives a cumulative 21%. Moves between selected accounts cancel for the household and remain visible for each account.

The reporting interval begins after the opening statement close and includes the ending close. Deposits and owned-account transfers occur at the opening of their posted date, external withdrawals at close. Exact time-weighted returns require the preceding close for an opening flow and the same-day close for a closing withdrawal, for every account in the selection. The result explains missing valuations or nonpositive invested capital. Dollar gain remains measurable when both endpoint values and flows are known.

### What did my invested dollars earn?

`planfi invest accounts performance` reports `annualizedMoneyWeightedReturn` alongside cumulative `timeWeightedReturn`. With a $1,000 opening balance on December 31, 2025 and $1,500 on June 30, 2026, consider the two December 31, 2026 outcomes below. Both have the same investment performance.

| July 1 deposit | December close | Dollar gain | Cumulative time-weighted | Annualized personal |
| ---: | ---: | ---: | ---: | ---: |
| $9,000 | $8,400 | −$1,600 | +20% | −27.2592% |
| $0 | $1,200 | +$200 | +20% | +20% |

Personal return solves for the annual rate that grows each dated deposit and the opening capital to the closing value plus withdrawals, using actual calendar days divided by 365. The $9,000 was invested for 183 days. Each report describes the selected accounts, with their internal transfers canceling. This measure needs both endpoint valuations and the external cash movements. It can still be available when an intermediate statement required for time-weighted reporting is missing. Use `examples/personal-return-deposit.json` and `examples/personal-return-control.json` with the same saved-account commands above.

See [security contributions](security-contributions.md) to identify the holdings that produced a portfolio's gain.

In Go, read `InvestmentPerformance.AnnualizedMoneyWeightedReturn` as an optional decimal rate. The matching JSON field is `annualizedMoneyWeightedReturn`. `moneyWeightedUnavailable` explains absent capital, no solution, multiple solutions, or a series whose unique rate cannot be certified numerically. A complete unrecovered loss returns −100%. Results round to eight decimal places where representable, retaining the distinction from a complete loss. The solver declines near-tangent solutions and series requiring more than 64 levels of sign-change isolation. [Portfolio Performance money-weighted return methodology](https://help.portfolio-performance.info/en/concepts/performance/money-weighted/)


### Fund remaining retirement spending from named IRAs

Run `planfi ops forecast < examples/withdrawal-order.json`. The sample opens January 2026 with a $10,000 fully pretax traditional IRA, a $2,500 qualified Roth IRA and $1,000 monthly spending. It assumes zero return, cash, brokerage, other income and federal tax on these distributions. `householdRmd.withdrawalOrder` lists sources by account ID, owner ID and owner birth date, with the owner's first Roth contribution tax year on Roth sources.

| Policy | January | February | March | Ending traditional | Ending Roth |
| --- | --- | --- | --- | ---: | ---: |
| Roth then traditional | $1,000 Roth | $1,000 Roth | $500 Roth + $500 traditional | $9,500 | $0 |
| Traditional then Roth | $1,000 traditional | $1,000 traditional | $1,000 traditional | $7,000 | $2,500 |
| No election or scheduled draws | $1,000 unmet | $1,000 unmet | $1,000 unmet | $10,000 | $2,500 |

Reverse the array to compare choices. The monthly `rmd.orderedDraws` array shows the gross, federal tax and net spending cash from each chosen account. `retirementSpending.unmet` carries the residual when their balances run out. Scheduled distributions (including required minimums), applicable income, permitted brokerage withdrawals and accessible cash fund the household first. A traditional draw is grossed up to cover its incremental federal tax in the shared filing unit. Additional distributions count toward outstanding required minimums and change the following year's December-balance calculation.

The election supports named owner-held traditional IRAs with zero nondeductible basis and qualified Roth IRAs. Each selected owner must be at least 59½ on January 1 of the opening year. Roth owners must have completed the five-tax-year holding period by then. The command validates account ownership and these qualifications. Traditional basis recovery and early-distribution exceptions remain available only through their separately documented modeling paths. [IRS Publication 590-B](https://www.irs.gov/publications/p590b)

The contributor reference compares both orders under the sample’s zero-tax assumptions. [Independent reference checks](../CONTRIBUTING.md)
### Compare Medicare premiums with and without a Roth conversion

On the development build, run `planfi --json ops forecast examples/medicare-premium-lookback.json`. The example starts in 2026 with $10,000 cash. Juniper has Parts B and D, and Oak has neither. Juniper's single 2024 return reports $109,001 MAGI. The published 2026 adjustments are $81.20 a month for Part B and $14.50 for Part D, or $1,148.40 for the year. At exactly $109,000 both adjustments are zero. The 2025 return is below the published 2027 threshold of $112,000, so the 2027 estimate is zero.

Within `householdRmd.medicareSurcharges`, enter each beneficiary’s inclusive `partB` and `partD` coverage months and the actual return MAGI and filing status in `historicalIncome` when the income year precedes the projection. Use an empty `accounts` array if the household only needs this filing-unit premium forecast. In modeled years the engine uses gross other ordinary income and taxable IRA distributions, Roth conversions and workplace/HSA payments. With the Social Security tax election, taxable benefits and its tax-exempt interest enter MAGI automatically. Put remaining MAGI components in `additionalIncome` for their income year. Include each component once. Coverage applies only to the named people and parts.

The example converts $1 of pretax money in 2026 and pays $0.22 federal income tax. The 2026 return’s $112,001 MAGI determines the 2028 premium. The bundled tables cover 2026 and 2027. Forecasting coverage after 2027 requires `futureTable: "freeze_2027"`. With that assumption, the conversion costs an additional $1,189.20 in 2028. Remove `conversions` to compare ending cash of $8,851.60 with $7,662.18. Both plans use the same expenses and enrollment.

In Go, read `MonthBalance.MedicarePremiums`. Each beneficiary row identifies the income year, filing status, MAGI, premium year, table edition, enrolled months and separate adjustments. Cash pays each bill after modeled spending and income-tax settlement. An unpaid premium appears in household debt and carries into the next month. Annual Invest reports sum monthly adjustments and show the December outstanding balance. Keep base premiums and drug-plan charges in ordinary healthcare spending. Exclude any income-related adjustment already entered as spending. The projection supports single and married-filing-jointly returns in one filing unit. SSA life-changing-event redeterminations, exceptional older returns, late-enrollment penalties and future published tables require separate review. [CMS 2026 premium tables](https://www.cms.gov/newsroom/fact-sheets/2026-medicare-parts-b-premiums-deductibles) · [CMS 2027 premium tables](https://www.cms.gov/newsroom/fact-sheets/2027-medicare-parts-b-premiums-deductibles) · [SSA income-year selection](https://secure.ssa.gov/poms.nsf/lnx/0601101010)
### Compare a move between Massachusetts and Florida

On a development CLI, run `planfi --json ops forecast examples/workplace-state-move.json`. An employee leaves a private Massachusetts employer, retires, and establishes Florida domicile on July 1, 2026. The former plan pays $2,000 on June 30 and $18,000 on August 31. Massachusetts taxes the June payout at 5%, or $100. Florida levies no individual income tax on the August payout. The forecast charges the state liability from the payout once and reports federal tax separately. With $250 opening cash and a 22% assumed federal rate, December cash is $15,750. Remove the move and cash becomes $14,850. Set the opening state to FL and omit the move and cash becomes $15,850. All three paths pay $4,400 federal tax.

Opt in under `householdBenefits.stateTax`. Identify the opening domicile, optional effective move date and destination, and the private, fully pretax 401(k) account IDs belonging to the household members who share that domicile. The `zero_basis_exemptions_used_below_surtax` election confirms that state basis is zero, the household’s other income absorbs all MA exemptions and deductions, and the total stays within the 5% income band. Use a one-year 2026 projection. In Go, `MonthBalance.WorkplaceStateTax` gives each period’s resident distributions, taxable amounts and liability by state. Each payment records the account and month-end date. A move on the last day of a month takes effect before that month’s payout. Do not enter the same payouts in another state-tax cash model.

The estimate covers incremental 2026 state tax on the selected private qualified plan distributions. Enter actual domicile changes for all selected people. Government or military pensions, IRA or Roth distributions, after-tax contributions, credits, the Massachusetts surtax, another state and a full part-year tax return need separate treatment. [Massachusetts pensions and residency at distribution](https://www.mass.gov/info-details/tax-treatment-of-pensions) · [Massachusetts 2026 tax rates](https://www.mass.gov/info-details/tax-rates) · [Federal nonresident pension rule](https://uscode.house.gov/us/usc/t4/s114/) · [Florida individual income tax](https://floridarevenue.com/faq/Pages/FAQDetails.aspx?FAQID=1466)

A saved scenario can use [reconciled credit-card liabilities](card-register.md) with Budget cash for its opening net worth. Select each card explicitly using the matching statement date.

## Send part of an IRA withdrawal directly to charity

The development forecast accepts dated qualified charitable distributions under `householdRmd.qualifiedCharitableDistributions`. Run `planfi --json ops forecast examples/qualified-charitable-distribution.json`. In Go, populate `HouseholdRMD.QualifiedCharitableDistributions` and read `MonthBalance.RMD.QualifiedCharitablePayments`. Each payment identifies the traditional IRA, owner, birth date, recipient, payment date, amount and unique ID. The `direct_eligible_charity_no_offset` election confirms a direct trustee transfer to an eligible organization, with no reduction for unused post-age-70½ deductible IRA contributions. The owner must be at least 70½ on the payment date. This edition supports 2026, up to $111,000 requested across the owner's IRAs, and fully pretax personally owned traditional IRAs. Transfers involving mixed basis, inherited accounts, an ongoing SEP or SIMPLE IRA, split-interest gifts and deductible-contribution offsets require separate treatment. Excluded gifts receive no additional charitable deduction.

A $265,000 prior December balance at age 73 produces a $10,000 RMD. The January 1 $4,000 payment reaches charity before the model pays the household's scheduled RMD that day. The remaining $6,000 reaches the household, and federal tax is $4,174 on $61,000 of modeled MAGI. Year-end cash is $11,826 and the IRA closes at $255,000. Removing the gift yields $4,654 of tax and $15,346 of cash. Moving the gift to January 2 sends another $4,000 from the IRA after the full RMD was paid. Both gift variants exclude the direct transfer from household spending and taxable income. The charitable-giving specialist can estimate a strategy independently. Its estimates do not schedule payments.

Read `paidToCharity`, `appliedToRmd`, `beyondRmd` and `unfunded` to reconcile each payment. Gifts credit the oldest outstanding requirement for their source IRA up to the amount actually transferred. First-day gifts precede a scheduled first-day RMD. Subsequent dates follow that payment. All gifts in the month precede monthly growth, contributions, voluntary draws and conversions. Same-day gifts within one IRA follow their input order. Each December with an elected payment reports the filing unit's `qualifiedCharitableYearMagi` using modeled income and any explicit Medicare MAGI adjustments. Medicare uses the same income two years later when elected. [IRS Publication 590-B](https://www.irs.gov/publications/p590b) · [IRS Publication 526](https://www.irs.gov/publications/p526)

### Record an executed trade

For a USD taxable brokerage, start execution tracking from a fully itemized, dated statement. Include one settled cash line (`assetClass: "cash"`, even when zero) and each existing equity lot with its stable ID, original acquisition date, remaining shares and cost basis. A cash-only opening works too. Give each settled fill an ID unique within its account. A buy creates a lot with the buy ID; a sell names that lot. Run the complete two-trade example in a temporary household:

```sh
./planfi guide example brokerage-trades
```

Use `invest accounts trade REQUEST.json` or the typed `post-brokerage-trade` operation. Each request pins the latest account revision. An identical trade ID and terms return the original receipt even after later activity. An ID with changed terms or an oversell fails atomically. Enter settled fills in trade-date order. The engine posts cash and shares together on the trade date. Buying ten shares at $50 plus $5 commission uses $505 cash and creates $505 basis. Selling four at $60 less $2 commission returns $238 cash, recognizes $36 gain, and leaves six shares with $303 basis. Sale basis is proportional to that specific lot, rounded to the nearest cent with half cents rounded up. The last disposition consumes the remaining cents.

The execution snapshot marks the traded symbol at its fill price and carries other symbols at their last saved values. Account-backed forecasts label this source `trade-estimate`. Supply a dated observed statement to measure actual performance. Set `reconcileTrades: true` on `save-investment-account` to check cash, lot IDs, symbols, acquisition dates, quantities and basis against the latest execution before recording the observed closing values. In the example the observed account closes at $1,093, with $733 cash and $360 stock. Its $93 investment gain since opening includes market movement and fees. Internal trades generate no deposit or withdrawal. Read `invest accounts history ID` to distinguish execution receipts from statements.

Execution tracking supports whole and fractional US equity shares, USD fills, explicitly identified lots, and nonnegative commissions capped at sale proceeds. Record reinvested dividends with the dividend operation. Short positions, mergers and spinoffs, unsettled cash, foreign currency and tax adjustments including wash sales are outside this model. Existing statement-only accounts and what-if rebalancing continue to accept their original inputs.


### Which table determines my traditional IRA distribution?

For a living owner, enter the designation made on **each IRA**. On the development CLI, run this sample to see the January determination, the transfer into cash and the remaining IRA balance.

```sh
planfi --json ops forecast < examples/joint-life-rmd.json
```

In 2026 an owner born in 1951 turns 75. With $283,000 at the prior December 31, no growth, spending or other income and a sole beneficiary spouse turning 60, IRS Table II gives 28.3. January’s $10,000 distribution leaves $273,000 in the IRA and adds $10,000 to cash with zero federal tax. A spouse turning 64 gives 25.3 and $11,185.77. At age 65 the age difference is ten years and Table III gives 24.6 and $11,504.07.

| What the owner knows about the account | Input |
| --- | --- |
| Spouse is the sole beneficiary | Set the account’s `ownerId` and enter `"beneficiary":{"designation":"sole_spouse","spouseId":"Spouse","spouseBirthDate":"1966-05-12"}`. Use distinct, consistent person IDs, including for modeled death events. |
| Spouse shares the designation or someone else is the beneficiary | Enter `"beneficiary":{"designation":"not_sole_spouse"}`. This explicitly selects Table III. |
| Designation unknown | Omit `beneficiary`. The report shows `unspecified` and uses Table III. |

January’s `rmd.accounts[].determination` records the table, divisor, beneficiary assumption and `requiredGross` for each eligible owner account, including one that defers payment. Ages are the ages reached on each birthday **in the distribution calendar year**. Each January uses the previous December’s balance. The standalone `invest calculate rmd-projection` accepts the same `ownerId` and `beneficiary`. Its annual schedule shows `required_gross` in dollars to cents alongside the existing whole-dollar `rmd`. In Go set `planning.HouseholdIRA.Beneficiary` to a `planning.RMDBeneficiary` and inspect `RetirementAccountMonth.Determination`.

**Year of change.** Marital status for the divisor is determined on January 1. The income-tax filing status alone does not establish it. If a sole spouse dies during the year, or the couple divorces and the designation stays in place, use that year as the inclusive `throughYear`. Subsequent years use Table III. If divorce and a beneficiary change both occur in the same year, Table III applies **that year**. Enter the previous year as the last eligible year, or use `not_sole_spouse` from the start of the projection. For a spouse death modeled in the plan use the same person ID and confirm the last eligible year. For a new marriage, a new spouse, or repeated changes, use separate projections with the appropriate January 1 designation and opening balances. Living-owner calculations stop being applicable on inheritance. Use the inherited-IRA calculator for beneficiary distribution rules. [IRS Publication 590-B, required distributions and Appendix B](https://www.irs.gov/publications/p590b) · [Joint and Last Survivor Table, 26 CFR §1.401(a)(9)-9(d)](https://www.govinfo.gov/content/pkg/CFR-2025-title26-vol6/xhtml/CFR-2025-title26-vol6-sec1-401a9-9.html)

### Cash dividends and reinvestments

Run the paired examples in a temporary household:

```sh
./planfi guide example brokerage-dividends
```

Use `invest accounts dividend REQUEST.json`, the typed `post-brokerage-dividend` operation, or Go's `Household.PostBrokerageDividend` to record a positive USD payout for a named security in an itemized taxable brokerage. Enter the payment date, broker activity ID, uppercase equity symbol and amount actually received. The paying security may already have been sold by payment day. An unchanged retry returns its first receipt, even after a later statement. Purchases, sales and dividends share an ID namespace within each account.

Leave `reinvestment` absent to keep the cash. To reinvest, supply shares, execution price and optional commission. The same-day purchase uses up to the payment amount, credits any remainder to cash, and creates a lot with the payment ID and acquisition date. Commission increases that lot's basis. A reinvestment reprices holdings of the same symbol at the fill price. Cash-only payments carry prior security values. Account-backed forecasts identify the resulting value as a `dividend-estimate`. Reconcile the next independently observed statement with `reconcileTrades: true`.

For ten $50 shares and $500 settled cash, a $50 dividend raises cash to $550. Reinvesting it at $50 leaves $500 cash and adds one share with $50 basis. Each account closes at $1,050. Performance between the $1,000 opening and that observed close reports $50 investment gain, $50 recorded dividend income and zero external flow. The income field sums actual receipts in the selected period after the opening date and through the closing date. It can explain part of the gain even if market prices changed.

Classification defaults to `unknown`. Use `ordinary` for a payment confirmed entirely nonqualified and `qualified` for a payment confirmed entirely qualified. Mixed payments can use separate broker line IDs for each confirmed portion. The engine preserves the supplied classification without calculating income tax. Return of capital requires a separate basis adjustment and is rejected. Gross-up for withholding and reinvestment in another security are outside this operation.

### Fractional brokerage lots

A broker can put a $12.50 dividend into a quarter share at $50. Starting with ten shares and $500 cash, the reconciled account has 10.25 shares, $512.50 total basis and $1,012.50 total value. A $25 payout at the same price buys half a share and produces $1,025 total value. Cash remains $500 in both cases. Each payment is earned investment income.

```sh
./planfi guide example fractional-brokerage
```

Use a positive JSON number for `shares` on an opening lot, buy, specific-lot sale or reinvestment. The minimum increment is 0.000001 share. Whole quantities and equivalent decimal spellings replay the same receipt. Gross cash and marked value are the share quantity times the USD price, rounded for each fill or held lot to the nearest cent, with half cents rounded up. Commissions then increase buy basis or reduce sale proceeds. Sold basis is proportional to shares disposed from that specific lot. Selling 0.0625 out of a 0.25-share lot with $12.50 basis assigns $3.13 to the first sale. The remaining 0.1875 shares take the remaining $9.37 upon sale.

The Go types `BrokerageLot`, `BrokerageTrade` and `BrokerageReinvestment` preserve their `Shares int64` field for whole-share callers. Use keyed literals, such as `planning.BrokerageLot{ID: "buy-1", Acquired: "2026-01-05", Shares: 10}`. Existing positional literals for any of these three structs must switch to field names. On a fractional fill, `Shares` is the whole component. Use `Quantity()` for the full amount, and `SetQuantity(planning.WholeShares(n))` to replace a fractional amount with a whole one.

```go
quantity, err := planning.ParseShareQuantity("0.0625")
if err != nil {
    return err
}
trade.SetQuantity(quantity)
fmt.Println(trade.Quantity().String()) // 0.0625
```

### Spend regular Roth IRA contributions before age 59½

Run `planfi --json ops forecast examples/early-roth-spending.json` with the development CLI. The 50-year-old owner starts with $12,500 in a Roth IRA and $10,000 of unwithdrawn regular contributions. January’s $10,000 spending target consumes those contributions. The Roth closes at $2,500 with $0 federal tax.

Add one `householdRmd.rothContributionBasis` entry per elected owner. Enter `remainingRegularContributions` as the total remaining regular contribution basis across **all** that person’s Roth IRAs, after prior distributions, including closed or transferred accounts. Include transactions outside the plan in that opening amount. A known zero authorizes an earnings-only estimate. An unknown basis cannot support this election. Select one or more named Roth accounts in `withdrawalOrder` with the same owner and their first Roth IRA contribution tax year. Repeated accounts share the person’s basis. Keep spouses’ pools separate.

This election covers owner-held regular contributions and earnings. Set `basisHistory` to `regular_contributions_and_earnings_only` and `penaltyException` to `none` when no exception applies. It assumes no other distributions or contributions outside this projection. Account acquisition values, current balances and workplace designated Roth contributions cannot establish regular Roth IRA contribution basis. Choose the conversion-layer history below for outstanding converted principal. For a documented owner exception use the [dated exception election](#document-a-partial-early-roth-ira-distribution-exception). Inherited IRAs and workplace plans have separate rules. The regular-contributions-only election rejects modeled conversions to this owner.

Read each `rmd.orderedDraws[].rothTaxation` for regular contributions, taxable earnings, incremental ordinary federal tax, additional tax and owner basis after the draw. The order draws enough gross dollars to cover the spending gap and both taxes. With $130,800 annual spending in the example, January requires $10,900 net. It draws $11,000, including $1,000 taxable earnings. With no other income, ordinary federal tax is $0 and $100 pays the 10% additional tax. A $50,000 taxable pension puts those earnings in the 12% band, leaving $10,780 net from the same gross draw. The other-ordinary-income field prices that marginal tax. Elect income tax funding separately to post pension receipts to household cash.

Qualification uses the first day of the funding month and the five-tax-year period that starts January 1 of the owner’s first Roth IRA contribution year. Once the owner reaches 59½, the age-based additional tax ends. Earnings can still be ordinary income before the five-tax-year period ends. Traditional IRA withdrawals and qualified Roth draws without this election retain their existing treatment. [IRS Publication 590-B, chapter 2](https://www.irs.gov/publications/p590b#en_US_2025_publink100089915) · [26 USC §408A(d)](https://www.law.cornell.edu/uscode/text/26/408A#d)

### Compare Roth conversion years before age 59½

Run `planfi --json ops forecast examples/roth-conversion-recapture.json`. Two named Roth IRAs hold $250 and $450. The owner has $100 of regular contribution basis, $200 left from a 2021 conversion ($100 originally taxable) and $500 left from 2022 ($400 originally taxable). Remaining basis can exceed the market value after investment losses. The sample asks both accounts to fund a $700 bill.

| January draw | Regular contributions | 2021 conversion principal | 2022 conversion principal | Form 5329 additional tax | Spending funded |
| --- | ---: | ---: | ---: | ---: | ---: |
| 2026 | $100 | $200 | $400 | $40 | $660 |
| 2027 | $100 | $200 | $400 | $0 | $700 |

Change `householdRmd.firstCalendarYear` to 2027 for the second row. The 2022 conversion's separate five-tax-year period ends January 1, 2027. Converted principal adds zero to ordinary income in both years.

For each owner, select `basisHistory: "regular_contributions_conversions_and_earnings"`, the applicable penalty exception election, and give a complete `conversionLayers` array. Each entry supplies a prior tax `year` and the `remainingTaxable` and `remainingNontaxable` dollars after previous distributions across all of the owner’s Roth IRAs. The labels describe how the principal was taxed **at conversion**. Enter one aggregate per year and an explicit empty array when there is no opening converted principal. Keep regular contribution basis separate. Never reconstruct it from current balances.

The owner spends regular contributions first. Within conversion principal, earlier tax years precede later ones, and each year's previously taxable dollars precede its nontaxable dollars. Earnings come last. Read `rmd.orderedDraws[].rothTaxation.conversionLayers[]` for the year, principal taken and principal remaining. `recapturePrincipal` is the portion of `previouslyTaxable` subject to the 10% additional tax. `additionalTax` includes any early taxable earnings. The monthly tax calculation aggregates the owner's eligible amounts before rounding. Age 59½ ends this additional tax. The owner's separate first-Roth-year qualification period still governs taxation of earnings.

A funded pretax conversion enters the owner's annual Roth ordering pool, even for a nonqualified withdrawal earlier in that calendar year. Partial forecasts look through that owner's last scheduled conversion in the year. They use only principal the traditional IRA can actually convert after intervening spending and RMDs. Account balances still change on the transaction dates. At age 50, a January $100 draw followed by a $100 December conversion can use $100 of converted principal and zero earnings. With $40 available in December, the draw uses $40 principal and $60 earnings. Both fund $90 after the $10 additional tax in the example. December recognizes the funded conversion as income once. To review a completed year, enter the conversions that actually occurred. [Annual aggregation in IRS Publication 590-B](https://www.irs.gov/publications/p590b#en_US_2025_publink100089892). Named spending retains its existing fully pretax traditional IRA requirement. Designated workplace Roth distributions, inherited accounts and special distributions require separate treatment. [IRS Publication 590-B, chapter 2](https://www.irs.gov/publications/p590b#en_US_2025_publink100089915) · [IRS Form 5329 instructions, Part I](https://www.irs.gov/instructions/i5329)

### Stock splits in a brokerage account

Run the two statement examples in a temporary household:

```sh
./planfi guide example brokerage-splits
```

Use `invest accounts split REQUEST.json`, `ops post-brokerage-split`, or `Household.PostBrokerageSplit` for a noncash split of the same US equity in a fully itemized taxable account. Enter the issuer's effective date, uppercase symbol, stable activity ID, and positive integer `newShares` and `oldShares`. For a 2-for-1 split enter 2 and 1. For a 1-for-2 reverse split enter 1 and 2. The operation uses the current account revision, and equivalent ratios replay the original receipt. For same-day fills, post in the broker's effective order.

Every open lot of that security changes quantity by the ratio. Each keeps its original acquisition date, lot ID, total basis and last marked total value. The resulting value is a `split-estimate`. Supply a separate observed statement to measure performance and set `reconcileTrades: true` to check cash and lots. A later sale uses the original lot ID and its post-split quantity.

An account with $820 cash and two $40 lots of 3 and 1.5 shares has $120 and $60 basis. A 2-for-1 split yields 6 and 3 shares. A 1-for-2 reverse yields 1.5 and 0.75. At the adjusted price both accounts remain worth $1,000, with zero external flow and zero split gain. In the forward case, selling 1.5 shares of the second lot at $22 realizes $3 on $30 basis.

Each post-split lot must fit the supported precision of one millionth of a share. A ratio that needs rounding is rejected before any lot changes. Enter this action only when the broker retains the exact resulting shares. Cash paid for fractions, taxable distributions, issuer or symbol changes, mergers and spinoffs require different accounting. [IRS Publication 550, Basis of Investment Property](https://www.irs.gov/publications/p550) · [GnuCash stock splits](https://www.gnucash.org/docs/v5/C/gnucash-guide/invest-splitsnmergers1.html#invest-simplesplit)

### Holding periods and the tax on a proposed brokerage sale

A stock purchase starts its US federal holding period the day after the purchase trade date. The sale trade date counts. A sale on the first anniversary is short-term. The following day qualifies for long-term treatment. Use the trade dates on the broker's confirmation. A split carries forward the original lot date. A dividend reinvestment creates a new purchase. These rules cover ordinary purchased stock. Gifted and wash-adjusted lots can have other holding periods. Eligible inherited stock uses the long-term rule below. [IRS Publication 550, Holding Period](https://www.irs.gov/publications/p550#en_US_2025_publink100010543)

Run `./planfi guide example brokerage-holding-period`. It creates two temporary brokerage accounts with $20 settled USD and ten shares bought on March 3, 2025 for $800 total. Selling for $1,000 on March 3, 2026 realizes $200 of short-term gain. On March 4, the same $200 is long-term. With $100,000 in other taxable income for a single filer, the 2026 federal rebalance estimate is $44 on the anniversary or $30 the following day. The illustration excludes state tax, wash sales and offsetting gains or losses. The specific-lot sale records the realized gain separately from the preview's tax estimate.

For tracked lots enter the purchase date once. Saved accounts derive the term as of each statement, even when an older snapshot says short or omits the term. For a statement-only security, enter its broker-reported basis and term. An ordinary USD cash balance needs no holding term. New sale receipts retain the acquisition date and holding term after the last share has been sold. Older receipts continue to replay with the fields they originally recorded.

### Sell a taxable stock lot received by inheritance

Use `acquisitionType: "inherited"` on a US-equity lot whose documented basis is determined under IRC section 1014. Enter the actual acquisition date and the total adjusted USD basis of the remaining shares. Estate or broker records often supply the date-of-death fair market value. That can increase or decrease basis. Obtain the applicable figure when an alternate valuation, estate-gift exception or other special basis rule applies. This election records known tax treatment and does not calculate a valuation or change an IRA beneficiary designation.

Ten shares with $1,000 documented basis received February 1 and sold March 1 for $1,100 realize $100 long-term gain. The otherwise identical ordinary purchase realizes $100 short-term gain. At $100,000 of ordinary taxable income for a single filer in 2026, the rebalance estimates are $15 and $22. The actual sale retains acquisition date, basis allocated, realized gain and holding period even after the last share is sold. A same-owner in-kind transfer carries the inherited treatment to both remaining and delivered shares; a split preserves it too. Keep the provenance when reconciling the next statement. Ordinary lots can omit `acquisitionType` or use `"purchase"`. Run `./planfi guide example inherited-stock` to see both outcomes. [IRS Publication 550](https://www.irs.gov/publications/p550) · [IRS Publication 551](https://www.irs.gov/publications/p551#en_US_202512_publink1000257012)

### Actual interest on brokerage cash

Use `invest accounts interest REQUEST.json` or `ops post-brokerage-interest` for ordinary interest the broker has already credited to settled USD cash. Enter the broker's activity ID, credit date, positive amount and the account revision. The account needs a known balance and itemized holdings that add up to it. Identify settled USD with a single cash holding without a security symbol. Other securities can be held at their statement values without entering lot IDs. Record an owner contribution using `save-investment-flow` and its observed statement. For a distribution from a money-market **fund**, check the broker's classification and use the dividend workflow where appropriate. [IRS Publication 550](https://www.irs.gov/publications/p550#en_US_2025_publink10009864)

Run `./planfi guide example brokerage-interest`. Starting with $1,000, $4.17 in credited interest and a $4.17 owner deposit both produce $1,004.17. The interest case shows $4.17 gain and zero external flow. The deposit records $4.17 external flow and zero gain. If the household deposits $20 and also earns $4.17, the statement closes at $1,024.17. These entries use the actual cash credited. APY projections, tax-exempt interest, withholding and margin charges require other inputs or workflows.

Read the original receipt from the account history. Forecast sources label an interest-derived balance `interest-estimate`. Save a separate observed close before measuring return, using `reconcileTrades: true` to compare settled cash and tracked lots to the latest brokerage activity. This leaves the prices of statement-only securities to the statement. Portfolio performance separately reports credited interest and dividends for each account and the selected household between the opening and ending closes.

An explicit cost basis on ordinary USD cash stays at its face value through new interest, trades and dividends. An older execution may have carried the previous cash basis forward unchanged. If the cash value and its explicit basis differ, enter the next independently observed statement with the actual USD balance and either omit its cash basis or enter that same value. Preserve every security line and use a new statement revision. You can then post the next interest credit. Historical receipts keep the originally recorded values. A symbol-bearing money-market security is a separate holding.

### Document a partial early Roth IRA distribution exception

Use the named spending order for a living owner's personal Roth IRAs. In that owner’s `rothContributionBasis`, choose `penaltyException: "documented"`. Enter `exceptions` with a two-digit Form 5329 `code`, calendar `year`, `month` and positive USD `qualifiedAmount`. This is the amount the taxpayer can substantiate after reimbursements, tax-free assistance and other claims. An optional `accountId` restricts an election to one IRA in the owner's spending order. The household's dated eligible amount is a ceiling. Spending needs and available balances determine how much is drawn. Other owners and months cannot reuse it. The monthly draw occurs on the first of the month.

| Code | Evidence to supply or verify |
| --- | --- |
| 02 | The distribution belongs to a valid substantially equal periodic payment program. Establish required schedule, amounts and subsequent modification history separately. |
| 03 | Total and permanent disability meets the substantial-gainful-activity and medical determination tests. |
| 05 | Qualifying unreimbursed medical costs above 7.5% of the filing unit's final AGI in that tax year. Enter the excess only. |
| 07 | Qualifying health-insurance premiums during unemployment. Verify the unemployment-compensation period, tax years and return-to-work deadline in Publication 590-B. |
| 08 | Taxpayer, spouse, child or grandchild's eligible higher education costs after tax-free assistance. |
| 09 | First-home acquisition costs paid within 120 days, with the two-year ownership test and eligible buyer/family relationship met. Provide `priorFirstHomeDistributions` across all the owner's IRAs, including explicit zero. |
| 10 | An IRS levy of the IRA itself. |
| 11 | A reservist called after September 11, 2001 for more than 179 days or indefinitely; payment during the active-duty window. |
| 19 | Enter the birth or finalized eligible adoption date in `eventDate`, a distinct child `eventId`, and this owner's `priorEventDistributions` for this child (zero if none). $5,000 per owner per child and a one-year window. |
| 20 | Enter the physician certification date in `eventDate`. The certification must state life expectancy of 84 months or less. |
| 22 | Enter the domestic-abuse `eventDate`, a private household `eventId`, the distributing `accountId` and total prior applicable distributions in `priorEventDistributions`. The reviewed 2026 ceiling is $10,500 and 50% of the vested IRA balance, within one year of the event. |
| 23 | Enter the distributing `accountId`. Substantiate the immediate necessary personal or family expense and prior distribution history. The ceiling is $1,000 or the amount above $1,000 in that IRA, whichever is less. One emergency distribution per year; a new one in the following three calendar years needs repayment or later contributions. This projection assumes neither. |

The owner’s used qualified first-home amount is capped at $10,000 for life. After five tax years, the eligible first-home or qualifying disability amount comes out before the nonqualified contribution/conversion/earnings ordering. Earlier home or disability draws and code 08 education can relieve additional tax on otherwise exposed earnings or recent taxable-conversion principal. The education amount always leaves normal income inclusion unchanged. In a conversion-layer report, `recapturePrincipal` is the exposed principal before the separately displayed exception relief. Qualified first-home amounts included on Form 8606 line 19 also reduce the next year's remaining regular and then conversion basis under its carryforward worksheets. Qualification uses the owner's first Roth IRA contribution tax year, separate from each conversion recapture clock.

Read `rothTaxation.exceptions[]` on each named draw. `qualifiedDistribution` tracks the gross excluded before income ordering. `penaltyExempt` tracks otherwise penalty-bearing principal or earnings shielded by that exception. `remainingEligible` is the unused currently available amount on that draw. `firstHomeLifetimeUsed` is the owner's updated lifetime usage. The household can enter different, separately substantiated codes in one month. The calculation applies each eligible dollar once, prioritizing qualified distributions, then other penalty relief, with limited first-home dollars last within each tier. Evaluate each taxpayer's eligibility, including deductible expenses, reimbursements, external distributions and documented event dates, before entering an amount. The projection does not establish eligibility or file a return.

Other Form 5329 numbers concern different transactions: 04 belongs to a deceased owner/beneficiary, 12 corrects erroneous payer coding (actual age 59½ is already recognized), and 21 returns excess contributions and associated earnings to the contribution year. Code 99 reports multiple actual reasons on a return; enter the separate original codes. Employer-plan/annuity-only codes, repayments, retroactive SEPP recapture and disaster relief on Form 8915-F require separate treatment. [IRS Form 5329](https://www.irs.gov/instructions/i5329) · [IRS Form 8606](https://www.irs.gov/instructions/i8606) · [Publication 590-B](https://www.irs.gov/publications/p590b) · [2026 indexed limit](https://www.irs.gov/pub/irs-drop/n-25-67.pdf)

Run `./planfi --json ops forecast examples/roth-exception-education.json` for $6,000 of earnings on $56,000 of ordinary income and $4,000 of eligible expenses. Compare $5,080 spendable with $5,560 for a [seasoned home](../examples/roth-exception-home-seasoned.json) and $5,080 for an [unseasoned home](../examples/roth-exception-home-unseasoned.json).

## Forecast brokerage cash at its own return

For a saved investment account, `planfi invest accounts forecast REQUEST.json` and `ops forecast-with-accounts` accept a decimal annual cash return alongside the selection.

```json
{
  "scenario": "household",
  "accountIds": ["broker"],
  "months": 24,
  "brokerageAllocation": {"cashAnnualReturn": 0}
}
```

This setting gives settled USD cash its own effective annual return, net of fees. A settled USD line has the cash class, no security symbol or lot, and an absent or par cost basis. Every remaining dollar uses the scenario’s portfolio return and applicable investment fees, including symbol-bearing money-market funds, bonds, unitemized amounts and lines without a class. A balance-only account therefore retains its aggregate portfolio assumption. The sources show `settledCash`, `invested` and the `unclassified` part of invested. Reconcile a statement whose itemized values exceed its reported total before using this policy. Omitting the policy keeps the existing aggregate projection.

Under `rows`, `brokerageCash` is already included in net worth and available inside the taxable portfolio. `cash` still shows the scenario’s own or linked Budget cash. The forecast invests net additions and uses settled cash for net portfolio outflows before selling invested assets. Holdings drift between dates. Set the cash return explicitly and use the account’s same-close statement when linking checking. To capture the calculation, pass the same policy and the preview’s `sourceVersion` as `expectedSourceVersion` to `ops saved-forecast-receipt`.

At 0% brokerage cash and 10% equity growth, $4,000 cash plus $6,000 equity reaches $10,600 in one year and $11,260 in two. A separate $1,700 checking balance brings the first year's household total to $12,300. Run `./planfi guide example brokerage-cash-allocation` to compare an all-cash, mixed, all-stock and balance-only account. For a standalone plan the equivalent `stocks.settledCash` object sets `openingBalance` and `annualReturn`. That opening amount is part of `stocks.initialValue`.

## Move shares between your taxable brokerages

Use `planfi invest accounts transfer REQUEST.json` or `planfi --json ops transfer-brokerage-lot REQUEST.json` when a broker delivers actual shares to another custodian for the same beneficial owners. Enter the two latest account revisions, a stable movement ID and the specific lot leaving the first broker.

```json
{
  "id": "move-four",
  "date": "2026-03-02",
  "fromAccount": "cedar",
  "toAccount": "alder",
  "fromRevision": 1,
  "toRevision": 1,
  "lotId": "original",
  "shares": 4,
  "price": {"currency": "USD", "amount": "50.00"}
}
```

Ten shares originally bought for $300 and worth $500 now become six shares at Cedar with $180 basis and four at Alder with $120 original basis. Both accounts retain the original acquisition date. The receipt’s `movement.destinationLotId` identifies the new lot at Alder, even if Alder already uses the source lot’s identifier. The accounts move together and an identical retry returns both original revisions. The household receives no cash or realized gain. Selling all four for $220 later recognizes a $100 gain, subject to the original holding period.

Provide a known, fully itemized source and destination or an observed empty destination. The transfer-date price marks the source lot, while unrelated securities keep their carrying values. Up to six decimal places of shares are supported. Allocate basis to the nearest cent, leaving residual basis and market value at the source. An unchanged unit price on a later transfer preserves previously apportioned cents. The example assumes the actual delivery of shares, without cash in lieu, fees, gifts, retirement rollovers or ownership changes.

After reconciling both custodians’ closing statements, `ops portfolio-performance` shows one `in-kind` flow for the transfer value. For the $200 move, the accounts record −$200 and +$200, and the household records $0 external flow. `ops investment-valuations` preserves each account’s earlier observations. Run `./planfi guide example brokerage-lot-transfer` for the complete transfer, observed closes and subsequent sale. [Portfolio Performance securities transfer](https://help.portfolio-performance.info/en/reference/transaction/transfer/) · [Broker transfer statements](https://www.law.cornell.edu/cfr/text/26/1.6045A-1)

### Include outstanding reimbursement claims

For a saved scenario, pass `"reimbursementClaims":{"date":"2026-02-28","claimIds":["trip"]}` to `ops forecast-with-accounts` or `ops saved-forecast-receipt`. Select the same close as linked Budget cash and any other accounts. The selected balances replace the plan's opening `reimbursementReceivable`. A standalone plan can supply that positive or zero USD amount directly. The projection holds it at face value until the user selects a new close. It contributes to total net worth. Cash, liquid net worth and retirement spending use the actual available assets. Thus $850 checking and $90 outstanding start at $940 total and $850 liquid, with zero growth assumed on the receivable. Use the claim register to inspect repayments/write-offs. New selections reflect actual changes. The source version binds the accepted claim and reviewed bank evidence, and saved receipts replay their original amounts.

[Run the two settlement cases](walkthroughs/reimbursement-claims.md)

## Split a workplace 401(k) statement into pre-tax and designated Roth money

Enter the employer plan once in `householdBenefits.accounts`. Keep `openingBalance` equal to the entire previous December 31 statement. Set `designatedRoth.openingBalance` to the included Roth portion, including zero if confirmed. The remainder is pre-tax. Both portions use the plan’s stated return. One named plan and sponsor stay visible in the inventory. To forecast from a saved 401(k), supply its observed `designatedRothBalance` as part of its total and identify the same account in the scenario. A missing breakdown prompts the caller to review the statement.

A living former employee turning 75 in 2026 has $24,600 at the previous December close. The Uniform Lifetime Table factor is 24.6. With an entirely pre-tax balance, the RMD is $1,000. Splitting the statement evenly lowers it to $500; the year closes with $11,800 pre-tax and $12,300 designated Roth. A wholly designated Roth balance has $0 owner lifetime RMD. Next year’s calculation uses the preceding pre-tax close. These examples use the standard lifetime table and assume no further contributions or investment returns.

For payroll events, `employee` means the pre-tax election, and `rothEmployee` means the after-tax election. Their sum is subject to the participant’s shared regular deferral limit. Both count toward applicable sponsor additions. `employer` posts to pre-tax money. Supply payroll cash and other ordinary income after reflecting any applicable pre-tax exclusions, and include Roth deferrals in the supplied taxable wage base. These named payroll events do not recalculate a W-2. Employer Roth elections and catch-up deferrals are outside this model.

For a qualified age-based payout put `rothWithdrawal` on the dated event and provide `designatedRoth.firstContributionYear` for this workplace account. The participant must be at least 59½ on the month-end payment and satisfy five taxable years from that first contribution. For example, a 2021 start qualifies in 2026, while a 2022 start qualifies in 2027. A still-employed participant also needs the plan’s in-service permission. A qualified Roth payout goes to cash without ordinary tax or additional tax, and does not satisfy a pre-tax RMD. For a payout before qualification or after the participant’s death, use the documented [cash payout election](#forecast-a-designated-roth-cash-payout). Existing state elections for fully pre-tax private accounts require a separate eligible account.

The monthly account’s `balance` and `employee` include both components. Its `designatedRoth` breakdown gives Roth balance, pre-tax balance, Roth employee contribution and qualified Roth withdrawal. Run `./planfi guide example workplace-roth` to compare the three statement mixes and replay a checked receipt. For a progressive federal tax example run `planfi --json ops forecast examples/workplace-roth-tax.json`. [IRS RMD FAQs](https://www.irs.gov/retirement-plans/retirement-plan-and-ira-required-minimum-distributions-faqs) · [IRS designated Roth accounts](https://www.irs.gov/retirement-plans/plan-participant-employee/retirement-topics-designated-roth-account)

### Forecast a designated Roth cash payout

Ask the administrator for the designated Roth balance, unrecovered after-tax basis, first year of participation in this plan, and records of in-plan Roth rollovers. The tax clock starts January 1 of that first tax year. Confirm the date and the plan provision that permits the distribution. A plan permitting a hardship payment can still require the household to pay income tax and the early-distribution tax. For a payment on disability, confirm that the participant meets the federal disability standard. [IRS designated Roth account FAQs](https://www.irs.gov/retirement-plans/retirement-plans-faqs-on-designated-roth-accounts) · [Treasury regulation on designated Roth distributions](https://www.law.cornell.edu/cfr/text/26/1.402A-1)

For a participant, enter the plan’s Roth balance and basis in `designatedRoth.openingBalance` and `openingBasis`, its clock in `firstContributionYear`, and its rollover history in `inPlanRollovers`. Use an empty list when records establish there are no applicable rollovers. On the dated event, set `rothCashPayout.amount` to the gross distribution and `planAccess` to the applicable provision. Cash from a nonqualified distribution is allocated proportionally between basis and earnings. An account with documented losses can have basis greater than its market value. A distribution from that account cannot generate taxable earnings merely because its value fell.

If the household uses a saved 401(k) statement, `designatedRothBalance` records the Roth market value included in the total. When the administrator also reports remaining basis at that close, supply `designatedRothBasis`. This overrides the scenario’s `openingBasis` at the matched date, including when losses have reduced the balance below basis. An omitted statement basis leaves a separately documented scenario basis in effect.

The five-year period and a qualifying event must both be met for earnings to be tax-free. For a living owner, either reaching age 59½ or being disabled under the federal standard can qualify. Enter the date disability began and, if it ended, the first date the participant no longer met the standard. A qualifying separation from this employer in or after the calendar year the participant turns 55 can exempt taxable earnings from the additional tax even when the payout is nonqualified. For an eligible public safety employee or private-sector firefighter, use the plan’s evidence of the occupation and qualifying service at separation for the earlier age-50 or 25-years-of-service test. [IRS early-distribution exceptions](https://www.irs.gov/retirement-plans/plan-participant-employee/retirement-topics-exceptions-to-tax-on-early-distributions)

For other documented exceptions and payments made directly to the IRS, use the [workplace Roth payout exceptions guide](workplace-roth-payout-exceptions.md).

For an in-plan Roth rollover, obtain the remaining taxable and nontaxable principal by original rollover year. Each rollover has its own five-tax-year recapture period. Part of the returned basis that was taxed at conversion can incur the 10% additional tax within that period, even though it is excluded from current ordinary income. Identify whether the payment comes from the pooled Roth account or a separately maintained rollover account. Pooled payments use non-rollover basis first. A separate rollover account uses rollover basis first. PlanFi uses the earliest remaining rollover year and its previously taxable principal first. [IRS Notice 2010-84, Q&As 11–13](https://www.irs.gov/irb/2010-51_IRB#NOT-2010-84)

For example, a former employee age 45 has $10,000 in the designated Roth account, including $8,000 of basis. A $1,000 January payment returns $800 of basis and recognizes $200 of earnings. At the example’s 12% ordinary rate, the earnings add $24 to federal income tax. With no exception the 10% additional tax is $20, leaving **$956 of modeled proceeds after final federal taxes**. The remaining account value is $9,000 with $7,200 of basis. With no contributions or investment returns, another $1,000 in February again returns $800 of basis. The plan administrator’s payment and the tax return can show different numbers. For example, mandatory 20% withholding on the $200 taxable portion of an eligible rollover distribution paid to the participant would leave $960 on payment day. [IRS withholding on retirement distributions](https://www.irs.gov/taxtopics/tc413) · [IRS Form 5329 instructions](https://www.irs.gov/instructions/i5329)

**Beneficiary payments.** Ask the administrator for the participant’s identity and birth date, date of death, Roth clock and basis, the recipient’s legal classification, the plan’s beneficiary payout terms, and the balance assigned to this recipient. Represent the inherited asset separately. Put the recipient in the account’s `ownerId` and the original participant in `designatedRoth.beneficiary`. Enter the recipient’s first $1,000 payment with `planAccess: "beneficiary"`. With the same $10,000 and $8,000 basis before the five-year clock runs, $200 of earnings produces $24 ordinary tax and $0 additional tax. The beneficiary has **$976 of modeled proceeds after final federal taxes**. Once the clock is met, a death distribution is fully qualified. The original participant’s clock continues across the death.

An all-Roth participant who dies in December 2025 can leave a separate inherited account to an individual beneficiary subject to the ten-year rule. The final deadline is December 31, 2035. With the plan’s five-year rule for an estate in the same circumstances, the deadline is December 31, 2030. These are beneficiary deadlines and have no effect on a living owner’s pre-tax RMD. Confirm the beneficiary classification and the plan terms before choosing an election. [IRS beneficiary distribution rules](https://www.irs.gov/retirement-plans/plan-participant-employee/retirement-topics-beneficiary)

Confirm whether the **entire original plan** was designated Roth. Receiving only its Roth portion does not establish this. A mixed plan, a surviving spouse and an estate can each have different deadlines or annual minimums. The [inherited workplace Roth guide](inherited-workplace-roth.md) lists the administrator’s records needed for each case, the eligible elections, and how voluntary payments reduce a beneficiary’s annual minimum.

**An inheritance that arrives during the forecast.** Begin with zero in the recipient’s inherited account. A $10,000 Roth interest with $8,000 of documented basis transferred on June 15 is an asset of the recipient in June. Their January–May net worth excludes it. June cash and taxable income stay at $0. A $1,000 July distribution on the example’s unseasoned plan clock returns $800 of basis and recognizes $200 of earnings. At 12% ordinary tax, the recipient has $976 of cash and $9,000 remains in the plan.

Use the [inherited Roth receipt example](walkthroughs/inherited-roth-receipt.md) to run that timeline, a successor with a documented 2031 final deadline, and a trust with a $250 administrator-required payment. The trust’s $50 of earnings incurs $6 of assumed federal tax, leaving $244 in the trust’s cash. The original beneficiary’s death does not reset the successor’s deadline. Get the transferred balance, basis, original participation year, tax recipient and remaining administrator-confirmed requirements from the plan. See the [inherited workplace Roth guide](inherited-workplace-roth.md) for the account and schedule fields.

```sh
./planfi guide example inherited-roth-receipt
./planfi --db receipt-example.sqlite --json ops forecast examples/inherited-roth-receipt.json
./planfi --db receipt-example.sqlite --json invest forecast examples/inherited-roth-receipt.json
```

The CLI walkthrough compares the participant with a beneficiary and verifies subsequent payments. Its $500 February participant payout produces $478 after federal taxes. The JSON request instead repeats January’s $1,000 payout and requests 12 months. The typed operation returns dollar strings, and the Invest report exposes the same cash flows as numeric monthly values. Pass the bare plan to Invest for calendar-year summaries.

```sh
./planfi guide example workplace-roth-payouts
./planfi --db workplace-example.sqlite --json ops forecast examples/workplace-roth-payouts.json
./planfi --db workplace-example.sqlite --json invest forecast examples/workplace-roth-payouts.json
jq '.plan' examples/workplace-roth-payouts.json | ./planfi --db workplace-example.sqlite --json invest forecast -
```

### How much retirement spending keeps my cash reserve intact?

Run a saved scenario at several annual spending levels with `ops compare-retirement-spending`. Choose a cash floor and a horizon in months. You can add your reconciled Budget spending as another alternative. Every alternative uses the same household assumptions. Inspect the first reserve breach and unpaid spending alongside the ending balance. A payment late in the forecast can restore cash after an earlier shortfall. [Worked example and typed request](operations.md#compare-retirement-spending)

### How much additional life insurance would fund the survivor's plan?

Run `planfi --json invest calculate insurance-needs examples/survivor-payoffs.json`. For each insured person, set `insuranceNeeds.earners[i].debtPayoffs` to the exact, unique names of outstanding nonmortgage balances in `debts` that the family wants to discharge on that person's death. The output includes the selected balances and their total alongside mortgage, education and final expenses. A debt can feature in separate estimates for different insured people. Confirm legal responsibility and coverage needs for your own household. [FTC guidance](https://consumer.ftc.gov/articles/debts-and-deceased-relatives)

Omitting `insuranceNeeds.liquidAssets` uses opening cash plus stocks. Set it to an explicit USD amount of `"0.00"` to protect all savings. The calculator shares the selected household resources between earners in proportion to their salaries, or equally when total salary is zero. Each earner's estimate uses the profile at the same position in the plan.

For $800,000 of income replacement, $250,000 of mortgage payoff, $50,000 of education and a selected $25,000 joint car payoff, subtract $100,000 of existing coverage and $20,000 of savings to get $1,005,000 in additional life insurance. Excluding the car gives $980,000. Protecting the savings as well gives $1,000,000. Run `./planfi guide example survivor-payoffs` to check the five elections. [Worked household](../examples/survivor-payoffs.json)

### Include private mortgage insurance in a home payment

For a new, non-high-risk US conventional fixed-rate mortgage on a single-family principal residence covered by the Homeowners Protection Act, set `realEstate[].mortgage.privateMortgageInsurance`. The coverage value `us_hpa_standard_fixed_at_origination` confirms that the loan starts current at origination and the entered principal, rate and term are the original terms. Enter the original value (usually the lower of purchase price or appraisal) and the lender's quoted monthly borrower-paid premium as USD amounts. Leave the policy out when there is no coverage. Enter the expense once, excluding the same premium from separately entered expenses or escrow bills. FHA/VA, lender-paid insurance, modified or seasoned loans with unknown original amortization, and refinancing within this election require different terms. Do not select this coverage for them.

The forecast reports each property's payment number, funded principal and interest, extra principal, premium billed and paid, unpaid premium, actual principal and original scheduled principal. Each original installment and interest posting rounds to cents. The existing actual mortgage projection retains its amortization precision internally. Premiums use available income, budgeted retirement spending or cash before extra principal. Past-due insurance is a household liability included in mortgage arrears, separate from outstanding principal and escrow. Amounts paid toward older premiums can be included in this month's premium paid.

The first 80% payment marks when actual or originally scheduled principal reaches 80% of original value. For borrower-requested cancellation under this rule, the borrower must request it in writing, have a good payment history and be current. The servicer can also require evidence that the property value has held up and certification that there are no subordinate liens. The forecast reports the balance threshold and uses the servicer’s confirmation for the other requirements. Enter `firstUnbilledAfterApproval` only for the servicer-confirmed first payment without a premium. An extra principal payment qualifying at the end of a month can affect the next bill. Without confirmation, the forecast bills until the originally scheduled 78% installment, or the first payment after the contractual midpoint, whichever comes first while current. After crossing 80%, a past-due loan or premium is labeled `threshold_met_payments_past_due`. At automatic termination, billing continues until the loan and prior premiums become current. Later appreciation does not change these dates. [CFPB guidance](https://www.consumerfinance.gov/ask-cfpb/when-can-i-remove-private-mortgage-insurance-pmi-from-my-loan-en-202/) · [12 USC 4902](https://www.law.cornell.edu/uscode/text/12/4902)

Run `./planfi guide example mortgage-insurance`. For an $81,000 loan, ten-year term, 6% rate and $81 quote on a $100,000 home, $10,000 cash falls to $9,019.73 after $899.27 principal and interest and the premium. Without the quote it would close at $9,100.73. Request eligibility occurs at payment three, or payment two with $500 extra principal. With no approved cancellation, premium five is the last bill in either scenario. A confirmed first unbilled payment three after paying extra leaves two $81 premiums.

### Did the household beat its benchmark?

Add a named USD benchmark to `ops portfolio-performance` or `Household.PortfolioPerformance`. Supply the source, return basis and index levels at the exact opening and ending statement closes. This compares the household’s **cumulative time-weighted return** with the index over the same dates. Select a benchmark aligned with the assets, currency and investment policy under review. The caller supplies the observations and their treatment of reinvested income.

With ten shares bought at 15, a fee of 3 and a closing price of 15.05, the household’s return is −1.634%. The reference price moved from 15.21 to 15.05 (−1.052%). The portfolio lagged the price series by 0.582 percentage points. A zero fee changes the difference to +1.385 points. A price series omits dividends and interest, so use the labeled price comparison as context. A reinvested total-return series can support active return. Run `./planfi guide example portfolio-benchmark` to reproduce the two fee elections and an independently derived deposit-timing control. [Request fields](operations.md#portfolio-benchmark) · [Portfolio Performance worked prices](https://help.portfolio-performance.info/en/how-to/benchmarking/)

### How much spending would go unpaid if losses clustered?

Use `ops assess-spending-paths` to test a withdrawal schedule against explicit return paths. With $200 invested and $90 due at each of two month ends, a 20% loss followed by a 25% gain leaves $2.50 unpaid. Reversing those returns funds both withdrawals and leaves $38. Adding two consecutive losses and two consecutive gains still funds half the supplied paths, but raises the worst unpaid spending to $34. The result shows both the fraction funded and the dollar size of a shortfall. [Request and worked example](operations.md#assess-spending-paths)

### Can I move unused 529 funds to the beneficiary’s Roth IRA today?

Run `invest calculate account-529-optimization` with `mode: "rollover"`. The first slot in `perYearRollover` is the proposed transfer **now**, and later slots are annual anniversaries. Supply `accountOpenedOn` and `firstTransferDate` together to check the exact 15-year anniversary, or supply `accountOpenYears` as the account age on the proposed first transfer date. With neither date nor an age, the calculator uses its existing assumption of 15 years. For a February 29 opening its annual comparison uses March 1 in years without that day.

Read `availableNow` for the amount transferable in the first slot. `lastTransferYear` counts the last modeled transfer from slot one. `yearsToExhaust` is zero if the schedule cannot exhaust the eligible balance within the requested window. `eligibleNow` describes the account-age gate alone. A mature account can still have zero room. A July 1, 2011 account has no transfer on June 30, 2026, then can transfer up to $7,500 on the next modeled annual date under the example’s assumptions. Starting the schedule on July 1, 2026 instead allows $7,500 immediately. If the same beneficiary already used $34,500 of the $35,000 lifetime limit, only $500 is available.

Enter `priorLifetimeRollovers` across all of this beneficiary’s 529 accounts. `priorRolloversThisYear` is the portion of that amount transferred earlier this year. Supply other current-year traditional and Roth IRA contributions in `beneficiaryTraditionalContributionsThisYear` and `beneficiaryRothContributionsThisYear`, excluding the 529 transfers already reported. Use `beneficiaryAge` for the age reached by year end (default 25). Compensation and the applicable IRA limit constrain transfers. The projection holds the tax edition and compensation fixed, applies the age-50 catch-up when applicable, and assumes zero competing contributions in later years.

`recentContributions5yr` and `recentContributionEarnings5yr` remove the contributions and their attributable gain or loss in the five-year exclusion window. The schedule draws only from the balance currently seasoned; it does not infer when newer money will age in. Use provider records to confirm eligibility and the direct transfer into the same beneficiary’s Roth IRA. Use the tax year containing the proposed transfer. A prior-year designation before the IRA contribution deadline, state recapture, beneficiary changes and actual distributions require separate review. Run `./planfi guide example 529-rollover-window` with a build accepting the date fields. [26 USC §529(c)(3)(E)](https://uscode.house.gov/us/usc/119-124/t26/s529/) · [Vanguard’s 2026 conditions](https://investor.vanguard.com/investor-resources-education/education-college-savings/529-roth-rollover)

To project single-account 529 education funding, basis, and earnings together with a side-by-side 2026 comparison of a SECURE 2.0 Roth IRA transfer versus a full non-qualified cash withdrawal, use the typed `ops compare-529-funding` command (`planning.Compare529Funding`). It shares the exact 15-year anniversary and annual/lifetime room arithmetic above, requires explicit provider-confirmed `seasonedBalance` (never inferring seasoning from schedule years or basis), reports structured `issues[]` and `exclusions[]` (`state_tax_recapture`, `state_penalty`, `niit`, `additional_tax_exception`, `beneficiary_change`), and preserves the economic funding ledger for decision years outside `2026` while declining federal disposition estimates. [Typed operation contract and example](operations.md#compare-529-college-funding-secure-20-roth-rollover-and-liquidation)

### Screen saved taxable lots for unrealized losses and recent purchases

Run `planfi --json --db HOUSEHOLD ops screen-tax-loss-harvesting` with `{"asOf":"2026-12-01"}` (or `Household.ScreenTaxLossHarvesting` in Go) to review open tracked US-equity lots across active taxable brokerages without writing to storage. Each candidate models an independent hypothetical full sale of one lot with zero sale fees, valued at the normalized symbol's saved quote whose UTC date equals `asOf`. Shares multiply by the full decimal unit price and round once per lot to the nearest cent (half cents up) before subtracting recorded basis. Holding character follows the calendar-year-plus-one-day rule and the existing eligible inherited section 1014 convention (`long` immediately).

For each losing lot, the screen inspects saved exact-symbol purchases across household accounts in the inclusive 30-day lookback window `[asOf - 30 days, asOf]`, including retained buy and DRIP receipts from sold lots or later-archived accounts, ordinary open lots, and dated statement-only purchase dates. Sells, interest, cash-only dividends, inheritance, splits and in-kind transfers do not create purchases. A lot's own acquisition (including a fully transferred lot traced through its transfer origin ID) is excluded as self, while distinct same-day buys remain flagged; partial transfers and ambiguous same-day date-only statements emit `ambiguous_acquisition` under `purchases`. For unambiguously same single-owner accounts (case-insensitive), taxable brokerage purchases carry `taxable_deferral` and traditional or Roth IRA acquisitions carry `ira_permanent_disallowance`; other account kinds, different or joint owners, and ambiguous evidence carry `review_required`.

An empty `conflicts` array never certifies tax clearance: `purchaseCoverage` is `"saved_same_symbol_only"`, excluding outside accounts, missing date lists, options, other substantially identical tickers and future purchases through `forwardWindowThrough`. Always check `valuationStatus` before displaying `grossLoss`. Run `./planfi guide example tax-loss-harvesting-screen` for a temporary-household walkthrough. [26 USC §1091](https://uscode.house.gov/us/usc/119-118/t26/s1091/) · [IRS Rev. Rul. 2008-5](https://www.irs.gov/pub/irs-drop/rr-08-05.pdf) · [26 USC §1223(9)](https://uscode.house.gov/us/usc/119-118/t26/s1223/) · [IRS Pub. 550](https://www.irs.gov/publications/p550)
