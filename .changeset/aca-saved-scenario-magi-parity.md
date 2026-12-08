---
"planfi-cli": patch
---

Fix saved-scenario ACA MAGI parity in `compare-healthcare-bridge` so `(*Household).CompareHealthcareBridge` includes scheduled bridge-year Roth conversions (without treating conversions as spendable cash), gross Social Security benefits, and tax-exempt interest per IRC §36B(d)(2)(B), and fails closed with `status: "unsupported"` on unmodeled saved-scenario MAGI drivers (active RMDs, scheduled withdrawals, nondeductible IRA basis with conversions, survivor SS life events, or earnings-test elections).

Calculation impact: Saved-scenario calls to `compare-healthcare-bridge` without inline `ordinaryIncome`/`annualIncome` overrides now match `ops forecast` to the exact cent (e.g., on `examples/marketplace-household.json` with its scheduled `$1.00` Roth conversion, `totalAcaFederalCredit` changes from `$8,420.64` to `$0.00` and `endingCash` from `$88,433.04` to `$80,012.28`). Standalone inline requests and saved scenarios without conversions, Social Security, or tax-exempt interest are unchanged.
