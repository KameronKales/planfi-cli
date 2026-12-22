---
"planfi-cli": minor
---

Add C8 Continuity ("Hit-by-a-Bus") executor binder builder (`planning/packet_continuity.go`, `BuildContinuityPacket` / `buildContinuityPacketTx`) and CSP-hardened offline HTML renderer (`cli/packet_assets/continuity.html`, `cli/packet_continuity_html.go`, `RenderContinuityPacketHTML`) assembling all 7 continuity binder sections under effective `ViewScope` (defaulting to `executor`) inside one read-only snapshot, with strict Worked Case 3 redaction and Worked Case 4 XSS/CSP negative controls (`#963`, slice of `#779`).

Calculation impact: None for existing operations (0-cent replay delta on Budget, Review, CurrencyReport, OwnershipAudit, AssessHouseholdRisk, PropertySummary, HouseholdGraph, and Invest forecasts). `BuildContinuityPacket` is a read-only projection reusing `householdGraphTx`, `propertySummaryTx`, `RedactDocumentRef`, and `RedactAdvisorContact` with exact integer-cent USD and basis-point values.
