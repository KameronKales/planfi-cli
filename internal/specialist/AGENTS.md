# Specialist Package Guidelines

## Statutory Tax Rules & Historical Replay
- Keep U.S. federal/state tax brackets, RMD life-expectancy tables, Social Security thresholds, and HSA/529/IRMAA limits versioned by tax year (`tax-rules-<year>.json`) so prior-year forecasts replay identically.
- Follow `planfi-tax-year-rollover` when adding a new tax year and `planfi-model-audit` when changing any formula or statutory threshold.
- Record unsupported tax elections and incomplete inputs separately; never silently approximate an unsupported rule.

## Verification & Release Impact
- Cross-check federal tax changes against the independent PSL Tax-Calculator reference suite and run the full decision conformance suite plus its negative controls.
- Document every numerical change in a Changeset with a `Calculation impact:` section per `docs/releases.md`.

## Focused Verification
```sh
go test ./internal/specialist -count=1
go test ./cmd/planfi -run '^(TestTax|Test.*RMD|TestRoth|TestMedicare)' -count=1
```
