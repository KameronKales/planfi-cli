---
"planfi-cli": minor
---

Add read-only `compare-hsa-strategy` operation (`planning.CompareHSAStrategy` and `(*planning.Household).CompareHSAStrategy`, `householdAccess: "read"`) comparing paying qualified medical expenses from an HSA today (`spend_now`) versus paying out-of-pocket and investing the HSA for tax-free compounding and deferred reimbursement (`invest_and_defer`). Supports standalone inline JSON inputs, saved inventory HSA accounts (`hsaAccountId`), and saved household scenarios (`scenario`), enforces reviewed 2026 IRS statutory limits, age-55+ catch-up, monthly proration, Medicare stop, optional Section 125 payroll FICA savings, taxable-account yield drag with cost-basis step-up, pre-65 20% non-qualified penalty cliff, and explicit `unsupported` / `insufficient_input` reporting (including CA/NJ state non-conformity).

Calculation impact: Additive new read-only operation; existing forecast, budget, and comparison calculations are unchanged.
