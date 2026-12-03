# Brokerage holding period

Compare sales on the anniversary of a purchase and on the following day. The sale receipt identifies the original acquisition date and whether the gain is short or long term.

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory. Each SQLite file is a separate synthetic household.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "alder",
    "name": "Alder account",
    "owners": ["Robin"],
    "institution": "Example",
    "kind": "brokerage",
    "asOf": "2026-03-03",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1020.00"}},
    "holdings": [
      {"name": "Settled USD", "assetClass": "cash", "value": {"currency": "USD", "amount": "20.00"}},
      {
        "name": "Ordinary stock",
        "assetClass": "us_equity",
        "symbol": "EX",
        "lot": {"id": "purchase", "acquired": "2025-03-03", "shares": 10},
        "value": {"currency": "USD", "amount": "1000.00"},
        "costBasis": {"currency": "USD", "amount": "800.00"}
      }
    ]
  }
}
JSON

./planfi --db "$work/household.sqlite" ops rebalance-with-accounts <<'JSON'
{
  "accountIds": ["alder"],
  "filingStatus": "single",
  "ordinaryTaxableIncome": {"currency": "USD", "amount": "100000.00"},
  "taxYear": 2026,
  "targets": [{"assetClass": "bonds", "targetPct": 1}]
}
JSON

./planfi --db "$work/household.sqlite" ops post-brokerage-trade <<'JSON'
{
  "account": "alder",
  "revision": 1,
  "trade": {
    "id": "sale",
    "date": "2026-03-03",
    "side": "sell",
    "symbol": "EX",
    "lotId": "purchase",
    "shares": 10,
    "price": {"currency": "USD", "amount": "100.00"},
    "commission": {"currency": "USD", "amount": "0.00"}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops post-brokerage-trade <<'JSON'
{
  "account": "alder",
  "revision": 1,
  "trade": {
    "id": "sale",
    "date": "2026-03-03",
    "side": "sell",
    "symbol": "EX",
    "lotId": "purchase",
    "shares": 10,
    "price": {"currency": "USD", "amount": "100.00"},
    "commission": {"currency": "USD", "amount": "0.00"}
  }
}
JSON

# Start comparison 1 in a separate sample database.
./planfi --db "$work/comparison-1.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "alder",
    "name": "Alder account",
    "owners": ["Robin"],
    "institution": "Example",
    "kind": "brokerage",
    "asOf": "2026-03-04",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1020.00"}},
    "holdings": [
      {"name": "Settled USD", "assetClass": "cash", "value": {"currency": "USD", "amount": "20.00"}},
      {
        "name": "Ordinary stock",
        "assetClass": "us_equity",
        "symbol": "EX",
        "lot": {"id": "purchase", "acquired": "2025-03-03", "shares": 10},
        "value": {"currency": "USD", "amount": "1000.00"},
        "costBasis": {"currency": "USD", "amount": "800.00"}
      }
    ]
  }
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops rebalance-with-accounts <<'JSON'
{
  "accountIds": ["alder"],
  "filingStatus": "single",
  "ordinaryTaxableIncome": {"currency": "USD", "amount": "100000.00"},
  "taxYear": 2026,
  "targets": [{"assetClass": "bonds", "targetPct": 1}]
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops post-brokerage-trade <<'JSON'
{
  "account": "alder",
  "revision": 1,
  "trade": {
    "id": "sale",
    "date": "2026-03-04",
    "side": "sell",
    "symbol": "EX",
    "lotId": "purchase",
    "shares": 10,
    "price": {"currency": "USD", "amount": "100.00"},
    "commission": {"currency": "USD", "amount": "0.00"}
  }
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops post-brokerage-trade <<'JSON'
{
  "account": "alder",
  "revision": 1,
  "trade": {
    "id": "sale",
    "date": "2026-03-04",
    "side": "sell",
    "symbol": "EX",
    "lotId": "purchase",
    "shares": 10,
    "price": {"currency": "USD", "amount": "100.00"},
    "commission": {"currency": "USD", "amount": "0.00"}
  }
}
JSON
```
