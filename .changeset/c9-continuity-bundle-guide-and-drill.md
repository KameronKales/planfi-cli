---
"planfi-cli": minor
---

Add the offline encrypted Family Continuity Bundle recovery walkthrough (`planfi guide continuity-bundle`), update `docs/architecture-map.md` for `planning/continuity`, `internal/packethtml`, migrations `001.sql`–`025.sql`, all 20 registered `ops` domains, and the ADR-0006 trust boundary, and add the end-to-end CLI recovery drill (`cmd/planfi/continuity_bundle_test.go`) across standard and `-tags planfi_nosqlite` builds. Core v1 documents command-line unlock only (or embeddable Go library via `planning/continuity`) until a separate maintainer decision and ADR authorize a terminal-free recovery helper.

Calculation impact: None. Adds offline documentation, architecture-map updates, and end-to-end CLI recovery tests with zero changes to financial formulas or rounding rules.
