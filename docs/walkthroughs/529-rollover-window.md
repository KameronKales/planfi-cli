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

# Typed single-account funding projection and rollover vs. non-qualified liquidation (no database opened):
./planfi --db "$work/unused.sqlite" --json ops compare-529-funding - <<'JSON'
{
  "asOf": "2025-07-01",
  "openingBalance": {"currency": "USD", "amount": "10000.00"},
  "openingBasis": {"currency": "USD", "amount": "8000.00"},
  "annualReturnBps": 1000,
  "tuitionInflationBps": 500,
  "years": [
    {
      "contribution": {"currency": "USD", "amount": "1000.00"},
      "qualifiedExpenseAtAsOfPrices": {"currency": "USD", "amount": "4000.00"}
    }
  ],
  "ordinaryFederalRateBps": 2200,
  "rollover": {
    "accountOpenedOn": "2011-07-01",
    "sameBeneficiarySinceOpening": true,
    "beneficiaryAgeAtYearEnd": 25,
    "seasonedBalance": {"currency": "USD", "amount": "6000.00"},
    "beneficiaryCompensation": {"currency": "USD", "amount": "10000.00"},
    "traditionalContributionsThisYear": {"currency": "USD", "amount": "0.00"},
    "rothContributionsThisYear": {"currency": "USD", "amount": "0.00"},
    "priorRolloversThisYear": {"currency": "USD", "amount": "0.00"},
    "priorLifetimeRollovers": {"currency": "USD", "amount": "0.00"}
  }
}
JSON
test ! -e "$work/unused.sqlite"

# Save a 529 account with a beneficiary tag in a household database and run the exact same comparison via accountId:
./planfi --db "$work/household.sqlite" invest accounts add edu-529 \
  --name "College 529" \
  --owner Finch \
  --custodian "Birch State 529" \
  --kind 529 \
  --beneficiary Alex \
  --opened-on 2011-07-01 \
  --balance 10000.00 \
  --as-of 2025-07-01 \
  --contribution-basis 8000.00

# Adding a sibling 529 for the same beneficiary surfaces shared $35,000 lifetime cap provenance:
./planfi --db "$work/household.sqlite" invest accounts add edu-529-sibling \
  --name "Grandparent 529" \
  --owner River \
  --custodian "Cedar State 529" \
  --kind 529 \
  --beneficiary Alex \
  --opened-on 2014-01-01 \
  --balance 5000.00 \
  --as-of 2025-07-01 \
  --contribution-basis 4000.00

./planfi --db "$work/household.sqlite" --json ops compare-529-funding - <<'JSON'
{
  "accountId": "edu-529",
  "annualReturnBps": 1000,
  "tuitionInflationBps": 500,
  "years": [
    {
      "contribution": {"currency": "USD", "amount": "1000.00"},
      "qualifiedExpenseAtAsOfPrices": {"currency": "USD", "amount": "4000.00"}
    }
  ],
  "ordinaryFederalRateBps": 2200,
  "rollover": {
    "sameBeneficiarySinceOpening": true,
    "beneficiaryAgeAtYearEnd": 25,
    "seasonedBalance": {"currency": "USD", "amount": "6000.00"},
    "beneficiaryCompensation": {"currency": "USD", "amount": "10000.00"},
    "traditionalContributionsThisYear": {"currency": "USD", "amount": "0.00"},
    "rothContributionsThisYear": {"currency": "USD", "amount": "0.00"},
    "priorRolloversThisYear": {"currency": "USD", "amount": "0.00"},
    "priorLifetimeRollovers": {"currency": "USD", "amount": "0.00"}
  }
}
JSON

# Multi-year $50,000 leftover ($35,000 5-year rollover + $15,000 hybrid liquidation) with a $5,000 scholarship 10% penalty waiver:
./planfi --db "$work/unused.sqlite" --json ops compare-529-funding - <<'JSON'
{
  "asOf": "2026-07-01",
  "openingBalance": {"currency": "USD", "amount": "50000.00"},
  "openingBasis": {"currency": "USD", "amount": "30000.00"},
  "years": [],
  "ordinaryFederalRateBps": 2200,
  "liquidationPenaltyWaiverAmount": {"currency": "USD", "amount": "5000.00"},
  "hybridLiquidation": true,
  "rollover": {
    "accountOpenedOn": "2011-07-01",
    "sameBeneficiarySinceOpening": true,
    "beneficiaryAgeAtYearEnd": 25,
    "seasonedBalance": {"currency": "USD", "amount": "50000.00"},
    "beneficiaryCompensation": {"currency": "USD", "amount": "10000.00"},
    "traditionalContributionsThisYear": {"currency": "USD", "amount": "0.00"},
    "rothContributionsThisYear": {"currency": "USD", "amount": "0.00"},
    "priorRolloversThisYear": {"currency": "USD", "amount": "0.00"},
    "priorLifetimeRollovers": {"currency": "USD", "amount": "0.00"},
    "scheduleYears": 5
  }
}
JSON

# Enforce statutory K-12 annual caps ($10k in 2025, $20k in 2026) and the $10k lifetime student-loan cap:
./planfi --db "$work/unused.sqlite" --json ops compare-529-funding - <<'JSON'
{
  "asOf": "2024-07-01",
  "openingBalance": {"currency": "USD", "amount": "50000.00"},
  "openingBasis": {"currency": "USD", "amount": "40000.00"},
  "annualReturnBps": 0,
  "tuitionInflationBps": 0,
  "priorLifetimeStudentLoanRepayments": {"currency": "USD", "amount": "2000.00"},
  "years": [
    {
      "contribution": {"currency": "USD", "amount": "0.00"},
      "qualifiedExpenseAtAsOfPrices": {"currency": "USD", "amount": "0.00"},
      "k12ExpenseAtAsOfPrices": {"currency": "USD", "amount": "12000.00"},
      "studentLoanRepayment": {"currency": "USD", "amount": "5000.00"}
    },
    {
      "contribution": {"currency": "USD", "amount": "0.00"},
      "qualifiedExpenseAtAsOfPrices": {"currency": "USD", "amount": "0.00"},
      "k12ExpenseAtAsOfPrices": {"currency": "USD", "amount": "22000.00"},
      "studentLoanRepayment": {"currency": "USD", "amount": "4500.00"}
    }
  ],
  "ordinaryFederalRateBps": 2200,
  "rollover": {"seasonedBalance": {"currency": "USD", "amount": "0.00"}}
}
JSON

# Evaluate Form 709 5-year superfunding (single donor and gift-splitting married couple, offline):
./planfi --db "$work/unused.sqlite" --json ops plan-529-superfunding - <<'JSON'
{
  "taxYear": 2026,
  "giftSplitting": false,
  "contributionPerBeneficiary": {"currency": "USD", "amount": "95000.00"},
  "beneficiaryCount": 1
}
JSON

./planfi --db "$work/unused.sqlite" --json ops plan-529-superfunding - <<'JSON'
{
  "taxYear": 2026,
  "giftSplitting": true,
  "contributionPerBeneficiary": {"currency": "USD", "amount": "190000.00"},
  "beneficiaryCount": 2
}
JSON
test ! -e "$work/unused.sqlite"
```
