# Brokerage trades

Follow a purchase and sale through the settled cash and the shares left in the original lot. Reconcile the closing balance to the $1,093 statement.

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory.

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
    "commission": {"currency": "USD", "amount": "5.00"}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops post-brokerage-trade <<'JSON'
{
  "account": "juniper",
  "revision": 2,
  "trade": {
    "id": "sell-1",
    "date": "2026-02-02",
    "side": "sell",
    "lotId": "buy-1",
    "symbol": "DEMO",
    "shares": 4,
    "price": {"currency": "USD", "amount": "60.00"},
    "commission": {"currency": "USD", "amount": "2.00"}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops post-brokerage-trade <<'JSON'
{
  "account": "juniper",
  "revision": 2,
  "trade": {
    "id": "sell-1",
    "date": "2026-02-02",
    "side": "sell",
    "lotId": "buy-1",
    "symbol": "DEMO",
    "shares": 4,
    "price": {"currency": "USD", "amount": "60.00"},
    "commission": {"currency": "USD", "amount": "2.00"}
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
    "asOf": "2026-02-02",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1093.00"}},
    "holdings": [
      {"name": "Settled cash", "assetClass": "cash", "value": {"currency": "USD", "amount": "733.00"}},
      {
        "name": "DEMO",
        "symbol": "DEMO",
        "assetClass": "us_equity",
        "value": {"currency": "USD", "amount": "360.00"},
        "costBasis": {"currency": "USD", "amount": "303.00"},
        "lot": {"id": "buy-1", "acquired": "2026-01-05", "shares": 6}
      }
    ]
  },
  "revision": 3,
  "reconcileTrades": true
}
JSON

./planfi --db "$work/household.sqlite" ops portfolio-performance <<'JSON'
{"accountIds": ["juniper"], "from": "2026-01-02", "through": "2026-02-02"}
JSON
```
