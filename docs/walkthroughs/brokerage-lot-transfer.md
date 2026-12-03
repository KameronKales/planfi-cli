# Brokerage lot transfer

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "cedar",
    "name": "cedar",
    "institution": "Example Cedar Custody",
    "owners": ["Robin"],
    "kind": "brokerage",
    "asOf": "2026-02-27",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "500.00"}},
    "holdings": [
      {"name": "Settled USD", "assetClass": "cash", "value": {"currency": "USD", "amount": "0.00"}},
      {
        "name": "Example stock",
        "symbol": "EXAMPLE",
        "assetClass": "us_equity",
        "value": {"currency": "USD", "amount": "500.00"},
        "costBasis": {"currency": "USD", "amount": "300.00"},
        "lot": {"id": "purchase-2020", "shares": 10, "acquired": "2020-03-03"}
      }
    ]
  },
  "revision": 0
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "alder",
    "name": "alder",
    "institution": "Example Alder Custody",
    "owners": ["Robin"],
    "kind": "brokerage",
    "asOf": "2026-02-27",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "0.00"}},
    "holdings": [{"name": "Settled USD", "assetClass": "cash", "value": {"currency": "USD", "amount": "0.00"}}]
  },
  "revision": 0
}
JSON

./planfi --db "$work/household.sqlite" ops transfer-brokerage-lot <<'JSON'
{
  "id": "move-four",
  "date": "2026-03-02",
  "fromAccount": "cedar",
  "toAccount": "alder",
  "fromRevision": 1,
  "toRevision": 1,
  "lotId": "purchase-2020",
  "shares": 4,
  "price": {"currency": "USD", "amount": "50.00"}
}
JSON

./planfi --db "$work/household.sqlite" ops transfer-brokerage-lot <<'JSON'
{
  "id": "move-four",
  "date": "2026-03-02",
  "fromAccount": "cedar",
  "toAccount": "alder",
  "fromRevision": 1,
  "toRevision": 1,
  "lotId": "purchase-2020",
  "shares": 4,
  "price": {"currency": "USD", "amount": "50.00"}
}
JSON

./planfi --db "$work/household.sqlite" ops get-investment-account <<'JSON'
{"account": "cedar"}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "cedar",
    "name": "cedar",
    "institution": "Example Cedar Custody",
    "owners": ["Robin"],
    "kind": "brokerage",
    "asOf": "2026-03-02",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "300.00"}},
    "holdings": [
      {"name": "Settled USD", "assetClass": "cash", "value": {"currency": "USD", "amount": "0.00"}},
      {
        "name": "Example stock",
        "symbol": "EXAMPLE",
        "assetClass": "us_equity",
        "value": {"currency": "USD", "amount": "300.00"},
        "costBasis": {"currency": "USD", "amount": "180.00"},
        "lot": {"id": "purchase-2020", "shares": 6, "acquired": "2020-03-03"}
      }
    ]
  },
  "revision": 2,
  "reconcileTrades": true
}
JSON

./planfi --db "$work/household.sqlite" ops get-investment-account <<'JSON'
{"account": "alder"}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "alder",
    "name": "alder",
    "institution": "Example Alder Custody",
    "owners": ["Robin"],
    "kind": "brokerage",
    "asOf": "2026-03-02",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "200.00"}},
    "holdings": [
      {"name": "Settled USD", "assetClass": "cash", "value": {"currency": "USD", "amount": "0.00"}},
      {
        "name": "Example stock",
        "symbol": "EXAMPLE",
        "assetClass": "us_equity",
        "value": {"currency": "USD", "amount": "200.00"},
        "costBasis": {"currency": "USD", "amount": "120.00"},
        "lot": {"id": "move-four", "shares": 4, "acquired": "2020-03-03"}
      }
    ]
  },
  "revision": 2,
  "reconcileTrades": true
}
JSON

./planfi --db "$work/household.sqlite" ops portfolio-performance <<'JSON'
{"accountIds": ["cedar", "alder"], "from": "2026-02-27", "through": "2026-03-02"}
JSON

./planfi --db "$work/household.sqlite" ops post-brokerage-trade <<'JSON'
{
  "account": "alder",
  "revision": 3,
  "trade": {
    "id": "sell-four",
    "date": "2026-03-03",
    "side": "sell",
    "symbol": "EXAMPLE",
    "lotId": "move-four",
    "shares": 4,
    "price": {"currency": "USD", "amount": "55.00"},
    "commission": {"currency": "USD", "amount": "0.00"}
  }
}
JSON
```
