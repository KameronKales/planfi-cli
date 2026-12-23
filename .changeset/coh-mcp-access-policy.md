---
"planfi-cli": minor
---

Unify MCP Layer-1 and Layer-2 access control behind a single fail-closed `evaluateMCPAccessPolicy` seam with explicit per-operation `action-dependent` read-only predicates (`use-budget-cash` `action: "status"` and `ingest-normalized-batch` strict boolean `dryRun: true`), register `ingest-normalized-batch` as `action-dependent`, and enforce SQLite `mode=ro` (`withReadOnlyHousehold`) for direct CLI and read-only MCP `ingest-normalized-batch` `dryRun: true` requests while failing closed with `write_not_permitted` on `dryRun: false`, omitted, non-boolean, duplicate-key, or malformed requests.
