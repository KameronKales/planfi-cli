# Native currency valuation

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "domestic",
    "name": "Domestic cash",
    "institution": "Example US custodian",
    "owners": ["Robin"],
    "kind": "brokerage",
    "asOf": "2026-01-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "10.00"}}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "euro-reserve",
    "name": "Euro reserve",
    "owners": ["Robin"],
    "institution": "Example European Custodian",
    "kind": "brokerage",
    "asOf": "2026-01-31",
    "balance": {"status": "unknown"}
  },
  "nativeStatement": {
    "currency": "EUR",
    "amount": "100.00",
    "quote": {
      "baseCurrency": "EUR",
      "quoteCurrency": "USD",
      "rate": "1.10",
      "date": "2026-01-30",
      "source": "Synthetic custodian closing quote"
    }
  }
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "euro-reserve",
    "name": "Euro reserve",
    "owners": ["Robin"],
    "institution": "Example European Custodian",
    "kind": "brokerage",
    "asOf": "2026-02-28",
    "balance": {"status": "unknown"}
  },
  "nativeStatement": {
    "currency": "EUR",
    "amount": "100.00",
    "quote": {
      "baseCurrency": "EUR",
      "quoteCurrency": "USD",
      "rate": "1.20",
      "date": "2026-02-28",
      "source": "Synthetic custodian closing quote"
    }
  },
  "revision": 1
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "euro-reserve",
    "name": "Euro reserve",
    "owners": ["Robin"],
    "institution": "Example European Custodian",
    "kind": "brokerage",
    "asOf": "2026-03-31",
    "balance": {"status": "unknown"}
  },
  "nativeStatement": {"currency": "EUR", "amount": "100.00"},
  "revision": 2
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "euro-reserve",
    "name": "Euro reserve",
    "owners": ["Robin"],
    "institution": "Example European Custodian",
    "kind": "brokerage",
    "asOf": "2026-04-30",
    "balance": {"status": "unknown"}
  },
  "nativeStatement": {"currency": "EUR", "amount": "0.00"},
  "revision": 3
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "euro-reserve",
    "name": "Euro reserve",
    "owners": ["Robin"],
    "institution": "Example European Custodian",
    "kind": "brokerage",
    "asOf": "2026-05-31",
    "balance": {"status": "unknown"}
  },
  "nativeStatement": {
    "currency": "EUR",
    "amount": "0.01",
    "quote": {
      "baseCurrency": "EUR",
      "quoteCurrency": "USD",
      "rate": "1.50",
      "date": "2026-05-31",
      "source": "Synthetic custodian closing quote"
    }
  },
  "revision": 4
}
JSON

./planfi --db "$work/household.sqlite" ops list-investment-accounts <<'JSON'
{"asOf": "2026-01-31"}
JSON

./planfi --db "$work/household.sqlite" ops list-investment-accounts <<'JSON'
{"asOf": "2026-02-28"}
JSON

./planfi --db "$work/household.sqlite" ops list-investment-accounts <<'JSON'
{"asOf": "2026-03-31"}
JSON

./planfi --db "$work/household.sqlite" ops list-investment-accounts <<'JSON'
{"asOf": "2026-04-30"}
JSON

./planfi --db "$work/household.sqlite" ops list-investment-accounts <<'JSON'
{"asOf": "2026-05-31"}
JSON
```
