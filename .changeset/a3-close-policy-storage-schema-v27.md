---
"planfi-cli": minor
---

Add strictly additive SQLite migration `027.sql` (`close_policy` and `close_policy_revision`; PostgreSQL stores these logical collections in its existing `planfi.record` table) and singleton `ClosePolicy` C0 versioned storage with pinned embedded IANA zoneinfo validation, zero-clock deterministic `ResolveCloseAsOfDate`, and 4-way storage/Copy/Snapshot/Verify/Staging/AuditLog/HouseholdState/ViewScope parity.

Calculation impact: None for existing Invest forecasts, Budget schedules, balance sheets, or C7 `MonthlyClose` / `NetWorthBridge` calculations ($0.00 delta; full numerical equivalence preserved). `ClosePolicy` introduces additive C0 policy persistence and deterministic `ResolveCloseAsOfDate` / `ResolveCloseInstant` civil-date resolution via PlanFi's pinned embedded IANA zoneinfo database while keeping C7's 21-domain `monthlyCloseDomainDigests` unchanged so policy updates never alter `changedSinceClose`.
