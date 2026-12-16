---
"planfi-cli": patch
---

Add the exact-cent IRC §223 HSA contribution-pace engine (`planning/paycheck_pace_hsa.go`, `planning/paycheck_pace_hsa_test.go`) implementing whole-cent floor monthly proration, `lastMonthRule` testing-period overrides, separate non-transferable age-55+ catch-ups, employer/prior-employer room accounting, and MFJ Form 8889 24ths-of-cents shared family allocation matching `internal/specialist/spousal_hsa.go` as slice 3 of capability `#755` (`#759`).

Calculation impact: Additive internal `planning` HSA pacing helper only; no existing CLI operation, forecast engine formula, or saved receipt output changes. All existing decision conformance groups and negative controls pass with zero numerical delta.
