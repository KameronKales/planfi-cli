# Linked budget expenses

Building dues 2026-02-01 100.00
Building dues 2026-03-01 100.00
Building dues 2026-04-01 100.00
April cash: $11,700 before the edit, $11,550 after it, $12,000 in the balance-only plan.

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory. When one request needs a value returned by an earlier command, the `jq -c` lines copy that JSON field. You can also copy the indicated field from the saved response into the next request by hand. Commands marked as expected rejections exercise an invalid or stale request.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops set-opening-cash <<'JSON'
{"date": "2026-01-01", "amount": {"currency": "USD", "amount": "12000.00"}}
JSON

./planfi --db "$work/household.sqlite" ops save-entry > "$work/save-entry.json" <<'JSON'
{
  "entry": {
    "id": "dues",
    "name": "Building dues",
    "kind": "expense",
    "frequency": "monthly",
    "startDate": "2026-02-01",
    "amount": {"currency": "USD", "amount": "100.00"}
  }
}
JSON
revision_2=$(jq -c .revision "$work/save-entry.json")

./planfi --db "$work/household.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "balance-only",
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
    }
  }
}
JSON

./planfi --db "$work/household.sqlite" ops use-budget-cash <<'JSON'
{"scenario": "balance-only", "revision": 1, "action": "link", "month": "2026-01"}
JSON

./planfi --db "$work/household.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "with-dues",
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
    "budgetExpenseLinks": {
      "firstMonth": "2026-02",
      "entries": [{"entryId": "dues", "fromDate": "2026-02-01", "throughDate": "2026-04-30"}]
    }
  }
}
JSON

./planfi --db "$work/household.sqlite" ops use-budget-cash <<'JSON'
{"scenario": "with-dues", "revision": 1, "action": "link", "month": "2026-01"}
JSON

./planfi --db "$work/household.sqlite" ops forecast-with-accounts > "$work/forecast-with-accounts.json" <<'JSON'
{"scenario": "with-dues", "months": 3}
JSON
sourceVersion_7=$(jq -c .sourceVersion "$work/forecast-with-accounts.json")

./planfi --db "$work/household.sqlite" ops saved-forecast-receipt > "$work/saved-forecast-receipt.json" <<JSON
{"scenario": "with-dues", "months": 3, "expectedSourceVersion": ${sourceVersion_7}}
JSON

./planfi --db "$work/household.sqlite" ops save-entry <<JSON
{
  "entry": {
    "id": "dues",
    "name": "Building dues",
    "kind": "expense",
    "frequency": "monthly",
    "startDate": "2026-02-01",
    "amount": {"currency": "USD", "amount": "150.00"}
  },
  "revision": ${revision_2}
}
JSON

# PlanFi should reject this request.
if ./planfi --db "$work/household.sqlite" ops saved-forecast-receipt <<JSON
{"scenario": "with-dues", "months": 3, "expectedSourceVersion": ${sourceVersion_7}}
JSON
then
  echo "Expected PlanFi to reject the request" >&2
  exit 1
fi

./planfi --db "$work/household.sqlite" ops saved-forecast <<'JSON'
{"scenario": "with-dues", "months": 3}
JSON

./planfi --db "$work/household.sqlite" ops saved-forecast <<'JSON'
{"scenario": "balance-only", "months": 3}
JSON

./planfi --db "$work/household.sqlite" ops replay-forecast < "$work/saved-forecast-receipt.json"
```
