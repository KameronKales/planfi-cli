---
"planfi-cli": minor
---

Add dual-spouse (multi-owner) household support to `compare-rmd-schedule` via optional `owners[]` (`id`, `birthDate`), `accounts[].ownerId`, optional `rows[].ownerId`, and unified saved multi-owner `scenarioId` evaluation without `ownerId`.

Calculation impact: Additive opt-in multi-owner contract enforcing independent per-owner SECURE 2.0 RMD start ages (e.g., 1951–1959 age 73 vs. 1960+ age 75), independent per-owner `$111,000.00` 2026 QCD limits (`$222,000.00` combined for two spouses, rejecting `$111,000.01` for either spouse), per-owner age-70½ QCD checks, per-owner Traditional IRA aggregation isolation under 26 CFR §1.408-8 Q&A-9, and combined household `totals`. Single-owner requests omit `rows[].ownerId` and produce byte-for-byte identical outputs; multi-owner saved `scenarioId` requests without `ownerId` now evaluate all resolved spouses instead of returning `invalid_input` (while rejecting ambiguous owner-to-account or ambiguous DOB mappings with exact RFC 6901 pointers).
