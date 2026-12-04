---
"planfi-cli": minor
---

Add revision-checked delete/archive operations across secondary domains: `delete-merchant-rule`, `delete-category-spending-target`, `archive-investment-account` (with `includeArchived` filter support), and `archive-lender-loan`.

Calculation impact: Deleting a merchant rule or category spending target removes future rule/target matching without altering posted cash. Archiving an investment account or lender loan hides it from default active listings while preserving all historical statements, valuations, loan registers, and forecast receipts.
