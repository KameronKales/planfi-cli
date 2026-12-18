---
"planfi-cli": minor
---

Hydrate optional `HouseholdMandate` defaults in `MonthEndSweepReview` (`reserveFloor` from `cashReserveFloor`) and `InventoryRebalance` (`targets` from `allocationTargets` and `rebalanceBandPct` from strictest `min(bandBps) / 10000.0`, with an explicit assumption note when `bandBps` is heterogeneous), attach optional `mandateApplied` provenance only when hydrated, honor explicit request overrides (including `$0.00` and `0.0`) 100%, and update Draft 2020-12 operation schemas (`#878`, slice of `#776`).

Calculation impact: Additive default hydration for omitted optional policy fields when an active `HouseholdMandate` exists, with zero changes to any calculation formula or explicit-request output; when no active mandate exists, omitting `reserveFloor` or `targets` preserves the exact existing `ErrInvalidInput` pointers (`/reserveFloor`, `/targets`) and explicit requests produce 0-cent / 0-byte regression across all existing conformance cases and peer benchmarks.
