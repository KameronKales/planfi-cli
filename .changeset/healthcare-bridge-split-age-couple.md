---
"planfi-cli": minor
---

Support split-age couple Medicare transitions (`spouseTransition`) in `compare-healthcare-bridge`, keeping tax-household FPL size unchanged (IRC §36B(d)(1)) while switching ACA and optional COBRA premiums to single-spouse post-transition quotes starting at `firstMedicareStartMonth` (including mid-year transitions and MAGI sensitivity) and satisfying `requiredTreatments: ["couple_split_age_medicare"]`.

Calculation impact: Additive optional `spouseTransition` input; requests omitting `spouseTransition` produce identical byte-for-byte results to prior releases.
