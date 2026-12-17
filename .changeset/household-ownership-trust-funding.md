---
"planfi-cli": minor
---

Add the C1 household ownership and trust-funding decision conformance suite (`examples/financial-cases/groups/household-ownership-trust-funding.json`), runnable offline temporary-household walkthrough (`docs/walkthroughs/household-ownership.md`), `docs/operations.md` and `docs/storage.md` documentation covering schema v14 compatibility, evidence gaps, and non-legal audit limits, and `release-files.txt` manifest registration for capability `#772`.

Calculation impact: Zero historical replay delta on existing forecasts, saved receipts, household reviews, or prior conformance groups. This slice adds conformance coverage (including fail-closed `9999`/`10001` bps checks, `3333+3333+3334` bps splits, pending-to-funded trust retitling, minor-child guardianship, retirement/HSA checks across `$0.00`/`unknown`/`$10.07` balances, `pod_tod` probate screening, failed-write immutability, and explicit `unsupported` vs. `insufficient_input` cases), offline docs/walkthroughs, and release-manifest registration for the strictly additive C1 ownership operations. Companion website walkthrough updates in `holdequity/planfi-app` will follow after the CLI PR merges.
