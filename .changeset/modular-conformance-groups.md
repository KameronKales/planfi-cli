---
"planfi-cli": patch
---

Support modular conformance case files under `examples/financial-cases/groups/*.json` in `check_conformance.py` and move the recent brokerage, Roth conversion, debt payoff, and mortgage refinance conformance groups into standalone group files so parallel PRs no longer conflict on `planning-conformance.json`.
