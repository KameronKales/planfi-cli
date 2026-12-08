# PlanFi TypeScript Client

Thin, zero-dependency TypeScript subprocess client for `planfi --json ops`.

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

const records = await client.call("budget-records");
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
