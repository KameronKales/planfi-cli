# Compare 2026 Roth conversion headroom and cliff-capped candidates

Use `planfi --json ops compare-roth-conversions` (or `planning.CompareRothConversions` / `(*planning.Household).CompareRothConversions` in Go) to find the exact largest 2026 same-owner traditional IRA to Roth IRA conversion that stays within each active federal ordinary bracket, ACA Marketplace 400% FPL cliff, and 2-year lookback Medicare IRMAA tier.

Inline `plan` requests run completely offline without opening or creating a household database. Pass `--db FILE` with `"scenario"` (and optional `"accountIds"` and `"expectedRevisions"`) to evaluate a saved household scenario and dated retirement account statements in one read-only snapshot (`householdAccess: "read"`).

## 1. Run the bundled 2026 baseline offline

```sh
./planfi ops sample compare-roth-conversions | ./planfi --json ops compare-roth-conversions
```

For a single age-65 filer with `$55,000.00` ordinary income, `$24,150.00` total deduction (`$16,100` standard + `$2,050` aged + `$6,000` enhanced senior), and `$30,850.00` baseline taxable income:

- Exact 12% bracket headroom: `$19,550.00` (`ordinaryTaxableIncome: "50400.00"`, `federalIncomeTax: "5800.00"`, `deltaFederalIncomeTax: "2346.00"`, `cashAtMonth12: "4200.00"`)
- One cent higher (`$19,550.01`) crosses into the 22% bracket (`ordinaryTaxableIncome: "50400.01"`) while reported tax rounds to `$5,800.00`; `$19,551.00` raises tax to `$5,800.22`

## 2. Check a non-linear 6% senior deduction phaseout boundary

Inside the `$75,000`–`$175,000` single enhanced senior deduction phaseout window (Pub. L. 119-21 §70103), each converted dollar adds `$1.06` to taxable income. Naive arithmetic (`$105,700 - $56,150 = $49,550.00`) overshoots into the 24% bracket; PlanFi solves the exact `$46,745.28` ceiling:

```sh
./planfi --json ops compare-roth-conversions - <<'JSON'
{
  "plan": {
    "age": 65,
    "retirementAge": 65,
    "years": 3,
    "lifeExpectancy": 90,
    "desiredAnnualSpend": {"currency": "USD", "amount": "80000.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "cash": {
      "initialValue": {"currency": "USD", "amount": "50000.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "householdRmd": {
      "firstCalendarYear": 2026,
      "filingStatus": "single",
      "otherOrdinaryIncome": {"currency": "USD", "amount": "80000.00"},
      "accounts": [
        {
          "id": "traditional",
          "ownerId": "Juniper",
          "birthYear": 1961,
          "annualReturn": 0,
          "priorDecemberBalance": {"currency": "USD", "amount": "100000.00"},
          "openingNondeductibleBasis": {"currency": "USD", "amount": "0.00"}
        }
      ],
      "rothAccounts": [
        {
          "id": "roth",
          "ownerId": "Juniper",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0
        }
      ],
      "seniorDeductions": {"taxpayerBirthDates": ["1961-01-02"]},
      "incomeTaxFunding": {
        "incomeBasis": "gross",
        "annualFederalWithholding": {"currency": "USD", "amount": "0.00"}
      }
    }
  },
  "sourceId": "traditional",
  "destinationId": "roth",
  "month": 1,
  "amounts": [
    {"currency": "USD", "amount": "46745.29"},
    {"currency": "USD", "amount": "46746.28"}
  ]
}
JSON
```

At `$46,745.28`, `ordinaryTaxableIncome` is `$105,700.00` (`federalIncomeTax: "17966.00"`, `deltaFederalIncomeTax: "10901.00"`). One cent more (`$46,745.29`) crosses to `$105,700.01`, and `$46,746.28` (`+$1.00`) raises tax by `$0.25` (25.44% effective marginal rate).

## 3. Compare from a saved household scenario and dated IRA statements

Use a disposable temporary database so you never touch a real household file:

```sh
work="$(mktemp -d)"
db="$work/household.sqlite"

./planfi --db "$db" --json ops create-scenario - <<'JSON'
{
  "scenario": "baseline",
  "plan": {
    "age": 65,
    "retirementAge": 65,
    "years": 3,
    "lifeExpectancy": 90,
    "desiredAnnualSpend": {"currency": "USD", "amount": "55000.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "cash": {
      "initialValue": {"currency": "USD", "amount": "10000.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "householdRmd": {
      "firstCalendarYear": 2026,
      "filingStatus": "single",
      "otherOrdinaryIncome": {"currency": "USD", "amount": "55000.00"},
      "accounts": [
        {
          "id": "traditional",
          "ownerId": "Juniper",
          "birthYear": 1961,
          "annualReturn": 0,
          "priorDecemberBalance": {"currency": "USD", "amount": "100000.00"},
          "openingNondeductibleBasis": {"currency": "USD", "amount": "0.00"}
        }
      ],
      "rothAccounts": [
        {
          "id": "roth",
          "ownerId": "Juniper",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0
        }
      ],
      "seniorDeductions": {"taxpayerBirthDates": ["1961-01-02"]},
      "incomeTaxFunding": {
        "incomeBasis": "gross",
        "annualFederalWithholding": {"currency": "USD", "amount": "0.00"}
      }
    }
  }
}
JSON

./planfi --db "$db" --json ops save-investment-account - <<'JSON'
{
  "account": {
    "id": "traditional",
    "name": "Juniper Traditional IRA",
    "owners": ["Juniper"],
    "institution": "Cedar",
    "kind": "traditional-ira",
    "asOf": "2025-12-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "12345.67"}}
  }
}
JSON

./planfi --db "$db" --json ops save-investment-account - <<'JSON'
{
  "account": {
    "id": "roth",
    "name": "Juniper Roth IRA",
    "owners": ["Juniper"],
    "institution": "Cedar",
    "kind": "roth-ira",
    "asOf": "2025-12-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "25432.10"}}
  }
}
JSON

./planfi --db "$db" --json ops compare-roth-conversions - <<'JSON'
{
  "scenario": "baseline",
  "accountIds": ["traditional", "roth"],
  "expectedRevisions": {"traditional": 1, "roth": 1},
  "sourceId": "traditional",
  "destinationId": "roth",
  "month": 1
}
JSON
```

Overlaying the dated `2025-12-31` statements caps the conversion at the saved traditional IRA balance (`status: "source_limited"`, `maxConversion: "12345.67"`, `federalIncomeTax: "4935.48"`, `deltaFederalIncomeTax: "1481.48"`, `cashAtMonth12: "5064.52"`) without mutating the stored scenario. Passing an outdated revision in `expectedRevisions` fails fast with `revision_conflict` and pointer `/expectedRevisions/<accountId>`.

## 4. Opt in to 2026 LTCG stacking and 3.8% NIIT interaction

Pass optional `preferentialIncome` (realized LTCG and qualified dividends stacked above ordinary taxable income using 2026 Schedule D thresholds: `$49,450`/`$545,500` single, `$98,900`/`$613,700` MFJ) and/or `netInvestmentIncome` (IRC §1411 3.8% NIIT above `$200,000` single / `$250,000` MFJ AGI/MAGI):

```sh
./planfi --json ops compare-roth-conversions - <<'JSON'
{
  "plan": {
    "age": 60,
    "retirementAge": 60,
    "years": 3,
    "lifeExpectancy": 90,
    "desiredAnnualSpend": {"currency": "USD", "amount": "159466.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "cash": {
      "initialValue": {"currency": "USD", "amount": "2590.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "householdRmd": {
      "firstCalendarYear": 2026,
      "filingStatus": "single",
      "otherOrdinaryIncome": {"currency": "USD", "amount": "195000.00"},
      "accounts": [
        {
          "id": "traditional",
          "ownerId": "Juniper",
          "birthYear": 1966,
          "annualReturn": 0,
          "priorDecemberBalance": {"currency": "USD", "amount": "100000.00"},
          "openingNondeductibleBasis": {"currency": "USD", "amount": "0.00"}
        }
      ],
      "rothAccounts": [
        {
          "id": "roth",
          "ownerId": "Juniper",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0
        }
      ],
      "seniorDeductions": {"taxpayerBirthDates": ["1966-01-02"]},
      "incomeTaxFunding": {
        "incomeBasis": "gross",
        "annualFederalWithholding": {"currency": "USD", "amount": "35534.00"}
      }
    }
  },
  "sourceId": "traditional",
  "destinationId": "roth",
  "month": 1,
  "amounts": [{"currency": "USD", "amount": "10000.00"}],
  "netInvestmentIncome": {"currency": "USD", "amount": "20000.00"}
}
JSON
```

At `$195,000.00` MAGI with `$20,000.00` NII, converting `$10,000.00` raises `niitMagi` to `$205,000.00`, triggering exact `deltaNiitTax: "190.00"` (`3.8% × $5,000.00`) on top of `$2,400.00` 24% ordinary tax (`deltaFederalIncomeTax: "2590.00"`, `cashAtMonth12: "0.00"`). Lowering opening cash to `$2,500.00` tightens cash-limited headroom from `$10,416.68` down to `$9,676.27` (`deltaNiitTax: "177.70"`, `deltaFederalIncomeTax: "2500.00"`) and classifies `$10,000.00` as `cash_limited`.

## 5. Combine federal `householdBenefits` and fixed 2026 QCDs

Saved or inline 2026 scenarios containing conversion-independent federal `householdBenefits` (fixed 401(k)/HSA contributions, qualified HSA withdrawals, or taxable workplace 401(k) RMDs without `stateTax`) and fixed decision-year `householdRmd.qualifiedCharitableDistributions` work directly in `compare-roth-conversions` with exact `ops forecast` replay parity:

- **Fixed 401(k)/HSA schedules:** Later-month employee benefit transfers tighten `cash_limited` headroom so scheduled contributions stay funded, and taxable workplace 401(k) RMDs stack into ordinary taxable income, senior phaseout, and incremental federal tax (`$50,000` ordinary + `$5,000` IRA RMD + `$10,000` Month-12 former 401(k) RMD yields `$9,550.00` 12% headroom; converting `$20,000.00` produces `$3,577.00` delta tax including `+$1,132.00` higher tax on the Month-12 401(k) RMD). Setting `householdBenefits.stateTax` continues to fail closed with `status: "unsupported"` (`code: "state_tax"`, pointer `/plan/householdBenefits/stateTax`).
- **Fixed 2026 QCDs:** A January 1 `$6,000.00` QCD against a `$10,000.00` age-75 IRA RMD (`$95,000.00` ordinary income, Medicare IRMAA lookback) reduces baseline taxable RMD to `$4,000.00` and baseline IRMAA MAGI from `$105,000.00` to `$99,000.00`, raising 2028 IRMAA headroom from `$7,000.00` to `$13,000.00` (`$0.00` surcharge at `$13,000.00` vs `$1,189.20` at `$13,000.01`). With `deferFirstRmd: true`, a partial `$6,000.00` QCD against a `$10,000.00` RMD remains `rmd_blocked`, while a full `$10,000.00` QCD satisfies the RMD first and unlocks conversions.

## 6. Opt in to 2026 Florida or Massachusetts state income tax (`us-state-income-2026.1`)

Run the synthetic 2026 Massachusetts scenario offline (also saved at `examples/compare-roth-conversions-ma-2026.json`) without opening a household database:

```sh
./planfi --json ops compare-roth-conversions - <<'JSON'
{
  "plan": {
    "age": 65,
    "retirementAge": 65,
    "years": 3,
    "lifeExpectancy": 90,
    "desiredAnnualSpend": {"currency": "USD", "amount": "55000.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "cash": {
      "initialValue": {"currency": "USD", "amount": "10000.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "householdRmd": {
      "firstCalendarYear": 2026,
      "filingStatus": "single",
      "otherOrdinaryIncome": {"currency": "USD", "amount": "55000.00"},
      "accounts": [
        {
          "id": "traditional",
          "ownerId": "Juniper",
          "birthYear": 1961,
          "annualReturn": 0,
          "priorDecemberBalance": {"currency": "USD", "amount": "100000.00"},
          "openingNondeductibleBasis": {"currency": "USD", "amount": "0.00"}
        }
      ],
      "rothAccounts": [
        {
          "id": "roth",
          "ownerId": "Juniper",
          "openingBalance": {"currency": "USD", "amount": "0.00"},
          "annualReturn": 0
        }
      ],
      "seniorDeductions": {"taxpayerBirthDates": ["1961-01-02"]},
      "incomeTaxFunding": {
        "incomeBasis": "gross",
        "annualFederalWithholding": {"currency": "USD", "amount": "0.00"}
      }
    }
  },
  "sourceId": "traditional",
  "destinationId": "roth",
  "month": 1,
  "amounts": [{"currency": "USD", "amount": "100.00"}],
  "stateCode": "MA",
  "stateTaxElection": "full_year_ma_ordinary_fully_taxable",
  "stateBaselineTaxableIncome": {"currency": "USD", "amount": "50000.00"},
  "requiredTaxTreatments": ["state_tax"]
}
JSON
```

With `$50,000.00` baseline MA taxable income (`stateTaxElection: "full_year_ma_ordinary_fully_taxable"`), baseline MA tax is `$2,500.00` (`deltaStateIncomeTax: "0.00"`). Converting `$100.00` in January adds `$12.00` federal tax and `$5.00` MA tax (`stateIncomeTax: "2505.00"`, `deltaStateIncomeTax: "5.00"`), reducing December cash from `$6,546.00` to `$6,529.00` and removing `"state_tax"` from `exclusions[]`. Passing `stateCode: "FL"` and `stateTaxElection: "full_year_fl"` (omitting `stateBaselineTaxableIncome`) emits explicit `$0.00` state tax lines and `$6,534.00` December cash.

At `$17.00` opening cash, incremental MA tax tightens the cash-limited maximum conversion to `$100.04` (`$12.00` federal + `$5.00` state = `$17.00`); `$100.05` is `cash_limited`. Above the 2026 MA `$1,107,750.00` 4% surtax threshold (`B = $1,107,650.00`), converting `$200.00` incurs `$14.00` incremental MA tax (`5% × $200 + 4% × $100`). Unmodeled states (e.g., `"CA"`), part-year/unrecovered-basis/local-tax cases (`stateTaxElection: "other"`), and legacy plan-level state fields fail closed as `status: "unsupported"` (`state_tax`).

## 7. Inspect the JSON Schema and client types

```sh
./planfi --json ops schema -compact compare-roth-conversions
./planfi ops typescript compare-roth-conversions
./planfi ops python compare-roth-conversions
```
