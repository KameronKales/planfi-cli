# Which securities drove my portfolio gain?

For an existing household, select the accounts and the dates of the opening and closing statements in [request.json](../examples/security-contributions/request.json). With a CLI built from this revision, run:

```sh
planfi --db household.sqlite --json ops portfolio-performance < request.json
```

Set `securityAttribution` to `complete-records` once every security has a consistent statement symbol and all trades, distributions and in-kind transfers are recorded. This selection treats a security absent from a complete statement as zero; any unitemized amount represents cash or other residual. Omit it for the usual portfolio report when holdings are incomplete. Reuse a symbol only for the same security across these accounts.

Each security's USD gain is closing value less opening value, plus signed settled trade and dividend cash, less the net market value received in kind. The signed cash already includes trade commissions and the amount spent on dividend reinvestment. Transferring a position between two selected accounts cancels across the pair. The latest corrected statement for a date supplies that endpoint. Security gains plus `remainingGain` reconcile to household gain. The remainder can include interest on cash. An unidentified security, an over-itemized statement or an unknown account balance prevents the breakdown. The aggregate performance report still shows the calculations supported by the evidence.

When the selection has positive opening capital and no external flows during the period, `openingPortfolioPoints` is 100 times the position gain divided by the opening household balance. An external deposit, withdrawal or transfer across the selection boundary leaves the dollar results available and removes these percentages.

## Try it on a temporary household

Download the [opening statement](../examples/security-contributions/opening.json), [closing statement](../examples/security-contributions/closing.json), [correction](../examples/security-contributions/correction.json) and [request](../examples/security-contributions/request.json) into one directory. Run these commands there:

```sh
db="$(mktemp -d)/household.sqlite"
planfi --db "$db" --json ops save-investment-account < opening.json
planfi --db "$db" --json ops save-investment-account < closing.json
planfi --db "$db" --json ops portfolio-performance < request.json
planfi --db "$db" --json ops save-investment-account < correction.json
planfi --db "$db" --json ops portfolio-performance < request.json
```

Both cases have $100 opening, $110 closing and $10 of household gain. The original $65/$45 closing marks give symbol A $15 and symbol B −$5. The corrected $55/$55 marks give each $5. The cash and other remainder is zero in both cases. From Go, pass `SecurityAttribution: "complete-records"` in `planning.PortfolioPerformanceRequest` to `Household.PortfolioPerformance`.

## Did the timing of my purchases change my personal return?

Each named security includes its own annualized money-weighted return when its dated cash flows determine a unique rate. Opening market value and later purchases (including fees) supply capital; sales and net cash distributions return capital. A crossing in-kind transfer supplies or returns capital at the transfer-date market value. Transfers within the selected household cancel. The rate uses actual days and a 365-day year. An unavailable rate has an explanation in `moneyWeightedUnavailable`; a known zero return is reported as zero.

In this [sample directory](../examples/security-personal-return/), the family holds $50 in one share and $50 in cash, buys one further share for $50, and ends with two $55 shares. Run the commands in that directory. To compare different timing, change `when` to `early`, `midyear` or `late` and run all six lines again in a fresh sample household.

```sh
when=midyear
db="$(mktemp -d)/household.sqlite"
planfi --db "$db" --json ops save-investment-account < opening.json
planfi --db "$db" --json ops post-brokerage-trade < "purchase-$when.json"
planfi --db "$db" --json ops save-investment-account < "closing-$when.json"
planfi --db "$db" --json ops portfolio-performance < request.json
```

The account gained $10 and returned 10% in all three runs. The security's personal return was 10.0144% with the January 1 purchase, 13.4878% with July 1, and 19.9502% with December 29 because the second $50 was invested for different lengths of time.

## Explore or share a private report

With a CLI built from this revision, save [report.json](../examples/security-report/report.json) and [losses.json](../examples/security-report/losses.json) beside the [opening](../examples/security-contributions/opening.json), [closing](../examples/security-contributions/closing.json) and [corrected closing](../examples/security-contributions/correction.json) statements. To explore a synthetic household, run:

```sh
db="$(mktemp -d)/household.sqlite"
planfi --db "$db" --json ops save-investment-account < opening.json
planfi --db "$db" --json ops save-investment-account < closing.json
planfi --db "$db" ops security-report --html < report.json > report.html
planfi --db "$db" --json ops security-report < losses.json
planfi --db "$db" --json ops save-investment-account < correction.json
planfi --db "$db" --json ops security-report < losses.json
```

Open `report.html` in a browser. It works offline. Sort a column, search a symbol, filter on gain or closing value, or hide an optional column. The gain in displayed rows updates as you filter. In the original sample, the losing position is B at −$5 while the household gained $10. After the correction both positions gained $5. The filtered JSON then returns no losing positions and a known $0 subtotal. Generate the HTML again to include a later statement.

Use your own database path and edit the account IDs and dates for a real household. Set `completeRecords` to true only when the statements identify every security and all intervening trades, distributions and transfers have been recorded. Unknown attribution remains unknown. Zero closing value can mean a worthless or transferred position as well as a sale. Unavailable personal returns sort last in either direction.

The request’s optional `view` accepts `symbolContains`, `outcome` (all, gain, loss, flat), `closingValue` (all, positive, zero), `sortBy` (symbol, opening, closing, gain, personalReturn), and `direction` (ascending, descending). The default order is highest gain first. Equal metrics use symbol order. The HTML includes only the requested rows plus household-level totals, and its browser controls can narrow those rows further. Keep the file private if it contains household information. From Go, use `Household.SecurityReport(ctx, planning.SecurityReportRequest{...})` for the same typed rows and subtotals.

Use the [household-currency security report](security-report-currency.md) for gains, losses and personal returns using dated exchange rates.
