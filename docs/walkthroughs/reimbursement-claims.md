# Reimbursement claims

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory. When one request needs a value returned by an earlier command, the `jq -c` lines copy that JSON field. You can also copy the indicated field from the saved response into the next request by hand. Each SQLite file is a separate synthetic household. Commands marked as expected rejections exercise an invalid or stale request.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops set-opening-cash <<'JSON'
{"date": "2026-01-01", "amount": {"currency": "USD", "amount": "1000.00"}}
JSON

./planfi --db "$work/household.sqlite" ops import-bank-statement <<'JSON'
{
  "bankId": "demo-bank",
  "accountId": "100",
  "destination": "checking",
  "csvMapping": {
    "dateFormat": "YYYY-MM-DD",
    "currency": "USD",
    "dateColumn": "Date",
    "payeeColumn": "Payee",
    "amountColumn": "Amount",
    "referenceColumn": "ID"
  },
  "statement": "Date,Payee,Amount,ID\n2026-01-30,Trip,-300,T1\n2026-02-14,Employer,150,P1\n",
  "allocations": {
    "T1": [
      {"category": "family", "amount": {"currency": "USD", "amount": "60.00"}},
      {"category": "work", "amount": {"currency": "USD", "amount": "240.00"}}
    ],
    "P1": [{"category": "work", "amount": {"currency": "USD", "amount": "150.00"}}]
  }
}
JSON

./planfi --db "$work/household.sqlite" ops save-reimbursement-claim <<'JSON'
{
  "claim": {
    "id": "trip",
    "payer": "Example Employer",
    "expense": {"destination": "checking", "fitId": "T1"},
    "claimedAmount": {"currency": "USD", "amount": "240.00"},
    "repayments": [
      {
        "posting": {"destination": "checking", "fitId": "P1"},
        "amount": {"currency": "USD", "amount": "150.00"}
      }
    ]
  },
  "revision": 0
}
JSON

./planfi --db "$work/household.sqlite" ops save-reimbursement-claim <<'JSON'
{
  "claim": {
    "id": "trip",
    "payer": "Example Employer",
    "expense": {"destination": "checking", "fitId": "T1"},
    "claimedAmount": {"currency": "USD", "amount": "240.00"},
    "repayments": [
      {
        "posting": {"destination": "checking", "fitId": "P1"},
        "amount": {"currency": "USD", "amount": "150.00"}
      }
    ]
  },
  "revision": 0
}
JSON

./planfi --db "$work/household.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "travel",
  "plan": {
    "age": 42,
    "retirementAge": 65,
    "years": 1,
    "lifeExpectancy": 95,
    "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0,
      "monthlyContribution": {"currency": "USD", "amount": "0.00"}
    },
    "cash": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0,
      "monthlyContribution": {"currency": "USD", "amount": "0.00"}
    }
  }
}
JSON

./planfi --db "$work/household.sqlite" ops use-budget-cash <<'JSON'
{"scenario": "travel", "action": "link", "month": "2026-02", "revision": 1}
JSON

./planfi --db "$work/household.sqlite" ops reimbursement-claims <<'JSON'
{"date": "2026-01-31", "payer": "Example Employer"}
JSON

./planfi --db "$work/household.sqlite" ops reimbursement-claims <<'JSON'
{"date": "2026-02-28", "payer": "Example Employer"}
JSON

./planfi --db "$work/household.sqlite" ops forecast-with-accounts > "$work/forecast-with-accounts.json" <<'JSON'
{"scenario": "travel", "months": 2, "reimbursementClaims": {"date": "2026-02-28", "claimIds": ["trip"]}}
JSON
sourceVersion_9=$(jq -c .sourceVersion "$work/forecast-with-accounts.json")

./planfi --db "$work/household.sqlite" ops saved-forecast-receipt > "$work/saved-forecast-receipt.json" <<JSON
{
  "scenario": "travel",
  "months": 2,
  "reimbursementClaims": {"date": "2026-02-28", "claimIds": ["trip"]},
  "expectedSourceVersion": ${sourceVersion_9}
}
JSON

./planfi --db "$work/household.sqlite" ops import-bank-statement <<'JSON'
{
  "bankId": "demo-bank",
  "accountId": "100",
  "destination": "checking",
  "csvMapping": {
    "dateFormat": "YYYY-MM-DD",
    "currency": "USD",
    "dateColumn": "Date",
    "payeeColumn": "Payee",
    "amountColumn": "Amount",
    "referenceColumn": "ID"
  },
  "statement": "Date,Payee,Amount,ID\n2026-02-26,Employer,90,P2\n",
  "allocations": {"P2": [{"category": "work", "amount": {"currency": "USD", "amount": "90.00"}}]}
}
JSON

./planfi --db "$work/household.sqlite" ops save-reimbursement-claim <<'JSON'
{
  "revision": 1,
  "claim": {
    "id": "trip",
    "payer": "Example Employer",
    "expense": {"destination": "checking", "fitId": "T1"},
    "claimedAmount": {"currency": "USD", "amount": "240.00"},
    "repayments": [
      {
        "posting": {"destination": "checking", "fitId": "P1"},
        "amount": {"currency": "USD", "amount": "150.00"}
      },
      {
        "posting": {"destination": "checking", "fitId": "P2"},
        "amount": {"currency": "USD", "amount": "90.00"}
      }
    ]
  }
}
JSON

./planfi --db "$work/household.sqlite" ops reimbursement-claims <<'JSON'
{"date": "2026-02-28", "payer": "Example Employer"}
JSON

./planfi --db "$work/household.sqlite" ops forecast-with-accounts <<'JSON'
{"scenario": "travel", "months": 2, "reimbursementClaims": {"date": "2026-02-28", "claimIds": ["trip"]}}
JSON

# PlanFi should reject this request.
if ./planfi --db "$work/household.sqlite" ops saved-forecast-receipt <<JSON
{
  "scenario": "travel",
  "months": 2,
  "reimbursementClaims": {"date": "2026-02-28", "claimIds": ["trip"]},
  "expectedSourceVersion": ${sourceVersion_9}
}
JSON
then
  echo "Expected PlanFi to reject the request" >&2
  exit 1
fi

./planfi --db "$work/household.sqlite" ops replay-forecast < "$work/saved-forecast-receipt.json"

# Start comparison 1 in a separate sample database.
./planfi --db "$work/comparison-1.sqlite" ops set-opening-cash <<'JSON'
{"date": "2026-01-01", "amount": {"currency": "USD", "amount": "1000.00"}}
JSON

./planfi --db "$work/comparison-1.sqlite" ops import-bank-statement <<'JSON'
{
  "bankId": "demo-bank",
  "accountId": "100",
  "destination": "checking",
  "csvMapping": {
    "dateFormat": "YYYY-MM-DD",
    "currency": "USD",
    "dateColumn": "Date",
    "payeeColumn": "Payee",
    "amountColumn": "Amount",
    "referenceColumn": "ID"
  },
  "statement": "Date,Payee,Amount,ID\n2026-01-30,Trip,-300,T1\n2026-02-14,Employer,150,P1\n",
  "allocations": {
    "T1": [
      {"category": "family", "amount": {"currency": "USD", "amount": "60.00"}},
      {"category": "work", "amount": {"currency": "USD", "amount": "240.00"}}
    ],
    "P1": [{"category": "work", "amount": {"currency": "USD", "amount": "150.00"}}]
  }
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops save-reimbursement-claim <<'JSON'
{
  "claim": {
    "id": "trip",
    "payer": "Example Employer",
    "expense": {"destination": "checking", "fitId": "T1"},
    "claimedAmount": {"currency": "USD", "amount": "240.00"},
    "repayments": [
      {
        "posting": {"destination": "checking", "fitId": "P1"},
        "amount": {"currency": "USD", "amount": "150.00"}
      }
    ]
  },
  "revision": 0
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops save-reimbursement-claim <<'JSON'
{
  "claim": {
    "id": "trip",
    "payer": "Example Employer",
    "expense": {"destination": "checking", "fitId": "T1"},
    "claimedAmount": {"currency": "USD", "amount": "240.00"},
    "repayments": [
      {
        "posting": {"destination": "checking", "fitId": "P1"},
        "amount": {"currency": "USD", "amount": "150.00"}
      }
    ]
  },
  "revision": 0
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "travel",
  "plan": {
    "age": 42,
    "retirementAge": 65,
    "years": 1,
    "lifeExpectancy": 95,
    "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0,
      "monthlyContribution": {"currency": "USD", "amount": "0.00"}
    },
    "cash": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0,
      "monthlyContribution": {"currency": "USD", "amount": "0.00"}
    }
  }
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops use-budget-cash <<'JSON'
{"scenario": "travel", "action": "link", "month": "2026-02", "revision": 1}
JSON

./planfi --db "$work/comparison-1.sqlite" ops reimbursement-claims <<'JSON'
{"date": "2026-01-31", "payer": "Example Employer"}
JSON

./planfi --db "$work/comparison-1.sqlite" ops reimbursement-claims <<'JSON'
{"date": "2026-02-28", "payer": "Example Employer"}
JSON

./planfi --db "$work/comparison-1.sqlite" ops forecast-with-accounts > "$work/forecast-with-accounts-3.json" <<'JSON'
{"scenario": "travel", "months": 2, "reimbursementClaims": {"date": "2026-02-28", "claimIds": ["trip"]}}
JSON
sourceVersion_25=$(jq -c .sourceVersion "$work/forecast-with-accounts-3.json")

./planfi --db "$work/comparison-1.sqlite" ops saved-forecast-receipt > "$work/saved-forecast-receipt-3.json" <<JSON
{
  "scenario": "travel",
  "months": 2,
  "reimbursementClaims": {"date": "2026-02-28", "claimIds": ["trip"]},
  "expectedSourceVersion": ${sourceVersion_25}
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops save-reimbursement-claim <<'JSON'
{
  "revision": 1,
  "claim": {
    "id": "trip",
    "payer": "Example Employer",
    "expense": {"destination": "checking", "fitId": "T1"},
    "claimedAmount": {"currency": "USD", "amount": "240.00"},
    "repayments": [
      {
        "posting": {"destination": "checking", "fitId": "P1"},
        "amount": {"currency": "USD", "amount": "150.00"}
      }
    ],
    "writeOffs": [{"id": "denial", "date": "2026-02-26", "amount": {"currency": "USD", "amount": "90.00"}}]
  }
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops reimbursement-claims <<'JSON'
{"date": "2026-02-28", "payer": "Example Employer"}
JSON

./planfi --db "$work/comparison-1.sqlite" ops forecast-with-accounts <<'JSON'
{"scenario": "travel", "months": 2, "reimbursementClaims": {"date": "2026-02-28", "claimIds": ["trip"]}}
JSON

# PlanFi should reject this request.
if ./planfi --db "$work/comparison-1.sqlite" ops saved-forecast-receipt <<JSON
{
  "scenario": "travel",
  "months": 2,
  "reimbursementClaims": {"date": "2026-02-28", "claimIds": ["trip"]},
  "expectedSourceVersion": ${sourceVersion_25}
}
JSON
then
  echo "Expected PlanFi to reject the request" >&2
  exit 1
fi

./planfi --db "$work/comparison-1.sqlite" ops replay-forecast < "$work/saved-forecast-receipt-3.json"
```
