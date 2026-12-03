# 529 rollover window

Compare the day before the account’s 15th anniversary, the anniversary itself and transfers near the lifetime limit. Read availableNow and perYearRollover from each result.

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" invest calculate account-529-optimization - <<'JSON'
{
  "mode": "rollover",
  "taxYear": 2026,
  "accountOpenedOn": "2011-07-01",
  "firstTransferDate": "2026-06-30",
  "leftover529Balance": 12000,
  "beneficiaryAge": 25,
  "beneficiaryEarnedIncome": 10000,
  "rollYears": 2,
  "yearsToRetirement": 2,
  "rothGrowthRate": 0.1
}
JSON

./planfi --db "$work/household.sqlite" invest calculate account-529-optimization - <<'JSON'
{
  "mode": "rollover",
  "taxYear": 2026,
  "accountOpenedOn": "2011-07-01",
  "firstTransferDate": "2026-07-01",
  "leftover529Balance": 12000,
  "beneficiaryAge": 25,
  "beneficiaryEarnedIncome": 10000,
  "rollYears": 2,
  "yearsToRetirement": 2,
  "rothGrowthRate": 0.1
}
JSON

./planfi --db "$work/household.sqlite" invest calculate account-529-optimization - <<'JSON'
{
  "mode": "rollover",
  "taxYear": 2026,
  "accountOpenedOn": "2011-07-01",
  "firstTransferDate": "2026-07-01",
  "leftover529Balance": 12000,
  "beneficiaryAge": 25,
  "beneficiaryEarnedIncome": 10000,
  "rollYears": 2,
  "yearsToRetirement": 2,
  "rothGrowthRate": 0.1,
  "priorLifetimeRollovers": 34500
}
JSON

./planfi --db "$work/household.sqlite" invest calculate account-529-optimization - <<'JSON'
{
  "mode": "rollover",
  "taxYear": 2026,
  "accountOpenedOn": "2011-07-01",
  "firstTransferDate": "2026-07-01",
  "leftover529Balance": 12000,
  "beneficiaryAge": 25,
  "beneficiaryEarnedIncome": 10000,
  "rollYears": 2,
  "yearsToRetirement": 2,
  "rothGrowthRate": 0.1,
  "priorLifetimeRollovers": 34999.99
}
JSON
```
