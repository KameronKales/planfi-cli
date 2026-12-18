# Audit insurance policies and deterministic household risk

This walkthrough creates a temporary synthetic SQLite household offline, checks zero-policy backward compatibility in `ops household-opportunity-brief`, records portable and employer-sponsored insurance policies (`InsurancePolicy`) linked to C1 entities and a recurring Budget premium (without double-counting cash flow), confirms fail-closed rejection on invalid beneficiary basis points and BIP-39 secret material, runs `ops assess-household-risk` before and after supplying a real estate market value (umbrella liability gap, 24-month civil term-life expiry and portability gap, single-stock plus employer-equity concentration bps, and exact-cent job-loss emergency runway), and verifies DB-native `household_risk` activation in `ops household-opportunity-brief` and the 13th `insurance-policy` domain in `ops audit-log`.

```sh
set -eu
db="$(mktemp -d)/household-risk.sqlite"

# 1. Seed C1 household entities, liquid opening cash ($29,999.99), recurring Budget
#    expenses ($5,000.00/mo baseline; $4,000.00/mo cutting dining + travel), and income.
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2020-01-01","payload":{"id":"alex","kind":"person","displayName":"Alex Rivera"}}
JSON
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2020-01-01","payload":{"id":"sam","kind":"person","displayName":"Sam Rivera"}}
JSON
./planfi --db "$db" --json ops set-opening-cash <<'JSON'
{"date":"2026-01-01","amount":{"currency":"USD","amount":"29999.99"}}
JSON
./planfi --db "$db" --json ops save-entry <<'JSON'
{"entry":{"id":"housing","name":"Housing","kind":"expense","amount":{"currency":"USD","amount":"3000.00"},"frequency":"monthly","startDate":"2025-01-01"}}
JSON
./planfi --db "$db" --json ops save-entry <<'JSON'
{"entry":{"id":"groceries","name":"Groceries","kind":"expense","amount":{"currency":"USD","amount":"800.00"},"frequency":"monthly","startDate":"2025-01-01"}}
JSON
./planfi --db "$db" --json ops save-entry <<'JSON'
{"entry":{"id":"term-prem","name":"Term Life Premium","kind":"expense","amount":{"currency":"USD","amount":"2400.00"},"frequency":"annual","startDate":"2025-01-01"}}
JSON
./planfi --db "$db" --json ops save-entry <<'JSON'
{"entry":{"id":"dining","name":"Dining","kind":"expense","category":"dining","amount":{"currency":"USD","amount":"600.00"},"frequency":"monthly","startDate":"2025-01-01"}}
JSON
./planfi --db "$db" --json ops save-entry <<'JSON'
{"entry":{"id":"travel","name":"Travel","kind":"expense","category":"travel","amount":{"currency":"USD","amount":"1200.00"},"frequency":"quarterly","startDate":"2025-01-01"}}
JSON
./planfi --db "$db" --json ops save-entry <<'JSON'
{"entry":{"id":"salary","name":"Salary","kind":"income","amount":{"currency":"USD","amount":"15000.00"},"frequency":"monthly","startDate":"2025-01-01"}}
JSON

# 2. Seed brokerage holdings ($800k: ACME $100k + VTI $700k), employer equity grants
#    (1,000 vested + 1,000 unvested RSUs, 1,000 ITM ISOs @ $80, 500 underwater ISOs @ $250),
#    dated ACME quote ($150.00), OtherAsset ($100k), mortgage ($400k), and primary home.
./planfi --db "$db" --json ops save-investment-account <<'JSON'
{
  "account": {
    "id": "taxable-main",
    "name": "Taxable Brokerage",
    "owners": ["Alex"],
    "institution": "Vanguard",
    "kind": "brokerage",
    "asOf": "2026-06-15",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "800000.00"}},
    "holdings": [
      {"name": "Acme Corp", "symbol": "ACME", "value": {"currency": "USD", "amount": "100000.00"}},
      {"name": "Vanguard Total Stock", "symbol": "VTI", "value": {"currency": "USD", "amount": "700000.00"}}
    ]
  }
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
    "totalShares": 2000,
    "vestingSchedule": [
      {"id": "tr-1", "vestDate": "2025-06-01", "shares": 1000},
      {"id": "tr-2", "vestDate": "2027-06-01", "shares": 1000}
    ]
  }
}
JSON
./planfi --db "$db" --json ops save-equity-grant <<'JSON'
{
  "grant": {
    "id": "acme-iso",
    "kind": "iso",
    "symbol": "ACME",
    "owner": "Alex",
    "employer": "Acme Corp",
    "grantDate": "2024-06-01",
    "totalShares": 1000,
    "strikePrice": {"currency": "USD", "amount": "80.00"},
    "expirationDate": "2034-06-01"
  }
}
JSON
./planfi --db "$db" --json ops save-equity-grant <<'JSON'
{
  "grant": {
    "id": "acme-iso-uw",
    "kind": "iso",
    "symbol": "ACME",
    "owner": "Alex",
    "employer": "Acme Corp",
    "grantDate": "2025-01-15",
    "totalShares": 500,
    "strikePrice": {"currency": "USD", "amount": "250.00"},
    "expirationDate": "2035-01-15"
  }
}
JSON
./planfi --db "$db" --json ops save-quotes <<'JSON'
{
  "items": [
    {
      "symbol": "ACME",
      "price": {"currency": "USD", "amount": "150.00"},
      "asOf": "2026-06-15T20:00:00Z",
      "source": "synthetic"
    }
  ]
}
JSON
./planfi --db "$db" --json ops save-other-asset <<'JSON'
{
  "effectiveAt": "2026-06-01",
  "payload": {
    "id": "art-1",
    "kind": "collectible",
    "name": "Appraised Fine Art",
    "valuationUsd": {"currency": "USD", "amount": "100000.00"},
    "valuedAsOf": "2026-06-01"
  }
}
JSON
./planfi --db "$db" --json ops save-lender-loan <<'JSON'
{
  "id": "main-mtg",
  "date": "2022-01-15",
  "principal": {"currency": "USD", "amount": "400000.00"}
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
    "purchasePrice": {"currency": "USD", "amount": "450000.00"},
    "lenderLoanId": "main-mtg"
  }
}
JSON

# 3. With zero policies saved, household-opportunity-brief preserves backward
#    compatibility: sections[11] (household_risk) reports insufficient_input/not_configured.
./planfi --db "$db" --json ops household-opportunity-brief <<'JSON'
{"asOf":"2026-06-15"}
JSON
```

Next, save the household's portable and employer-sponsored insurance policies (`umb-1`, `term-port` linked to Budget expense `term-prem` without double-counting, `term-emp`, `ltd-emp`, and expired `term-exp`), verify that invalid beneficiary basis points (`9999`) and secret material in `policyNumber` fail closed without persisting rows, and inspect the registry with `ops list-insurance-policies` and `ops get-insurance-policy`:

```sh
# 4. Save active portable, employer-sponsored, and expired insurance policies.
./planfi --db "$db" --json ops save-insurance-policy <<'JSON'
{
  "effectiveAt": "2026-01-01",
  "payload": {
    "id": "umb-1",
    "kind": "umbrella",
    "carrier": "Shield Mutual",
    "policyNumber": "UMB-1001",
    "employerSponsored": false,
    "insuredEntityId": "alex",
    "ownerEntityId": "alex",
    "coverageAmount": {"currency": "USD", "amount": "1000000.00"},
    "deductible": {"currency": "USD", "amount": "0.00"},
    "annualPremium": {"currency": "USD", "amount": "420.00"},
    "renewalDate": "2027-01-01"
  }
}
JSON
./planfi --db "$db" --json ops save-insurance-policy <<'JSON'
{
  "effectiveAt": "2026-01-01",
  "payload": {
    "id": "term-port",
    "kind": "term_life",
    "carrier": "Acme Life",
    "policyNumber": "TP-2001",
    "employerSponsored": false,
    "insuredEntityId": "alex",
    "ownerEntityId": "alex",
    "linkedExpenseId": "term-prem",
    "coverageAmount": {"currency": "USD", "amount": "1000000.00"},
    "deductible": {"currency": "USD", "amount": "0.00"},
    "annualPremium": {"currency": "USD", "amount": "2400.00"},
    "renewalDate": "2027-01-01",
    "termEndDate": "2028-06-15",
    "beneficiaries": {"primary": [{"entityId": "sam", "bps": 10000}]}
  }
}
JSON
./planfi --db "$db" --json ops save-insurance-policy <<'JSON'
{
  "effectiveAt": "2026-01-01",
  "payload": {
    "id": "term-emp",
    "kind": "term_life",
    "carrier": "Employer Group Life",
    "policyNumber": "TE-2002",
    "employerSponsored": true,
    "insuredEntityId": "alex",
    "ownerEntityId": "alex",
    "coverageAmount": {"currency": "USD", "amount": "800000.00"},
    "deductible": {"currency": "USD", "amount": "0.00"},
    "annualPremium": {"currency": "USD", "amount": "0.00"},
    "renewalDate": "2027-01-01",
    "termEndDate": "2035-12-31",
    "beneficiaries": {"primary": [{"entityId": "sam", "bps": 10000}]}
  }
}
JSON
./planfi --db "$db" --json ops save-insurance-policy <<'JSON'
{
  "effectiveAt": "2026-01-01",
  "payload": {
    "id": "ltd-emp",
    "kind": "disability",
    "carrier": "Employer Group LTD",
    "policyNumber": "LD-2003",
    "employerSponsored": true,
    "insuredEntityId": "alex",
    "ownerEntityId": "alex",
    "coverageAmount": {"currency": "USD", "amount": "96000.00"},
    "deductible": {"currency": "USD", "amount": "0.00"},
    "annualPremium": {"currency": "USD", "amount": "0.00"},
    "renewalDate": "2027-01-01"
  }
}
JSON
./planfi --db "$db" --json ops save-insurance-policy <<'JSON'
{
  "effectiveAt": "2025-01-01",
  "payload": {
    "id": "term-exp",
    "kind": "term_life",
    "carrier": "Legacy Life",
    "policyNumber": "TX-2004",
    "employerSponsored": false,
    "insuredEntityId": "alex",
    "ownerEntityId": "alex",
    "coverageAmount": {"currency": "USD", "amount": "500000.00"},
    "deductible": {"currency": "USD", "amount": "0.00"},
    "annualPremium": {"currency": "USD", "amount": "500.00"},
    "renewalDate": "2025-06-14",
    "termEndDate": "2026-06-14",
    "beneficiaries": {"primary": [{"entityId": "sam", "bps": 10000}]}
  }
}
JSON

# Verify fail-closed validation on non-10000 beneficiary bps and BIP-39 secret material.
if ./planfi --db "$db" --json ops save-insurance-policy <<'JSON'
{
  "effectiveAt": "2026-06-01",
  "payload": {
    "id": "bad-bps",
    "kind": "term_life",
    "carrier": "Acme Life",
    "policyNumber": "TP-9001",
    "employerSponsored": false,
    "insuredEntityId": "alex",
    "ownerEntityId": "alex",
    "coverageAmount": {"currency": "USD", "amount": "500000.00"},
    "deductible": {"currency": "USD", "amount": "0.00"},
    "annualPremium": {"currency": "USD", "amount": "400.00"},
    "renewalDate": "2026-06-01",
    "termEndDate": "2036-06-01",
    "beneficiaries": {"primary": [{"entityId": "sam", "bps": 9999}]}
  }
}
JSON
then
  echo "Expected PlanFi to reject 9999-bps primary beneficiaries" >&2
  exit 1
fi

if ./planfi --db "$db" --json ops save-insurance-policy <<'JSON'
{
  "effectiveAt": "2026-06-01",
  "payload": {
    "id": "bad-secret",
    "kind": "umbrella",
    "carrier": "Shield Mutual",
    "policyNumber": "abandon ability able about above absent absorb abstract absurd abuse access accident",
    "employerSponsored": false,
    "insuredEntityId": "alex",
    "ownerEntityId": "alex",
    "coverageAmount": {"currency": "USD", "amount": "1000000.00"},
    "deductible": {"currency": "USD", "amount": "0.00"},
    "annualPremium": {"currency": "USD", "amount": "420.00"},
    "renewalDate": "2027-01-01"
  }
}
JSON
then
  echo "Expected PlanFi to reject BIP-39 secret material in policyNumber" >&2
  exit 1
fi

./planfi --db "$db" --json ops list-insurance-policies <<'JSON'
{"employerSponsored":true}
JSON
./planfi --db "$db" --json ops get-insurance-policy <<'JSON'
{"id":"term-port"}
JSON
```

Now run `ops assess-household-risk` without `realEstateMarketValues` (verifying `umbrella.status: "incomplete"` with `missing_real_estate_valuation` instead of fabricating market value from `purchasePrice: $450,000.00`), then supply `realEstateMarketValues`, `excludeDiversifiedSymbols`, and `discretionaryCategories`, and verify `ops household-opportunity-brief` and `ops audit-log`:

```sh
# 5. Assess risk before supplying main-home market value (umbrella stays incomplete).
./planfi --db "$db" --json ops assess-household-risk <<'JSON'
{
  "asOf": "2026-06-15",
  "excludeDiversifiedSymbols": ["VTI"],
  "discretionaryCategories": ["dining", "travel"]
}
JSON

# 6. Supply main-home market value ($500,000.00) -> complete=true with exact-cent & exact-bps results.
./planfi --db "$db" --json ops assess-household-risk <<'JSON'
{
  "asOf": "2026-06-15",
  "realEstateMarketValues": {"main-home": {"currency": "USD", "amount": "500000.00"}},
  "excludeDiversifiedSymbols": ["VTI"],
  "discretionaryCategories": ["dining", "travel"]
}
JSON

# 7. Confirm DB-native household_risk activation in household-opportunity-brief (12th section)
#    and metadata-only provenance in audit-log (13th domain: insurance-policy).
./planfi --db "$db" --json ops household-opportunity-brief <<'JSON'
{
  "asOf": "2026-06-15",
  "householdRisk": {
    "realEstateMarketValues": {"main-home": {"currency": "USD", "amount": "500000.00"}},
    "excludeDiversifiedSymbols": ["VTI"],
    "discretionaryCategories": ["dining", "travel"]
  }
}
JSON
./planfi --db "$db" --json ops audit-log <<'JSON'
{"targetRef":{"domain":"insurance-policy","keyParts":["term-port"]}}
JSON
```

With `main-home` valued at `$500,000.00`, `ops assess-household-risk` returns `complete: true` across all four risk engines in one read-only snapshot:

```json
{
  "apiVersion": 1,
  "ok": true,
  "result": {
    "asOf": "2026-06-15",
    "complete": true,
    "umbrella": {
      "status": "ready",
      "netWorthUsd": {"status": "known", "value": {"currency": "USD", "amount": "1029999.99"}},
      "recommendedCoverageUsd": {"status": "known", "value": {"currency": "USD", "amount": "2000000.00"}},
      "rawNetWorthGapUsd": {"status": "known", "value": {"currency": "USD", "amount": "29999.99"}},
      "recommendedGapUsd": {"status": "known", "value": {"currency": "USD", "amount": "1000000.00"}}
    },
    "lifeAndExpiry": {
      "status": "ready",
      "expiryCutoffDate": "2028-06-15",
      "portableLifeCoverageUsd": {"currency": "USD", "amount": "1000000.00"},
      "employerSponsoredLifeCoverageUsd": {"currency": "USD", "amount": "800000.00"},
      "totalLifeCoverageGapUsd": {"status": "known", "value": {"currency": "USD", "amount": "0.00"}},
      "portableLifeCoverageGapUsd": {"status": "known", "value": {"currency": "USD", "amount": "800000.00"}}
    },
    "concentration": {
      "status": "ready",
      "totalPortfolioDenominatorUsd": {"status": "known", "value": {"currency": "USD", "amount": "1020000.00"}},
      "employerEquityConcentrationBps": 3137,
      "settledGrantSharesExcluded": 1000
    },
    "jobLossRunway": {
      "status": "ready",
      "baselineMonthlySpendUsd": {"status": "known", "value": {"currency": "USD", "amount": "5000.00"}},
      "reducedMonthlySpendUsd": {"status": "known", "value": {"currency": "USD", "amount": "4000.00"}},
      "baselineFullMonths": 5,
      "baselineRunwayMonthsHundredths": 600,
      "baselineShortfallUsd": {"status": "known", "value": {"currency": "USD", "amount": "0.01"}},
      "meetsBaselineTarget": false,
      "reducedFullMonths": 7,
      "reducedRunwayMonthsHundredths": 750,
      "meetsReducedTarget": true,
      "lapsedEmployerLifeCoverageUsd": {"currency": "USD", "amount": "800000.00"},
      "lapsedEmployerDisabilityAnnualBenefitUsd": {"currency": "USD", "amount": "96000.00"}
    }
  }
}
```

In `ops household-opportunity-brief`, `sections[11]` (`household_risk`) reports `status: "ready"`, `opportunityCount: 5`, and `headlineMetric: emergency_runway_shortfall $0.01`, emitting `household_risk:emergency_runway_shortfall` at Priority Rank 1 (`liquidity_risk`) and `term_life_expiring` (`$1,000,000.00`), `life_coverage_gap` (`$800,000.00`), `umbrella_liability_gap` (`$1,000,000.00`), and `equity_concentration:ACME` (`$320,000.00`) in deterministic Priority Rank 6 (`risk_protection`) order.

**Offline and non-underwriting limits:** PlanFi evaluates household-supplied insurance metadata, observed balances, and configurable planning thresholds 100% offline. It never contacts carrier quoting or underwriting APIs, never calculates actuarial mortality or health-class pricing, never posts or double-counts `annualPremium` inside Budget or Invest forecasts (exact `$0.00` replay delta), and never fabricates missing real estate market values, equity quotes, household income, or liquid deposit cash.
