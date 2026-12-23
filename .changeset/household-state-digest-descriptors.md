---
"planfi-cli": patch
---

Replace the linear `preC5OverallDigest` / `preC6OverallDigest` / `preC7OverallDigest` / `preA1OverallDigest` helper ladder and nested compatibility pyramid in `planning` with a single canonical ordered 25-domain `householdStateDomains` descriptor table (`computeHouseholdOverallDigest`, `diffHouseholdDomains`, and `digestMatchesHouseholdState`), add bit-for-bit `b0387de` digest parity and out-of-order/tamper boundary regression tests across memory and SQLite stores, and document the descriptor table and sequential SQLite migration numbering invariant in `docs/household-sync.md` (slice of capability `#1034`, `#1040`).

Calculation impact: None. Zero financial calculations, exported Go APIs, or JSON wire contracts change. Equivalence is verified bit-for-bit against the `b0387de` 25-domain SHA-256 overall digest on empty (`3b29b72e3e9d18ba7cc5be588f2d02664d17fa9ff6efdd5520abcebd1cdf658e`) and multi-domain populated households across both memory and SQLite stores (`TestHouseholdStateOverallDigestParityWithB0387DE`), across all legacy and out-of-order capability token and fail-closed tamper boundaries (`TestHouseholdChangesDescriptorCompatibilityAndTamperBoundaries`), and across the full 949-case decision conformance suite (`FAIL=0`).
