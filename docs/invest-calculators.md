# PlanFi Invest: Specialist Calculators (Bonds, Rebalancing, Debt, Annuities and PMI)

Back to [PlanFi Invest](invest.md) (`planfi guide invest`).

## Mortgage prepayment interest

The mortgage-prepay calculator charges interest on the outstanding balance before each monthly payment. The last installment clears only the amount due. For a $201 loan over two months at 12% APR, a $50 extra first payment lowers final-month interest from $1.01 to $0.51 and saves $0.50. An opening lump sum reduces principal before the first month.

## Annual I bond purchases

The 2026 I-bond ladder caps electronic purchases at $10,000 per individual owner per calendar year. One owner targeting $15,000 has $5,000 over the limit. Treasury ended paper refund purchases on January 1, 2025. [TreasuryDirect purchase limits](https://www.treasurydirect.gov/savings-bonds/i-bonds/)

## I bond redemption proceeds

Both bond calculators hold the assumed composite rate constant, floor it at zero and compound semiannually. At a 4% composite rate a $1,000 electronic I bond accrues $1,040.40 after twelve months. It can then be redeemed for $1,030.10 after forfeiting the last three months of interest. The penalty ends after five years and accrual ends at 30. In the I-bond ladder, `redeemAtYear` overrides `holdYears` for taxes on the interest actually received. In the cash ladder, `valueAtHold` shows gross accrual and `redemptionValueNet` shows spendable proceeds before tax. [TreasuryDirect](https://www.treasurydirect.gov/savings-bonds/i-bonds/) · [31 CFR Part 359](https://www.ecfr.gov/current/title-31/subtitle-B/chapter-II/subchapter-B/part-359)

## Compare a bond ladder with a portfolio draw

For `bond-ladder`, the market comparison uses the first year's scheduled spending. A $90,000 ladder paying $30,000 in year one covers 8.33 times the $3,600 available with a 4% withdrawal rate. Year-one interest is an approximation based on each rung's starting cost. On a TIPS rung the model combines real yield and assumed inflation, while a nominal Treasury rung uses its nominal yield. [TreasuryDirect on TIPS](https://www.treasurydirect.gov/marketable-securities/tips/)

## Enter portfolio rebalancing instructions

Give each asset class one target weight. A band of `0.05` allows five percentage points on either side of the target. Both endpoints are included. At a 50/50 target, 55/45 stays within policy. With $55,001 in stocks and $44,999 in bonds, both positions cross their bands. List its holdings separately when they belong to different accounts or tax lots. Use `YYYY-MM-DD` dates for `rebalanceDate` and a lot’s `recentPurchaseDates` so the calculator can check the wash-sale window. `planfi invest example portfolio-rebalance` prints a complete request with separate lots and distinct targets.

Sale-funded buys in `portfolio-rebalance` use cash in the selling account. With $8,000 in IRA equities and $2,000 in taxable bonds, moving to 50/50 sells $3,000 of equity and buys $3,000 of bonds inside the IRA. `remaining_sale_proceeds` lists unused sale dollars by account. The specialist reports trades in whole dollars and lists new deposits separately under `contributions_directed`.

## Rebalance with new money

`portfolio-rebalance` applies `newContributions` before testing trading bands. With $6,000 in stocks and $4,000 in bonds, a $2,000 deposit directed to bonds reaches a 50/50 target without a sale. At a 60/40 target, a $1,000 deposit splits $600/$400. `drift` describes the opening holdings. `post_contribution_value` and `post_contribution_drift` show the position after the deposit and before trades. `needs_rebalancing` applies to that position. Deposit directions use cents and suggested trades use whole dollars. Check account eligibility and available contribution room before acting.

## Check a CD ladder's deposit insurance

Run `planfi invest calculate cash-ladder -` with `{"vehicle":"cd","rungs":3,"amountPerRung":100000,"otherDepositsAtBank":60000}`. At one insured issuing bank, the $60,000 of other deposits leaves $190,000 of coverage for $300,000 of new CD principal. Read `fdicCoverage.insuredPrincipal` and `uninsuredPrincipal` ($110,000). The estimate treats all rungs as one depositor in a single ownership category. Include other deposits and their accrued interest at the same bank. Interest accruing after purchase can increase exposure. Brokered CDs require qualifying pass-through coverage at the issuing bank. Treasury savings bonds are excluded and a savings-bonds-only ladder returns null coverage. [Federal Deposit Insurance Act, 12 USC § 1821(a)](https://www.govinfo.gov/link/uscode/12/1821)

In an embedded household plan, supply `cashLadder.otherDepositsAtBank` as a tagged USD amount, for example `{"currency":"USD","amount":"60000.00"}`.

## Export the investment calculator catalog

`planfi --json invest calculators -catalog` returns every specialist with its public input paths and a runnable example. For a smaller result, use `planfi --json invest calculators -search holdings.0.recentPurchaseDates`. The `portfolio-rebalance` result identifies the lot's replacement-purchase dates. Array index `0` represents the first item. The [web directory](https://planfi.app/tools/) also accepts input paths.

## Compare actual mortgage prepayments with investing

`mortgage-prepay` reports `prepaidPrincipal` for the lump sum and extra installments actually applied. `investmentGrowthOnPrepayments` compounds those same dollars until the original maturity, starting on their respective payment dates. `opportunityCost` reports the positive portion of this growth. A $5,000 lump-sum offer on a $1,000 balance puts only $1,000 into this comparison. Regular payments freed after payoff are outside this calculation.

## Estimate taxes on rebalancing sales

Supply `ordinaryTaxableIncome` and `magi` **before** the proposed sales. The rebalancer nets recognized short- and long-term gains and losses across taxable lots, stacks gains on ordinary income, and adds taxable gains to MAGI for the net investment income tax (NIIT). A later loss can reduce a previous trade's estimated tax. Wash-sale-deferred losses and sales inside retirement accounts contribute zero. The estimate excludes other household investment income, capital loss carryforwards and the ordinary-income deduction for net capital losses. Read `estimated_tax_cost` for the combined estimate, rounded once. [Net investment income tax](https://www.irs.gov/individuals/net-investment-income-tax)

## Measure historical portfolio drawdown

In `invest backtest`, each scenario's `maxMarketDrawdown` is the largest fall from a previous peak during the full window, after investment fees and before withdrawals. Two successive 20% declines give a 36% drawdown. A later recovery does not erase the recorded loss. `worstMarketDrawdown` is the largest drawdown in the requested scenario sample. Read funding outcomes separately to see whether spending could continue.

## Read a missed withdrawal in dollars

A historical window with $250 available for three $100 monthly withdrawals funds two months and $50 of the third. It reports `firstWithdrawalShortfall: 50` and `unfundedSpending: 50`. With only $50 at the start and flat returns it reports $50 for the first shortfall and $250 unfunded over the three months. The model has no subsequent deposits. When windows fail in the same month, the larger dollar shortfall determines the hardest window.

## Choose the historical funding standard

Set `options.includeMaxSafeSpending` to true and `options.safeSpendingFundingShare` to 1 to find the highest whole-dollar annual spending funded in every complete observed window. The default is 0.95. The result reports the share it used. Reducing `scenarioCount` changes the displayed sample, while the spending calculation uses the full set of windows. Historical coverage describes this data and horizon.

## Earn a return on the historical portfolio's cash allocation

Set `options.cashFraction` to the share in cash and `options.cashAnnualRealReturn` to its expected effective annual return after inflation. For a 5% nominal yield and 2% inflation, use `1.05/1.02 - 1`, approximately 0.02941. The model converts this assumption to a monthly rate, reapplies portfolio weights each month and charges the investment fee only on the stock and bond allocation. The default cash return is zero in real terms.

## Interpret rental-property annualized returns

`property-return` uses annual cash flows including the initial cash investment, each year's net rent and the final sale proceeds. For conventional cash flows, `annualizedMethod: "IRR"` identifies the discount rate that makes their net present value zero. It is also the index rate that breaks even if rents are reinvested. An investment of $100 followed by $200 and $300 at successive year ends has a 200% IRR. When the cash flows lack a unique conventional root, the index breakeven is null and the annualized result uses its labeled CAGR fallback.

## Compare estimated-tax safe harbors

Run `planfi invest example estimated-quarterly-tax | planfi --json invest calculate estimated-quarterly-tax -`. Without prior-return details the example returns a $19,746 current-year target. To compare against a qualifying full-year prior return, supply `priorYearReturnFiled: true`, `priorYearTotalTax` and `priorYearAGI`. A known zero tax can give a zero target. An unavailable prior-year target appears as null. The annualized calculator uses the same eligibility inputs. [IRS Form 2210](https://www.irs.gov/instructions/i2210)

## Check estimated payments by their due dates

Supply `estimatedPayments` as an array of dated USD payments (numeric dollars in the specialist). Each installment reports its full `date`, cumulative estimated target and `shortfallAtDeadline`. Four $2,000 timely payments meet an $8,000 target. One $8,000 January payment leaves gaps of $2,000, $4,000 and $6,000 at the earlier deadlines. With only aggregate `paymentsMade`, `annualCovered` can be true while `timeliness` is unknown and `covered` is null. Withholding is spread evenly. For uneven income, use the separate `estimated-tax-annualized` calculator. [Form 2210 instructions](https://www.irs.gov/instructions/i2210)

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

## How much additional life insurance would fund the survivor's plan?

Run `planfi --json invest calculate insurance-needs examples/survivor-payoffs.json`. For each insured person, set `insuranceNeeds.earners[i].debtPayoffs` to the exact, unique names of outstanding nonmortgage balances in `debts` that the family wants to discharge on that person's death. The output includes the selected balances and their total alongside mortgage, education and final expenses. A debt can feature in separate estimates for different insured people. Confirm legal responsibility and coverage needs for your own household. [FTC guidance](https://consumer.ftc.gov/articles/debts-and-deceased-relatives)

Omitting `insuranceNeeds.liquidAssets` uses opening cash plus stocks. Set it to an explicit USD amount of `"0.00"` to protect all savings. The calculator shares the selected household resources between earners in proportion to their salaries, or equally when total salary is zero. Each earner's estimate uses the profile at the same position in the plan.

For $800,000 of income replacement, $250,000 of mortgage payoff, $50,000 of education and a selected $25,000 joint car payoff, subtract $100,000 of existing coverage and $20,000 of savings to get $1,005,000 in additional life insurance. Excluding the car gives $980,000. Protecting the savings as well gives $1,000,000. Run `./planfi guide example survivor-payoffs` to check the five elections. [Worked household](../examples/survivor-payoffs.json)

## Include private mortgage insurance in a home payment

For a new, non-high-risk US conventional fixed-rate mortgage on a single-family principal residence covered by the Homeowners Protection Act, set `realEstate[].mortgage.privateMortgageInsurance`. The coverage value `us_hpa_standard_fixed_at_origination` confirms that the loan starts current at origination and the entered principal, rate and term are the original terms. Enter the original value (usually the lower of purchase price or appraisal) and the lender's quoted monthly borrower-paid premium as USD amounts. Leave the policy out when there is no coverage. Enter the expense once, excluding the same premium from separately entered expenses or escrow bills. FHA/VA, lender-paid insurance, modified or seasoned loans with unknown original amortization, and refinancing within this election require different terms. Do not select this coverage for them.

The forecast reports each property's payment number, funded principal and interest, extra principal, premium billed and paid, unpaid premium, actual principal and original scheduled principal. Each original installment and interest posting rounds to cents. The existing actual mortgage projection retains its amortization precision internally. Premiums use available income, budgeted retirement spending or cash before extra principal. Past-due insurance is a household liability included in mortgage arrears, separate from outstanding principal and escrow. Amounts paid toward older premiums can be included in this month's premium paid.

The first 80% payment marks when actual or originally scheduled principal reaches 80% of original value. For borrower-requested cancellation under this rule, the borrower must request it in writing, have a good payment history and be current. The servicer can also require evidence that the property value has held up and certification that there are no subordinate liens. The forecast reports the balance threshold and uses the servicer’s confirmation for the other requirements. Enter `firstUnbilledAfterApproval` only for the servicer-confirmed first payment without a premium. An extra principal payment qualifying at the end of a month can affect the next bill. Without confirmation, the forecast bills until the originally scheduled 78% installment, or the first payment after the contractual midpoint, whichever comes first while current. After crossing 80%, a past-due loan or premium is labeled `threshold_met_payments_past_due`. At automatic termination, billing continues until the loan and prior premiums become current. Later appreciation does not change these dates. [CFPB guidance](https://www.consumerfinance.gov/ask-cfpb/when-can-i-remove-private-mortgage-insurance-pmi-from-my-loan-en-202/) · [12 USC 4902](https://www.law.cornell.edu/uscode/text/12/4902)

Run `./planfi guide example mortgage-insurance`. For an $81,000 loan, ten-year term, 6% rate and $81 quote on a $100,000 home, $10,000 cash falls to $9,019.73 after $899.27 principal and interest and the premium. Without the quote it would close at $9,100.73. Request eligibility occurs at payment three, or payment two with $500 extra principal. With no approved cancellation, premium five is the last bill in either scenario. A confirmed first unbilled payment three after paying extra leaves two $81 premiums.

## Compare charitable giving strategies (use `ops compare-charitable-giving`)

> **Prefer the typed operation:** For all new charitable-giving comparisons, use `planfi --json ops compare-charitable-giving` (Go `planning.CompareCharitableGiving` or `(*planning.Household).CompareCharitableGiving`) rather than the legacy untyped `planfi invest calculate charitable-giving` specialist.

The legacy `invest calculate charitable-giving` specialist uses floating-point approximations, compares multi-year Donor-Advised Fund (DAF) bunching savings directly against single-year QCD and appreciated-stock savings (which can misrank strategies on mismatched horizons), omits the enacted 2026 OBBBA rules (`0.5%` AGI floor, `IRC §170(p)` non-itemizer cash cap and DAF exclusion, `IRC §68` `2/37` top-bracket cap, and enhanced senior deductions), does not model `60%`/`30%` AGI ceilings or 5-year carryforwards, and cannot hydrate household brokerage lots or Traditional IRAs. `planfi invest calculate charitable-giving` remains available for backwards wire compatibility, while `planfi --json ops compare-charitable-giving` evaluates all five strategies (`annual_cash`, `appreciated_lots`, `cash_daf_bunching`, `appreciated_lots_daf_bunching`, and `qcd`) over equal multi-year horizons in exact integer cents. [Operations contract and runnable examples](operations-forecasts.md#compare-multi-year-charitable-giving-strategies) · [2026 OBBBA charitable tax rules](invest-retirement-tax.md#compare-charitable-giving-strategies-under-2026-obbba-rules)

## Compare pension elections (use `ops compare-pension-elections`)

> **Prefer the typed operation:** For all new defined-benefit pension election comparisons (Single-Life Annuity vs. Joint-and-Survivor tiers vs. Traditional IRA Lump-Sum Rollover or Taxable Cash-Out), use `planfi --json ops compare-pension-elections` (Go `planning.ComparePensionElections`) rather than the legacy untyped `planfi invest calculate guaranteed-income` specialist.

The legacy `invest calculate guaranteed-income` specialist uses floating-point USD inputs, evaluates only one annuity option at a time, stops lifetime valuation at the primary owner's life expectancy (omitting post-death survivor payments from present value), computes pre-tax undiscounted break-even ages, and omits MFJ-to-Single widow's tax transitions, 2026–2028 OBBBA senior deductions, Traditional IRA Table II/III RMDs, IRC §72(t) early-withdrawal penalties, and terminal IRA bequest value. `planfi invest calculate guaranteed-income` remains unchanged for backwards compatibility, while `planfi --json ops compare-pension-elections` compares up to 8 annuity tiers alongside lump-sum rollover and opt-in cash-out across up to 25 `(primaryDeathAge, spouseDeathAge)` longevity pairs in exact integer cents with IRS Table 4 actuarial EPV and `Plan`-ready `forecastInputs`. [Operations contract and runnable examples](operations-forecasts.md#compare-defined-benefit-pension-elections) · [Pension tax, RMD, and IRS Table 4 rules](invest-retirement-tax.md#compare-pension-elections-under-federal-tax-rmd-and-irs-table-4-rules)
