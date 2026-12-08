---
"planfi-cli": minor
---

Add opt-in Traditional IRA RMD aggregation (`iraRmdMode: "per_account" | "aggregate"`, optional `iraFundingOrder`) to `compare-rmd-schedule` under 26 CFR §1.408-8 Q&A-9 while keeping `workplace_pretax` 401(k)/403(b) plans strictly isolated under 26 CFR §1.401(a)(9)-8.

Calculation impact: Additive opt-in `iraRmdMode: "aggregate"` and `iraFundingOrder`; default (`"per_account"` / omitted) output is bit-for-bit identical to prior releases.
