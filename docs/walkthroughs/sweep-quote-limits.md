# Compare the cash limits on a brokerage sweep

Use a development build that exposes `operatingCashLimit` in the `investable-surplus` result. The example protects a $50,000.00 household floor against $55,000.00 of operating cash.

```sh
db="$(mktemp -d)/budget.sqlite"
echo '{"date":"2030-01-01","amount":{"currency":"USD","amount":"55000.00"}}' |
  ./planfi --db "$db" ops set-opening-cash
echo '{"account":{"id":"broker","name":"Example Brokerage","owners":["alex"],"institution":"Example Custodian","kind":"brokerage","asOf":"2030-01-01","balance":{"status":"known","value":{"currency":"USD","amount":"0.00"}}}}' |
  ./planfi --db "$db" ops save-investment-account
echo '{"id":"roof","date":"2030-01-01","to":"roof","amount":{"currency":"USD","amount":"4000.00"}}' |
  ./planfi --db "$db" ops move-category-funds
./planfi --db "$db" --json ops investable-surplus <<'JSON'
{"date":"2030-01-01","throughDate":"2030-01-20","accountId":"broker","reserveFloor":{"currency":"USD","amount":"50000.00"},"shareBps":10000}
JSON
./planfi --db "$db" --json ops investable-surplus <<'JSON'
{
  "date":"2030-01-01","throughDate":"2030-01-20","accountId":"broker",
  "reserveFloor":{"currency":"USD","amount":"50000.00"},"shareBps":10000,
  "fundingSource":{
    "accountId":"checking",
    "accounts":[
      {"id":"checking","openingCash":{"date":"2030-01-01","amount":{"currency":"USD","amount":"53000.00"}},"reserveFloor":{"currency":"USD","amount":"51000.00"},"entries":[]},
      {"id":"savings","openingCash":{"date":"2030-01-01","amount":{"currency":"USD","amount":"2000.00"}},"reserveFloor":{"currency":"USD","amount":"0.00"},"entries":[]}
    ],
    "transfers":[{"id":"shift","date":"2030-01-05","from":"checking","to":"savings","amount":{"currency":"USD","amount":"1200.00"}}]
  }
}
JSON
```

The operating headroom is $5,000.00 on January 1. After the $4,000.00 roof earmark, the household limit is $1,000.00. The first quote reports the funding check as unavailable. In the second quote, the January 5 movement to savings reduces checking to $51,800.00. Checking's own $51,000.00 floor caps the sweep at $800.00 and the binding constraint is `source`. The internal movement leaves household operating cash unchanged.
