---
"planfi-cli": minor
---

Complete composable `VisibilityPolicy/v1`, host-pinned `planfi mcp` visibility ceilings, Draft 2020-12 schema/SDK parity, offline trust-boundary docs, and reusable V7 (`#941`) adversarial visibility test hooks (#1196, #1197, #1198; completes #1030).

- Documents `VisibilityPolicy/v1`, additive `ScopeProjectionMeta/v1` (`viewScope: "custom"` + optional 64-hex `policyDigest` omitted for pure 6-preset calls), `planfi packet --visibility-policy FILE`, host-pinned `planfi mcp --visibility-policy FILE` / `--max-view-scope SCOPE` ceilings (`scope_widening_denied`, `policy_enforced_op_required`, `write_not_permitted`, `visibilityCeilingActive`), trust boundaries (projection vs. authentication, household isolation, and `C6`/`A3`/`A5` write authorization), and explicit v1 non-goals (cross-query difference-attack inference limits, stateless v1 with zero migrations, no implicit multi-hop traversal) across embedded `docs/walkthroughs/view-scope-graph-packets.md`, `docs/operations.md`, `docs/integration.md`, and `docs/architecture-map.md` (with runnable offline CLI examples and guide tests).
- Exports reusable V7 (`#941`) adversarial visibility test hooks in `planning/visibility_adversarial.go` (`DefaultVisibilityAdversarialFixture`, `RunVisibilityAdversarialSuite`, `VerifyVisibilityZeroExistenceOracle`, `VerifyVisibilityCeilingEscalation`, `VerifyVisibilityCrossPolicyCursorReplay`, `VerifyVisibilityReceiptRedaction`) and `cli/mcp_visibility_hooks.go` (`DefaultMCPVisibilityCeilingProbeConfig`, `DefaultMCPMaxScopeProbeConfig`, `RunMCPVisibilityCeilingProbes`) with unit and negative-control tests.
- Registers all `#1030` distributable files in `release-files.txt` and verifies source packaging checks.

Calculation impact: None (0-cent replay impact on all existing Budget, Review, Forecast, Brokerage, Graph, AuditLog, and Packet calculations). All 6 shipped C8 `ViewScope` presets (`full`, `spouse`, `cpa`, `estate_attorney`, `insurance_broker`, `executor`) remain 100% bit-for-bit identical.
