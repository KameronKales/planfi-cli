import assert from "node:assert/strict";
import { chmodSync, existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import process from "node:process";

import {
  PlanFiClient,
  PlanFiError,
  currencyAmount,
  isKnown,
  unitPrice,
  usd,
} from "./client.ts";
import type { CurrencyValue, Observation, USD } from "./client.ts";

function isPidAlive(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch (err: unknown) {
    const e = err as { code?: string };
    if (e.code === "ESRCH") {
      return false;
    }
    throw err;
  }
}

async function waitForFile(filePath: string, timeoutMs = 2_000): Promise<string> {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (existsSync(filePath)) {
      const content = readFileSync(filePath, "utf8").trim();
      if (content) return content;
    }
    await new Promise((resolve) => setTimeout(resolve, 15));
  }
  throw new Error(`Timed out waiting for ${filePath}`);
}

async function main(): Promise<void> {
  const binary = process.argv[2] ?? "planfi";
  const work = mkdtempSync(path.join(tmpdir(), "planfi-ts-sdk-"));

  try {
    const db = path.join(work, "sdk-test.sqlite");
    const client = new PlanFiClient({ binary, db });

    // 1. Discovery: version(), hasOperation(), catalog(), schema(..., { result: true }), PLANFI_BIN.
    const ver = await client.version();
    assert.ok(ver.length > 0, `expected non-empty version, got ${ver}`);

    assert.equal(await client.hasOperation("forecast"), true);
    assert.equal(await client.hasOperation("nonexistent"), false);
    assert.equal(await client.hasOperation("--help"), false);

    const catalog = await client.catalog({ domain: "forecast" });
    const names = new Set(catalog.map((op) => op.name));
    assert.ok(names.has("forecast") && names.has("backtest") && names.has("replay-forecast"));

    const resultSchema = await client.schema("forecast", { result: true });
    assert.equal(typeof resultSchema.$schema, "string");
    assert.equal(typeof resultSchema.$id, "string");
    assert.equal(resultSchema.type, "array");

    const prevPlanFiBin = process.env.PLANFI_BIN;
    try {
      process.env.PLANFI_BIN = binary;
      const envClient = new PlanFiClient({ db });
      assert.equal(envClient.binary, binary);
      assert.equal(await envClient.version(), ver);

      const overrideClient = new PlanFiClient({ binary: "explicit-override", db });
      assert.equal(overrideClient.binary, "explicit-override");
    } finally {
      if (prevPlanFiBin === undefined) {
        delete process.env.PLANFI_BIN;
      } else {
        process.env.PLANFI_BIN = prevPlanFiBin;
      }
    }

    // 2. Core forecast + saved household + Observation<T> narrowing.
    const req = await client.sample<Record<string, unknown>>("forecast");
    const rows = await client.call<Record<string, unknown>, Array<{ netWorth: USD }>>("forecast", req);
    assert.equal(rows.length, 13);
    assert.equal(rows[0].netWorth.amount, "30000.00");
    assert.equal(rows[12].netWorth.amount, "36187.26");

    await client.call("set-opening-cash", { date: "2026-01-01", amount: usd("1250.00") });
    await client.call("save-entry", {
      entry: {
        id: "internet",
        name: "Internet",
        kind: "expense",
        frequency: "monthly",
        startDate: "2026-01-05",
        amount: usd("50.00"),
      },
    });
    const month = await client.call<{ month: string }, { closing: Observation<USD> }>("budget-month", {
      month: "2026-01",
    });
    assert.equal(isKnown(month.closing), true);
    if (isKnown(month.closing)) {
      assert.equal(month.closing.value.amount, "1200.00");
    }

    // 3. Multi-currency helpers: currencyAmount(), unitPrice(), CurrencyValue + isKnown().
    assert.deepEqual(currencyAmount("EUR", "20.00"), { currency: "EUR", amount: "20.00" });
    assert.deepEqual(unitPrice("123.4567"), { currency: "USD", amount: "123.4567" });

    const fxDb = path.join(work, "fx-test.sqlite");
    const fxClient = new PlanFiClient({ binary, db: fxDb });
    await fxClient.call("set-reporting-currency", { currency: "GBP" });
    await fxClient.call("save-currency-budget-records", {
      accounts: [
        { id: "wallet", date: "2026-01-01", opening: currencyAmount("GBP", "12.50") },
        { id: "savings", date: "2026-01-01", opening: currencyAmount("EUR", "20.00") },
      ],
    });
    const missingFxReport = await fxClient.call<{ asOf: string }, { netWorth: CurrencyValue }>(
      "household-currency-report",
      { asOf: "2026-01-31" },
    );
    assert.equal(isKnown(missingFxReport.netWorth), false);
    if (!isKnown(missingFxReport.netWorth)) {
      assert.ok(missingFxReport.netWorth.reason.length > 0);
    }

    await fxClient.call("save-exchange-rates", {
      rates: [
        {
          baseCurrency: "EUR",
          quoteCurrency: "GBP",
          date: "2026-01-31",
          rate: "0.80",
          source: "Synthetic statement",
        },
      ],
    });
    const resolvedFxReport = await fxClient.call<{ asOf: string }, { netWorth: CurrencyValue }>(
      "household-currency-report",
      { asOf: "2026-01-31" },
    );
    assert.equal(isKnown(resolvedFxReport.netWorth), true);
    if (isKnown(resolvedFxReport.netWorth)) {
      assert.equal(resolvedFxReport.netWorth.value.currency, "GBP");
      assert.equal(resolvedFxReport.netWorth.value.amount, "28.50");
    }

    // 4. Error fidelity: RFC 6901 pointer + JSON syntax source/line/column.
    await assert.rejects(
      () => client.call("set-opening-cash", { date: "2026-01-01", amount: usd("10.007") }),
      (err: unknown) => {
        assert.ok(err instanceof PlanFiError);
        assert.equal(err.code, "invalid_input");
        assert.equal(err.pointer, "/amount/amount");
        return true;
      },
    );

    const badJsonPath = path.join(work, "bad-forecast.json");
    writeFileSync(badJsonPath, '{\n  "months": }\n', "utf8");
    await assert.rejects(
      () => client.runRaw(["ops", "forecast", badJsonPath]),
      (err: unknown) => {
        assert.ok(err instanceof PlanFiError);
        assert.equal(err.code, "invalid_input");
        assert.equal(err.source, badJsonPath);
        assert.equal(err.line, 2);
        assert.equal(typeof err.column, "number");
        assert.ok((err.column ?? 0) >= 1);
        return true;
      },
    );

    // 5. Per-call AbortSignal cancellation & timeoutMs with no orphan processes.
    const preAborted = new AbortController();
    preAborted.abort();
    await assert.rejects(
      () => client.call("forecast", req, { signal: preAborted.signal }),
      (err: unknown) => {
        assert.ok(err instanceof PlanFiError);
        assert.equal(err.code, "canceled");
        return true;
      },
    );

    const slowBin = path.join(work, "slow-planfi.mjs");
    const abortPidFile = path.join(work, "abort.pid");
    const timeoutPidFile = path.join(work, "timeout.pid");
    writeFileSync(
      slowBin,
      `#!${process.execPath}\n` +
        `import { writeFileSync } from "node:fs";\n` +
        `const pidFile = process.env.SLOW_PID_FILE;\n` +
        `if (pidFile) writeFileSync(pidFile, String(process.pid), "utf8");\n` +
        `setTimeout(() => {}, 30000);\n`,
      "utf8",
    );
    chmodSync(slowBin, 0o755);

    const slowClient = new PlanFiClient({ binary: slowBin, timeoutMs: 30_000 });

    // 5a. In-flight AbortController cancellation.
    process.env.SLOW_PID_FILE = abortPidFile;
    const inflightController = new AbortController();
    const abortStart = Date.now();
    const abortPromise = slowClient.runRaw(["ops", "catalog"], undefined, {
      signal: inflightController.signal,
    });
    const abortPid = Number(await waitForFile(abortPidFile));
    inflightController.abort();
    await assert.rejects(
      () => abortPromise,
      (err: unknown) => {
        assert.ok(err instanceof PlanFiError);
        assert.equal(err.code, "canceled");
        return true;
      },
    );
    assert.ok(Date.now() - abortStart < 3_000, "abort should reject promptly");
    await new Promise((resolve) => setTimeout(resolve, 50));
    assert.equal(isPidAlive(abortPid), false, `aborted child process ${abortPid} should be terminated`);

    // 5b. Per-call timeoutMs override.
    process.env.SLOW_PID_FILE = timeoutPidFile;
    const timeoutStart = Date.now();
    await assert.rejects(
      () => slowClient.runRaw(["ops", "catalog"], undefined, { timeoutMs: 400 }),
      (err: unknown) => {
        assert.ok(err instanceof PlanFiError);
        assert.equal(err.code, "timeout");
        return true;
      },
    );
    assert.ok(Date.now() - timeoutStart < 3_000, "timeout should reject promptly");
    const timeoutPid = Number(readFileSync(timeoutPidFile, "utf8").trim());
    await new Promise((resolve) => setTimeout(resolve, 50));
    assert.equal(isPidAlive(timeoutPid), false, `timed-out child process ${timeoutPid} should be terminated`);
    delete process.env.SLOW_PID_FILE;

    console.log("PASS TypeScript SDK end-to-end integration");
  } finally {
    rmSync(work, { recursive: true, force: true });
  }
}

await main();
