# Brokerage cash allocation

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops set-opening-cash <<'JSON'
{"date": "2026-01-01", "amount": {"currency": "USD", "amount": "1700.00"}}
JSON

./planfi --db "$work/household.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "holdings",
  "plan": {
    "age": 40,
    "retirementAge": 65,
    "years": 3,
    "lifeExpectancy": 95,
    "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "cash": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0.1
    }
  }
}
JSON

./planfi --db "$work/household.sqlite" ops use-budget-cash <<'JSON'
{"scenario": "holdings", "action": "link", "month": "2026-01", "revision": 1}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "all-cash",
    "name": "all-cash",
    "owners": ["Robin"],
    "institution": "Example Broker",
    "kind": "brokerage",
    "asOf": "2026-01-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "10000.00"}},
    "holdings": [{"name": "Settled cash", "assetClass": "cash", "value": {"currency": "USD", "amount": "10000.00"}}]
  },
  "revision": 0
}
JSON

./planfi --db "$work/household.sqlite" ops forecast-with-accounts <<'JSON'
{
  "scenario": "holdings",
  "accountIds": ["all-cash"],
  "months": 24,
  "brokerageAllocation": {"cashAnnualReturn": 0}
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "mixed",
    "name": "mixed",
    "owners": ["Robin"],
    "institution": "Example Broker",
    "kind": "brokerage",
    "asOf": "2026-01-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "10000.00"}},
    "holdings": [
      {"name": "Settled cash", "assetClass": "cash", "value": {"currency": "USD", "amount": "4000.00"}},
      {
        "name": "Example stock",
        "symbol": "EXAMPLE",
        "assetClass": "us_equity",
        "value": {"currency": "USD", "amount": "6000.00"}
      }
    ]
  },
  "revision": 0
}
JSON

./planfi --db "$work/household.sqlite" ops forecast-with-accounts <<'JSON'
{
  "scenario": "holdings",
  "accountIds": ["mixed"],
  "months": 24,
  "brokerageAllocation": {"cashAnnualReturn": 0}
}
JSON

./planfi --db "$work/household.sqlite" ops forecast-with-accounts <<'JSON'
{
  "scenario": "holdings",
  "accountIds": ["mixed"],
  "months": 24,
  "brokerageAllocation": {"cashAnnualReturn": 0.05}
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "all-stock",
    "name": "all-stock",
    "owners": ["Robin"],
    "institution": "Example Broker",
    "kind": "brokerage",
    "asOf": "2026-01-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "10000.00"}},
    "holdings": [
      {
        "name": "Example stock",
        "symbol": "EXAMPLE",
        "assetClass": "us_equity",
        "value": {"currency": "USD", "amount": "10000.00"}
      }
    ]
  },
  "revision": 0
}
JSON

./planfi --db "$work/household.sqlite" ops forecast-with-accounts <<'JSON'
{
  "scenario": "holdings",
  "accountIds": ["all-stock"],
  "months": 24,
  "brokerageAllocation": {"cashAnnualReturn": 0}
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "balance-only",
    "name": "balance-only",
    "owners": ["Robin"],
    "institution": "Example Broker",
    "kind": "brokerage",
    "asOf": "2026-01-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "10000.00"}},
    "holdings": []
  },
  "revision": 0
}
JSON

./planfi --db "$work/household.sqlite" ops forecast-with-accounts <<'JSON'
{
  "scenario": "holdings",
  "accountIds": ["balance-only"],
  "months": 24,
  "brokerageAllocation": {"cashAnnualReturn": 0}
}
JSON
```
