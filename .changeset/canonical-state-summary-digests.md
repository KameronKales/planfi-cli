---
"planfi-cli": patch
---

Canonicalize JSON record payloads before hashing in `(*Household).StateSummary` (`ops household-state`) so identical household data produces byte-for-byte identical digests across `memory`, SQLite, PostgreSQL, and `storage.Copy` migrations.

Calculation impact: None (no financial calculation changes; `HouseholdState` digests are now canonicalized across storage backends).
