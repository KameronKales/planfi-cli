# PlanFi TypeScript Client

Thin, zero-dependency TypeScript subprocess client for `planfi --json ops`.

## Generate per-operation `.d.ts` declarations

```sh
planfi ops typescript forecast > forecast.d.ts
planfi ops typescript set-opening-cash > set-opening-cash.d.ts
```

## Example

```ts
import { PlanFiClient, usd } from "./client";
import type * as Forecast from "./forecast";

const client = new PlanFiClient({ binary: "planfi", db: "./household.sqlite" });
const sample = await client.sample<Forecast.Request>("forecast");
const rows = await client.call<Forecast.Request, Forecast.Result>("forecast", sample);
console.log("Month 12 net worth:", rows[12].netWorth.amount);

await client.call("set-opening-cash", { date: "2026-01-01", amount: usd("1500.00") });
```
