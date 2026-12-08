---
"planfi-cli": minor
---

Add optional dual-spouse HSA strategy support (`spouse` on `compare-hsa-strategy`) with IRS Form 8889 joint family limit splitting and per-spouse age-55+ catch-up isolation, fix saved scenarios with `spousalHsaAllocation` to resolve both spouses cleanly or fail closed (`status: "unsupported"`), and verify `CompareHSAStrategy` across memory, SQLite, and PostgreSQL backends.

Calculation impact: Single-owner `compare-hsa-strategy` results are unchanged. Dual-spouse family requests enforce exact Form 8889 joint family limit splits (in 24ths of cents, matching `internal/specialist/spousal_hsa.go`) and keep each spouse's $1,000 age-55+ catch-up strictly on that spouse's own HSA. Saved scenarios with `spousalHsaAllocation` no longer silently grant the full $8,750 family cap to a single owner.
