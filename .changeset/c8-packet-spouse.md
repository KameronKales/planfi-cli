---
"planfi-cli": minor
---

Add C8 read-only Spouse 1-page executive briefing packet builder (`planning/packet_spouse.go`, `(*Household).BuildSpousePacket` / `buildSpousePacketTx`) and CSP-hardened offline HTML renderer (`cli/packet_assets/spouse.html`, `cli/packet_spouse_html.go`, `RenderSpousePacketHTML`) combining exact-cent Household Balance Sheet (`householdBalanceSheetAsOfTx`, preserving literal `$0.00` vs `Unavailable` without substituting purchase price), 7-term `NetWorthBridge` waterfall (`netWorthBridgeTx`), 5-rule `EvaluateMandate` compliance status (or explicit `Not configured` when absent), top 2–3 priority decisions (open `proposed`/`approved` `DecisionRecord`s supplemented up to 3 items by `OpportunityBrief`), and 30-day `HouseholdDeadlines` count and highlights inside one read-only snapshot under effective `ViewScope` (defaulting to `spouse`), with strict Worked Case 2A/2B, Worked Case 3 redaction, and Worked Case 4 XSS/CSP negative controls (`#966`, slice of `#779`).

Calculation impact: None for existing operations (0-cent replay delta on Budget, Review, OpportunityBrief, CurrencyReport, OwnershipAudit, AssessHouseholdRisk, EvaluateMandate, NetWorthBridge, HouseholdDeadlines, HouseholdGraph, and Invest forecasts). `BuildSpousePacket` is a read-only single-snapshot projection reusing canonical PlanFi engines with exact integer-cent arithmetic.
