---
"planfi-cli": minor
---

**Breaking for Go callers.** Both Household scenario constructors return `(planning.ScenarioInfo, error)`. Capture the committed revision for the next edit, or discard the first result if you only need the error. The CLI continues to return the scenario ID and revision.

Calculation impact: Scenario creation and price validation report metadata. Forecast inputs, arithmetic and results are unchanged.
