---
"planfi-cli": patch
---

Internally modularize `planning/data_source_types.go` (3,555 LOC) into five cohesive files (`planning/source_target_ref.go`, `planning/data_source_types.go`, `planning/sync_coverage_types.go`, `planning/source_record_types.go`, and `planning/ingest_batch_types.go`) and `planning/ingest_portfolio.go` (2,716 LOC) into four cohesive files (`planning/ingest_portfolio.go`, `planning/ingest_portfolio_brokerage.go`, `planning/ingest_portfolio_valuations.go`, and `planning/ingest_portfolio_liabilities_payroll.go`) within `package planning`, all `<= 1,100 LOC`, register the added files in `release-files.txt`, and extend `TestA1ContractFilesHaveZeroNetHTTPImports` across all split A1 contract files (slice of capability `#1034`, `#1043`).

Calculation impact: None. Pure intra-package source-file modularization with zero behavioral, formula, exported Go API, or JSON wire changes. Equivalence is verified by zero exported `go doc -all ./planning` drift (0 lines added/removed), passing `go test ./planning ./cli ./cmd/planfi -count=1` and `TestTypedOperationsWire`, full decision conformance parity (`PASS=949`, `FAIL=0`, `UNSUPPORTED=22`, `INSUFFICIENT_INPUT=40`), negative-control gate verification (`scripts/test-conformance-gate.py`), and `examples/benchmarks/verify.py`.
