---
"planfi-cli": minor
---

Breaking (pre-`v1.0.0` API consistency): migrate `ForecastReceipt.ScenarioRevision` from `int64` to `planning.Revision` (canonical JSON string wire token), bump forecast receipt formats from v4/v5 to v6/v7 (rejecting legacy v4/v5 receipts with `incompatible_version` and empty/`"0"` `scenarioRevision` on replay), enforce uniform string revision schema types across every registered operation via `TestUniformRevisionSchemaType`, and synchronize conformance, verification, TypeScript consumer, and smoke-release fixtures.

Calculation impact: None. Zero financial calculation formulas, tax brackets, RMD tables, withdrawal rules, rounding rules, or market history series change. Forecast receipt v6/v7 captures and replays identical monetary rows (`$30,000.00 -> $36,187.26` sample forecast and `$1,100.07` linked Budget cash); only the receipt provenance `scenarioRevision` token moves from a JSON integer to a canonical JSON string and format versions advance `4 -> 6` and `5 -> 7`. All decision conformance cases and peer benchmarks pass unchanged.
