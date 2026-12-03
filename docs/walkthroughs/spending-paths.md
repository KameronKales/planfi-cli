# Spending paths

Compare the worst unpaid retirement spending across two and four return paths. The worst shortfall rises from $2.50 to $34.00.

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops assess-spending-paths <<'JSON'
{
  "startingBalance": {"currency": "USD", "amount": "200.00"},
  "withdrawals": [{"currency": "USD", "amount": "90.00"}, {"currency": "USD", "amount": "90.00"}],
  "paths": [{"id": "LH", "equityReturns": [-0.2, 0.25]}, {"id": "HL", "equityReturns": [0.25, -0.2]}]
}
JSON

./planfi --db "$work/household.sqlite" ops assess-spending-paths <<'JSON'
{
  "startingBalance": {"currency": "USD", "amount": "200.00"},
  "withdrawals": [{"currency": "USD", "amount": "90.00"}, {"currency": "USD", "amount": "90.00"}],
  "paths": [
    {"id": "LL", "equityReturns": [-0.2, -0.2]},
    {"id": "LH", "equityReturns": [-0.2, 0.25]},
    {"id": "HL", "equityReturns": [0.25, -0.2]},
    {"id": "HH", "equityReturns": [0.25, 0.25]}
  ]
}
JSON
```
