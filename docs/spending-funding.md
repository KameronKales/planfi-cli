# See which retirement expenses a plan can fund

Run the same canonical plan through `ops forecast` for the individual months and `ops forecast-summary` for the entire period. A bare plan projects 12 months. The request wrapper sets a different horizon.

```sh
planfi ops example staggered-retirement | planfi --json ops forecast-summary
planfi ops example staggered-retirement | planfi --json ops forecast
```

Each row reports two spending categories. `retirementSpending` covers expenses assigned to retired members. `workingCareSpending` covers the working members’ share of an explicitly modeled care episode and policy premiums. Both use the four USD amounts below.

| Field | Meaning within this interval |
| --- | --- |
| `required` | Amount due for this spending category in the interval. |
| `funded` | Spending covered by the modeled income and assets under the selected withdrawal policy. |
| `unmet` | Required spending left unpaid. This includes spending above the partial-retirement withdrawal cap. |
| `cashDraw` | The part paid from modeled cash after available investments. It is included in funded spending. |

Month 0 is the opening balance. Retirement spending starts in the first interval that opens with a retired member. While everyone is working, retirement spending is zero. A care episode or policy premium can still require and draw funds. During staggered retirement, the retired members' spending shares determine the ordinary spending and income assigned to them. The model assumes the working members cover their shares. Each retired member owes their full specified bridge premium. The partial-retirement cap limits ordinary annualized portfolio withdrawals to the invested balance times `safeWithdrawalRate`. It can therefore leave spending unmet even with investments remaining. Accumulated cash funds an attempted withdrawal when stock funding falls short. A reported shortfall does not create a debt balance.

The summary adds the displayed whole cents for each category independently. `funded + unmet = required` in both the monthly rows and the totals. `firstCashDrawMonth` is the first cash withdrawal for retirement spending. `firstShortfallMonth` is the first month with at least one cent of unpaid retirement spending. `firstWorkingCareShortfallMonth` and `firstWorkingCareCashDrawMonth` give the corresponding dates for working care. A first month is omitted when the event never occurs within this forecast. A household can spend its last dollar of cash and still meet every month's spending.

For example, consider 12 months of retirement with $100 invested, no cash, returns or other income. The first $100 monthly payment is funded. The next eleven are unpaid, for $1,100 total unmet. With $200 required monthly instead, the first month is already $100 short, and total unmet reaches $2,300. Both plans finish with the same $0 balance.

## Enter household benefits and care costs

Set `socialSecurity[].earnerIndex` to the recipient’s zero-based position in `earners`. Both `startAge` and `claimAge` refer to that person. For example, if the older spouse is 70 today and the younger is 62, a benefit for the younger spouse starting at 70 first funds month 97. This timing also applies when you supply an earnings history to calculate the benefit. You can omit the index for a single earner or supply a unique matching earner name. In a two-earner plan, an explicit `isSpouse` can identify the second earner (`true`) or first (`false`) when a name does not match. With no earners, the benefit uses the plan’s age.

An `earner_death` event stops that recipient’s payments, wages and payroll contributions at the event boundary. Working household members’ earnings and contributions continue. For example, year 1 pays the first 12 months. Enter any additional survivor income above the surviving member’s own benefit in `parameters.ssSurvivorAnnualBenefit`. If the surviving member already receives the higher benefit, enter zero. PlanFi uses the amount you supply for this adjustment.

A retired member pays `healthCoverageBridge.monthlyPremium` for each month that opens before `endAgeExclusive`, while alive. At age 64½ with an end age of 65, the forecast charges six premiums.

For `longTermCare`, enter the subject’s current age, care start age and duration. The monthly forecast models the specified care episode. A duration of 1.5 years means 18 months of care. With a traditional or hybrid policy, the household pays care costs for the elimination period. PlanFi models a year as 365 days and prorates coverage where the wait ends partway through a month. A positive `benefitPeriodYears` counts payable years after the waiting period. Zero leaves the benefit duration uncapped within the episode. The policy covers up to the lesser of the care cost and annual benefit while eligible. Compare discounted costs and the probability-weighted outcome with `planfi invest calculate long-term-care`.

### Fund care through a change in employment

Enter ordinary living costs in `desiredAnnualSpend`. Enter incremental care costs and premiums once, in `longTermCare`. Supply the savings you expect to make after ordinary working expenses and before these extra care costs. The forecast can use invested assets and those contributions, then available cash. It does not treat gross working salary as an additional spending account. A household unable to pay sees the balance of the bill in `unmet`.

While everyone works, the entire care cost appears under `workingCareSpending`. Once everyone retires it appears under `retirementSpending`. During phased retirement, the household’s spending allocation splits the cost between the two categories. The working share is rounded to cents and the retired share gets the remainder. Each month’s total equals one medical bill. Care and premiums can draw on assets even when the ordinary partial-retirement withdrawal cap is zero. Retirement spending has first claim on available cash. Health costs paid from retirement spending are reserved for care and coverage when the engine determines how much of the funded spending can pay a mortgage.

For example, two earners start with $20,000 cash, no invested assets, no new savings and a $12,000 care episode lasting one year. With both working, the forecast reports $12,000 in funded working care and closes with $8,000 cash. With one retired and equal spending shares, each category pays $6,000 and the same $8,000 remains. A decision report’s `firstSpendingShortfall` includes both categories.

The monthly forecast posts the specified episode even when `probabilityNeedCare` is zero. Use a second plan without the episode to compare a no-care scenario. The standalone `long-term-care` calculation uses probability for expected cost, discount rates for present value, tax assumptions for policy comparisons, and survivor inputs for a separate impact estimate. Those outputs do not change the monthly cash due for the episode.

## Compare the decision

In Go, use `planning.Forecast(ctx, plan, months)` for monthly rows, `planning.SummarizeForecast(rows)` for totals, and `planning.CompareForecasts(baselineRows, alternativeRows)` for the difference over an equal horizon. The difference includes `unmetSpending` for the retired share and `unmetWorkingCareSpending` for working care. For saved scenarios, `ops saved-forecast-summary` accepts the same scenario and month count as `ops saved-forecast`. `ops compare-scenarios` returns the two summaries and alternative-minus-baseline differences. [Saved scenario workflow](scenario-workflow.md)

For a full decision report, pass two canonical plan objects to `planning.ComparePlans(ctx, baseline, alternative)` or to `ops compare-plans`. The latter accepts `{"baseline": PLAN, "alternative": PLAN}` on stdin. Both run offline with the bundled market history and each plan's configured horizon. Supply enough years to reach full retirement to see historical funding. The result includes the first spending shortfall, minimum liquidity, retirement goal coverage, other planned goals, historical withdrawal windows and the smallest tested spending change when available. Historical windows use the full-retirement starting balance and a constant withdrawal. Use monthly forecasts for changes in income, returns and spending within a scenario.

```sh
jq -n --slurpfile base baseline.json --slurpfile alt alternative.json \
  '{baseline: $base[0], alternative: $alt[0]}' | planfi --json ops compare-plans
```

## Fund an owner-occupied mortgage

Include the home’s property tax, insurance, maintenance and HOA costs in the household spending you enter. The property’s monthly operating-expense fields feed the rental cash-flow calculation for rentals. Owner-occupied expenses belong in the household budget once.

PlanFi pays contractual mortgage installments across homes before applying any `extraMonthlyPayment`. Only missed contractual amounts enter `mortgageArrears`. For example, on a zero-interest $12,000 loan over 120 months, a $100 payment covers that month’s installment. Skipping an optional $500 prepayment leaves $11,900 principal and zero arrears.

Before retirement, omitting salary models savings contributions after scheduled mortgage payments. Supplying salary caps the amount working members can pay from earnings each month, including an explicit zero. The cap is shared across mortgages. Retired members’ funded spending and remaining cash supply the other modeled funding sources. Unpaid interest remains on the debt. The forecast settles outstanding mortgage debt at sale. Future closings require enough cash for the price less the mortgage principal.

The automatic brokerage contribution after payoff is limited to mortgage payments released from the modeled wages. If cash covers an earnings shortfall, the forecast conservatively waits until the wages-only schedule releases the payment before increasing that contribution.

## Read loan arrears alongside spending coverage

Read `loanArrears` on `ops forecast-summary` and on both sides of `ops compare-plans`. `firstPastDueMonth` is the first month ending with at least one cent overdue. It is omitted when all modeled payments stay current. `peak` is the largest combined past-due balance at any month-end. `closing` is the amount still past due at the final month-end. A positive peak and zero closing show that the household caught up.

For example, a pension can cover the household’s entire $100 monthly spending target while a separate $50 loan minimum remains unpaid. After 12 such months, spending is fully funded and loan arrears are $600 if at least that much remains outstanding. The spending-shortfall fields continue to describe spending.

Each snapshot combines owner-occupied mortgage arrears, past-due consumer and specialist loan payments in `debtService.arrears`, and arrears on financed lifestyle purchases in `purchaseLoans[].arrears`. These overdue amounts are already included in the corresponding loan balances. Rental-property mortgages use the rental cash-flow and sale-settlement model. Unpaid taxes and other expenses have separate reporting.

## Follow consumer debt through a shortfall

The monthly Go and JSON forecasts expose `debtService` for `debts[]` and any student, consolidation, home-equity or auto loan a specialist panel converts to the same repayment model. `balance` includes accrued interest and is already included in household `debtBalance`. `paid` includes catch-up payments and `extraPaid`. `arrears` is the overdue portion of the outstanding balance. Property mortgages and lifestyle purchase loans have their own reporting.

Each month, the model posts interest to each balance at the entered APR divided by twelve and rounds that charge to cents. It allocates funds to contractual mortgage installments, then consumer-debt minimums in plan order, before voluntary extra payments. Eligible sources are the working members' allocated earnings, the retired members' covered spending after explicit health costs, and remaining cash. Enter retirement spending inclusive of the debt service you expect it to pay. A retired household can also spend additional remaining cash on an installment. Installments paid from a retirement spending allocation are counted once. Working households can divert available investments for a selected consumer-debt extra payment. An unpaid optional amount never becomes overdue.

For example, a $1,000 balance at 12% APR with a $100 monthly minimum and only $50 available accrues $10 interest in month one. Paying $50 leaves $960 outstanding and $50 overdue. Month two accrues interest on the $960 balance. New funds can cover the next minimum and the arrears. The plan uses monthly compounding and the supplied minimum throughout. Lender-specific daily interest, fees, collections and income-based payment changes require separate assumptions.

After payoff, a working household can invest the released monthly minimum up to its remaining earnings. A voluntary payment previously diverted from investments simply stops. If another funding source paid the debt ahead of the working-income schedule, automatic deposits wait for the working schedule to release the payment. The annual detailed Invest report sums actual payments and interest over the twelve months and carries the closing debt balance and arrears from month twelve.
