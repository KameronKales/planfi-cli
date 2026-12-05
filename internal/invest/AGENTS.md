# Invest Package Guidelines

## Financial Calculation & Rounding Rules
- Keep forecast, withdrawal, tax, and specialist calculations in their owning engine packages so the Go library and CLI share one implementation.
- Preserve end-of-period posting and documented rounding invariants; never silently alter expected conformance numbers without an independent derivation.
- Follow `planfi-model-audit` for formula changes: verify opening and projected values against independently derived cash flows or cited statutory rules, and include a `Calculation impact:` section in the Changeset.

## Offline Data & Quote Providers
- Keep all unit and conformance tests strictly offline using synthetic households and local fake `quotes.Provider` implementations; never hit live market feeds in tests.
- Verify saved quote observations replay deterministically offline.

## Focused Verification
```sh
go test ./internal/invest -count=1
go test ./cmd/planfi -run '^TestInterchangeableQuoteProvidersAndOfflineForecast$' -count=1
```
