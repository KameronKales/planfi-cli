# Compare retirement spending choices

Compare the two saved scenarios with the same $4,000 month-end cash reserve. The highest feasible annual spending is $6,000 when all cash is available immediately and $5,700 when the Roth payout arrives in month 24.

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops import-bank-statement <<'JSON'
{
  "bankId": "110",
  "accountId": "0001",
  "destination": "checking",
  "csvMapping": {
    "currency": "USD",
    "dateFormat": "YYYY-MM-DD",
    "dateColumn": "Date",
    "payeeColumn": "Merchant",
    "referenceColumn": "Reference",
    "amountColumn": "Amount"
  },
  "statement": "Date,Merchant,Amount,Reference\n2026-01-15,Grocer,-600.00,A\n2026-02-02,Grocer,-500.00,B\n2026-02-24,Grocer refund,50.00,C\n2026-02-26,Roof repair,-1000.00,D\n",
  "allocations": {
    "A": [{"category": "groceries", "amount": {"currency": "USD", "amount": "600.00"}}],
    "B": [{"category": "groceries", "amount": {"currency": "USD", "amount": "500.00"}}],
    "C": [{"category": "groceries", "amount": {"currency": "USD", "amount": "50.00"}}],
    "D": [{"category": "one-time", "amount": {"currency": "USD", "amount": "1000.00"}}]
  }
}
JSON

./planfi --db "$work/household.sqlite" ops finish-bank-reconciliation <<'JSON'
{
  "destination": "checking",
  "date": "2026-01-31",
  "bankClose": {"currency": "USD", "amount": "2400.00"},
  "opening": {"date": "2026-01-01", "amount": {"currency": "USD", "amount": "3000.00"}}
}
JSON

./planfi --db "$work/household.sqlite" ops finish-bank-reconciliation <<'JSON'
{"destination": "checking", "date": "2026-02-28", "bankClose": {"currency": "USD", "amount": "950.00"}}
JSON

./planfi --db "$work/household.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "all-cash",
  "plan": {
    "age": 65,
    "retirementAge": 65,
    "years": 2,
    "lifeExpectancy": 90,
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "desiredAnnualSpend": {"currency": "USD", "amount": "6300.00"},
    "cash": {
      "initialValue": {"currency": "USD", "amount": "16000.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    }
  }
}
JSON

./planfi --db "$work/household.sqlite" ops compare-retirement-spending <<'JSON'
{
  "scenario": "all-cash",
  "months": 24,
  "cashFloor": {"currency": "USD", "amount": "4000.00"},
  "annualSpending": [
    {"currency": "USD", "amount": "5700.00"},
    {"currency": "USD", "amount": "6000.00"},
    {"currency": "USD", "amount": "6000.12"}
  ],
  "observedBaseline": {
    "firstMonth": "2026-01",
    "lastMonth": "2026-02",
    "destinations": ["checking"],
    "categories": ["groceries"]
  }
}
JSON

./planfi --db "$work/household.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "late-payout",
  "plan": {
    "age": 65,
    "retirementAge": 65,
    "years": 2,
    "lifeExpectancy": 90,
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "desiredAnnualSpend": {"currency": "USD", "amount": "6300.00"},
    "cash": {
      "initialValue": {"currency": "USD", "amount": "15000.00"},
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
          "id": "work",
          "ownerId": "Robin",
          "employer": "Example Co",
          "kind": "401k",
          "birthDate": "1961-01-01",
          "employment": "former",
          "openingBalance": {"currency": "USD", "amount": "1000.00"},
          "annualReturn": 0,
          "designatedRoth": {"openingBalance": {"currency": "USD", "amount": "1000.00"}, "firstContributionYear": 2016},
          "events": [{"year": 2027, "month": 12, "rothWithdrawal": {"currency": "USD", "amount": "1000.00"}}]
        }
      ]
    }
  }
}
JSON

./planfi --db "$work/household.sqlite" ops compare-retirement-spending <<'JSON'
{
  "scenario": "late-payout",
  "months": 24,
  "cashFloor": {"currency": "USD", "amount": "4000.00"},
  "annualSpending": [
    {"currency": "USD", "amount": "5700.00"},
    {"currency": "USD", "amount": "6000.00"},
    {"currency": "USD", "amount": "6000.12"}
  ],
  "observedBaseline": {
    "firstMonth": "2026-01",
    "lastMonth": "2026-02",
    "destinations": ["checking"],
    "categories": ["groceries"]
  }
}
JSON
```
