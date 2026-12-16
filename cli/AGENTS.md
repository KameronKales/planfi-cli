# CLI Package Guidelines

## Typed Operations & Schema Alignment
- Keep `cli/ops.go` (and domain files `cli/ops_<domain>.go`), `cli/ops_schema.go`, and the operation contract suites (`cli/ops_<domain>_schema_test.go` or dedicated `cli/ops_<feature>_schema_test.go`, registered via `registerOperationContractSuite` and run by `TestOperationContracts` in `cli/ops_schema_test.go`) strictly aligned.
- Register every new or modified operation via `registerOperation`, `registerOperationDispatcher`, and `registerOperationSchema` in its domain/feature file (`cli/ops_<domain>.go` or `cli/ops_<feature>.go`) rather than editing `cli/ops.go` or `cli/ops_schema.go`, using the exact request and result types handled by its dispatcher, and add its public request/result fixture in `cli/ops_<domain>_schema_test.go` (or a dedicated `cli/ops_<feature>_schema_test.go`) via `registerOperationContractSuite` rather than appending directly to `cli/ops_schema_test.go`.
- Return RFC 6901 JSON pointers (`contractjson.At(...)`) in `error.pointer` for input validation failures so callers can pinpoint invalid fields.

## Compact Schema & Cross-Platform Rules
- Validate `-compact` schemas and `$ref` URN targets (`urn:planfi:schema:...`) whenever changing operation schemas or examples.
- Keep JSON transport UTF-8 safe and avoid Unix-only path assumptions so Windows, macOS, and Linux binaries behave identically.

## Focused Verification
```sh
go test ./cli -count=1 -run '^(TestOperationContracts|TestCompactOperationSchema|TestCompactSchemaReferenceTargets)$'
go test ./cmd/planfi -run '^TestTypedOperationsWire$' -count=1
```
