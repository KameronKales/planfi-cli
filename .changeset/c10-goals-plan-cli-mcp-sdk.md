---
"planfi-cli": minor
---

Register the remaining 6 `BaselineFinancialPlan` and `EvaluateGoalFeasibility` typed v1 CLI operations in domain `goals` (`save-baseline-plan`, `get-baseline-plan`, `list-baseline-plan-revisions`, `archive-baseline-plan`, `evaluate-baseline-plan`, and `evaluate-goal-feasibility`, bringing domain `goals` to all 15 operations: 6 write, 9 read; 222 canonical via `-exclude-deprecated` / 229 full catalog including 7 deprecated aliases), add Draft 2020-12 request/result schemas and synthetic offline examples, verify MCP default read-only (`mode=ro`) vs `--allow-writes` gating and C6 `stage-change-proposal` staging across all 15 `goals` operations while preserving the exact 7 curated MCP tools, and verify TypeScript and Python SDK codegen and end-to-end client parity (slice of capability `#936`, `#980`).

Calculation impact: Additive only. No existing `EvaluateGoalFeasibility`, `EvaluateBaselinePlan`, forecast, balance sheet, tax, budget, or historical replay engine numbers or formulas are modified; all 978 passing decision conformance cases (0 failed, 23 unsupported, 40 insufficient input), negative control checks, and peer benchmarks remain unchanged.
