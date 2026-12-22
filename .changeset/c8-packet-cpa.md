---
"planfi-cli": minor
---

Add C8 read-only CPA tax-year organizer builder (`planning/packet_cpa.go`, `(*Household).BuildCPAPacket` / `buildCPAPacketTx`) and CSP-hardened offline HTML renderer (`cli/packet_assets/cpa.html`, `cli/packet_cpa_html.go`, `RenderCPAPacketHTML` / `WriteCPAPacketHTML`) covering exact-cent realized brokerage lots (preserving IRC §1223(9) inherited long-term holding periods and `"before wash-sale adjustments"` annotation), qualified/ordinary/unknown dividends and brokerage interest, tax-advantaged account flows (Roth conversions, 529 accounts/deposits, 401(k) designated Roth balances/basis, verified tax/retirement decision receipts without fabricating untagged QCDs), HSA QME shoebox ledger, equity comp vesting tranches and ESPP purchases, real estate IRC §121/§1016 cost basis and YTD property-tax escrow via `propertySummaryTx`, `paycheck_actuals` decisions, `RedactDocumentRef`-filtered documents with stripped local URIs, and explicit `MissingInputs` without fabricating `$0.00` taxable income (`#964`, slice of `#779`).

Calculation impact: None for existing operations (0-cent replay delta on Budget, Review, CurrencyReport, OwnershipAudit, AssessHouseholdRisk, PropertySummary, HouseholdGraph, and Invest forecasts). `BuildCPAPacket` is a read-only single-snapshot projection reusing canonical PlanFi records with exact integer-cent arithmetic.
