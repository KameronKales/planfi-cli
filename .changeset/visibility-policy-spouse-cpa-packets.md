---
"planfi-cli": minor
---

Wire `VisibilityPolicy/v1` into `SpousePacket` and `CPAPacket` with exact-cent anti-inference and thin CPA HTML rendering (#1194, Wave 2 of #1030).

- Adds optional `visibilityPolicy` (mutually exclusive with `viewScope`, failing closed with `ErrInvalidInput` at `/visibilityPolicy`) to `planning.SpousePacketRequest` and `planning.CPAPacketRequest`.
- Threads `CompiledVisibilityPolicy` through `planning/packet_spouse.go`, enforcing `allowAssetRefs`/`denyAssetRefs`/`effectiveRange` and Financial Case F-1 exact-cent anti-inference: visible items preserve exact-cent valuations and observed `$0.00` (`known`), missing valuations on visible items appear in `MissingInputs` while omitted assets never appear in `MissingInputs`, subsetted sleeves carry `PolicyOmitted: true` with visible-only `KnownTotal`, and top-level `KnownAssets`/`KnownLiabilities`/`KnownNetWorth`/`NetWorth` remain `Unknown`.
- Threads `CompiledVisibilityPolicy` through `planning/packet_cpa.go`, enforcing Financial Case F-2 exact-cent visible-only realized gain rollups, DB-independent `PolicyOmittedDomains` on denied domains such as `hsa-receipt`, and fail-closed rejection at `/taxYear` when `EffectiveTaxYear()` falls outside `visibilityPolicy.taxYears`.
- Removes the direct `planning.ScopeAllowsDocumentURI` check from `cli/packet_cpa_html.go` so the HTML renderer stays thin (Principle 3) and renders document URIs strictly from engine-redacted `ProjectedDocumentRef.URI != ""` while preserving CSP hardening.

Calculation impact: None (0-cent replay impact on all existing Budget, Review, Forecast, Brokerage, Graph, AuditLog, and Packet calculations). All 6 shipped C8 `ViewScope` presets (`full`, `spouse`, `cpa`, `estate_attorney`, `insurance_broker`, `executor`) remain 100% bit-for-bit identical in JSON, `PacketDigest`, and HTML output (`INV-1030-01`).
