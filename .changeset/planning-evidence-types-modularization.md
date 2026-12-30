---
"planfi-cli": patch
---

Internally modularize `planning/evidence_types.go` (4,863 LOC) into five cohesive domain files within `package planning` (`planning/evidence_types.go`, `planning/evidence_ref_types.go`, `planning/evidence_intake_types.go`, `planning/evidence_conflict_types.go`, and `planning/evidence_discovery_types.go`, each under 1,500 LOC), extend the AST forbidden-import purity guard in `planning/evidence_types_test.go` across all five files, and register the four new files in `release-files.txt` (`#1233`).

Calculation impact: None. Pure intra-package source-file modularization with zero behavioral, formula, exported Go API, or JSON wire changes. Equivalence is verified by zero exported `go doc -all ./planning` drift (0 lines added/removed), passing `go test ./planning/... -count=1`, `go test ./cli -run '^TestOperationContracts$' -count=1`, `go test ./cmd/planfi -run '^TestTypedOperationsWire$' -count=1`, `go test ./internal/storage -count=1`, `go vet ./...`, and `python3 scripts/package-release.py --check-sources`.
