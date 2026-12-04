---
"planfi-cli": minor
---

Add typed manual transaction entry (`save-manual-posting`, `void-manual-posting` / `Household.SaveManualPosting`, `Household.VoidManualPosting`) and single-occurrence recurring bill overrides (`set-bill-override` / `Household.SetBillOverride`).

Calculation impact: A manual -$42.15 grocery posting reduces checking cash and the groceries envelope by $42.15, and voiding it restores both. Overriding a $140.00 monthly bill to $185.00 for one month updates only that month's projected cash while leaving future occurrences at $140.00.
