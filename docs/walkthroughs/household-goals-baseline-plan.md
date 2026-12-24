# Model household goals, life events, and a maintained baseline plan

This walkthrough creates a temporary synthetic SQLite household offline and exercises the complete C10 workflow across all 15 `goals` operations (`save-household-goal`, `get-household-goal`, `list-household-goals`, `archive-household-goal`, `save-life-event`, `get-life-event`, `list-life-events`, `archive-life-event`, `compose-life-events`, `save-baseline-plan`, `get-baseline-plan`, `list-baseline-plan-revisions`, `archive-baseline-plan`, `evaluate-baseline-plan`, and `evaluate-goal-feasibility`), plus cross-domain integration with `evaluate-mandate` (`goalAlignment`), `household-opportunity-brief` (section 13 `goal_feasibility`), C6 `ChangeProposal` governance, 24-domain `audit-log`, and default read-only `planfi mcp`.

```sh
set -eu
work="$(mktemp -d)"
db="$work/goals-demo.sqlite"

# 1. Seed synthetic household entities, observed cash ($25,000.00), and observed investment accounts
#    (brok-joint $100,000.00, edu-529-maya $30,000.00, 401k-pat $200,000.00).
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2026-01-01","payload":{"id":"pat","kind":"person","displayName":"Pat"}}
JSON
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2026-01-01","payload":{"id":"sam","kind":"person","displayName":"Sam"}}
JSON
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2026-01-01","payload":{"id":"child-maya","kind":"person","displayName":"Maya"}}
JSON

cash_rev="$(./planfi --db "$db" --json ops set-opening-cash <<'JSON' | sed -n 's/.*"revision":"\([^"]*\)".*/\1/p'
{"date":"2026-06-30","amount":{"currency":"USD","amount":"25000.00"}}
JSON
)"

./planfi --db "$db" --json ops save-investment-account <<'JSON'
{"account":{"id":"brok-joint","name":"Joint Brokerage","owners":["pat","sam"],"institution":"Example Brokerage","kind":"brokerage","asOf":"2026-06-30","balance":{"status":"known","value":{"currency":"USD","amount":"100000.00"}}}}
JSON
./planfi --db "$db" --json ops save-investment-account <<'JSON'
{"account":{"id":"edu-529-maya","name":"Maya 529 Plan","owners":["pat"],"institution":"Example 529","kind":"529","asOf":"2026-06-30","balance":{"status":"known","value":{"currency":"USD","amount":"30000.00"}}}}
JSON
./planfi --db "$db" --json ops save-investment-account <<'JSON'
{"account":{"id":"401k-pat","name":"Pat 401(k)","owners":["pat"],"institution":"Example Workplace","kind":"401k","asOf":"2026-06-30","balance":{"status":"known","value":{"currency":"USD","amount":"200000.00"}}}}
JSON

# 2. Persist 4 competing goals in canonical priority order:
#    - goal-emergency (essential rank 1): $30,000.00 immediate target from budget_cash
#    - goal-retirement (essential rank 2): $600,000.00 by 2036-06-30 from 401k-pat + $1,500.00/mo
#    - goal-education (important rank 1): $115,000.00 by 2031-06-30 from edu-529-maya (100%) + brok-joint (40%)
#    - goal-home-down-payment (important rank 2): $120,000.00 by 2028-06-30 requesting brok-joint 80% (capped to 60%)
./planfi --db "$db" --json ops save-household-goal <<'JSON'
{
  "effectiveAt": "2026-05-01",
  "payload": {
    "id": "goal-emergency",
    "name": "Emergency Reserve",
    "category": "emergency_reserve",
    "status": "active",
    "priority": "essential",
    "priorityRank": 1,
    "cadence": "one_time",
    "targetAmount": {"status": "known", "value": {"currency": "USD", "amount": "30000.00"}},
    "targetAmountBasis": "nominal",
    "flexibility": {"amountFlexibility": "fixed", "timingFlexibility": "fixed"},
    "ownerEntityIds": ["pat", "sam"],
    "fundingSources": [
      {"sourceKind": "budget_cash", "sourceRef": "household-cash", "allocationBps": 10000, "plannedMonthlyContribution": {"currency": "USD", "amount": "0.00"}}
    ]
  }
}
JSON
./planfi --db "$db" --json ops save-household-goal <<'JSON'
{
  "effectiveAt": "2026-05-01",
  "payload": {
    "id": "goal-retirement",
    "name": "Core Retirement Nest Egg",
    "category": "retirement",
    "status": "active",
    "priority": "essential",
    "priorityRank": 2,
    "cadence": "one_time",
    "targetAmount": {"status": "known", "value": {"currency": "USD", "amount": "600000.00"}},
    "targetAmountBasis": "nominal",
    "targetDate": "2036-06-30",
    "flexibility": {"amountFlexibility": "fixed", "timingFlexibility": "flexible_years", "maxDelayMonths": 24},
    "ownerEntityIds": ["pat", "sam"],
    "fundingSources": [
      {"sourceKind": "investment_account", "sourceRef": "401k-pat", "allocationBps": 10000, "plannedMonthlyContribution": {"currency": "USD", "amount": "1500.00"}}
    ]
  }
}
JSON
./planfi --db "$db" --json ops save-household-goal <<'JSON'
{
  "effectiveAt": "2026-05-01",
  "payload": {
    "id": "goal-education",
    "name": "Maya College Fund",
    "category": "education",
    "status": "active",
    "priority": "important",
    "priorityRank": 1,
    "cadence": "one_time",
    "targetAmount": {"status": "known", "value": {"currency": "USD", "amount": "115000.00"}},
    "targetAmountBasis": "nominal",
    "targetDate": "2031-06-30",
    "flexibility": {"amountFlexibility": "flexible", "minAcceptableAmount": {"currency": "USD", "amount": "105000.00"}, "timingFlexibility": "fixed"},
    "ownerEntityIds": ["pat", "sam"],
    "beneficiaryEntityIds": ["child-maya"],
    "fundingSources": [
      {"sourceKind": "investment_account", "sourceRef": "edu-529-maya", "allocationBps": 10000, "plannedMonthlyContribution": {"currency": "USD", "amount": "200.00"}},
      {"sourceKind": "investment_account", "sourceRef": "brok-joint", "allocationBps": 4000, "plannedMonthlyContribution": {"currency": "USD", "amount": "0.00"}}
    ]
  }
}
JSON
./planfi --db "$db" --json ops save-household-goal <<'JSON'
{
  "effectiveAt": "2026-05-01",
  "payload": {
    "id": "goal-home-down-payment",
    "name": "Home Down Payment",
    "category": "home_purchase",
    "status": "active",
    "priority": "important",
    "priorityRank": 2,
    "cadence": "one_time",
    "targetAmount": {"status": "known", "value": {"currency": "USD", "amount": "120000.00"}},
    "targetAmountBasis": "nominal",
    "targetDate": "2028-06-30",
    "flexibility": {"amountFlexibility": "fixed", "timingFlexibility": "flexible_months", "maxDelayMonths": 12},
    "ownerEntityIds": ["pat", "sam"],
    "fundingSources": [
      {"sourceKind": "investment_account", "sourceRef": "brok-joint", "allocationBps": 8000, "plannedMonthlyContribution": {"currency": "USD", "amount": "1800.00"}}
    ]
  }
}
JSON

# Inspect saved goals with list-household-goals and get-household-goal.
./planfi --db "$db" --json ops list-household-goals <<'JSON'
{"asOf":"2026-06-30"}
JSON
./planfi --db "$db" --json ops get-household-goal <<'JSON'
{"id":"goal-education","asOf":"2026-06-30"}
JSON
```

Next, save structured life events (`ev-parental-leave` for a 6-month capacity shock and `ev-prop-sale` demonstrating capital-gain tax non-fabrication), compose monthly deltas via `ops compose-life-events`, and persist the maintained `BaselineFinancialPlan` separating observation bindings from forward assumptions:

```sh
# 3. Record hypothetical life events and inspect deterministic monthly composition.
./planfi --db "$db" --json ops save-life-event <<'JSON'
{
  "effectiveAt": "2026-05-01",
  "payload": {
    "id": "ev-parental-leave",
    "name": "Six-Month Parental Leave",
    "kind": "parental_leave",
    "status": "hypothetical",
    "eventDate": "2026-07-01",
    "endDate": "2026-12-31",
    "impacts": {
      "monthlyIncomeDelta": {"status": "known", "value": {"currency": "USD", "amount": "-3000.00"}},
      "monthlyExpenseDelta": {"status": "known", "value": {"currency": "USD", "amount": "500.00"}},
      "taxTreatment": "not_applicable"
    }
  }
}
JSON
./planfi --db "$db" --json ops save-life-event <<'JSON'
{
  "effectiveAt": "2026-05-01",
  "payload": {
    "id": "ev-prop-sale",
    "name": "Sell Rental Condo",
    "kind": "property_sale",
    "status": "hypothetical",
    "eventDate": "2027-06-30",
    "impacts": {
      "oneTimeCashFlow": {"status": "known", "value": {"currency": "USD", "amount": "80000.00"}},
      "taxTreatment": "capital_gain"
    }
  }
}
JSON
./planfi --db "$db" --json ops list-life-events <<'JSON'
{"asOf":"2026-06-30"}
JSON
./planfi --db "$db" --json ops get-life-event <<'JSON'
{"id":"ev-parental-leave","asOf":"2026-06-30"}
JSON
./planfi --db "$db" --json ops compose-life-events <<'JSON'
{"asOf":"2026-06-30","eventIds":["ev-parental-leave"],"includeStatuses":["hypothetical"],"horizonMonths":12}
JSON

# 4. Persist the maintained BaselineFinancialPlan ("default") and evaluate its revision-linked receipt.
./planfi --db "$db" --json ops save-baseline-plan <<'JSON'
{
  "effectiveAt": "2026-05-01",
  "payload": {
    "id": "default",
    "name": "Household Primary Baseline Plan",
    "status": "active",
    "bindings": {
      "budgetCashMode": "live_budget_cash",
      "bindAllActiveInvestmentAccounts": true,
      "bindAllActiveLoans": true,
      "bindAllActiveProperties": true,
      "bindAllActiveOtherAssets": true,
      "bindAllActiveGoals": true,
      "bindAllPlannedLifeEvents": true,
      "incomeSource": "assumption_only",
      "expenseSource": "assumption_only"
    },
    "assumptions": {
      "assumptionsReviewedAt": "2026-05-01",
      "maxAssumptionAgeDays": 180,
      "maxObservationAgeDays": 45,
      "horizonMonths": 120,
      "inflationBps": 250,
      "expectedReturnsBps": {
        "cashBps": 300,
        "taxableBrokerageBps": 600,
        "taxDeferredBps": 600,
        "education529Bps": 600
      },
      "assumedMonthlyIncome": {"currency": "USD", "amount": "14000.00"},
      "assumedMonthlyExpenses": {"currency": "USD", "amount": "9000.00"},
      "assumedMonthlyDebtService": {"currency": "USD", "amount": "1000.00"},
      "effectiveTaxRateBps": 2200,
      "filingStatus": "married_joint"
    }
  }
}
JSON
./planfi --db "$db" --json ops get-baseline-plan <<'JSON'
{"planId":"default","asOf":"2026-06-30"}
JSON
./planfi --db "$db" --json ops list-baseline-plan-revisions <<'JSON'
{"planId":"default"}
JSON
./planfi --db "$db" --json ops evaluate-baseline-plan <<'JSON'
{"asOf":"2026-06-30"}
JSON
```

Now evaluate competing goal feasibility across baseline, parental-leave shock, unknown-tax non-fabrication, `-200 bps` return sensitivity, observation refresh (leaving `planRevision: "1"` and `assumptionsDigest` byte-for-byte identical), and the exact `180`- vs `181`-day assumption staleness boundary:

```sh
# 5. Evaluate competing goals (Case 1), parental-leave shock (Case 2), tax non-fabrication (2B),
#    and -200 bps return sensitivity (Case 3A).
./planfi --db "$db" --json ops evaluate-goal-feasibility <<'JSON'
{"asOf":"2026-06-30"}
JSON
./planfi --db "$db" --json ops evaluate-goal-feasibility <<'JSON'
{"asOf":"2026-06-30","hypotheticalLifeEventIds":["ev-parental-leave"]}
JSON
./planfi --db "$db" --json ops evaluate-goal-feasibility <<'JSON'
{"asOf":"2026-06-30","hypotheticalLifeEventIds":["ev-prop-sale"]}
JSON
./planfi --db "$db" --json ops evaluate-goal-feasibility <<'JSON'
{"asOf":"2026-06-30","assumptionSensitivity":{"returnDeltaBps":-200}}
JSON

# 6. Exact staleness boundary: 2026-10-28 (180 days -> fresh) vs 2026-10-29 (181 days -> stale_assumptions).
./planfi --db "$db" --json ops evaluate-goal-feasibility <<'JSON'
{"asOf":"2026-10-28"}
JSON
./planfi --db "$db" --json ops evaluate-goal-feasibility <<'JSON'
{"asOf":"2026-10-29"}
JSON

# 7. Refresh authoritative balances (cash $25k -> $30k, 401k-pat $200k -> $215k):
#    goal-emergency flips to "funded" and goal-retirement rises to $636,989.36 while
#    BaselineFinancialPlan stays at revision "1" with an identical assumptionsDigest.
printf '{"date":"2026-06-30","revision":"%s","amount":{"currency":"USD","amount":"30000.00"}}\n' "$cash_rev" \
  | ./planfi --db "$db" --json ops set-opening-cash
./planfi --db "$db" --json ops save-investment-account <<'JSON'
{"revision":"1","account":{"id":"401k-pat","name":"Pat 401(k)","owners":["pat"],"institution":"Example Workplace","kind":"401k","asOf":"2026-06-30","balance":{"status":"known","value":{"currency":"USD","amount":"215000.00"}}}}
JSON
./planfi --db "$db" --json ops evaluate-goal-feasibility <<'JSON'
{"asOf":"2026-06-30"}
JSON
```

Finally, verify cross-domain wiring across `evaluate-mandate` (`goalAlignment`), `household-opportunity-brief` (`sections[12]` = `goal_feasibility`), C6 `ChangeProposal` atomic staging/commit + `audit-log`, archival tombstones, and default read-only `planfi mcp`:

```sh
# 8. Cross-domain integration: HouseholdMandate.goalAlignment and OpportunityBrief section 13.
./planfi --db "$db" --json ops save-household-mandate <<'JSON'
{
  "effectiveAt": "2026-01-01",
  "payload": {
    "cashReserveFloor": {"currency": "USD", "amount": "15000.00"},
    "cashReserveTarget": {"currency": "USD", "amount": "30000.00"},
    "monthlyInvestTarget": {"currency": "USD", "amount": "2500.00"},
    "allocationTargets": [{"assetClass": "us_equity", "targetBps": 10000, "bandBps": 500}],
    "maxSingleStockBps": 1000,
    "minUmbrellaCoverageRatioBps": 0,
    "taxPriorityOrder": ["emergency_cash", "401k_match", "529", "taxable_brokerage"],
    "alertMaterialityUsd": {"currency": "USD", "amount": "100.00"},
    "familyPriorities": ["Fund emergency reserve before discretionary goals"]
  }
}
JSON
./planfi --db "$db" --json ops evaluate-mandate <<'JSON'
{"asOf":"2026-06-30"}
JSON
./planfi --db "$db" --json ops household-opportunity-brief <<'JSON'
{"asOf":"2026-06-30"}
JSON

# 9. Stage and commit a C6 ChangeProposal updating a goal, then inspect 24-domain audit-log provenance.
./planfi --db "$db" --json ops stage-change-proposal <<'JSON'
{
  "id": "prop-c10-demo",
  "title": "Add sabbatical goal via C6 proposal",
  "proposedBy": "cfo-agent",
  "effectiveAt": "2026-06-30",
  "operations": [
    {
      "op": "save-household-goal",
      "targetRef": {"domain": "household-goal", "keyParts": ["goal-sabbatical"]},
      "payload": {
        "id": "goal-sabbatical",
        "name": "Family Sabbatical",
        "category": "discretionary",
        "status": "active",
        "priority": "aspirational",
        "cadence": "one_time",
        "targetAmount": {"status": "known", "value": {"currency": "USD", "amount": "25000.00"}},
        "targetAmountBasis": "nominal",
        "targetDate": "2029-06-30",
        "flexibility": {"amountFlexibility": "fixed", "timingFlexibility": "fixed"}
      }
    }
  ]
}
JSON
./planfi --db "$db" --json ops commit-change-proposal <<'JSON'
{"id":"prop-c10-demo","expectedRevision":"1","approvedBy":["pat"]}
JSON
./planfi --db "$db" --json ops audit-log <<'JSON'
{"proposalId":"prop-c10-demo","limit":20}
JSON

# 10. Default read-only MCP exposes the 9 read-only goals ops and C6 staging while blocking direct writes.
./planfi --db "$db" mcp <<'JSONL'
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"goals"}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"evaluate-goal-feasibility","request":{"asOf":"2026-06-30"}}}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-household-goal","request":{"effectiveAt":"2026-06-30","payload":{"id":"blocked","name":"Blocked","category":"discretionary","status":"active","priority":"aspirational","cadence":"one_time","targetAmount":{"status":"known","value":{"currency":"USD","amount":"1000.00"}},"targetAmountBasis":"nominal","targetDate":"2027-06-30","flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"}}}}}}
JSONL

# 11. Archive (tombstone) temporary records while preserving immutable revision history.
./planfi --db "$db" --json ops archive-life-event <<'JSON'
{"id":"ev-prop-sale","effectiveAt":"2026-07-01","expectedRevision":"1"}
JSON
./planfi --db "$db" --json ops archive-household-goal <<'JSON'
{"id":"goal-sabbatical","effectiveAt":"2026-07-01","expectedRevision":"1"}
JSON
./planfi --db "$db" --json ops archive-baseline-plan <<'JSON'
{"id":"default","effectiveAt":"2026-07-01","expectedRevision":"1"}
JSON
```

Before the cash/401(k) refresh, `ops evaluate-goal-feasibility` reports exact-cent per-source compounding, priority-ordered capping on shared `investment_account:brok-joint` (`8000` bps requested -> `6000` bps effective so `$100,000.00` is never double-counted), and zero `savings_capacity_deficit` (`$3,854.22/mo` required vs. `$4,000.00/mo` capacity):

```json
{
  "apiVersion": 1,
  "ok": true,
  "result": {
    "asOf": "2026-06-30",
    "planId": "default",
    "planRevision": "1",
    "completeness": "complete",
    "missingInputs": [],
    "baselineSummary": {
      "availableMonthlySavingsCapacity": {"status": "known", "value": {"currency": "USD", "amount": "4000.00"}},
      "totalPlannedMonthly": {"currency": "USD", "amount": "3500.00"},
      "totalRequiredMonthly": {"currency": "USD", "amount": "3854.22"},
      "monthlyCapacityShortfall": {"status": "known", "value": {"currency": "USD", "amount": "0.00"}},
      "assumptionsStale": false
    },
    "goals": [
      {"goalId": "goal-emergency", "status": "shortfall", "projectedFunded": {"status": "known", "value": {"currency": "USD", "amount": "25000.00"}}, "expectedShortfall": {"status": "known", "value": {"currency": "USD", "amount": "5000.00"}}},
      {"goalId": "goal-retirement", "status": "on_track", "projectedFunded": {"status": "known", "value": {"currency": "USD", "amount": "609698.39"}}, "expectedShortfall": {"status": "known", "value": {"currency": "USD", "amount": "0.00"}}},
      {"goalId": "goal-education", "status": "at_risk", "projectedFunded": {"status": "known", "value": {"currency": "USD", "amount": "108373.56"}}, "expectedShortfall": {"status": "known", "value": {"currency": "USD", "amount": "6626.44"}}, "requiredIncrementalMonthly": {"status": "known", "value": {"currency": "USD", "amount": "94.98"}}},
      {"goalId": "goal-home-down-payment", "status": "at_risk", "projectedFunded": {"status": "known", "value": {"currency": "USD", "amount": "113407.08"}}, "expectedShortfall": {"status": "known", "value": {"currency": "USD", "amount": "6592.92"}}, "requiredIncrementalMonthly": {"status": "known", "value": {"currency": "USD", "amount": "259.24"}}}
    ],
    "conflicts": [
      {"kind": "overallocated_funding_source", "resourceKey": "investment_account:brok-joint", "allocatedBps": 12000, "excessBps": 2000, "goalIds": ["goal-education", "goal-home-down-payment"]}
    ]
  }
}
```

**Offline and non-fabrication limits:** All 15 `goals` operations run 100% offline using exact integer-cent rational math (`math/big.Rat`, round-half-to-even monthly). PlanFi never parses natural-language goals or legal decrees, never fabricates missing target amounts, target dates, inflation/return assumptions, real-estate market values, or life-event capital-gains taxes (`completeness: "partial"` and explicit `missingInputs` are emitted instead), and never auto-mutates user-selected baseline assumptions when authoritative household observations refresh.
