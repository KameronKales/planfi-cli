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
