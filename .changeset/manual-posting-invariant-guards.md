---
"planfi-cli": patch
---

Enforce destination and linked-record invariants in `SaveManualPosting` and `VoidManualPosting`: reject USD manual postings against existing native-currency or credit-card destinations (with `/destination` RFC 6901 pointer), and reject voiding postings linked to a loan payment or transfer.

Calculation impact: Existing valid manual postings on cash destinations are unchanged; invalid writes that previously bypassed native-currency, credit-card, or linked loan/transfer guards now fail closed with `invalid_input`.
