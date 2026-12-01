---
"planfi-cli": minor
---

Model the survivor election on an assigned household pension in the CLI and Go API.

Calculation impact: Assign a recipient and beneficiary to a pension with a 50% survivor election. A $500 monthly pension already in payment now supplies $250 per month following the recipient’s death and $0 after both deaths. Previously the unassigned pension kept supplying $500. Existing unassigned plans require no migration.
