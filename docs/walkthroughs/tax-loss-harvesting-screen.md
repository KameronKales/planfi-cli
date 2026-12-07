# Screen taxable brokerage lots for losses and 30-day wash-sale windows

Run these commands in order in a POSIX shell beside a PlanFi executable that lists `screen-tax-loss-harvesting`. The sample uses a temporary SQLite household and synthetic securities.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "taxable-main",
    "name": "Taxable Main",
    "institution": "Example Brokerage",
    "owners": ["Alex"],
    "kind": "brokerage",
    "asOf": "2025-06-01",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1000.00"}},
    "holdings": [
      {"name": "Settled USD cash", "assetClass": "cash", "value": {"currency": "USD", "amount": "1000.00"}}
    ]
  },
  "revision": 0
}
JSON

./planfi --db "$work/household.sqlite" ops post-brokerage-trade <<'JSON'
{
  "account": "taxable-main",
  "revision": 1,
  "trade": {
    "id": "buy-1",
    "date": "2025-06-01",
    "side": "buy",
    "symbol": "DEMO",
    "shares": 10,
    "price": {"currency": "USD", "amount": "100.00"},
    "commission": {"currency": "USD", "amount": "0.00"}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops post-brokerage-dividend <<'JSON'
{
  "account": "taxable-main",
  "revision": 2,
  "dividend": {
    "id": "div-1",
    "date": "2026-11-20",
    "symbol": "DEMO",
    "amount": {"currency": "USD", "amount": "85.00"},
    "reinvestment": {
      "shares": 1,
      "price": {"currency": "USD", "amount": "85.00"}
    }
  }
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "roth-main",
    "name": "Roth Main",
    "institution": "Example IRA",
    "owners": ["Alex"],
    "kind": "roth-ira",
    "asOf": "2026-11-20",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "85.00"}},
    "holdings": [
      {
        "name": "DEMO",
        "symbol": "DEMO",
        "assetClass": "us_equity",
        "value": {"currency": "USD", "amount": "85.00"},
        "recentPurchaseDates": ["2026-11-18"]
      }
    ]
  },
  "revision": 0
}
JSON

./planfi --db "$work/household.sqlite" ops save-quotes <<'JSON'
{
  "items": [
    {
      "symbol": "DEMO",
      "price": {"currency": "USD", "amount": "80.00"},
      "asOf": "2026-12-01T21:00:00Z",
      "source": "example-feed"
    }
  ]
}
JSON

# Initial screen: older Nov 20 brokerage statement preserves both candidates
# (-$200.00 long and -$5.00 short) while reporting grossLoss unknown.
./planfi --db "$work/household.sqlite" --json ops screen-tax-loss-harvesting <<'JSON'
{"asOf": "2026-12-01"}
JSON

# Save reconciled Dec 1 closing statements for both accounts.
./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "taxable-main",
    "name": "Taxable Main",
    "institution": "Example Brokerage",
    "owners": ["Alex"],
    "kind": "brokerage",
    "asOf": "2026-12-01",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "880.00"}},
    "holdings": [
      {"name": "Settled USD cash", "assetClass": "cash", "value": {"currency": "USD", "amount": "0.00"}},
      {
        "name": "DEMO",
        "symbol": "DEMO",
        "assetClass": "us_equity",
        "value": {"currency": "USD", "amount": "800.00"},
        "costBasis": {"currency": "USD", "amount": "1000.00"},
        "recentPurchaseDates": ["2025-06-01"],
        "lot": {"id": "buy-1", "acquired": "2025-06-01", "shares": 10}
      },
      {
        "name": "DEMO",
        "symbol": "DEMO",
        "assetClass": "us_equity",
        "value": {"currency": "USD", "amount": "80.00"},
        "costBasis": {"currency": "USD", "amount": "85.00"},
        "recentPurchaseDates": ["2026-11-20"],
        "lot": {"id": "div-1", "acquired": "2026-11-20", "shares": 1}
      }
    ]
  },
  "revision": 3,
  "reconcileTrades": true
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "roth-main",
    "name": "Roth Main",
    "institution": "Example IRA",
    "owners": ["Alex"],
    "kind": "roth-ira",
    "asOf": "2026-12-01",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "80.00"}},
    "holdings": [
      {
        "name": "DEMO",
        "symbol": "DEMO",
        "assetClass": "us_equity",
        "value": {"currency": "USD", "amount": "80.00"},
        "recentPurchaseDates": ["2026-11-18"]
      }
    ]
  },
  "revision": 1
}
JSON

# Complete screen: valuationStatus is "complete", grossLoss is known $205.00,
# buy-1 clears lookback on 2026-12-21 and forwardWindowThrough is 2026-12-31.
./planfi --db "$work/household.sqlite" --json ops screen-tax-loss-harvesting <<'JSON'
{"asOf": "2026-12-01"}
JSON
```
