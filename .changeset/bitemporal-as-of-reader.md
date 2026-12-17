---
"planfi-cli": patch
---

Add universal bi-temporal `ReadAsOf`/`ScanAsOf` query primitives in `internal/storage/as_of.go` and `planning/as_of.go` along with single-snapshot read-only `(*planning.Household)` readers (`QuotesAsOf`, `ScenarioAsOf`, `EquityGrantsAsOf`, `RealEstatePropertiesAsOf`, `HSAReceiptsAsOf`, `ReportingCurrencyAsOf`, and `HouseholdSnapshotAsOf`) supporting inclusive `(effectiveAt <= EffectiveDate, recordedAt <= RecordedCutoff)` filtering, highest `(effectiveAt, revision)` winner selection, tombstone exclusion (`IncludeTombstoned` opt-in), fail-closed `ErrUnsupportedSchemaVersion` on future-version revisions, and graceful pre-v13 read-only fallback without file mutation (slice 5 of capability `#771`, `#784`).

Calculation impact: Additive read-only bi-temporal snapshot APIs only; no existing financial calculation formula, forecast projection, or saved receipt output changes. Worked boundary cases T-1 through T-5, `TestScaleHouseholdSmoke`, decision conformance, negative control, and peer benchmarks pass with zero numerical delta.
