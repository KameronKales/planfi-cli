# Check mid-year paycheck tax withholding and 401(k)/HSA pace

Use `planfi --json ops check-paycheck-pace` (or `planning.CheckPaycheckPace` in Go) to check whether 2026 U.S. W-2 payroll withholding is on pace for IRC §6654 safe harbor, calculate exact per-paycheck Form W-4 Step 4(c) adjustments, detect early 401(k) cap-out employer-match forfeiture or SECURE 2.0 §603 mandatory Roth catch-up reclassification, and verify IRC §223 / Form 8889 HSA contribution pacing.

Every command below runs completely offline without creating or opening a household database.

## 1. Run the bundled 2026 sample (early 401(k) cap-out, HSA proration, W-4 safe harbor)

```sh
./planfi ops sample check-paycheck-pace | ./planfi --json ops check-paycheck-pace
```

For a single age-38 earner with `10` remaining `$5,000.00` paychecks (`$125,000.00` annual gross), `$18,500.00` YTD pre-tax 401(k) at `$1,500.00`/paycheck (100% employer match up to 4%, `hasTrueUp: false`), and a `10`-month self-only HSA (`$2,000.00` employee / `$500.00` employer YTD, `$100.00`/paycheck):

- **401(k) cap-out:** Hits `$24,500.00` on remaining pay period `4` (`irsCapOutPayPeriod: 4`), collecting `$800.00` remaining match instead of `$2,000.00` at `$600.00`/paycheck — reporting `projectedForfeitedEmployerMatch: "1200.00"` with warning `early_401k_cap_out_match_forfeiture`.
- **HSA proration:** Pro-rated 10-month cap is `$3,666.66`, leaving `$166.66` unfilled room (`recommendedEmployeePerPaycheck: "116.66"`, `recommendedEmployeeRemainderCents: 6`).
- **Federal tax & W-4 Step 4(c):** Federal tax `$12,620.00` vs. `$10,000.00` projected withholding (`$2,620.00` balance due). Binding safe harbor is 90% current year (`$11,358.00` < 100% prior year `$11,500.00`), requiring `w4Step4cExtraPerPaycheckForSafeHarbor: "135.80"` or `w4Step4cExtraPerPaycheckForZeroBalance: "262.00"`.

## 2. Compare an employer plan with year-end match true-up (`hasTrueUp: true`)

```sh
./planfi --json ops check-paycheck-pace - <<'JSON'
{
  "taxYear": 2026,
  "filingStatus": "single",
  "earners": [
    {
      "id": "primary",
      "age": 38,
      "remainingPayPeriods": 10,
      "grossPerPaycheck": {"currency": "USD", "amount": "5000.00"},
      "ytdGross": {"currency": "USD", "amount": "75000.00"},
      "ytdFederalWithholding": {"currency": "USD", "amount": "6000.00"},
      "currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "400.00"},
      "k401": {
        "ytdPreTaxDeferral": {"currency": "USD", "amount": "18500.00"},
        "currentPreTaxPerPaycheck": {"currency": "USD", "amount": "1500.00"},
        "employerMatch": {
          "tiers": [{"matchRateBps": 10000, "upToGrossPctBps": 400}],
          "hasTrueUp": true
        }
      },
      "hsa": {
        "coverage": "self_only",
        "eligibleMonths": 10,
        "ytdEmployee": {"currency": "USD", "amount": "2000.00"},
        "ytdEmployer": {"currency": "USD", "amount": "500.00"},
        "currentEmployeePerPaycheck": {"currency": "USD", "amount": "100.00"}
      }
    }
  ],
  "priorYear": {
    "returnFiled": true,
    "totalTax": {"currency": "USD", "amount": "11500.00"},
    "agi": {"currency": "USD", "amount": "110000.00"}
  }
}
JSON
```

With `hasTrueUp: true`, `projectedForfeitedEmployerMatch` drops to `$0.00` and `warnings` clears to `[]`, while federal tax (`$12,620.00`), safe harbor (`$1,358.00` shortfall), and HSA (`$3,666.66` limit) remain identical.

## 3. Check MFJ Additional Medicare Tax drift and Form 8889 shared family HSA

```sh
./planfi --json ops check-paycheck-pace - <<'JSON'
{
  "taxYear": 2026,
  "filingStatus": "married_joint",
  "earners": [
    {
      "id": "spouse-a",
      "age": 56,
      "remainingPayPeriods": 8,
      "grossPerPaycheck": {"currency": "USD", "amount": "7500.07"},
      "ytdGross": {"currency": "USD", "amount": "120000.00"},
      "ytdFederalWithholding": {"currency": "USD", "amount": "18000.00"},
      "currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "1200.00"},
      "hsa": {
        "coverage": "family",
        "eligibleMonths": 12,
        "ytdEmployee": {"currency": "USD", "amount": "3000.00"},
        "ytdEmployer": {"currency": "USD", "amount": "1000.00"},
        "currentEmployeePerPaycheck": {"currency": "USD", "amount": "200.00"}
      }
    },
    {
      "id": "spouse-b",
      "age": 52,
      "remainingPayPeriods": 8,
      "grossPerPaycheck": {"currency": "USD", "amount": "7500.00"},
      "ytdGross": {"currency": "USD", "amount": "120000.00"},
      "ytdFederalWithholding": {"currency": "USD", "amount": "18000.00"},
      "currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "1200.00"},
      "hsa": {
        "coverage": "family",
        "eligibleMonths": 12,
        "ytdEmployee": {"currency": "USD", "amount": "2500.00"},
        "ytdEmployer": {"currency": "USD", "amount": "500.00"},
        "currentEmployeePerPaycheck": {"currency": "USD", "amount": "250.00"}
      }
    }
  ],
  "priorYear": {
    "returnFiled": true,
    "totalTax": {"currency": "USD", "amount": "58000.00"},
    "agi": {"currency": "USD", "amount": "320000.00"}
  }
}
JSON
```

The default 50/50 Form 8889 split assigns `$4,375.00` base room to each spouse, plus `$1,000.00` separate age-55+ catch-up on `spouse-a` (`$5,375.00` cap, `$225.00` excess) and `$0.00` catch-up on `spouse-b` (`$4,375.00` cap, `$625.00` excess). Combined Medicare wages (`$351,750.56`) generate `$915.76` Additional Medicare Tax with `$0.00` employer withholding because each earner stays below `$200,000.00`. Total federal tax is `$62,803.89` (`$7,603.89` balance due, `$1,323.50` safe-harbor shortfall), recommending `spouse-a` add `$165.44`/paycheck for safe harbor or `$950.49`/paycheck for `$0.00` balance due.

## 4. Test the 2026 SECURE 2.0 §603 mandatory Roth catch-up boundary

Compare `priorYearEmployerFicaWages` one cent above (`$150,000.01`) versus exactly on (`$150,000.00`) the 2026 IRS Notice 2025-67 threshold for an age-61 worker eligible for the SECURE 2.0 §109 `$11,250.00` super catch-up:

```sh
./planfi --json ops check-paycheck-pace - <<'JSON'
{
  "taxYear": 2026,
  "filingStatus": "single",
  "earners": [
    {
      "id": "primary",
      "age": 61,
      "remainingPayPeriods": 6,
      "grossPerPaycheck": {"currency": "USD", "amount": "8000.00"},
      "ytdGross": {"currency": "USD", "amount": "144000.00"},
      "ytdFederalWithholding": {"currency": "USD", "amount": "20000.00"},
      "currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "1000.00"},
      "k401": {
        "ytdPreTaxDeferral": {"currency": "USD", "amount": "22000.00"},
        "currentPreTaxPerPaycheck": {"currency": "USD", "amount": "2291.67"},
        "priorYearEmployerFicaWages": {"currency": "USD", "amount": "150000.01"}
      }
    }
  ]
}
JSON

./planfi --json ops check-paycheck-pace - <<'JSON'
{
  "taxYear": 2026,
  "filingStatus": "single",
  "earners": [
    {
      "id": "primary",
      "age": 61,
      "remainingPayPeriods": 6,
      "grossPerPaycheck": {"currency": "USD", "amount": "8000.00"},
      "ytdGross": {"currency": "USD", "amount": "144000.00"},
      "ytdFederalWithholding": {"currency": "USD", "amount": "20000.00"},
      "currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "1000.00"},
      "k401": {
        "ytdPreTaxDeferral": {"currency": "USD", "amount": "22000.00"},
        "currentPreTaxPerPaycheck": {"currency": "USD", "amount": "2291.67"},
        "priorYearEmployerFicaWages": {"currency": "USD", "amount": "150000.00"}
      }
    }
  ]
}
JSON
```

At `$150,000.01`, SECURE 2.0 §603 reclassifies all `$11,250.00` of super catch-up deferrals to Roth (`mandatoryRothCatchup: true`, `mandatory_roth_catchup_reclassification`), raising projected federal tax from `$26,234.00` to `$28,934.00` (exact `+$2,700.00` = `24% × $11,250.00`). Setting `planOffersRoth: false` at `$150,000.01` drops `totalElectiveLimit` to `$24,500.00` and emits `mandatory_roth_catchup_plan_lacks_roth`.

## 5. Check a mid-year job change and fail-closed unsupported treatment

```sh
./planfi --json ops check-paycheck-pace - <<'JSON'
{
  "taxYear": 2026,
  "filingStatus": "single",
  "earners": [
    {
      "id": "primary",
      "age": 40,
      "remainingPayPeriods": 10,
      "grossPerPaycheck": {"currency": "USD", "amount": "6000.00"},
      "ytdGross": {"currency": "USD", "amount": "60000.00"},
      "ytdFederalWithholding": {"currency": "USD", "amount": "9000.00"},
      "currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "900.00"},
      "expectedSupplementalPay": {"currency": "USD", "amount": "30000.00"},
      "k401": {
        "ytdPreTaxDeferral": {"currency": "USD", "amount": "8000.00"},
        "currentPreTaxPerPaycheck": {"currency": "USD", "amount": "1000.00"}
      },
      "priorEmployer": {
        "ytdGross": {"currency": "USD", "amount": "110000.00"},
        "ytdPreTax401k": {"currency": "USD", "amount": "12000.00"},
        "ytdFederalWithholding": {"currency": "USD", "amount": "18000.00"}
      }
    }
  ]
}
JSON

./planfi --json ops check-paycheck-pace - <<'JSON'
{
  "taxYear": 2026,
  "filingStatus": "single",
  "earners": [
    {
      "id": "primary",
      "age": 40,
      "remainingPayPeriods": 10,
      "grossPerPaycheck": {"currency": "USD", "amount": "6000.00"},
      "ytdGross": {"currency": "USD", "amount": "60000.00"},
      "ytdFederalWithholding": {"currency": "USD", "amount": "9000.00"},
      "currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "900.00"}
    }
  ],
  "requiredTaxTreatments": ["state_tax"]
}
JSON
```

The mid-year job change projects `$30,000.00` combined 401(k) deferrals (`projectedExcessDeferral: "5500.00"`, `recommendedPerPaycheckToHitCap: "450.00"`), auto-applies 22% supplemental withholding (`$6,600.00`) on the `$30,000.00` bonus, and captures `$540.00` Additional Medicare drift (`$47,204.00` total federal tax vs. `$42,600.00` withholding; safe harbor met via 90% `$42,483.60`, `$460.40`/paycheck to zero balance). Declaring `requiredTaxTreatments: ["state_tax"]` returns `ok: true` with `status: "unsupported"` and `unsupportedElections[0].pointer: "/requiredTaxTreatments/0"`.

## 6. Inspect the JSON Schema and client types

```sh
./planfi --json ops schema -compact check-paycheck-pace
./planfi ops typescript check-paycheck-pace
./planfi ops python check-paycheck-pace
```
