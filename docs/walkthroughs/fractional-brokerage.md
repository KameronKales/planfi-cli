# Fractional brokerage

Dividend $12.50: 10.25 shares, $500 cash, $1012.50 close, $0 external flow.
Sold 0.0625 shares, assigned $3.13 basis.
Sold 0.1875 shares, assigned $9.37 basis.
Dividend $25.00: 10.5 shares, $500 cash, $1025.00 close, $0 external flow.
Dividend $50.00: 11 shares, $500 cash, $1050.00 close, $0 external flow.

Sell 0.0625 shares from a quarter-share dividend lot and then sell the remainder. Read the allocated basis on the two receipts ($3.13 and $9.37).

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
    "amount": {"currency": "USD", "amount": "12.50"},
    "reinvestment": {"shares": 0.25, "price": {"currency": "USD", "amount": "50.00"}}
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
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1012.50"}},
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
        "value": {"currency": "USD", "amount": "12.50"},
        "costBasis": {"currency": "USD", "amount": "12.50"},
        "lot": {"id": "distribution-1", "acquired": "2026-01-20", "shares": 0.25}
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
    "amount": {"currency": "USD", "amount": "12.50"},
    "reinvestment": {"shares": 0.25, "price": {"currency": "USD", "amount": "50.00"}}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops portfolio-performance <<'JSON'
{"accountIds": ["juniper"], "from": "2026-01-02", "through": "2026-01-31"}
JSON

./planfi --db "$work/household.sqlite" ops post-brokerage-trade <<'JSON'
{
  "account": "juniper",
  "revision": 4,
  "trade": {
    "id": "sale-4",
    "date": "2026-02-01",
    "side": "sell",
    "symbol": "DEMO",
    "lotId": "distribution-1",
    "shares": 0.0625,
    "price": {"currency": "USD", "amount": "40.00"},
    "commission": {"currency": "USD", "amount": "0.00"}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops post-brokerage-trade <<'JSON'
{
  "account": "juniper",
  "revision": 5,
  "trade": {
    "id": "sale-5",
    "date": "2026-02-01",
    "side": "sell",
    "symbol": "DEMO",
    "lotId": "distribution-1",
    "shares": 0.1875,
    "price": {"currency": "USD", "amount": "40.00"},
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
    "amount": {"currency": "USD", "amount": "25.00"},
    "reinvestment": {"shares": 0.5, "price": {"currency": "USD", "amount": "50.00"}}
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
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1025.00"}},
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
        "value": {"currency": "USD", "amount": "25.00"},
        "costBasis": {"currency": "USD", "amount": "25.00"},
        "lot": {"id": "distribution-1", "acquired": "2026-01-20", "shares": 0.5}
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
    "amount": {"currency": "USD", "amount": "25.00"},
    "reinvestment": {"shares": 0.5, "price": {"currency": "USD", "amount": "50.00"}}
  }
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops portfolio-performance <<'JSON'
{"accountIds": ["juniper"], "from": "2026-01-02", "through": "2026-01-31"}
JSON

# Start comparison 2 in a separate sample database.
./planfi --db "$work/comparison-2.sqlite" ops save-investment-account <<'JSON'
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

./planfi --db "$work/comparison-2.sqlite" ops post-brokerage-trade <<'JSON'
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

./planfi --db "$work/comparison-2.sqlite" ops post-brokerage-dividend <<'JSON'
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

./planfi --db "$work/comparison-2.sqlite" ops save-investment-account <<'JSON'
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

./planfi --db "$work/comparison-2.sqlite" ops post-brokerage-dividend <<'JSON'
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

./planfi --db "$work/comparison-2.sqlite" ops portfolio-performance <<'JSON'
{"accountIds": ["juniper"], "from": "2026-01-02", "through": "2026-01-31"}
JSON
```
