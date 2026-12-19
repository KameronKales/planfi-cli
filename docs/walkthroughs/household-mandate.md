# Manage a household mandate and evaluate policy compliance

This walkthrough creates a temporary synthetic SQLite household offline, records a versioned `HouseholdMandate/v1` Financial Constitution (`ops save-household-mandate`), verifies fail-closed rejection on non-`10000`-bps allocation targets, inverted reserve targets, and BIP-39 secret material in `familyPriorities`, inspects current and bi-temporal `asOf` revisions (`ops get-household-mandate`), runs `ops evaluate-mandate` before and after supplying a real estate market value (exercising all five canonical rules: `cash_reserve`, `monthly_invest_target` with internal/in-kind anti-double-count, exact `math/big` `allocation_targets`, `max_single_stock` excluding settled RSUs, and `umbrella_coverage` with `employerSponsored` portability), demonstrates optional default hydration and 100% explicit-override precedence across all five advisor operations (`month-end-sweep-review`, `rebalance-with-accounts`, `assess-household-risk`, `household-opportunity-brief`, and `check-paycheck-pace`), and verifies `household-state.householdMandate`, the 14th `household-mandate` domain in `audit-log`, and `ops archive-household-mandate`.

```sh
set -eu
db="$(mktemp -d)/household-mandate.sqlite"

# 1. Seed a C1 person entity, opening cash ($19,999.99), a reconciled prior month,
#    two brokerage accounts with itemized holdings and a transferable lot,
#    external + internal + in-kind investment flows, an RSU grant + ACME quote,
#    a primary residence, and portable + employer-sponsored umbrella policies.
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2020-01-01","payload":{"id":"alex","kind":"person","displayName":"Alex Rivera"}}
JSON
./planfi --db "$db" --json ops set-opening-cash <<'JSON'
{"date":"2026-05-01","amount":{"currency":"USD","amount":"19999.99"}}
JSON
./planfi --db "$db" --json ops reconcile-month <<'JSON'
{"month":"2026-05","actual":{"currency":"USD","amount":"19999.99"}}
JSON
./planfi --db "$db" --json ops save-investment-account <<'JSON'
{
  "account": {
    "id": "taxable-a",
    "name": "Core Brokerage",
    "owners": ["Alex"],
    "institution": "Vanguard",
    "kind": "brokerage",
    "asOf": "2026-06-01",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "98000.00"}},
    "holdings": [
      {
        "name": "US Total Stock",
        "symbol": "VTI",
        "assetClass": "us_equity",
        "term": "long",
        "value": {"currency": "USD", "amount": "55000.00"},
        "costBasis": {"currency": "USD", "amount": "50000.00"},
        "lot": {"id": "lot-vti-1", "acquired": "2025-01-15", "shares": 550}
      },
      {
        "name": "Acme Corp",
        "symbol": "ACME",
        "assetClass": "us_equity",
        "term": "long",
        "value": {"currency": "USD", "amount": "8010.00"},
        "costBasis": {"currency": "USD", "amount": "7000.00"}
      },
      {
        "name": "Total Bond",
        "symbol": "BND",
        "assetClass": "bonds",
        "term": "long",
        "value": {"currency": "USD", "amount": "34990.00"},
        "costBasis": {"currency": "USD", "amount": "34990.00"}
      }
    ]
  }
}
JSON
./planfi --db "$db" --json ops save-investment-account <<'JSON'
{
  "account": {
    "id": "taxable-b",
    "name": "Secondary Brokerage",
    "owners": ["Alex"],
    "institution": "Fidelity",
    "kind": "brokerage",
    "asOf": "2026-06-01",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "0.00"}},
    "holdings": []
  }
}
JSON
./planfi --db "$db" --json ops save-investment-flow <<'JSON'
{"id":"ext-1","date":"2026-06-05","toAccount":"taxable-a","amount":{"currency":"USD","amount":"1500.00"}}
JSON
./planfi --db "$db" --json ops save-investment-flow <<'JSON'
{"id":"int-1","date":"2026-06-10","fromAccount":"taxable-a","toAccount":"taxable-b","amount":{"currency":"USD","amount":"10000.00"}}
JSON
./planfi --db "$db" --json ops transfer-brokerage-lot <<'JSON'
{
  "id": "inkind-1",
  "date": "2026-06-12",
  "fromAccount": "taxable-a",
  "fromRevision": "1",
  "toAccount": "taxable-b",
  "toRevision": "1",
  "lotId": "lot-vti-1",
  "shares": 50,
  "price": {"currency": "USD", "amount": "100.00"}
}
JSON
./planfi --db "$db" --json ops save-equity-grant <<'JSON'
{
  "grant": {
    "id": "acme-rsu",
    "kind": "rsu",
    "symbol": "ACME",
    "owner": "Alex",
    "employer": "Acme Corp",
    "grantDate": "2024-06-01",
    "totalShares": 120,
    "vestingSchedule": [
      {"id": "tr-vested", "vestDate": "2025-06-01", "shares": 100},
      {"id": "tr-unvested", "vestDate": "2027-06-01", "shares": 20}
    ]
  }
}
JSON
./planfi --db "$db" --json ops save-quotes <<'JSON'
{
  "items": [
    {
      "symbol": "ACME",
      "price": {"currency": "USD", "amount": "100.00"},
      "asOf": "2026-06-15T20:00:00Z",
      "source": "synthetic"
    }
  ]
}
JSON
./planfi --db "$db" --json ops save-real-estate-property <<'JSON'
{
  "property": {
    "id": "main-home",
    "name": "Main Residence",
    "kind": "primary_residence",
    "owner": "Alex",
    "purchaseDate": "2022-01-15",
    "primaryResidenceStartDate": "2022-01-15",
    "primaryResidenceEndDate": "2026-06-15",
    "purchasePrice": {"currency": "USD", "amount": "350000.00"}
  }
}
JSON
./planfi --db "$db" --json ops save-insurance-policy <<'JSON'
{
  "effectiveAt": "2026-01-01",
  "payload": {
    "id": "umb-port",
    "kind": "umbrella",
    "carrier": "Shield Mutual",
    "policyNumber": "UMB-1001",
    "employerSponsored": false,
    "insuredEntityId": "alex",
    "ownerEntityId": "alex",
    "coverageAmount": {"currency": "USD", "amount": "500000.00"},
    "deductible": {"currency": "USD", "amount": "0.00"},
    "annualPremium": {"currency": "USD", "amount": "320.00"},
    "renewalDate": "2027-01-01"
  }
}
JSON
./planfi --db "$db" --json ops save-insurance-policy <<'JSON'
{
  "effectiveAt": "2026-01-01",
  "payload": {
    "id": "umb-emp",
    "kind": "umbrella",
    "carrier": "Employer Group Excess",
    "policyNumber": "UMB-EMP-1002",
    "employerSponsored": true,
    "insuredEntityId": "alex",
    "ownerEntityId": "alex",
    "coverageAmount": {"currency": "USD", "amount": "500000.00"},
    "deductible": {"currency": "USD", "amount": "0.00"},
    "annualPremium": {"currency": "USD", "amount": "0.00"},
    "renewalDate": "2027-01-01"
  }
}
JSON
```

Next, save Revision 1 of the singleton `HouseholdMandate/v1` (effective `2026-01-01`), verify fail-closed validation on non-`10000`-bps allocation totals, inverted cash reserve targets, and BIP-39 secret phrases inside `familyPriorities`, save Revision 2 (effective `2026-06-01`) with optimistic locking, and verify bi-temporal `asOf` reads:

```sh
# 2. Save HouseholdMandate rev 1 (effective 2026-01-01).
./planfi --db "$db" --json ops save-household-mandate <<'JSON'
{
  "effectiveAt": "2026-01-01",
  "actorEntityId": "alex",
  "payload": {
    "cashReserveFloor": {"currency": "USD", "amount": "15000.00"},
    "cashReserveTarget": {"currency": "USD", "amount": "25000.00"},
    "monthlyInvestTarget": {"currency": "USD", "amount": "2000.00"},
    "allocationTargets": [
      {"assetClass": "us_equity", "targetBps": 6000, "bandBps": 500},
      {"assetClass": "bonds", "targetBps": 4000, "bandBps": 300}
    ],
    "maxSingleStockBps": 1000,
    "minUmbrellaCoverageRatioBps": 10000,
    "taxPriorityOrder": ["emergency_cash", "401k_match", "hsa", "401k_max", "taxable_brokerage"],
    "alertMaterialityUsd": {"currency": "USD", "amount": "500.00"},
    "familyPriorities": ["Maintain liquid cash reserve before brokerage sweeps"]
  }
}
JSON

# Verify fail-closed validation on 9999 bps, target < floor, and BIP-39 secret material.
if ./planfi --db "$db" --json ops save-household-mandate <<'JSON'
{
  "effectiveAt": "2026-06-01",
  "expectedRevision": "1",
  "payload": {
    "cashReserveFloor": {"currency": "USD", "amount": "20000.00"},
    "cashReserveTarget": {"currency": "USD", "amount": "30000.00"},
    "monthlyInvestTarget": {"currency": "USD", "amount": "2500.00"},
    "allocationTargets": [
      {"assetClass": "us_equity", "targetBps": 6000, "bandBps": 500},
      {"assetClass": "bonds", "targetBps": 3999, "bandBps": 300}
    ],
    "maxSingleStockBps": 1000,
    "minUmbrellaCoverageRatioBps": 15000,
    "taxPriorityOrder": ["401k_match", "hsa", "401k_max"],
    "alertMaterialityUsd": {"currency": "USD", "amount": "500.00"},
    "familyPriorities": []
  }
}
JSON
then
  echo "Expected PlanFi to reject 9999-bps allocationTargets" >&2
  exit 1
fi

if ./planfi --db "$db" --json ops save-household-mandate <<'JSON'
{
  "effectiveAt": "2026-06-01",
  "expectedRevision": "1",
  "payload": {
    "cashReserveFloor": {"currency": "USD", "amount": "20000.00"},
    "cashReserveTarget": {"currency": "USD", "amount": "19999.99"},
    "monthlyInvestTarget": {"currency": "USD", "amount": "2500.00"},
    "allocationTargets": [
      {"assetClass": "us_equity", "targetBps": 6000, "bandBps": 500},
      {"assetClass": "bonds", "targetBps": 4000, "bandBps": 300}
    ],
    "maxSingleStockBps": 1000,
    "minUmbrellaCoverageRatioBps": 15000,
    "taxPriorityOrder": ["401k_match", "hsa", "401k_max"],
    "alertMaterialityUsd": {"currency": "USD", "amount": "500.00"},
    "familyPriorities": []
  }
}
JSON
then
  echo "Expected PlanFi to reject cashReserveTarget < cashReserveFloor" >&2
  exit 1
fi

if ./planfi --db "$db" --json ops save-household-mandate <<'JSON'
{
  "effectiveAt": "2026-06-01",
  "expectedRevision": "1",
  "payload": {
    "cashReserveFloor": {"currency": "USD", "amount": "20000.00"},
    "cashReserveTarget": {"currency": "USD", "amount": "30000.00"},
    "monthlyInvestTarget": {"currency": "USD", "amount": "2500.00"},
    "allocationTargets": [
      {"assetClass": "us_equity", "targetBps": 6000, "bandBps": 500},
      {"assetClass": "bonds", "targetBps": 4000, "bandBps": 300}
    ],
    "maxSingleStockBps": 1000,
    "minUmbrellaCoverageRatioBps": 15000,
    "taxPriorityOrder": ["401k_match", "hsa", "401k_max"],
    "alertMaterialityUsd": {"currency": "USD", "amount": "500.00"},
    "familyPriorities": ["abandon ability able about above absent absorb abstract absurd abuse access accident"]
  }
}
JSON
then
  echo "Expected PlanFi to reject BIP-39 secret material in familyPriorities" >&2
  exit 1
fi

# 3. Update to rev 2 (effective 2026-06-01) and verify bi-temporal asOf resolution.
./planfi --db "$db" --json ops save-household-mandate <<'JSON'
{
  "effectiveAt": "2026-06-01",
  "expectedRevision": "1",
  "actorEntityId": "alex",
  "payload": {
    "cashReserveFloor": {"currency": "USD", "amount": "20000.00"},
    "cashReserveTarget": {"currency": "USD", "amount": "30000.00"},
    "monthlyInvestTarget": {"currency": "USD", "amount": "2500.00"},
    "allocationTargets": [
      {"assetClass": "us_equity", "targetBps": 6000, "bandBps": 500},
      {"assetClass": "bonds", "targetBps": 4000, "bandBps": 300}
    ],
    "maxSingleStockBps": 1000,
    "minUmbrellaCoverageRatioBps": 15000,
    "taxPriorityOrder": ["401k_match", "hsa", "401k_max"],
    "alertMaterialityUsd": {"currency": "USD", "amount": "500.00"},
    "familyPriorities": ["Protect $20k cash floor", "Cap single-stock exposure at 10%"]
  }
}
JSON
./planfi --db "$db" --json ops get-household-mandate <<'JSON'
{"asOf":"2026-05-15"}
JSON
./planfi --db "$db" --json ops get-household-mandate <<'JSON'
{}
JSON
```

Now evaluate all five canonical compliance rules with `ops evaluate-mandate` before and after supplying `realEstateMarketValues`, exercise optional default hydration and 100% explicit-override precedence across all five advisor operations, and inspect `household-state`, `audit-log`, and `archive-household-mandate`:

```sh
# 4. Evaluate before supplying main-home market value (umbrella_coverage stays incomplete).
./planfi --db "$db" --json ops evaluate-mandate <<'JSON'
{
  "asOf": "2026-06-15",
  "excludeDiversifiedSymbols": ["VTI", "BND"]
}
JSON

# 5. Supply main-home market value ($400,000.00) -> complete=true across all 5 rules.
./planfi --db "$db" --json ops evaluate-mandate <<'JSON'
{
  "asOf": "2026-06-15",
  "realEstateMarketValues": {"main-home": {"currency": "USD", "amount": "400000.00"}},
  "excludeDiversifiedSymbols": ["VTI", "BND"]
}
JSON

# 6. Advisor default hydration vs 100% explicit-override precedence across all 5 ops.
./planfi --db "$db" --json ops month-end-sweep-review <<'JSON'
{"month":"2026-05","throughDate":"2026-06-15","shareBps":5000,"accountId":"taxable-a"}
JSON
./planfi --db "$db" --json ops month-end-sweep-review <<'JSON'
{"month":"2026-05","throughDate":"2026-06-15","reserveFloor":{"currency":"USD","amount":"0.00"},"shareBps":5000,"accountId":"taxable-a"}
JSON

./planfi --db "$db" --json ops rebalance-with-accounts <<'JSON'
{"accountIds":["taxable-a","taxable-b"],"filingStatus":"single","ordinaryTaxableIncome":{"currency":"USD","amount":"120000.00"}}
JSON
./planfi --db "$db" --json ops rebalance-with-accounts <<'JSON'
{"accountIds":["taxable-a","taxable-b"],"filingStatus":"single","ordinaryTaxableIncome":{"currency":"USD","amount":"120000.00"},"targets":[{"assetClass":"us_equity","targetPct":0.6},{"assetClass":"bonds","targetPct":0.4}],"rebalanceBandPct":0.05}
JSON

./planfi --db "$db" --json ops assess-household-risk <<'JSON'
{
  "asOf": "2026-06-15",
  "realEstateMarketValues": {"main-home": {"currency": "USD", "amount": "400000.00"}},
  "annualHouseholdIncomeUsd": {"currency": "USD", "amount": "180000.00"},
  "baselineMonthlySpendUsd": {"currency": "USD", "amount": "5000.00"},
  "excludeDiversifiedSymbols": ["VTI", "BND"]
}
JSON

./planfi --db "$db" --json ops household-opportunity-brief <<'JSON'
{
  "asOf": "2026-06-15",
  "householdRisk": {
    "realEstateMarketValues": {"main-home": {"currency": "USD", "amount": "400000.00"}},
    "annualHouseholdIncomeUsd": {"currency": "USD", "amount": "180000.00"},
    "baselineMonthlySpendUsd": {"currency": "USD", "amount": "5000.00"},
    "excludeDiversifiedSymbols": ["VTI", "BND"]
  }
}
JSON

./planfi --db "$db" --json ops check-paycheck-pace <<'JSON'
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
          "hasTrueUp": false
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

# 7. Verify household-state digest, 14th audit-log domain, and archive tombstone.
./planfi --db "$db" --json ops household-state <<'JSON'
{}
JSON
./planfi --db "$db" --json ops audit-log <<'JSON'
{"targetRef":{"domain":"household-mandate","keyParts":["default"]}}
JSON
./planfi --db "$db" --json ops archive-household-mandate <<'JSON'
{"effectiveAt":"2026-07-01","expectedRevision":"2","actorEntityId":"alex"}
JSON
```

With `main-home` valued at `$400,000.00` (net worth `$517,999.99`, required `1.50x` umbrella `$776,999.99`), `ops evaluate-mandate` returns `complete: true` across all five canonical rules in one read-only snapshot:

```json
{
  "apiVersion": 1,
  "ok": true,
  "result": {
    "asOf": "2026-06-15",
    "month": "2026-06",
    "mandateRevision": "2",
    "mandateEffectiveAt": "2026-06-01",
    "alertMaterialityUsd": {"currency": "USD", "amount": "500.00"},
    "overallStatus": "breach",
    "complete": true,
    "summary": {
      "totalRules": 5,
      "passCount": 0,
      "warnCount": 2,
      "breachCount": 3,
      "incompleteCount": 0,
      "notApplicableCount": 0,
      "materialBreachCount": 1,
      "materialWarnCount": 2
    },
    "rules": [
      {
        "ruleId": "cash_reserve",
        "status": "breach",
        "material": false,
        "observedUsd": {"status": "known", "value": {"currency": "USD", "amount": "19999.99"}},
        "targetUsd": {"status": "known", "value": {"currency": "USD", "amount": "20000.00"}},
        "varianceUsd": {"status": "known", "value": {"currency": "USD", "amount": "-0.01"}},
        "secondaryVarianceUsd": {"status": "known", "value": {"currency": "USD", "amount": "-10000.01"}}
      },
      {
        "ruleId": "monthly_invest_target",
        "status": "warn",
        "material": true,
        "observedUsd": {"status": "known", "value": {"currency": "USD", "amount": "1500.00"}},
        "targetUsd": {"status": "known", "value": {"currency": "USD", "amount": "2500.00"}},
        "varianceUsd": {"status": "known", "value": {"currency": "USD", "amount": "-1000.00"}}
      },
      {
        "ruleId": "allocation_targets",
        "status": "breach",
        "material": true,
        "subjectRef": "bonds",
        "observedUsd": {"status": "known", "value": {"currency": "USD", "amount": "34990.00"}},
        "targetUsd": {"status": "known", "value": {"currency": "USD", "amount": "39200.00"}},
        "varianceUsd": {"status": "known", "value": {"currency": "USD", "amount": "-4210.00"}},
        "observedBps": 3570,
        "targetBps": 4000,
        "varianceBps": -430
      },
      {
        "ruleId": "max_single_stock",
        "status": "breach",
        "material": false,
        "subjectRef": "ACME",
        "observedUsd": {"status": "known", "value": {"currency": "USD", "amount": "10010.00"}},
        "targetUsd": {"status": "known", "value": {"currency": "USD", "amount": "10000.00"}},
        "varianceUsd": {"status": "known", "value": {"currency": "USD", "amount": "10.00"}},
        "observedBps": 1001,
        "targetBps": 1000,
        "varianceBps": 1
      },
      {
        "ruleId": "umbrella_coverage",
        "status": "warn",
        "material": true,
        "observedUsd": {"status": "known", "value": {"currency": "USD", "amount": "500000.00"}},
        "targetUsd": {"status": "known", "value": {"currency": "USD", "amount": "776999.99"}},
        "varianceUsd": {"status": "known", "value": {"currency": "USD", "amount": "-276999.99"}},
        "observedBps": 9653,
        "targetBps": 15000,
        "varianceBps": -5347,
        "diagnostics": [{"code": "employer_sponsored_umbrella_dependency"}]
      }
    ]
  }
}
```

**Offline and non-execution limits:** PlanFi persists `HouseholdMandate/v1` and runs `evaluate-mandate` plus advisor default hydration 100% offline. It never executes automated brokerage trades or ACH bank transfers, never parses natural-language or LLM policy prose inside Go, never mutates stored household state on reads (`h.db.View` only), and never fabricates missing liquid deposit cash, unitemized brokerage holdings, missing equity quotes, or unvalued real estate market values.
