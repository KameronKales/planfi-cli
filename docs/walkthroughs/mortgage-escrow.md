# Mortgage escrow

Checking $1860.00, debt $900, interest $10, escrow $30. After $25 property tax: escrow $5, net assets $965.
Checking $1845.00, debt $900, interest $10, escrow $45. After $25 property tax: escrow $20, net assets $965.

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory. When one request needs a value returned by an earlier command, the `jq -c` lines copy that JSON field. You can also copy the indicated field from the saved response into the next request by hand. Each SQLite file is a separate synthetic household.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops set-opening-cash <<'JSON'
{"date": "2026-01-01", "amount": {"currency": "USD", "amount": "2000.00"}}
JSON

./planfi --db "$work/household.sqlite" ops save-lender-loan <<'JSON'
{"id": "mortgage", "date": "2026-01-01", "principal": {"currency": "USD", "amount": "1000.00"}}
JSON

./planfi --db "$work/household.sqlite" ops import-bank-statement <<'JSON'
{
  "bankId": "100",
  "accountId": "demo",
  "destination": "checking",
  "statement": "<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD</CURDEF>\n<BANKACCTFROM><BANKID>100</BANKID><ACCTID>demo</ACCTID><ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTFROM>\n<BANKTRANLIST><STMTTRN><TRNTYPE>PAYMENT</TRNTYPE><DTPOSTED>20260131</DTPOSTED>\n<TRNAMT>-140.00</TRNAMT><FITID>JAN</FITID><NAME>Mortgage servicer</NAME>\n</STMTTRN></BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>"
}
JSON

./planfi --db "$work/household.sqlite" ops category-spending > "$work/category-spending.json" <<'JSON'
{"month": "2026-01"}
JSON
postings_0_revision_4=$(jq -c '.postings[0].revision' "$work/category-spending.json")

./planfi --db "$work/household.sqlite" ops record-loan-payment <<JSON
{
  "loanId": "mortgage",
  "destination": "checking",
  "fitId": "JAN",
  "revision": ${postings_0_revision_4},
  "principal": {"currency": "USD", "amount": "100.00"},
  "interest": {"currency": "USD", "amount": "10.00"},
  "escrow": {"currency": "USD", "amount": "30.00"}
}
JSON

./planfi --db "$work/household.sqlite" ops record-loan-payment <<JSON
{
  "loanId": "mortgage",
  "destination": "checking",
  "fitId": "JAN",
  "revision": ${postings_0_revision_4},
  "principal": {"currency": "USD", "amount": "100.00"},
  "interest": {"currency": "USD", "amount": "10.00"},
  "escrow": {"currency": "USD", "amount": "30.00"}
}
JSON

./planfi --db "$work/household.sqlite" ops import-bank-statement <<'JSON'
{
  "bankId": "100",
  "accountId": "demo",
  "destination": "checking",
  "statement": "<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD</CURDEF>\n<BANKACCTFROM><BANKID>100</BANKID><ACCTID>demo</ACCTID><ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTFROM>\n<BANKTRANLIST><STMTTRN><TRNTYPE>PAYMENT</TRNTYPE><DTPOSTED>20260131</DTPOSTED>\n<TRNAMT>-140.00</TRNAMT><FITID>JAN</FITID><NAME>Mortgage servicer</NAME>\n</STMTTRN></BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>"
}
JSON

./planfi --db "$work/household.sqlite" ops category-spending <<'JSON'
{"month": "2026-01"}
JSON

./planfi --db "$work/household.sqlite" ops loan-register <<'JSON'
{"loanId": "mortgage", "date": "2026-01-31"}
JSON

./planfi --db "$work/household.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "home",
  "plan": {
    "age": 65,
    "retirementAge": 65,
    "lifeExpectancy": 90,
    "years": 1,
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
        "name": "mortgage",
        "balance": {"currency": "USD", "amount": "1000.00"},
        "rate": 0,
        "minPayment": {"currency": "USD", "amount": "1.00"}
      }
    ]
  }
}
JSON

./planfi --db "$work/household.sqlite" ops use-budget-cash <<'JSON'
{"scenario": "home", "revision": 1, "action": "link", "month": "2026-01"}
JSON

./planfi --db "$work/household.sqlite" ops saved-forecast-receipt > "$work/saved-forecast-receipt.json" <<'JSON'
{"scenario": "home", "months": 1, "loanLiabilities": [{"loanId": "mortgage", "date": "2026-01-31"}]}
JSON

./planfi --db "$work/household.sqlite" ops record-escrow-disbursement <<'JSON'
{
  "loanId": "mortgage",
  "id": "county-tax",
  "date": "2026-02-15",
  "category": "property-tax",
  "amount": {"currency": "USD", "amount": "25.00"}
}
JSON

./planfi --db "$work/household.sqlite" ops record-escrow-disbursement <<'JSON'
{
  "loanId": "mortgage",
  "id": "county-tax",
  "date": "2026-02-15",
  "category": "property-tax",
  "amount": {"currency": "USD", "amount": "25.00"}
}
JSON

./planfi --db "$work/household.sqlite" ops loan-register <<'JSON'
{"loanId": "mortgage", "date": "2026-02-15"}
JSON

./planfi --db "$work/household.sqlite" ops category-spending <<'JSON'
{"month": "2026-02"}
JSON

./planfi --db "$work/household.sqlite" ops loan-register <<'JSON'
{"loanId": "mortgage", "date": "2026-01-31"}
JSON

./planfi --db "$work/household.sqlite" ops replay-forecast < "$work/saved-forecast-receipt.json"

# Start comparison 1 in a separate sample database.
./planfi --db "$work/comparison-1.sqlite" ops set-opening-cash <<'JSON'
{"date": "2026-01-01", "amount": {"currency": "USD", "amount": "2000.00"}}
JSON

./planfi --db "$work/comparison-1.sqlite" ops save-lender-loan <<'JSON'
{"id": "mortgage", "date": "2026-01-01", "principal": {"currency": "USD", "amount": "1000.00"}}
JSON

./planfi --db "$work/comparison-1.sqlite" ops import-bank-statement <<'JSON'
{
  "bankId": "100",
  "accountId": "demo",
  "destination": "checking",
  "statement": "<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD</CURDEF>\n<BANKACCTFROM><BANKID>100</BANKID><ACCTID>demo</ACCTID><ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTFROM>\n<BANKTRANLIST><STMTTRN><TRNTYPE>PAYMENT</TRNTYPE><DTPOSTED>20260131</DTPOSTED>\n<TRNAMT>-155.00</TRNAMT><FITID>JAN</FITID><NAME>Mortgage servicer</NAME>\n</STMTTRN></BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>"
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops category-spending > "$work/category-spending-4.json" <<'JSON'
{"month": "2026-01"}
JSON
postings_0_revision_22=$(jq -c '.postings[0].revision' "$work/category-spending-4.json")

./planfi --db "$work/comparison-1.sqlite" ops record-loan-payment <<JSON
{
  "loanId": "mortgage",
  "destination": "checking",
  "fitId": "JAN",
  "revision": ${postings_0_revision_22},
  "principal": {"currency": "USD", "amount": "100.00"},
  "interest": {"currency": "USD", "amount": "10.00"},
  "escrow": {"currency": "USD", "amount": "45.00"}
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops record-loan-payment <<JSON
{
  "loanId": "mortgage",
  "destination": "checking",
  "fitId": "JAN",
  "revision": ${postings_0_revision_22},
  "principal": {"currency": "USD", "amount": "100.00"},
  "interest": {"currency": "USD", "amount": "10.00"},
  "escrow": {"currency": "USD", "amount": "45.00"}
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops import-bank-statement <<'JSON'
{
  "bankId": "100",
  "accountId": "demo",
  "destination": "checking",
  "statement": "<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD</CURDEF>\n<BANKACCTFROM><BANKID>100</BANKID><ACCTID>demo</ACCTID><ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTFROM>\n<BANKTRANLIST><STMTTRN><TRNTYPE>PAYMENT</TRNTYPE><DTPOSTED>20260131</DTPOSTED>\n<TRNAMT>-155.00</TRNAMT><FITID>JAN</FITID><NAME>Mortgage servicer</NAME>\n</STMTTRN></BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>"
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops category-spending <<'JSON'
{"month": "2026-01"}
JSON

./planfi --db "$work/comparison-1.sqlite" ops loan-register <<'JSON'
{"loanId": "mortgage", "date": "2026-01-31"}
JSON

./planfi --db "$work/comparison-1.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "home",
  "plan": {
    "age": 65,
    "retirementAge": 65,
    "lifeExpectancy": 90,
    "years": 1,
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
        "name": "mortgage",
        "balance": {"currency": "USD", "amount": "1000.00"},
        "rate": 0,
        "minPayment": {"currency": "USD", "amount": "1.00"}
      }
    ]
  }
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops use-budget-cash <<'JSON'
{"scenario": "home", "revision": 1, "action": "link", "month": "2026-01"}
JSON

./planfi --db "$work/comparison-1.sqlite" ops saved-forecast-receipt > "$work/saved-forecast-receipt-2.json" <<'JSON'
{"scenario": "home", "months": 1, "loanLiabilities": [{"loanId": "mortgage", "date": "2026-01-31"}]}
JSON

./planfi --db "$work/comparison-1.sqlite" ops record-escrow-disbursement <<'JSON'
{
  "loanId": "mortgage",
  "id": "county-tax",
  "date": "2026-02-15",
  "category": "property-tax",
  "amount": {"currency": "USD", "amount": "25.00"}
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops record-escrow-disbursement <<'JSON'
{
  "loanId": "mortgage",
  "id": "county-tax",
  "date": "2026-02-15",
  "category": "property-tax",
  "amount": {"currency": "USD", "amount": "25.00"}
}
JSON

./planfi --db "$work/comparison-1.sqlite" ops loan-register <<'JSON'
{"loanId": "mortgage", "date": "2026-02-15"}
JSON

./planfi --db "$work/comparison-1.sqlite" ops category-spending <<'JSON'
{"month": "2026-02"}
JSON

./planfi --db "$work/comparison-1.sqlite" ops loan-register <<'JSON'
{"loanId": "mortgage", "date": "2026-01-31"}
JSON

./planfi --db "$work/comparison-1.sqlite" ops replay-forecast < "$work/saved-forecast-receipt-2.json"
```
