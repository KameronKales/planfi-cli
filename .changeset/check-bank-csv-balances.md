---
"planfi-cli": minor
---

Validate a deposit CSV's running bank balance against its supplied opening and each signed posting before preview or import.

Calculation impact: Starting at $100, a $5.05 debit and $3.01 debit imply $91.94. A bank line reporting $91.95 now prevents the checked import even if a later amount restores the expected final $92.95.
