# Edit cash in two households

The host application selects Maple or Cedar after checking household membership. The CLI commands below exercise the two selected databases. Maple starts at $1,000 and Cedar at $800. A stale edit is rejected before the confirmed edit raises Maple to $1,150.

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory. When one request needs a value returned by an earlier command, the `jq -c` lines copy that JSON field. You can also copy the indicated field from the saved response into the next request by hand. Each SQLite file is a separate synthetic household. Commands marked as expected rejections exercise an invalid or stale request.

```sh
work=$(mktemp -d)

./planfi --db "$work/maple.sqlite" ops set-opening-cash > "$work/set-opening-cash.json" <<'JSON'
{"date": "2030-01-01", "amount": {"currency": "USD", "amount": "1000.00"}, "revision": ""}
JSON
revision_1=$(jq -c .revision "$work/set-opening-cash.json")

./planfi --db "$work/cedar.sqlite" ops set-opening-cash <<'JSON'
{"date": "2030-01-01", "amount": {"currency": "USD", "amount": "800.00"}, "revision": ""}
JSON

./planfi --db "$work/maple.sqlite" ops budget-records <<'JSON'
{}
JSON

./planfi --db "$work/maple.sqlite" ops budget-records <<'JSON'
{}
JSON

# PlanFi should reject this request.
if ./planfi --db "$work/maple.sqlite" ops set-opening-cash <<JSON
{
  "date": "2030-01-01",
  "amount": {"currency": "USD", "amount": "12.345"},
  "revision": ${revision_1}
}
JSON
then
  echo "Expected PlanFi to reject the request" >&2
  exit 1
fi

./planfi --db "$work/maple.sqlite" ops set-opening-cash > "$work/set-opening-cash-4.json" <<JSON
{
  "date": "2030-01-01",
  "amount": {"currency": "USD", "amount": "1100.00"},
  "revision": ${revision_1}
}
JSON
revision_6=$(jq -c .revision "$work/set-opening-cash-4.json")

# PlanFi should reject this request.
if ./planfi --db "$work/maple.sqlite" ops set-opening-cash <<JSON
{
  "date": "2030-01-01",
  "amount": {"currency": "USD", "amount": "1050.00"},
  "revision": ${revision_1}
}
JSON
then
  echo "Expected PlanFi to reject the request" >&2
  exit 1
fi

./planfi --db "$work/maple.sqlite" ops set-opening-cash <<JSON
{
  "date": "2030-01-01",
  "amount": {"currency": "USD", "amount": "1150.00"},
  "revision": ${revision_6}
}
JSON

./planfi --db "$work/maple.sqlite" ops budget-records <<'JSON'
{}
JSON

./planfi --db "$work/cedar.sqlite" ops budget-records <<'JSON'
{}
JSON
```
