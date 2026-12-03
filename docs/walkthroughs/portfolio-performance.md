# Portfolio performance

Compare the beginning and ending brokerage statements around a $500 deposit. Read the household investment gain ($260) and cumulative time-weighted return (21%) from the final report.

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "birch",
    "name": "Birch brokerage",
    "kind": "brokerage",
    "owners": ["Rowan"],
    "institution": "Pine Custody",
    "asOf": "2025-12-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1000.00"}}
  },
  "revision": 0
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "birch",
    "name": "Birch brokerage",
    "kind": "brokerage",
    "owners": ["Rowan"],
    "institution": "Pine Custody",
    "asOf": "2026-01-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1100.00"}}
  },
  "revision": 1
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "birch",
    "name": "Birch brokerage",
    "kind": "brokerage",
    "owners": ["Rowan"],
    "institution": "Pine Custody",
    "asOf": "2026-02-28",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1760.00"}}
  },
  "revision": 2
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-flow <<'JSON'
{
  "id": "feb-deposit",
  "date": "2026-02-01",
  "toAccount": "birch",
  "amount": {"currency": "USD", "amount": "500.00"}
}
JSON

./planfi --db "$work/household.sqlite" ops portfolio-performance <<'JSON'
{"accountIds": ["birch"], "from": "2025-12-31", "through": "2026-02-28"}
JSON
```
