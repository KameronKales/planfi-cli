# Spousal HSA

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops forecast <<'JSON'
{
  "plan": {
    "age": 40,
    "retirementAge": 65,
    "years": 2,
    "lifeExpectancy": 95,
    "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "cash": {
      "initialValue": {"currency": "USD", "amount": "100000.00"},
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
      "ordinaryMarginalRate": 0,
      "accounts": [
        {
          "id": "avery-hsa",
          "ownerId": "Avery",
          "kind": "hsa",
          "birthDate": "1986-07-01",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0,
          "events": [
            {
              "year": 2026,
              "month": 1,
              "employee": {"currency": "USD", "amount": "4375.00"},
              "employer": {"currency": "USD", "amount": "0.00"}
            }
          ]
        },
        {
          "id": "taylor-hsa",
          "ownerId": "Taylor",
          "kind": "hsa",
          "birthDate": "1986-07-01",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0,
          "events": [
            {
              "year": 2026,
              "month": 1,
              "employee": {"currency": "USD", "amount": "4375.00"},
              "employer": {"currency": "USD", "amount": "0.00"}
            }
          ]
        }
      ],
      "spousalHsaAllocation": {
        "year": 2026,
        "spouses": [
          {"ownerId": "Avery", "coverage": [{"startMonth": 1, "endMonth": 12, "coverage": "family"}]},
          {"ownerId": "Taylor", "coverage": [{"startMonth": 1, "endMonth": 12, "coverage": "family"}]}
        ]
      }
    }
  },
  "months": 12
}
JSON

./planfi --db "$work/household.sqlite" ops forecast <<'JSON'
{
  "plan": {
    "age": 40,
    "retirementAge": 65,
    "years": 2,
    "lifeExpectancy": 95,
    "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "cash": {
      "initialValue": {"currency": "USD", "amount": "100000.00"},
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
      "ordinaryMarginalRate": 0,
      "accounts": [
        {
          "id": "avery-hsa",
          "ownerId": "Avery",
          "kind": "hsa",
          "birthDate": "1986-07-01",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0,
          "events": [
            {
              "year": 2026,
              "month": 1,
              "employee": {"currency": "USD", "amount": "4375.00"},
              "employer": {"currency": "USD", "amount": "0.00"}
            }
          ]
        },
        {
          "id": "taylor-hsa",
          "ownerId": "Taylor",
          "kind": "hsa",
          "birthDate": "1986-07-01",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0,
          "events": [
            {
              "year": 2026,
              "month": 1,
              "employee": {"currency": "USD", "amount": "4375.00"},
              "employer": {"currency": "USD", "amount": "0.00"}
            }
          ]
        }
      ],
      "spousalHsaAllocation": {
        "year": 2026,
        "spouses": [
          {"ownerId": "Avery", "coverage": [{"startMonth": 1, "endMonth": 12, "coverage": "family"}]},
          {"ownerId": "Taylor", "coverage": [{"startMonth": 1, "endMonth": 12, "coverage": "family"}]}
        ]
      }
    }
  },
  "months": 1
}
JSON

./planfi --db "$work/household.sqlite" ops forecast <<'JSON'
{
  "plan": {
    "age": 40,
    "retirementAge": 65,
    "years": 2,
    "lifeExpectancy": 95,
    "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "cash": {
      "initialValue": {"currency": "USD", "amount": "100000.00"},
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
      "ordinaryMarginalRate": 0,
      "accounts": [
        {
          "id": "avery-hsa",
          "ownerId": "Avery",
          "kind": "hsa",
          "birthDate": "1986-07-01",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0,
          "events": [
            {
              "year": 2026,
              "month": 1,
              "employee": {"currency": "USD", "amount": "6000.00"},
              "employer": {"currency": "USD", "amount": "0.00"}
            }
          ]
        },
        {
          "id": "taylor-hsa",
          "ownerId": "Taylor",
          "kind": "hsa",
          "birthDate": "1986-07-01",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0,
          "events": [
            {
              "year": 2026,
              "month": 1,
              "employee": {"currency": "USD", "amount": "2750.00"},
              "employer": {"currency": "USD", "amount": "0.00"}
            }
          ]
        }
      ],
      "spousalHsaAllocation": {
        "year": 2026,
        "spouses": [
          {"ownerId": "Avery", "coverage": [{"startMonth": 1, "endMonth": 12, "coverage": "family"}]},
          {"ownerId": "Taylor", "coverage": [{"startMonth": 1, "endMonth": 12, "coverage": "family"}]}
        ],
        "firstSpouseFamilyShare": {"currency": "USD", "amount": "6000.00"}
      }
    }
  },
  "months": 12
}
JSON

./planfi --db "$work/household.sqlite" ops forecast <<'JSON'
{
  "plan": {
    "age": 40,
    "retirementAge": 65,
    "years": 2,
    "lifeExpectancy": 95,
    "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "cash": {
      "initialValue": {"currency": "USD", "amount": "100000.00"},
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
      "ordinaryMarginalRate": 0,
      "accounts": [
        {
          "id": "avery-hsa",
          "ownerId": "Avery",
          "kind": "hsa",
          "birthDate": "1986-07-01",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0,
          "events": [
            {
              "year": 2026,
              "month": 1,
              "employee": {"currency": "USD", "amount": "6000.00"},
              "employer": {"currency": "USD", "amount": "0.00"}
            }
          ]
        },
        {
          "id": "taylor-hsa",
          "ownerId": "Taylor",
          "kind": "hsa",
          "birthDate": "1986-07-01",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0,
          "events": [
            {
              "year": 2026,
              "month": 1,
              "employee": {"currency": "USD", "amount": "2750.00"},
              "employer": {"currency": "USD", "amount": "0.00"}
            }
          ]
        }
      ],
      "spousalHsaAllocation": {
        "year": 2026,
        "spouses": [
          {"ownerId": "Avery", "coverage": [{"startMonth": 1, "endMonth": 12, "coverage": "family"}]},
          {"ownerId": "Taylor", "coverage": [{"startMonth": 1, "endMonth": 12, "coverage": "family"}]}
        ],
        "firstSpouseFamilyShare": {"currency": "USD", "amount": "6000.00"}
      }
    }
  },
  "months": 1
}
JSON

./planfi --db "$work/household.sqlite" ops forecast <<'JSON'
{
  "plan": {
    "age": 40,
    "retirementAge": 65,
    "years": 2,
    "lifeExpectancy": 95,
    "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "cash": {
      "initialValue": {"currency": "USD", "amount": "100000.00"},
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
      "ordinaryMarginalRate": 0,
      "accounts": [
        {
          "id": "avery-hsa",
          "ownerId": "Avery",
          "kind": "hsa",
          "birthDate": "1971-12-31",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0,
          "events": [
            {
              "year": 2026,
              "month": 1,
              "employee": {"currency": "USD", "amount": "5375.00"},
              "employer": {"currency": "USD", "amount": "0.00"}
            }
          ]
        },
        {
          "id": "taylor-hsa",
          "ownerId": "Taylor",
          "kind": "hsa",
          "birthDate": "1971-12-31",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0,
          "events": [
            {
              "year": 2026,
              "month": 1,
              "employee": {"currency": "USD", "amount": "5375.00"},
              "employer": {"currency": "USD", "amount": "0.00"}
            }
          ]
        }
      ],
      "spousalHsaAllocation": {
        "year": 2026,
        "spouses": [
          {"ownerId": "Avery", "coverage": [{"startMonth": 1, "endMonth": 12, "coverage": "family"}]},
          {"ownerId": "Taylor", "coverage": [{"startMonth": 1, "endMonth": 12, "coverage": "family"}]}
        ]
      }
    }
  },
  "months": 12
}
JSON

./planfi --db "$work/household.sqlite" ops forecast <<'JSON'
{
  "plan": {
    "age": 40,
    "retirementAge": 65,
    "years": 2,
    "lifeExpectancy": 95,
    "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "cash": {
      "initialValue": {"currency": "USD", "amount": "100000.00"},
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
      "ordinaryMarginalRate": 0,
      "accounts": [
        {
          "id": "avery-hsa",
          "ownerId": "Avery",
          "kind": "hsa",
          "birthDate": "1971-12-31",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0,
          "events": [
            {
              "year": 2026,
              "month": 1,
              "employee": {"currency": "USD", "amount": "5375.00"},
              "employer": {"currency": "USD", "amount": "0.00"}
            }
          ]
        },
        {
          "id": "taylor-hsa",
          "ownerId": "Taylor",
          "kind": "hsa",
          "birthDate": "1971-12-31",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0,
          "events": [
            {
              "year": 2026,
              "month": 1,
              "employee": {"currency": "USD", "amount": "5375.00"},
              "employer": {"currency": "USD", "amount": "0.00"}
            }
          ]
        }
      ],
      "spousalHsaAllocation": {
        "year": 2026,
        "spouses": [
          {"ownerId": "Avery", "coverage": [{"startMonth": 1, "endMonth": 12, "coverage": "family"}]},
          {"ownerId": "Taylor", "coverage": [{"startMonth": 1, "endMonth": 12, "coverage": "family"}]}
        ]
      }
    }
  },
  "months": 1
}
JSON

./planfi --db "$work/household.sqlite" ops forecast <<'JSON'
{
  "plan": {
    "age": 40,
    "retirementAge": 65,
    "years": 2,
    "lifeExpectancy": 95,
    "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "cash": {
      "initialValue": {"currency": "USD", "amount": "100000.00"},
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
      "ordinaryMarginalRate": 0,
      "accounts": [
        {
          "id": "avery-hsa",
          "ownerId": "Avery",
          "kind": "hsa",
          "birthDate": "1986-07-01",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0,
          "events": [
            {
              "year": 2026,
              "month": 1,
              "employee": {"currency": "USD", "amount": "3375.00"},
              "employer": {"currency": "USD", "amount": "1000.00"}
            }
          ]
        },
        {
          "id": "taylor-hsa",
          "ownerId": "Taylor",
          "kind": "hsa",
          "birthDate": "1986-07-01",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0,
          "events": [
            {
              "year": 2026,
              "month": 1,
              "employee": {"currency": "USD", "amount": "4375.00"},
              "employer": {"currency": "USD", "amount": "0.00"}
            }
          ]
        }
      ],
      "spousalHsaAllocation": {
        "year": 2026,
        "spouses": [
          {"ownerId": "Avery", "coverage": [{"startMonth": 1, "endMonth": 12, "coverage": "family"}]},
          {"ownerId": "Taylor", "coverage": [{"startMonth": 1, "endMonth": 12, "coverage": "family"}]}
        ]
      }
    }
  },
  "months": 12
}
JSON

./planfi --db "$work/household.sqlite" ops forecast <<'JSON'
{
  "plan": {
    "age": 40,
    "retirementAge": 65,
    "years": 2,
    "lifeExpectancy": 95,
    "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "cash": {
      "initialValue": {"currency": "USD", "amount": "100000.00"},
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
      "ordinaryMarginalRate": 0,
      "accounts": [
        {
          "id": "avery-hsa",
          "ownerId": "Avery",
          "kind": "hsa",
          "birthDate": "1986-07-01",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0,
          "events": [
            {
              "year": 2026,
              "month": 1,
              "employee": {"currency": "USD", "amount": "3375.00"},
              "employer": {"currency": "USD", "amount": "1000.00"}
            }
          ]
        },
        {
          "id": "taylor-hsa",
          "ownerId": "Taylor",
          "kind": "hsa",
          "birthDate": "1986-07-01",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0,
          "events": [
            {
              "year": 2026,
              "month": 1,
              "employee": {"currency": "USD", "amount": "4375.00"},
              "employer": {"currency": "USD", "amount": "0.00"}
            }
          ]
        }
      ],
      "spousalHsaAllocation": {
        "year": 2026,
        "spouses": [
          {"ownerId": "Avery", "coverage": [{"startMonth": 1, "endMonth": 12, "coverage": "family"}]},
          {"ownerId": "Taylor", "coverage": [{"startMonth": 1, "endMonth": 12, "coverage": "family"}]}
        ]
      }
    }
  },
  "months": 1
}
JSON
```
