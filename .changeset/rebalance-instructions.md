---
"planfi-cli": patch
---

Validate target uniqueness and replacement-purchase dates before planning rebalancing trades.

Calculation impact: Two 50% target rows for the same class previously produced a plan targeting only 50% of assets. The calculator now identifies the repeated class. Combine its weights into one row and correct invalid dates before recalculating.

