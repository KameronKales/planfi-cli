# TypeScript contracts for the installed CLI

The development CLI can generate TypeScript declaration files for a single operation, one operation domain, or the entire catalog listed by `planfi ops catalog`. Generate types using the same build your application invokes. These read-only commands work before a household is created.

## Single-operation declarations

```sh
planfi ops typescript set-opening-cash > set-opening-cash.d.ts
planfi ops typescript budget-records > budget-records.d.ts
planfi ops schema set-opening-cash
```

Each single-operation file exports `Request`, `Result` and `Response`. The last type describes the full `--json` response, including errors.

## Bundled declarations (`-all` and `-domain DOMAIN`)

To type multiple operations in one file without per-operation boilerplate, emit a bundled declaration module for all operations or a single domain:

```sh
planfi ops typescript -all > planfi-ops.d.ts
planfi ops typescript -domain forecast > planfi-forecast.d.ts
```

Bundled files deduplicate shared schema definitions such as `Plan`, emit deterministic PascalCase `<Operation>Request` and `<Operation>Result` types sorted by operation name, and export:

- `PlanFiErrorResponse` and `OperationResponse<TResult>` for `--json` envelopes
- `OperationMap` mapping each operation name literal to `{ request; result }`
- `OperationName` (`keyof OperationMap`)

Pass `OperationMap` as a type argument to `PlanFiClient` in [sdk/typescript/client.ts](../sdk/typescript/client.ts) for compile-time checking of operation names, required/optional request payloads and inferred return types:

```ts
import { PlanFiClient, usd } from "./client";
import type { OperationMap } from "./planfi-ops";

const client = new PlanFiClient<OperationMap>({ binary: "planfi", db: "./household.sqlite" });
const sample = await client.sample("forecast");
const rows = await client.call("forecast", sample);
const records = await client.call("budget-records");
await client.call("set-opening-cash", { date: "2026-01-01", amount: usd("100.01") });
```

## Wire-contract guarantees

A USD amount has a literal currency of `"USD"` and a decimal string. A known balance has a value even when it is zero. An unknown balance has only its status. The CLI validates dates, decimal precision, ranges and record revisions at runtime.

To inspect an existing household, use its database path and send an empty object to the read operation:

```sh
printf '%s\n' '{}' | planfi --db household.sqlite --json ops budget-records -
```

For a POSIX shell demonstration, start a separate temporary household:

```sh
demo=$(mktemp -d)
printf '%s\n' '{"date":"2026-01-01","amount":{"currency":"USD","amount":"100.01"}}' | planfi --db "$demo/household.sqlite" --json ops set-opening-cash -
printf '%s\n' '{}' | planfi --db "$demo/household.sqlite" --json ops budget-records -
```

The opening observation has status `known` and `openingCash.value.amount.amount` equals `"100.01"`. Reusing the returned revision allows the next write to change the amount to `"100.02"`.
