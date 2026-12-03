# Roth annual ordering

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops forecast <<'JSON'
{
  "plan": {
    "age": 50,
    "retirementAge": 50,
    "years": 3,
    "lifeExpectancy": 90,
    "desiredAnnualSpend": {"currency": "USD", "amount": "1080.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0"},
      "monthlyContribution": {"currency": "USD", "amount": "0"},
      "annualAppreciationRate": 0
    },
    "cash": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0"},
      "annualAppreciationRate": 0
    },
    "householdRmd": {
      "firstCalendarYear": 2026,
      "filingStatus": "single",
      "otherOrdinaryIncome": {"currency": "USD", "amount": "0.00"},
      "accounts": [
        {
          "birthYear": 1976,
          "annualReturn": 0,
          "priorDecemberBalance": {"currency": "USD", "amount": "100.00"},
          "ownerId": "Juniper",
          "id": "traditional",
          "openingNondeductibleBasis": {"currency": "USD", "amount": "0"}
        }
      ],
      "rothAccounts": [
        {
          "id": "roth",
          "ownerId": "Juniper",
          "openingBalance": {"currency": "USD", "amount": "100.00"},
          "annualReturn": 0
        },
        {
          "id": "second",
          "ownerId": "Juniper",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0
        }
      ],
      "withdrawalOrder": [
        {
          "accountId": "roth",
          "ownerId": "Juniper",
          "ownerBirthDate": "1976-01-01",
          "firstRothContributionYear": 2015
        }
      ],
      "rothContributionBasis": [
        {
          "ownerId": "Juniper",
          "remainingRegularContributions": {"currency": "USD", "amount": "0.00"},
          "basisHistory": "regular_contributions_conversions_and_earnings",
          "penaltyException": "none",
          "conversionLayers": []
        }
      ],
      "conversions": [
        {
          "sourceId": "traditional",
          "destinationId": "second",
          "year": 2026,
          "month": 12,
          "amount": {"currency": "USD", "amount": "100.00"},
          "taxPaymentSource": "cash"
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
    "age": 50,
    "retirementAge": 50,
    "years": 3,
    "lifeExpectancy": 90,
    "desiredAnnualSpend": {"currency": "USD", "amount": "1080.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0"},
      "monthlyContribution": {"currency": "USD", "amount": "0"},
      "annualAppreciationRate": 0
    },
    "cash": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0"},
      "annualAppreciationRate": 0
    },
    "householdRmd": {
      "firstCalendarYear": 2026,
      "filingStatus": "single",
      "otherOrdinaryIncome": {"currency": "USD", "amount": "0.00"},
      "accounts": [
        {
          "birthYear": 1976,
          "annualReturn": 0,
          "priorDecemberBalance": {"currency": "USD", "amount": "100.00"},
          "ownerId": "Juniper",
          "id": "traditional",
          "openingNondeductibleBasis": {"currency": "USD", "amount": "0"}
        }
      ],
      "rothAccounts": [
        {
          "id": "roth",
          "ownerId": "Juniper",
          "openingBalance": {"currency": "USD", "amount": "100.00"},
          "annualReturn": 0
        },
        {
          "id": "second",
          "ownerId": "Juniper",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0
        }
      ],
      "withdrawalOrder": [
        {
          "accountId": "roth",
          "ownerId": "Juniper",
          "ownerBirthDate": "1976-01-01",
          "firstRothContributionYear": 2015
        }
      ],
      "rothContributionBasis": [
        {
          "ownerId": "Juniper",
          "remainingRegularContributions": {"currency": "USD", "amount": "0.00"},
          "basisHistory": "regular_contributions_conversions_and_earnings",
          "penaltyException": "none",
          "conversionLayers": []
        }
      ],
      "conversions": [
        {
          "sourceId": "traditional",
          "destinationId": "second",
          "year": 2026,
          "month": 12,
          "amount": {"currency": "USD", "amount": "100.00"},
          "taxPaymentSource": "cash"
        }
      ]
    }
  },
  "months": 1
}
JSON

./planfi --db "$work/household.sqlite" ops forecast <<'JSON'
{
  "plan": {
    "age": 50,
    "retirementAge": 50,
    "years": 3,
    "lifeExpectancy": 90,
    "desiredAnnualSpend": {"currency": "USD", "amount": "1080.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0"},
      "monthlyContribution": {"currency": "USD", "amount": "0"},
      "annualAppreciationRate": 0
    },
    "cash": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0"},
      "annualAppreciationRate": 0
    },
    "householdRmd": {
      "firstCalendarYear": 2026,
      "filingStatus": "single",
      "otherOrdinaryIncome": {"currency": "USD", "amount": "0.00"},
      "accounts": [
        {
          "birthYear": 1976,
          "annualReturn": 0,
          "priorDecemberBalance": {"currency": "USD", "amount": "40.00"},
          "ownerId": "Juniper",
          "id": "traditional",
          "openingNondeductibleBasis": {"currency": "USD", "amount": "0"}
        }
      ],
      "rothAccounts": [
        {
          "id": "roth",
          "ownerId": "Juniper",
          "openingBalance": {"currency": "USD", "amount": "100.00"},
          "annualReturn": 0
        },
        {
          "id": "second",
          "ownerId": "Juniper",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0
        }
      ],
      "withdrawalOrder": [
        {
          "accountId": "roth",
          "ownerId": "Juniper",
          "ownerBirthDate": "1976-01-01",
          "firstRothContributionYear": 2015
        }
      ],
      "rothContributionBasis": [
        {
          "ownerId": "Juniper",
          "remainingRegularContributions": {"currency": "USD", "amount": "0.00"},
          "basisHistory": "regular_contributions_conversions_and_earnings",
          "penaltyException": "none",
          "conversionLayers": []
        }
      ],
      "conversions": [
        {
          "sourceId": "traditional",
          "destinationId": "second",
          "year": 2026,
          "month": 12,
          "amount": {"currency": "USD", "amount": "100.00"},
          "taxPaymentSource": "cash"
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
    "age": 50,
    "retirementAge": 50,
    "years": 3,
    "lifeExpectancy": 90,
    "desiredAnnualSpend": {"currency": "USD", "amount": "1080.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0"},
      "monthlyContribution": {"currency": "USD", "amount": "0"},
      "annualAppreciationRate": 0
    },
    "cash": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0"},
      "annualAppreciationRate": 0
    },
    "householdRmd": {
      "firstCalendarYear": 2026,
      "filingStatus": "single",
      "otherOrdinaryIncome": {"currency": "USD", "amount": "0.00"},
      "accounts": [
        {
          "birthYear": 1976,
          "annualReturn": 0,
          "priorDecemberBalance": {"currency": "USD", "amount": "40.00"},
          "ownerId": "Juniper",
          "id": "traditional",
          "openingNondeductibleBasis": {"currency": "USD", "amount": "0"}
        }
      ],
      "rothAccounts": [
        {
          "id": "roth",
          "ownerId": "Juniper",
          "openingBalance": {"currency": "USD", "amount": "100.00"},
          "annualReturn": 0
        },
        {
          "id": "second",
          "ownerId": "Juniper",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0
        }
      ],
      "withdrawalOrder": [
        {
          "accountId": "roth",
          "ownerId": "Juniper",
          "ownerBirthDate": "1976-01-01",
          "firstRothContributionYear": 2015
        }
      ],
      "rothContributionBasis": [
        {
          "ownerId": "Juniper",
          "remainingRegularContributions": {"currency": "USD", "amount": "0.00"},
          "basisHistory": "regular_contributions_conversions_and_earnings",
          "penaltyException": "none",
          "conversionLayers": []
        }
      ],
      "conversions": [
        {
          "sourceId": "traditional",
          "destinationId": "second",
          "year": 2026,
          "month": 12,
          "amount": {"currency": "USD", "amount": "100.00"},
          "taxPaymentSource": "cash"
        }
      ]
    }
  },
  "months": 1
}
JSON

./planfi --db "$work/household.sqlite" ops forecast <<'JSON'
{
  "plan": {
    "age": 50,
    "retirementAge": 50,
    "years": 3,
    "lifeExpectancy": 90,
    "desiredAnnualSpend": {"currency": "USD", "amount": "1080.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0"},
      "monthlyContribution": {"currency": "USD", "amount": "0"},
      "annualAppreciationRate": 0
    },
    "cash": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0"},
      "annualAppreciationRate": 0
    },
    "householdRmd": {
      "firstCalendarYear": 2026,
      "filingStatus": "single",
      "otherOrdinaryIncome": {"currency": "USD", "amount": "0.00"},
      "accounts": [
        {
          "birthYear": 1976,
          "annualReturn": 0,
          "priorDecemberBalance": {"currency": "USD", "amount": "0.00"},
          "ownerId": "Juniper",
          "id": "traditional",
          "openingNondeductibleBasis": {"currency": "USD", "amount": "0"}
        }
      ],
      "rothAccounts": [
        {
          "id": "roth",
          "ownerId": "Juniper",
          "openingBalance": {"currency": "USD", "amount": "100.00"},
          "annualReturn": 0
        },
        {
          "id": "second",
          "ownerId": "Juniper",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0
        }
      ],
      "withdrawalOrder": [
        {
          "accountId": "roth",
          "ownerId": "Juniper",
          "ownerBirthDate": "1976-01-01",
          "firstRothContributionYear": 2015
        }
      ],
      "rothContributionBasis": [
        {
          "ownerId": "Juniper",
          "remainingRegularContributions": {"currency": "USD", "amount": "0.00"},
          "basisHistory": "regular_contributions_conversions_and_earnings",
          "penaltyException": "none",
          "conversionLayers": []
        }
      ],
      "conversions": [
        {
          "sourceId": "traditional",
          "destinationId": "second",
          "year": 2026,
          "month": 12,
          "amount": {"currency": "USD", "amount": "100.00"},
          "taxPaymentSource": "cash"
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
    "age": 50,
    "retirementAge": 50,
    "years": 3,
    "lifeExpectancy": 90,
    "desiredAnnualSpend": {"currency": "USD", "amount": "1080.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0"},
      "monthlyContribution": {"currency": "USD", "amount": "0"},
      "annualAppreciationRate": 0
    },
    "cash": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0"},
      "annualAppreciationRate": 0
    },
    "householdRmd": {
      "firstCalendarYear": 2026,
      "filingStatus": "single",
      "otherOrdinaryIncome": {"currency": "USD", "amount": "0.00"},
      "accounts": [
        {
          "birthYear": 1976,
          "annualReturn": 0,
          "priorDecemberBalance": {"currency": "USD", "amount": "0.00"},
          "ownerId": "Juniper",
          "id": "traditional",
          "openingNondeductibleBasis": {"currency": "USD", "amount": "0"}
        }
      ],
      "rothAccounts": [
        {
          "id": "roth",
          "ownerId": "Juniper",
          "openingBalance": {"currency": "USD", "amount": "100.00"},
          "annualReturn": 0
        },
        {
          "id": "second",
          "ownerId": "Juniper",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0
        }
      ],
      "withdrawalOrder": [
        {
          "accountId": "roth",
          "ownerId": "Juniper",
          "ownerBirthDate": "1976-01-01",
          "firstRothContributionYear": 2015
        }
      ],
      "rothContributionBasis": [
        {
          "ownerId": "Juniper",
          "remainingRegularContributions": {"currency": "USD", "amount": "0.00"},
          "basisHistory": "regular_contributions_conversions_and_earnings",
          "penaltyException": "none",
          "conversionLayers": []
        }
      ],
      "conversions": [
        {
          "sourceId": "traditional",
          "destinationId": "second",
          "year": 2026,
          "month": 12,
          "amount": {"currency": "USD", "amount": "100.00"},
          "taxPaymentSource": "cash"
        }
      ]
    }
  },
  "months": 1
}
JSON
```
