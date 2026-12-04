---
"planfi-cli": minor
---

**Breaking:** `ops save-quotes` and `Household.SaveQuotes` now return the normalized committed `QuoteObservation` items instead of an empty `{}` / error-only result.

Calculation impact: Saving quotes returns normalized observation metadata (`symbol`, subcent `price`, UTC `asOf`, `source`). Quote validation, storage, and holding valuations are unchanged: a saved `$42.125` price still values two shares at `$84.25`.
