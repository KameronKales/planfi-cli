# Validation Package Guidelines

## Plan Schema & Units Alignment
- Keep `internal/validation/schemas.json` and Go validators strictly aligned with `internal/planwire/units.tsv` and generated `planning/model_gen.go`.
- Whenever adding or modifying numeric plan fields (including nested array items), classify every new path in `internal/planwire/units.tsv` and run `go generate ./planning`.

## Error Reporting & Wire Boundaries
- Return deterministic, field-level validation errors with RFC 6901 JSON pointers so CLI `ops` callers receive actionable `error.pointer` diagnostics.
- Reject impossible or contradictory elections explicitly rather than coercing invalid inputs silently.

## Focused Verification
```sh
go generate ./planning
go test ./internal/validation ./internal/planwire ./planning -count=1
```
