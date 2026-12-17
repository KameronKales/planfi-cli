---
"planfi-cli": patch
---

Wire atomic dual-write `VersionedEnvelope` revision logging for scenario (`v1/scenario_rev`) and quote (`v1/quote_obs`) mutations across `internal/storage/scenario.go`, `planning/scenarios.go`, `internal/invest/reference.go`, and `internal/invest/migrate.go`, including lazy pre-v13 seeding via `SeedPrior` and zero revision noise on idempotent no-op writes or stale-quote rejections (slice 3 of capability `#771`, `#782`).

Calculation impact: Internal storage dual-write revision logging only; no financial calculation formula, forecast projection, quote valuation rule, or saved receipt output changes. Decision conformance (`761 PASS`, `0 FAIL`, `3 UNSUPPORTED`, `16 INSUFFICIENT_INPUT`), negative control, and peer benchmarks pass with zero numerical delta.
