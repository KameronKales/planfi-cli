---
"planfi-cli": patch
---

Export `planning.CheckPaycheckPace` (`planning/paycheck_pace.go`, `planning/paycheck_pace_test.go`) orchestrating strict RFC 6901 validation, fail-closed `requiredTaxTreatments` handling, 401(k) and HSA pacing, exact-cent 2026 federal income/LTCG/NIIT/Additional Medicare Tax and per-employer withholding reconciliation, IRC §6654 safe harbor evaluation, and ceiling Form W-4 Step 4(c) per-paycheck recommendations as slice 4 of capability `#755` (`#760`).

Calculation impact: Additive exported Go library entry point (`planning.CheckPaycheckPace`) reusing canonical `internal/specialist` 2026 federal tax, Additional Medicare Tax, supplemental withholding, and IRC §6654 safe-harbor primitives; no existing CLI operation, forecast engine formula, or saved receipt output changes. Independently verified against all 6 worked financial cases (A/A2, B, C1/C2/C3, D, E1/E2/E3, F) to the exact cent, and all existing decision conformance groups (747 PASS, 0 FAIL) and negative controls pass with zero numerical delta.
