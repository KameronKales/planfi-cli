---
"planfi-cli": minor
---

Refresh a cached account register with current corrected bank postings, statement selection dates and removed original FITIDs.

Calculation impact: Replaying register changes preserves the amounts and allocations returned by a full refresh. A confirmed correction from -$75.50 to -$70.50 replaces the original row; a confirmed deletion removes it.
