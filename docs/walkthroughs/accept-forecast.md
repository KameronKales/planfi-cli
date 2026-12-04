# Accept a reviewed forecast

record changed or already exists; read its current revision and retry: effective Budget cash differs from the reviewed forecast. Refresh the forecast and review its sourceVersion before accepting it
Accepted $2,000.50. After the $40 expense change, accepted $1,960.50 and replayed all three original rows.

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory. When one request needs a value returned by an earlier command, the `jq -c` lines copy that JSON field. You can also copy the indicated field from the saved response into the next request by hand. Commands marked as expected rejections exercise an invalid or stale request.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops example

./planfi --db "$work/household.sqlite" ops set-opening-cash <<'JSON'
{"date": "2026-11-01", "amount": {"currency": "USD", "amount": "1475.00"}}
JSON

./planfi --db "$work/household.sqlite" ops save-entry > "$work/save-entry.json" <<'JSON'
{
  "entry": {
    "id": "transit",
    "name": "Transit passes",
    "kind": "expense",
    "frequency": "monthly",
    "startDate": "2026-11-04",
    "amount": {"currency": "USD", "amount": "125.50"}
  }
}
JSON
revision_3=$(jq -c .revision "$work/save-entry.json")

./planfi --db "$work/household.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "river",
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

./planfi --db "$work/household.sqlite" ops use-budget-cash <<'JSON'
{"scenario": "river", "revision": 1, "action": "link", "month": "2026-11"}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "robin",
    "name": "Robin brokerage",
    "institution": "Example",
    "kind": "brokerage",
    "owners": ["Robin"],
    "asOf": "2026-11-30",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "251.25"}}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops save-investment-account <<'JSON'
{
  "account": {
    "id": "wren",
    "name": "Wren brokerage",
    "institution": "Example",
    "kind": "brokerage",
    "owners": ["Wren"],
    "asOf": "2026-11-30",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "399.75"}}
  }
}
JSON

./planfi --db "$work/household.sqlite" ops forecast-with-accounts > "$work/forecast-with-accounts.json" <<'JSON'
{"scenario": "river", "accountIds": ["robin", "wren"], "months": 2}
JSON
sourceVersion_8=$(jq -c .sourceVersion "$work/forecast-with-accounts.json")

./planfi --db "$work/household.sqlite" ops saved-forecast-receipt > "$work/saved-forecast-receipt.json" <<JSON
{
  "scenario": "river",
  "accountIds": ["robin", "wren"],
  "months": 2,
  "expectedSourceVersion": ${sourceVersion_8}
}
JSON

./planfi --db "$work/household.sqlite" ops save-entry <<JSON
{
  "entry": {
    "id": "transit",
    "name": "Transit passes",
    "kind": "expense",
    "frequency": "monthly",
    "startDate": "2026-11-04",
    "amount": {"currency": "USD", "amount": "165.50"}
  },
  "revision": ${revision_3}
}
JSON

# PlanFi should reject this request.
if ./planfi --db "$work/household.sqlite" ops saved-forecast-receipt <<JSON
{
  "scenario": "river",
  "accountIds": ["robin", "wren"],
  "months": 2,
  "expectedSourceVersion": ${sourceVersion_8}
}
JSON
then
  echo "Expected PlanFi to reject the request" >&2
  exit 1
fi

./planfi --db "$work/household.sqlite" ops forecast-with-accounts > "$work/forecast-with-accounts-2.json" <<'JSON'
{"scenario": "river", "accountIds": ["robin", "wren"], "months": 2}
JSON
sourceVersion_12=$(jq -c .sourceVersion "$work/forecast-with-accounts-2.json")

./planfi --db "$work/household.sqlite" ops saved-forecast-receipt <<JSON
{
  "scenario": "river",
  "accountIds": ["robin", "wren"],
  "months": 2,
  "expectedSourceVersion": ${sourceVersion_12}
}
JSON

./planfi --db "$work/household.sqlite" ops replay-forecast < "$work/saved-forecast-receipt.json"
```
