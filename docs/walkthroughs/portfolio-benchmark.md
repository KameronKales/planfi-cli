# Portfolio benchmark

Read `differenceToPriceIndexPoints` for the price-only comparison. With a $3 fee the difference is −0.582 percentage points. With zero fees it is +1.385 points.

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory. Each SQLite file is a separate synthetic household.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "brokerage",
    "name": "Example brokerage",
    "owners": ["Robin"],
    "kind": "brokerage",
    "institution": "Demo custodian",
    "asOf": "2021-01-14",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "0.00"}}
  },
  "revision": 0
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "brokerage",
    "name": "Example brokerage",
    "owners": ["Robin"],
    "kind": "brokerage",
    "institution": "Demo custodian",
    "asOf": "2021-01-15",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "150.50"}}
  },
  "revision": 1
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-flow <<'JSON'
{
  "id": "deposit",
  "date": "2021-01-15",
  "toAccount": "brokerage",
  "amount": {"currency": "USD", "amount": "153.00"}
}
JSON

./planfi --db "$work/household.sqlite" ops portfolio-performance <<'JSON'
{
  "accountIds": ["brokerage"],
  "from": "2021-01-14",
  "through": "2021-01-15",
  "benchmark": {
    "name": "Comparison series",
    "source": "Portfolio Performance benchmark tutorial",
    "currency": "USD",
    "basis": "price",
    "observations": [{"date": "2021-01-14", "level": 15.21}, {"date": "2021-01-15", "level": 15.05}]
  }
}
JSON

# Start comparison 1 in a separate sample database.
./planfi --db "$work/comparison-1.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "brokerage",
    "name": "Example brokerage",
    "owners": ["Robin"],
    "kind": "brokerage",
    "institution": "Demo custodian",
    "asOf": "2021-01-14",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "0.00"}}
  },
  "revision": 0
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "brokerage",
    "name": "Example brokerage",
    "owners": ["Robin"],
    "kind": "brokerage",
    "institution": "Demo custodian",
    "asOf": "2021-01-15",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "150.50"}}
  },
  "revision": 1
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops save-investment-flow <<'JSON'
{
  "id": "deposit",
  "date": "2021-01-15",
  "toAccount": "brokerage",
  "amount": {"currency": "USD", "amount": "150.00"}
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops portfolio-performance <<'JSON'
{
  "accountIds": ["brokerage"],
  "from": "2021-01-14",
  "through": "2021-01-15",
  "benchmark": {
    "name": "Comparison series",
    "source": "Portfolio Performance benchmark tutorial",
    "currency": "USD",
    "basis": "price",
    "observations": [{"date": "2021-01-14", "level": 15.21}, {"date": "2021-01-15", "level": 15.05}]
  }
}
JSON

# Start comparison 2 in a separate sample database.
./planfi --db "$work/comparison-2.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "brokerage",
    "name": "Example brokerage",
    "owners": ["Robin"],
    "kind": "brokerage",
    "institution": "Demo custodian",
    "asOf": "2024-12-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "100.00"}}
  },
  "revision": 0
}
JSON

./planfi --db "$work/comparison-2.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "brokerage",
    "name": "Example brokerage",
    "owners": ["Robin"],
    "kind": "brokerage",
    "institution": "Demo custodian",
    "asOf": "2025-06-30",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "110.00"}}
  },
  "revision": 1
}
JSON

./planfi --db "$work/comparison-2.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "brokerage",
    "name": "Example brokerage",
    "owners": ["Robin"],
    "kind": "brokerage",
    "institution": "Demo custodian",
    "asOf": "2025-12-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "99.00"}}
  },
  "revision": 2
}
JSON

./planfi --db "$work/comparison-2.sqlite" ops portfolio-performance <<'JSON'
{
  "accountIds": ["brokerage"],
  "from": "2024-12-31",
  "through": "2025-12-31",
  "benchmark": {
    "name": "Comparison series",
    "source": "Synthetic reinvested-income series",
    "currency": "USD",
    "basis": "total_return",
    "observations": [{"date": "2024-12-31", "level": 100}, {"date": "2025-12-31", "level": 99}]
  }
}
JSON

# Start comparison 3 in a separate sample database.
./planfi --db "$work/comparison-3.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "brokerage",
    "name": "Example brokerage",
    "owners": ["Robin"],
    "kind": "brokerage",
    "institution": "Demo custodian",
    "asOf": "2024-12-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "100.00"}}
  },
  "revision": 0
}
JSON

./planfi --db "$work/comparison-3.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "brokerage",
    "name": "Example brokerage",
    "owners": ["Robin"],
    "kind": "brokerage",
    "institution": "Demo custodian",
    "asOf": "2025-06-30",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "110.00"}}
  },
  "revision": 1
}
JSON

./planfi --db "$work/comparison-3.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "brokerage",
    "name": "Example brokerage",
    "owners": ["Robin"],
    "kind": "brokerage",
    "institution": "Demo custodian",
    "asOf": "2025-12-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "990.00"}}
  },
  "revision": 2
}
JSON

./planfi --db "$work/comparison-3.sqlite" ops save-investment-flow <<'JSON'
{
  "id": "deposit",
  "date": "2025-07-01",
  "toAccount": "brokerage",
  "amount": {"currency": "USD", "amount": "990.00"}
}
JSON

./planfi --db "$work/comparison-3.sqlite" ops portfolio-performance <<'JSON'
{
  "accountIds": ["brokerage"],
  "from": "2024-12-31",
  "through": "2025-12-31",
  "benchmark": {
    "name": "Comparison series",
    "source": "Synthetic reinvested-income series",
    "currency": "USD",
    "basis": "total_return",
    "observations": [{"date": "2024-12-31", "level": 100}, {"date": "2025-12-31", "level": 99}]
  }
}
JSON
```
