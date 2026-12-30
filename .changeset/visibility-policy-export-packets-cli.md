---
"planfi-cli": minor
---

Wire `VisibilityPolicy/v1` into `ContinuityPacket`, `OwnershipPacket`, `EstatePacket`, `ExportPacket`, and the `planfi packet --visibility-policy` CLI surface (#1195, Wave 2 of #1030).

- Adds optional `visibilityPolicy` (mutually exclusive with `viewScope`, failing closed with `ErrInvalidInput` at `/visibilityPolicy`) to `planning.ContinuityPacketRequest`, `planning.OwnershipPacketRequest`, `planning.EstatePacketRequest`, and `planning.ExportPacketRequest`, and refreshes `sdk/go/ops_gen.go` for `ExportPacketRequest.VisibilityPolicy`.
- Replaces all remaining inline `ViewScope` checks in `planning/packet_continuity.go` and `planning/packet_ownership_estate.go` with `CompiledVisibilityPolicy` evaluations, propagates the compiled policy through embedded `householdGraphTxWithPolicy` and `RenderHouseholdGraphSVG`, enforces `allowAssetRefs`, `denyAssetRefs`, `taxYears`, `effectiveRange`, and `SanitizeErrorForPolicy`, and updates `ContinuityPacket.Validate()` and `ExportPacketResult.Validate()` to accept `ViewScopeCustom` + 64-hex `PolicyDigest`.
- Dispatches `VisibilityPolicy` cleanly through `planning.ExportPacket` and `planning.ExportPacketFromReader` to all 5 packet kinds (`spouse`, `continuity`, `ownership`, `cpa`, `estate`) across JSON, CSP-hardened HTML, and standalone SVG (`ownership`/`estate`).
- Adds `planfi packet --visibility-policy FILE` in `cli/packet.go` backed by the bounded strict parser `planning.ParseVisibilityPolicyFile` (64 KiB cap, no unknown fields, RFC 6901 error pointers, never falling back to `full`), rejects simultaneous `--scope` + `--visibility-policy` at `/visibilityPolicy`, and sanitizes custom-policy HTML rendering errors in `RenderExportPacketHTML` while keeping HTML renderers thin with zero policy logic.

Calculation impact: None (0-cent replay impact on all existing Budget, Review, Forecast, Brokerage, Graph, AuditLog, and Packet calculations). All 6 shipped C8 `ViewScope` presets (`full`, `spouse`, `cpa`, `estate_attorney`, `insurance_broker`, `executor`) remain 100% bit-for-bit identical across JSON, `PacketDigest`, HTML, and SVG (`INV-1030-01`).
