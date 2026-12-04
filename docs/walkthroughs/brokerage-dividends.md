# Brokerage dividends

Compare receiving a $50 dividend as settled cash with reinvesting it in another share. Both statements close at $1,050. Inspect the lots and the net external flow in each performance report.

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory. Each SQLite file is a separate synthetic household.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "juniper",
    "name": "Juniper brokerage",
    "institution": "Example Broker",
    "owners": ["Avery"],
    "kind": "brokerage",
    "asOf": "2026-01-02",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1000.00"}},
    "holdings": [{"name": "Settled cash", "assetClass": "cash", "value": {"currency": "USD", "amount": "1000.00"}}]
  }
}
JSON

./planfi --db "$work/household.sqlite" ops post-brokerage-trade <<'JSON'
{
  "account": "juniper",
  "revision": 1,
  "trade": {
    "id": "buy-1",
    "date": "2026-01-05",
    "side": "buy",
    "symbol": "DEMO",
    "shares": 10,
    "price": {"currency": "USD", "amount": "50.00"},
    "commission": {"currency": "USD", "amount": "0.00"}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops post-brokerage-dividend <<'JSON'
{
  "account": "juniper",
  "revision": 2,
  "dividend": {
    "id": "distribution-1",
    "date": "2026-01-20",
    "symbol": "DEMO",
    "amount": {"currency": "USD", "amount": "50.00"}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "juniper",
    "name": "Juniper brokerage",
    "institution": "Example Broker",
    "owners": ["Avery"],
    "kind": "brokerage",
    "asOf": "2026-01-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1050.00"}},
    "holdings": [
      {"name": "Settled cash", "assetClass": "cash", "value": {"currency": "USD", "amount": "550.00"}},
      {
        "name": "DEMO",
        "symbol": "DEMO",
        "assetClass": "us_equity",
        "value": {"currency": "USD", "amount": "500.00"},
        "costBasis": {"currency": "USD", "amount": "500.00"},
        "lot": {"id": "buy-1", "acquired": "2026-01-05", "shares": 10}
      }
    ]
  },
  "revision": 3,
  "reconcileTrades": true
}
JSON

./planfi --db "$work/household.sqlite" ops post-brokerage-dividend <<'JSON'
{
  "account": "juniper",
  "revision": 2,
  "dividend": {
    "id": "distribution-1",
    "date": "2026-01-20",
    "symbol": "DEMO",
    "amount": {"currency": "USD", "amount": "50.00"}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops portfolio-performance <<'JSON'
{"accountIds": ["juniper"], "from": "2026-01-02", "through": "2026-01-31"}
JSON

# Start comparison 1 in a separate sample database.
./planfi --db "$work/comparison-1.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "juniper",
    "name": "Juniper brokerage",
    "institution": "Example Broker",
    "owners": ["Avery"],
    "kind": "brokerage",
    "asOf": "2026-01-02",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1000.00"}},
    "holdings": [{"name": "Settled cash", "assetClass": "cash", "value": {"currency": "USD", "amount": "1000.00"}}]
  }
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops post-brokerage-trade <<'JSON'
{
  "account": "juniper",
  "revision": 1,
  "trade": {
    "id": "buy-1",
    "date": "2026-01-05",
    "side": "buy",
    "symbol": "DEMO",
    "shares": 10,
    "price": {"currency": "USD", "amount": "50.00"},
    "commission": {"currency": "USD", "amount": "0.00"}
  }
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops post-brokerage-dividend <<'JSON'
{
  "account": "juniper",
  "revision": 2,
  "dividend": {
    "id": "distribution-1",
    "date": "2026-01-20",
    "symbol": "DEMO",
    "amount": {"currency": "USD", "amount": "50.00"},
    "reinvestment": {"shares": 1, "price": {"currency": "USD", "amount": "50.00"}}
  }
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "juniper",
    "name": "Juniper brokerage",
    "institution": "Example Broker",
    "owners": ["Avery"],
    "kind": "brokerage",
    "asOf": "2026-01-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1050.00"}},
    "holdings": [
      {"name": "Settled cash", "assetClass": "cash", "value": {"currency": "USD", "amount": "500.00"}},
      {
        "name": "DEMO",
        "symbol": "DEMO",
        "assetClass": "us_equity",
        "value": {"currency": "USD", "amount": "500.00"},
        "costBasis": {"currency": "USD", "amount": "500.00"},
        "lot": {"id": "buy-1", "acquired": "2026-01-05", "shares": 10}
      },
      {
        "name": "DEMO",
        "symbol": "DEMO",
        "assetClass": "us_equity",
        "value": {"currency": "USD", "amount": "50.00"},
        "costBasis": {"currency": "USD", "amount": "50.00"},
        "lot": {"id": "distribution-1", "acquired": "2026-01-20", "shares": 1}
      }
    ]
  },
  "revision": 3,
  "reconcileTrades": true
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops post-brokerage-dividend <<'JSON'
{
  "account": "juniper",
  "revision": 2,
  "dividend": {
    "id": "distribution-1",
    "date": "2026-01-20",
    "symbol": "DEMO",
    "amount": {"currency": "USD", "amount": "50.00"},
    "reinvestment": {"shares": 1, "price": {"currency": "USD", "amount": "50.00"}}
  }
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops portfolio-performance <<'JSON'
{"accountIds": ["juniper"], "from": "2026-01-02", "through": "2026-01-31"}
JSON
```
