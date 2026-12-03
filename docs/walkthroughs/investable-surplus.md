# Investable surplus

Compare how reserve floors, envelope assignments and the time until the next bill change the amount available for a brokerage transfer.

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory. Each SQLite file is a separate synthetic household.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops set-opening-cash <<'JSON'
{"date": "2026-01-01", "amount": {"currency": "USD", "amount": "2500.00"}}
JSON

./planfi --db "$work/household.sqlite" ops save-entry <<'JSON'
{
  "entry": {
    "id": "rent-bill",
    "name": "Rent",
    "kind": "expense",
    "frequency": "once",
    "startDate": "2026-01-05",
    "category": "rent",
    "amount": {"currency": "USD", "amount": "1100.00"}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "broker",
    "name": "Joint brokerage",
    "owners": ["alex", "sam"],
    "institution": "Example Custodian",
    "kind": "brokerage",
    "asOf": "2026-01-01",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "100.00"}}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops category-envelopes <<'JSON'
{"date": "2026-01-01"}
JSON

./planfi --db "$work/household.sqlite" ops investable-surplus <<'JSON'
{
  "date": "2026-01-01",
  "throughDate": "2026-01-31",
  "reserveFloor": {"currency": "USD", "amount": "1000.00"},
  "shareBps": 5000,
  "accountId": "broker"
}
JSON

./planfi --db "$work/household.sqlite" ops get-investment-account <<'JSON'
{"account": "broker"}
JSON

./planfi --db "$work/household.sqlite" ops category-envelopes <<'JSON'
{"date": "2026-01-01"}
JSON

./planfi --db "$work/household.sqlite" ops investable-surplus <<'JSON'
{
  "date": "2026-01-01",
  "throughDate": "2026-01-31",
  "reserveFloor": {"currency": "USD", "amount": "1000.00"},
  "shareBps": 5000,
  "accountId": "broker"
}
JSON

# Start comparison 1 in a separate sample database.
./planfi --db "$work/comparison-1.sqlite" ops set-opening-cash <<'JSON'
{"date": "2026-01-01", "amount": {"currency": "USD", "amount": "2500.00"}}
JSON

./planfi --db "$work/comparison-1.sqlite" ops save-entry <<'JSON'
{
  "entry": {
    "id": "rent-bill",
    "name": "Rent",
    "kind": "expense",
    "frequency": "once",
    "startDate": "2026-01-05",
    "category": "rent",
    "amount": {"currency": "USD", "amount": "1400.00"}
  }
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "broker",
    "name": "Joint brokerage",
    "owners": ["alex", "sam"],
    "institution": "Example Custodian",
    "kind": "brokerage",
    "asOf": "2026-01-01",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "100.00"}}
  }
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops category-envelopes <<'JSON'
{"date": "2026-01-01"}
JSON

./planfi --db "$work/comparison-1.sqlite" ops investable-surplus <<'JSON'
{
  "date": "2026-01-01",
  "throughDate": "2026-01-31",
  "reserveFloor": {"currency": "USD", "amount": "1000.00"},
  "shareBps": 5000,
  "accountId": "broker"
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops get-investment-account <<'JSON'
{"account": "broker"}
JSON

./planfi --db "$work/comparison-1.sqlite" ops category-envelopes <<'JSON'
{"date": "2026-01-01"}
JSON

./planfi --db "$work/comparison-1.sqlite" ops investable-surplus <<'JSON'
{
  "date": "2026-01-01",
  "throughDate": "2026-01-31",
  "reserveFloor": {"currency": "USD", "amount": "1000.00"},
  "shareBps": 5000,
  "accountId": "broker"
}
JSON

# Start comparison 2 in a separate sample database.
./planfi --db "$work/comparison-2.sqlite" ops set-opening-cash <<'JSON'
{"date": "2026-01-01", "amount": {"currency": "USD", "amount": "2500.00"}}
JSON

./planfi --db "$work/comparison-2.sqlite" ops save-entry <<'JSON'
{
  "entry": {
    "id": "rent-bill",
    "name": "Rent",
    "kind": "expense",
    "frequency": "once",
    "startDate": "2026-01-05",
    "category": "rent",
    "amount": {"currency": "USD", "amount": "1600.00"}
  }
}
JSON

./planfi --db "$work/comparison-2.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "broker",
    "name": "Joint brokerage",
    "owners": ["alex", "sam"],
    "institution": "Example Custodian",
    "kind": "brokerage",
    "asOf": "2026-01-01",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "100.00"}}
  }
}
JSON

./planfi --db "$work/comparison-2.sqlite" ops category-envelopes <<'JSON'
{"date": "2026-01-01"}
JSON

./planfi --db "$work/comparison-2.sqlite" ops investable-surplus <<'JSON'
{
  "date": "2026-01-01",
  "throughDate": "2026-01-31",
  "reserveFloor": {"currency": "USD", "amount": "1000.00"},
  "shareBps": 5000,
  "accountId": "broker"
}
JSON

./planfi --db "$work/comparison-2.sqlite" ops get-investment-account <<'JSON'
{"account": "broker"}
JSON

./planfi --db "$work/comparison-2.sqlite" ops category-envelopes <<'JSON'
{"date": "2026-01-01"}
JSON

./planfi --db "$work/comparison-2.sqlite" ops investable-surplus <<'JSON'
{
  "date": "2026-01-01",
  "throughDate": "2026-01-31",
  "reserveFloor": {"currency": "USD", "amount": "1000.00"},
  "shareBps": 5000,
  "accountId": "broker"
}
JSON

# Start comparison 3 in a separate sample database.
./planfi --db "$work/comparison-3.sqlite" ops set-opening-cash <<'JSON'
{"date": "2026-01-01", "amount": {"currency": "USD", "amount": "2500.00"}}
JSON

./planfi --db "$work/comparison-3.sqlite" ops save-entry <<'JSON'
{
  "entry": {
    "id": "rent-bill",
    "name": "Rent",
    "kind": "expense",
    "frequency": "once",
    "startDate": "2026-01-05",
    "category": "rent",
    "amount": {"currency": "USD", "amount": "1100.00"}
  }
}
JSON

./planfi --db "$work/comparison-3.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "broker",
    "name": "Joint brokerage",
    "owners": ["alex", "sam"],
    "institution": "Example Custodian",
    "kind": "brokerage",
    "asOf": "2026-01-01",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "100.00"}}
  }
}
JSON

./planfi --db "$work/comparison-3.sqlite" ops move-category-funds <<'JSON'
{"id": "roof", "date": "2026-01-01", "to": "roof", "amount": {"currency": "USD", "amount": "200.00"}}
JSON

./planfi --db "$work/comparison-3.sqlite" ops category-envelopes <<'JSON'
{"date": "2026-01-01"}
JSON

./planfi --db "$work/comparison-3.sqlite" ops investable-surplus <<'JSON'
{
  "date": "2026-01-01",
  "throughDate": "2026-01-31",
  "reserveFloor": {"currency": "USD", "amount": "1000.00"},
  "shareBps": 5000,
  "accountId": "broker"
}
JSON

./planfi --db "$work/comparison-3.sqlite" ops get-investment-account <<'JSON'
{"account": "broker"}
JSON

./planfi --db "$work/comparison-3.sqlite" ops category-envelopes <<'JSON'
{"date": "2026-01-01"}
JSON

./planfi --db "$work/comparison-3.sqlite" ops investable-surplus <<'JSON'
{
  "date": "2026-01-01",
  "throughDate": "2026-01-31",
  "reserveFloor": {"currency": "USD", "amount": "1000.00"},
  "shareBps": 5000,
  "accountId": "broker"
}
JSON

# Start comparison 4 in a separate sample database.
./planfi --db "$work/comparison-4.sqlite" ops set-opening-cash <<'JSON'
{"date": "2026-01-01", "amount": {"currency": "USD", "amount": "2500.00"}}
JSON

./planfi --db "$work/comparison-4.sqlite" ops save-entry <<'JSON'
{
  "entry": {
    "id": "rent-bill",
    "name": "Rent",
    "kind": "expense",
    "frequency": "once",
    "startDate": "2026-01-05",
    "category": "rent",
    "amount": {"currency": "USD", "amount": "1100.00"}
  }
}
JSON

./planfi --db "$work/comparison-4.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "broker",
    "name": "Joint brokerage",
    "owners": ["alex", "sam"],
    "institution": "Example Custodian",
    "kind": "brokerage",
    "asOf": "2026-01-01",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "100.00"}}
  }
}
JSON

./planfi --db "$work/comparison-4.sqlite" ops move-category-funds <<'JSON'
{"id": "roof", "date": "2026-01-01", "to": "roof", "amount": {"currency": "USD", "amount": "200.00"}}
JSON

./planfi --db "$work/comparison-4.sqlite" ops move-category-funds <<'JSON'
{"id": "rent", "date": "2026-01-01", "to": "rent", "amount": {"currency": "USD", "amount": "1100.00"}}
JSON

./planfi --db "$work/comparison-4.sqlite" ops category-envelopes <<'JSON'
{"date": "2026-01-01"}
JSON

./planfi --db "$work/comparison-4.sqlite" ops investable-surplus <<'JSON'
{
  "date": "2026-01-01",
  "throughDate": "2026-01-31",
  "reserveFloor": {"currency": "USD", "amount": "1000.00"},
  "shareBps": 5000,
  "accountId": "broker"
}
JSON

./planfi --db "$work/comparison-4.sqlite" ops get-investment-account <<'JSON'
{"account": "broker"}
JSON

./planfi --db "$work/comparison-4.sqlite" ops category-envelopes <<'JSON'
{"date": "2026-01-01"}
JSON

./planfi --db "$work/comparison-4.sqlite" ops investable-surplus <<'JSON'
{
  "date": "2026-01-01",
  "throughDate": "2026-01-31",
  "reserveFloor": {"currency": "USD", "amount": "1000.00"},
  "shareBps": 5000,
  "accountId": "broker"
}
JSON

# Start comparison 5 in a separate sample database.
./planfi --db "$work/comparison-5.sqlite" ops set-opening-cash <<'JSON'
{"date": "2026-01-01", "amount": {"currency": "USD", "amount": "2500.00"}}
JSON

./planfi --db "$work/comparison-5.sqlite" ops save-entry <<'JSON'
{
  "entry": {
    "id": "rent-bill",
    "name": "Rent",
    "kind": "expense",
    "frequency": "once",
    "startDate": "2026-01-05",
    "category": "rent",
    "amount": {"currency": "USD", "amount": "1100.00"}
  }
}
JSON

./planfi --db "$work/comparison-5.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "broker",
    "name": "Joint brokerage",
    "owners": ["alex", "sam"],
    "institution": "Example Custodian",
    "kind": "brokerage",
    "asOf": "2026-01-01",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "100.00"}}
  }
}
JSON

./planfi --db "$work/comparison-5.sqlite" ops move-category-funds <<'JSON'
{"id": "school", "date": "2026-01-20", "to": "school", "amount": {"currency": "USD", "amount": "350.00"}}
JSON

./planfi --db "$work/comparison-5.sqlite" ops category-envelopes <<'JSON'
{"date": "2026-01-01"}
JSON

./planfi --db "$work/comparison-5.sqlite" ops investable-surplus <<'JSON'
{
  "date": "2026-01-01",
  "throughDate": "2026-01-31",
  "reserveFloor": {"currency": "USD", "amount": "1000.00"},
  "shareBps": 5000,
  "accountId": "broker"
}
JSON

./planfi --db "$work/comparison-5.sqlite" ops get-investment-account <<'JSON'
{"account": "broker"}
JSON

./planfi --db "$work/comparison-5.sqlite" ops category-envelopes <<'JSON'
{"date": "2026-01-01"}
JSON

./planfi --db "$work/comparison-5.sqlite" ops investable-surplus <<'JSON'
{
  "date": "2026-01-01",
  "throughDate": "2026-01-31",
  "reserveFloor": {"currency": "USD", "amount": "1000.00"},
  "shareBps": 5000,
  "accountId": "broker"
}
JSON

# Start comparison 6 in a separate sample database.
./planfi --db "$work/comparison-6.sqlite" ops set-opening-cash <<'JSON'
{"date": "2026-01-01", "amount": {"currency": "USD", "amount": "2500.00"}}
JSON

./planfi --db "$work/comparison-6.sqlite" ops save-entry <<'JSON'
{
  "entry": {
    "id": "rent-bill",
    "name": "Rent",
    "kind": "expense",
    "frequency": "once",
    "startDate": "2026-01-05",
    "category": "rent",
    "amount": {"currency": "USD", "amount": "1100.00"}
  }
}
JSON

./planfi --db "$work/comparison-6.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "broker",
    "name": "Joint brokerage",
    "owners": ["alex", "sam"],
    "institution": "Example Custodian",
    "kind": "brokerage",
    "asOf": "2026-01-01",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "100.00"}}
  }
}
JSON

./planfi --db "$work/comparison-6.sqlite" ops move-category-funds <<'JSON'
{"id": "school", "date": "2026-01-20", "to": "school", "amount": {"currency": "USD", "amount": "350.00"}}
JSON

./planfi --db "$work/comparison-6.sqlite" ops category-envelopes <<'JSON'
{"date": "2026-01-01"}
JSON

./planfi --db "$work/comparison-6.sqlite" ops investable-surplus <<'JSON'
{
  "date": "2026-01-01",
  "throughDate": "2026-01-10",
  "reserveFloor": {"currency": "USD", "amount": "1000.00"},
  "shareBps": 5000,
  "accountId": "broker"
}
JSON

./planfi --db "$work/comparison-6.sqlite" ops get-investment-account <<'JSON'
{"account": "broker"}
JSON

./planfi --db "$work/comparison-6.sqlite" ops category-envelopes <<'JSON'
{"date": "2026-01-01"}
JSON

./planfi --db "$work/comparison-6.sqlite" ops investable-surplus <<'JSON'
{
  "date": "2026-01-01",
  "throughDate": "2026-01-10",
  "reserveFloor": {"currency": "USD", "amount": "1000.00"},
  "shareBps": 5000,
  "accountId": "broker"
}
JSON

# Start comparison 7 in a separate sample database.
./planfi --db "$work/comparison-7.sqlite" ops set-opening-cash <<'JSON'
{"date": "2026-01-01", "amount": {"currency": "USD", "amount": "2500.00"}}
JSON

./planfi --db "$work/comparison-7.sqlite" ops save-entry <<'JSON'
{
  "entry": {
    "id": "rent-bill",
    "name": "Rent",
    "kind": "expense",
    "frequency": "once",
    "startDate": "2026-01-05",
    "category": "rent",
    "amount": {"currency": "USD", "amount": "1099.97"}
  }
}
JSON

./planfi --db "$work/comparison-7.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "broker",
    "name": "Joint brokerage",
    "owners": ["alex", "sam"],
    "institution": "Example Custodian",
    "kind": "brokerage",
    "asOf": "2026-01-01",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "100.00"}}
  }
}
JSON

./planfi --db "$work/comparison-7.sqlite" ops category-envelopes <<'JSON'
{"date": "2026-01-01"}
JSON

./planfi --db "$work/comparison-7.sqlite" ops investable-surplus <<'JSON'
{
  "date": "2026-01-01",
  "throughDate": "2026-01-31",
  "reserveFloor": {"currency": "USD", "amount": "1000.00"},
  "shareBps": 5000,
  "accountId": "broker"
}
JSON

./planfi --db "$work/comparison-7.sqlite" ops get-investment-account <<'JSON'
{"account": "broker"}
JSON

./planfi --db "$work/comparison-7.sqlite" ops category-envelopes <<'JSON'
{"date": "2026-01-01"}
JSON

./planfi --db "$work/comparison-7.sqlite" ops investable-surplus <<'JSON'
{
  "date": "2026-01-01",
  "throughDate": "2026-01-31",
  "reserveFloor": {"currency": "USD", "amount": "1000.00"},
  "shareBps": 5000,
  "accountId": "broker"
}
JSON
```
