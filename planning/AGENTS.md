# Planning Package Guidelines

## Public API & Wire Contracts
- Preserve `apiVersion: 1` compatibility across all exported types, methods, and JSON tags.
- Use `planning.USD` and `planning.Balance` for USD money contracts, and `planning.CurrencyAmount` / `planning.CurrencyValue` (or the operation's explicit `Observation[T]` / known-unknown status type) for native-currency reporting. Never introduce raw `float64` money fields in public wire structs.
- Keep zero balances and zero amounts explicitly observable; distinguish known zero from unknown/missing inputs.

## Schema & Code Generation
- When adding or modifying Invest plan fields, update the validation schema and classify every new numeric path (including nested array elements) in `internal/planwire/units.tsv`.
- Run `go generate ./planning` to regenerate `planning/model_gen.go` and commit the result cleanly with zero diff after regeneration.

## Focused Verification
```sh
go generate ./planning
go test ./internal/planwire ./planning -count=1
go run ./examples/go-household
```
