# Compose and verify cross-domain financial strategies offline

This walkthrough creates temporary synthetic SQLite households offline and exercises all four read-only cross-domain strategy operations in the `scenarios` domain (`extract-candidate-actions`, `evaluate-composite-strategies`, `check-strategy-staleness`, and `generate-candidate-strategies`), together with opt-in C6 `DecisionRecord` draft persistence (`save-decision-record`) and default read-only `planfi mcp` (`mode=ro`).

All four strategy operations declare `householdAccess: "read"`, execute inside one read-only snapshot transaction with zero storage writes and zero schema migrations, and never confer execution or standing authorization.

```sh
set -eu
work="$(mktemp -d)"
db="$work/strategy-demo.sqlite"

# Helper: extract the first balanced JSON object following a unique key token.
extract_json_object() {
  key="$1"
  file="$2"
  awk -v pat="\"$key\":{" '
    {
      idx = index($0, pat)
      if (idx == 0) exit 1
      s = substr($0, idx + length(pat) - 1)
      depth = 0
      for (i = 1; i <= length(s); i++) {
        c = substr(s, i, 1)
        if (c == "{") depth++
        else if (c == "}") {
          depth--
          if (depth == 0) {
            print substr(s, 1, i)
            exit 0
          }
        }
      }
      exit 1
    }
  ' "$file"
}

# 1. Seed a synthetic household asOf 2026-06-15:
#    - Opening cash $25,000.00 minus scheduled $2,000.00 June bill -> $23,000.00 trough
#    - Active HouseholdMandate: $15,000.00 reserve floor, $20,000.00 target -> $8,000.00 deployable cash
#    - Active 2026 TaxYearPosition (married_joint) and essential HouseholdGoal goal-edu ($50,000.00)
./planfi --db "$db" --json ops set-opening-cash <<'JSON'
{"date":"2026-06-15","amount":{"currency":"USD","amount":"25000.00"}}
JSON

./planfi --db "$db" --json ops save-entry <<'JSON'
{
  "entry": {
    "id": "june-bill",
    "name": "Scheduled June Bill",
    "kind": "expense",
    "frequency": "once",
    "startDate": "2026-06-25",
    "amount": {"currency": "USD", "amount": "2000.00"}
  }
}
JSON

./planfi --db "$db" --json ops save-household-mandate <<'JSON'
{
  "effectiveAt": "2026-01-01",
  "payload": {
    "cashReserveFloor": {"currency": "USD", "amount": "15000.00"},
    "cashReserveTarget": {"currency": "USD", "amount": "20000.00"},
    "monthlyInvestTarget": {"currency": "USD", "amount": "1000.00"},
    "allocationTargets": [
      {"assetClass": "us_equity", "targetBps": 6000, "bandBps": 500},
      {"assetClass": "bonds", "targetBps": 4000, "bandBps": 500}
    ],
    "maxSingleStockBps": 1500,
    "minUmbrellaCoverageRatioBps": 10000,
    "taxPriorityOrder": ["emergency_cash", "high_interest_debt", "hsa", "529"],
    "alertMaterialityUsd": {"currency": "USD", "amount": "100.00"},
    "familyPriorities": ["Maintain liquid cash reserve floor"]
  }
}
JSON

./planfi --db "$db" --json ops save-tax-year-position <<'JSON'
{
  "effectiveAt": "2026-01-01",
  "payload": {
    "taxYear": 2026,
    "filingStatus": "married_joint"
  }
}
JSON

./planfi --db "$db" --json ops save-household-goal <<'JSON'
{
  "effectiveAt": "2026-01-01",
  "payload": {
    "id": "goal-edu",
    "name": "College 529 Target",
    "category": "education",
    "priority": "essential",
    "priorityRank": 1,
    "status": "active",
    "cadence": "one_time",
    "targetDate": "2032-09-01",
    "targetAmountBasis": "nominal",
    "targetAmount": {"status": "known", "value": {"currency": "USD", "amount": "50000.00"}},
    "flexibility": {"amountFlexibility": "fixed", "timingFlexibility": "fixed"},
    "fundingSources": []
  }
}
JSON

# 2. Extract read-only single-snapshot candidate actions and householdStateDigest.
./planfi --db "$db" --json ops extract-candidate-actions <<'JSON' > "$work/extract.json"
{"asOf":"2026-06-15","cashHorizonThroughMonth":"2026-07"}
JSON
digest="$(sed -n 's/.*"householdStateDigest":"\([0-9a-f]*\)".*/\1/p' "$work/extract.json")"

# 3. Single-dollar cash contention and 1-cent reserve-floor boundary:
#    - S1 ($5,000.00 debt + $3,000.00 529 = $8,000.00): feasible at exact $15,000.00 floor
#      with warning mandate_cash_reserve_below_target ($5,000.00 below target) and opt-in C6 draft.
#    - S1-plus-1c ($8,000.01): infeasible by $0.01 (resource_overallocated + mandate_cash_reserve_breach).
#    - S2 ($5,000.00 debt + $4,500.00 HSA = $9,500.00): infeasible by $1,500.00.
cat <<JSON > "$work/actions.json"
[
  {
    "id": "act-debt",
    "kind": "debt_extra_payment",
    "sourceOp": "compare-debt-payoff",
    "title": "Pay down high-APR balance",
    "summary": "Deploy 5000.00 upfront cash toward synthetic debt principal.",
    "affectedAccounts": ["checking"],
    "affectedEntities": ["pat"],
    "resourceEffects": [
      {"resourceRef": "household-cash", "amount": {"currency": "USD", "amount": "5000.00"}, "timing": "upfront", "direction": "debit", "effectiveDate": "2026-06-15"}
    ],
    "bucketEffects": [],
    "horizon": {"startDate": "2026-06-15", "endDate": "2026-07-15", "horizonMonths": 12},
    "expectedNetWorthDelta": {"status": "known", "value": {"currency": "USD", "amount": "850.00"}},
    "goalIds": [],
    "evidenceRefs": [],
    "dependsOn": [],
    "incompatibleWith": [],
    "authorization": {"requirement": "explicit_human_approval"},
    "provenance": {"householdStateDigest": "$digest", "asOf": "2026-06-15", "caveats": []}
  },
  {
    "id": "act-529",
    "kind": "education_529_contribution",
    "sourceOp": "compare-529-funding",
    "title": "Fund 529 education goal",
    "summary": "Deploy 3000.00 upfront cash toward college 529 goal.",
    "affectedAccounts": ["checking"],
    "affectedEntities": ["pat"],
    "resourceEffects": [
      {"resourceRef": "household-cash", "amount": {"currency": "USD", "amount": "3000.00"}, "timing": "upfront", "direction": "debit", "effectiveDate": "2026-06-15"}
    ],
    "bucketEffects": [],
    "horizon": {"startDate": "2026-06-15", "endDate": "2026-07-15", "horizonMonths": 12},
    "expectedNetWorthDelta": {"status": "known", "value": {"currency": "USD", "amount": "450.00"}},
    "goalIds": ["goal-edu"],
    "evidenceRefs": [],
    "dependsOn": [],
    "incompatibleWith": [],
    "authorization": {"requirement": "explicit_human_approval"},
    "provenance": {"householdStateDigest": "$digest", "asOf": "2026-06-15", "caveats": []}
  },
  {
    "id": "act-529-plus-1c",
    "kind": "education_529_contribution",
    "sourceOp": "compare-529-funding",
    "title": "Fund 529 education goal plus 1 cent",
    "summary": "Deploy 3000.01 upfront cash breaching reserve floor by 0.01.",
    "affectedAccounts": ["checking"],
    "affectedEntities": ["pat"],
    "resourceEffects": [
      {"resourceRef": "household-cash", "amount": {"currency": "USD", "amount": "3000.01"}, "timing": "upfront", "direction": "debit", "effectiveDate": "2026-06-15"}
    ],
    "bucketEffects": [],
    "horizon": {"startDate": "2026-06-15", "endDate": "2026-07-15", "horizonMonths": 12},
    "expectedNetWorthDelta": {"status": "known", "value": {"currency": "USD", "amount": "450.00"}},
    "goalIds": ["goal-edu"],
    "evidenceRefs": [],
    "dependsOn": [],
    "incompatibleWith": [],
    "authorization": {"requirement": "explicit_human_approval"},
    "provenance": {"householdStateDigest": "$digest", "asOf": "2026-06-15", "caveats": []}
  },
  {
    "id": "act-hsa",
    "kind": "hsa_contribution",
    "sourceOp": "compare-hsa-strategy",
    "title": "Fund family HSA",
    "summary": "Deploy 4500.00 upfront cash toward HSA.",
    "affectedAccounts": ["checking"],
    "affectedEntities": ["pat"],
    "resourceEffects": [
      {"resourceRef": "household-cash", "amount": {"currency": "USD", "amount": "4500.00"}, "timing": "upfront", "direction": "debit", "effectiveDate": "2026-06-15"}
    ],
    "bucketEffects": [],
    "horizon": {"startDate": "2026-06-15", "endDate": "2026-12-31", "horizonMonths": 12},
    "expectedNetWorthDelta": {"status": "known", "value": {"currency": "USD", "amount": "950.00"}},
    "goalIds": [],
    "evidenceRefs": [],
    "dependsOn": [],
    "incompatibleWith": [],
    "authorization": {"requirement": "explicit_human_approval"},
    "provenance": {"householdStateDigest": "$digest", "asOf": "2026-06-15", "caveats": []}
  }
]
JSON

cat <<JSON | ./planfi --db "$db" --json ops evaluate-composite-strategies > "$work/eval.json"
{
  "asOf": "2026-06-15",
  "cashHorizonThroughMonth": "2026-07",
  "includeDecisionDrafts": true,
  "actions": $(cat "$work/actions.json"),
  "strategies": [
    {"id": "S1", "name": "Debt plus 529 exact floor", "actionIds": ["act-debt", "act-529"]},
    {"id": "S1-plus-1c", "name": "Debt plus 529 over 1 cent", "actionIds": ["act-debt", "act-529-plus-1c"]},
    {"id": "S2", "name": "Debt plus HSA over budget", "actionIds": ["act-debt", "act-hsa"]}
  ]
}
JSON
```

Next, persist the opt-in C6 `DecisionRecord` draft emitted on feasible strategy `S1` verbatim via `ops save-decision-record`, and verify offline staleness transitions (`fresh` -> `stale` -> `invalidated`) plus fail-closed tamper rejection (`receipt_integrity_mismatch`) via `ops check-strategy-staleness`:

```sh
# 4. Persist opt-in C6 DecisionRecord draft verbatim (status: proposed, empty approvedBy).
extract_json_object "decisionRecordDraft" "$work/eval.json" > "$work/draft.json"
cat <<JSON | ./planfi --db "$db" --json ops save-decision-record
{
  "effectiveAt": "2026-06-15",
  "payload": $(cat "$work/draft.json")
}
JSON

# 5. Extract live StrategyEvaluationReceipt/v1 and check staleness offline.
extract_json_object "receipt" "$work/eval.json" > "$work/receipt.json"

# 5a. Fresh before household cash changes (note: saving the C6 DecisionRecord above
#     changed HouseholdState.Digest, so check-strategy-staleness reports stale with
#     household_state_changed while S1 remains feasible; re-evaluate on the updated
#     snapshot to observe a clean fresh receipt).
cat <<JSON | ./planfi --db "$db" --json ops evaluate-composite-strategies > "$work/eval-fresh.json"
{
  "asOf": "2026-06-15",
  "cashHorizonThroughMonth": "2026-07",
  "actions": $(cat "$work/actions.json"),
  "strategies": [
    {"id": "S1", "name": "Debt plus 529 exact floor", "actionIds": ["act-debt", "act-529"]}
  ]
}
JSON
extract_json_object "receipt" "$work/eval-fresh.json" > "$work/receipt-fresh.json"

cat <<JSON | ./planfi --db "$db" --json ops check-strategy-staleness
{
  "asOf": "2026-06-15",
  "strategyId": "S1",
  "reevaluateFeasibility": true,
  "receipt": $(cat "$work/receipt-fresh.json"),
  "actions": $(cat "$work/actions.json"),
  "strategy": {"id": "S1", "name": "Debt plus 529 exact floor", "actionIds": ["act-debt", "act-529"]}
}
JSON

# 5b. Fail-closed tamper rejection: flipping the integrityDigest fails with invalid_input.
sed 's/"integrityDigest":"sha256:[^"]*"/"integrityDigest":"sha256:0000000000000000000000000000000000000000000000000000000000000000"/' "$work/receipt-fresh.json" > "$work/receipt-tampered.json"
if cat <<JSON | ./planfi --db "$db" --json ops check-strategy-staleness >/dev/null
{
  "asOf": "2026-06-15",
  "reevaluateFeasibility": false,
  "receipt": $(cat "$work/receipt-tampered.json")
}
JSON
then
  exit 1
fi

# 5c. Post a +$100.00 inflow -> status transitions from fresh to stale (S1 still feasible).
./planfi --db "$db" --json ops save-entry <<'JSON'
{
  "entry": {
    "id": "rebate-inflow",
    "name": "Synthetic Rebate",
    "kind": "income",
    "frequency": "once",
    "startDate": "2026-06-16",
    "amount": {"currency": "USD", "amount": "100.00"}
  }
}
JSON
cat <<JSON | ./planfi --db "$db" --json ops check-strategy-staleness
{
  "asOf": "2026-06-15",
  "strategyId": "S1",
  "reevaluateFeasibility": true,
  "receipt": $(cat "$work/receipt-fresh.json"),
  "actions": $(cat "$work/actions.json"),
  "strategy": {"id": "S1", "name": "Debt plus 529 exact floor", "actionIds": ["act-debt", "act-529"]}
}
JSON

# 5d. Post a -$1,000.00 outflow -> status transitions to invalidated (strategy_now_infeasible).
./planfi --db "$db" --json ops save-entry <<'JSON'
{
  "entry": {
    "id": "urgent-repair",
    "name": "Synthetic Urgent Repair",
    "kind": "expense",
    "frequency": "once",
    "startDate": "2026-06-16",
    "amount": {"currency": "USD", "amount": "1000.00"}
  }
}
JSON
cat <<JSON | ./planfi --db "$db" --json ops check-strategy-staleness
{
  "asOf": "2026-06-15",
  "strategyId": "S1",
  "reevaluateFeasibility": true,
  "receipt": $(cat "$work/receipt-fresh.json"),
  "actions": $(cat "$work/actions.json"),
  "strategy": {"id": "S1", "name": "Debt plus 529 exact floor", "actionIds": ["act-debt", "act-529"]}
}
JSON
```

Next, exercise 2026 MFJ non-additive federal ordinary tax stacking with cash-tax feedback (`+$200.00` bracket interaction catching a `$100.00` cash shortfall against `$5,700.00` deployable cash), narrow-scope custom time-bounded advisor caps with `kind`-invariance, and default read-only `planfi mcp` (`mode=ro`):

```sh
# 6. Non-additive 2026 MFJ tax-bracket stacking and cash-tax feedback:
#    Base $201,400.00 ($10,000.00 left in 22% bracket):
#    - act-roth (+$10,000) standalone tax = $2,200.00
#    - act-nso (+$15,000) standalone tax = $3,400.00 (naive sum = $5,600.00)
#    - Joint stacked tax = $5,800.00 (taxInteractionDelta = +$200.00) -> exceeds $5,700.00 cash by $100.00.
tax_db="$work/tax-stack.sqlite"
./planfi --db "$tax_db" --json ops set-opening-cash <<'JSON'
{"date":"2026-09-15","amount":{"currency":"USD","amount":"5700.00"}}
JSON
./planfi --db "$tax_db" --json ops save-tax-year-position <<'JSON'
{"effectiveAt":"2026-01-01","payload":{"taxYear":2026,"filingStatus":"married_joint"}}
JSON
./planfi --db "$tax_db" --json ops evaluate-composite-strategies <<'JSON'
{
  "asOf": "2026-09-15",
  "cashHorizonThroughMonth": "2026-09",
  "baselineTaxableOrdinaryIncome": {"currency": "USD", "amount": "201400.00"},
  "actions": [
    {
      "id": "act-roth",
      "kind": "roth_conversion",
      "sourceOp": "compare-roth-conversions",
      "title": "Roth conversion 10000",
      "summary": "Convert 10000.00 ordinary income with cash tax from household-cash.",
      "affectedAccounts": [],
      "affectedEntities": ["pat"],
      "resourceEffects": [],
      "bucketEffects": [],
      "taxEffects": {
        "taxYear": 2026,
        "ordinaryIncomeDelta": {"status": "known", "value": {"currency": "USD", "amount": "10000.00"}},
        "taxPaidFromResourceRef": "household-cash"
      },
      "horizon": {"startDate": "2026-09-15", "horizonMonths": 12},
      "goalIds": [],
      "evidenceRefs": [],
      "dependsOn": [],
      "incompatibleWith": [],
      "authorization": {"requirement": "explicit_human_approval"},
      "provenance": {"householdStateDigest": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "asOf": "2026-09-15", "caveats": []}
    },
    {
      "id": "act-nso",
      "kind": "custom_action",
      "sourceOp": "project-equity-comp",
      "title": "NSO exercise 15000",
      "summary": "Realize 15000.00 ordinary income with cash tax from household-cash.",
      "affectedAccounts": [],
      "affectedEntities": ["pat"],
      "resourceEffects": [],
      "bucketEffects": [],
      "taxEffects": {
        "taxYear": 2026,
        "ordinaryIncomeDelta": {"status": "known", "value": {"currency": "USD", "amount": "15000.00"}},
        "taxPaidFromResourceRef": "household-cash"
      },
      "horizon": {"startDate": "2026-09-15", "horizonMonths": 12},
      "goalIds": [],
      "evidenceRefs": [],
      "dependsOn": [],
      "incompatibleWith": [],
      "authorization": {"requirement": "explicit_human_approval"},
      "provenance": {"householdStateDigest": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "asOf": "2026-09-15", "caveats": []}
    }
  ],
  "strategies": [
    {"id": "S-stack", "name": "Roth plus NSO stacked", "actionIds": ["act-roth", "act-nso"]}
  ]
}
JSON

# 7. Narrow-scope custom time-bounded advisor caps and kind-invariance (zero budget cash / mandate):
#    $3,000.00 on 2026-08-15 fails Q3 cap $2,999.99 by $0.01 identically under both
#    kind="hsa_contribution" and kind="advisor_custom_allocation"; moving to 2026-10-01 passes.
adv_db="$work/advisor-caps.sqlite"
./planfi --db "$adv_db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2026-01-01","payload":{"id":"pat","kind":"person","displayName":"Pat"}}
JSON
./planfi --db "$adv_db" --json ops evaluate-composite-strategies <<'JSON'
{
  "asOf": "2026-08-15",
  "resourceLimits": [
    {"resourceRef": "account:ira-42", "maxDebit": {"currency": "USD", "amount": "5000.00"}, "timing": "upfront", "description": "IRA-42 cap"}
  ],
  "bucketLimits": [
    {"bucketRef": "q3-cap", "taxYear": 2026, "maxTotal": {"currency": "USD", "amount": "2999.99"}, "startDate": "2026-07-01", "endDate": "2026-09-30", "description": "Q3 advisor cap"}
  ],
  "actions": [
    {
      "id": "act-hsa-kind",
      "kind": "hsa_contribution",
      "sourceOp": "caller_supplied",
      "title": "Q3 allocation labeled hsa_contribution",
      "summary": "Deploy 3000.00 on 2026-08-15 against q3-cap.",
      "affectedAccounts": ["account:ira-42"],
      "affectedEntities": ["pat"],
      "resourceEffects": [{"resourceRef": "account:ira-42", "amount": {"currency": "USD", "amount": "3000.00"}, "timing": "upfront", "direction": "debit", "effectiveDate": "2026-08-15"}],
      "bucketEffects": [{"bucketRef": "q3-cap", "taxYear": 2026, "amount": {"currency": "USD", "amount": "3000.00"}, "effectiveDate": "2026-08-15"}],
      "horizon": {"startDate": "2026-08-15", "horizonMonths": 12},
      "goalIds": [],
      "evidenceRefs": [],
      "dependsOn": [],
      "incompatibleWith": [],
      "authorization": {"requirement": "explicit_human_approval"},
      "provenance": {"householdStateDigest": "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", "asOf": "2026-08-15", "caveats": []}
    },
    {
      "id": "act-custom-kind",
      "kind": "advisor_custom_allocation",
      "sourceOp": "caller_supplied",
      "title": "Q3 allocation labeled advisor_custom_allocation",
      "summary": "Deploy 3000.00 on 2026-08-15 against q3-cap.",
      "affectedAccounts": ["account:ira-42"],
      "affectedEntities": ["pat"],
      "resourceEffects": [{"resourceRef": "account:ira-42", "amount": {"currency": "USD", "amount": "3000.00"}, "timing": "upfront", "direction": "debit", "effectiveDate": "2026-08-15"}],
      "bucketEffects": [{"bucketRef": "q3-cap", "taxYear": 2026, "amount": {"currency": "USD", "amount": "3000.00"}, "effectiveDate": "2026-08-15"}],
      "horizon": {"startDate": "2026-08-15", "horizonMonths": 12},
      "goalIds": [],
      "evidenceRefs": [],
      "dependsOn": [],
      "incompatibleWith": [],
      "authorization": {"requirement": "explicit_human_approval"},
      "provenance": {"householdStateDigest": "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", "asOf": "2026-08-15", "caveats": []}
    },
    {
      "id": "act-q4-oct",
      "kind": "advisor_custom_allocation",
      "sourceOp": "caller_supplied",
      "title": "Q4 allocation outside Q3 cap",
      "summary": "Deploy 3000.00 on 2026-10-01 outside Q3 window.",
      "affectedAccounts": ["account:ira-42"],
      "affectedEntities": ["pat"],
      "resourceEffects": [{"resourceRef": "account:ira-42", "amount": {"currency": "USD", "amount": "3000.00"}, "timing": "upfront", "direction": "debit", "effectiveDate": "2026-10-01"}],
      "bucketEffects": [{"bucketRef": "q3-cap", "taxYear": 2026, "amount": {"currency": "USD", "amount": "3000.00"}, "effectiveDate": "2026-10-01"}],
      "horizon": {"startDate": "2026-10-01", "horizonMonths": 12},
      "goalIds": [],
      "evidenceRefs": [],
      "dependsOn": [],
      "incompatibleWith": [],
      "authorization": {"requirement": "explicit_human_approval"},
      "provenance": {"householdStateDigest": "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", "asOf": "2026-08-15", "caveats": []}
    }
  ],
  "strategies": [
    {"id": "S-hsa-kind", "name": "Q3 HSA kind", "actionIds": ["act-hsa-kind"]},
    {"id": "S-custom-kind", "name": "Q3 custom kind", "actionIds": ["act-custom-kind"]},
    {"id": "S-q4", "name": "Q4 outside window", "actionIds": ["act-q4-oct"]}
  ]
}
JSON

# 8. Bounded deterministic candidate strategy generation (256-combination hard ceiling,
#    immediate pruning on incompatibleWith/dependsOn/cash sum, customStrategies parity,
#    unconditional optimalityClaim: bounded_enumerated_candidates_only, and RFC 6901 over-limit rejection).
gen_db="$work/generator.sqlite"
./planfi --db "$gen_db" --json ops set-opening-cash <<'JSON'
{"date":"2026-06-15","amount":{"currency":"USD","amount":"25000.00"}}
JSON
./planfi --db "$gen_db" --json ops save-entry <<'JSON'
{
  "entry": {
    "id": "june-bill",
    "name": "Scheduled June Bill",
    "kind": "expense",
    "frequency": "once",
    "startDate": "2026-06-25",
    "amount": {"currency": "USD", "amount": "2000.00"}
  }
}
JSON
./planfi --db "$gen_db" --json ops save-household-mandate <<'JSON'
{
  "effectiveAt": "2026-01-01",
  "payload": {
    "cashReserveFloor": {"currency": "USD", "amount": "15000.00"},
    "cashReserveTarget": {"currency": "USD", "amount": "20000.00"},
    "monthlyInvestTarget": {"currency": "USD", "amount": "1000.00"},
    "allocationTargets": [
      {"assetClass": "us_equity", "targetBps": 6000, "bandBps": 500},
      {"assetClass": "bonds", "targetBps": 4000, "bandBps": 500}
    ],
    "maxSingleStockBps": 1500,
    "minUmbrellaCoverageRatioBps": 10000,
    "taxPriorityOrder": ["emergency_cash", "high_interest_debt", "hsa", "529"],
    "alertMaterialityUsd": {"currency": "USD", "amount": "100.00"},
    "familyPriorities": ["Maintain liquid cash reserve floor"]
  }
}
JSON
./planfi --db "$gen_db" --json ops generate-candidate-strategies <<'JSON'
{
  "asOf": "2026-06-15",
  "cashHorizonThroughMonth": "2026-07",
  "maxCandidateActions": 8,
  "maxActionsPerStrategy": 4,
  "maxGeneratedStrategies": 12,
  "maxEvaluatedCombinations": 256,
  "customActions": [
    {
      "id": "act-a",
      "kind": "debt_extra_payment",
      "sourceOp": "compare-debt-payoff",
      "title": "Pay down high-APR balance",
      "summary": "Deploy 5000.00 upfront cash toward debt principal.",
      "affectedAccounts": ["checking"],
      "affectedEntities": ["pat"],
      "resourceEffects": [{"resourceRef": "household-cash", "amount": {"currency": "USD", "amount": "5000.00"}, "timing": "upfront", "direction": "debit", "effectiveDate": "2026-06-15"}],
      "bucketEffects": [],
      "horizon": {"startDate": "2026-06-15", "endDate": "2026-12-31", "horizonMonths": 12},
      "expectedNetWorthDelta": {"status": "known", "value": {"currency": "USD", "amount": "850.00"}},
      "goalIds": [],
      "evidenceRefs": [],
      "dependsOn": [],
      "incompatibleWith": [],
      "authorization": {"requirement": "explicit_human_approval"},
      "provenance": {"householdStateDigest": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", "asOf": "2026-06-15", "caveats": []}
    },
    {
      "id": "act-b",
      "kind": "education_529_contribution",
      "sourceOp": "compare-529-funding",
      "title": "Fund 529 education goal",
      "summary": "Deploy 3000.00 upfront cash toward 529.",
      "affectedAccounts": ["checking"],
      "affectedEntities": ["pat"],
      "resourceEffects": [{"resourceRef": "household-cash", "amount": {"currency": "USD", "amount": "3000.00"}, "timing": "upfront", "direction": "debit", "effectiveDate": "2026-06-15"}],
      "bucketEffects": [],
      "horizon": {"startDate": "2026-06-15", "endDate": "2026-12-31", "horizonMonths": 12},
      "expectedNetWorthDelta": {"status": "known", "value": {"currency": "USD", "amount": "450.00"}},
      "goalIds": [],
      "evidenceRefs": [],
      "dependsOn": [],
      "incompatibleWith": [],
      "authorization": {"requirement": "explicit_human_approval"},
      "provenance": {"householdStateDigest": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", "asOf": "2026-06-15", "caveats": []}
    },
    {
      "id": "act-c",
      "kind": "hsa_contribution",
      "sourceOp": "compare-hsa-strategy",
      "title": "Fund family HSA",
      "summary": "Deploy 4500.00 upfront cash toward HSA (incompatible with act-b).",
      "affectedAccounts": ["checking"],
      "affectedEntities": ["pat"],
      "resourceEffects": [{"resourceRef": "household-cash", "amount": {"currency": "USD", "amount": "4500.00"}, "timing": "upfront", "direction": "debit", "effectiveDate": "2026-06-15"}],
      "bucketEffects": [],
      "horizon": {"startDate": "2026-06-15", "endDate": "2026-12-31", "horizonMonths": 12},
      "expectedNetWorthDelta": {"status": "known", "value": {"currency": "USD", "amount": "950.00"}},
      "goalIds": [],
      "evidenceRefs": [],
      "dependsOn": [],
      "incompatibleWith": ["act-b"],
      "authorization": {"requirement": "explicit_human_approval"},
      "provenance": {"householdStateDigest": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", "asOf": "2026-06-15", "caveats": []}
    },
    {
      "id": "act-d",
      "kind": "custom_allocation",
      "sourceOp": "caller_supplied",
      "title": "Follow-on bond ladder tranche",
      "summary": "Deploy 1000.00 upfront cash dependent on act-a.",
      "affectedAccounts": ["checking"],
      "affectedEntities": ["pat"],
      "resourceEffects": [{"resourceRef": "household-cash", "amount": {"currency": "USD", "amount": "1000.00"}, "timing": "upfront", "direction": "debit", "effectiveDate": "2026-06-15"}],
      "bucketEffects": [],
      "horizon": {"startDate": "2026-06-15", "endDate": "2026-12-31", "horizonMonths": 12},
      "expectedNetWorthDelta": {"status": "known", "value": {"currency": "USD", "amount": "200.00"}},
      "goalIds": [],
      "evidenceRefs": [],
      "dependsOn": ["act-a"],
      "incompatibleWith": [],
      "authorization": {"requirement": "explicit_human_approval"},
      "provenance": {"householdStateDigest": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", "asOf": "2026-06-15", "caveats": []}
    }
  ],
  "customStrategies": [
    {"id": "custom-over-budget", "name": "Caller over-budget debt plus HSA", "actionIds": ["act-a", "act-c"]}
  ]
}
JSON

# Over-limit maxEvaluatedCombinations=257 fails closed with invalid_input at /maxEvaluatedCombinations.
if ./planfi --db "$gen_db" --json ops generate-candidate-strategies >/dev/null <<'JSON'
{"asOf":"2026-06-15","maxEvaluatedCombinations":257}
JSON
then
  exit 1
fi

# 9. Verify default read-only planfi mcp (mode=ro) exposes and runs read-only strategy ops.
./planfi --db "$db" mcp <<'JSONL'
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"scenarios"}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"extract-candidate-actions","request":{"asOf":"2026-06-15"}}}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"generate-candidate-strategies","request":{"asOf":"2026-06-15","cashHorizonThroughMonth":"2026-07"}}}}
JSONL
```

## Key expected results

| Check | Operation | Expected outcome |
| --- | --- | --- |
| Single-dollar cash floor | `evaluate-composite-strategies` | `baseline.deployableCash` is `$8,000.00`; `S1` (`$8,000.00`) is `feasible: true` (`rank: 1`, warning `mandate_cash_reserve_below_target` `$5,000.00`); `S1-plus-1c` (`$8,000.01`) is `feasible: false` with `$0.01` `resource_overallocated` and `$0.01` `mandate_cash_reserve_breach`; `S2` (`$9,500.00`) fails by `$1,500.00`. |
| Opt-in C6 draft | `save-decision-record` | Persists `S1`'s `decisionRecordDraft` verbatim at `revision: "1"` with `status: "proposed"`, empty `approvedBy`, `snapshotDigest` equal to `householdStateDigest`, and `receiptId` equal to `receipt.integrityDigest`. |
| Receipt integrity & staleness | `check-strategy-staleness` | Unchanged store returns `status: "fresh"`; tampered `integrityDigest` fails closed with `invalid_input` (`receipt_integrity_mismatch`); `+$100.00` inflow transitions to `status: "stale"`; `-$1,000.00` outflow transitions to `status: "invalidated"` (`strategy_now_infeasible`). |
| Non-additive MFJ tax stacking | `evaluate-composite-strategies` | `standaloneTaxSum` `$5,600.00` vs. `jointIncrementalTax` `$5,800.00` (`taxInteractionDelta: "+$200.00"`), rejecting `$5,700.00` deployable cash by `$100.00` (`resource_overallocated`) and unconditionally reporting `excludedTaxRegimes`. |
| Time-bounded advisor caps & `kind`-invariance | `evaluate-composite-strategies` | Both `hsa_contribution` and `advisor_custom_allocation` fail `q3-cap` (`$2,999.99`) by `$0.01` (`bucket_limit_exceeded`) on `2026-08-15`, while `2026-10-01` flips to `feasible: true` with empty `missingInputs`. |
| Bounded deterministic generator | `generate-candidate-strategies` | Emits `optimalityClaim: "bounded_enumerated_candidates_only"`, explicit `rankingBasis` (never `"recommended"`), exact `searchSpaceSummary` (`candidatePoolCount: 4`, `totalPossibleSubsets: 15`, `combinationsEvaluated: 5`, `prunedInfeasibleCount: 10`, `truncatedByBounds: false`), ranks feasible `[act-a, act-b]` #1 (`+$1,300.00` NW at `$15,000.00` floor) and evaluates caller `custom-over-budget` alongside generated bundles (`rank: 6`, infeasible by `$1,500.00`); `maxEvaluatedCombinations: 257` fails closed at `/maxEvaluatedCombinations`. |
| Default read-only MCP (`mode=ro`) | `planfi mcp` | Lists `extract-candidate-actions`, `evaluate-composite-strategies`, `check-strategy-staleness`, and `generate-candidate-strategies` with `householdAccess: "read"` and executes `extract-candidate-actions` and `generate-candidate-strategies` with zero writes. |
