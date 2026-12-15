---
"planfi-cli": patch
---

Add `-access ACCESS` (`none`, `read`, `write`, `action-dependent`) and `-exclude-deprecated` filter flags to `planfi ops catalog` and `planfi ops list`. Both flags compose cleanly with `-domain` and `-search`, fail closed with `invalid_input` on unknown `-access` values, and leave default unfiltered `ops catalog` output unchanged (`apiVersion: 1`).

Calculation impact: None.
