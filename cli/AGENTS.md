# CLI Package Guidelines

## Typed Operations & Schema Alignment
- Keep `cli/ops.go` (and domain files `cli/ops_<domain>.go`), `cli/ops_schema.go`, and `cli/ops_schema_test.go` (`TestOperationContracts`) strictly aligned.
- Register every new or modified operation in `cli/ops_schema.go` using the exact request and result types handled by its dispatcher, and exercise a public request/result fixture in `TestOperationContracts`.
- Return RFC 6901 JSON pointers (`contractjson.At(...)`) in `error.pointer` for input validation failures so callers can pinpoint invalid fields.

## Compact Schema & Cross-Platform Rules
- Validate `-compact` schemas and `$ref` URN targets (`urn:planfi:schema:...`) whenever changing operation schemas or examples.
- Keep JSON transport UTF-8 safe and avoid Unix-only path assumptions so Windows, macOS, and Linux binaries behave identically.

## Focused Verification
```sh
go test ./cli -count=1 -run '^(TestOperationContracts|TestCompactOperationSchema|TestCompactSchemaReferenceTargets)$'
go test ./cmd/planfi -run '^TestTypedOperationsWire$' -count=1
```
