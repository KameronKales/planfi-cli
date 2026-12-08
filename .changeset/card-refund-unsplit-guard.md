---
"planfi-cli": patch
---

Reject clearing allocations (`allocations: []`) on credit-card refund postings in `attribute-bank-posting` with `invalid_input` at `/allocations` so `cardPaymentReserve` cannot leak into `unassigned`, add per-field RFC 6901 error pointers for missing required fields, and expand split-transaction lifecycle and cross-feature verification.

Calculation impact: Credit-card refund postings can no longer be unsplit into unallocated income rows; existing valid split, unsplit debit, and deposit refund flows are unchanged.
