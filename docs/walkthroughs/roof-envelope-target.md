# Roof envelope target

April 1: $266.67 suggested, $175 available, $91.67 short. The quote moved no cash.
May 1: $375 reserved for the roof, $625 for rent. Two $312.50 installments remain.
Without new cash, none of May’s installment is affordable.

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops set-opening-cash <<'JSON'
{"date": "2026-04-01", "amount": {"currency": "USD", "amount": "1000.00"}}
JSON

./planfi --db "$work/household.sqlite" ops move-category-funds <<'JSON'
{
  "id": "april-rent",
  "date": "2026-04-01",
  "to": "rent",
  "amount": {"currency": "USD", "amount": "625.00"}
}
JSON

./planfi --db "$work/household.sqlite" ops move-category-funds <<'JSON'
{
  "id": "roof-opening",
  "date": "2026-04-01",
  "to": "roof",
  "amount": {"currency": "USD", "amount": "200.00"}
}
JSON

./planfi --db "$work/household.sqlite" ops category-envelopes <<'JSON'
{"date": "2026-04-01"}
JSON

./planfi --db "$work/household.sqlite" ops quote-envelope-target <<'JSON'
{
  "category": "roof",
  "target": {"currency": "USD", "amount": "1000.00"},
  "dueDate": "2026-07-01",
  "date": "2026-04-01"
}
JSON

./planfi --db "$work/household.sqlite" ops category-envelopes <<'JSON'
{"date": "2026-04-01"}
JSON

./planfi --db "$work/household.sqlite" ops move-category-funds <<'JSON'
{
  "id": "april-roof-assignment",
  "date": "2026-04-01",
  "to": "roof",
  "amount": {"currency": "USD", "amount": "175.00"}
}
JSON

./planfi --db "$work/household.sqlite" ops quote-envelope-target <<'JSON'
{
  "category": "roof",
  "target": {"currency": "USD", "amount": "1000.00"},
  "dueDate": "2026-07-01",
  "date": "2026-05-01"
}
JSON

./planfi --db "$work/household.sqlite" ops category-envelopes <<'JSON'
{"date": "2026-05-01"}
JSON
```
