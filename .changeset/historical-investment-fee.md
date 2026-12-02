---
"planfi-cli": patch
---

Use effective annual asset fee retention in historical spending backtests.

Calculation impact: A flat $10,000 portfolio with a 1% annual fee and zero spending now closes at $9,900.00 after twelve months, previously $9,900.91. Rerun historical comparisons using a nonzero fee.

