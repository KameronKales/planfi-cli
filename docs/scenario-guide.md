# Choose the calculation for your app

Filter by domain with `planfi --json ops catalog -domain quotes` or search names, descriptions and domains with `planfi ops catalog -search reconcile`. Combine both filters to narrow the result. The catalog is sorted by `domain`, then `name`. Domains are `bank`, `brokerage`, `budget`, `currency`, `envelopes`, `forecast`, `loans`, `quotes`, `scenarios`.


A monthly household forecast gives you assets, debt, liquidity and spending over time. Budget places actual and scheduled cash on calendar dates. A specialist answers a narrower question such as the after-tax proceeds from a lot sale. Start with the result your app needs.

| Your app needs to answer | Run first | What to use |
| --- | --- | --- |
| Will next Friday’s rent clear? | `planfi budget example cash-calendar \| planfi --json ops project-cash-calendar` | Dated postings, daily closing cash, reserve breaches and recovery dates. A positive month-end balance can hide a shortfall on rent day. |
| How does retiring one year later change household funding? | `planfi ops example staggered-retirement \| planfi --json ops forecast-summary` | Monthly coverage, first unmet spending and closing balances. Use `ops compare-plans` for two supplied alternatives. |
| Can this household buy a home or car while servicing its loans? | `planfi ops example mortgage-and-pension \| planfi --json ops forecast` | Follow cash, debt and arrears. A future home requires cash for the equity at closing. Use `retire-and-buy` to follow a financed vehicle. |
| How much cash would a stock sale generate? | `planfi invest example tax-lots \| planfi --json invest calculate tax-lots -` | Inspect after-tax proceeds, selected lots and any wash-sale adjustments. Supply acquisition dates, quantities, basis and the sale date. |
| How large is this owner’s required retirement distribution? | `planfi invest example rmd-projection \| planfi --json invest calculate rmd-projection -` | Use the eligible account balance and owner’s age. Keep a distribution separate from how much the household chooses to spend. |
| How does long-term care insurance affect this case? | `planfi invest example long-term-care \| planfi --json invest calculate long-term-care -` | Compare policy costs and coverage. A household forecast with a care episode posts that episode’s cash flows in full. |
| Can I reproduce a saved result after my user edits the plan? | `planfi guide scenario-workflow` | Save the forecast receipt and retain its digest separately. Replay with the same engine and tax rules. |

Discover a request in the installed CLI and try it against a temporary household. Every operation includes a synthetic sample. For commands that use existing records, substitute IDs and current revisions from your own scratch household.

```sh
planfi --json ops catalog -domain quotes
planfi --json ops schema -compact -example save-quotes
book="$(mktemp -d)/household.sqlite"
planfi ops sample save-quotes | planfi --db "$book" --json ops save-quotes
```

## Follow a month when cash runs out

```sh
planfi ops example care-and-debt | planfi --json ops forecast
```

The homeowner has $140 invested, $195 in cash and no wages during the example. Each month requires $215 for uninsured care, $100 for the mortgage and $100 for a consumer loan. In month one, investments pay $140 toward care and cash pays the remaining $75. The last $120 pays the mortgage and $20 of the loan minimum. The loan accrues $10 interest and closes at $990 with $80 past due. The home’s value stays at $200,000.

Read `workingCareSpending` and `debtService` separately. The first month’s care is fully funded. In month two, care goes unpaid, the consumer loan accrues another $9.90, and net worth closes at $187,100.10. This household still has home equity while lacking cash for care. Read `loanArrears.firstPastDueMonth`, `loanArrears.peak` and `loanArrears.closing` in the forecast summary to see both missed payments and any later catch-up.

## Discover a contract from the binary

```sh
planfi --json ops catalog
planfi --json ops schema forecast
planfi ops example mortgage-and-pension > household.json
planfi --json ops validate-forecast < household.json
planfi --json ops forecast < household.json
```

On development builds, use `planfi --json ops schema -compact forecast` to inspect the operation and `planfi --json ops schema plan` to fetch the canonical Plan once. Search individual fields with `planfi invest fields -search stocks`. [Resolve compact schema references offline](operations.md#discover-the-application-operations)

Validation checks the document and returns the horizon and any field-specific modeling notes. A valid document may still need a stock valuation or more cash for a future closing. Handle the forecast command’s exit status and JSON error. Read `result` only after success. The Go equivalent for the notes is `planning.ForecastNotes(plan)` on a validated plan.

For specialist tools, `planfi invest calculators` lists the installed names. Run `planfi invest fields NAME` to see input fields, units where supplied, bounds and defaults. Each calculator has a working `invest example NAME`. Specialist results have calculator-specific fields and units. Monthly application operations return typed USD objects and identify unknown balances explicitly.

## Know what the result covers

- **Currency and law.** PlanFi’s household money is USD. Run `planfi data tax` for the tax years and rules shipped in your binary. A scenario that depends on another jurisdiction or currency needs a corresponding model.
- **Timing.** Forecast row zero is the opening balance. Month one is the first completed interval. Budget coverage uses calendar dates. Check `closing.status` and `coverage.through` before showing a month-end result.
- **Data.** The standalone binary includes historical returns. An individual stock position needs a price, and a real rental market needs your observations. The release includes a fictional rental market for demonstration. [Data sources](data-sources.md)
- **Assumptions.** Keep a copy of the request and engine version with user-visible results. A specialist recommendation becomes a household assumption when your app explicitly changes the plan. Review the notes returned by validation and show the relevant ones with the result. [Spending and care assumptions](spending-funding.md) · [Receipt workflow](operations-forecasts.md#keep-a-forecast-receipt)
