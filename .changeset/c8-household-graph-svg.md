---
"planfi-cli": minor
---

Add C8 pure-Go deterministic `HouseholdGraphSVG/v1` 4-column layered SVG renderer (`planning/household_graph_svg.go`, `RenderHouseholdGraphSVG`) producing standalone valid UTF-8 `<svg>` diagrams with exact integer-pixel coordinates, distinct Bezier edge styling (solid ownership/funded trust funding, dashed pending trust funding, dotted beneficiary with exact basis-point percentage labels, muted fiduciary/document/other), accessible empty-graph fallback card, and strict XML escaping with zero `<script>`, `<foreignObject>`, `on*=` attributes, or external URLs (`#962`, slice of `#779`).

Calculation impact: None for existing operations (0-cent replay delta on Budget, Review, CurrencyReport, OwnershipAudit, AssessHouseholdRisk, PropertySummary, HouseholdGraph, and Invest forecasts). `RenderHouseholdGraphSVG` is a pure read-only visual projection using exact integer coordinates and exact integer basis-point/USD-cent formatting.
