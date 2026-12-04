# Workplace plans and HSAs

Read the opening net worth of $43,750 and the closing cash of $1,130 after using the four account statements. Review the HSA reimbursement separately from the workplace distribution.

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "alder-former",
    "name": "Former employer 401(k)",
    "owners": ["Avery"],
    "kind": "401k",
    "institution": "Alder Custody",
    "asOf": "2025-12-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "25500.00"}},
    "employer": "Alder Design"
  }
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "reed-current",
    "name": "Current employer 401(k)",
    "owners": ["Avery"],
    "kind": "401k",
    "institution": "Reed Custody",
    "asOf": "2025-12-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "15000.00"}},
    "employer": "Reed Design"
  }
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "finch-hsa",
    "name": "First HSA",
    "owners": ["Finch"],
    "kind": "hsa",
    "institution": "Alder Custody",
    "asOf": "2025-12-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "2300.00"}}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "finch-hsa-two",
    "name": "Second HSA",
    "owners": ["Finch"],
    "kind": "hsa",
    "institution": "Reed Custody",
    "asOf": "2025-12-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "700.00"}}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "workplace-and-hsa",
  "plan": {
    "age": 74,
    "retirementAge": 75,
    "years": 3,
    "lifeExpectancy": 90,
    "desiredAnnualSpend": {"currency": "USD", "amount": "0"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0"},
      "monthlyContribution": {"currency": "USD", "amount": "0"},
      "annualAppreciationRate": 0
    },
    "cash": {
      "initialValue": {"currency": "USD", "amount": "250.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0"},
      "annualAppreciationRate": 0
    },
    "householdBenefits": {
      "firstCalendarYear": 2026,
      "ordinaryMarginalRate": 0.22,
      "accounts": [
        {
          "id": "alder-former",
          "ownerId": "Avery",
          "kind": "401k",
          "birthDate": "1952-06-01",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0,
          "employer": "Alder Design",
          "employment": "former",
          "stillWorkingDeferral": false,
          "moreThanFivePercentOwner": false,
          "allowInService": false,
          "compensation": {"currency": "USD", "amount": "0.00"}
        },
        {
          "id": "reed-current",
          "ownerId": "Avery",
          "kind": "401k",
          "birthDate": "1952-06-01",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0,
          "employer": "Reed Design",
          "employment": "current",
          "stillWorkingDeferral": true,
          "moreThanFivePercentOwner": false,
          "allowInService": false,
          "compensation": {"currency": "USD", "amount": "65000.00"}
        },
        {
          "id": "finch-hsa",
          "ownerId": "Finch",
          "kind": "hsa",
          "birthDate": "1980-06-01",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0,
          "hsaCoverage": "self",
          "eligibleMonths": 12,
          "events": [{"year": 2026, "month": 1, "qualifiedWithdrawal": {"currency": "USD", "amount": "100.00"}}]
        },
        {
          "id": "finch-hsa-two",
          "ownerId": "Finch",
          "kind": "hsa",
          "birthDate": "1980-06-01",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0,
          "hsaCoverage": "self",
          "eligibleMonths": 12
        }
      ]
    }
  }
}
JSON

./planfi --db "$work/household.sqlite" ops forecast-with-accounts <<'JSON'
{
  "scenario": "workplace-and-hsa",
  "accountIds": ["alder-former", "reed-current", "finch-hsa", "finch-hsa-two"],
  "expectedRevisions": {"alder-former": 1, "reed-current": 1, "finch-hsa": 1, "finch-hsa-two": 1},
  "months": 12
}
JSON
```
