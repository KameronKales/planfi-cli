# Inherited roth receipt

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory.

```sh
work=$(mktemp -d)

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
          "id": "inherited-plan",
          "ownerId": "Cedar",
          "birthDate": "1990-01-01",
          "employment": "former",
          "employer": "Example Sponsor",
          "kind": "401k",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0,
          "designatedRoth": {
            "openingBalance": {"currency": "USD", "amount": "0.00"},
            "openingBasis": {"currency": "USD", "amount": "0.00"},
            "firstContributionYear": 2024,
            "inPlanRollovers": [],
            "beneficiary": {
              "participantId": "Pat",
              "participantBirthDate": "1950-02-01",
              "deathDate": "2026-05-08",
              "recipientClass": "individual",
              "planAtDeath": "all_roth",
              "election": "ten_year",
              "receipt": {
                "date": "2026-06-15",
                "value": {"currency": "USD", "amount": "10000.00"},
                "basis": {"currency": "USD", "amount": "8000.00"}
              }
            }
          },
          "events": [
            {
              "year": 2026,
              "month": 7,
              "rothCashPayout": {"amount": {"currency": "USD", "amount": "1000.00"}, "planAccess": "beneficiary"}
            }
          ]
        }
      ]
    }
  },
  "months": 7
}
JSON

./planfi --db "$work/household.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "june-receipt",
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
          "id": "inherited-plan",
          "ownerId": "Cedar",
          "birthDate": "1990-01-01",
          "employment": "former",
          "employer": "Example Sponsor",
          "kind": "401k",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0,
          "designatedRoth": {
            "openingBalance": {"currency": "USD", "amount": "0.00"},
            "openingBasis": {"currency": "USD", "amount": "0.00"},
            "firstContributionYear": 2024,
            "inPlanRollovers": [],
            "beneficiary": {
              "participantId": "Pat",
              "participantBirthDate": "1950-02-01",
              "deathDate": "2026-05-08",
              "recipientClass": "individual",
              "planAtDeath": "all_roth",
              "election": "ten_year",
              "receipt": {
                "date": "2026-06-15",
                "value": {"currency": "USD", "amount": "10000.00"},
                "basis": {"currency": "USD", "amount": "8000.00"}
              }
            }
          },
          "events": [
            {
              "year": 2026,
              "month": 7,
              "rothCashPayout": {"amount": {"currency": "USD", "amount": "1000.00"}, "planAccess": "beneficiary"}
            }
          ]
        }
      ]
    }
  }
}
JSON

./planfi --db "$work/household.sqlite" ops saved-forecast-receipt > "$work/saved-forecast-receipt.json" <<'JSON'
{"scenario": "june-receipt", "months": 7}
JSON

./planfi --db "$work/household.sqlite" ops replay-forecast < "$work/saved-forecast-receipt.json"

./planfi --db "$work/household.sqlite" ops forecast <<'JSON'
{
  "plan": {
    "age": 36,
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
      "ordinaryMarginalRate": 0.12,
      "accounts": [
        {
          "id": "inherited-plan",
          "ownerId": "Cedar",
          "birthDate": "1990-01-01",
          "employment": "former",
          "employer": "Example Sponsor",
          "kind": "401k",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0,
          "designatedRoth": {
            "openingBalance": {"currency": "USD", "amount": "0.00"},
            "openingBasis": {"currency": "USD", "amount": "0.00"},
            "firstContributionYear": 2024,
            "inPlanRollovers": [],
            "beneficiary": {
              "participantId": "Pat",
              "participantBirthDate": "1944-01-01",
              "deathDate": "2026-05-08",
              "recipientClass": "individual",
              "planAtDeath": "mixed_after_rbd",
              "election": "ten_year",
              "receipt": {
                "date": "2026-06-15",
                "value": {"currency": "USD", "amount": "10000.00"},
                "basis": {"currency": "USD", "amount": "8000.00"},
                "deathYearUnpaidMinimum": {"currency": "USD", "amount": "1200.00"}
              },
              "requiredBeginningDate": "2015-04-01"
            }
          },
          "events": [
            {
              "year": 2026,
              "month": 7,
              "rothCashPayout": {"amount": {"currency": "USD", "amount": "1000.00"}, "planAccess": "beneficiary"}
            }
          ]
        }
      ]
    }
  },
  "months": 12
}
JSON

./planfi --db "$work/household.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "unpaid-participant-minimum",
  "plan": {
    "age": 36,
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
      "ordinaryMarginalRate": 0.12,
      "accounts": [
        {
          "id": "inherited-plan",
          "ownerId": "Cedar",
          "birthDate": "1990-01-01",
          "employment": "former",
          "employer": "Example Sponsor",
          "kind": "401k",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0,
          "designatedRoth": {
            "openingBalance": {"currency": "USD", "amount": "0.00"},
            "openingBasis": {"currency": "USD", "amount": "0.00"},
            "firstContributionYear": 2024,
            "inPlanRollovers": [],
            "beneficiary": {
              "participantId": "Pat",
              "participantBirthDate": "1944-01-01",
              "deathDate": "2026-05-08",
              "recipientClass": "individual",
              "planAtDeath": "mixed_after_rbd",
              "election": "ten_year",
              "receipt": {
                "date": "2026-06-15",
                "value": {"currency": "USD", "amount": "10000.00"},
                "basis": {"currency": "USD", "amount": "8000.00"},
                "deathYearUnpaidMinimum": {"currency": "USD", "amount": "1200.00"}
              },
              "requiredBeginningDate": "2015-04-01"
            }
          },
          "events": [
            {
              "year": 2026,
              "month": 7,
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
{"scenario": "unpaid-participant-minimum", "months": 12}
JSON

./planfi --db "$work/household.sqlite" ops replay-forecast < "$work/saved-forecast-receipt-2.json"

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
          "id": "inherited-plan",
          "ownerId": "Cedar",
          "birthDate": "1990-01-01",
          "employment": "former",
          "employer": "Example Sponsor",
          "kind": "401k",
          "openingBalance": {"currency": "USD", "amount": "10000.00"},
          "annualReturn": 0,
          "designatedRoth": {
            "openingBalance": {"currency": "USD", "amount": "10000.00"},
            "openingBasis": {"currency": "USD", "amount": "8000.00"},
            "firstContributionYear": 2018,
            "inPlanRollovers": [],
            "beneficiary": {
              "participantId": "Pat",
              "participantBirthDate": "1950-02-01",
              "deathDate": "2021-03-02",
              "recipientClass": "successor",
              "planAtDeath": "all_roth",
              "election": "administrator_schedule",
              "administratorSchedule": {
                "rule": "original_ten_year",
                "deadlineYear": 2031,
                "taxRecipient": "individual",
                "priorBeneficiaryId": "First",
                "priorBeneficiaryDeathDate": "2025-12-15"
              },
              "planAllocatedMinimums": [
                {"year": 2026, "amount": {"currency": "USD", "amount": "125.00"}},
                {"year": 2027, "amount": {"currency": "USD", "amount": "0.00"}},
                {"year": 2028, "amount": {"currency": "USD", "amount": "0.00"}},
                {"year": 2029, "amount": {"currency": "USD", "amount": "0.00"}},
                {"year": 2030, "amount": {"currency": "USD", "amount": "0.00"}}
              ]
            }
          }
        }
      ]
    }
  },
  "months": 72
}
JSON

./planfi --db "$work/household.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "successor",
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
          "id": "inherited-plan",
          "ownerId": "Cedar",
          "birthDate": "1990-01-01",
          "employment": "former",
          "employer": "Example Sponsor",
          "kind": "401k",
          "openingBalance": {"currency": "USD", "amount": "10000.00"},
          "annualReturn": 0,
          "designatedRoth": {
            "openingBalance": {"currency": "USD", "amount": "10000.00"},
            "openingBasis": {"currency": "USD", "amount": "8000.00"},
            "firstContributionYear": 2018,
            "inPlanRollovers": [],
            "beneficiary": {
              "participantId": "Pat",
              "participantBirthDate": "1950-02-01",
              "deathDate": "2021-03-02",
              "recipientClass": "successor",
              "planAtDeath": "all_roth",
              "election": "administrator_schedule",
              "administratorSchedule": {
                "rule": "original_ten_year",
                "deadlineYear": 2031,
                "taxRecipient": "individual",
                "priorBeneficiaryId": "First",
                "priorBeneficiaryDeathDate": "2025-12-15"
              },
              "planAllocatedMinimums": [
                {"year": 2026, "amount": {"currency": "USD", "amount": "125.00"}},
                {"year": 2027, "amount": {"currency": "USD", "amount": "0.00"}},
                {"year": 2028, "amount": {"currency": "USD", "amount": "0.00"}},
                {"year": 2029, "amount": {"currency": "USD", "amount": "0.00"}},
                {"year": 2030, "amount": {"currency": "USD", "amount": "0.00"}}
              ]
            }
          }
        }
      ]
    }
  }
}
JSON

./planfi --db "$work/household.sqlite" ops saved-forecast-receipt > "$work/saved-forecast-receipt-3.json" <<'JSON'
{"scenario": "successor", "months": 72}
JSON

./planfi --db "$work/household.sqlite" ops replay-forecast < "$work/saved-forecast-receipt-3.json"

./planfi --db "$work/household.sqlite" ops forecast <<'JSON'
{
  "plan": {
    "age": 36,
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
      "ordinaryMarginalRate": 0.12,
      "accounts": [
        {
          "id": "inherited-plan",
          "ownerId": "Elm Trust",
          "birthDate": "1950-02-01",
          "employment": "former",
          "employer": "Example Sponsor",
          "kind": "401k",
          "openingBalance": {"currency": "USD", "amount": "10000.00"},
          "annualReturn": 0,
          "designatedRoth": {
            "openingBalance": {"currency": "USD", "amount": "10000.00"},
            "openingBasis": {"currency": "USD", "amount": "8000.00"},
            "firstContributionYear": 2024,
            "inPlanRollovers": [],
            "beneficiary": {
              "participantId": "Pat",
              "participantBirthDate": "1950-02-01",
              "deathDate": "2025-12-02",
              "recipientClass": "trust",
              "planAtDeath": "all_roth",
              "election": "administrator_schedule",
              "administratorSchedule": {"rule": "life_expectancy", "taxRecipient": "fiduciary"},
              "planAllocatedMinimums": [{"year": 2026, "amount": {"currency": "USD", "amount": "250.00"}}]
            }
          }
        }
      ]
    }
  },
  "months": 12
}
JSON

./planfi --db "$work/household.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "elm-trust",
  "plan": {
    "age": 36,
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
      "ordinaryMarginalRate": 0.12,
      "accounts": [
        {
          "id": "inherited-plan",
          "ownerId": "Elm Trust",
          "birthDate": "1950-02-01",
          "employment": "former",
          "employer": "Example Sponsor",
          "kind": "401k",
          "openingBalance": {"currency": "USD", "amount": "10000.00"},
          "annualReturn": 0,
          "designatedRoth": {
            "openingBalance": {"currency": "USD", "amount": "10000.00"},
            "openingBasis": {"currency": "USD", "amount": "8000.00"},
            "firstContributionYear": 2024,
            "inPlanRollovers": [],
            "beneficiary": {
              "participantId": "Pat",
              "participantBirthDate": "1950-02-01",
              "deathDate": "2025-12-02",
              "recipientClass": "trust",
              "planAtDeath": "all_roth",
              "election": "administrator_schedule",
              "administratorSchedule": {"rule": "life_expectancy", "taxRecipient": "fiduciary"},
              "planAllocatedMinimums": [{"year": 2026, "amount": {"currency": "USD", "amount": "250.00"}}]
            }
          }
        }
      ]
    }
  }
}
JSON

./planfi --db "$work/household.sqlite" ops saved-forecast-receipt > "$work/saved-forecast-receipt-4.json" <<'JSON'
{"scenario": "elm-trust", "months": 12}
JSON

./planfi --db "$work/household.sqlite" ops replay-forecast < "$work/saved-forecast-receipt-4.json"
```
