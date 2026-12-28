---
"planfi-cli": minor
---

Add optional `externalPurchases` and `equivalentSymbolGroups` to `screen-tax-loss-harvesting` (`Household.ScreenTaxLossHarvesting`) so married households and multi-custodian callers can include unmodeled spouse/external-account purchases and caller-declared substantially identical ticker groups (such as `[["VTI", "VTSAX"]]`) in 30-day IRC §1091 wash-sale screening.

Calculation impact: Omitting both optional fields produces byte-identical output to v1 (`purchaseCoverage: "saved_same_symbol_only"`), with zero change to lot valuation, unrealized gain/loss, or existing saved-account conflicts. Supplying `externalPurchases` flags purchases within `[asOf - 30 days, asOf]` as `source: "external"` with `ira_permanent_disallowance` for same single-owner Traditional/Roth IRAs, `taxable_deferral` for same single-owner taxable brokerages, and `review_required` for spouse/other-owner, joint, or workplace accounts (advancing `lookbackClearsOn` to `latestFlaggedDate + 31 days`). Supplying disjoint `equivalentSymbolGroups` matches equivalent tickers symmetrically across saved and external purchases (populating `conflicts[].symbol` when the conflicting ticker differs from the candidate lot) while preserving IRC §1091(a) self-lot exclusion.
