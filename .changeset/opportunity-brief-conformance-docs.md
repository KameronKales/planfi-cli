---
"planfi-cli": patch
---

Add an independent financial conformance suite (`examples/financial-cases/groups/household-opportunity-brief.json`) and a runnable offline synthetic guide in `docs/operations-forecasts.md` (`planfi guide operations-forecasts`) for `ops household-opportunity-brief`.

Calculation impact: None; adds enduring CLI conformance coverage (overdraft vs `$0.00` boundary, partial calendar coverage, bill variance false-positive guard, clean vs IRA-wash TLH priority, cross-domain urgency ordering, ACA 400% FPL cliff Roth headroom, and negative-net-worth mortgage refinance gating) and offline documentation without altering engine formulas.
