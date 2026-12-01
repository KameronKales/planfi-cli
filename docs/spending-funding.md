# See which retirement expenses a plan can fund

Run the same canonical plan through `ops forecast` for the individual months and `ops forecast-summary` for the entire period. A bare plan projects 12 months. The request wrapper sets a different horizon.

```sh
planfi ops example staggered-retirement | planfi --json ops forecast-summary
planfi ops example staggered-retirement | planfi --json ops forecast
```

Each row has a `retirementSpending` object. All four amounts use the public USD type.

| Field | Meaning within this interval |
| --- | --- |
| `required` | Modeled spending assigned to retired household members, including applicable care costs, relocation savings and their specified health coverage premiums. |
| `funded` | Spending covered by the modeled income and assets under the selected withdrawal policy. |
| `unmet` | Required spending left unpaid. This includes spending above the partial-retirement withdrawal cap. |
| `cashDraw` | The part paid from modeled cash after available investments. It is included in funded spending. |

Month 0 is the opening balance. Retirement spending starts in the first interval that opens with a retired member. While everyone is working, all four amounts are zero. During staggered retirement, the retired members' spending shares determine the ordinary spending and income assigned to them. The model assumes the working members cover their shares. Each retired member owes their full specified bridge premium. The partial-retirement cap limits ordinary annualized portfolio withdrawals to the invested balance times `safeWithdrawalRate`. It can therefore leave spending unmet even with investments remaining. Accumulated cash funds an attempted withdrawal when stock funding falls short. A reported shortfall does not create a debt balance.

The summary adds the displayed whole cents for each month. `funded + unmet = required` in both the monthly rows and the totals. `firstCashDrawMonth` is the first cash withdrawal for retirement spending. `firstShortfallMonth` is the first month with at least one cent of unpaid retirement spending. A first month is omitted when the event never occurs within this forecast. A household can spend its last dollar of cash and still meet every month's spending.

For example, consider 12 months of retirement with $100 invested, no cash, returns or other income. The first $100 monthly payment is funded. The next eleven are unpaid, for $1,100 total unmet. With $200 required monthly instead, the first month is already $100 short, and total unmet reaches $2,300. Both plans finish with the same $0 balance.

## Compare the decision

In Go, use `planning.Forecast(ctx, plan, months)` for monthly rows, `planning.SummarizeForecast(rows)` for totals, and `planning.CompareForecasts(baselineRows, alternativeRows)` for the difference over an equal horizon. For saved scenarios, `ops saved-forecast-summary` accepts the same scenario and month count as `ops saved-forecast`. `ops compare-scenarios` returns the two summaries and alternative-minus-baseline differences. [Saved scenario workflow](scenario-workflow.md)

For a full decision report, pass two canonical plan objects to `planning.ComparePlans(ctx, baseline, alternative)` or to `ops compare-plans`. The latter accepts `{"baseline": PLAN, "alternative": PLAN}` on stdin. Both run offline with the bundled market history and each plan's configured horizon. Supply enough years to reach full retirement to see historical funding. The result includes the first spending shortfall, minimum liquidity, retirement goal coverage, other planned goals, historical withdrawal windows and the smallest tested spending change when available. Historical windows use the full-retirement starting balance and a constant withdrawal. Use monthly forecasts for changes in income, returns and spending within a scenario.

```sh
jq -n --slurpfile base baseline.json --slurpfile alt alternative.json \
  '{baseline: $base[0], alternative: $alt[0]}' | planfi --json ops compare-plans
```
