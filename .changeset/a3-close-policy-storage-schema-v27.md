---
"planfi-cli": minor
---

Add strictly additive SQLite/PostgreSQL migration `027.sql` (`close_policy` and `close_policy_revision`) and singleton `ClosePolicy` C0 versioned storage with embedded `time/tzdata` IANA timezone validation, zero-clock deterministic `ResolveCloseAsOfDate`, and 4-way storage/Copy/Snapshot/Verify/Staging/AuditLog/HouseholdState/ViewScope parity.

Calculation impact: None for existing Invest forecasts, Budget schedules, balance sheets, or C7 `MonthlyClose` / `NetWorthBridge` calculations ($0.00 delta; full numerical equivalence preserved). `ClosePolicy` introduces additive C0 policy persistence and deterministic `ResolveCloseAsOfDate` / `ResolveCloseInstant` civil-date resolution via embedded stdlib `time/tzdata` while keeping C7's 21-domain `monthlyCloseDomainDigests` unchanged so policy updates never alter `changedSinceClose`.
