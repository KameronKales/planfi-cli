---
"planfi-cli": minor
---

Implement `TaxYearPosition/v1` C0 versioned Go domain types (`TaxYearPosition`, `PriorYearSafeHarborAnchor`, `TaxYearCarryforwards`, `EstimatedTaxPaymentRecord`, `TaxWithholdingSnapshot`, `TaxYearDeductionsAndCredits`, and strict `Save`/`Get`/`List`/`Archive` requests) and `(*Household)` CRUD methods (`SaveTaxYearPosition`, `GetTaxYearPosition`, `ListTaxYearPositions`, `ArchiveTaxYearPosition`) enforcing optimistic C0 concurrency, canonical sorting, exact-cent nonnegativity (preserving known `$0.00` vs `nil` pointers), active `DocumentRef` link verification across all five reference sites, and offline secret screening via `ValidateNoSecretMaterial`, and expand `DocumentRef/v1.1` with `k1`, `1099`, and `estimated_tax_receipt` kinds (required 4-digit `taxYear`), optional `taxYear` on `w2`/`paystub`/`statement`/`capital_improvement`, non-tax `taxYear` rejection at `/taxYear`, conjunctive `ListDocumentRefsRequest{TaxYear, LinkedRef}` filtering, and Draft 2020-12 schema parity in `cli/ops_documents_schema.go` (slice `#986` of capability `#942`).

Calculation impact: None. Adds new C0 `TaxYearPosition/v1` Go types/CRUD and backward-compatible `DocumentRef/v1.1` tax-year expansion without modifying existing planning calculations, decision conformance cases, negative controls, or peer benchmarks.
