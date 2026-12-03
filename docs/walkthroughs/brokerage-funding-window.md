# Brokerage funding window

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops set-opening-cash <<'JSON'
{"date": "2026-01-01", "amount": {"currency": "USD", "amount": "2500.00"}}
JSON

./planfi --db "$work/household.sqlite" ops save-entry <<'JSON'
{
  "entry": {
    "id": "rent",
    "name": "January rent",
    "kind": "expense",
    "frequency": "once",
    "startDate": "2026-01-05",
    "category": "housing",
    "amount": {"currency": "USD", "amount": "1100.00"}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "broker",
    "name": "Joint brokerage",
    "kind": "brokerage",
    "institution": "Example Custodian",
    "owners": ["Cedar", "Wren"],
    "asOf": "2026-01-01",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "100.00"}}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops budget-records <<'JSON'
{}
JSON

./planfi --db "$work/household.sqlite" ops get-investment-account <<'JSON'
{"account": "broker"}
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

./planfi --db "$work/household.sqlite" ops investable-surplus <<'JSON'
{
  "date": "2026-01-01",
  "throughDate": "2026-01-31",
  "reserveFloor": {"currency": "USD", "amount": "1000.00"},
  "shareBps": 5000,
  "accountId": "broker",
  "fundingSource": {
    "accountId": "checking",
    "accounts": [
      {
        "id": "checking",
        "openingCash": {"date": "2026-01-01", "amount": {"currency": "USD", "amount": "1200.00"}},
        "reserveFloor": {"currency": "USD", "amount": "100.00"},
        "entries": [
          {
            "id": "rent",
            "name": "January rent",
            "kind": "expense",
            "frequency": "once",
            "startDate": "2026-01-05",
            "category": "housing",
            "amount": {"currency": "USD", "amount": "1100.00"}
          }
        ]
      },
      {
        "id": "savings",
        "openingCash": {"date": "2026-01-01", "amount": {"currency": "USD", "amount": "1300.00"}},
        "reserveFloor": {"currency": "USD", "amount": "0.00"},
        "entries": []
      }
    ],
    "transfers": [
      {
        "id": "top-up",
        "date": "2026-01-04",
        "from": "savings",
        "to": "checking",
        "amount": {"currency": "USD", "amount": "600.00"}
      }
    ],
    "targetTransfer": {"currency": "USD", "amount": "200.00"}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops investable-surplus <<'JSON'
{
  "date": "2026-01-01",
  "throughDate": "2026-01-31",
  "reserveFloor": {"currency": "USD", "amount": "1000.00"},
  "shareBps": 5000,
  "accountId": "broker",
  "fundingSource": {
    "accountId": "checking",
    "accounts": [
      {
        "id": "checking",
        "openingCash": {"date": "2026-01-01", "amount": {"currency": "USD", "amount": "1200.00"}},
        "reserveFloor": {"currency": "USD", "amount": "100.00"},
        "entries": [
          {
            "id": "rent",
            "name": "January rent",
            "kind": "expense",
            "frequency": "once",
            "startDate": "2026-01-05",
            "category": "housing",
            "amount": {"currency": "USD", "amount": "1100.00"}
          }
        ]
      },
      {
        "id": "savings",
        "openingCash": {"date": "2026-01-01", "amount": {"currency": "USD", "amount": "1300.00"}},
        "reserveFloor": {"currency": "USD", "amount": "0.00"},
        "entries": []
      }
    ],
    "transfers": [
      {
        "id": "top-up",
        "date": "2026-01-07",
        "from": "savings",
        "to": "checking",
        "amount": {"currency": "USD", "amount": "600.00"}
      }
    ],
    "targetTransfer": {"currency": "USD", "amount": "200.00"}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops investable-surplus <<'JSON'
{
  "date": "2026-01-01",
  "throughDate": "2026-01-31",
  "reserveFloor": {"currency": "USD", "amount": "1000.00"},
  "shareBps": 5000,
  "accountId": "broker",
  "fundingSource": {
    "accountId": "checking",
    "accounts": [
      {
        "id": "checking",
        "openingCash": {"date": "2026-01-01", "amount": {"currency": "USD", "amount": "1200.00"}},
        "reserveFloor": {"currency": "USD", "amount": "100.00"},
        "entries": [
          {
            "id": "rent",
            "name": "January rent",
            "kind": "expense",
            "frequency": "once",
            "startDate": "2026-01-05",
            "category": "housing",
            "amount": {"currency": "USD", "amount": "1100.00"}
          }
        ]
      },
      {
        "id": "savings",
        "openingCash": {"date": "2026-01-01", "amount": {"currency": "USD", "amount": "1300.00"}},
        "reserveFloor": {"currency": "USD", "amount": "0.00"},
        "entries": []
      }
    ],
    "transfers": [
      {
        "id": "top-up",
        "date": "2026-01-04",
        "from": "savings",
        "to": "checking",
        "amount": {"currency": "USD", "amount": "125.00"}
      }
    ],
    "targetTransfer": {"currency": "USD", "amount": "125.00"}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops investable-surplus <<'JSON'
{
  "date": "2026-01-01",
  "throughDate": "2026-01-31",
  "reserveFloor": {"currency": "USD", "amount": "1000.00"},
  "shareBps": 5000,
  "accountId": "broker",
  "fundingSource": {
    "accountId": "checking",
    "accounts": [
      {
        "id": "checking",
        "openingCash": {"date": "2026-01-01", "amount": {"currency": "USD", "amount": "1200.00"}},
        "reserveFloor": {"currency": "USD", "amount": "100.00"},
        "entries": [
          {
            "id": "rent",
            "name": "January rent",
            "kind": "expense",
            "frequency": "once",
            "startDate": "2026-01-05",
            "category": "housing",
            "amount": {"currency": "USD", "amount": "1100.00"}
          }
        ]
      },
      {
        "id": "savings",
        "openingCash": {"date": "2026-01-01", "amount": {"currency": "USD", "amount": "1300.00"}},
        "reserveFloor": {"currency": "USD", "amount": "0.00"},
        "entries": []
      }
    ],
    "transfers": [
      {
        "id": "top-up",
        "date": "2026-01-07",
        "from": "savings",
        "to": "checking",
        "amount": {"currency": "USD", "amount": "600.00"}
      },
      {
        "id": "return",
        "date": "2026-01-20",
        "from": "checking",
        "to": "savings",
        "amount": {"currency": "USD", "amount": "550.00"}
      }
    ],
    "targetTransfer": {"currency": "USD", "amount": "200.00"}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops budget-records <<'JSON'
{}
JSON

./planfi --db "$work/household.sqlite" ops get-investment-account <<'JSON'
{"account": "broker"}
JSON
```
