# Track a lender payment

A bank debit tells you how much left checking. Use the lender's statement to identify the principal paid and interest charged. PlanFi keeps one cash posting and reduces the selected loan by the principal. It never guesses a split from the payee, interest rate or category labels.

1. Create an opening balance with `ops save-lender-loan`. Supply a stable lowercase `id`, the opening `date` and a positive USD `principal` outstanding before that day's payments. To change the observation, supply its current `revision`.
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

Use `ops compare-debt-payoff` (or `h.CompareDebtPayoff` and standalone `planning.CompareDebtPayoff` in Go) to compare **baseline** (contractual minimums only, releasing each retired minimum to the household), **avalanche** (highest APR first), and **snowball** (lowest post-minimum remaining balance first) from the same dated principal balances.

Each saved selection in `savedLoans` resolves its active `remainingDebt` at the inclusive close of `asOf` in one read transaction, ignoring escrow and requiring no household cash observation. Archived, missing, pre-opening, or already settled saved loans fail the whole comparison cleanly. You may supply `savedLoans`, `inlineLoans`, or both; inline-only calls run without opening a household database. Supply `apr` as a nominal annual fraction from `0` through `1` in `0.000001` increments (for example `0.06125` for 6.125%).

Monthly interest accrues on each active loan’s opening balance using exact integer millionths rounded half-up to the nearest cent, paying interest before principal. Both accelerated strategies fix the monthly principal-and-interest pool at the opening sum of minimums plus `extraMonthlyPayment`, rolling retired minimums forward and breaking ties deterministically (avalanche: descending APR, ascending post-minimum balance, ascending ID; snowball: ascending post-minimum balance, descending APR, ascending ID). When a strategy cannot prove payoff within 1,200 months or is provably unable to retire all loans, it returns `horizon_exceeded` or `insufficient_payment` with `null` lifetime totals and savings instead of issuing a misleading debt-free date.

```sh
book="$(mktemp -d)/household.sqlite"
planfi --db "$book" --json ops save-lender-loan <<'EOF'
{"id":"card-high","date":"2026-01-01","principal":{"currency":"USD","amount":"5000.00"}}
EOF
planfi --db "$book" --json ops compare-debt-payoff <<'EOF'
{
  "asOf": "2026-01-31",
  "extraMonthlyPayment": {"currency": "USD", "amount": "200.00"},
  "savedLoans": [
    {"loanId": "card-high", "apr": 0.24, "minPayment": {"currency": "USD", "amount": "150.00"}}
  ],
  "inlineLoans": [
    {"id": "auto-small", "balance": {"currency": "USD", "amount": "2000.00"}, "apr": 0.06, "minPayment": {"currency": "USD", "amount": "100.00"}}
  ]
}
EOF
```

On this synthetic pair, baseline pays off in `2030-09` (56 months, `$3,434.68` interest), avalanche pays off in `2027-07` (18 months, `$1,056.26` interest, saving `$2,378.42` and 38 months), and snowball pays off in `2027-08` (19 months, `$1,307.37` interest, saving `$2,127.31` and 37 months). Fees, escrow, variable rates and daily proration are outside this schedule.
