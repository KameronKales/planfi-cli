# PlanFi CLI

## 0.1.0-rc.25

### Minor Changes

- 6f35aa3: Project employee and employer contributions, voluntary retirement withdrawals and required minimum distributions from the same owner-held traditional accounts. Run `planfi ops example retirement-account-lifecycle | planfi --json ops forecast` for a two-owner example. Go and CLI callers can read each owner's RMD in nominal and first-projection-year USD.

  Calculation impact: Two owners starting with $30,000 each and zero return would have a $1,219.51 first RMD for the older owner under the opening-balance-only assumption. Opting into $6,600 of first-year contributions per owner and two years of $12,000 annual household withdrawals brings each prior December balance to $24,600. The older owner’s first RMD becomes $1,000 and counts toward that year’s gross withdrawal target. Existing plans opt in by adding owner contribution schedules or a household withdrawal target.

## 0.1.0-rc.24

### Minor Changes

- 368524e: Model owner-held traditional IRA distributions in a household forecast. Follow the gross distribution into estimated federal tax, household spending and cash with the new `ops example household-rmd` case. Field-specific request errors expose an optional JSON Pointer for CLI and Go callers.

  Calculation impact: Opting in with a $265,000 IRA and the sample age-73 owner produces a $10,000 first-year distribution, $1,200 of incremental federal tax and $6,000 of annual spending. The first year ends at $257,800 net worth, including $2,800 cash. Plans that omit the new election keep their existing cash flows and monthly JSON shape.

## 0.1.0-rc.23

### Patch Changes

- d59a74b: Reproduce a one-year savings forecast from the README, the offline first-session guide, or the developer integration guide. The examples show the dollar result, a single input change, and equivalent Go and JSON interfaces.

## 0.1.0-rc.22

### Patch Changes

- 84b166c: Correct historical portfolio longevity summaries and reject invalid backtest assumptions in Go and the CLI. Missing or incompatible historical results now return a diagnostic when comparing early returns.

  Calculation impact: Two historical windows that fund one and two monthly withdrawals now report a median of 1.5 months. Invalid allocation fractions, such as 60 entered for 60%, return an error.

## 0.1.0-rc.21

### Minor Changes

- e5923c4: Project daily household cash and assess a chosen reserve across calendar months. Use `project-cash-calendar` for a supplied schedule or `budget-calendar` for a saved household. Both return dated postings, known or unknown balances, consecutive shortfalls and recovery dates. Go applications can call the same typed operations in process.

  Calculation impact: A household opening January with $1,000, paying $1,200 rent on the 5th and receiving $1,500 on the 15th closes ten days below a $500 reserve. Its largest gap is $700. Moving payday to the 3rd removes the shortfall while preserving the $1,300 closing balance.

## 0.1.0-rc.20

### Minor Changes

- fd64f97: Discover the stdin operations with `ops catalog`, inspect their Draft 2020-12 request and result schemas with `ops schema NAME`, and check a forecast request with `ops validate-forecast`. Field-specific modeling notes explain assumptions such as care episode probabilities, account distributions and future property funding. The offline scenario guide maps common decisions to a runnable calculation.

  Calculation impact: Uninsured care incurred before retirement now uses available household resources. A $12,000 episode reduces $20,000 cash to $8,000 in a working household with zero growth and other flows. Monthly `workingCareSpending` is separate from `retirementSpending`. Unpaid consumer installments carry outstanding interest and principal, and `debtService` reports the paid, extra, interest, balance and overdue amounts. In the new `care-and-debt` example, $335 in liquid assets pays $215 of care, $100 on a mortgage and $20 of a consumer loan minimum. The first month closes with $80 past due on that consumer loan.

  Recalculate saved projections containing care or consumer debts. Capture new receipts with format 4 and the new engine. Older receipts replay with the release that generated them.

- 8f4978e: Show the first past-due month and peak and closing loan arrears in forecast summaries and decision comparisons. A household can meet its stated spending goal while missing a contractual loan payment. Use both signals when displaying whether a plan stayed current.

  Calculation impact: In the care-and-debt example the household funds the entire first month's care but falls $80 behind on the consumer loan. The summary now identifies month one as the start of arrears. The additional evidence reads the same monthly balances as the detailed forecast.

## 0.1.0-rc.19

### Minor Changes

- 129b2fe: Recalculate saved plans with household Social Security, care or bridge coverage, retirement withdrawal strategies, or real estate. Model a future home’s cash equity and inspect past-due mortgage installments in monthly balances. Use calendar coverage and reconciliation details for Budget and supply an expected revision when changing a scenario’s Budget cash selection. Forecasts and comparisons honor context cancellation during calculation. Format 3 receipts verify the calculated rows and a SHA-256 digest covering the scenario, revision, timestamp and captured inputs. Store the digest separately when an app needs an independent integrity check.

  Calculation impact: A household buying a $200,000 home with a $150,000 mortgage now spends $50,000 from cash at closing. An entirely unpaid $12,000 zero-interest mortgage with $100 monthly installments still has $12,000 outstanding after a year, including $1,200 past due. A $1 million portfolio with a 4% initial spending rule and zero returns closes the first retirement year at $960,000 in the age-73 case. In the 2026 single-filer tax-lot example, a $100,000 short-term gain above $10,000 of existing taxable income leaves $83,002 of a $101,000 sale after federal income tax.

  Review benefit ownership in multi-person plans, policy periods in care scenarios, and replacement-lot data in tax-lot requests. Regenerate receipts and client response fixtures with the new engine version.

## 0.1.0-rc.18

### Minor Changes

- e00fff8: **Breaking**. Specialist calculators reject unrecognized fields and unsupported year inputs. Applications can inspect the input error path and the applicable rules metadata. Saved scenarios support per-scenario revision checks, forks, single-field edits, comparison and archiving. Go and JSON expose monthly retirement funding, decision comparisons and optional yearly stock returns and coverage premiums.

  Calculation impact: With $100 invested, zero returns and $100 of monthly retirement spending, the first month is funded and the following eleven leave $1,100 unpaid. A $200 monthly target instead leaves $2,300 unpaid. Equal ending balances previously obscured that difference. Spending above the partial-retirement withdrawal cap now counts as unmet. A one-year stock override of -0.20 turns $25,000 into $20,000 before applying the ongoing rate in subsequent years. Recheck partially retired plans and correct any rejected calculator fields before upgrading.

## 0.1.0-rc.17

### Patch Changes

- 3b01d0d: Accept negative stock-return assumptions in guided Invest setup. Enter -20 at the percentage prompt for a 20% annual loss.

  Calculation impact: The guided flow now saves the same -0.20 annual assumption already supported by the shared engine. A $25,000 stock balance falls to $20,000 over one year with no deposits. Existing projections keep their results.

## 0.1.0-rc.16

### Minor Changes

- 9eb74bb: Model negative annual stock returns in the shared plan and try the bundled one-year-stock-loss example. Both forecast commands report invalid_input for out-of-range plan values. Monthly forecasts now expose total household debt and each financed purchase’s balance in USD.

  Calculation impact: A 20% loss on $25,000 in stocks with no contributions now returns $20,000 at month twelve. Earlier releases rejected that input. Accepted nonnegative return assumptions and existing balances keep their results. The new debt total includes property mortgages.

  Breaking for Go code comparing MonthBalance with == or using it as a map key: the new PurchaseLoans slice makes the row non-comparable. Use row.Equal(other) for value comparisons and a month index for a map key.

## 0.1.0-rc.15

### Minor Changes

- c1adc14: Discover synthetic forecast requests with `planfi ops examples`. Pipe `planfi ops example NAME` into `planfi --json ops forecast` to project monthly savings, a mortgaged home with pension income and debt, or a financed car at retirement. The integration guide shows how to edit one assumption and compare the outcomes using the binary.

  Calculation impact: The named requests use the existing Invest examples and calculation engine. The retirement-and-car request includes month 13, when the first installment and retirement spending leave $866.67 in cash and $5,900.00 in net worth.

## 0.1.0-rc.14

### Minor Changes

- 5b4ddcc: **Breaking**. Use one Invest plan across the CLI, Go library and typed operations. Monetary inputs use USD decimal strings, per-unit prices support subcent precision, and public plan fields cover all 96 Invest sections. Forecast receipt format 2 carries the canonical effective plan. See the Invest operations guide for the updated fields and migration examples.

  Calculation impact: Equivalent inputs reproduce the same monthly balances. The synthetic $30,000 sample reaches $36,187.26 in month 12 and the financed-home and pension case opens at $201,800.00. Inputs that would lose precision now report an error before calculation.

### Patch Changes

- 5b4ddcc: Use one editable typed forecast request for the investment demo and ops example. Show how to reproduce the ten-year comparison from the API. Extend the Go household example through a Budget edit and receipt replay.

  Calculation impact: The shared sample gives the same ten-year net worth in both entry points, $105,166.52 at $300 per month and $136,039.15 at $500 per month.

## 0.1.0-rc.13

### Patch Changes

- 59d4395: Show the memory adapter in the Go quickstart and runnable household example. The CLI help and offline guides now show how to capture a JSON receipt, persist the result object, and replay every row from shell or Python.

## 0.1.0-rc.12

### Minor Changes

- 18132f7: Select Budget cash on any household store with Go's Household.UseBudgetCash or the use-budget-cash JSON operation. Both support linking, copying, unlinking and inspecting dated cash evidence. The integration guide and runnable Go example demonstrate selecting a month before capturing a forecast.

  Calculation impact: The new interfaces use the same cash-selection logic as Invest. A February closing balance of $1,100.07 supplies exactly $1,100.07 to the saved forecast. Independent scenarios retain their cash assumption until their caller selects Budget cash.

## 0.1.0-rc.11

### Minor Changes

- 5955e29: Breaking during preview: Budget records now represent opening cash with a known/unknown observation. Replace a Go nil check with `records.OpeningCash.Value()`. In JSON, check `openingCash.status` and read the record under `openingCash.value` when known. A known zero retains its amount, date and edit revision.

  Go and JSON plans accept typed pension income, debts and owner-occupied properties with optional mortgages. The release includes six independently worked financial cases and a developer integration exercise.

  Calculation impact: Existing plan calculations are unchanged. The new fields feed the existing projections. With the supplied advanced plan, opening net worth is $201,800.00 and month one closes at $201,500.25 through either Go or the CLI. The Budget change affects the representation of missing evidence, with no change to cash balances or stored data.

## 0.1.0-rc.10

### Minor Changes

- Calculation impact: Reload editable Budget records and their current revisions in Go or JSON. Typed operation failures now distinguish invalid input, revision conflicts and missing scenarios. Capture a forecast receipt and replay it offline with frozen assumptions, prices, returns and the matching engine release. Custom Go CLIs can add quote providers alongside the built-in adapters. These interfaces preserve the existing forecast result format. An external-package test compares the original and replayed monthly balances after the live quote changes.
- **Breaking for integrations that require numeric durations on incomplete payoff plans.** Check `paid_off` before reading `months_to_debt_free` or `years_to_debt_free`. Accept null for those fields and for `interest_saved_avalanche_vs_snowball` when a comparison cannot finish. Completed plans retain numeric results.

  **Could this upgrade change a user's answer?** Yes. Recalculate cash projections, embedded historical results and debt-payoff comparisons made with earlier releases.

  - Cash contributions post at each month-end. Starting from zero with $100 monthly deposits, 12% effective annual growth and no withdrawals, month one changes from $94.89 to $100.00 and month twelve from $1,200.00 to $1,264.65. The twelve-month sample household net worth changes from $36,181.77 to $36,187.26.
  - Debt-payoff strategies allocate the full household payment budget across all outstanding debts, including accounts whose minimum payment alone cannot cover interest. A $1,000 payment that finishes a zero-interest $1,000 loan frees the next month's budget for a second $100 loan at 12% APR with a zero minimum. The payoff estimate changes from one month and $0 interest to two months and $2.01 interest. Check each strategy's `paid_off` or `status` before using its duration. Incomplete strategies return null for the months and years to debt freedom. The savings comparison is null unless both strategies finish.
  - Each forecast row now uses its own remaining retirement months, balance, spending, and allocation for historical windows. With twelve flat market observations, eleven months into a one-year retirement, the embedded test now evaluates twelve one-month windows. It previously reused the opening result with one twelve-month window.

- **Breaking during the private preview.**

  Calculation impact: real-city rental lookups now require a caller-supplied observation. The offline example "Sample Harbor, NC" assumes $100 a night and 50% occupancy, producing $18,250 gross revenue over 365 nights. A previously bundled real-city lookup now returns a missing-market error until you import that city's rate and occupancy. Forecasts using explicit property assumptions keep their inputs. The data guide includes the import format.

### Patch Changes

- Document how to pin the calculation engine, reproduce a saved result and interpret calculation changes in future releases. The release workflow keeps the documented Go install pin in sync. Calculation changes now require an impact note on the core engine paths.
- Calculation impact: Correct financial projections for lifestyle purchases, including scheduled vehicles, vacation properties and boats. A household with $2,000 in brokerage that buys a $20,000 car using an $18,000 loan previously showed $20,000 net worth at closing. It now shows $2,000, with $18,000 outstanding. Loan principal, interest and actual cash payments are tracked through payoff, including zero-interest financing.

  A household starting retirement with $1,200 can fund twelve $100 monthly withdrawals. Previously a $100 boat scheduled after the final withdrawal appeared as an asset and made the last retirement payment look unpaid. Now all twelve withdrawals are funded and the boat purchase is skipped. Re-run affected forecasts and compare the updated balances, goal funding and retirement shortfalls before relying on a previously saved result.

- Calculation impact: saved balances and forecasts are unchanged. A matching review previously rejected on Intel because a return fraction differed by 0.0000000000000000555 now verifies. USD amounts must agree to the cent, continuous rates to 1e-12 in their reported units, and dates, counts and decisions exactly.
