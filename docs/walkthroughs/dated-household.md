# Project cash and brokerage at the same close

January cash and February brokerage: invalid input: account "broker" closes on 2024-02-29; Budget projected cash (2024-01) is dated 2024-01-31. Select a statement at the same close (2024-01-31) or change the Budget selection
February close: $500.00 in checking + $500.00 in brokerage = $1,000.00
After both edits: $1,500.00 live. Replayed all 13 original rows, opening at $1,300.00.

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory. When one request needs a value returned by an earlier command, the `jq -c` lines copy that JSON field. You can also copy the indicated field from the saved response into the next request by hand. Commands marked as expected rejections exercise an invalid or stale request.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops example

./planfi --db "$work/household.sqlite" ops set-opening-cash > "$work/set-opening-cash.json" <<'JSON'
{"date": "2024-01-01", "amount": {"currency": "USD", "amount": "1000.00"}}
JSON
revision_2=$(jq -c .revision "$work/set-opening-cash.json")

./planfi --db "$work/household.sqlite" ops import-bank-statement <<'JSON'
{
  "bankId": "111111111",
  "accountId": "FICT-1001",
  "destination": "checking",
  "statement": "<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS>\n<CURDEF>USD</CURDEF><BANKACCTFROM><BANKID>111111111</BANKID><ACCTID>FICT-1001</ACCTID>\n<ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTFROM><BANKTRANLIST><DTSTART>20240201</DTSTART>\n<DTEND>20240229</DTEND><STMTTRN><TRNTYPE>DEBIT</TRNTYPE><DTPOSTED>20240202</DTPOSTED>\n<TRNAMT>-500.00</TRNAMT><FITID>FUND-01</FITID><NAME>Brokerage funding</NAME></STMTTRN>\n</BANKTRANLIST><LEDGERBAL><BALAMT>500.00</BALAMT><DTASOF>20240229</DTASOF></LEDGERBAL>\n</STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>"
}
JSON

./planfi --db "$work/household.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "finch",
  "plan": {
    "age": 40,
    "retirementAge": 65,
    "years": 30,
    "lifeExpectancy": 90,
    "desiredAnnualSpend": {"currency": "USD", "amount": "36000.00"},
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
    }
  }
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "broker",
    "name": "Brokerage",
    "institution": "Example",
    "owners": ["Finch"],
    "kind": "brokerage",
    "asOf": "2024-02-29",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "500.00"}}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops use-budget-cash <<'JSON'
{"scenario": "finch", "revision": 1, "action": "link", "month": "2024-01"}
JSON

# PlanFi should reject this request.
if ./planfi --db "$work/household.sqlite" ops forecast-with-accounts <<'JSON'
{"scenario": "finch", "accountIds": ["broker"], "months": 12}
JSON
then
  echo "Expected PlanFi to reject the request" >&2
  exit 1
fi

./planfi --db "$work/household.sqlite" ops use-budget-cash <<'JSON'
{"scenario": "finch", "revision": 2, "action": "link", "month": "2024-02"}
JSON

./planfi --db "$work/household.sqlite" ops forecast-with-accounts <<'JSON'
{"scenario": "finch", "accountIds": ["broker"], "months": 12}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "broker",
    "name": "Brokerage",
    "institution": "Example",
    "owners": ["Finch"],
    "kind": "brokerage",
    "asOf": "2024-02-29",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "800.00"}}
  },
  "revision": 1
}
JSON

./planfi --db "$work/household.sqlite" ops saved-forecast-receipt > "$work/saved-forecast-receipt.json" <<'JSON'
{"scenario": "finch", "accountIds": ["broker"], "months": 12, "expectedRevisions": {"broker": 2}}
JSON

./planfi --db "$work/household.sqlite" ops set-opening-cash <<JSON
{
  "date": "2024-01-01",
  "amount": {"currency": "USD", "amount": "1100.00"},
  "revision": ${revision_2}
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "broker",
    "name": "Brokerage",
    "institution": "Example",
    "owners": ["Finch"],
    "kind": "brokerage",
    "asOf": "2024-02-29",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "900.00"}}
  },
  "revision": 2
}
JSON

./planfi --db "$work/household.sqlite" ops forecast-with-accounts <<'JSON'
{"scenario": "finch", "accountIds": ["broker"], "months": 12}
JSON

./planfi ops replay-forecast < "$work/saved-forecast-receipt.json"
```
