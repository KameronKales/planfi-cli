---
"planfi-cli": minor
---

Add C8 role-scoped `ViewScope/v1` redaction (`full`, `spouse`, `cpa`, `estate_attorney`, `insurance_broker`, `executor`), canonical read-only `HouseholdGraph/v1` and pure-Go `HouseholdGraphSVG/v1` exports (`ops household-graph`), self-contained CSP-hardened offline HTML/SVG/JSON advisor packets (`ops export-packet` and `planfi packet <spouse|continuity|ownership|cpa|estate>`), backward-compatible `viewScope` filtering on `ops audit-log`, Draft 2020-12 schemas and TypeScript/Python SDK parity, C8 conformance group (`examples/financial-cases/groups/view-scope-graph-packets.json`), and embedded offline walkthrough (`planfi guide example view-scope-graph-packets`) (#779, #969).

Calculation impact: None (0-cent replay impact on existing Budget, Review, Forecast, MonthlyClose, NetWorthBridge, and Brokerage calculations). All C8 graphs and packets are 100% read-only projections over existing C0–C7 records with zero storage schema migrations, reusing canonical PlanFi engines directly (`$41,390.00` net proceeds / `$38,100.00` basis / `+$3,290.00` net realized gain / `$1,650.25` HSA unreimbursed carryforward in CPA Worked Case 1; `$362,500.00` NetWorthBridge parity and observable `$0.00` vs. `Unavailable` real-estate completeness in Spouse Worked Case 2).
