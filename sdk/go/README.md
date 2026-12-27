# PlanFi Go Client (`sdk/go`)

Pure Go standard-library, zero-CGO typed wire client (`package planfisdk`) for PlanFi operations over local CLI subprocesses (`CLITransport`) or external `planfi.http-ops/v1` HTTP gateways (`HTTPTransport`).

## Installation and zero-CGO module pruning

Import `github.com/KameronKales/planfi-cli/sdk/go` from your Go 1.26.5+ module:

```sh
go get github.com/KameronKales/planfi-cli/sdk/go@latest
```

`sdk/go` imports **only Go standard-library packages**—zero CGO, zero external modules, and zero imports of `planning`, `household`, or `internal/*`. Under Go's module-graph pruning, importing `sdk/go` keeps your consumer `go.mod`, `go.sum`, and `CGO_ENABLED=0` binaries free of SQLite, PostgreSQL, and `golang.org/x/crypto`.

Run the SDK test suite offline:

```sh
CGO_ENABLED=0 go test ./sdk/go -count=1
```

## Local CLI usage (`CLITransport`)

`CLITransport` invokes `<Binary> --json [--db <DB>] ops <op>` offline (falling back to `PLANFI_BIN` or `"planfi"` when `Binary` is empty), enforces `Timeout` (default `30s`) and `MaxOutputBytes` (default `64 MiB`), and also implements `MetadataTransport` for `Version`, `Catalog`, `HasOperation`, `Schema`, and `Sample`:

```go
package main

import (
	"context"
	"encoding/json"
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

	// Discovery (does not open the household database)
	version, err := client.Version(ctx)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("PlanFi version:", version)

	// Standalone forecast using ForecastInput
	rawSample, err := client.Sample(ctx, "forecast")
	if err != nil {
		log.Fatal(err)
	}
	var input planfisdk.ForecastInput
	if err := json.Unmarshal(rawSample, &input); err != nil {
		log.Fatal(err)
	}
	rows, err := client.Forecast(ctx, input)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("Month 12 net worth:", rows[12].NetWorth.Amount)

	// Parameterless struct{}-input read and exact-cent write
	records, err := client.ListBudgetRecords(ctx)
	if err != nil {
		log.Fatal(err)
	}
	if !records.OpeningCash.IsKnown() {
		_, err = client.SetOpeningCash(ctx, planfisdk.CashRequest{
			Date:   "2026-01-01",
			Amount: planfisdk.USDFromCents(150000), // $1,500.00
		})
		if err != nil {
			log.Fatal(err)
		}
	}
}
```

## Remote HTTP gateway usage (`HTTPTransport` & `planfi.http-ops/v1`)

`HTTPTransport` implements the normative [`planfi.http-ops/v1`](../../docs/operations.md#http-operations-gateway-contract-v1) contract (`POST <BaseURL>/v1/ops/<op>` with `Content-Type: application/json`, `Accept: application/json`, `apiVersion: 1` envelope parity, and fail-closed HTTP-status reconciliation).

`HTTPTransport` intentionally contains **no hardcoded authentication, signing, or tenant headers**. Supply host-specific policy via `ModifyRequest(ctx, req, body)`. If `ModifyRequest` returns an error, the call aborts before network I/O, and `APIError.Message` never echoes request headers.

### Policy-free `ModifyRequest` examples (Bearer, HMAC, and host tenant header)

```go
type tenantCtxKey struct{}

func withTenant(ctx context.Context, tenantID string) context.Context {
	return context.WithValue(ctx, tenantCtxKey{}, tenantID)
}

// Example 1: Bearer token + per-call tenant header from context
bearerTransport := &planfisdk.HTTPTransport{
	BaseURL: "https://planfi-gateway.internal",
	ModifyRequest: func(ctx context.Context, req *http.Request, _ []byte) error {
		req.Header.Set("Authorization", "Bearer "+loadToken())
		if tenantID, ok := ctx.Value(tenantCtxKey{}).(string); ok && tenantID != "" {
			req.Header.Set("X-Household-Tenant", tenantID)
		}
		return nil
	},
}

// Example 2: HMAC-SHA256 request signing over exact wire body bytes
hmacTransport := &planfisdk.HTTPTransport{
	BaseURL: "https://planfi-gateway.internal",
	ModifyRequest: func(ctx context.Context, req *http.Request, body []byte) error {
		mac := hmac.New(sha256.New, signingSecret)
		mac.Write(body)
		req.Header.Set("X-PlanFi-Signature", hex.EncodeToString(mac.Sum(nil)))
		return nil
	},
}

client := planfisdk.NewClient(bearerTransport)
state, err := client.HouseholdState(withTenant(ctx, "maple-household"))
```

You can also implement the 1-method `Transport` interface (`Call(ctx context.Context, op string, reqPayload []byte) ([]byte, error)`) for custom transports or in-memory test doubles.

## Exact-cent money, share quantities, observations, and `ForecastInput`

`sdk/go` performs zero financial calculations and preserves exact wire representations:

- **`USD` (`NewUSD`, `USDFromCents`, `Cents()`):** Serializes as `{"currency":"USD","amount":"..."}` (zero value marshals as `"0.00"`). Non-empty `Amount` strings transmit verbatim without silent rounding; `UnmarshalJSON` and `Cents()` reject sub-cent precision (> 2 fractional digits).
- **`CurrencyAmount` & `UnitPrice`:** `CurrencyAmount` carries ISO minor-unit decimal strings for multi-currency reporting; `UnitPrice` (`NewUnitPrice`) preserves sub-cent share prices in USD.
- **`ShareQuantity`:** Exact nonnegative brokerage share quantity (up to 6 fractional digits) marshaled and unmarshaled as a raw JSON number without IEEE 754 `float64` conversion.
- **`Observation[T]`, `Balance`, & `CurrencyValue`:** Distinguishes missing evidence (`{"status":"unknown"}`) from an observed zero (`{"status":"known","value":{"currency":"USD","amount":"0.00"}}`). Use `Known(v)`, `Unknown[T]()`, `obs.IsKnown()`, and `v, ok := obs.Unwrap()`.
- **`Revision` & `VersionedEnvelope[T]`:** `Revision` always serializes as a canonical opaque JSON string on the wire.
- **`ForecastInput`:** Supports both wire forms accepted by `forecast`, `forecast-summary`, and `validate-forecast`:
  - `ForecastInput{Plan: plan, Months: nil}` marshals as a bare `Plan` document (12-month default horizon).
  - `ForecastInput{Plan: plan, Months: &months}` marshals as `{"plan": Plan, "months": N}`.
  - `UnmarshalJSON` accepts both wire forms transparently.

## Structured error handling (`*APIError`)

Transport, envelope, and PlanFi engine failures return `*planfisdk.APIError` exposing `Code`, `Message`, optional RFC 6901 `Pointer`, `Path`, `Source`, `Line`, `Column`, `HTTPStatus`, and `ExitCode`. `APIError.Unwrap()` preserves `context.Canceled` and `context.DeadlineExceeded`:

```go
var apiErr *planfisdk.APIError
if errors.As(err, &apiErr) {
	fmt.Printf("code=%s pointer=%s status=%d msg=%s\n",
		apiErr.Code, apiErr.Pointer, apiErr.HTTPStatus, apiErr.Message)
}
```

## Regenerating `sdk/go/ops_gen.go`

Whenever operations or request/result schemas change in `cli/ops_schema.go`, regenerate `sdk/go/ops_gen.go` deterministically from the CLI and verify freshness and 100%-operation Draft 2020-12 schema round-trip conformance:

```sh
go run ./cmd/planfi ops go -all > sdk/go/ops_gen.go
go test ./cli -run '^TestGoSDK(UpToDate|AllOperationsSchemaRoundTrip)$' -count=1
CGO_ENABLED=0 go test ./sdk/go -count=1
```

See also [docs/operation-go.md](../../docs/operation-go.md) (`planfi guide operation-go`) and [docs/operations.md](../../docs/operations.md#http-operations-gateway-contract-v1).
