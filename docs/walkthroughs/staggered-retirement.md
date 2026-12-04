# Staggered retirement

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory.

```sh
work=$(mktemp -d)

./planfi ops example staggered-retirement

./planfi --db "$work/household.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "retire-62-65",
  "plan": {
    "age": 62,
    "retirementAge": 65,
    "years": 33,
    "lifeExpectancy": 95,
    "desiredAnnualSpend": {"currency": "USD", "amount": "72000.00"},
    "safeWithdrawalRate": 0.075,
    "inflationRate": 0,
    "earners": [
      {
        "name": "Alex",
        "age": 62,
        "retirementAge": 62,
        "annualSalary": {"currency": "USD", "amount": "0.00"},
        "annualSalaryGrowthRate": 0,
        "workStatus": "full_time",
        "healthCoverageBridge": {"monthlyPremium": {"currency": "USD", "amount": "650.00"}, "endAgeExclusive": 65}
      },
      {
        "name": "Blair",
        "age": 62,
        "retirementAge": 65,
        "annualSalary": {"currency": "USD", "amount": "70000.00"},
        "annualSalaryGrowthRate": 0,
        "workStatus": "full_time"
      }
    ],
    "spendingAllocation": {"method": "equal"},
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "825000.00"},
      "monthlyContribution": {"currency": "USD", "amount": "700.00"},
      "annualAppreciationRate": 0.035,
      "annualReturns": [-0.2]
    },
    "cash": {
      "initialValue": {"currency": "USD", "amount": "25000.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "socialSecurity": [
      {
        "name": "Alex",
        "earnerIndex": 0,
        "monthlyAmount": {"currency": "USD", "amount": "2200.00"},
        "startAge": 70
      },
      {
        "name": "Blair",
        "earnerIndex": 1,
        "monthlyAmount": {"currency": "USD", "amount": "2000.00"},
        "startAge": 70
      }
    ]
  }
}
JSON

./planfi --db "$work/household.sqlite" ops saved-forecast-summary <<'JSON'
{"scenario": "retire-62-65", "months": 396}
JSON

./planfi --db "$work/household.sqlite" ops fork-scenario <<'JSON'
{"source": "retire-62-65", "target": "retire-62-62", "revision": 1}
JSON

./planfi --db "$work/household.sqlite" ops edit-scenario <<'JSON'
{"scenario": "retire-62-62", "revision": 1, "path": "earners.1.retirementAge", "value": 62}
JSON

./planfi --db "$work/household.sqlite" ops compare-scenarios <<'JSON'
{"baseline": "retire-62-65", "alternative": "retire-62-62", "months": 396}
JSON

./planfi --db "$work/household.sqlite" ops fork-scenario <<'JSON'
{"source": "retire-62-65", "target": "retire-62-63", "revision": 1}
JSON

./planfi --db "$work/household.sqlite" ops edit-scenario <<'JSON'
{"scenario": "retire-62-63", "revision": 1, "path": "earners.1.retirementAge", "value": 63}
JSON

./planfi --db "$work/household.sqlite" ops compare-scenarios <<'JSON'
{"baseline": "retire-62-65", "alternative": "retire-62-63", "months": 396}
JSON

./planfi --db "$work/household.sqlite" ops fork-scenario <<'JSON'
{"source": "retire-62-65", "target": "retire-62-64", "revision": 1}
JSON

./planfi --db "$work/household.sqlite" ops edit-scenario <<'JSON'
{"scenario": "retire-62-64", "revision": 1, "path": "earners.1.retirementAge", "value": 64}
JSON

./planfi --db "$work/household.sqlite" ops compare-scenarios <<'JSON'
{"baseline": "retire-62-65", "alternative": "retire-62-64", "months": 396}
JSON

./planfi --db "$work/household.sqlite" ops fork-scenario <<'JSON'
{"source": "retire-62-65", "target": "retire-62-66", "revision": 1}
JSON

./planfi --db "$work/household.sqlite" ops edit-scenario <<'JSON'
{"scenario": "retire-62-66", "revision": 1, "path": "earners.1.retirementAge", "value": 66}
JSON

./planfi --db "$work/household.sqlite" ops compare-scenarios <<'JSON'
{"baseline": "retire-62-65", "alternative": "retire-62-66", "months": 396}
JSON

./planfi --db "$work/household.sqlite" ops fork-scenario <<'JSON'
{"source": "retire-62-65", "target": "retire-62-67", "revision": 1}
JSON

./planfi --db "$work/household.sqlite" ops edit-scenario <<'JSON'
{"scenario": "retire-62-67", "revision": 1, "path": "earners.1.retirementAge", "value": 67}
JSON

./planfi --db "$work/household.sqlite" ops compare-scenarios <<'JSON'
{"baseline": "retire-62-65", "alternative": "retire-62-67", "months": 396}
JSON

./planfi --db "$work/household.sqlite" ops fork-scenario <<'JSON'
{"source": "retire-62-65", "target": "steady-returns", "revision": 1}
JSON

./planfi --db "$work/household.sqlite" ops edit-scenario <<'JSON'
{"scenario": "steady-returns", "revision": 1, "path": "stocks.annualReturns", "value": []}
JSON

./planfi --db "$work/household.sqlite" ops compare-scenarios <<'JSON'
{"baseline": "retire-62-65", "alternative": "steady-returns", "months": 396}
JSON

./planfi --db "$work/household.sqlite" ops fork-scenario <<'JSON'
{"source": "retire-62-65", "target": "loss-in-year-two", "revision": 1}
JSON

./planfi --db "$work/household.sqlite" ops edit-scenario <<'JSON'
{"scenario": "loss-in-year-two", "revision": 1, "path": "stocks.annualReturns", "value": [0.035, -0.2]}
JSON

./planfi --db "$work/household.sqlite" ops compare-scenarios <<'JSON'
{"baseline": "retire-62-65", "alternative": "loss-in-year-two", "months": 396}
JSON

./planfi --db "$work/household.sqlite" ops fork-scenario <<'JSON'
{"source": "retire-62-65", "target": "no-bridge-premium", "revision": 1}
JSON

./planfi --db "$work/household.sqlite" ops edit-scenario <<'JSON'
{
  "scenario": "no-bridge-premium",
  "revision": 1,
  "path": "earners.0.healthCoverageBridge.monthlyPremium",
  "value": {"currency": "USD", "amount": "0.00"}
}
JSON

./planfi --db "$work/household.sqlite" ops compare-scenarios <<'JSON'
{"baseline": "retire-62-65", "alternative": "no-bridge-premium", "months": 396}
JSON

./planfi --db "$work/household.sqlite" ops fork-scenario <<'JSON'
{"source": "retire-62-65", "target": "claim-at-67", "revision": 1}
JSON

./planfi --db "$work/household.sqlite" ops edit-scenario <<'JSON'
{"scenario": "claim-at-67", "revision": 1, "path": "socialSecurity.0.startAge", "value": 67}
JSON

./planfi --db "$work/household.sqlite" ops edit-scenario <<'JSON'
{"scenario": "claim-at-67", "revision": 2, "path": "socialSecurity.1.startAge", "value": 67}
JSON

./planfi --db "$work/household.sqlite" ops edit-scenario <<'JSON'
{
  "scenario": "claim-at-67",
  "revision": 3,
  "path": "socialSecurity.0.monthlyAmount",
  "value": {"currency": "USD", "amount": "1800.00"}
}
JSON

./planfi --db "$work/household.sqlite" ops edit-scenario <<'JSON'
{
  "scenario": "claim-at-67",
  "revision": 4,
  "path": "socialSecurity.1.monthlyAmount",
  "value": {"currency": "USD", "amount": "1600.00"}
}
JSON

./planfi --db "$work/household.sqlite" ops compare-scenarios <<'JSON'
{"baseline": "retire-62-65", "alternative": "claim-at-67", "months": 396}
JSON
```
