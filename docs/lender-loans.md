# Track a lender payment

A bank debit tells you how much left checking. Use the lender's statement to identify the principal paid and interest charged. PlanFi keeps one cash posting and reduces the selected loan by the principal. It never guesses a split from the payee, interest rate or category labels.

1. Create an opening balance with `ops save-lender-loan`. Supply a stable lowercase `id`, the opening `date` and a positive USD `principal` outstanding before that day's payments. You may also persist optional contractual defaults—`defaultApr` (nominal annual fraction in `[0, 1]` on the `0.000001` grid), `defaultMinPayment` (nonnegative USD), `originalTermMonths` (integer `1`–`600`, measured from `date`), `monthlyPI` (positive USD), and `pmi` (`{"monthly": USD, "months": int}`, with `months` measured from `date`)—stored in the `@lender-loan/` record with no SQLite schema migration required. To change the observation or its saved defaults, supply its current `revision`.
2. Preview and import the checking statement normally. A checking debit may use OFX type DEBIT or PAYMENT. Choose the matching scheduled installment if the importer asks. Read `ops category-spending` for the month to find the signed debit, `destination`, bank `fitId` and current `revision`.
3. Run `ops record-loan-payment` with those three posting fields, `loanId`, and the positive USD `principal` and `interest` components. Either component can be zero. Together they must equal the entire debit, and total principal payments cannot exceed the opening balance. Existing free-form category allocations remain on the posting. Category spending counts only the reviewed interest under `interest`. Envelope assignments still describe the use of the full cash payment.
4. Run `ops loan-register` with the loan ID and valuation date. The report shows payments through that date, gross outlay, principal repaid, interest, and remaining debt. When Budget has a covered daily closing balance, it also reports household cash and the net of that cash, the loan’s restricted escrow and its outstanding principal. Other assets and debt are outside this net-assets measure. A daily Budget close can include scheduled cash postings.
5. To project the liability, create one modeled Invest debt named exactly like the loan ID and choose its future rate and minimum payment. Link Budget cash using `ops use-budget-cash`. Include `"loanLiabilities":[{"loanId":"term","date":"2026-01-31"}]` with `ops forecast-with-accounts` or `ops saved-forecast-receipt`. The balance at the same Budget close replaces that debt's opening estimate. Future debt service follows the scenario assumptions. Omit the installment from additional future Budget expense elections.

Go clients use `planning.Household.SaveLenderLoan`, `RecordLoanPayment`, `LoanRegister` and `ForecastWithAccounts`. An identical payment submission can be retried even if the first reply was lost. A changed split requires the posting's current revision. For a bank REPLACE correction, preview with `loanCorrections` mapping the new FITID to the reviewed loan ID, principal and interest. Confirm using the returned token. DELETE reverses the payment after confirmation. The register retains the original FITID and includes the active replacement as `currentFitId`. Use the active FITID when editing a corrected payment. Retrieve previous splits and deleted payments with `ops bank-correction-history`.

Run the [two-case example](walkthroughs/loan-register.md) with `./planfi guide example loan-register`. It starts with $2,000 in cash and a $1,000 term loan. The standard payment leaves $1,890 cash and $900 debt. Paying an extra $50 of principal leaves $1,840 cash and $850 debt. Both cases show $10 interest and $990 in cash less debt. The script verifies a matched schedule, repeat import and linked forecast receipt.

This workflow covers USD term loans with observed payments. Supply an exact split from the lender. Fees, capitalized interest, new advances and foreign currencies require separate accounting.

## When the servicer collects escrow

Read the principal, interest and escrow amounts from the lender’s statement. Include the optional USD `escrow` component in `record-loan-payment` or a reviewed replacement in `loanCorrections`. Together the components must equal the single bank debit. If payments began before this register, set `openingEscrow` on the opening lender observation to the escrow balance available before that day's funding and disbursements.

When the servicer actually pays a bill, use `record-escrow-disbursement` with the loan ID, a stable disbursement ID, the bill date, a spending category and the paid amount. For example:

```json
{"loanId":"mortgage","id":"county-tax","date":"2026-02-15","category":"property-tax","amount":{"currency":"USD","amount":"25.00"}}
```

A repeated statement line returns the saved record. Supply its current revision to correct the amount, date or category. PlanFi checks that escrow covers each payment on its date, including later bills affected by a backdated edit. In monthly spending, contributions stay in escrow until the servicer pays a bill. Interest is counted on the bank posting date, and the servicer bill is counted in its chosen category on the payment date. In the loan register, cash outlay is the total paid from checking. The escrow section shows contributions, disbursements and the restricted balance. Net assets cover checking plus this loan’s escrow less its principal.

In a linked Invest forecast, the selected loan replaces both modeled principal and restricted escrow at the common closing date. Restricted escrow increases net worth, stays outside cash and liquid net worth, and remains fixed over the projection. Refresh the household close after recording new servicer activity. Future escrow deposits and bills are not inferred. Preserve a forecast receipt to replay an earlier close. Applications can also supply `debts[].restrictedEscrow` for a standalone scenario.

Run `./planfi guide example mortgage-escrow` to check a $140 debit with $100 principal, $10 interest and $30 escrow, and repeat with $45 of escrow. In the first case checking ends at $1,860 and debt at $900. Raising escrow to $45 leaves $1,845 in checking. After the servicer pays the $25 bill, restricted escrow is $5 or $20 and net assets total $965 in both households. [CFPB explanation of escrow](https://www.consumerfinance.gov/ask-cfpb/what-is-escrow-en-140/)

## Compare payoff strategies across loans

Use `ops compare-debt-payoff` (or `h.CompareDebtPayoff` and standalone `planning.CompareDebtPayoff` in Go) to compare **baseline** (contractual minimums only, releasing each retired minimum to the household), **avalanche** (highest active APR first), **snowball** (lowest post-minimum remaining balance first), and an optional **custom** priority order from the same dated principal balances.

Each saved selection in `savedLoans` resolves its active `remainingDebt` at the inclusive close of `asOf` in one read transaction, ignoring escrow and requiring no household cash observation. When a saved `LenderLoan` persists `defaultApr` or `defaultMinPayment`, `savedLoans` may omit `apr` or `minPayment` to inherit those defaults; explicit request values (including `0` or `$0.00`) always take precedence, and omitting a term that is also absent on the saved loan returns `invalid_input` at `/savedLoans/<i>/apr` or `/savedLoans/<i>/minPayment`. Archived, missing, pre-opening, or already settled saved loans fail the whole comparison cleanly. You may supply `savedLoans`, `inlineLoans`, or both; inline-only calls run without opening a household database. Supply `apr` (and `promo.postPromoApr` when modeling a promotional rate) as a nominal annual fraction from `0` through `1` in `0.000001` increments (for example `0.06125` for 6.125%).

Monthly interest accrues on each active loan’s opening balance using exact integer millionths rounded half-up to the nearest cent, paying interest before principal. All accelerated strategies (`avalanche`, `snowball`, and `custom`) fix the monthly principal-and-interest pool at the opening sum of minimums plus `extraMonthlyPayment`, rolling retired minimums forward and breaking ties deterministically (avalanche: descending active APR, ascending post-minimum balance, ascending ID; snowball: ascending post-minimum balance, descending active APR, ascending ID; custom: ascending rank in `customOrder`, then avalanche tie-breakers for any unlisted loans). When a strategy cannot prove payoff within 1,200 months or is provably unable to retire all loans, it returns `horizon_exceeded` or `insufficient_payment` with `null` lifetime totals and savings instead of issuing a misleading debt-free date.

- **Custom payoff priority (`customOrder`):** Supply a non-empty list of distinct selected loan IDs to add a `custom` strategy result to the report. Omit `customOrder` to omit `custom` and preserve the three-strategy v1 wire response. Any selected loans not listed in `customOrder` follow the listed loans in avalanche order.
- **Dated windfalls (`lumpSumPayments`):** Schedule one or more one-time positive USD payments in future `YYYY-MM` months (`month > asOf` month, within 1,200 months). Entries targeting the same month are summed and added to that month’s active target surplus for accelerated strategies (`avalanche`, `snowball`, `custom`), cascading to the next priority loan if a target retires mid-month. Baseline remains minimums-only and excludes lump-sum windfalls.
- **Promotional APR and deferred-interest cliffs (`promo`):** Attach `{"postPromoApr": 0.2999, "promoEndMonth": "2026-04", "deferredInterest": true}` to any saved or inline loan. During months through `promoEndMonth`, the loan bills at `apr` (typically `0`). If the closing balance at `promoEndMonth` is `$0.00`, the loan retires with no post-promo interest or deferred penalty. If closing balance is `> $0.00` at `promoEndMonth`, the loan switches to `postPromoApr` for subsequent months; when `deferredInterest: true`, the exact integer-cent sum of monthly deferred interest differentials accrued during the promo period (`max(0, monthlyInterest(openingBalance, postPromoApr) - billedPromoInterest)`) capitalizes onto both the closing principal balance and `totalInterestPaid` at `promoEndMonth`.

```sh
book="$(mktemp -d)/household.sqlite"
planfi --db "$book" --json ops save-lender-loan <<'EOF'
{"id":"card-high","date":"2026-01-01","principal":{"currency":"USD","amount":"5000.00"},"defaultApr":0.24,"defaultMinPayment":{"currency":"USD","amount":"150.00"}}
EOF
planfi --db "$book" --json ops compare-debt-payoff <<'EOF'
{
  "asOf": "2026-01-31",
  "extraMonthlyPayment": {"currency": "USD", "amount": "200.00"},
  "savedLoans": [
    {"loanId": "card-high"}
  ],
  "inlineLoans": [
    {"id": "auto-small", "balance": {"currency": "USD", "amount": "2000.00"}, "apr": 0.06, "minPayment": {"currency": "USD", "amount": "100.00"}}
  ]
}
EOF
```

On this synthetic pair, baseline pays off in `2030-09` (56 months, `$3,434.68` interest), avalanche pays off in `2027-07` (18 months, `$1,056.26` interest, saving `$2,378.42` and 38 months), and snowball pays off in `2027-08` (19 months, `$1,307.37` interest, saving `$2,127.31` and 37 months). Adding `"lumpSumPayments":[{"month":"2026-04","amount":{"currency":"USD","amount":"2500.00"}}]` keeps baseline at 56 months (`$3,434.68`) while cutting avalanche to 12 months (`2027-01`, `$476.66` interest) and snowball to 12 months (`2027-01`, `$660.51` interest).

To compare dodging a deferred-interest cliff with `customOrder`, run inline without a database:

```sh
planfi --json ops compare-debt-payoff <<'EOF'
{
  "asOf": "2026-01-31",
  "extraMonthlyPayment": {"currency": "USD", "amount": "400.00"},
  "customOrder": ["store-promo", "card-small-high"],
  "inlineLoans": [
    {"id": "card-small-high", "balance": {"currency": "USD", "amount": "1000.00"}, "apr": 0.24, "minPayment": {"currency": "USD", "amount": "50.00"}},
    {"id": "store-promo", "balance": {"currency": "USD", "amount": "1500.00"}, "apr": 0, "minPayment": {"currency": "USD", "amount": "100.00"}, "promo": {"postPromoApr": 0.2999, "promoEndMonth": "2026-04", "deferredInterest": true}}
  ]
}
EOF
```

Here both avalanche and snowball prioritize `card-small-high` first and trigger the deferred-interest cliff on `store-promo` (`$175.31` total interest in 5 months), while `custom` retires `store-promo` in `2026-04` with `$0.00` interest and finishes both loans in 5 months for `$83.88` total interest (saving `$91.43` versus avalanche and snowball). Fees, escrow, variable index-linked ARM rates and daily proration are outside this schedule.

## Compare paying debt vs investing extra cash

Use `ops compare-debt-vs-invest` (or `h.CompareDebtVsInvest` and standalone `planning.CompareDebtVsInvest` in Go) to compare two equal-budget paths at the common baseline debt-free horizon:

- **Pay debt first (`payDebtFirst`)**: applies `extraMonthlyPayment` and rolled-over minimums to active loans in after-tax Avalanche order (highest effective after-tax APR `apr × (1 − marginalTaxDeductionRateBps / 10,000)`, breaking ties by descending nominal APR, ascending post-minimum balance, then ascending loan ID), then invests the freed monthly budget through the baseline debt-free horizon.
- **Invest extra immediately (`investExtra`)**: pays contractual minimums only and invests `extraMonthlyPayment` plus any freed minimums immediately every month through the same horizon.

Both paths commit the same monthly budget (`sum(opening minPayments) + extraMonthlyPayment`) every month. Investment balances compound monthly in exact integer cents at `expectedAnnualReturnBps / 120,000` rounded half-up, optional per-loan `marginalTaxDeductionRateBps` credits rounded monthly interest tax savings into the investment account as after-tax basis, and terminal unrealized gains are taxed at `capitalGainsTaxRateBps` rounded half-up. `netWorthDelta` equals `payDebtFirst.endingNetWorth − investExtra.endingNetWorth` (positive favors `pay_debt_first`, negative favors `invest_extra`, zero is `tie`). Every response lists explicit `exclusions` (`state_tax`, `amt`, `niit`, `short_term_gains`, `annual_dividend_tax_drag`). When minimums alone cannot retire all loans within 1,200 months, the operation returns `status: "insufficient_payment"` or `"horizon_exceeded"` with `null` comparative fields and sorted `remainingLoanIds`.

```sh
planfi --json ops compare-debt-vs-invest <<'EOF'
{
  "asOf": "2026-01-31",
  "extraMonthlyPayment": {"currency": "USD", "amount": "300.00"},
  "expectedAnnualReturnBps": 600,
  "capitalGainsTaxRateBps": 1500,
  "inlineLoans": [
    {
      "id": "mortgage",
      "balance": {"currency": "USD", "amount": "25000.00"},
      "apr": 0.065,
      "minPayment": {"currency": "USD", "amount": "500.00"},
      "marginalTaxDeductionRateBps": 2400
    }
  ]
}
EOF
```

At a 59-month baseline horizon (`2030-12`), the 24% interest deduction lowers the mortgage's effective rate from 6.50% to 4.94%, flipping the winner from `pay_debt_first` (`+$398.01` at `marginalTaxDeductionRateBps: 0`) to `invest_extra` (`-$79.00`, `$21,570.11` vs `$21,491.11` ending after-tax net worth). Supply `savedLoans` with `--db` (or `PLANFI_DB`) to resolve active saved lender loans at `asOf` in one read transaction.

## Compare a mortgage refinance

Use `planfi --json ops compare-mortgage-refinance` (or `planning.CompareMortgageRefinance` / `(*planning.Household).CompareMortgageRefinance` in Go) to compare keeping an existing conventional fixed-rate mortgage against a quoted refinance offer at your planned sale horizon and at both loans' payoff dates. The operation is read-only: it never modifies saved loan records or revisions.

Run the bundled inline sample without opening a household database:

```sh
planfi ops sample compare-mortgage-refinance | planfi --json ops compare-mortgage-refinance
```

To compare against a saved active lender loan instead of an inline `currentBalance`, replace `currentBalance` with `"loanId":"birch"` and supply `--db` (or `PLANFI_DB`). PlanFi reads the active loan and reviewed principal reductions through `asOf` in one read transaction — matching `loan-register`'s `remainingDebt` while excluding escrow, interest splits, deleted postings, and payments after `asOf` — and reports `recordedPrincipal.status = "known"`. Inline requests report `recordedPrincipal.status = "unknown"`. When `loanId` is used, omitted `currentAnnualRate`, `currentRemainingMonths`, `currentMonthlyPI`, and `currentPMI` inherit defaults from the saved loan: `currentRemainingMonths` is derived as `originalTermMonths` minus the calendar months elapsed from the loan's opening `date` through `asOf` (returning `invalid_input` at `/currentRemainingMonths` if `<= 0`), and saved `pmi.months` is reduced by the same elapsed calendar months (dropping PMI to `$0.00` for `0` months once elapsed months reach or exceed `pmi.months`). Explicit request fields always take precedence over saved defaults. Missing `currentAnnualRate` or `currentRemainingMonths` on both the request and saved loan returns `invalid_input`, while missing `currentPMI` on both still returns `status: "insufficient_input"`.

- **Note rate vs. APR:** Supply fixed nominal annual note rates (`currentAnnualRate`, `newAnnualRate`) as fractions in `[0, 1]` on the `0.000001` grid, plus explicit USD `closingCosts` and optional `discountPoints`. Using a fee-inclusive disclosure APR would double count upfront fees.
- **Cash-flow vs. net-worth break-even and horizon reversal:** On the bundled sample ($300,000.00 remaining at 7.00% over 264 months vs. 5.75% over 360 months with $6,000.00 upfront fees), refinancing lowers monthly P&I from $2,230.27 to $1,750.72 and reaches cash-flow break-even at month 13 and payoff-equivalent net-worth break-even at month 21 (+$10,102.58 net-worth savings at month 60). Because resetting a 22-year balance back to 30 years slows principal paydown, net-worth savings reverse back to negative at month 239 (`netWorthReversalMonth: 239`), ending at −$13,859.98 at month 264 and −$47,465.15 at full 360-month payoff. Setting `"closingCostMode":"rolled_in"` finances the $6,000.00 fees into principal ($306,000.00, $1,785.73/mo), breaking even on cash flow at month 1, net worth at month 23, and reversing at month 227.
- **Investment opportunity cost and NPV discounting:** Supply optional `annualOpportunityRate` (an effective annual discount rate in `[0, 1]` on the `0.000001` grid) to discount upfront closing cash (net of any `cashOutAmount`), monthly cash-flow savings, and terminal principal differences at monthly weights `(1 + r)^(-t/12)` using 192-bit precision alongside nominal savings. Omitting `annualOpportunityRate` leaves nominal output unchanged; setting `0` produces `npvSavings` identical to `netWorthSavings` to the exact cent. On the bundled upfront sample at `"annualOpportunityRate": 0.05` (e.g. `planfi ops sample compare-mortgage-refinance | jq '. + {annualOpportunityRate: 0.05}' | planfi --json ops compare-mortgage-refinance`), NPV breaks even at month 21 (`npvBreakEvenMonth: 21`), never reverses (`npvReversalMonth: null`), and reports `npvSavings` of +$9,552.73 at month 60, +$25,502.87 at month 264, and +$23,997.35 at month 360. At `0.02`, NPV reverses later than nominal at month 310 (`-$148.18`), ending at `-$3,911.93` at month 360.
- **PMI recovery and HPA 78% scheduled drop-off:** Both `currentPMI` and `newPMI` are explicit quotes: either `$0.00` for `0` months or a positive monthly USD amount for `1` through that loan's contractual term. Omitting either quote returns `status: "insufficient_input"` with `missing` (e.g. `["/newPMI"]`) and withholds comparative savings. Supply the lender's quote or an explicit zero (`{"monthly":{"currency":"USD","amount":"0.00"},"months":0}`) and resubmit. On the bundled sample, dropping $180.00/mo of remaining PMI for 36 months moves net-worth break-even from month 21 to month 13 and pushes reversal from month 239 to month 252. To compute the new loan's opening LTV and derive automatic Homeowners Protection Act (12 USC 4902) scheduled 78% LTV / midpoint PMI cancellation instead of supplying `newPMI.months` manually, pass a positive `appraisedValue` and `"pmiDropRule":"hpa_78_scheduled"` (reporting `newLtvBps` and `derivedNewPmiMonths`). At or below `80.00%` LTV (`newLtvBps <= 8000`), PlanFi derives `0` months (`$0.00` PMI) even when `newPMI` is omitted; above `80.00%` LTV, supply `newPMI.monthly` (omitting `months` or setting `0`) and PlanFi bills PMI through the payment prior to reaching `<= 78%` of `appraisedValue` or passing the `newTermMonths / 2` midpoint (`$320,040.00 / $400,000.00` at 5.75% over 360 months at `$180.00/mo` derives `22` months / `$3,960.00`, while `$320,000.00 / $400,000.00` derives `0` months).
- **Cash-out refinancing:** Pass optional nonnegative `cashOutAmount` to model a cash-out refinance (`refiPrincipal = currentBalance + cashOutAmount`, plus `closingCosts + discountPoints` when `closingCostMode` is `rolled_in`). Positive `cashOutAmount` reports `netCashProceeds = cashOutAmount - upfrontCashCost` and keeps extracted cash equity-neutral at month 0 (reducing month-0 net worth only by closing fees/points; to discount the time value of extracted cash and payments, supply `annualOpportunityRate`). For example, extracting `$50,000.00` on a `$400,000.00` appraised home with HPA 78% PMI:

```sh
planfi ops sample compare-mortgage-refinance \
  | jq '. + {cashOutAmount:{currency:"USD",amount:"50000.00"},appraisedValue:{currency:"USD",amount:"400000.00"},pmiDropRule:"hpa_78_scheduled",newPMI:{monthly:{currency:"USD",amount:"180.00"}},horizonMonths:0}' \
  | planfi --json ops compare-mortgage-refinance
```

  This returns `refinance.openingPrincipal` `$350,000.00`, `netCashProceeds` `$44,000.00`, `newLtvBps` `8750`, `derivedNewPmiMonths` `84` (`$15,120.00` total PMI), and month-0 `atHorizon.netWorthSavings` `-$6,000.00` (closing costs and points only).
- **Opt-in federal after-tax MID and points amortization (`federalTax`):** Supply optional `"federalTax": {"marginalRateBps": 2400, "itemizing": true}` (with optional `acquisitionDebtLimit`, defaulting to `$750,000.00` under IRC §163(h)(3), and optional `unamortizedOldPoints`, defaulting to `$0.00` under IRC §461(g)) to emit `afterTaxNetWorthSavings` on every snapshot alongside nullable `afterTaxBreakEvenMonth` and `afterTaxReversalMonth`. Omitting `federalTax` leaves pre-tax output unchanged; `"itemizing": false` produces after-tax savings identical to pre-tax savings. For itemizing households, deductible mortgage interest on each side is scaled by `min(1, acquisitionDebtLimit / openingPrincipal)`, new `discountPoints` amortize ratably over `newTermMonths`, and `unamortizedOldPoints` receive an immediate write-off credit of `unamortizedOldPoints * marginalRateBps` at month 0 on the refinance side (versus ratable amortization over `currentRemainingMonths` on the keep side). State income tax is out of scope.

```sh
planfi ops sample compare-mortgage-refinance \
  | jq '.federalTax = {"marginalRateBps": 2400, "itemizing": true}' \
  | planfi --json ops compare-mortgage-refinance
```

  On the bundled `$300,000.00` sample at a `24%` federal marginal rate, after-tax net-worth break-even moves from month `21` to month `27` (`+$6,277.96` at month `60`, reversing at month `235`, `-$37,273.51` at month `360`). On a `$1,000,000.00` balance, the default `$750,000.00` cap pro-rates deductible interest to `75%` (`+$38,053.74` at month `60` at `24%`; `+$33,643.86` at `35%`, breaking even at month `8` versus month `10` under a grandfathered `$1,000,000.00` cap).
- **Unsupported elections and paid-off loans:** A resolved principal of `$0.00` returns `status: "no_outstanding_balance"`. Declaring any `specialCircumstances` (`adjustable_rate`, `balloon`, `cash_out`, `fha_or_va`, `interest_only`, `opportunity_cost`, `prepayment_penalty`, `tax_deduction`) or supplying a `currentMonthlyPI` override that cannot retire the loan by maturity returns `status: "unsupported"` with sorted `reasons[]` and withholds savings and derived LTV/cash-out fields.
