# Inherited stock

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory. Each SQLite file is a separate synthetic household.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "example",
    "name": "Taxable investment account",
    "owners": ["Alder"],
    "kind": "brokerage",
    "institution": "Example",
    "asOf": "2026-03-01",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1100.00"}},
    "holdings": [
      {"name": "Settled USD", "assetClass": "cash", "value": {"currency": "USD", "amount": "0.00"}},
      {
        "name": "Ten shares",
        "assetClass": "us_equity",
        "symbol": "EX",
        "lot": {"id": "lot", "acquired": "2026-02-01", "acquisitionType": "inherited", "shares": 10},
        "value": {"currency": "USD", "amount": "1100.00"},
        "costBasis": {"currency": "USD", "amount": "1000.00"}
      }
    ]
  }
}
JSON

./planfi --db "$work/household.sqlite" ops rebalance-with-accounts <<'JSON'
{
  "accountIds": ["example"],
  "taxYear": 2026,
  "ordinaryTaxableIncome": {"currency": "USD", "amount": "100000.00"},
  "filingStatus": "single",
  "targets": [{"assetClass": "bonds", "targetPct": 1}]
}
JSON

./planfi --db "$work/household.sqlite" ops post-brokerage-trade <<'JSON'
{
  "account": "example",
  "revision": 1,
  "trade": {
    "id": "disposed",
    "side": "sell",
    "date": "2026-03-01",
    "symbol": "EX",
    "lotId": "lot",
    "shares": 10,
    "price": {"currency": "USD", "amount": "110.00"},
    "commission": {"currency": "USD", "amount": "0.00"}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops post-brokerage-trade <<'JSON'
{
  "account": "example",
  "revision": 1,
  "trade": {
    "id": "disposed",
    "side": "sell",
    "date": "2026-03-01",
    "symbol": "EX",
    "lotId": "lot",
    "shares": 10,
    "price": {"currency": "USD", "amount": "110.00"},
    "commission": {"currency": "USD", "amount": "0.00"}
  }
}
JSON

# Start comparison 1 in a separate sample database.
./planfi --db "$work/comparison-1.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "example",
    "name": "Taxable investment account",
    "owners": ["Alder"],
    "kind": "brokerage",
    "institution": "Example",
    "asOf": "2026-03-01",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1100.00"}},
    "holdings": [
      {"name": "Settled USD", "assetClass": "cash", "value": {"currency": "USD", "amount": "0.00"}},
      {
        "name": "Ten shares",
        "assetClass": "us_equity",
        "symbol": "EX",
        "lot": {"id": "lot", "acquired": "2026-02-01", "acquisitionType": "purchase", "shares": 10},
        "value": {"currency": "USD", "amount": "1100.00"},
        "costBasis": {"currency": "USD", "amount": "1000.00"}
      }
    ]
  }
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops rebalance-with-accounts <<'JSON'
{
  "accountIds": ["example"],
  "taxYear": 2026,
  "ordinaryTaxableIncome": {"currency": "USD", "amount": "100000.00"},
  "filingStatus": "single",
  "targets": [{"assetClass": "bonds", "targetPct": 1}]
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops post-brokerage-trade <<'JSON'
{
  "account": "example",
  "revision": 1,
  "trade": {
    "id": "disposed",
    "side": "sell",
    "date": "2026-03-01",
    "symbol": "EX",
    "lotId": "lot",
    "shares": 10,
    "price": {"currency": "USD", "amount": "110.00"},
    "commission": {"currency": "USD", "amount": "0.00"}
  }
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops post-brokerage-trade <<'JSON'
{
  "account": "example",
  "revision": 1,
  "trade": {
    "id": "disposed",
    "side": "sell",
    "date": "2026-03-01",
    "symbol": "EX",
    "lotId": "lot",
    "shares": 10,
    "price": {"currency": "USD", "amount": "110.00"},
    "commission": {"currency": "USD", "amount": "0.00"}
  }
}
JSON
```
