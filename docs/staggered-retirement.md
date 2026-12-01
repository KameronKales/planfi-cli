# Can we retire in different years after a stock loss?

Alex and Blair both turn 62 on January 1, 2027. They want retirement spending of $6,000 a month through their 95th birthday. Alex retires immediately. We tried each whole-year retirement age for Blair from 62 through 67. Under the assumptions below, 66 is the earliest that funds every modeled month. Working until 65 leaves $67,053.01 of spending unpaid.

Run the 62/65 case directly from the binary, offline, without setting up Budget or a database.

```sh
planfi ops example staggered-retirement | planfi --json ops forecast-summary
```

Use `ops forecast` in place of `ops forecast-summary` to see all 397 rows, including opening balances. The extracted release includes a Python example that runs the ten scenarios below. It creates a temporary SQLite household, forks the baseline, edits the relevant assumptions with revision checks and asks the engine to compare spending outcomes.

```sh
python3 examples/financial-cases/staggered_retirement.py ./planfi
```

## What the household entered

- $825,000 in stocks and $25,000 cash. Stocks lose 20% across the first twelve months, then earn 3.5% annually. Cash earns zero. The model compounds each year's effective stock return over its twelve monthly intervals. `stocks.annualReturns` sets the sequence starting at month 1. `stocks.annualAppreciationRate` supplies the rate after the sequence ends.
- Equal spending shares. While working, Blair pays their own $3,000 monthly share from salary and contributes another $700 a month to investments. Alex's $3,000 share comes from retirement resources. After Blair retires the portfolio and benefits must cover both shares, and deposits stop. The plan uses a 7.5% annual portfolio draw cap on ordinary spending during partial retirement. This is a policy input for this test.
- Alex pays a fixed $650 monthly insurance premium for the first 36 months. Blair has separate coverage and no bridge expense. Each earner can specify a `healthCoverageBridge` with `monthlyPremium` and `endAgeExclusive`. The full premium is charged during retired years before that age. Starting at age 65, this case includes routine health spending in the $6,000 budget.
- The household supplies estimated Social Security benefits of $2,200 and $2,000 a month beginning at age 70. An alternate set of estimates for claiming at age 67 pays $1,800 and $1,600. These are invented inputs at the selected claiming ages. The engine posts the amounts entered.
- The comparison uses constant purchasing-power dollars, with no separate tax calculation, subsidies, other income, terminal reserve target or home equity. Taxes and unmodeled medical costs would change the spending budget. All market and benefit assumptions here are hypothetical.

## What happened through age 95

| Retirement ages | First retirement cash draw | First missed spending | Months with a shortfall | Total unmet | Ending investments and cash |
| --- | ---: | ---: | ---: | ---: | ---: |
| 62 and 62 | 199 | 213 | 184 | $330,467.56 | $0.00 |
| 62 and 63 | 239 | 253 | 144 | $257,755.83 | $0.00 |
| 62 and 64 | 289 | 303 | 94 | $167,987.14 | $0.00 |
| 62 and 65 | 345 | 359 | 38 | $67,053.01 | $0.00 |
| 62 and 66 | None | None | 0 | $0.00 | $48,325.47 |
| 62 and 67 | None | None | 0 | $0.00 | $166,515.73 |

For the 62/65 plan, January 2027 is month 1. During months 1–36 Alex needs $3,650 a month. In month 37 Blair retires and the bridge premium ends, so retirement spending rises to $6,000. Benefits begin in month 97 and cover $4,200 of the monthly requirement. The remaining $1,800 comes from investments and then cash. The first retirement draw on cash occurs in September 2055. The first unpaid spending occurs in November 2056. Of $2,291,400 required across all retired months, $2,224,346.99 is funded.

## Which assumptions moved the answer?

Each row changes just the named decision in the 62/65 plan. In the second-year loss case, the first two annual returns trade places. The two-year compounded return stays the same.

| Changed decision | First missed month | Total unmet | Ending investments and cash |
| --- | ---: | ---: | ---: |
| 3.5% returns every year | None | $0.00 | $497,077.62 |
| Lose 20% in year two | 371 | $45,809.38 | $0.00 |
| Remove the $650 bridge premium | 393 | $6,752.44 | $0.00 |
| Claim the lower benefits at 67 | 345 | $134,891.92 | $0.00 |

These outcomes describe one specified 33-year path. The historical decision report answers a separate question about constant withdrawals from the full-retirement balance. [Monthly spending contract](spending-funding.md) · [Saved scenario API](scenario-workflow.md)
