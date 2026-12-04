# Personal return deposit

The midyear deposit changes how much money is exposed to later losses. The time-weighted return is 20%, while the annualized money-weighted return is −27.2592%.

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
    "asOf": "2026-06-30",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "1500.00"}}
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
    "asOf": "2026-12-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "8400.00"}}
  },
  "revision": 2
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-flow <<'JSON'
{
  "id": "midyear-deposit",
  "date": "2026-07-01",
  "toAccount": "birch",
  "amount": {"currency": "USD", "amount": "9000.00"}
}
JSON

./planfi --db "$work/household.sqlite" ops portfolio-performance <<'JSON'
{"accountIds": ["birch"], "from": "2025-12-31", "through": "2026-12-31"}
JSON
```
