# Brokerage interest

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory. Each SQLite file is a separate synthetic household.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "oak",
    "name": "Oak brokerage",
    "kind": "brokerage",
    "owners": ["Robin"],
    "institution": "Example Broker",
    "asOf": "2026-01-02",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1000.00"}},
    "holdings": [{"name": "Settled USD", "assetClass": "cash", "value": {"currency": "USD", "amount": "1000.00"}}]
  }
}
JSON

./planfi --db "$work/household.sqlite" ops post-brokerage-interest <<'JSON'
{
  "account": "oak",
  "revision": 1,
  "interest": {"id": "bank-sweep", "date": "2026-01-20", "amount": {"currency": "USD", "amount": "4.17"}}
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "revision": 2,
  "reconcileTrades": true,
  "account": {
    "id": "oak",
    "name": "Oak brokerage",
    "kind": "brokerage",
    "owners": ["Robin"],
    "institution": "Example Broker",
    "asOf": "2026-01-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1004.17"}},
    "holdings": [{"name": "Settled USD", "assetClass": "cash", "value": {"currency": "USD", "amount": "1004.17"}}]
  }
}
JSON

./planfi --db "$work/household.sqlite" ops post-brokerage-interest <<'JSON'
{
  "account": "oak",
  "revision": 1,
  "interest": {"id": "bank-sweep", "date": "2026-01-20", "amount": {"currency": "USD", "amount": "4.17"}}
}
JSON

./planfi --db "$work/household.sqlite" ops portfolio-performance <<'JSON'
{"accountIds": ["oak"], "from": "2026-01-02", "through": "2026-01-31"}
JSON

# Start comparison 1 in a separate sample database.
./planfi --db "$work/comparison-1.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "oak",
    "name": "Oak brokerage",
    "kind": "brokerage",
    "owners": ["Robin"],
    "institution": "Example Broker",
    "asOf": "2026-01-02",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1000.00"}},
    "holdings": [{"name": "Settled USD", "assetClass": "cash", "value": {"currency": "USD", "amount": "1000.00"}}]
  }
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops save-investment-flow <<'JSON'
{
  "id": "owner",
  "date": "2026-01-03",
  "toAccount": "oak",
  "amount": {"currency": "USD", "amount": "4.17"}
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops save-investment-account <<'JSON'
{
  "revision": 1,
  "account": {
    "id": "oak",
    "name": "Oak brokerage",
    "kind": "brokerage",
    "owners": ["Robin"],
    "institution": "Example Broker",
    "asOf": "2026-01-03",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1004.17"}},
    "holdings": [{"name": "Settled USD", "assetClass": "cash", "value": {"currency": "USD", "amount": "1004.17"}}]
  }
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops save-investment-account <<'JSON'
{
  "revision": 2,
  "reconcileTrades": false,
  "account": {
    "id": "oak",
    "name": "Oak brokerage",
    "kind": "brokerage",
    "owners": ["Robin"],
    "institution": "Example Broker",
    "asOf": "2026-01-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1004.17"}},
    "holdings": [{"name": "Settled USD", "assetClass": "cash", "value": {"currency": "USD", "amount": "1004.17"}}]
  }
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops portfolio-performance <<'JSON'
{"accountIds": ["oak"], "from": "2026-01-02", "through": "2026-01-31"}
JSON

# Start comparison 2 in a separate sample database.
./planfi --db "$work/comparison-2.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "oak",
    "name": "Oak brokerage",
    "kind": "brokerage",
    "owners": ["Robin"],
    "institution": "Example Broker",
    "asOf": "2026-01-02",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1000.00"}},
    "holdings": [{"name": "Settled USD", "assetClass": "cash", "value": {"currency": "USD", "amount": "1000.00"}}]
  }
}
JSON

./planfi --db "$work/comparison-2.sqlite" ops save-investment-flow <<'JSON'
{
  "id": "owner",
  "date": "2026-01-03",
  "toAccount": "oak",
  "amount": {"currency": "USD", "amount": "20.00"}
}
JSON

./planfi --db "$work/comparison-2.sqlite" ops save-investment-account <<'JSON'
{
  "revision": 1,
  "account": {
    "id": "oak",
    "name": "Oak brokerage",
    "kind": "brokerage",
    "owners": ["Robin"],
    "institution": "Example Broker",
    "asOf": "2026-01-03",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1020.00"}},
    "holdings": [{"name": "Settled USD", "assetClass": "cash", "value": {"currency": "USD", "amount": "1020.00"}}]
  }
}
JSON

./planfi --db "$work/comparison-2.sqlite" ops post-brokerage-interest <<'JSON'
{
  "account": "oak",
  "revision": 2,
  "interest": {"id": "bank-sweep", "date": "2026-01-20", "amount": {"currency": "USD", "amount": "4.17"}}
}
JSON

./planfi --db "$work/comparison-2.sqlite" ops save-investment-account <<'JSON'
{
  "revision": 3,
  "reconcileTrades": true,
  "account": {
    "id": "oak",
    "name": "Oak brokerage",
    "kind": "brokerage",
    "owners": ["Robin"],
    "institution": "Example Broker",
    "asOf": "2026-01-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1024.17"}},
    "holdings": [{"name": "Settled USD", "assetClass": "cash", "value": {"currency": "USD", "amount": "1024.17"}}]
  }
}
JSON

./planfi --db "$work/comparison-2.sqlite" ops post-brokerage-interest <<'JSON'
{
  "account": "oak",
  "revision": 2,
  "interest": {"id": "bank-sweep", "date": "2026-01-20", "amount": {"currency": "USD", "amount": "4.17"}}
}
JSON

./planfi --db "$work/comparison-2.sqlite" ops portfolio-performance <<'JSON'
{"accountIds": ["oak"], "from": "2026-01-02", "through": "2026-01-31"}
JSON
```
