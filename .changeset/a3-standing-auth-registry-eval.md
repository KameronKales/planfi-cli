---
"planfi-cli": minor
---

Implement the single canonical default-deny standing-authorization registry (`planning/standing_auth_registry.go`), exact-cent materiality helpers (`planning/standing_auth_materiality.go`), 6-level deterministic `EvaluateAuthorization` (`planning/standing_auth_eval.go`), failing-gate writer-spy invariance guard (`planning/standing_auth_invariance_test.go`), bidirectional write-op CI guard (`TestAllRegisteredWriteOpsClassifiedForStandingAuth`), and 5 new governance CLI ops (`save-standing-authorization`, `get-standing-authorization`, `list-standing-authorizations`, `revoke-standing-authorization`, `evaluate-authorization`) with Draft 2020-12 schemas, embedded examples, docs, and Go SDK codegen parity (slice `#1175` of capability `#930`).

Calculation impact: None. New governance operations and read-only authorization evaluation only; all existing financial formulas, balance sheet computations, projections, tax calculations, and historical replays are unchanged.
