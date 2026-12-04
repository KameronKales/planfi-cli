# Monthly category spending

Target $400.00, posted $390.00, $10.00 under target, envelope −$65.00.
Target $420.00, posted $390.00, $30.00 under target, envelope −$65.00.
Target $0.00, posted $390.00, $390.00 over target, envelope −$65.00.
Target cleared: the $390.00 of posted spending and −$65.00 of envelope funding remain.

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory. When one request needs a value returned by an earlier command, the `jq -c` lines copy that JSON field. You can also copy the indicated field from the saved response into the next request by hand.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops set-opening-cash <<'JSON'
{"date": "2025-12-01", "amount": {"currency": "USD", "amount": "1000.00"}}
JSON

./planfi --db "$work/household.sqlite" ops move-category-funds <<'JSON'
{
  "id": "carry",
  "date": "2025-12-31",
  "to": "groceries",
  "amount": {"currency": "USD", "amount": "75.00"}
}
JSON

./planfi --db "$work/household.sqlite" ops move-category-funds <<'JSON'
{
  "id": "january",
  "date": "2026-01-01",
  "to": "groceries",
  "amount": {"currency": "USD", "amount": "250.00"}
}
JSON

./planfi --db "$work/household.sqlite" ops import-bank-statement <<'JSON'
{
  "bankId": "110",
  "accountId": "0001",
  "destination": "checking",
  "csvMapping": {
    "currency": "USD",
    "dateFormat": "YYYY-MM-DD",
    "dateColumn": "Date",
    "payeeColumn": "Merchant",
    "referenceColumn": "Reference",
    "amountColumn": "Amount"
  },
  "statement": "Date,Merchant,Amount,Reference\n2026-01-03,Grocer,-410.00,P1\n2026-01-15,Grocer refund,20.00,R1\n",
  "allocations": {
    "P1": [{"category": "groceries", "amount": {"currency": "USD", "amount": "410.00"}}],
    "R1": [{"category": "groceries", "amount": {"currency": "USD", "amount": "20.00"}}]
  }
}
JSON

./planfi --db "$work/household.sqlite" ops category-envelopes <<'JSON'
{"date": "2026-01-31"}
JSON

./planfi --db "$work/household.sqlite" ops save-category-spending-target > "$work/save-category-spending-target.json" <<'JSON'
{"month": "2026-01", "category": "groceries", "target": {"currency": "USD", "amount": "400.00"}}
JSON
revision_6=$(jq -c .revision "$work/save-category-spending-target.json")

./planfi --db "$work/household.sqlite" ops category-spending-plan <<'JSON'
{"month": "2026-01", "category": "groceries"}
JSON

./planfi --db "$work/household.sqlite" ops save-category-spending-target > "$work/save-category-spending-target-2.json" <<JSON
{
  "month": "2026-01",
  "category": "groceries",
  "revision": ${revision_6},
  "target": {"currency": "USD", "amount": "420.00"}
}
JSON
revision_8=$(jq -c .revision "$work/save-category-spending-target-2.json")

./planfi --db "$work/household.sqlite" ops category-spending-plan <<'JSON'
{"month": "2026-01", "category": "groceries"}
JSON

./planfi --db "$work/household.sqlite" ops save-category-spending-target > "$work/save-category-spending-target-3.json" <<JSON
{
  "month": "2026-01",
  "category": "groceries",
  "revision": ${revision_8},
  "target": {"currency": "USD", "amount": "0.00"}
}
JSON
revision_10=$(jq -c .revision "$work/save-category-spending-target-3.json")

./planfi --db "$work/household.sqlite" ops category-spending-plan <<'JSON'
{"month": "2026-01", "category": "groceries"}
JSON

./planfi --db "$work/household.sqlite" ops save-category-spending-target <<JSON
{"month": "2026-01", "category": "groceries", "revision": ${revision_10}, "clear": true}
JSON

./planfi --db "$work/household.sqlite" ops category-spending-plan <<'JSON'
{"month": "2026-01", "category": "groceries"}
JSON

./planfi --db "$work/household.sqlite" ops category-envelopes <<'JSON'
{"date": "2026-01-31"}
JSON
```
