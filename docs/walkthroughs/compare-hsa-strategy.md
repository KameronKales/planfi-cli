# Compare HSA spend-now vs. invest-and-defer reimbursement

Use `planfi --json ops compare-hsa-strategy` (or `planning.CompareHSAStrategy` / `(*planning.Household).CompareHSAStrategy` in Go) to compare paying recurring qualified medical expenses (QMEs) from an HSA today (`spend_now`) against paying out-of-pocket and leaving the HSA invested (`invest_and_defer`).

The operation runs completely offline. Standalone inline JSON inputs never open or create a database. Pass `--db FILE` with `"hsaAccountId"` or `"scenario"` to read a saved household HSA account or saved scenario (`householdAccess: "read"`).

## 1. Run the bundled 10-year baseline offline

```sh
./planfi ops sample compare-hsa-strategy | ./planfi --json ops compare-hsa-strategy
```

With `$10,000.00` opening HSA, `$2,000.00/yr` QME, `7%` return on both accounts, `2%` qualified dividends, `15%` LTCG, and a `qualified_medical` terminal exit:

- Year 1 `netAdvantage`: `$21.00` (`breakEvenYear: 1`)
- Year 6 `spend_now` HSA depletes (`spendNowHsaDraw: "$1718.93"`, `spendNowOutOfPocketSpillover: "$281.07"`)
- Year 10 terminal wealth: `spendNow` `$18,405.43` vs. `investAndDefer` `$19,671.52` (`netAdvantage: "$1266.09"`)

## 2. Check the pre-65 20% non-qualified penalty cliff (age 64 vs. 65)

```sh
./planfi --json ops compare-hsa-strategy - <<'JSON'
{
  "startYear": 2026,
  "ownerAge": 60,
  "horizonYears": 5,
  "openingHsaBalance": {"currency": "USD", "amount": "20000.00"},
  "existingUnreimbursedReceipts": {"currency": "USD", "amount": "0.00"},
  "annualEmployerContribution": {"currency": "USD", "amount": "0.00"},
  "annualEmployeeContribution": {"currency": "USD", "amount": "0.00"},
  "annualQualifiedMedicalExpenses": {"currency": "USD", "amount": "2000.00"},
  "hsaAnnualReturn": 0.07,
  "alternativeAnnualReturn": 0.07,
  "alternativeAnnualYieldRate": 0.02,
  "alternativeYieldTaxKind": "qualified_dividend",
  "currentOrdinaryMarginalRate": 0.22,
  "longTermCapitalGainsRate": 0.15,
  "horizonOrdinaryMarginalRate": 0.22,
  "terminalWithdrawalKind": "shoebox_then_nonqualified"
}
JSON
```

At age 64 (`horizonYears: 5`), non-qualified balances above the nominal QME shoebox incur 22% ordinary income tax plus the 20% IRC §223(f)(4) additional tax, producing `netAdvantage: "-614.89"` (`breakEvenYear: null`). Extending to age 65 (`horizonYears: 6`) eliminates the 20% penalty (`-217.26` at 22% ordinary tax; `+113.55` with `breakEvenYear: 6` at 12% ordinary tax).

## 3. Read from a saved household HSA account or scenario

Use a disposable temporary database so you never touch a real household file:

```sh
work="$(mktemp -d)"
db="$work/household.sqlite"

./planfi --db "$db" --json ops save-investment-account - <<'JSON'
{
  "account": {
    "id": "main-hsa",
    "name": "Main HSA",
    "owners": ["Alex"],
    "institution": "Fidelity",
    "kind": "hsa",
    "openedOn": "2020-01-01",
    "asOf": "2025-12-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "10000.00"}}
  }
}
JSON

# Optional: persist qualified medical expense receipts in the HSA shoebox ledger.
# Each receipt requires serviceDate >= account.openedOn (IRC §223(d)(2)).
./planfi --db "$db" --json ops save-hsa-receipt - <<'JSON'
{
  "receipt": {
    "id": "dental-2026-01",
    "hsaAccountId": "main-hsa",
    "serviceDate": "2026-01-15",
    "provider": "Example Dental Clinic",
    "amount": {"currency": "USD", "amount": "1500.00"},
    "reimbursedAmount": {"currency": "USD", "amount": "250.00"},
    "reimbursedOn": "2026-02-01"
  }
}
JSON

./planfi --db "$db" --json ops compare-hsa-strategy - <<'JSON'
{
  "hsaAccountId": "main-hsa",
  "startYear": 2026,
  "ownerAge": 40,
  "horizonYears": 10,
  "annualEmployerContribution": {"currency": "USD", "amount": "0.00"},
  "annualEmployeeContribution": {"currency": "USD", "amount": "0.00"},
  "annualQualifiedMedicalExpenses": {"currency": "USD", "amount": "2000.00"},
  "hsaAnnualReturn": 0.07,
  "alternativeAnnualReturn": 0.07,
  "alternativeAnnualYieldRate": 0.02,
  "alternativeYieldTaxKind": "qualified_dividend",
  "currentOrdinaryMarginalRate": 0.22,
  "longTermCapitalGainsRate": 0.15,
  "terminalWithdrawalKind": "qualified_medical"
}
JSON
```

When `hsaAccountId` is supplied and `existingUnreimbursedReceipts` is omitted, `compare-hsa-strategy` automatically sums all unarchived unreimbursed receipts (`amount - reimbursedAmount`, here `$1,250.00`) for that HSA account. Supplying an explicit `"existingUnreimbursedReceipts": {"currency": "USD", "amount": "0.00"}` overrides the saved shoebox ledger with `$0.00`. Use `list-hsa-receipts` and `archive-hsa-receipt` to inspect or retire saved receipts. Passing `"state": "CA"` or `"NJ"` returns `status: "unsupported"` (`code: "state_hsa_nonconformity"`, `pointer: "/state"`) rather than overstating tax-free growth.

## 4. Model the IRC §223(b)(8) last-month rule and testing period

Mid-year HDHP enrollees who are HSA-eligible on December 1 can opt into `lastMonthRule` (`eligibleDec1`, `satisfiesTestingPeriod`) to unlock the full 12-month Year 1 statutory limit instead of regular monthly proration:

```sh
./planfi --json ops compare-hsa-strategy - <<'JSON'
{
  "startYear": 2026,
  "ownerAge": 40,
  "horizonYears": 2,
  "coverage": "self_only",
  "firstYearEligibleMonths": 1,
  "lastMonthRule": {
    "eligibleDec1": true,
    "satisfiesTestingPeriod": false
  },
  "openingHsaBalance": {"currency": "USD", "amount": "0.00"},
  "existingUnreimbursedReceipts": {"currency": "USD", "amount": "0.00"},
  "annualEmployerContribution": {"currency": "USD", "amount": "1000.00"},
  "annualEmployeeContribution": {"currency": "USD", "amount": "3400.00"},
  "contributionChannel": "payroll_section_125",
  "payrollFicaRate": 0.0765,
  "annualQualifiedMedicalExpenses": {"currency": "USD", "amount": "1000.00"},
  "hsaAnnualReturn": 0.07,
  "alternativeAnnualReturn": 0.07,
  "alternativeAnnualYieldRate": 0.02,
  "alternativeYieldTaxKind": "qualified_dividend",
  "currentOrdinaryMarginalRate": 0.24,
  "longTermCapitalGainsRate": 0.15,
  "terminalWithdrawalKind": "qualified_medical"
}
JSON
```

With `firstYearEligibleMonths: 1`, regular monthly proration caps Year 1 at `$366.66` (`floor($4,400 * 1 / 12)`). Setting `lastMonthRule.eligibleDec1: true` grants the full `$4,400.00` Year 1 cap:

- When `satisfiesTestingPeriod: true`: Year 2 `testingPeriodRecapture`, `testingPeriodIncomeTax`, and `testingPeriodPenalty` are all `$0.00`.
- When `satisfiesTestingPeriod: false`: Year 2 reports `testingPeriodRecapture: "$4033.34"` (`$4,400.00 - $366.66`), `testingPeriodIncomeTax: "$968.00"` (24% ordinary rate), and `testingPeriodPenalty: "$403.33"` (10% IRC §223(b)(8)(B)(i) additional tax).

## 5. Apply the 6-month retroactive Medicare Part A lookback

Workers delaying Medicare past age 65 can supply `medicarePartAEffectiveMonth` (`1`–`12`, the enrollment month in the `medicareEnrollmentAge` calendar year) to apply the 6-month retroactive Part A lookback clamped at the age-65 month:

```sh
./planfi --json ops compare-hsa-strategy - <<'JSON'
{
  "startYear": 2026,
  "ownerAge": 66,
  "horizonYears": 2,
  "coverage": "self_only",
  "medicareEnrollmentAge": 66,
  "medicarePartAEffectiveMonth": 10,
  "openingHsaBalance": {"currency": "USD", "amount": "0.00"},
  "existingUnreimbursedReceipts": {"currency": "USD", "amount": "0.00"},
  "annualEmployerContribution": {"currency": "USD", "amount": "0.00"},
  "annualEmployeeContribution": {"currency": "USD", "amount": "5400.00"},
  "contributionChannel": "direct_form_8889",
  "annualQualifiedMedicalExpenses": {"currency": "USD", "amount": "2000.00"},
  "hsaAnnualReturn": 0.07,
  "alternativeAnnualReturn": 0.07,
  "alternativeAnnualYieldRate": 0.02,
  "alternativeYieldTaxKind": "qualified_dividend",
  "currentOrdinaryMarginalRate": 0.22,
  "longTermCapitalGainsRate": 0.15,
  "terminalWithdrawalKind": "qualified_medical"
}
JSON
```

Enrolling in October (`10`) at age 66 triggers retroactive Part A coverage starting April (`10 - 6 = 4`), leaving 3 eligible months (Jan–Mar) in Year 1 (`statutoryLimit: "$1350.00"`, `federalIncomeTaxSaved: "$297.00"`) and `$0.00` in Year 2. Enrolling in April (`4`) at age 65 clamps the lookback at the age-65 month so age-64 eligibility stays at all 12 months (`$5,400.00`). Omitting `lastMonthRule` and `medicarePartAEffectiveMonth` preserves regular monthly proration byte-for-byte.

## 6. Inspect the JSON Schema and client types

```sh
./planfi --json ops schema -compact compare-hsa-strategy
./planfi ops typescript compare-hsa-strategy
./planfi ops python compare-hsa-strategy
```
