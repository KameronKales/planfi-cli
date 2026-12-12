---
"planfi-cli": minor
---

Add curated read-only family-advisor MCP tools `planfi_household_review` (single-snapshot dated review, current-month `BudgetMonth`, and 30-day upcoming scheduled bills summary) and `planfi_opportunity_brief` (DB-native 11-domain `OpportunityBrief` with optional scenario and per-domain overrides) to `planfi mcp`, completing the 5-tool curated MCP surface.

Calculation impact: None. `(*planning.Household).HouseholdReview` and the two new MCP advisor tools compose existing `Review`, `MonthlyBudget`, `CashCalendar`, and `OpportunityBrief` calculations inside a read-only snapshot without changing any financial formula or existing operation output (verified across all 725 passing conformance cases and external peer benchmarks).
