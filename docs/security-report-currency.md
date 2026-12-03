# Security performance in the household currency

A US share rose from $100 to $110. A household that spends pounds saw its position fall from £80 to £77. Its custodian recorded 0.80 GBP per USD at the opening close and 0.70 at the closing close. The same holding gained $10 in dollars and lost £3 in pounds. Over these 365 days, its annualized personal returns were +10% and −3.75%.

From the repository root, use the inputs in `examples/security-currency`. This first household keeps its $50 cash alongside the stock.

```sh
cd examples/security-currency
db="$(mktemp -d)/household.sqlite"
planfi --db "$db" --json ops set-reporting-currency < pounds.json
planfi --db "$db" --json ops save-investment-account < opening.json
planfi --db "$db" --json ops save-investment-account < closing.json
planfi --db "$db" --json ops currency-security-report < report.json
planfi --db "$db" --json ops save-exchange-rates < rates.json
planfi --db "$db" --json ops currency-security-report < report.json
planfi --db "$db" ops currency-security-report --html < report.json > sterling.html
planfi --db "$db" --json ops security-report < report.json
```

The first currency report identifies the missing opening exchange rate. After loading rates, it reports the £3 security loss, a £5 loss on the cash and an £8 household loss. Open `sterling.html` locally to sort or filter the exported rows. Add `"currency": "USD"` to a currency-report request to override the saved setting for that read.

## Purchase between statement dates

Start a second household from the same opening. It spends its $50 cash on another share on July 2, at 0.75 GBP per USD. Its position closes at $160 (£112). The portfolio still ends at £112. The security contributed £112 − £80 − £37.50 = −£5.50. The remaining cash effect is −£2.50.

```sh
db="$(mktemp -d)/trade.sqlite"
planfi --db "$db" --json ops set-reporting-currency < pounds.json
planfi --db "$db" --json ops save-exchange-rates < rates.json
planfi --db "$db" --json ops save-investment-account < opening.json
planfi --db "$db" --json ops post-brokerage-trade < buy.json
planfi --db "$db" --json ops save-investment-account < after-purchase.json
planfi --db "$db" --json ops currency-security-report < report.json
```

The purchase had 182 days to the closing statement. The ACT/365 personal return solves £80 × (1 + r) + £37.50 × (1 + r)^(182/365) = £112, or about −5.5574%.

## Data and rounding

In Go call `Household.CurrencySecurityReport`. It reads USD security marks and settled cash amounts from fully identified statements, recorded trades, dividends and in-kind movements. It translates each statement balance, security mark and settlement separately on its effective date. External flows use their own dates, and transfers within the selected accounts cancel. Source amounts are multiplied using exact rational rates and rounded to the reporting currency’s minor unit with ties away from zero. The remainder captures cash, other assets and any per-line rounding difference.

The `rateEvidence` entries identify each valuation or flow date, the quote dates, directions and sources used. The [household currency guide](household-currency.md) describes eligible direct, reciprocal and EUR cross rates. A missing required rate produces an unavailable report. A known zero needs no rate. Returns require an identifiable solution. This report measures investment performance. Tax lots and tax liability require their own basis and jurisdiction-specific rules.
