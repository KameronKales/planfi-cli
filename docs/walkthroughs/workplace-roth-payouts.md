# Workplace roth payouts

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops forecast <<'JSON'
{
  "plan": {
    "age": 45,
    "retirementAge": 80,
    "years": 10,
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
      "ordinaryMarginalRate": 0.12,
      "accounts": [
        {
          "id": "workplace-roth",
          "kind": "401k",
          "employer": "Example Company",
          "employment": "former",
          "openingBalance": {"currency": "USD", "amount": "10000.00"},
          "annualReturn": 0,
          "designatedRoth": {
            "firstContributionYear": 2024,
            "openingBalance": {"currency": "USD", "amount": "10000.00"},
            "openingBasis": {"currency": "USD", "amount": "8000.00"},
            "inPlanRollovers": []
          },
          "ownerId": "Robin",
          "birthDate": "1980-06-15",
          "separationYear": 2025,
          "events": [
            {
              "year": 2026,
              "month": 1,
              "rothCashPayout": {"amount": {"currency": "USD", "amount": "1000.00"}, "planAccess": "separation"}
            },
            {
              "year": 2026,
              "month": 2,
              "rothCashPayout": {"amount": {"currency": "USD", "amount": "500.00"}, "planAccess": "separation"}
            }
          ]
        }
      ]
    }
  },
  "months": 2
}
JSON

./planfi --db "$work/household.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "robin",
  "plan": {
    "age": 45,
    "retirementAge": 80,
    "years": 10,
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
      "ordinaryMarginalRate": 0.12,
      "accounts": [
        {
          "id": "workplace-roth",
          "kind": "401k",
          "employer": "Example Company",
          "employment": "former",
          "openingBalance": {"currency": "USD", "amount": "10000.00"},
          "annualReturn": 0,
          "designatedRoth": {
            "firstContributionYear": 2024,
            "openingBalance": {"currency": "USD", "amount": "10000.00"},
            "openingBasis": {"currency": "USD", "amount": "8000.00"},
            "inPlanRollovers": []
          },
          "ownerId": "Robin",
          "birthDate": "1980-06-15",
          "separationYear": 2025,
          "events": [
            {
              "year": 2026,
              "month": 1,
              "rothCashPayout": {"amount": {"currency": "USD", "amount": "1000.00"}, "planAccess": "separation"}
            },
            {
              "year": 2026,
              "month": 2,
              "rothCashPayout": {"amount": {"currency": "USD", "amount": "500.00"}, "planAccess": "separation"}
            }
          ]
        }
      ]
    }
  }
}
JSON

./planfi --db "$work/household.sqlite" ops saved-forecast-receipt > "$work/saved-forecast-receipt.json" <<'JSON'
{"scenario": "robin", "months": 2}
JSON

./planfi --db "$work/household.sqlite" ops replay-forecast < "$work/saved-forecast-receipt.json"

./planfi --db "$work/household.sqlite" ops forecast <<'JSON'
{
  "plan": {
    "age": 36,
    "retirementAge": 80,
    "years": 10,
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
      "ordinaryMarginalRate": 0.12,
      "accounts": [
        {
          "id": "workplace-roth",
          "kind": "401k",
          "employer": "Example Company",
          "employment": "former",
          "openingBalance": {"currency": "USD", "amount": "10000.00"},
          "annualReturn": 0,
          "designatedRoth": {
            "firstContributionYear": 2024,
            "openingBalance": {"currency": "USD", "amount": "10000.00"},
            "openingBasis": {"currency": "USD", "amount": "8000.00"},
            "inPlanRollovers": [],
            "beneficiary": {
              "participantId": "Pat",
              "participantBirthDate": "1960-01-01",
              "deathDate": "2025-12-02",
              "recipientClass": "individual",
              "planAtDeath": "all_roth",
              "election": "ten_year"
            }
          },
          "ownerId": "Sam",
          "birthDate": "1990-01-01",
          "events": [
            {
              "year": 2026,
              "month": 1,
              "rothCashPayout": {"amount": {"currency": "USD", "amount": "1000.00"}, "planAccess": "beneficiary"}
            },
            {
              "year": 2029,
              "month": 1,
              "rothCashPayout": {"amount": {"currency": "USD", "amount": "1000.00"}, "planAccess": "beneficiary"}
            }
          ]
        }
      ]
    }
  },
  "months": 120
}
JSON

./planfi --db "$work/household.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "sam",
  "plan": {
    "age": 36,
    "retirementAge": 80,
    "years": 10,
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
      "ordinaryMarginalRate": 0.12,
      "accounts": [
        {
          "id": "workplace-roth",
          "kind": "401k",
          "employer": "Example Company",
          "employment": "former",
          "openingBalance": {"currency": "USD", "amount": "10000.00"},
          "annualReturn": 0,
          "designatedRoth": {
            "firstContributionYear": 2024,
            "openingBalance": {"currency": "USD", "amount": "10000.00"},
            "openingBasis": {"currency": "USD", "amount": "8000.00"},
            "inPlanRollovers": [],
            "beneficiary": {
              "participantId": "Pat",
              "participantBirthDate": "1960-01-01",
              "deathDate": "2025-12-02",
              "recipientClass": "individual",
              "planAtDeath": "all_roth",
              "election": "ten_year"
            }
          },
          "ownerId": "Sam",
          "birthDate": "1990-01-01",
          "events": [
            {
              "year": 2026,
              "month": 1,
              "rothCashPayout": {"amount": {"currency": "USD", "amount": "1000.00"}, "planAccess": "beneficiary"}
            },
            {
              "year": 2029,
              "month": 1,
              "rothCashPayout": {"amount": {"currency": "USD", "amount": "1000.00"}, "planAccess": "beneficiary"}
            }
          ]
        }
      ]
    }
  }
}
JSON

./planfi --db "$work/household.sqlite" ops saved-forecast-receipt > "$work/saved-forecast-receipt-2.json" <<'JSON'
{"scenario": "sam", "months": 120}
JSON

./planfi --db "$work/household.sqlite" ops replay-forecast < "$work/saved-forecast-receipt-2.json"
```
