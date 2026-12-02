---
"planfi-cli": minor
---

Require known prior-year data for estimated-tax safe harbors.

Calculation impact: The bundled example previously returned $0 when prior-year tax was omitted. It now uses the $19,746 current-year target. Supply the filing confirmation, tax and AGI to elect the prior-year comparison.
