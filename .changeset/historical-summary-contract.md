---
"planfi-cli": patch
---

Correct historical portfolio longevity summaries and reject invalid backtest assumptions in Go and the CLI. Missing or incompatible historical results now return a diagnostic when comparing early returns.

Calculation impact: Two historical windows that fund one and two monthly withdrawals now report a median of 1.5 months. Invalid allocation fractions, such as 60 entered for 60%, return an error.
