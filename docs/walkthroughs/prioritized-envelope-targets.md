# Prioritized envelope targets

Quote the same two targets twice with the opposite priority. Compare the suggested installments and the cash still available for the second target.

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops set-opening-cash <<'JSON'
{"date": "2026-04-01", "amount": {"currency": "USD", "amount": "1000.00"}}
JSON

./planfi --db "$work/household.sqlite" ops move-category-funds <<'JSON'
{
  "id": "opening-roof",
  "date": "2026-04-01",
  "to": "roof",
  "amount": {"currency": "USD", "amount": "200.00"}
}
JSON

./planfi --db "$work/household.sqlite" ops move-category-funds <<'JSON'
{
  "id": "opening-rent",
  "date": "2026-04-01",
  "to": "rent",
  "amount": {"currency": "USD", "amount": "625.00"}
}
JSON

./planfi --db "$work/household.sqlite" ops category-envelopes <<'JSON'
{"date": "2026-04-01"}
JSON

./planfi --db "$work/household.sqlite" ops quote-envelope-priorities <<'JSON'
{
  "date": "2026-04-01",
  "targets": [
    {"category": "insurance", "target": {"currency": "USD", "amount": "120.00"}, "dueDate": "2026-05-01"},
    {"category": "roof", "target": {"currency": "USD", "amount": "1000.00"}, "dueDate": "2026-07-01"}
  ]
}
JSON

./planfi --db "$work/household.sqlite" ops category-envelopes <<'JSON'
{"date": "2026-04-01"}
JSON

./planfi --db "$work/household.sqlite" ops quote-envelope-priorities <<'JSON'
{
  "date": "2026-04-01",
  "targets": [
    {"category": "roof", "target": {"currency": "USD", "amount": "1000.00"}, "dueDate": "2026-07-01"},
    {"category": "insurance", "target": {"currency": "USD", "amount": "120.00"}, "dueDate": "2026-05-01"}
  ]
}
JSON

./planfi --db "$work/household.sqlite" ops category-envelopes <<'JSON'
{"date": "2026-04-01"}
JSON
```
