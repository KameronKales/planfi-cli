---
name: planfi-typed-operation
description: Maintain a PlanFi Go planning operation and its JSON CLI contract. Use when changing money types, adding operations, diagnosing Go/JSON differences or testing how callers pass optional inputs and handle failed writes.
---

# Maintain a PlanFi operation

Start in the CLI checkout. Read `AGENTS.md` and `docs/operations.md` for the current contract. From a built binary, inspect `planfi --json ops catalog` and `planfi --json ops schema NAME`. Identify whether the caller supplied a complete plan, needs a saved household, or needs a specialist calculator with its own input shape.

Follow the public call into `planning/`, the owning calculation, and the adapter in `cli/ops.go`. Register typed operations in `cli/ops_schema.go`. A standalone calculation should be callable in process without a datastore. A saved operation works through the household store’s transactions. Keep security valuation behind the quote interface and exercise it with a deterministic provider. When adding Invest plan fields, use the schema, units table and generation command in `AGENTS.md` to keep Go and JSON aligned.

Derive one expected result and pass the same synthetic input through a Go caller and the shipped command. Use an amount such as $10.07. Check both the amount and the period, and cover a known zero or missing observation where they differ. For JSON, check the exit code, envelope version, success result or structured error. Verify a field path when the contract promises one. Record whether the error gives callers enough detail to correct the input. Confirm the schema describes what the command actually emitted. For a malformed request, make sure no partial write survives.

For saved state, test the behavior affected by the change using the memory adapter and a temporary SQLite file. Use the PostgreSQL contract tests when a disposable server is available and the change touches storage. A Budget balance copy should keep the captured value. A saved link should refresh on projection. Invest also needs a path that uses only its own inputs. For revision-checked writes, exercise a stale revision.

Start with the focused checks in `AGENTS.md` and `cli/ops_schema_test.go`. Update the offline operation or integration guide alongside a changed public contract. Return a concrete input, the relevant Go field and JSON path, the observed values and any adapter or runtime that remains unverified.
