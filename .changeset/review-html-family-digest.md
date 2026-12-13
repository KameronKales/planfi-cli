---
"planfi-cli": minor
---

Add offline, zero-JS, zero-external-dependency, CSP-hardened `planfi review --html` (and `-format html`) family digest rendering net worth, monthly cash flow, 30-day reserve health, upcoming 30-day bills, goal outlook, review decisions, and live 11-domain opportunity brief with known `$0.00` vs `Unavailable` fidelity, archived `-show`/`-replay` snapshot support, and scenario-aware live brief resolution.

Calculation impact: None. `planfi review --html` and the `ReviewHooks` snapshot handoff in `internal/invest/review.go` compose existing `Review`, `MonthlyBudget`, `CashCalendar`, and `OpportunityBrief` outputs without modifying any financial formula or existing text/JSON review outputs.
