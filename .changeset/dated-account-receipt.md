---
"planfi-cli": patch
---

Align selected investment statements with Budget cash at the same close and capture these sources for offline receipt replay.

Calculation impact: Combining January checking of $1,000 with a February brokerage statement of $500 after a $500 transfer previously counted $1,500. The CLI and Go API now reject these mixed dates. Selecting both February closes gives $500 checking plus $500 brokerage, or $1,000. Forecasts using independent cash remain available.
