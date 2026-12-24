---
"planfi-cli": minor
---

Distinguish active vs stale/canceled recurring charges and normalize merchant punctuation in `detect-recurring-charges`

Calculation impact: `RecurringChargeCandidate` now reports `activityStatus` (`"active"` or `"stale_or_canceled"`) based on elapsed days from `latestDate` to `asOf` against the cadence threshold (>35d biweekly, >65d monthly, >130d quarterly, >400d annual). `totalAnnualizedCost` and `totalAnnualizedCreep` now sum only `"active"` candidates so canceled historical subscriptions no longer inflate active annual burn. Merchant grouping also normalizes separator punctuation (`*`, `#`, `-`, `/`) so statement variants such as `CLASSPASS MONTHLY` and `CLASSPASS* MONTHLY` consolidate into a single recurring stream.
