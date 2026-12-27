# Go contracts and SDK for the installed CLI

The CLI can generate deterministic, pure-stdlib Go wire types and typed `*Client` methods for a single operation, one operation domain, or the entire catalog listed by `planfi ops catalog`. Generate types using the same build your application invokes. These read-only commands work offline before a household is created.

## Single-operation declarations

```sh
planfi ops go set-opening-cash > set_opening_cash.go
planfi ops go list-budget-records > list_budget_records.go
planfi ops go -package myclient forecast > forecast.go
```

Each single-operation file emits the shared request/result wire types, `Request` and `Result` type aliases, and the corresponding typed method on `*Client`. Pass `-package NAME` to override the default `planfisdk` package name, or add global `--json` to wrap the generated source in an `apiVersion: 1` envelope.

## Bundled declarations (`-all` and `-domain DOMAIN`)

To generate one deterministic file for all operations or a single domain without duplicate shared structs, use `-all` or `-domain DOMAIN`:

```sh
planfi ops go -all > sdk/go/ops_gen.go
planfi ops go -domain forecast > planfi_forecast.go
```

Bundled files deduplicate canonical `planning.*` types (such as `Plan`, `DocumentRef`, and `ChangeProposal`), emit `cli`-private wrapper structs deterministically, and sort types and `*Client` methods by name:

- **Parameterless `struct{}`-input methods:** Operations whose registered input is empty `struct{}` (for example `list-budget-records` and `household-state`) emit parameterless methods (`client.ListBudgetRecords(ctx)`) that transmit `{}` on the wire.
- **Dual-form `ForecastInput`:** `forecast`, `forecast-summary`, and `validate-forecast` accept `ForecastInput{Plan: plan, Months: nil}` (marshaled as a bare `Plan` for a 12-month horizon) or `ForecastInput{Plan: plan, Months: &months}` (marshaled as `{"plan": ..., "months": N}`), matching `cli/ops_schema.go`.

## Use the pure-stdlib Go SDK (`sdk/go`)

Import `github.com/KameronKales/planfi-cli/sdk/go` (`package planfisdk`) when you want typed Go calls over a local `planfi` binary (`CLITransport`) or an external `planfi.http-ops/v1` gateway (`HTTPTransport`) without linking SQLite, PostgreSQL, or CGO into your service binary. Go's module-graph pruning keeps your consumer `go.mod` and `go.sum` free of storage/CGO dependencies. See [sdk/go/README.md](../sdk/go/README.md) for full examples.

```go
package main

import (
	"context"
	"fmt"
	"log"

	planfisdk "github.com/KameronKales/planfi-cli/sdk/go"
)

func main() {
	ctx := context.Background()
	client := planfisdk.NewClient(&planfisdk.CLITransport{
		Binary: "planfi",
		DB:     "./household.sqlite",
	})

	records, err := client.ListBudgetRecords(ctx)
	if err != nil {
		log.Fatal(err)
	}
	if !records.OpeningCash.IsKnown() {
		_, err = client.SetOpeningCash(ctx, planfisdk.CashRequest{
			Date:   "2026-01-01",
			Amount: planfisdk.USDFromCents(10001), // $100.01 exact cents
		})
		if err != nil {
			log.Fatal(err)
		}
	}
	fmt.Println("Opening cash known:", records.OpeningCash.IsKnown())
}
```

For remote calls over an external gateway implementing `planfi.http-ops/v1` (`POST <baseURL>/v1/ops/<op>`), construct `NewClient(&planfisdk.HTTPTransport{BaseURL: gwURL, ModifyRequest: ...})`. Attach authentication, HMAC signing, or host tenant headers inside `ModifyRequest(ctx, req, body)` rather than hardcoding policy in the SDK. See [HTTP Operations Gateway Contract (v1)](operations.md#http-operations-gateway-contract-v1).

## Wire-contract guarantees

- **Exact-cent money (`USD`, `CurrencyAmount`, `UnitPrice`):** `USD` serializes as `{"currency":"USD","amount":"..."}` with exact decimal strings (`NewUSD`, `USDFromCents`, `Cents()`). Sub-cent `USD` inputs are never silently rounded; `UnitPrice` preserves sub-cent share prices.
- **Exact share quantities (`ShareQuantity`):** Marshals and unmarshals raw JSON numbers with up to 6 fractional digits without IEEE 754 `float64` conversion.
- **Explicit missing vs. known zero (`Observation[T]`, `Balance`, `CurrencyValue`):** An unknown balance serializes as `{"status":"unknown"}` without `value`; a known zero serializes as `{"status":"known","value":{"currency":"USD","amount":"0.00"}}`. Check `obs.IsKnown()` or `v, ok := obs.Unwrap()` before displaying a balance.
- **Opaque string revisions (`Revision`):** All optimistic-concurrency and provenance revision fields serialize as canonical JSON strings.
- **Zero financial math in `sdk/go`:** The SDK is strictly an unprivileged wire transport and serialization layer; all validation, rounding, revision checks, and financial rules remain in the PlanFi engine.
