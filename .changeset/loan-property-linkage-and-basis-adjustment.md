---
"planfi-cli": minor
---

Extend `LenderLoan` with strictly optional `propertyId` and `autopayAccountId` (with transactional active `RealEstateProperty` validation, bidirectional linkage consistency against `RealEstateProperty.lenderLoanId`, and revision bumps on metadata-only edits) and extend `RealEstateProperty` (and its CLI JSON Schema) with strictly optional signed exact-cent `costBasisAdjustmentUsd` validated with checked 64-bit cent arithmetic (`purchasePrice + closingCosts + capitalImprovements + costBasisAdjustmentUsd >= $0.00`) (slice of capability `#774`, `#806`).

Calculation impact: None. Adds strictly optional additive metadata and basis-adjustment storage/validation fields with exact 0-cent replay delta across existing `LoanRegister`, `RealEstateProperty`, `project-real-estate`, and `Review` outputs; no tax, depreciation, forecast, or budget calculation formulas changed.
