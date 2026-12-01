---
"planfi-cli": minor
---

**Breaking**. Use one Invest plan across the CLI, Go library and typed operations. Monetary inputs use USD decimal strings, per-unit prices support subcent precision, and public plan fields cover all 96 Invest sections. Forecast receipt format 2 carries the canonical effective plan. See the Invest operations guide for the updated fields and migration examples.

Calculation impact: Equivalent inputs reproduce the same monthly balances. The synthetic $30,000 sample reaches $36,187.26 in month 12 and the financed-home and pension case opens at $201,800.00. Inputs that would lose precision now report an error before calculation.
