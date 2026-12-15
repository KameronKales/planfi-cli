# Run a month-end brokerage sweep review and record the transfer

This walkthrough composes month-end closing cash, automatic next-open-month quote date resolution after confirmation, outstanding card statements, reserve breakdown, and missing-input diagnostics using `ops month-end-sweep-review`, then records and replays the actual transfer via `planfi invest transfer -from budget -to brokerage`.

```sh
set -eu
db="$(mktemp -d)/sweep-review.sqlite"

# 1. Seed a synthetic household: $60,000.00 cash, $10,000.00 brokerage,
#    $4,000.00 February rent, $1,000.00 roof earmark, and one credit card.
echo '{"date":"2025-01-01","amount":{"currency":"USD","amount":"60000.00"}}' |
  ./planfi --db "$db" --json ops set-opening-cash
echo '{"account":{"id":"broker","name":"Example Brokerage","owners":["alex"],"institution":"Example Custodian","kind":"brokerage","asOf":"2025-01-01","balance":{"status":"known","value":{"currency":"USD","amount":"10000.00"}}}}' |
  ./planfi --db "$db" --json ops save-investment-account
echo '{"entry":{"id":"rent-feb","name":"February Rent","kind":"expense","frequency":"once","startDate":"2025-02-09","amount":{"currency":"USD","amount":"4000.00"}}}' |
  ./planfi --db "$db" --json ops save-entry
echo '{"id":"roof-jan","date":"2025-01-15","to":"roof","amount":{"currency":"USD","amount":"1000.00"}}' |
  ./planfi --db "$db" --json ops move-category-funds
echo '{"id":"everyday","name":"Everyday Card","closing_day":26,"payment_day":20}' |
  ./planfi --db "$db" budget save-card -
echo '{"card_id":"everyday","payment_month":"2025-01","amount_cents":0}' |
  ./planfi --db "$db" budget save-card-statement -

# 2. Month-end review before confirmation (omitting accountId and fundingSource).
#    Shows projected closing cash ($60,000.00 on 2025-01-31), outstanding 2025-02
#    card statement, missingInputs ["destination_account","funding_source"],
#    and a provisional $2,500.00 household breakdown on limiting date 2025-02-09.
echo '{"month":"2025-01","throughDate":"2025-02-28","reserveFloor":{"currency":"USD","amount":"50000.00"},"shareBps":5000}' |
  ./planfi --db "$db" --json ops month-end-sweep-review

# 3. Enter the February card statement ($2,499.97) and confirm January actual cash ($59,500.00).
echo '{"card_id":"everyday","payment_month":"2025-02","amount_cents":249997}' |
  ./planfi --db "$db" budget save-card-statement -
echo '{"month":"2025-01","actual":{"currency":"USD","amount":"59500.00"}}' |
  ./planfi --db "$db" --json ops reconcile-month

# 4. Re-run the review with the destination brokerage account.
#    quoteDate automatically advances to 2025-02-01 (next_open_month),
#    readiness becomes "ready", surplus is $2,000.03, and 50% proposes $1,000.01.
echo '{"month":"2025-01","throughDate":"2025-02-28","accountId":"broker","reserveFloor":{"currency":"USD","amount":"50000.00"},"shareBps":5000}' |
  ./planfi --db "$db" --json ops month-end-sweep-review

# 5. Add the paying checking/savings fundingSource timeline.
#    Checking floor ($50,200.00) caps the transfer at $800.03 (limitingConstraint: "source").
cat <<'EOF' | ./planfi --db "$db" --json ops month-end-sweep-review
{
  "month": "2025-01",
  "throughDate": "2025-02-28",
  "accountId": "broker",
  "reserveFloor": {"currency": "USD", "amount": "50000.00"},
  "shareBps": 5000,
  "fundingSource": {
    "accountId": "checking",
    "accounts": [
      {
        "id": "checking",
        "openingCash": {"date": "2025-02-01", "amount": {"currency": "USD", "amount": "57500.00"}},
        "reserveFloor": {"currency": "USD", "amount": "50200.00"},
        "entries": [
          {"id": "rent-feb", "name": "February Rent", "kind": "expense", "frequency": "once", "startDate": "2025-02-09", "amount": {"currency": "USD", "amount": "4000.00"}},
          {"id": "card-feb", "name": "Everyday Card", "kind": "expense", "frequency": "once", "startDate": "2025-02-20", "amount": {"currency": "USD", "amount": "2499.97"}}
        ]
      },
      {
        "id": "savings",
        "openingCash": {"date": "2025-02-01", "amount": {"currency": "USD", "amount": "2000.00"}},
        "reserveFloor": {"currency": "USD", "amount": "0.00"},
        "entries": []
      }
    ]
  }
}
EOF

# 6. Create and link an Invest scenario ($10,000.00 brokerage) to 2025-02, then
#    record the actual $800.03 transfer and retry the same stable ID.
echo '{"scenario":"default","plan":{"age":40,"retirementAge":65,"lifeExpectancy":90,"years":1,"inflationRate":0,"safeWithdrawalRate":0.04,"desiredAnnualSpend":{"currency":"USD","amount":"0.00"},"cash":{"initialValue":{"currency":"USD","amount":"0.00"},"monthlyContribution":{"currency":"USD","amount":"0.00"},"annualAppreciationRate":0},"stocks":{"initialValue":{"currency":"USD","amount":"10000.00"},"monthlyContribution":{"currency":"USD","amount":"0.00"},"annualAppreciationRate":0}}}' |
  ./planfi --db "$db" --json ops create-scenario
./planfi --db "$db" invest use-budget-cash -link -month 2025-02

./planfi --db "$db" --json invest transfer -id sweep-2025-02-01 -on 2025-02-01 -from budget -to brokerage -amount 800.03
# Idempotent retry returns already_posted: true without duplicating either leg.
./planfi --db "$db" --json invest transfer -id sweep-2025-02-01 -on 2025-02-01 -from budget -to brokerage -amount 800.03

# 7. Confirm one Budget debit (-$800.03, 2025-02 closing $52,200.00) and one
#    brokerage credit ($10,800.03), then re-run the read-only review ($600.00 at 50%).
echo '{"month":"2025-02"}' | ./planfi --db "$db" --json ops budget-month
./planfi --db "$db" --json invest accounts
echo '{"month":"2025-01","throughDate":"2025-02-28","accountId":"broker","reserveFloor":{"currency":"USD","amount":"50000.00"},"shareBps":5000}' |
  ./planfi --db "$db" --json ops month-end-sweep-review
```

`month-end-sweep-review` runs inside a single read-only household snapshot and writes nothing. Actual transfers remain explicit actions via `planfi invest transfer -from budget -to brokerage` with a stable transfer ID.
