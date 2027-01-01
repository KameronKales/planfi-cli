---
"planfi-cli": minor
---

Enforce `planfi mcp --standing-auth --actor <ID>` (with optional `--standing-auth-as-of <YYYY-MM-DD|RFC3339>` or host-injected `time.Now().UTC()`) Layer 1/Layer 2 cooperative write fence and MCP catalog `permitted` parity derived strictly from `planning/standing_auth_registry.go`, denying `record-sync-coverage` and all non-allowlisted writes before DB write open while preserving default read-only and `--allow-writes` MCP backward compatibility (#1179).

Calculation impact: None. Pure MCP transport gating and Layer 1/Layer 2 scope wiring delegating to existing `planning` standing-authorization registry and transactional materiality evaluators.
