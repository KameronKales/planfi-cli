# Workplace roth

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory. When one request needs a value returned by an earlier command, the `jq -c` lines copy that JSON field. You can also copy the indicated field from the saved response into the next request by hand.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops forecast <<'JSON'
{
  "plan": {
    "age": 75,
    "retirementAge": 80,
    "years": 1,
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
      "annualAppreciationRate": 0
    },
    "householdBenefits": {
      "firstCalendarYear": 2026,
      "ordinaryMarginalRate": 0.1,
      "accounts": [
        {
          "id": "work",
          "kind": "401k",
          "ownerId": "Cedar",
          "employer": "Example Company",
          "employment": "former",
          "birthDate": "1951-06-01",
          "openingBalance": {"currency": "USD", "amount": "24600.00"},
          "annualReturn": 0,
          "designatedRoth": {"openingBalance": {"currency": "USD", "amount": "0.00"}, "firstContributionYear": 2020}
        }
      ]
    }
  },
  "months": 12
}
JSON

./planfi --db "$work/household.sqlite" ops forecast <<'JSON'
{
  "plan": {
    "age": 75,
    "retirementAge": 80,
    "years": 1,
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
      "annualAppreciationRate": 0
    },
    "householdBenefits": {
      "firstCalendarYear": 2026,
      "ordinaryMarginalRate": 0.1,
      "accounts": [
        {
          "id": "work",
          "kind": "401k",
          "ownerId": "Cedar",
          "employer": "Example Company",
          "employment": "former",
          "birthDate": "1951-06-01",
          "openingBalance": {"currency": "USD", "amount": "24600.00"},
          "annualReturn": 0,
          "designatedRoth": {"openingBalance": {"currency": "USD", "amount": "12300.00"}, "firstContributionYear": 2020}
        }
      ]
    }
  },
  "months": 12
}
JSON

./planfi --db "$work/household.sqlite" ops forecast <<'JSON'
{
  "plan": {
    "age": 75,
    "retirementAge": 80,
    "years": 1,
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
      "annualAppreciationRate": 0
    },
    "householdBenefits": {
      "firstCalendarYear": 2026,
      "ordinaryMarginalRate": 0.1,
      "accounts": [
        {
          "id": "work",
          "kind": "401k",
          "ownerId": "Cedar",
          "employer": "Example Company",
          "employment": "former",
          "birthDate": "1951-06-01",
          "openingBalance": {"currency": "USD", "amount": "24600.00"},
          "annualReturn": 0,
          "designatedRoth": {"openingBalance": {"currency": "USD", "amount": "24600.00"}, "firstContributionYear": 2020}
        }
      ]
    }
  },
  "months": 12
}
JSON

./planfi --db "$work/household.sqlite" ops forecast <<'JSON'
{
  "plan": {
    "age": 75,
    "retirementAge": 80,
    "years": 1,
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
      "annualAppreciationRate": 0
    },
    "householdBenefits": {
      "firstCalendarYear": 2026,
      "ordinaryMarginalRate": 0.1,
      "accounts": [
        {
          "id": "work",
          "kind": "401k",
          "ownerId": "Cedar",
          "employer": "Example Company",
          "employment": "former",
          "birthDate": "1951-06-01",
          "openingBalance": {"currency": "USD", "amount": "24600.00"},
          "annualReturn": 0,
          "designatedRoth": {"openingBalance": {"currency": "USD", "amount": "12300.00"}, "firstContributionYear": 2020},
          "events": [{"year": 2026, "month": 1, "rothWithdrawal": {"currency": "USD", "amount": "500.00"}}]
        }
      ]
    }
  },
  "months": 12
}
JSON

./planfi --db "$work/household.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "workplace",
  "plan": {
    "age": 75,
    "retirementAge": 80,
    "years": 1,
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
      "annualAppreciationRate": 0
    },
    "householdBenefits": {
      "firstCalendarYear": 2026,
      "ordinaryMarginalRate": 0.1,
      "accounts": [
        {
          "id": "work",
          "kind": "401k",
          "ownerId": "Cedar",
          "employer": "Example Company",
          "employment": "former",
          "birthDate": "1951-06-01",
          "openingBalance": {"currency": "USD", "amount": "50000.00"},
          "annualReturn": 0,
          "designatedRoth": {"openingBalance": {"currency": "USD", "amount": "0.00"}, "firstContributionYear": 2020},
          "events": [{"year": 2026, "month": 1, "rothWithdrawal": {"currency": "USD", "amount": "500.00"}}]
        }
      ]
    }
  }
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "work",
    "name": "Work account",
    "owners": ["Cedar"],
    "institution": "Example Custodian",
    "employer": "Example Company",
    "kind": "401k",
    "asOf": "2025-12-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "24600.00"}},
    "designatedRothBalance": {"currency": "USD", "amount": "12300.00"}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops forecast-with-accounts > "$work/forecast-with-accounts.json" <<'JSON'
{"scenario": "workplace", "months": 12, "accountIds": ["work"]}
JSON
sourceVersion_7=$(jq -c .sourceVersion "$work/forecast-with-accounts.json")

./planfi --db "$work/household.sqlite" ops saved-forecast-receipt > "$work/saved-forecast-receipt.json" <<JSON
{
  "scenario": "workplace",
  "months": 12,
  "accountIds": ["work"],
  "expectedSourceVersion": ${sourceVersion_7}
}
JSON

./planfi --db "$work/household.sqlite" ops replay-forecast < "$work/saved-forecast-receipt.json"
```
