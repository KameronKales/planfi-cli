---
"planfi-cli": minor
---

Wire DB-linked `hsa_strategy` and `healthcare_bridge` sections into `Household.OpportunityBrief` (`ops household-opportunity-brief`), extending canonical `sections` from 9 to 11 with single-snapshot `h.db.View` consistency and cent-exact parity to `CompareHSAStrategy` and `CompareHealthcareBridge`.

Calculation impact: Additive optional request fields (`hsaStrategy`, `healthcareBridge`) and two new canonical sections (`hsa_strategy`, `healthcare_bridge`). Existing 9 sections produce identical values; omitted `hsaStrategy` / `healthcareBridge` report `status: "insufficient_input"` (`not_configured`).
