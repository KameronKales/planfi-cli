---
"planfi-cli": minor
---

Add C8 Ownership Topology and Estate Attorney packet builders (`planning/packet_ownership_estate.go`: `OwnershipPacketRequest`, `OwnershipPacket`, `EstatePacketRequest`, `EstatePacket`, `(*Household).BuildOwnershipPacket`, `(*Household).BuildEstatePacket`) and CSP-hardened offline HTML/SVG renderers (`cli/packet_assets/ownership.html`, `cli/packet_assets/estate.html`, `cli/packet_ownership_estate_html.go`: `RenderOwnershipPacketHTML`, `RenderEstatePacketHTML`) defaulting to `estate_attorney` least-privilege `ViewScope` with deterministic pure-Go SVG diagrams, exact integer-bps ownership/beneficiary schedules, trust-funding audit, full fiduciary succession schedules, property deeds, insurance policy ownership/beneficiaries without `policyNumber`, URI-stripped estate document checklist, and note-stripped estate attorney contacts (`#965`, slice of `#779`).

Calculation impact: None for existing operations (0-cent replay delta on Budget, Review, CurrencyReport, OwnershipAudit, AssessHouseholdRisk, PropertySummary, HouseholdGraph, and Invest forecasts). Ownership and Estate packets are pure read-only single-snapshot projections reusing `householdGraphTx`, `RenderHouseholdGraphSVG`, `auditHouseholdOwnershipTx`, `RedactDocumentRef`, and `RedactAdvisorContact` with exact integer basis-point and exact USD-cent formatting.
