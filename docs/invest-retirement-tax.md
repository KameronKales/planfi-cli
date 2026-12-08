# PlanFi Invest: Retirement Distributions, Social Security, Healthcare and Tax

Back to [PlanFi Invest](invest.md) (`planfi guide invest`).

## Retirement spending and required distributions

The spending strategy sets the household’s consumption target. It uses the selected withdrawal policy and portfolio balance. Turning 73 does not turn a required minimum distribution (RMD) into an additional living expense. For example, a retired household electing a fixed $20,000 annual withdrawal spends $20,000 over a flat year when its portfolio can fund that amount.

Use `planfi invest calculate rmd-projection` to project required distributions and estimated federal tax for an owner’s traditional retirement balance. For a first-year estimate, enter the eligible prior December 31 balance. At age 73, a $265,000 eligible balance divided by 26.5 produces a $10,000 RMD under the Uniform Lifetime Table. A separate taxable brokerage balance is outside that calculation. To post those transfers and taxes to a household forecast, supply the separate traditional IRA accounts described below. [IRS Publication 590-B](https://www.irs.gov/publications/p590b)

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

## Project an inherited IRA minimum

For the ten-year inherited-IRA specialist, enter `balance` as the prior December 31 close and `beneficiaryAge` in the first distribution year. The model calculates the minimum before applying the current return, then pays the selected strategy at year end. For an age-55 beneficiary using Table I, $316,000 ÷ 31.6 gives $10,000 whether the year gains or loses 10%. In each strategy schedule, `priorDecemberBalance` is the valuation basis, `beginningBalance` is available after growth, `withdrawal` is actually paid and `unmetRmd` is any unfunded minimum. Year ten distributes the remaining assets. [IRS Publication 590-B](https://www.irs.gov/publications/p590b)

## Enter the total Social Security survivor entitlement

On an `earner_death` event, put `ssSurvivorElection` in `parameters` with the surviving `earnerIndex`, their full `monthlyEntitlement` as USD, and their elected `startAge`. Payments start after both the death and elected age, stop at recipient death and retain the higher of their own benefit and the entered entitlement. Enter a zero entitlement for an explicit no-payment case. The legacy `ssSurvivorAnnualBenefit` is an annual supplement; choose one representation. Decision comparisons flag an unspecified election for a multi-earner Social Security scenario with a death. Eligibility and the statement amount are household inputs. [SSA survivor payments](https://www.ssa.gov/survivor/amount)

## Compare married Social Security claiming dates

Use `planfi --json ops compare-social-security-claiming` or `planning.CompareSocialSecurityClaiming` to evaluate married-couple claiming pairs (ages 62–70) under U.S. Title II rules as reviewed December 6, 2026: separate retirement and survivor full retirement ages by cohort (including January 1 births and transitional cohorts), early retirement reductions (`5/9` of 1% per month for the first 36 months, then `5/12` of 1%), delayed retirement credits (`2/3` of 1% per month through age 70 with following-January effective timing before 70), deemed-filing spousal excess reductions (`25/36` of 1% then `5/12` of 1%) with dual-entitlement DRC offset, immediate survivor step-up at or above survivor FRA with RIB-LIM (`max(reduced worker award, 82.5% × PIA)`) and 100% DRC carry-through, and per-component SSA rounding (dime-down entitlement rates, separate final dollar-down payments with the sub-dollar exception).

When all requested pairs are supported, copy `forecastInputs.earners`, `forecastInputs.socialSecurity` and `forecastInputs.lifeEvents` (including `ssSurvivorElection`) into a Plan and verify with `ops validate-forecast` and `ops forecast`. Elections outside this two-insured-worker slice — such as pre-January 2, 1954 births, `$0.00` own PIA, death before both claims, a survivor younger than survivor FRA at first death, earnings-test withholding, historical pre-2024 WEP/GPO months, or survivor switching — return `status: "unsupported"` with structured `reasons[]` rather than a winner. WEP and GPO were repealed for benefits payable from January 2024 under the Social Security Fairness Act. [Operations contract and replay example](operations-forecasts.md#compare-married-social-security-claiming-dates) · [SSA benefit rounding](https://secure.ssa.gov/poms.nsf/lnx/0300601020)

> **Legacy internal routine:** `invest routine social-security-optimizer.optimizeClaiming` evaluates simplified single-earner claiming schedules and hardcodes unreduced FRA survivor values without modeling claiming-age pairs, deemed-filing start timing, spousal early reductions, delayed retirement credit carry-through, RIB-LIM, or longevity pairs. Use `ops compare-social-security-claiming` for married-couple claiming comparisons.

## Compare annual RMDs with and without charitable distributions

Use `planfi --json ops compare-rmd-schedule`, `planning.CompareRMDSchedule` (inline), or `(*planning.Household).CompareRMDSchedule` (saved household `--db`) to compare multi-year baseline required minimum distributions against dated Qualified Charitable Distributions (QCDs) without authoring a full monthly Invest plan. The operation models one living original owner across fully pretax `traditional_ira` and former-employer `workplace_pretax` accounts under IRS Pub. 590-B Uniform Lifetime Table III and Joint and Last Survivor Table II (selected when an account's `soleSpouseBirthDate` is more than 10 years younger on attained ages in the distribution year).

When reading from a saved household (`scenarioId` and/or `accountIds`), PlanFi enforces three statutory boundaries:

1. **Exact prior-December-31 valuation (`26 CFR 1.401(a)(9)-5(b)`):** Saved `accountIds` (`traditional-ira`, `401k`, `403b`, or `457b`) require a retained statement observation with `asOf == (firstCalendarYear-1)-12-31` and a known balance (selecting the latest revision on that date even when newer statements exist, and never silently falling back to an earlier or later statement date).
2. **Designated Roth exemption (`SECURE 2.0 §325`, `IRC §402A(d)(5)`):** Saved `401k` statements and `householdBenefits` `401k` accounts subtract `designatedRothBalance` / `designatedRoth.openingBalance` from the total plan balance so lifetime RMDs apply only to the pretax portion (a 100% Roth 401(k) evaluates cleanly as a known `$0.00` pretax balance).
3. **Exact birth date for age 70½ (`IRC §408(d)(8)(B)(ii)`):** When `ownerBirthDate` is omitted with `scenarioId`, PlanFi resolves an exact `YYYY-MM-DD` owner birth date from `householdBenefits.accounts`, saved `qualifiedCharitableDistributions`, or an unambiguous `seniorDeductions.taxpayerBirthDates` entry—and never fabricates a month/day from `birthYear` alone. Stored scenario elections outside this comparison (`openingNondeductibleBasis > 0`, `deferFirstRmd: true`, current-employer `stillWorkingDeferral: true`, sole-spouse `beneficiary.throughYear` ending mid-horizon, or an in-horizon non-2026 saved QCD) return `status: "unsupported"` at `/scenarioId`.

RMD start ages follow PlanFi's bundled SECURE 2.0 convention: age 73 for owners born in 1951–1959 (aligned with Treasury's proposed regulation clarifying the 1959 cohort) and age 75 for owners born in 1960 or later, with older cohorts already active from 2026. QCD eligibility requires an exact transfer date on or after age 70½ (using month-end clamping when the target month has fewer days), a `traditional_ira` source account, and `qualification: "direct_eligible_charity_no_offset"`. The bundled QCD statutory cap covers tax year 2026 only (`$111,000.00` per owner across all IRAs under IRS Notice 2025-67). Valid in-horizon gifts after 2026 and declared `specialCircumstances` (such as `first_year_april_deferral`, `inherited_account`, `still_working_deferral`, `mixed_ira_basis`, or `cross_account_rmd_funding`) return `status: "unsupported"` with empty `rows`, omitted `totals`, and structured `unsupportedElections[]`.

Each account funds its own RMD at year end after processing dated charitable transfers in date order; annual net return (`annualReturnBps`) is credited once on the residual balance after distributions. The operation compares pre-tax distributions and balances only—use `ops forecast` with `householdRmd` when you also need monthly cash flow, federal income tax brackets, MAGI, or senior deductions. The legacy `invest calculate rmd-projection` specialist remains unchanged for single-account untyped projections without QCDs. [Operations contract and runnable sample](operations-forecasts.md#compare-annual-rmds-with-and-without-charitable-distributions) · [IRS Pub. 590-B](https://www.irs.gov/publications/p590b) · [IRS Notice 2025-67](https://www.irs.gov/pub/irs-drop/n-25-67.pdf)

## Include senior deductions in household IRA tax

In `householdRmd.seniorDeductions`, enter `taxpayerBirthDates` for everyone filing the return (one for single, two for married filing jointly). Use ISO dates such as `1953-06-15`. Enter each filer once regardless of how many IRAs they own. This assumes eligible filers with valid SSNs who use the standard deduction. For MAGI that differs from ordinary income before distributions, enter `otherMagi` as a USD amount. An annual override can replace this object, including when filing status changes. Each projection year otherwise inherits the household inputs.

For 2026 a qualifying single filer age 65 or older gets an additional $2,050 standard deduction, or $1,650 per eligible married filer. Someone born January 1 qualifies in the preceding year. For tax years 2025–2028 each eligible filer also gets up to $6,000. That amount declines by 6% of MAGI over $75,000 single or $150,000 joint per eligible person. Each distribution increases both ordinary income and MAGI. In 2029 only the additional age-based standard deduction continues under these rules. The forecast holds ordinary brackets and standard deduction amounts at 2026 values.

For a single 73-year-old with $60,000 other ordinary income, a $10,000 taxable IRA payment adds $1,200 federal tax under `age_aware_2026` or $1,550 under the default `base_only_2026`. Read `rmd.taxTreatment` in forecast rows and receipts. Replay archived receipts with the rules edition that produced them. [IRS 2026 standard deduction](https://www.irs.gov/pub/irs-drop/rp-25-32.pdf) · [IRS senior deduction](https://www.irs.gov/newsroom/one-big-beautiful-bill-provisions-individuals-and-workers)

## Check the 2026 federal Marketplace credit before retirement

The 2026 edition uses the 2025 regional poverty guideline and the enacted federal contribution table. The example assumes full-year eligibility and enrollment in the modeled benchmark silver plan. State subsidies, Medicaid and special eligibility exceptions are excluded. Later projection rows hold this rule edition fixed. Set assumeSubsidyExtension to true only for the hypothetical enhanced schedule. For a single Californian aged 60, $62,600 equals four times $15,650. The annual benchmark premium is $14,655.60 and the contribution is $62,600 × 9.96% = $6,234.96. The federal credit is $8,420.64; another dollar of income eliminates it. For new integrations and authoritative cent-exact ACA vs. COBRA bridge comparisons (including MAGI cliff sensitivity, pre-reconciliation cash sufficiency, and split-age couple transitions), use the typed `ops compare-healthcare-bridge` operation (`planning.CompareHealthcareBridge`); run `planfi invest fields healthcare-calculator` only for the legacy calculator contract.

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

### Compare pre-65 ACA Marketplace vs. COBRA-first healthcare bridges

Use `planfi --json ops compare-healthcare-bridge examples/compare-healthcare-bridge.json` (or `planning.CompareHealthcareBridge` / `h.CompareHealthcareBridge`) to compare ACA Marketplace immediate enrollment against an optional COBRA-first bridge to Medicare, check monthly pre-reconciliation cash sufficiency, and measure the combined marginal effective tax rate (federal ordinary tax plus ACA subsidy phase-out surtax and 400% FPL cliff) across incremental ordinary-income deltas. Calendar year `2026` uses enacted 2025 HHS FPL guidelines and IRS Rev. Proc. 2025-25 applicable percentages (`ruleBasis: "enacted_2026"`); bridges extending into `2027+` require an explicit `futureRulesPolicy: "freeze_2026"` election rather than silently extrapolating statutory schedules. [Request contract, saved scenarios and worked example](operations-forecasts.md#compare-pre-65-healthcare-bridges-and-aca-magi-sensitivity)

## Size a conversion at a Medicare income threshold

The 2026 Medicare estimate uses 2024 MAGI and assumes twelve months of both Part B and Part D for one single filer or two joint filers. Reported surcharges exclude standard and plan-specific premiums. Headroom is the additional income possible before the surcharge rises. At $109,000 a single filer has zero headroom. At $109,001 the extra monthly cost is $81.20 for Part B and $14.50 for Part D, or $1,148.40 per year. Run `planfi invest fields irmaa-tiers` for the input contract.

## Compare Medicare premiums with and without a Roth conversion

On the development build, run `planfi --json ops forecast examples/medicare-premium-lookback.json`. The example starts in 2026 with $10,000 cash. Juniper has Parts B and D, and Oak has neither. Juniper's single 2024 return reports $109,001 MAGI. The published 2026 adjustments are $81.20 a month for Part B and $14.50 for Part D, or $1,148.40 for the year. At exactly $109,000 both adjustments are zero. The 2025 return is below the published 2027 threshold of $112,000, so the 2027 estimate is zero.

Within `householdRmd.medicareSurcharges`, enter each beneficiary’s inclusive `partB` and `partD` coverage months and the actual return MAGI and filing status in `historicalIncome` when the income year precedes the projection. Use an empty `accounts` array if the household only needs this filing-unit premium forecast. In modeled years the engine uses gross other ordinary income and taxable IRA distributions, Roth conversions and workplace/HSA payments. With the Social Security tax election, taxable benefits and its tax-exempt interest enter MAGI automatically. Put remaining MAGI components in `additionalIncome` for their income year. Include each component once. Coverage applies only to the named people and parts.

The example converts $1 of pretax money in 2026 and pays $0.22 federal income tax. The 2026 return’s $112,001 MAGI determines the 2028 premium. The bundled tables cover 2026 and 2027. Forecasting coverage after 2027 requires `futureTable: "freeze_2027"`. With that assumption, the conversion costs an additional $1,189.20 in 2028. Remove `conversions` to compare ending cash of $8,851.60 with $7,662.18. Both plans use the same expenses and enrollment.

In Go, read `MonthBalance.MedicarePremiums`. Each beneficiary row identifies the income year, filing status, MAGI, premium year, table edition, enrolled months and separate adjustments. Cash pays each bill after modeled spending and income-tax settlement. An unpaid premium appears in household debt and carries into the next month. Annual Invest reports sum monthly adjustments and show the December outstanding balance. Keep base premiums and drug-plan charges in ordinary healthcare spending. Exclude any income-related adjustment already entered as spending. The projection supports single and married-filing-jointly returns in one filing unit. SSA life-changing-event redeterminations, exceptional older returns, late-enrollment penalties and future published tables require separate review. [CMS 2026 premium tables](https://www.cms.gov/newsroom/fact-sheets/2026-medicare-parts-b-premiums-deductibles) · [CMS 2027 premium tables](https://www.cms.gov/newsroom/fact-sheets/2027-medicare-parts-b-premiums-deductibles) · [SSA income-year selection](https://secure.ssa.gov/poms.nsf/lnx/0601101010)

## Compare a move between Massachusetts and Florida

On a development CLI, run `planfi --json ops forecast examples/workplace-state-move.json`. An employee leaves a private Massachusetts employer, retires, and establishes Florida domicile on July 1, 2026. The former plan pays $2,000 on June 30 and $18,000 on August 31. Massachusetts taxes the June payout at 5%, or $100. Florida levies no individual income tax on the August payout. The forecast charges the state liability from the payout once and reports federal tax separately. With $250 opening cash and a 22% assumed federal rate, December cash is $15,750. Remove the move and cash becomes $14,850. Set the opening state to FL and omit the move and cash becomes $15,850. All three paths pay $4,400 federal tax.

Opt in under `householdBenefits.stateTax`. Identify the opening domicile, optional effective move date and destination, and the private, fully pretax 401(k) account IDs belonging to the household members who share that domicile. The `zero_basis_exemptions_used_below_surtax` election confirms that state basis is zero, the household’s other income absorbs all MA exemptions and deductions, and the total stays within the 5% income band. Use a one-year 2026 projection. In Go, `MonthBalance.WorkplaceStateTax` gives each period’s resident distributions, taxable amounts and liability by state. Each payment records the account and month-end date. A move on the last day of a month takes effect before that month’s payout. Do not enter the same payouts in another state-tax cash model.

The estimate covers incremental 2026 state tax on the selected private qualified plan distributions. Enter actual domicile changes for all selected people. Government or military pensions, IRA or Roth distributions, after-tax contributions, credits, the Massachusetts surtax, another state and a full part-year tax return need separate treatment. [Massachusetts pensions and residency at distribution](https://www.mass.gov/info-details/tax-treatment-of-pensions) · [Massachusetts 2026 tax rates](https://www.mass.gov/info-details/tax-rates) · [Federal nonresident pension rule](https://uscode.house.gov/us/usc/t4/s114/) · [Florida individual income tax](https://floridarevenue.com/faq/Pages/FAQDetails.aspx?FAQID=1466)

## Send part of an IRA withdrawal directly to charity

The development forecast accepts dated qualified charitable distributions under `householdRmd.qualifiedCharitableDistributions`. Run `planfi --json ops forecast examples/qualified-charitable-distribution.json`. In Go, populate `HouseholdRMD.QualifiedCharitableDistributions` and read `MonthBalance.RMD.QualifiedCharitablePayments`. Each payment identifies the traditional IRA, owner, birth date, recipient, payment date, amount and unique ID. The `direct_eligible_charity_no_offset` election confirms a direct trustee transfer to an eligible organization, with no reduction for unused post-age-70½ deductible IRA contributions. The owner must be at least 70½ on the payment date. This edition supports 2026, up to $111,000 requested across the owner's IRAs, and fully pretax personally owned traditional IRAs. Transfers involving mixed basis, inherited accounts, an ongoing SEP or SIMPLE IRA, split-interest gifts and deductible-contribution offsets require separate treatment. Excluded gifts receive no additional charitable deduction.

A $265,000 prior December balance at age 73 produces a $10,000 RMD. The January 1 $4,000 payment reaches charity before the model pays the household's scheduled RMD that day. The remaining $6,000 reaches the household, and federal tax is $4,174 on $61,000 of modeled MAGI. Year-end cash is $11,826 and the IRA closes at $255,000. Removing the gift yields $4,654 of tax and $15,346 of cash. Moving the gift to January 2 sends another $4,000 from the IRA after the full RMD was paid. Both gift variants exclude the direct transfer from household spending and taxable income. The charitable-giving specialist can estimate a strategy independently. Its estimates do not schedule payments.

Read `paidToCharity`, `appliedToRmd`, `beyondRmd` and `unfunded` to reconcile each payment. Gifts credit the oldest outstanding requirement for their source IRA up to the amount actually transferred. First-day gifts precede a scheduled first-day RMD. Subsequent dates follow that payment. All gifts in the month precede monthly growth, contributions, voluntary draws and conversions. Same-day gifts within one IRA follow their input order. Each December with an elected payment reports the filing unit's `qualifiedCharitableYearMagi` using modeled income and any explicit Medicare MAGI adjustments. Medicare uses the same income two years later when elected. [IRS Publication 590-B](https://www.irs.gov/publications/p590b) · [IRS Publication 526](https://www.irs.gov/publications/p526)

## Which table determines my traditional IRA distribution?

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

## How much retirement spending keeps my cash reserve intact?

Run a saved scenario at several annual spending levels with `ops compare-retirement-spending`. Choose a cash floor and a horizon in months. You can add your reconciled Budget spending as another alternative. Every alternative uses the same household assumptions. Inspect the first reserve breach and unpaid spending alongside the ending balance. A payment late in the forecast can restore cash after an earlier shortfall. [Worked example and typed request](operations-forecasts.md#compare-retirement-spending)

## How much spending would go unpaid if losses clustered?

Use `ops assess-spending-paths` to test a withdrawal schedule against explicit return paths. With $200 invested and $90 due at each of two month ends, a 20% loss followed by a 25% gain leaves $2.50 unpaid. Reversing those returns funds both withdrawals and leaves $38. Adding two consecutive losses and two consecutive gains still funds half the supplied paths, but raises the worst unpaid spending to $34. The result shows both the fraction funded and the dollar size of a shortfall. [Request and worked example](operations-forecasts.md#assess-spending-paths)

## Compare multi-year retirement drawdown strategies

Use `planfi [--db FILE] --json ops compare-retirement-strategy` (or `planning.CompareRetirementStrategy` for inline inputs and `(*planning.Household).CompareRetirementStrategy` for saved scenarios) to compare 1 to 8 multi-year (1–40 calendar years) retirement drawdown strategies side by side without hand-authoring annual transfer schedules. Supply either inline `household` (runs completely offline without opening `--db`) or saved `scenario` (reads the effective plan via `ExtractScenario` in one read-only transaction, picking up live linked Budget cash), never both.

```sh
planfi --json ops schema -compact compare-retirement-strategy
planfi ops sample compare-retirement-strategy | planfi --json ops compare-retirement-strategy
```

The bundled sample models a 20-year married-filing-jointly horizon (`2026`–`2045`, both spouses born `1961-01-15`, `2.50%` inflation, `6.00%` investment return, `$300,000.00` taxable with `$210,000.00` basis, two `$600,000.00` IRAs, `$100,000.00` Roth, `$80,000.00` base spending, `$60,000.00` Social Security starting `2031`, `$100,000.00` `2024`–`2025` prior MAGI, and terminal embedded tax rates of `2200` bps pretax / `0` bps taxable gain):

| Strategy | Total Federal Tax | Total IRMAA | Total RMDs | Ending After-Tax Wealth | Delta vs. Baseline |
| --- | ---: | ---: | ---: | ---: | ---: |
| `baseline` (`taxable_first`, no conversions) | `$142,424.00` | `$0.00` | `$968,608.02` | `$2,634,486.97` | `$0.00` |
| `roth_22_irmaa_safe` (22% ladder + `avoidIrmaaTier: 1`) | `$160,286.75` | `$0.00` | `$363,746.47` | `$2,783,951.76` | `+$149,464.79` |
| `roth_24_unguarded` (24% ladder, no IRMAA cap) | `$174,204.17` | `$19,783.92` | `$302,381.91` | `$2,692,273.11` | `+$57,786.14` |

To evaluate a saved scenario from `--db FILE`, pass `{"scenario":"retire-base","taxableBasis":{"currency":"USD","amount":"210000.00"},"strategies":[...]}` with `--db FILE` (or `PLANFI_DB`). When a saved scenario has a positive `stocks.initialValue`, `taxableBasis` is required; when Medicare IRMAA enrollees are active in year 0 or 1, `priorMagi` (or `householdRmd.medicareSurcharges.historicalIncome`) must cover the 2-year lookback income years—otherwise the operation fails closed with `status: "insufficient_input"`, `strategies: []`, and exact RFC 6901 pointers (`/taxableBasis`, `/priorMagi`, or `/scenario`).

### Annual timing convention vs. monthly `ops forecast`

Unlike monthly `ops forecast` (which posts monthly deposits, January RMDs, and December tax settlements across 1–1,440 months), `compare-retirement-strategy` steps once per calendar year `y` in exact integer cents:

1. **Exogenous cash flows & targets:** Index `spendingTarget`, optional `otherOrdinaryIncome`, `taxExemptInterest`, and direct or SSA Title II PIA `socialSecurityGross`.
2. **2-year IRMAA lookback:** Price `irmaaSurcharge` for active Medicare enrollees from `magiHistory[y - 2]`.
3. **Mandatory RMDs:** Distribute IRS Pub. 590-B Table III (or Table II Joint Life when `soleSpouseBirthYear` is >10 years younger) RMDs from opening pretax balances before voluntary draws or Roth conversions.
4. **Coupled spending, tax & ACA settlement:** Solve the exact cent-minimal voluntary withdrawal following `withdrawalOrder` (`taxable_first`, `pretax_first`, or `pro_rata`, always spending `cash` first), stacking realized LTCG on ordinary taxable income (IRS Schedule D Tax Worksheet) and using a two-interval solver around the discontinuous ACA 400% FPL cliff.
5. **Multi-year Roth conversion ladder:** Binary-search the maximum annual conversion satisfying `targetBracketRateBps`, `avoidIrmaaTier` (checking `premiumYear = y + 2`), `avoidAcaCliff`, `maxAnnualConversion`, and tax payment affordability (`outside` default, or `withhold` when all pretax owners are age 60+), recording the tightest constraint in `rothConversionCapReason`.
6. **MAGI, surplus reinvestment & year-end growth:** Save `magiHistory[y]` for `y + 2` IRMAA, reinvest cash surplus into taxable brokerage (increasing basis dollar for dollar), and apply annual returns in basis points once at year end.
7. **Terminal after-tax wealth & baseline deltas:** Apply `terminalTaxRates` (`pretaxRateBps`, `taxableGainRateBps`), deflate to `firstCalendarYear` purchasing power for `endingAfterTaxWealthReal`, and compute `deltaVsBaseline` against `strategies[0]`.

### Statutory vs. projected tax-rule tagging

Every response separates enacted calendar years (`statutoryTaxYears`, e.g. `[2026]`) from inflation-projected years (`projectedTaxYears`, `2027+`), and every annual ledger row tags each component in `taxRuleBasis`:

- **`federalBrackets` (`statutory` in 2026 / `projected_indexed` in 2027+):** Ordinary, LTCG, and standard/age-65+ deductions load from 2026 statutory tables (`rulesVersion: "2026.7"`) and scale in `2027+` by `inflationBps` using exact `math/big` half-up rounding.
- **`seniorDeduction` (`statutory_active` in 2026–2028 / `statutory_sunset` in 2029+):** Models the unindexed OBBBA `$6,000` enhanced senior deduction (6% phase-out above `$75,000` single / `$150,000` MFJ) and its scheduled 2029 sunset to `$0.00`.
- **`socialSecurity` (`statutory_unindexed` in all years):** IRC §86 provisional-income thresholds (`$25k/$34k` single; `$32k/$44k` MFJ) are never inflation-indexed.
- **`irmaa` (`CMS_2026`, `CMS_2027`, `projected_indexed`, `frozen_CMS_2027`, or `not_applicable`):** Enacted 2026–2027 CMS tables; `2028+` follows `irmaaIndexing` (`projected_indexed` default, scaling thresholds by `inflationBps` and surcharges by `healthcareInflationBps`, or `frozen_2027`).
- **`aca` (`statutory`, `projected_indexed`, or `not_applicable`):** Enacted 2026 HHS FPL / IRS Form 8962 schedule; `2027+` scales FPL by `inflationBps` and quoted premiums by `healthcareInflationBps`.

### Scope and explicit v1 exclusions

`compare-retirement-strategy` supports `single` and `married_joint` filing statuses and federal income tax, RMDs, IRC §86 Social Security taxation, IRMAA, and ACA PTC. Every response lists `exclusions`: `state_tax`, `niit`, `itemized_deductions`, `irmaa_appeal`, `early_withdrawal_penalty`, and `short_term_gains`. Pass any required treatment in `requiredTaxTreatments` (or supply an unsupported filing status such as `married_separate`, or `conversionTaxSource: "withhold"` below age 60) to receive `status: "unsupported"` with structured `issues[]` and `strategies: []` instead of silently omitting it.
