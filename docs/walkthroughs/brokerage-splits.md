# Brokerage splits

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory. Each SQLite file is a separate synthetic household.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "juniper",
    "name": "Juniper brokerage",
    "owners": ["Avery"],
    "institution": "Example Broker",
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
    "shares": 3,
    "price": {"currency": "USD", "amount": "40.00"},
    "commission": {"currency": "USD", "amount": "0.00"}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops post-brokerage-trade <<'JSON'
{
  "account": "juniper",
  "revision": 2,
  "trade": {
    "id": "buy-2",
    "date": "2026-01-06",
    "side": "buy",
    "symbol": "DEMO",
    "shares": 1.5,
    "price": {"currency": "USD", "amount": "40.00"},
    "commission": {"currency": "USD", "amount": "0.00"}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops post-brokerage-split <<'JSON'
{
  "account": "juniper",
  "revision": 3,
  "split": {"id": "issuer-split", "date": "2026-01-15", "symbol": "DEMO", "newShares": 2, "oldShares": 1}
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "juniper",
    "name": "Juniper brokerage",
    "owners": ["Avery"],
    "institution": "Example Broker",
    "kind": "brokerage",
    "asOf": "2026-01-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1000.00"}},
    "holdings": [
      {"name": "Settled cash", "assetClass": "cash", "value": {"currency": "USD", "amount": "820.00"}},
      {
        "name": "DEMO",
        "symbol": "DEMO",
        "assetClass": "us_equity",
        "value": {"currency": "USD", "amount": "120.00"},
        "costBasis": {"currency": "USD", "amount": "120.00"},
        "lot": {"id": "buy-1", "acquired": "2026-01-05", "shares": 6}
      },
      {
        "name": "DEMO",
        "symbol": "DEMO",
        "assetClass": "us_equity",
        "value": {"currency": "USD", "amount": "60.00"},
        "costBasis": {"currency": "USD", "amount": "60.00"},
        "lot": {"id": "buy-2", "acquired": "2026-01-06", "shares": 3}
      }
    ]
  },
  "revision": 4,
  "reconcileTrades": true
}
JSON

./planfi --db "$work/household.sqlite" ops portfolio-performance <<'JSON'
{"accountIds": ["juniper"], "from": "2026-01-02", "through": "2026-01-31"}
JSON

./planfi --db "$work/household.sqlite" ops post-brokerage-split <<'JSON'
{
  "account": "juniper",
  "revision": 3,
  "split": {"id": "issuer-split", "date": "2026-01-15", "symbol": "DEMO", "newShares": 2, "oldShares": 1}
}
JSON

./planfi --db "$work/household.sqlite" ops post-brokerage-trade <<'JSON'
{
  "account": "juniper",
  "revision": 5,
  "trade": {
    "id": "sell-after-split",
    "date": "2026-02-02",
    "side": "sell",
    "symbol": "DEMO",
    "lotId": "buy-2",
    "shares": 1.5,
    "price": {"currency": "USD", "amount": "22.00"},
    "commission": {"currency": "USD", "amount": "0.00"}
  }
}
JSON

# Start comparison 1 in a separate sample database.
./planfi --db "$work/comparison-1.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "juniper",
    "name": "Juniper brokerage",
    "owners": ["Avery"],
    "institution": "Example Broker",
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
    "shares": 3,
    "price": {"currency": "USD", "amount": "40.00"},
    "commission": {"currency": "USD", "amount": "0.00"}
  }
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops post-brokerage-trade <<'JSON'
{
  "account": "juniper",
  "revision": 2,
  "trade": {
    "id": "buy-2",
    "date": "2026-01-06",
    "side": "buy",
    "symbol": "DEMO",
    "shares": 1.5,
    "price": {"currency": "USD", "amount": "40.00"},
    "commission": {"currency": "USD", "amount": "0.00"}
  }
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops post-brokerage-split <<'JSON'
{
  "account": "juniper",
  "revision": 3,
  "split": {"id": "issuer-split", "date": "2026-01-15", "symbol": "DEMO", "newShares": 1, "oldShares": 2}
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "juniper",
    "name": "Juniper brokerage",
    "owners": ["Avery"],
    "institution": "Example Broker",
    "kind": "brokerage",
    "asOf": "2026-01-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1000.00"}},
    "holdings": [
      {"name": "Settled cash", "assetClass": "cash", "value": {"currency": "USD", "amount": "820.00"}},
      {
        "name": "DEMO",
        "symbol": "DEMO",
        "assetClass": "us_equity",
        "value": {"currency": "USD", "amount": "120.00"},
        "costBasis": {"currency": "USD", "amount": "120.00"},
        "lot": {"id": "buy-1", "acquired": "2026-01-05", "shares": 1.5}
      },
      {
        "name": "DEMO",
        "symbol": "DEMO",
        "assetClass": "us_equity",
        "value": {"currency": "USD", "amount": "60.00"},
        "costBasis": {"currency": "USD", "amount": "60.00"},
        "lot": {"id": "buy-2", "acquired": "2026-01-06", "shares": 0.75}
      }
    ]
  },
  "revision": 4,
  "reconcileTrades": true
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops portfolio-performance <<'JSON'
{"accountIds": ["juniper"], "from": "2026-01-02", "through": "2026-01-31"}
JSON

./planfi --db "$work/comparison-1.sqlite" ops post-brokerage-split <<'JSON'
{
  "account": "juniper",
  "revision": 3,
  "split": {"id": "issuer-split", "date": "2026-01-15", "symbol": "DEMO", "newShares": 1, "oldShares": 2}
}
JSON
```
