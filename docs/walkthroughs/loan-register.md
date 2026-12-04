# Loan register

Paid $110 including $10 interest. Cash $1890.00, debt $900.00, net assets $990.00.
Paid $160 including $10 interest. Cash $1840.00, debt $850.00, net assets $990.00.

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory. When one request needs a value returned by an earlier command, the `jq -c` lines copy that JSON field. You can also copy the indicated field from the saved response into the next request by hand. Each SQLite file is a separate synthetic household.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops set-opening-cash <<'JSON'
{"date": "2026-01-01", "amount": {"currency": "USD", "amount": "2000.00"}}
JSON

./planfi --db "$work/household.sqlite" ops save-lender-loan <<'JSON'
{"id": "term", "date": "2026-01-01", "principal": {"currency": "USD", "amount": "1000.00"}}
JSON

./planfi --db "$work/household.sqlite" ops save-entry <<'JSON'
{
  "entry": {
    "id": "installment",
    "name": "Lender installment",
    "kind": "expense",
    "amount": {"currency": "USD", "amount": "110.00"},
    "frequency": "monthly",
    "startDate": "2026-01-31"
  }
}
JSON

./planfi --db "$work/household.sqlite" ops import-bank-statement <<'JSON'
{
  "bankId": "100",
  "accountId": "demo",
  "destination": "checking",
  "statement": "<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD</CURDEF>\n<BANKACCTFROM><BANKID>100</BANKID><ACCTID>demo</ACCTID><ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTFROM>\n<BANKTRANLIST><STMTTRN><TRNTYPE>DEBIT</TRNTYPE><DTPOSTED>20260131</DTPOSTED>\n<TRNAMT>-110.00</TRNAMT><FITID>JAN</FITID><NAME>Lender installment</NAME>\n</STMTTRN></BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>",
  "allocations": {
    "JAN": [
      {"category": "principal", "amount": {"currency": "USD", "amount": "100.00"}},
      {"category": "interest", "amount": {"currency": "USD", "amount": "10.00"}}
    ]
  }
}
JSON

./planfi --db "$work/household.sqlite" ops category-spending > "$work/category-spending.json" <<'JSON'
{"month": "2026-01"}
JSON
postings_0_revision_5=$(jq -c '.postings[0].revision' "$work/category-spending.json")

./planfi --db "$work/household.sqlite" ops record-loan-payment <<JSON
{
  "fitId": "JAN",
  "revision": ${postings_0_revision_5},
  "destination": "checking",
  "loanId": "term",
  "principal": {"currency": "USD", "amount": "100.00"},
  "interest": {"currency": "USD", "amount": "10.00"}
}
JSON

./planfi --db "$work/household.sqlite" ops record-loan-payment <<JSON
{
  "fitId": "JAN",
  "revision": ${postings_0_revision_5},
  "destination": "checking",
  "loanId": "term",
  "principal": {"currency": "USD", "amount": "100.00"},
  "interest": {"currency": "USD", "amount": "10.00"}
}
JSON

./planfi --db "$work/household.sqlite" ops import-bank-statement <<'JSON'
{
  "bankId": "100",
  "accountId": "demo",
  "destination": "checking",
  "statement": "<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD</CURDEF>\n<BANKACCTFROM><BANKID>100</BANKID><ACCTID>demo</ACCTID><ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTFROM>\n<BANKTRANLIST><STMTTRN><TRNTYPE>DEBIT</TRNTYPE><DTPOSTED>20260131</DTPOSTED>\n<TRNAMT>-110.00</TRNAMT><FITID>JAN</FITID><NAME>Lender installment</NAME>\n</STMTTRN></BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>",
  "allocations": {
    "JAN": [
      {"category": "principal", "amount": {"currency": "USD", "amount": "100.00"}},
      {"category": "interest", "amount": {"currency": "USD", "amount": "10.00"}}
    ]
  }
}
JSON

./planfi --db "$work/household.sqlite" ops category-spending <<'JSON'
{"month": "2026-01"}
JSON

./planfi --db "$work/household.sqlite" ops loan-register <<'JSON'
{"loanId": "term", "date": "2026-01-31"}
JSON

./planfi --db "$work/household.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "home",
  "plan": {
    "age": 65,
    "retirementAge": 65,
    "lifeExpectancy": 90,
    "years": 2,
    "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "cash": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "debts": [
      {
        "name": "term",
        "balance": {"currency": "USD", "amount": "1000.00"},
        "rate": 0,
        "minPayment": {"currency": "USD", "amount": "10.00"}
      }
    ]
  }
}
JSON

./planfi --db "$work/household.sqlite" ops use-budget-cash <<'JSON'
{"scenario": "home", "revision": 1, "action": "link", "month": "2026-01"}
JSON

./planfi --db "$work/household.sqlite" ops forecast-with-accounts > "$work/forecast-with-accounts.json" <<'JSON'
{"scenario": "home", "months": 1, "loanLiabilities": [{"loanId": "term", "date": "2026-01-31"}]}
JSON
sourceVersion_13=$(jq -c .sourceVersion "$work/forecast-with-accounts.json")

./planfi --db "$work/household.sqlite" ops saved-forecast-receipt > "$work/saved-forecast-receipt.json" <<JSON
{
  "scenario": "home",
  "months": 1,
  "loanLiabilities": [{"loanId": "term", "date": "2026-01-31"}],
  "expectedSourceVersion": ${sourceVersion_13}
}
JSON

./planfi --db "$work/household.sqlite" ops replay-forecast < "$work/saved-forecast-receipt.json"

# Start comparison 1 in a separate sample database.
./planfi --db "$work/comparison-1.sqlite" ops set-opening-cash <<'JSON'
{"date": "2026-01-01", "amount": {"currency": "USD", "amount": "2000.00"}}
JSON

./planfi --db "$work/comparison-1.sqlite" ops save-lender-loan <<'JSON'
{"id": "term", "date": "2026-01-01", "principal": {"currency": "USD", "amount": "1000.00"}}
JSON

./planfi --db "$work/comparison-1.sqlite" ops save-entry <<'JSON'
{
  "entry": {
    "id": "installment",
    "name": "Lender installment",
    "kind": "expense",
    "amount": {"currency": "USD", "amount": "160.00"},
    "frequency": "monthly",
    "startDate": "2026-01-31"
  }
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops import-bank-statement <<'JSON'
{
  "bankId": "100",
  "accountId": "demo",
  "destination": "checking",
  "statement": "<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD</CURDEF>\n<BANKACCTFROM><BANKID>100</BANKID><ACCTID>demo</ACCTID><ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTFROM>\n<BANKTRANLIST><STMTTRN><TRNTYPE>DEBIT</TRNTYPE><DTPOSTED>20260131</DTPOSTED>\n<TRNAMT>-160.00</TRNAMT><FITID>JAN</FITID><NAME>Lender installment</NAME>\n</STMTTRN></BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>",
  "allocations": {
    "JAN": [
      {"category": "principal", "amount": {"currency": "USD", "amount": "150.00"}},
      {"category": "interest", "amount": {"currency": "USD", "amount": "10.00"}}
    ]
  }
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops category-spending > "$work/category-spending-3.json" <<'JSON'
{"month": "2026-01"}
JSON
postings_0_revision_20=$(jq -c '.postings[0].revision' "$work/category-spending-3.json")

./planfi --db "$work/comparison-1.sqlite" ops record-loan-payment <<JSON
{
  "fitId": "JAN",
  "revision": ${postings_0_revision_20},
  "destination": "checking",
  "loanId": "term",
  "principal": {"currency": "USD", "amount": "150.00"},
  "interest": {"currency": "USD", "amount": "10.00"}
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops record-loan-payment <<JSON
{
  "fitId": "JAN",
  "revision": ${postings_0_revision_20},
  "destination": "checking",
  "loanId": "term",
  "principal": {"currency": "USD", "amount": "150.00"},
  "interest": {"currency": "USD", "amount": "10.00"}
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops import-bank-statement <<'JSON'
{
  "bankId": "100",
  "accountId": "demo",
  "destination": "checking",
  "statement": "<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD</CURDEF>\n<BANKACCTFROM><BANKID>100</BANKID><ACCTID>demo</ACCTID><ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTFROM>\n<BANKTRANLIST><STMTTRN><TRNTYPE>DEBIT</TRNTYPE><DTPOSTED>20260131</DTPOSTED>\n<TRNAMT>-160.00</TRNAMT><FITID>JAN</FITID><NAME>Lender installment</NAME>\n</STMTTRN></BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>",
  "allocations": {
    "JAN": [
      {"category": "principal", "amount": {"currency": "USD", "amount": "150.00"}},
      {"category": "interest", "amount": {"currency": "USD", "amount": "10.00"}}
    ]
  }
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops category-spending <<'JSON'
{"month": "2026-01"}
JSON

./planfi --db "$work/comparison-1.sqlite" ops loan-register <<'JSON'
{"loanId": "term", "date": "2026-01-31"}
JSON

./planfi --db "$work/comparison-1.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "home",
  "plan": {
    "age": 65,
    "retirementAge": 65,
    "lifeExpectancy": 90,
    "years": 2,
    "desiredAnnualSpend": {"currency": "USD", "amount": "0.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "cash": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "debts": [
      {
        "name": "term",
        "balance": {"currency": "USD", "amount": "1000.00"},
        "rate": 0,
        "minPayment": {"currency": "USD", "amount": "10.00"}
      }
    ]
  }
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops use-budget-cash <<'JSON'
{"scenario": "home", "revision": 1, "action": "link", "month": "2026-01"}
JSON

./planfi --db "$work/comparison-1.sqlite" ops forecast-with-accounts > "$work/forecast-with-accounts-2.json" <<'JSON'
{"scenario": "home", "months": 1, "loanLiabilities": [{"loanId": "term", "date": "2026-01-31"}]}
JSON
sourceVersion_28=$(jq -c .sourceVersion "$work/forecast-with-accounts-2.json")

./planfi --db "$work/comparison-1.sqlite" ops saved-forecast-receipt > "$work/saved-forecast-receipt-2.json" <<JSON
{
  "scenario": "home",
  "months": 1,
  "loanLiabilities": [{"loanId": "term", "date": "2026-01-31"}],
  "expectedSourceVersion": ${sourceVersion_28}
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops replay-forecast < "$work/saved-forecast-receipt-2.json"
```
