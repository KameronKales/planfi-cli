---
"planfi-cli": patch
---

Accept negative stock-return assumptions in guided Invest setup. Enter -20 at the percentage prompt for a 20% annual loss.

Calculation impact: The guided flow now saves the same -0.20 annual assumption already supported by the shared engine. A $25,000 stock balance falls to $20,000 over one year with no deposits. Existing projections keep their results.
