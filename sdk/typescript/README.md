# PlanFi TypeScript Client

Thin, zero-dependency TypeScript subprocess client for `planfi --json ops`.

## Offline package installation

`sdk/typescript` ships as a standalone, zero-dependency `planfi-client` package (Node.js `>=22.0.0`, ESM) whose version stays synchronized with `cmd/planfi/VERSION`. Install it directly from a local checkout or extracted source archive without registry access:

```sh
# Install from a local path with npm, pnpm, or yarn
npm install --offline ./path/to/planfi-cli/sdk/typescript
```

Or import `./client.ts` directly in Node 22+ (native TypeScript execution) or a TypeScript project configured with `sdk/typescript/tsconfig.json`:

```ts
import { PlanFiClient, usd } from "planfi-client";
```

Run the SDK test suite against a built `planfi` binary:

```sh
node sdk/typescript/test_client.ts ./planfi
```

## Generate bundled `.d.ts` declarations (`OperationMap`)

Generate one deterministic declaration file for all operations or a single domain:

```sh
planfi ops typescript -all > planfi-ops.d.ts
planfi ops typescript -domain forecast > planfi-forecast.d.ts
```

## Typed `PlanFiClient<OperationMap>` example

```ts
import { PlanFiClient, usd } from "./client";
import type { OperationMap } from "./planfi-ops";

const client = new PlanFiClient<OperationMap>({ binary: "planfi", db: "./household.sqlite" });
const sample = await client.sample("forecast");
const rows = await client.call("forecast", sample);
console.log("Month 12 net worth:", rows[12].netWorth.amount);

const records = await client.call("list-budget-records");
await client.call("set-opening-cash", { date: "2026-01-01", amount: usd("1500.00") });
```

## Generate per-operation `.d.ts` declarations

Single-operation declarations and untyped `PlanFiClient` usage remain supported:

```sh
planfi ops typescript forecast > forecast.d.ts
planfi ops typescript set-opening-cash > set-opening-cash.d.ts
```

```ts
import { PlanFiClient, usd } from "./client";
import type * as Forecast from "./forecast";

const client = new PlanFiClient({ binary: "planfi", db: "./household.sqlite" });
const sample = await client.sample<Forecast.Request>("forecast");
const rows = await client.call<Forecast.Request, Forecast.Result>("forecast", sample);
console.log("Month 12 net worth:", rows[12].netWorth.amount);

await client.call("set-opening-cash", { date: "2026-01-01", amount: usd("1500.00") });
```

## Discovery, cancellation, errors, and multi-currency helpers

- **Binary discovery:** Set `PLANFI_BIN` in the environment or pass `{ binary }` to `new PlanFiClient()`.
- **Capability, filtering & deprecation checks:** Call `await client.version()`, `await client.hasOperation("forecast")`, `await client.catalog(filter?: CatalogFilter)` (`{ domain?: string; access?: OperationAccess | (string & {}); search?: string; excludeDeprecated?: boolean }` where `OperationAccess = "none" | "read" | "write" | "action-dependent"`, legacy read-op aliases carry `deprecatedFor?: string` and are omitted when `excludeDeprecated: true`), and `await client.schema("forecast", { result: true })`.
- **Unified string revisions:** All optimistic-concurrency and provenance `revision` tokens across every domain are opaque JSON strings (`planning.Revision`), with pre-`v1.0.0` CLI decoding for legacy non-negative JSON integer requests.
- **Per-call timeout & cancellation:** Pass `{ timeoutMs, signal }` as the optional last argument to `call()`, `catalog()`, `schema()`, `sample()`, `version()`, `hasOperation()`, or `runRaw()`. Expired timeouts reject with `PlanFiError` (`code: "timeout"`) and aborted signals reject with `PlanFiError` (`code: "canceled"`).
- **Error metadata:** `PlanFiError` exposes `code` (`PlanFiErrorCode`), `message`, `pointer`, `path`, `source`, `line`, `column`, and `exitCode`.
- **Money & observation helpers:** Use `usd()`, `currencyAmount()`, `unitPrice()`, and `isKnown()` (narrowing both `Observation<T>` and `CurrencyValue`).
