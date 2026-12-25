---
"planfi-cli": minor
---

Implement the single-snapshot read-only `(*Household).ProjectTaxYearPosition(ctx, ProjectTaxYearPositionRequest)` aggregator (`TaxYearPositionProjection/v1` and `TaxYearPositionHydrationInfo/v1`) and reusable `projectTaxYearPositionTx` helper uniting persisted `TaxYearPosition`, `PrivateBusinessK1` (including `taxYear-1` final/amended capital-account continuity checks), brokerage realized lots/dividends/interest (preserving IRC §1223(9) inherited long-term holding periods and `washSaleStatus: "before_wash_sale_adjustments"`), HSA QME shoebox receipts, equity comp vests/ESPP purchases, real estate YTD property-tax escrow disbursements (`propertySummaryTx`), Roth/529 account flows, verified `paycheck_actuals` decision records, and strictly URI-free active tax-year `DocumentRef` summaries, with exact-cent IRC §1222 capital-gain/carryforward netting and IRC §6654 safe-harbor evaluation delegating directly to `specialist.EvaluateSafeHarborCents`, `specialist.MulBpsHalfUp`, and `rollForwardIRC7503` (Worked Cases 1–3; slice `#988` of capability `#942`).

Calculation impact: None on existing calculations. Adds the new read-only `ProjectTaxYearPosition` Go API without modifying existing planning calculations, decision conformance cases, negative controls, or peer benchmarks.
