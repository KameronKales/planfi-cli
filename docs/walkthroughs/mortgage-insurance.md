# Mortgage insurance

Compare monthly cash and the final quoted premium across the standard, extra-payment and confirmed-cancellation scenarios.

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "standard",
  "plan": {
    "age": 65,
    "retirementAge": 70,
    "years": 1,
    "lifeExpectancy": 80,
    "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "cash": {
      "initialValue": {"currency": "USD", "amount": "10000.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "realEstate": [
      {
        "name": "Primary residence",
        "initialValue": {"currency": "USD", "amount": "100000.00"},
        "annualAppreciationRate": 0,
        "mortgage": {
          "principal": {"currency": "USD", "amount": "81000.00"},
          "years": 10,
          "annualInterestRate": 0.06,
          "extraMonthlyPayment": {"currency": "USD", "amount": "0.00"},
          "privateMortgageInsurance": {
            "coverage": "us_hpa_standard_fixed_at_origination",
            "originalValue": {"currency": "USD", "amount": "100000.00"},
            "monthlyPremium": {"currency": "USD", "amount": "81.00"}
          }
        },
        "rentalIncome": {"currency": "USD", "amount": "0.00"}
      }
    ],
    "annualSalary": {"currency": "USD", "amount": "0.00"}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops saved-forecast <<'JSON'
{"scenario": "standard", "months": 6}
JSON

./planfi --db "$work/household.sqlite" ops forecast <<'JSON'
{
  "plan": {
    "age": 65,
    "retirementAge": 70,
    "years": 1,
    "lifeExpectancy": 80,
    "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "cash": {
      "initialValue": {"currency": "USD", "amount": "10000.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "realEstate": [
      {
        "name": "Primary residence",
        "initialValue": {"currency": "USD", "amount": "100000.00"},
        "annualAppreciationRate": 0,
        "mortgage": {
          "principal": {"currency": "USD", "amount": "81000.00"},
          "years": 10,
          "annualInterestRate": 0.06,
          "extraMonthlyPayment": {"currency": "USD", "amount": "0.00"},
          "privateMortgageInsurance": {
            "coverage": "us_hpa_standard_fixed_at_origination",
            "originalValue": {"currency": "USD", "amount": "100000.00"},
            "monthlyPremium": {"currency": "USD", "amount": "81.00"}
          }
        },
        "rentalIncome": {"currency": "USD", "amount": "0.00"}
      }
    ],
    "annualSalary": {"currency": "USD", "amount": "0.00"}
  },
  "months": 6
}
JSON

./planfi --db "$work/household.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "extra",
  "plan": {
    "age": 65,
    "retirementAge": 70,
    "years": 1,
    "lifeExpectancy": 80,
    "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "cash": {
      "initialValue": {"currency": "USD", "amount": "10000.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "realEstate": [
      {
        "name": "Primary residence",
        "initialValue": {"currency": "USD", "amount": "100000.00"},
        "annualAppreciationRate": 0,
        "mortgage": {
          "principal": {"currency": "USD", "amount": "81000.00"},
          "years": 10,
          "annualInterestRate": 0.06,
          "extraMonthlyPayment": {"currency": "USD", "amount": "500.00"},
          "privateMortgageInsurance": {
            "coverage": "us_hpa_standard_fixed_at_origination",
            "originalValue": {"currency": "USD", "amount": "100000.00"},
            "monthlyPremium": {"currency": "USD", "amount": "81.00"}
          }
        },
        "rentalIncome": {"currency": "USD", "amount": "0.00"}
      }
    ],
    "annualSalary": {"currency": "USD", "amount": "0.00"}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops saved-forecast <<'JSON'
{"scenario": "extra", "months": 6}
JSON

./planfi --db "$work/household.sqlite" ops forecast <<'JSON'
{
  "plan": {
    "age": 65,
    "retirementAge": 70,
    "years": 1,
    "lifeExpectancy": 80,
    "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "cash": {
      "initialValue": {"currency": "USD", "amount": "10000.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "realEstate": [
      {
        "name": "Primary residence",
        "initialValue": {"currency": "USD", "amount": "100000.00"},
        "annualAppreciationRate": 0,
        "mortgage": {
          "principal": {"currency": "USD", "amount": "81000.00"},
          "years": 10,
          "annualInterestRate": 0.06,
          "extraMonthlyPayment": {"currency": "USD", "amount": "500.00"},
          "privateMortgageInsurance": {
            "coverage": "us_hpa_standard_fixed_at_origination",
            "originalValue": {"currency": "USD", "amount": "100000.00"},
            "monthlyPremium": {"currency": "USD", "amount": "81.00"}
          }
        },
        "rentalIncome": {"currency": "USD", "amount": "0.00"}
      }
    ],
    "annualSalary": {"currency": "USD", "amount": "0.00"}
  },
  "months": 6
}
JSON

./planfi --db "$work/household.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "confirmed",
  "plan": {
    "age": 65,
    "retirementAge": 70,
    "years": 1,
    "lifeExpectancy": 80,
    "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "cash": {
      "initialValue": {"currency": "USD", "amount": "10000.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "realEstate": [
      {
        "name": "Primary residence",
        "initialValue": {"currency": "USD", "amount": "100000.00"},
        "annualAppreciationRate": 0,
        "mortgage": {
          "principal": {"currency": "USD", "amount": "81000.00"},
          "years": 10,
          "annualInterestRate": 0.06,
          "extraMonthlyPayment": {"currency": "USD", "amount": "500.00"},
          "privateMortgageInsurance": {
            "coverage": "us_hpa_standard_fixed_at_origination",
            "originalValue": {"currency": "USD", "amount": "100000.00"},
            "monthlyPremium": {"currency": "USD", "amount": "81.00"},
            "firstUnbilledAfterApproval": 3
          }
        },
        "rentalIncome": {"currency": "USD", "amount": "0.00"}
      }
    ],
    "annualSalary": {"currency": "USD", "amount": "0.00"}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops saved-forecast <<'JSON'
{"scenario": "confirmed", "months": 6}
JSON

./planfi --db "$work/household.sqlite" ops forecast <<'JSON'
{
  "plan": {
    "age": 65,
    "retirementAge": 70,
    "years": 1,
    "lifeExpectancy": 80,
    "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "cash": {
      "initialValue": {"currency": "USD", "amount": "10000.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "realEstate": [
      {
        "name": "Primary residence",
        "initialValue": {"currency": "USD", "amount": "100000.00"},
        "annualAppreciationRate": 0,
        "mortgage": {
          "principal": {"currency": "USD", "amount": "81000.00"},
          "years": 10,
          "annualInterestRate": 0.06,
          "extraMonthlyPayment": {"currency": "USD", "amount": "500.00"},
          "privateMortgageInsurance": {
            "coverage": "us_hpa_standard_fixed_at_origination",
            "originalValue": {"currency": "USD", "amount": "100000.00"},
            "monthlyPremium": {"currency": "USD", "amount": "81.00"},
            "firstUnbilledAfterApproval": 3
          }
        },
        "rentalIncome": {"currency": "USD", "amount": "0.00"}
      }
    ],
    "annualSalary": {"currency": "USD", "amount": "0.00"}
  },
  "months": 6
}
JSON

./planfi --db "$work/household.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "withoutPremium",
  "plan": {
    "age": 65,
    "retirementAge": 70,
    "years": 1,
    "lifeExpectancy": 80,
    "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "cash": {
      "initialValue": {"currency": "USD", "amount": "10000.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "realEstate": [
      {
        "name": "Primary residence",
        "initialValue": {"currency": "USD", "amount": "100000.00"},
        "annualAppreciationRate": 0,
        "mortgage": {
          "principal": {"currency": "USD", "amount": "81000.00"},
          "years": 10,
          "annualInterestRate": 0.06,
          "extraMonthlyPayment": {"currency": "USD", "amount": "0.00"}
        },
        "rentalIncome": {"currency": "USD", "amount": "0.00"}
      }
    ],
    "annualSalary": {"currency": "USD", "amount": "0.00"}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops saved-forecast <<'JSON'
{"scenario": "withoutPremium", "months": 6}
JSON

./planfi --db "$work/household.sqlite" ops forecast <<'JSON'
{
  "plan": {
    "age": 65,
    "retirementAge": 70,
    "years": 1,
    "lifeExpectancy": 80,
    "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "cash": {
      "initialValue": {"currency": "USD", "amount": "10000.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "realEstate": [
      {
        "name": "Primary residence",
        "initialValue": {"currency": "USD", "amount": "100000.00"},
        "annualAppreciationRate": 0,
        "mortgage": {
          "principal": {"currency": "USD", "amount": "81000.00"},
          "years": 10,
          "annualInterestRate": 0.06,
          "extraMonthlyPayment": {"currency": "USD", "amount": "0.00"}
        },
        "rentalIncome": {"currency": "USD", "amount": "0.00"}
      }
    ],
    "annualSalary": {"currency": "USD", "amount": "0.00"}
  },
  "months": 6
}
JSON
```
