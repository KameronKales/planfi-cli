# Survivor payoffs

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" invest calculate insurance-needs - <<'JSON'
{
  "age": 40,
  "retirementAge": 65,
  "years": 25,
  "lifeExpectancy": 90,
  "annualSalary": {"currency": "USD", "amount": "80000.00"},
  "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
  "safeWithdrawalRate": 0.04,
  "inflationRate": 0,
  "cash": {
    "initialValue": {"currency": "USD", "amount": "20000.00"},
    "annualAppreciationRate": 0,
    "monthlyContribution": {"currency": "USD", "amount": "0.00"}
  },
  "stocks": {
    "initialValue": {"currency": "USD", "amount": "0.00"},
    "annualAppreciationRate": 0,
    "monthlyContribution": {"currency": "USD", "amount": "0.00"}
  },
  "realEstate": [
    {
      "name": "Primary home",
      "initialValue": {"currency": "USD", "amount": "400000.00"},
      "annualAppreciationRate": 0,
      "mortgage": {"principal": {"currency": "USD", "amount": "250000.00"}, "annualInterestRate": 0.04, "years": 30},
      "rentalIncome": {"currency": "USD", "amount": "0.00"}
    }
  ],
  "debts": [
    {
      "name": "Joint car loan",
      "balance": {"currency": "USD", "amount": "25000.00"},
      "rate": 0.04,
      "minPayment": {"currency": "USD", "amount": "500.00"}
    },
    {
      "name": "Business equipment",
      "balance": {"currency": "USD", "amount": "32100.00"},
      "rate": 0.04,
      "minPayment": {"currency": "USD", "amount": "500.00"}
    }
  ],
  "insuranceNeeds": {
    "enabled": true,
    "remainingEducationFunding": {"currency": "USD", "amount": "50000.00"},
    "earners": [
      {
        "incomeReplacementYears": 10,
        "mortgagePayoffShare": 1,
        "existingCoverage": {"currency": "USD", "amount": "100000.00"},
        "finalExpenses": {"currency": "USD", "amount": "0.00"},
        "debtPayoffs": ["Joint car loan"]
      }
    ],
    "liquidAssets": {"currency": "USD", "amount": "20000.00"}
  }
}
JSON

./planfi --db "$work/household.sqlite" invest calculate insurance-needs - <<'JSON'
{
  "age": 40,
  "retirementAge": 65,
  "years": 25,
  "lifeExpectancy": 90,
  "annualSalary": {"currency": "USD", "amount": "80000.00"},
  "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
  "safeWithdrawalRate": 0.04,
  "inflationRate": 0,
  "cash": {
    "initialValue": {"currency": "USD", "amount": "20000.00"},
    "annualAppreciationRate": 0,
    "monthlyContribution": {"currency": "USD", "amount": "0.00"}
  },
  "stocks": {
    "initialValue": {"currency": "USD", "amount": "0.00"},
    "annualAppreciationRate": 0,
    "monthlyContribution": {"currency": "USD", "amount": "0.00"}
  },
  "realEstate": [
    {
      "name": "Primary home",
      "initialValue": {"currency": "USD", "amount": "400000.00"},
      "annualAppreciationRate": 0,
      "mortgage": {"principal": {"currency": "USD", "amount": "250000.00"}, "annualInterestRate": 0.04, "years": 30},
      "rentalIncome": {"currency": "USD", "amount": "0.00"}
    }
  ],
  "debts": [
    {
      "name": "Joint car loan",
      "balance": {"currency": "USD", "amount": "25000.00"},
      "rate": 0.04,
      "minPayment": {"currency": "USD", "amount": "500.00"}
    },
    {
      "name": "Business equipment",
      "balance": {"currency": "USD", "amount": "32100.00"},
      "rate": 0.04,
      "minPayment": {"currency": "USD", "amount": "500.00"}
    }
  ],
  "insuranceNeeds": {
    "enabled": true,
    "remainingEducationFunding": {"currency": "USD", "amount": "50000.00"},
    "earners": [
      {
        "incomeReplacementYears": 10,
        "mortgagePayoffShare": 1,
        "existingCoverage": {"currency": "USD", "amount": "100000.00"},
        "finalExpenses": {"currency": "USD", "amount": "0.00"},
        "debtPayoffs": []
      }
    ],
    "liquidAssets": {"currency": "USD", "amount": "20000.00"}
  }
}
JSON

./planfi --db "$work/household.sqlite" invest calculate insurance-needs - <<'JSON'
{
  "age": 40,
  "retirementAge": 65,
  "years": 25,
  "lifeExpectancy": 90,
  "annualSalary": {"currency": "USD", "amount": "80000.00"},
  "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
  "safeWithdrawalRate": 0.04,
  "inflationRate": 0,
  "cash": {
    "initialValue": {"currency": "USD", "amount": "20000.00"},
    "annualAppreciationRate": 0,
    "monthlyContribution": {"currency": "USD", "amount": "0.00"}
  },
  "stocks": {
    "initialValue": {"currency": "USD", "amount": "0.00"},
    "annualAppreciationRate": 0,
    "monthlyContribution": {"currency": "USD", "amount": "0.00"}
  },
  "realEstate": [
    {
      "name": "Primary home",
      "initialValue": {"currency": "USD", "amount": "400000.00"},
      "annualAppreciationRate": 0,
      "mortgage": {"principal": {"currency": "USD", "amount": "250000.00"}, "annualInterestRate": 0.04, "years": 30},
      "rentalIncome": {"currency": "USD", "amount": "0.00"}
    }
  ],
  "debts": [
    {
      "name": "Joint car loan",
      "balance": {"currency": "USD", "amount": "25000.00"},
      "rate": 0.04,
      "minPayment": {"currency": "USD", "amount": "500.00"}
    },
    {
      "name": "Business equipment",
      "balance": {"currency": "USD", "amount": "32100.00"},
      "rate": 0.04,
      "minPayment": {"currency": "USD", "amount": "500.00"}
    }
  ],
  "insuranceNeeds": {
    "enabled": true,
    "remainingEducationFunding": {"currency": "USD", "amount": "50000.00"},
    "earners": [
      {
        "incomeReplacementYears": 10,
        "mortgagePayoffShare": 1,
        "existingCoverage": {"currency": "USD", "amount": "100000.00"},
        "finalExpenses": {"currency": "USD", "amount": "0.00"},
        "debtPayoffs": []
      }
    ],
    "liquidAssets": {"currency": "USD", "amount": "0.00"}
  }
}
JSON

./planfi --db "$work/household.sqlite" invest calculate insurance-needs - <<'JSON'
{
  "age": 40,
  "retirementAge": 65,
  "years": 25,
  "lifeExpectancy": 90,
  "annualSalary": {"currency": "USD", "amount": "80000.00"},
  "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
  "safeWithdrawalRate": 0.04,
  "inflationRate": 0,
  "cash": {
    "initialValue": {"currency": "USD", "amount": "20000.00"},
    "annualAppreciationRate": 0,
    "monthlyContribution": {"currency": "USD", "amount": "0.00"}
  },
  "stocks": {
    "initialValue": {"currency": "USD", "amount": "0.00"},
    "annualAppreciationRate": 0,
    "monthlyContribution": {"currency": "USD", "amount": "0.00"}
  },
  "realEstate": [
    {
      "name": "Primary home",
      "initialValue": {"currency": "USD", "amount": "400000.00"},
      "annualAppreciationRate": 0,
      "mortgage": {"principal": {"currency": "USD", "amount": "250000.00"}, "annualInterestRate": 0.04, "years": 30},
      "rentalIncome": {"currency": "USD", "amount": "0.00"}
    }
  ],
  "debts": [
    {
      "name": "Joint car loan",
      "balance": {"currency": "USD", "amount": "25000.00"},
      "rate": 0.04,
      "minPayment": {"currency": "USD", "amount": "500.00"}
    },
    {
      "name": "Business equipment",
      "balance": {"currency": "USD", "amount": "32100.00"},
      "rate": 0.04,
      "minPayment": {"currency": "USD", "amount": "500.00"}
    }
  ],
  "insuranceNeeds": {
    "enabled": true,
    "remainingEducationFunding": {"currency": "USD", "amount": "50000.00"},
    "earners": [
      {
        "incomeReplacementYears": 10,
        "mortgagePayoffShare": 1,
        "existingCoverage": {"currency": "USD", "amount": "100000.00"},
        "finalExpenses": {"currency": "USD", "amount": "0.00"},
        "debtPayoffs": []
      }
    ],
    "liquidAssets": {"currency": "USD", "amount": "0.01"}
  }
}
JSON

./planfi --db "$work/household.sqlite" invest calculate insurance-needs - <<'JSON'
{
  "age": 40,
  "retirementAge": 65,
  "years": 25,
  "lifeExpectancy": 90,
  "annualSalary": {"currency": "USD", "amount": "80000.00"},
  "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
  "safeWithdrawalRate": 0.04,
  "inflationRate": 0,
  "cash": {
    "initialValue": {"currency": "USD", "amount": "20000.00"},
    "annualAppreciationRate": 0,
    "monthlyContribution": {"currency": "USD", "amount": "0.00"}
  },
  "stocks": {
    "initialValue": {"currency": "USD", "amount": "0.00"},
    "annualAppreciationRate": 0,
    "monthlyContribution": {"currency": "USD", "amount": "0.00"}
  },
  "realEstate": [
    {
      "name": "Primary home",
      "initialValue": {"currency": "USD", "amount": "400000.00"},
      "annualAppreciationRate": 0,
      "mortgage": {"principal": {"currency": "USD", "amount": "250000.00"}, "annualInterestRate": 0.04, "years": 30},
      "rentalIncome": {"currency": "USD", "amount": "0.00"}
    }
  ],
  "debts": [
    {
      "name": "Joint car loan",
      "balance": {"currency": "USD", "amount": "25000.00"},
      "rate": 0.04,
      "minPayment": {"currency": "USD", "amount": "500.00"}
    },
    {
      "name": "Business equipment",
      "balance": {"currency": "USD", "amount": "32100.00"},
      "rate": 0.04,
      "minPayment": {"currency": "USD", "amount": "500.00"}
    }
  ],
  "insuranceNeeds": {
    "enabled": true,
    "remainingEducationFunding": {"currency": "USD", "amount": "50000.00"},
    "earners": [
      {
        "incomeReplacementYears": 10,
        "mortgagePayoffShare": 1,
        "existingCoverage": {"currency": "USD", "amount": "100000.00"},
        "finalExpenses": {"currency": "USD", "amount": "0.00"},
        "debtPayoffs": []
      }
    ]
  }
}
JSON
```
