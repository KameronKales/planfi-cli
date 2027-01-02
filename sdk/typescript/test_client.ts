import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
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
import type {
  CatalogFilter,
  CurrencyValue,
  Observation,
  OperationAccess,
  OperationSpec,
  USD,
} from "./client.ts";

interface ForecastRow {
  month: number;
  cash: USD;
  netWorth: USD;
  [key: string]: unknown;
}

type ForecastRequest = Record<string, unknown>;

interface ForecastReceipt {
  scenario?: string;
  rows: ForecastRow[];
  [key: string]: unknown;
}

interface OperationMap extends Record<string, OperationSpec> {
  forecast: {
    request: ForecastRequest;
    result: ForecastRow[];
  };
  "set-opening-cash": {
    request: { date: string; amount: USD; revision?: string };
    result: { date: string; amount: USD; revision: string };
  };
  "save-entry": {
    request: {
      entry: {
        id: string;
        name: string;
        kind: "income" | "expense";
        frequency: string;
        startDate: string;
        amount: USD;
      };
      revision?: string;
    };
    result: Record<string, unknown>;
  };
  "create-scenario": {
    request: { scenario: string; plan: Record<string, unknown> };
    result: { scenario: string; revision: string };
  };
  "use-budget-cash": {
    request: {
      scenario: string;
      action: "link" | "unlink" | "status";
      revision?: string;
      month?: string;
    };
    result: Record<string, unknown>;
  };
  "saved-forecast-receipt": {
    request: { scenario: string; months?: number };
    result: ForecastReceipt;
  };
  "replay-forecast": {
    request: ForecastReceipt;
    result: ForecastRow[];
  };
  "budget-month": {
    request: { month: string };
    result: { closing: Observation<USD> };
  };
  "budget-records": {
    request: Record<string, never>;
    result: { openingCash: Observation<{ date: string; amount: USD }> };
  };
  "household-state": {
    request: Record<string, never>;
    result: {
      digest: string;
      scenarioRevisions: Record<string, string>;
    };
  };
}

async function expectPlanFiError(
  fn: () => Promise<unknown>,
  expectedCode: string,
  expectedPointer?: string,
): Promise<PlanFiError> {
  try {
    await fn();
  } catch (err: unknown) {
    assert(err instanceof PlanFiError, `expected PlanFiError, got ${String(err)}`);
    assert.equal(err.code, expectedCode, `expected code ${expectedCode}, got ${err.code}`);
    if (expectedPointer !== undefined) {
      assert.equal(
        err.pointer,
        expectedPointer,
        `expected pointer ${expectedPointer}, got ${String(err.pointer)}`,
      );
    }
    return err;
  }
  assert.fail(`expected PlanFiError(${expectedCode}) but call succeeded`);
}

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
    const untyped = new PlanFiClient({ binary, db });
    const typed = new PlanFiClient<OperationMap>({ binary, db });

    // 1. Discovery & untyped client: version(), hasOperation(), catalog(), sample(), schema(), PLANFI_BIN.
    const ver = await untyped.version();
    assert.ok(ver.length > 0, `expected non-empty version, got ${ver}`);

    assert.equal(await untyped.hasOperation("forecast"), true);
    assert.equal(await untyped.hasOperation("nonexistent"), false);
    assert.equal(await untyped.hasOperation("--help"), false);

    const forecastOps = await untyped.catalog({ domain: "forecast" });
    const opNames = new Set(forecastOps.map((op) => op.name));
    for (const required of ["forecast", "backtest", "calculate", "replay-forecast"]) {
      assert(opNames.has(required), `forecast catalog missing ${required}`);
    }

    const searchOps = await untyped.catalog({ search: "forecast" });
    assert(
      searchOps.some((op) => op.name === "forecast"),
      "catalog search for 'forecast' must include forecast",
    );

    // 1b. Catalog access & excludeDeprecated filters (AC-1, AC-2).
    const accessLandmarks: Array<[OperationAccess, string]> = [
      ["read", "budget-month"],
      ["none", "forecast"],
      ["write", "save-entry"],
      ["action-dependent", "use-budget-cash"],
      ["action-dependent", "ingest-normalized-batch"],
    ];
    for (const [mode, landmark] of accessLandmarks) {
      const filter: CatalogFilter = { access: mode };
      const filtered = await untyped.catalog(filter);
      assert.ok(filtered.length > 0, `catalog({ access: ${mode} }) must be non-empty`);
      assert(
        filtered.every((op) => op.householdAccess === mode),
        `catalog({ access: ${mode} }) returned mismatched householdAccess`,
      );
      assert(
        filtered.some((op) => op.name === landmark),
        `catalog({ access: ${mode} }) missing landmark ${landmark}`,
      );
    }

    const canonicalOps = await untyped.catalog({ excludeDeprecated: true });
    assert.ok(canonicalOps.length > 0, "catalog({ excludeDeprecated: true }) must be non-empty");
    assert(
      canonicalOps.every((op) => op.deprecatedFor === undefined),
      "catalog({ excludeDeprecated: true }) must omit all deprecatedFor entries",
    );
    const canonicalNames = new Set(canonicalOps.map((op) => op.name));
    assert(canonicalNames.has("list-budget-records"), "canonical catalog missing list-budget-records");
    assert(canonicalNames.has("list-bank-transfers"), "canonical catalog missing list-bank-transfers");
    assert(!canonicalNames.has("budget-records"), "canonical catalog must omit budget-records");
    assert(!canonicalNames.has("bank-transfers"), "canonical catalog must omit bank-transfers");

    const bankReadCanonical = await untyped.catalog({
      domain: "bank",
      access: "read",
      excludeDeprecated: true,
    });
    assert.ok(bankReadCanonical.length > 0, "bank read canonical catalog must be non-empty");
    assert(
      bankReadCanonical.every(
        (op) => op.domain === "bank" && op.householdAccess === "read" && op.deprecatedFor === undefined,
      ),
      "bank read canonical catalog returned mismatched entry",
    );
    assert(
      bankReadCanonical.some((op) => op.name === "list-bank-transfers"),
      "bank read canonical catalog missing list-bank-transfers",
    );
    assert(
      !bankReadCanonical.some((op) => op.name === "bank-transfers"),
      "bank read canonical catalog must omit bank-transfers",
    );

    const quotesNone = await untyped.catalog({ domain: "quotes", access: "none" });
    assert.deepEqual(quotesNone, []);

    const fullCatalog = await untyped.catalog();
    assert.deepEqual(await untyped.catalog({ access: "" }), fullCatalog);
    assert.deepEqual(await untyped.catalog({ excludeDeprecated: false }), fullCatalog);

    for (const badAccess of ["bogus", "READ", " read"]) {
      await expectPlanFiError(() => untyped.catalog({ access: badAccess }), "invalid_input");
    }
    assert.equal(existsSync(db), false, "catalog discovery must not create household database");

    const untypedSample = await untyped.sample<ForecastRequest>("forecast");
    assert(
      untypedSample && typeof untypedSample === "object",
      "sample('forecast') must return a request object",
    );

    const forecastSchema = await untyped.schema("forecast", { compact: true, example: true });
    assert("requestSchema" in forecastSchema, "schema('forecast') missing requestSchema");
    assert("resultSchema" in forecastSchema, "schema('forecast') missing resultSchema");
    assert("exampleRequest" in forecastSchema, "schema('forecast', { example: true }) missing exampleRequest");

    const resultSchema = await untyped.schema("forecast", { result: true });
    assert.equal(typeof resultSchema.$schema, "string");
    assert.equal(typeof resultSchema.$id, "string");
    assert.equal(resultSchema.type, "array");

    const planSchema = await untyped.schema("plan");
    assert("$schema" in planSchema, "schema('plan') missing $schema");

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

    const untypedRows = await untyped.call<ForecastRequest, ForecastRow[]>(
      "forecast",
      untypedSample,
    );
    assert.equal(untypedRows.length, 13);
    assert.equal(untypedRows[0].netWorth.amount, "30000.00");
    assert.equal(untypedRows[12].netWorth.amount, "36187.26");

    // 2. Typed PlanFiClient<OperationMap>: sample, forecast, saved household lifecycle & Observation<T> narrowing.
    const typedSample = await typed.sample("forecast");
    const typedRows = await typed.call("forecast", typedSample);
    assert.equal(typedRows.length, 13);
    assert.equal(typedRows[0].netWorth.amount, "30000.00");
    assert.equal(typedRows[12].netWorth.amount, "36187.26");

    const state0 = await typed.call("household-state");
    const initialRecords = await typed.call("budget-records");
    assert.equal(isKnown(initialRecords.openingCash), false);

    await typed.call("set-opening-cash", {
      date: "2026-01-01",
      amount: usd("1250.00"),
    });
    await typed.call("save-entry", {
      entry: {
        id: "internet",
        name: "Internet",
        kind: "expense",
        frequency: "monthly",
        startDate: "2026-01-05",
        amount: usd("50.00"),
      },
    });

    const plan =
      "plan" in typedSample && typedSample.plan && typeof typedSample.plan === "object"
        ? (typedSample.plan as Record<string, unknown>)
        : typedSample;
    const created = await typed.call("create-scenario", {
      scenario: "sample",
      plan,
    });
    assert.equal(created.scenario, "sample");
    assert.equal(created.revision, "1");

    await typed.call("use-budget-cash", {
      scenario: "sample",
      action: "link",
      revision: created.revision,
      month: "2026-01",
    });

    const receipt = await typed.call("saved-forecast-receipt", {
      scenario: "sample",
      months: 12,
    });
    const replayed = await typed.call("replay-forecast", receipt);
    assert.deepEqual(replayed, receipt.rows);
    assert.equal(replayed[0].cash.amount, "1200.00");

    const month = await typed.call("budget-month", { month: "2026-01" });
    assert(isKnown(month.closing), "expected known closing balance for 2026-01");
    assert.equal(month.closing.value.amount, "1200.00");

    const state1 = await typed.call("household-state");
    assert.notEqual(state1.digest, state0.digest);
    assert.equal(state1.scenarioRevisions.sample, "2");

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

    // 4. Error fidelity: invalid_input (RFC 6901 pointer), leading-dash guard, revision_conflict, and JSON syntax source/line/column.
    const invalidErr = await expectPlanFiError(
      () =>
        typed.call("set-opening-cash", {
          date: "2026-01-01",
          amount: usd("10.007"),
        }),
      "invalid_input",
      "/amount/amount",
    );
    assert.notEqual(invalidErr.exitCode, 0);

    await expectPlanFiError(() => untyped.call("--help"), "invalid_input");

    const conflictErr = await expectPlanFiError(
      () =>
        typed.call("use-budget-cash", {
          scenario: "sample",
          action: "unlink",
          revision: created.revision,
        }),
      "revision_conflict",
    );
    assert.notEqual(conflictErr.exitCode, 0);

    const badJsonPath = path.join(work, "bad-forecast.json");
    writeFileSync(badJsonPath, '{\n  "months": }\n', "utf8");
    await assert.rejects(
      () => untyped.runRaw(["ops", "forecast", badJsonPath]),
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
      () => untyped.call("forecast", untypedSample, { signal: preAborted.signal }),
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

    try {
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
    } finally {
      delete process.env.SLOW_PID_FILE;
    }

    // 6. Generated TypeScript declarations do not create a household DB.
    const unusedDb = path.join(work, "unused-ts-types.sqlite");
    const allDecl = execFileSync(binary, ["--db", unusedDb, "ops", "typescript", "-all"], {
      encoding: "utf8",
      maxBuffer: 16 * 1024 * 1024,
    });
    assert(allDecl.includes("export interface OperationMap {"), "-all missing OperationMap");
    assert(
      allDecl.includes("export type OperationName = keyof OperationMap;"),
      "-all missing OperationName",
    );
    assert(allDecl.includes("export type Plan = "), "-all missing Plan");

    const forecastDecl = execFileSync(
      binary,
      ["--db", unusedDb, "ops", "typescript", "-domain", "forecast"],
      {
        encoding: "utf8",
        maxBuffer: 16 * 1024 * 1024,
      },
    );
    assert(forecastDecl.includes('"forecast": { request:'), "forecast bundle missing forecast");
    assert(
      !forecastDecl.includes('"budget-records": { request:'),
      "forecast bundle must not include budget-records",
    );

    const ownershipDecl = execFileSync(
      binary,
      ["--db", unusedDb, "ops", "typescript", "-domain", "ownership"],
      {
        encoding: "utf8",
        maxBuffer: 16 * 1024 * 1024,
      },
    );
    for (const opName of [
      "save-household-entity",
      "get-household-entity",
      "list-household-entities",
      "archive-household-entity",
      "save-estate-instrument",
      "get-estate-instrument",
      "list-estate-instruments",
      "archive-estate-instrument",
      "save-ownership-edge",
      "get-ownership-edge",
      "list-ownership-edges",
      "archive-ownership-edge",
      "audit-ownership",
    ]) {
      assert(
        ownershipDecl.includes(`"${opName}": { request:`),
        `ownership TypeScript bundle missing ${opName}`,
      );
    }
    const documentsDecl = execFileSync(
      binary,
      ["--db", unusedDb, "ops", "typescript", "-domain", "documents"],
      {
        encoding: "utf8",
        maxBuffer: 16 * 1024 * 1024,
      },
    );
    for (const opName of [
      "save-document-ref",
      "get-document-ref",
      "list-document-refs",
      "archive-document-ref",
      "save-advisor-contact",
      "get-advisor-contact",
      "list-advisor-contacts",
      "archive-advisor-contact",
      "check-documents",
      "audit-log",
    ]) {
      assert(
        documentsDecl.includes(`"${opName}": { request:`),
        `documents TypeScript bundle missing ${opName}`,
      );
    }
    assert.equal(existsSync(unusedDb), false, "ops typescript must not create household database");

    // 7. Ownership CRUD, audit, and error-envelope parity on synthetic household fixture.
    const ownershipOps = await untyped.catalog({ domain: "ownership" });
    assert.equal(ownershipOps.length, 13, `expected 13 ownership ops, got ${ownershipOps.length}`);

    const ownDb = path.join(work, "ownership-ts-test.sqlite");
    const ownClient = new PlanFiClient({ binary, db: ownDb });
    await ownClient.call("save-real-estate-property", {
      property: {
        id: "home",
        name: "Elm Street Home",
        kind: "primary_residence",
        owner: "Alex & Ren",
        purchaseDate: "2020-05-01",
        purchasePrice: usd("550000.00"),
        primaryResidenceStartDate: "2020-05-01",
        primaryResidenceEndDate: "2026-06-01",
      },
    });
    for (const ent of [
      { id: "alex", kind: "person", displayName: "Alex Rivera" },
      { id: "ren", kind: "person", displayName: "Ren Rivera" },
      { id: "jo", kind: "person", displayName: "Jo Rivera" },
      { id: "elm", kind: "trust", displayName: "Elm Family Revocable Trust" },
    ]) {
      const saved = await ownClient.call<Record<string, unknown>, { revision: string; status: string }>(
        "save-household-entity",
        { effectiveAt: "2026-06-01", payload: ent },
      );
      assert.equal(saved.revision, "1");
      assert.equal(saved.status, "active");
    }

    const listedEnts = await ownClient.call<Record<string, never>, Array<{ payload: { id: string } }>>(
      "list-household-entities",
    );
    assert.deepEqual(
      listedEnts.map((e) => e.payload.id),
      ["alex", "elm", "jo", "ren"],
    );
    const gotAlex = await ownClient.call<{ id: string }, { payload: { displayName: string } }>(
      "get-household-entity",
      { id: "alex" },
    );
    assert.equal(gotAlex.payload.displayName, "Alex Rivera");

    const savedInst = await ownClient.call<Record<string, unknown>, { revision: string }>(
      "save-estate-instrument",
      {
        effectiveAt: "2026-06-01",
        payload: {
          id: "elm-trust",
          kind: "revocable_trust",
          subjectRefs: ["entity:elm"],
          appointments: [
            { role: "grantor", entityRef: "entity:alex", priority: 1 },
            { role: "grantor", entityRef: "entity:ren", priority: 1 },
            { role: "trustee", entityRef: "entity:alex", priority: 1 },
            { role: "trustee", entityRef: "entity:ren", priority: 1 },
            { role: "successor_trustee", entityRef: "entity:jo", priority: 2 },
          ],
        },
      },
    );
    assert.equal(savedInst.revision, "1");
    assert.equal(
      (await ownClient.call<{ id: string }, { payload: { id: string } }>("get-estate-instrument", { id: "elm-trust" }))
        .payload.id,
      "elm-trust",
    );
    assert.equal((await ownClient.call<Record<string, never>, unknown[]>("list-estate-instruments")).length, 1);

    const edge1 = await ownClient.call<Record<string, unknown>, { revision: string }>("save-ownership-edge", {
      effectiveAt: "2026-06-01",
      payload: {
        assetRef: "property:home",
        currentTitling: { kind: "joint", holderRefs: ["entity:alex", "entity:ren"] },
        targetTitling: { kind: "trust", holderRefs: ["entity:elm"] },
        fundingStatus: "pending",
        owners: [
          { entityRef: "entity:alex", bps: 5000 },
          { entityRef: "entity:ren", bps: 5000 },
        ],
        beneficiaries: { applicability: "not_applicable" },
        transferEvidence: "survivorship",
        verifiedAsOf: "2026-06-01",
      },
    });
    assert.equal(edge1.revision, "1");
    assert.equal(
      (await ownClient.call<{ assetRef: string }, { revision: string }>("get-ownership-edge", { assetRef: "property:home" }))
        .revision,
      "1",
    );
    assert.equal((await ownClient.call<Record<string, never>, unknown[]>("list-ownership-edges")).length, 1);

    const audit1 = await ownClient.call<Record<string, never>, Record<string, unknown>>("audit-ownership");
    assert.deepEqual(audit1, {
      complete: true,
      assetsReviewed: 1,
      findings: [{ ref: "property:home", code: "pending_trust_retitling", path: "/currentTitling" }],
    });

    const edge2 = await ownClient.call<Record<string, unknown>, { revision: string }>("save-ownership-edge", {
      effectiveAt: "2026-06-02",
      expectedRevision: "1",
      payload: {
        assetRef: "property:home",
        currentTitling: { kind: "trust", holderRefs: ["entity:elm"] },
        targetTitling: { kind: "trust", holderRefs: ["entity:elm"] },
        fundingStatus: "funded",
        owners: [{ entityRef: "entity:elm", bps: 10000 }],
        beneficiaries: { applicability: "not_applicable" },
        transferEvidence: "none",
        verifiedAsOf: "2026-06-02",
      },
    });
    assert.equal(edge2.revision, "2");
    assert.deepEqual(await ownClient.call("audit-ownership"), {
      complete: true,
      assetsReviewed: 1,
      findings: [],
    });

    // Error paths: already_exists, not_found, revision_conflict, invalid_input with JSON Pointer.
    await expectPlanFiError(
      () =>
        ownClient.call("save-household-entity", {
          effectiveAt: "2026-06-02",
          payload: { id: "alex", kind: "person", displayName: "Dup" },
        }),
      "already_exists",
    );
    await expectPlanFiError(
      () => ownClient.call("get-ownership-edge", { assetRef: "policy:missing" }),
      "not_found",
    );
    await expectPlanFiError(
      () =>
        ownClient.call("archive-ownership-edge", {
          assetRef: "property:home",
          effectiveAt: "2026-06-03",
          expectedRevision: "1",
        }),
      "revision_conflict",
    );
    await expectPlanFiError(
      () =>
        ownClient.call("save-ownership-edge", {
          effectiveAt: "2026-06-02",
          payload: {
            assetRef: "policy:bad-bps",
            currentTitling: { kind: "individual", holderRefs: ["entity:alex"] },
            targetTitling: { kind: "individual", holderRefs: ["entity:alex"] },
            fundingStatus: "intentionally_outside",
            owners: [{ entityRef: "entity:alex", bps: 9999 }],
          },
        }),
      "invalid_input",
      "/payload/owners",
    );

    const archivedEdge = await ownClient.call<Record<string, unknown>, { status: string; revision: string }>(
      "archive-ownership-edge",
      { assetRef: "property:home", effectiveAt: "2026-06-03", expectedRevision: "2" },
    );
    assert.equal(archivedEdge.status, "tombstoned");
    assert.equal(archivedEdge.revision, "3");

    const archivedInst = await ownClient.call<Record<string, unknown>, { status: string; revision: string }>(
      "archive-estate-instrument",
      { id: "elm-trust", effectiveAt: "2026-06-03", expectedRevision: "1" },
    );
    assert.equal(archivedInst.status, "tombstoned");
    assert.equal(archivedInst.revision, "2");

    const archivedEnt = await ownClient.call<Record<string, unknown>, { status: string; revision: string }>(
      "archive-household-entity",
      { id: "jo", effectiveAt: "2026-06-03", expectedRevision: "1" },
    );
    assert.equal(archivedEnt.status, "tombstoned");
    assert.equal(archivedEnt.revision, "2");

    // 8. Documents, advisors, freshness check, and audit-log parity on synthetic household fixture.
    const documentsOps = await untyped.catalog({ domain: "documents" });
    assert.equal(documentsOps.length, 10, `expected 10 documents ops, got ${documentsOps.length}`);

    const docDb = path.join(work, "documents-ts-test.sqlite");
    const docClient = new PlanFiClient({ binary, db: docDb });
    await docClient.call("save-real-estate-property", {
      property: {
        id: "home",
        name: "Elm Street Home",
        kind: "primary_residence",
        owner: "Alex & Ren",
        purchaseDate: "2020-05-01",
        purchasePrice: usd("550000.00"),
        primaryResidenceStartDate: "2020-05-01",
        primaryResidenceEndDate: "2026-06-01",
      },
    });
    for (const ent of [
      { id: "alex", kind: "person", displayName: "Alex Rivera" },
      { id: "ren", kind: "person", displayName: "Ren Rivera" },
    ]) {
      await docClient.call("save-household-entity", { effectiveAt: "2026-06-01", payload: ent });
    }

    const sha1 = "1".repeat(64);
    const sha2 = "2".repeat(64);
    const sha3 = "3".repeat(64);
    const savedPolicy = await docClient.call<Record<string, unknown>, { revision: string; status: string }>(
      "save-document-ref",
      {
        effectiveAt: "2026-06-01",
        actorEntityId: "alex",
        payload: {
          id: "policy-home-2026",
          kind: "policy_dec",
          title: "Homeowners Policy Declarations",
          uri: "file:///demo/home-policy-2026.pdf",
          sha256: sha1,
          effectiveDate: "2026-06-01",
          expiresOn: "2026-06-30",
          verifiedAt: "2026-06-01T12:00:00Z",
          linkedRefs: ["policy:home"],
        },
      },
    );
    assert.equal(savedPolicy.revision, "1");
    assert.equal(savedPolicy.status, "active");

    const savedDeed = await docClient.call<Record<string, unknown>, { revision: string }>("save-document-ref", {
      effectiveAt: "2026-06-01",
      actorEntityId: "alex",
      payload: {
        id: "home-deed-2026",
        kind: "deed",
        title: "Elm Street Home Recorded Deed",
        uri: "file:///demo/home-deed.pdf",
        sha256: sha2,
        effectiveDate: "2026-06-01",
        linkedRefs: ["property:home"],
      },
    });
    assert.equal(savedDeed.revision, "1");
    assert.equal(
      (await docClient.call<{ id: string }, { payload: { id: string } }>("get-document-ref", { id: "home-deed-2026" }))
        .payload.id,
      "home-deed-2026",
    );
    const listedDocs = await docClient.call<{ linkedRef: string }, Array<{ payload: { id: string } }>>(
      "list-document-refs",
      { linkedRef: "property:home" },
    );
    assert.deepEqual(
      listedDocs.map((d) => d.payload.id),
      ["home-deed-2026"],
    );

    const savedAdv = await docClient.call<
      Record<string, unknown>,
      { revision: string; payload: { linkedRefs: string[] } }
    >("save-advisor-contact", {
      effectiveAt: "2026-06-01",
      actorEntityId: "alex",
      sourceDocId: "home-deed-2026",
      payload: {
        id: "cpa-pat",
        role: "cpa",
        name: "Pat Chen",
        firm: "Example Tax Advisory",
        email: "pat@example.invalid",
        phone: "555-0100",
        linkedRefs: ["property:home", "doc:home-deed-2026"],
      },
    });
    assert.equal(savedAdv.revision, "1");
    assert.deepEqual(savedAdv.payload.linkedRefs, ["doc:home-deed-2026", "property:home"]);
    assert.equal(
      (await docClient.call<{ id: string }, { payload: { name: string } }>("get-advisor-contact", { id: "cpa-pat" }))
        .payload.name,
      "Pat Chen",
    );
    assert.equal(
      (
        await docClient.call<{ role: string; linkedRef: string }, unknown[]>("list-advisor-contacts", {
          role: "cpa",
          linkedRef: "doc:home-deed-2026",
        })
      ).length,
      1,
    );

    const checkJune30 = await docClient.call<
      Record<string, unknown>,
      { complete: boolean; checks: Array<{ status: string }> }
    >("check-documents", {
      asOf: "2026-06-30",
      requirements: [
        { kind: "policy_dec", linkedRef: "policy:home" },
        { kind: "deed", linkedRef: "property:home" },
        { kind: "1040", linkedRef: "entity:ren", taxYear: 2025 },
        { kind: "deed", linkedRef: "property:missing" },
      ],
    });
    assert.equal(checkJune30.complete, false);
    assert.deepEqual(
      checkJune30.checks.map((row) => row.status),
      ["current", "unverified", "missing", "unknown_target"],
    );
    const checkJune30Json = JSON.stringify(checkJune30);
    assert(!checkJune30Json.includes("file:///"), "check-documents must omit URIs");
    assert(!checkJune30Json.includes("pat@example.invalid"), "check-documents must omit advisor email");

    const checkJuly1 = await docClient.call<
      Record<string, unknown>,
      { complete: boolean; checks: Array<{ status: string }> }
    >("check-documents", {
      asOf: "2026-07-01",
      requirements: [{ kind: "policy_dec", linkedRef: "policy:home" }],
    });
    assert.equal(checkJuly1.complete, false);
    assert.equal(checkJuly1.checks[0].status, "expired");

    await docClient.call("save-document-ref", {
      effectiveAt: "2026-07-01",
      expectedRevision: "1",
      actorEntityId: "alex",
      payload: {
        id: "policy-home-2026",
        kind: "policy_dec",
        title: "Homeowners Policy Declarations Renewed",
        uri: "file:///demo/home-policy-2027.pdf",
        sha256: sha3,
        effectiveDate: "2026-07-01",
        expiresOn: "2027-06-30",
        verifiedAt: "2026-07-01T09:00:00Z",
        linkedRefs: ["policy:home"],
      },
    });
    const checkRenewed = await docClient.call<
      Record<string, unknown>,
      { complete: boolean; checks: Array<{ status: string }> }
    >("check-documents", {
      asOf: "2026-07-01",
      requirements: [{ kind: "policy_dec", linkedRef: "policy:home" }],
    });
    assert.equal(checkRenewed.complete, true);
    assert.equal(checkRenewed.checks[0].status, "current");

    // Audit log filter & limit-1 cursor pagination.
    const srcAudit = await docClient.call<
      Record<string, unknown>,
      { entries: Array<{ targetRef: { domain: string; keyParts: string[] } }>; coveredDomains: string[] }
    >("audit-log", { sourceDocId: "home-deed-2026" });
    assert.equal(srcAudit.entries.length, 1);
    assert.deepEqual(srcAudit.entries[0].targetRef, { domain: "advisor-contact", keyParts: ["cpa-pat"] });
    assert.equal(srcAudit.coveredDomains.length, 31);
    assert(srcAudit.coveredDomains.includes("close-policy"), "audit-log coveredDomains must include close-policy");
    assert(srcAudit.coveredDomains.includes("standing-authorization"), "audit-log coveredDomains must include standing-authorization");
    assert(srcAudit.coveredDomains.includes("standing-authorization-usage"), "audit-log coveredDomains must include standing-authorization-usage");
    const auditJson = JSON.stringify(srcAudit);
    assert(!auditJson.includes("file:///"), "audit-log must omit URIs");
    assert(!auditJson.includes("pat@example.invalid"), "audit-log must omit advisor email");

    const pagedEntries: unknown[] = [];
    let cursor: string | undefined;
    while (true) {
      const reqBody: Record<string, unknown> = { actorEntityId: "alex", limit: 1 };
      if (cursor) {
        reqBody.after = cursor;
      }
      const page = await docClient.call<
        Record<string, unknown>,
        { entries: unknown[]; nextCursor?: string }
      >("audit-log", reqBody);
      pagedEntries.push(...page.entries);
      cursor = page.nextCursor;
      if (!cursor) {
        break;
      }
    }
    assert.equal(pagedEntries.length, 4);

    // Structured error paths: already_exists, not_found, revision_conflict, invalid_input + JSON Pointer.
    await expectPlanFiError(
      () =>
        docClient.call("save-advisor-contact", {
          effectiveAt: "2026-07-01",
          payload: { id: "cpa-pat", role: "cpa", name: "Dup", linkedRefs: [] },
        }),
      "already_exists",
    );
    await expectPlanFiError(() => docClient.call("get-document-ref", { id: "missing" }), "not_found");
    await expectPlanFiError(
      () =>
        docClient.call("archive-document-ref", {
          id: "policy-home-2026",
          effectiveAt: "2026-07-02",
          expectedRevision: "1",
        }),
      "revision_conflict",
    );
    await expectPlanFiError(
      () =>
        docClient.call("save-document-ref", {
          effectiveAt: "2026-07-01",
          payload: {
            id: "bad-uri",
            kind: "deed",
            title: "Bad",
            uri: "https://example.invalid/bad.pdf",
            sha256: sha1,
            effectiveDate: "2026-07-01",
            linkedRefs: [],
          },
        }),
      "invalid_input",
      "/payload/uri",
    );

    const archAdv = await docClient.call<Record<string, unknown>, { status: string; revision: string }>(
      "archive-advisor-contact",
      { id: "cpa-pat", effectiveAt: "2026-07-02", expectedRevision: "1" },
    );
    assert.equal(archAdv.status, "tombstoned");
    assert.equal(archAdv.revision, "2");

    const archDoc = await docClient.call<Record<string, unknown>, { status: string; revision: string }>(
      "archive-document-ref",
      { id: "home-deed-2026", effectiveAt: "2026-07-02", expectedRevision: "1" },
    );
    assert.equal(archDoc.status, "tombstoned");
    assert.equal(archDoc.revision, "2");

    // C3: OtherAsset, per-house utilities/payment plumbing, list-cards, property-summary (Cases F-1..F-6).
    const c3Db = path.join(work, "c3-sdk.sqlite");
    const c3 = new PlanFiClient({ binary, db: c3Db });

    const allOpNames = new Set((await c3.catalog()).map((op) => op.name));
    for (const opName of [
      "save-other-asset",
      "get-other-asset",
      "list-other-assets",
      "archive-other-asset",
      "list-cards",
      "property-summary",
    ]) {
      assert(allOpNames.has(opName), `missing C3 op ${opName}`);
    }

    // F-1: Opening cash $10,000.00 -> llc-1 ($25,000.07) + boat-1 ($0.00) -> unvalued note-1.
    await c3.call("set-opening-cash", { date: "2026-01-01", amount: usd("10000.00") });
    const f1Ctrl = await c3.call<
      Record<string, unknown>,
      { netWorth: { status: string; value?: { amount: string } } }
    >("household-currency-report", { asOf: "2026-06-30" });
    assert.equal(f1Ctrl.netWorth.status, "known");
    assert.equal(f1Ctrl.netWorth.value?.amount, "10000.00");

    await c3.call("save-other-asset", {
      effectiveAt: "2026-03-01",
      payload: {
        id: "llc-1",
        kind: "private_business",
        name: "Family Holdings LLC",
        valuationUsd: usd("25000.07"),
        valuedAsOf: "2026-03-01",
        costBasisUsd: usd("10000.00"),
      },
    });
    await c3.call("save-other-asset", {
      effectiveAt: "2026-04-01",
      payload: {
        id: "boat-1",
        kind: "boat",
        name: "Lake Skiff",
        valuationUsd: usd("0.00"),
        valuedAsOf: "2026-04-01",
      },
    });
    const gotLlc = await c3.call<
      Record<string, unknown>,
      { revision: string; payload: { valuationUsd: { amount: string } } }
    >("get-other-asset", { id: "llc-1" });
    assert.equal(gotLlc.revision, "1");
    assert.equal(gotLlc.payload.valuationUsd.amount, "25000.07");

    const f1Known = await c3.call<
      Record<string, unknown>,
      { netWorth: { status: string; value?: { amount: string } } }
    >("household-currency-report", { asOf: "2026-06-30" });
    assert.equal(f1Known.netWorth.status, "known");
    assert.equal(f1Known.netWorth.value?.amount, "35000.07");

    const f1Before = await c3.call<
      Record<string, unknown>,
      { netWorth: { status: string; value?: { amount: string } } }
    >("household-currency-report", { asOf: "2026-02-28" });
    assert.equal(f1Before.netWorth.value?.amount, "10000.00");

    await c3.call("save-other-asset", {
      effectiveAt: "2026-05-01",
      payload: { id: "note-1", kind: "note", name: "Family Note" },
    });
    const f1Unvalued = await c3.call<
      Record<string, unknown>,
      { knownNetWorth: { amount: string }; missingAccountCount: number; netWorth: { status: string; reason?: string } }
    >("household-currency-report", { asOf: "2026-06-30" });
    assert.equal(f1Unvalued.knownNetWorth.amount, "35000.07");
    assert.equal(f1Unvalued.missingAccountCount, 1);
    assert.equal(f1Unvalued.netWorth.status, "unknown");
    assert.equal(f1Unvalued.netWorth.reason, "incomplete-inputs");

    // F-2: Secret / BIP-39 rejection boundary fails closed without echoing rejected words.
    try {
      await c3.call("save-other-asset", {
        effectiveAt: "2026-06-01",
        payload: {
          id: "bad-crypto",
          kind: "crypto_custody",
          name: "Bad Vault",
          custodyNote: "abandon ability able about above absent absorb abstract absurd abuse access accident",
        },
      });
      assert.fail("expected invalid_input for BIP-39");
    } catch (err) {
      assert(err instanceof PlanFiError);
      assert.equal(err.code, "invalid_input");
      assert.equal(err.pointer, "/payload/custodyNote");
      assert(!err.message.includes("abandon"), "error echoed secret word");
    }

    // F-6: Native OtherAsset in C1 audit-ownership lifecycle.
    await c3.call("save-household-entity", {
      effectiveAt: "2024-06-01",
      payload: { id: "alex", kind: "person", displayName: "Alex Rivera" },
    });
    await c3.call("save-household-entity", {
      effectiveAt: "2024-06-01",
      payload: { id: "ren", kind: "person", displayName: "Ren Rivera" },
    });
    const c3Audit1 = await c3.call<Record<string, unknown>, { findings: Array<{ code: string; ref: string }> }>(
      "audit-ownership",
      {},
    );
    assert(c3Audit1.findings.some((f) => f.code === "missing_ownership_edge" && f.ref === "other:llc-1"));
    await c3.call("save-ownership-edge", {
      effectiveAt: "2026-06-01",
      payload: {
        assetRef: "other:llc-1",
        currentTitling: { kind: "individual", holderRefs: ["entity:alex"] },
        targetTitling: { kind: "individual", holderRefs: ["entity:alex"] },
        fundingStatus: "intentionally_outside",
        owners: [{ entityRef: "entity:alex", bps: 10000 }],
        beneficiaries: { applicability: "not_applicable" },
        transferEvidence: "pod_tod",
        verifiedAsOf: "2026-06-01",
      },
    });
    const c3Audit2 = await c3.call<Record<string, unknown>, { findings: Array<{ code: string; ref: string }> }>(
      "audit-ownership",
      {},
    );
    assert(!c3Audit2.findings.some((f) => f.code === "missing_ownership_edge" && f.ref === "other:llc-1"));
    const archLlc = await c3.call<Record<string, unknown>, { status: string; revision: string }>(
      "archive-other-asset",
      { id: "llc-1", effectiveAt: "2026-06-15", expectedRevision: "1" },
    );
    assert.equal(archLlc.status, "tombstoned");
    assert.equal(archLlc.revision, "2");
    const c3Audit3 = await c3.call<Record<string, unknown>, { findings: Array<{ code: string; ref: string }> }>(
      "audit-ownership",
      {},
    );
    assert(c3Audit3.findings.some((f) => f.code === "unresolved_asset" && f.ref === "other:llc-1"));

    // F-3 / F-4 / F-5: PropertySummary rollup, PMI boundary, §121 basis, list-cards, multi-property isolation, zero URI leak.
    await c3.call("save-lender-loan", {
      id: "mtg-1",
      date: "2024-06-01",
      principal: usd("400000.00"),
      openingEscrow: usd("2400.00"),
      originalTermMonths: 360,
      monthlyPI: usd("2398.20"),
      pmi: { monthly: usd("125.00"), months: 24 },
      autopayAccountId: "joint-checking",
    });
    await c3.call("save-real-estate-property", {
      property: {
        id: "main-home",
        name: "Main Street Home",
        kind: "primary_residence",
        owner: "Alex & Ren",
        purchaseDate: "2024-06-01",
        purchasePrice: usd("500000.00"),
        closingCosts: usd("12500.00"),
        capitalImprovements: usd("15000.00"),
        costBasisAdjustmentUsd: usd("3250.50"),
        primaryResidenceStartDate: "2024-06-01",
        primaryResidenceEndDate: "2026-06-15",
        lenderLoanId: "mtg-1",
      },
    });
    const loansList = await c3.call<Record<string, unknown>, Array<{ revision: string }>>("list-lender-loans", {});
    await c3.call("save-lender-loan", {
      id: "mtg-1",
      date: "2024-06-01",
      principal: usd("400000.00"),
      openingEscrow: usd("2400.00"),
      originalTermMonths: 360,
      monthlyPI: usd("2398.20"),
      pmi: { monthly: usd("125.00"), months: 24 },
      propertyId: "main-home",
      autopayAccountId: "joint-checking",
      revision: loansList[0].revision,
    });
    const posting = await c3.call<Record<string, unknown>, { fitId: string; revision: string }>(
      "save-manual-posting",
      {
        id: "mtg-pay-may",
        destination: "joint-checking",
        date: "2026-05-01",
        payee: "First Mortgage Servicer",
        amount: usd("-2998.20"),
      },
    );
    await c3.call("record-loan-payment", {
      loanId: "mtg-1",
      destination: "joint-checking",
      fitId: posting.fitId,
      revision: posting.revision,
      principal: usd("500.00"),
      interest: usd("1898.20"),
      escrow: usd("600.00"),
    });
    await c3.call("save-card", {
      id: "everyday",
      name: "Everyday Rewards",
      closingDay: 25,
      paymentDay: 18,
      autopayAccountId: "joint-checking",
      primaryHolderEntityRef: "entity:alex",
      authorizedUserEntityRefs: ["entity:ren"],
    });
    await c3.call("save-card", {
      id: "cabin-card",
      name: "Cabin Card",
      closingDay: 20,
      paymentDay: 15,
    });
    const cards = await c3.call<Record<string, unknown>, Array<{ id: string; autopayAccountId?: string }>>(
      "list-cards",
      {},
    );
    assert.deepEqual(
      cards.map((cd) => cd.id),
      ["cabin-card", "everyday"],
    );
    assert.equal(cards[1].autopayAccountId, "joint-checking");

    for (const bill of [
      { id: "electric", name: "City Electric", kind: "expense", category: "utilities", cardId: "everyday", frequency: "monthly", startDate: "2026-01-01", amount: usd("149.99"), obligationMeta: { linkedPropertyId: "main-home", provider: "City Power", accountNumberLast4: "4821", autopay: true, paymentMethodRef: "card:everyday", portalUrl: "https://power.example.invalid/pay" } },
      { id: "water", name: "City Water", kind: "expense", category: "utilities", frequency: "quarterly", startDate: "2026-01-01", amount: usd("100.01"), obligationMeta: { linkedPropertyId: "main-home", autopay: true, paymentMethodRef: "account:joint-checking" } },
      { id: "lawn", name: "Lawn Service", kind: "expense", category: "maintenance", frequency: "weekly", startDate: "2026-01-01", amount: usd("45.00"), obligationMeta: { linkedPropertyId: "main-home", autopay: true, paymentMethodRef: "account:joint-checking" } },
      { id: "hoa", name: "HOA Dues", kind: "expense", category: "hoa", frequency: "annual", startDate: "2026-01-01", amount: usd("600.00"), obligationMeta: { linkedPropertyId: "main-home", autopay: true, paymentMethodRef: "account:joint-checking" } },
      { id: "ended-gas", name: "Old Gas", kind: "expense", category: "utilities", frequency: "monthly", startDate: "2025-01-01", endDate: "2025-12-31", amount: usd("80.00"), obligationMeta: { linkedPropertyId: "main-home", autopay: true, paymentMethodRef: "account:joint-checking" } },
    ]) {
      await c3.call("save-entry", { entry: bill });
    }
    await c3.call("save-document-ref", {
      effectiveAt: "2026-05-01",
      payload: {
        id: "main-deed",
        kind: "deed",
        title: "Main Home Deed",
        uri: "file:///demo/main-deed.pdf",
        sha256: sha1,
        effectiveDate: "2024-06-01",
        verifiedAt: "2026-05-01T12:00:00Z",
        linkedRefs: ["property:main-home"],
      },
    });
    await c3.call("save-document-ref", {
      effectiveAt: "2026-05-01",
      payload: {
        id: "main-roof",
        kind: "capital_improvement",
        title: "Roof Invoice",
        uri: "file:///demo/main-roof.pdf",
        sha256: sha2,
        effectiveDate: "2025-07-01",
        verifiedAt: "2026-05-01T12:00:00Z",
        linkedRefs: ["property:main-home"],
      },
    });
    await c3.call("save-ownership-edge", {
      effectiveAt: "2026-05-01",
      payload: {
        assetRef: "property:main-home",
        currentTitling: { kind: "joint", holderRefs: ["entity:alex", "entity:ren"] },
        targetTitling: { kind: "joint", holderRefs: ["entity:alex", "entity:ren"] },
        fundingStatus: "intentionally_outside",
        owners: [{ entityRef: "entity:alex", bps: 5000 }, { entityRef: "entity:ren", bps: 5000 }],
        beneficiaries: { applicability: "not_applicable" },
        transferEvidence: "survivorship",
        verifiedAsOf: "2026-05-01",
      },
    });
    await c3.call("save-real-estate-property", {
      property: {
        id: "cabin",
        name: "Pine Lake Cabin",
        kind: "primary_residence",
        owner: "Alex & Ren",
        purchaseDate: "2023-06-01",
        purchasePrice: usd("200000.00"),
        primaryResidenceStartDate: "2023-06-01",
        primaryResidenceEndDate: "2026-06-15",
      },
    });
    await c3.call("save-entry", {
      entry: {
        id: "cabin-power",
        name: "Cabin Power",
        kind: "expense",
        category: "utilities",
        cardId: "cabin-card",
        frequency: "monthly",
        startDate: "2026-01-01",
        amount: usd("75.00"),
        obligationMeta: { linkedPropertyId: "cabin", paymentMethodRef: "card:cabin-card" },
      },
    });

    type PropertySummaryItem = {
      property: { id: string };
      costBasis: { adjustedBasisUsd: { amount: string }; basisAuditStatus: string };
      mortgages: Array<{
        remainingDebtUsd?: { amount: string };
        escrowBalanceUsd?: { amount: string };
        activeMonthlyPMIUsd?: { amount: string };
      }>;
      recurringCostSummary: {
        activeBillCount: number;
        annualizedRecurringBillsUsd: { amount: string };
        monthlyEquivalentRecurringBillsUsd: { amount: string };
      };
      completeness: { complete: boolean; gaps: Array<{ code: string }> };
    };
    const maySum = await c3.call<Record<string, unknown>, { properties: PropertySummaryItem[] }>(
      "property-summary",
      { asOf: "2026-05-15", propertyId: "main-home" },
    );
    assert.equal(maySum.properties[0].mortgages[0].activeMonthlyPMIUsd?.amount, "125.00");

    const juneSum = await c3.call<Record<string, unknown>, { properties: PropertySummaryItem[] }>(
      "property-summary",
      { asOf: "2026-06-15" },
    );
    const juneJson = JSON.stringify(juneSum);
    assert(!juneJson.includes("file:///"), "property-summary leaked file:/// URI");
    assert(!juneJson.includes('"uri"'), "property-summary leaked uri property");
    assert.deepEqual(
      juneSum.properties.map((p) => p.property.id),
      ["cabin", "main-home"],
    );
    const [cabinItem, mainItem] = juneSum.properties;
    assert.equal(mainItem.mortgages[0].remainingDebtUsd?.amount, "399500.00");
    assert.equal(mainItem.mortgages[0].escrowBalanceUsd?.amount, "3000.00");
    assert.equal(mainItem.mortgages[0].activeMonthlyPMIUsd?.amount, "0.00");
    assert.equal(mainItem.costBasis.adjustedBasisUsd.amount, "530750.50");
    assert.equal(mainItem.costBasis.basisAuditStatus, "documented");
    assert.equal(mainItem.recurringCostSummary.activeBillCount, 4);
    assert.equal(mainItem.recurringCostSummary.annualizedRecurringBillsUsd.amount, "5139.92");
    assert.equal(mainItem.recurringCostSummary.monthlyEquivalentRecurringBillsUsd.amount, "428.33");
    assert.equal(mainItem.completeness.complete, true);
    assert.deepEqual(mainItem.completeness.gaps, []);
    assert.equal(cabinItem.completeness.complete, false);
    assert.deepEqual(
      cabinItem.completeness.gaps.map((g) => g.code),
      [
        "missing_card_autopay",
        "missing_deed",
        "missing_ownership_edge",
        "unconfigured_bill_autopay",
      ],
    );

    // C4 Risk domain end-to-end integration (5 ops: save/get/list/archive-insurance-policy + assess-household-risk).
    const riskDb = path.join(work, "c4-risk.sqlite");
    const c4 = new PlanFiClient({ binary, db: riskDb });
    const riskCatalog = await c4.catalog({ domain: "risk" });
    assert.deepEqual(
      riskCatalog.map((op) => op.name),
      [
        "archive-insurance-policy",
        "assess-household-risk",
        "get-insurance-policy",
        "list-insurance-policies",
        "save-insurance-policy",
      ],
    );
    await c4.call("save-household-entity", {
      effectiveAt: "2026-01-01",
      payload: { id: "alex", kind: "person", displayName: "Alex Rivera" },
    });
    await c4.call("save-household-entity", {
      effectiveAt: "2026-01-01",
      payload: { id: "sam", kind: "person", displayName: "Sam Rivera" },
    });
    const savedTerm = await c4.call<
      Record<string, unknown>,
      { status: string; revision: string; payload: { employerSponsored: boolean; coverageAmount: { amount: string } } }
    >("save-insurance-policy", {
      effectiveAt: "2026-01-01",
      payload: {
        id: "term-port",
        kind: "term_life",
        carrier: "Example Mutual Life",
        policyNumber: "TL-2026-01",
        employerSponsored: false,
        insuredEntityId: "alex",
        ownerEntityId: "alex",
        coverageAmount: usd("1000000.00"),
        deductible: usd("0.00"),
        annualPremium: usd("960.00"),
        renewalDate: "2026-01-01",
        termEndDate: "2028-06-15",
        beneficiaries: { primary: [{ entityId: "sam", bps: 10000 }] },
      },
    });
    assert.equal(savedTerm.status, "active");
    assert.equal(savedTerm.revision, "1");
    assert.equal(savedTerm.payload.employerSponsored, false);
    const gotTerm = await c4.call<{ id: string }, { payload: { coverageAmount: { amount: string } } }>(
      "get-insurance-policy",
      { id: "term-port" },
    );
    assert.equal(gotTerm.payload.coverageAmount.amount, "1000000.00");

    await c4.call("save-insurance-policy", {
      effectiveAt: "2026-01-01",
      payload: {
        id: "term-emp",
        kind: "term_life",
        carrier: "Example Group Life",
        policyNumber: "GRP-2026-02",
        employerSponsored: true,
        insuredEntityId: "alex",
        ownerEntityId: "alex",
        coverageAmount: usd("800000.00"),
        deductible: usd("0.00"),
        annualPremium: usd("0.00"),
        renewalDate: "2026-01-01",
        termEndDate: "2035-12-31",
      },
    });
    await c4.call("save-insurance-policy", {
      effectiveAt: "2026-01-01",
      payload: {
        id: "umb-1",
        kind: "umbrella",
        carrier: "Example Excess",
        policyNumber: "UMB-2026-01",
        employerSponsored: false,
        insuredEntityId: "alex",
        ownerEntityId: "alex",
        coverageAmount: usd("1000000.00"),
        deductible: usd("0.00"),
        annualPremium: usd("425.00"),
        renewalDate: "2026-01-01",
      },
    });
    const empPolicies = await c4.call<
      Record<string, unknown>,
      Array<{ payload: { id: string } }>
    >("list-insurance-policies", { employerSponsored: true });
    assert.deepEqual(
      empPolicies.map((p) => p.payload.id),
      ["term-emp"],
    );

    type RiskResult = {
      complete: boolean;
      umbrella: { coverageRatioBps?: number; rawNetWorthGapUsd: { status: string; value?: { amount: string } } };
      lifeAndExpiry: {
        totalLifeCoverageGapUsd: { status: string; value?: { amount: string } };
        portableLifeCoverageGapUsd: { status: string; value?: { amount: string } };
      };
      jobLossRunway: {
        baselineFullMonths?: number;
        baselineRunwayMonthsHundredths?: number;
        baselineShortfallUsd: { status: string; value?: { amount: string } };
        meetsBaselineTarget?: boolean;
        meetsReducedTarget?: boolean;
      };
    };
    const riskRes = await c4.call<Record<string, unknown>, RiskResult>("assess-household-risk", {
      asOf: "2026-06-15",
      netWorthOverrideUsd: usd("1450000.25"),
      annualHouseholdIncomeUsd: usd("180000.00"),
      liquidCashOverrideUsd: usd("29999.99"),
      baselineMonthlySpendUsd: usd("5000.00"),
      reducedMonthlySpendUsd: usd("4000.00"),
    });
    assert.equal(riskRes.complete, true);
    assert.equal(riskRes.umbrella.coverageRatioBps, 6897);
    assert.equal(riskRes.umbrella.rawNetWorthGapUsd.value?.amount, "450000.25");
    assert.equal(riskRes.lifeAndExpiry.totalLifeCoverageGapUsd.value?.amount, "0.00");
    assert.equal(riskRes.lifeAndExpiry.portableLifeCoverageGapUsd.value?.amount, "800000.00");
    assert.equal(riskRes.jobLossRunway.baselineFullMonths, 5);
    assert.equal(riskRes.jobLossRunway.baselineRunwayMonthsHundredths, 600);
    assert.equal(riskRes.jobLossRunway.baselineShortfallUsd.value?.amount, "0.01");
    assert.equal(riskRes.jobLossRunway.meetsBaselineTarget, false);
    assert.equal(riskRes.jobLossRunway.meetsReducedTarget, true);

    await expectPlanFiError(
      () =>
        c4.call("save-insurance-policy", {
          effectiveAt: "2026-06-01",
          payload: {
            id: "bad-bps",
            kind: "term_life",
            carrier: "Example Mutual",
            policyNumber: "TL-BAD",
            employerSponsored: false,
            insuredEntityId: "alex",
            ownerEntityId: "alex",
            coverageAmount: usd("500000.00"),
            deductible: usd("0.00"),
            annualPremium: usd("500.00"),
            renewalDate: "2026-06-01",
            termEndDate: "2036-06-01",
            beneficiaries: { primary: [{ entityId: "sam", bps: 9999 }] },
          },
        }),
      "invalid_input",
      "/payload/beneficiaries/primary",
    );

    const archTerm = await c4.call<Record<string, unknown>, { status: string; revision: string }>(
      "archive-insurance-policy",
      { id: "term-port", effectiveAt: "2026-06-15", expectedRevision: "1" },
    );
    assert.equal(archTerm.status, "tombstoned");
    assert.equal(archTerm.revision, "2");
    const afterPolicies = await c4.call<Record<string, unknown>, Array<{ payload: { id: string } }>>(
      "list-insurance-policies",
      {},
    );
    assert.deepEqual(
      afterPolicies.map((p) => p.payload.id),
      ["term-emp", "umb-1"],
    );

    // C5 Mandate domain end-to-end integration (4 ops: save/get/archive-household-mandate + evaluate-mandate).
    const mandateDb = path.join(work, "c5-mandate.sqlite");
    const c5 = new PlanFiClient({ binary, db: mandateDb });
    const mandateCatalog = await c5.catalog({ domain: "mandate" });
    assert.deepEqual(
      mandateCatalog.map((op) => [op.name, op.householdAccess]),
      [
        ["archive-household-mandate", "write"],
        ["evaluate-mandate", "read"],
        ["get-household-mandate", "read"],
        ["save-household-mandate", "write"],
      ],
    );
    const mandateDts = execFileSync(binary, ["ops", "typescript", "-domain", "mandate"], {
      encoding: "utf8",
    });
    for (const opName of [
      "save-household-mandate",
      "get-household-mandate",
      "archive-household-mandate",
      "evaluate-mandate",
    ]) {
      assert(mandateDts.includes(`"${opName}"`), `TypeScript mandate declarations missing ${opName}`);
    }

    const savedMandate1 = await c5.call<
      Record<string, unknown>,
      {
        status: string;
        revision: string;
        effectiveAt: string;
        payload: {
          allocationTargets: Array<{ assetClass: string; targetBps: number; bandBps: number }>;
          cashReserveFloor: { amount: string };
        };
      }
    >("save-household-mandate", {
      effectiveAt: "2026-01-01",
      payload: {
        cashReserveFloor: usd("20000.00"),
        cashReserveTarget: usd("30000.00"),
        monthlyInvestTarget: usd("2000.00"),
        allocationTargets: [
          { assetClass: "us_equity", targetBps: 7000, bandBps: 500 },
          { assetClass: "bonds", targetBps: 3000, bandBps: 500 },
        ],
        maxSingleStockBps: 1500,
        minUmbrellaCoverageRatioBps: 10000,
        taxPriorityOrder: ["emergency_cash", "401k_match", "hsa"],
        alertMaterialityUsd: usd("500.00"),
        familyPriorities: ["Maintain 6-month reserve"],
      },
    });
    assert.equal(savedMandate1.status, "active");
    assert.equal(savedMandate1.revision, "1");
    assert.equal(savedMandate1.payload.allocationTargets[0].assetClass, "bonds");

    const savedMandate2 = await c5.call<
      Record<string, unknown>,
      { status: string; revision: string; effectiveAt: string }
    >("save-household-mandate", {
      effectiveAt: "2026-06-01",
      expectedRevision: "1",
      payload: {
        cashReserveFloor: usd("30000.00"),
        cashReserveTarget: usd("45000.00"),
        monthlyInvestTarget: usd("2500.00"),
        allocationTargets: [
          { assetClass: "bonds", targetBps: 4000, bandBps: 500 },
          { assetClass: "us_equity", targetBps: 6000, bandBps: 500 },
        ],
        maxSingleStockBps: 1000,
        minUmbrellaCoverageRatioBps: 15000,
        taxPriorityOrder: ["emergency_cash", "hsa", "401k_match", "401k_max"],
        alertMaterialityUsd: usd("500.00"),
        familyPriorities: [],
      },
    });
    assert.equal(savedMandate2.status, "active");
    assert.equal(savedMandate2.revision, "2");

    // Bi-temporal get-household-mandate resolves rev 1 in March and rev 2 in June.
    const gotMar = await c5.call<Record<string, unknown>, { revision: string; effectiveAt: string }>(
      "get-household-mandate",
      { asOf: "2026-03-15" },
    );
    assert.equal(gotMar.revision, "1");
    const gotCur = await c5.call<Record<string, unknown>, { revision: string; effectiveAt: string }>(
      "get-household-mandate",
      {},
    );
    assert.equal(gotCur.revision, "2");

    type MandateEvalResult = {
      mandateRevision: string;
      overallStatus: string;
      complete: boolean;
      summary: { totalRules: number };
      rules: Array<{ ruleId: string; status: string }>;
    };
    const evalRes = await c5.call<Record<string, unknown>, MandateEvalResult>("evaluate-mandate", {
      asOf: "2026-06-15",
      liquidCashOverrideUsd: usd("45000.00"),
      netWorthOverrideUsd: usd("1000000.00"),
    });
    assert.equal(evalRes.mandateRevision, "2");
    assert.equal(evalRes.complete, true);
    assert.equal(evalRes.summary.totalRules, 5);
    assert.deepEqual(
      evalRes.rules.map((r) => r.ruleId),
      [
        "cash_reserve",
        "monthly_invest_target",
        "allocation_targets",
        "max_single_stock",
        "umbrella_coverage",
      ],
    );

    // Invalid allocation bps sum fails closed with JSON Pointer.
    await expectPlanFiError(
      () =>
        c5.call("save-household-mandate", {
          effectiveAt: "2026-06-02",
          expectedRevision: "2",
          payload: {
            cashReserveFloor: usd("30000.00"),
            cashReserveTarget: usd("45000.00"),
            monthlyInvestTarget: usd("2500.00"),
            allocationTargets: [{ assetClass: "us_equity", targetBps: 9999, bandBps: 500 }],
            maxSingleStockBps: 1000,
            minUmbrellaCoverageRatioBps: 10000,
            taxPriorityOrder: ["emergency_cash"],
            alertMaterialityUsd: usd("500.00"),
            familyPriorities: [],
          },
        }),
      "invalid_input",
      "/payload/allocationTargets",
    );

    const archMandate = await c5.call<Record<string, unknown>, { status: string; revision: string }>(
      "archive-household-mandate",
      { effectiveAt: "2026-06-30", expectedRevision: "2" },
    );
    assert.equal(archMandate.status, "tombstoned");
    assert.equal(archMandate.revision, "3");
    await expectPlanFiError(() => c5.call("get-household-mandate", {}), "not_found");

    // C6 Governance domain end-to-end integration (15 ops + HouseholdState/AuditLog/OpportunityBrief parity).
    const govDb = path.join(work, "c6-governance.sqlite");
    const c6 = new PlanFiClient({ binary, db: govDb });
    const allCanonical = await c6.catalog({ excludeDeprecated: true });
    assert.equal(allCanonical.length, 261, `expected 261 canonical ops, got ${allCanonical.length}`);
    const govCatalog = await c6.catalog({ domain: "governance" });
    assert.deepEqual(
      govCatalog.map((op) => [op.name, op.householdAccess]),
      [
        ["archive-decision-record", "write"],
        ["archive-exception-state", "write"],
        ["commit-change-proposal", "write"],
        ["evaluate-authorization", "read"],
        ["get-change-proposal", "read"],
        ["get-decision-record", "read"],
        ["get-exception-state", "read"],
        ["get-standing-authorization", "read"],
        ["list-change-proposals", "read"],
        ["list-decision-records", "read"],
        ["list-exception-states", "read"],
        ["list-standing-authorizations", "read"],
        ["preview-change-proposal", "read"],
        ["reject-change-proposal", "write"],
        ["revoke-standing-authorization", "write"],
        ["save-decision-record", "write"],
        ["save-exception-state", "write"],
        ["save-standing-authorization", "write"],
        ["stage-change-proposal", "write"],
        ["verify-decision-execution", "read"],
      ],
    );
    const govDts = execFileSync(binary, ["ops", "typescript", "-domain", "governance"], {
      encoding: "utf8",
    });
    for (const op of govCatalog) {
      assert(govDts.includes(`"${op.name}"`), `TypeScript governance declarations missing ${op.name}`);
    }

    await c6.call("save-household-entity", {
      effectiveAt: "2026-06-01",
      payload: { id: "alex", kind: "person", displayName: "Alex Rivera" },
    });
    await c6.call("save-document-ref", {
      effectiveAt: "2026-06-01",
      payload: {
        id: "doc-cpa-letter",
        kind: "statement",
        title: "Synthetic CPA Onboarding Letter",
        uri: "file:///demo/cpa-onboarding-letter.pdf",
        sha256: "a".repeat(64),
        effectiveDate: "2026-06-01",
        linkedRefs: ["entity:alex"],
      },
    });
    type GovState = {
      digest: string;
      householdEntities: { count: number; digest: string };
      changeProposals: { count: number; digest: string };
      decisionRecords: { count: number; digest: string };
      exceptionStates: { count: number; digest: string };
    };
    const govStateBefore = await c6.call<Record<string, never>, GovState>("household-state");

    const stagedProp = await c6.call<
      Record<string, unknown>,
      {
        proposal: { status: string; revision: string; payload: { id: string; status: string } };
        diffPreview: { valid: boolean; operationCount: number; operations: Array<Record<string, unknown>> };
      }
    >("stage-change-proposal", {
      id: "prop-sdk-01",
      title: "Stage Ren Rivera from CPA letter",
      sourceDocumentRefId: "doc-cpa-letter",
      proposedBy: "extractor:synthetic",
      effectiveAt: "2026-06-02",
      operations: [
        {
          op: "save-household-entity",
          targetRef: { domain: "household-entity", keyParts: ["ren"] },
          payload: { id: "ren", kind: "person", displayName: "Ren Rivera" },
        },
      ],
    });
    assert.equal(stagedProp.proposal.status, "active");
    assert.equal(stagedProp.proposal.revision, "1");
    assert.equal(stagedProp.proposal.payload.status, "pending");
    assert.equal(stagedProp.diffPreview.valid, true);
    assert.equal(stagedProp.diffPreview.operationCount, 1);

    const previewed = await c6.call<
      Record<string, unknown>,
      { valid: boolean; proposalId?: string; operationCount: number }
    >("preview-change-proposal", { proposalId: "prop-sdk-01" });
    assert.equal(previewed.valid, true);
    assert.equal(previewed.proposalId, "prop-sdk-01");

    const gotProp = await c6.call<Record<string, unknown>, { revision: string }>(
      "get-change-proposal",
      { id: "prop-sdk-01" },
    );
    assert.equal(gotProp.revision, "1");
    const listedProps = await c6.call<Record<string, unknown>, Array<{ payload: { id: string } }>>(
      "list-change-proposals",
      { status: "pending" },
    );
    assert.deepEqual(
      listedProps.map((p) => p.payload.id),
      ["prop-sdk-01"],
    );

    const govStateStaged = await c6.call<Record<string, never>, GovState>("household-state");
    assert.equal(govStateStaged.changeProposals.count, 1);
    assert.equal(govStateStaged.householdEntities.count, govStateBefore.householdEntities.count);
    assert.equal(govStateStaged.householdEntities.digest, govStateBefore.householdEntities.digest);

    const committedProp = await c6.call<
      Record<string, unknown>,
      {
        proposal: { revision: string; payload: { status: string } };
        committedRevisions: Array<{ targetRef: { domain: string; keyParts: string[] } }>;
      }
    >("commit-change-proposal", {
      id: "prop-sdk-01",
      expectedRevision: "1",
      approvedBy: ["alex"],
      actorEntityId: "alex",
      effectiveAt: "2026-06-03",
    });
    assert.equal(committedProp.proposal.revision, "2");
    assert.equal(committedProp.proposal.payload.status, "committed");
    assert.equal(committedProp.committedRevisions.length, 1);

    const govAudit = await c6.call<
      Record<string, unknown>,
      { entries: Array<{ proposalId?: string; sourceDocId?: string }> }
    >("audit-log", { proposalId: "prop-sdk-01" });
    assert.ok(govAudit.entries.length >= 1, "audit-log(proposalId) must return committed entries");
    assert.equal(govAudit.entries[0].proposalId, "prop-sdk-01");
    assert.equal(govAudit.entries[0].sourceDocId, "doc-cpa-letter");

    await c6.call("stage-change-proposal", {
      id: "prop-sdk-reject",
      title: "Reject candidate entity",
      proposedBy: "extractor:synthetic",
      effectiveAt: "2026-06-03",
      operations: [
        {
          op: "save-household-entity",
          targetRef: { domain: "household-entity", keyParts: ["jordan"] },
          payload: { id: "jordan", kind: "person", displayName: "Jordan Rivera" },
        },
      ],
    });
    const rejectedProp = await c6.call<
      Record<string, unknown>,
      { revision: string; payload: { status: string } }
    >("reject-change-proposal", {
      id: "prop-sdk-reject",
      expectedRevision: "1",
      rejectedBy: "alex",
      rejectionReason: "Duplicate intake",
      actorEntityId: "alex",
      effectiveAt: "2026-06-04",
    });
    assert.equal(rejectedProp.revision, "2");
    assert.equal(rejectedProp.payload.status, "rejected");

    const govStateCommitted = await c6.call<Record<string, never>, GovState>("household-state");
    assert.notEqual(govStateCommitted.householdEntities.digest, govStateBefore.householdEntities.digest);
    assert.equal(govStateCommitted.householdEntities.count, govStateBefore.householdEntities.count + 2);

    const savedDec = await c6.call<Record<string, unknown>, { status: string; revision: string }>(
      "save-decision-record",
      {
        effectiveAt: "2026-06-01",
        actorEntityId: "alex",
        payload: {
          id: "dec-sdk-401k",
          title: "Increase 401(k) deferral",
          status: "approved",
          category: "retirement",
          snapshotDigest: govStateCommitted.digest,
          summary: "Increase employee deferral to $1,000 per paycheck.",
          rationale: "Cash reserve exceeds target.",
          alternatives: [],
          approvedBy: ["alex"],
          decidedAt: "2026-06-01",
          verificationRule: {
            kind: "paycheck_actuals",
            windowStart: "2026-06-01",
            windowEnd: "2026-06-30",
            expectedAmount: usd("1000.00"),
            tolerance: usd("25.00"),
            matchMode: "single",
            earnerId: "alex",
            metric: "k401_employee_per_paycheck",
          },
        },
      },
    );
    assert.equal(savedDec.status, "active");
    assert.equal(savedDec.revision, "1");
    const gotDec = await c6.call<Record<string, unknown>, { revision: string }>(
      "get-decision-record",
      { id: "dec-sdk-401k" },
    );
    assert.equal(gotDec.revision, "1");
    const listedDecs = await c6.call<Record<string, unknown>, Array<{ payload: { id: string } }>>(
      "list-decision-records",
      { status: "approved" },
    );
    assert.deepEqual(
      listedDecs.map((d) => d.payload.id),
      ["dec-sdk-401k"],
    );
    const verifiedDec = await c6.call<
      Record<string, unknown>,
      { items: Array<{ decisionId: string; status: string }> }
    >("verify-decision-execution", {
      asOf: "2026-06-15",
      decisionId: "dec-sdk-401k",
      paycheckObservations: [
        {
          earnerId: "alex",
          observedDate: "2026-06-12",
          metric: "k401_employee_per_paycheck",
          amount: usd("1000.00"),
        },
      ],
    });
    assert.equal(verifiedDec.items.length, 1);
    assert.equal(verifiedDec.items[0].status, "verified");

    const archDec = await c6.call<Record<string, unknown>, { status: string; revision: string }>(
      "archive-decision-record",
      { id: "dec-sdk-401k", expectedRevision: "1", effectiveAt: "2026-06-30", actorEntityId: "alex" },
    );
    assert.equal(archDec.status, "tombstoned");
    assert.equal(archDec.revision, "2");

    const savedExc = await c6.call<Record<string, unknown>, { status: string; revision: string }>(
      "save-exception-state",
      {
        effectiveAt: "2026-06-01",
        actorEntityId: "alex",
        payload: {
          fingerprint: "mandate:cash_reserve:warn",
          status: "snoozed",
          snoozedUntil: "2026-09-01",
          note: "Waiting for bonus deposit.",
          updatedBy: "alex",
        },
      },
    );
    assert.equal(savedExc.status, "active");
    assert.equal(savedExc.revision, "1");
    const gotExc = await c6.call<Record<string, unknown>, { revision: string }>(
      "get-exception-state",
      { fingerprint: "mandate:cash_reserve:warn" },
    );
    assert.equal(gotExc.revision, "1");
    const listedExcs = await c6.call<
      Record<string, unknown>,
      Array<{ payload: { fingerprint: string } }>
    >("list-exception-states", { status: "snoozed" });
    assert.deepEqual(
      listedExcs.map((e) => e.payload.fingerprint),
      ["mandate:cash_reserve:warn"],
    );

    const quietBrief = await c6.call<
      Record<string, unknown>,
      { quietSummary?: { enabled: boolean; suppressedCount: number } }
    >("household-opportunity-brief", { asOf: "2026-06-15", quietMode: true });
    assert(quietBrief.quietSummary !== undefined, "quietSummary must be populated when quietMode:true");
    assert.equal(quietBrief.quietSummary.enabled, true);

    await expectPlanFiError(
      () =>
        c6.call("save-exception-state", {
          effectiveAt: "2026-06-02",
          payload: {
            fingerprint: "mandate:cash_reserve:bad",
            status: "snoozed",
            note: "Missing snoozedUntil must fail closed",
          },
        }),
      "invalid_input",
      "/payload/snoozedUntil",
    );

    const archExc = await c6.call<Record<string, unknown>, { status: string; revision: string }>(
      "archive-exception-state",
      {
        fingerprint: "mandate:cash_reserve:warn",
        expectedRevision: "1",
        effectiveAt: "2026-06-30",
        actorEntityId: "alex",
      },
    );
    assert.equal(archExc.status, "tombstoned");
    assert.equal(archExc.revision, "2");

    // C7 Close & A2 Reconciliation domain end-to-end integration (7 ops + TS codegen + duplicate already_exists).
    const closeDb = path.join(work, "c7-close.sqlite");
    const c7 = new PlanFiClient({ binary, db: closeDb });
    const fullCatalogForParity = await c7.catalog();
    assert.equal(fullCatalogForParity.length, 268, `expected 268 registered ops (261 canonical + 7 deprecated aliases), got ${fullCatalogForParity.length}`);
    const closeCatalog = await c7.catalog({ domain: "close" });
    assert.deepEqual(
      closeCatalog.map((op) => [op.name, op.householdAccess]),
      [
        ["archive-close-policy", "write"],
        ["assess-financial-completeness", "read"],
        ["close-month", "write"],
        ["get-close-policy", "read"],
        ["household-deadlines", "read"],
        ["monthly-close-status", "read"],
        ["monthly-close-summary", "read"],
        ["net-worth-bridge", "read"],
        ["preview-household-reconciliation", "read"],
        ["preview-restatement", "read"],
        ["reconcile-household", "write"],
        ["restate-month", "write"],
        ["run-autonomous-cycle", "action-dependent"],
        ["save-close-policy", "write"],
      ],
    );
    const closeDts = execFileSync(binary, ["ops", "typescript", "-domain", "close"], {
      encoding: "utf8",
    });
    for (const op of closeCatalog) {
      assert(closeDts.includes(`"${op.name}"`), `TypeScript close declarations missing ${op.name}`);
    }

    await c7.call("save-household-entity", {
      effectiveAt: "2026-05-01",
      payload: { id: "alex", kind: "person", displayName: "Alex Rivera" },
    });
    await c7.call("set-opening-cash", { date: "2026-05-01", amount: usd("20000.00") });
    await c7.call("save-entry", {
      entry: {
        id: "rent",
        kind: "expense",
        name: "Monthly Rent",
        amount: usd("2500.00"),
        frequency: "monthly",
        startDate: "2026-05-05",
      },
    });
    await c7.call("reconcile-month", { month: "2026-05", actual: usd("17500.00") });
    await c7.call("reconcile-month", { month: "2026-06", actual: usd("15000.00") });

    const closeStatusBefore = await c7.call<
      Record<string, unknown>,
      { status: string; canClose: boolean; gates: Array<{ code: string }> }
    >("monthly-close-status", { month: "2026-06", asOf: "2026-07-02" });
    assert.equal(closeStatusBefore.status, "ready");
    assert.equal(closeStatusBefore.canClose, true);
    assert.equal(closeStatusBefore.gates.length, 6);

    const closedMay = await c7.call<
      Record<string, unknown>,
      { revision: string; status: string; effectiveAt: string }
    >("close-month", { month: "2026-05", asOf: "2026-06-02", actorEntityId: "alex" });
    assert.equal(closedMay.revision, "1");
    assert.equal(closedMay.status, "active");
    const closedJune = await c7.call<
      Record<string, unknown>,
      { revision: string; status: string; effectiveAt: string }
    >("close-month", { month: "2026-06", asOf: "2026-07-02", actorEntityId: "alex" });
    assert.equal(closedJune.revision, "1");
    assert.equal(closedJune.effectiveAt, "2026-06-30");

    await expectPlanFiError(
      () => c7.call("close-month", { month: "2026-06", asOf: "2026-07-03", actorEntityId: "alex" }),
      "already_exists",
    );

    const closeStatusAfter = await c7.call<
      Record<string, unknown>,
      { status: string; canClose: boolean; changedSinceClose: boolean; closedRecord?: { revision: string } }
    >("monthly-close-status", { month: "2026-06", asOf: "2026-07-02" });
    assert.equal(closeStatusAfter.status, "closed");
    assert.equal(closeStatusAfter.canClose, false);
    assert.equal(closeStatusAfter.changedSinceClose, false);
    assert.equal(closeStatusAfter.closedRecord?.revision, "1");

    const bridgeDate = await c7.call<
      Record<string, unknown>,
      { reconciledToCent: boolean; currency: string }
    >("net-worth-bridge", { fromDate: "2026-05-31", toDate: "2026-06-30" });
    assert.equal(bridgeDate.reconciledToCent, true);
    assert.equal(bridgeDate.currency, "USD");

    const bridgeClosed = await c7.call<
      Record<string, unknown>,
      { reconciledToCent: boolean; fromCloseMonth: string; toCloseMonth: string }
    >("net-worth-bridge", { fromCloseMonth: "2026-05", toCloseMonth: "2026-06" });
    assert.equal(bridgeClosed.reconciledToCent, true);
    assert.equal(bridgeClosed.fromCloseMonth, "2026-05");
    assert.equal(bridgeClosed.toCloseMonth, "2026-06");

    const deadlines = await c7.call<
      Record<string, unknown>,
      { from: string; through: string; count: number; deadlines: Array<{ category: string }> }
    >("household-deadlines", {
      from: "2026-06-01",
      through: "2026-12-31",
      asOf: "2026-06-15",
      owners: [{ id: "alex", birthDate: "1953-04-15" }],
    });
    assert.equal(deadlines.from, "2026-06-01");
    assert.equal(deadlines.count, deadlines.deadlines.length);
    assert(deadlines.count > 0, "expected statutory and budget deadlines");

    // A2 Reconciliation end-to-end execution (assess -> preview -> reconcile -> idempotent repeat + 7-gate close status).
    const reconDb = path.join(work, "a2-reconciliation.sqlite");
    const a2 = new PlanFiClient({ binary, db: reconDb });
    await a2.call("save-household-entity", {
      effectiveAt: "2026-05-01",
      payload: { id: "alex", kind: "person", displayName: "Alex Rivera" },
    });
    await a2.call("set-opening-cash", { date: "2026-05-01", amount: usd("15000.00") });
    await a2.call("reconcile-month", { month: "2026-06", actual: usd("15000.00") });
    const reconCsvMapping = {
      dateColumn: "Date",
      dateFormat: "YYYY-MM-DD",
      payeeColumn: "Merchant",
      amountColumn: "Amount",
      referenceColumn: "Reference",
      currency: "USD",
    };
    await a2.call("import-bank-statement", {
      bankId: "110",
      accountId: "0001",
      destination: "checking",
      csvMapping: reconCsvMapping,
      statement: "Date,Merchant,Amount,Reference\r\n2026-06-05,Internal Savings Transfer,-300.00,chk-ts-1\r\n",
    });
    await a2.call("import-bank-statement", {
      bankId: "110",
      accountId: "0002",
      destination: "savings",
      csvMapping: reconCsvMapping,
      statement: "Date,Merchant,Amount,Reference\r\n2026-06-06,Internal Checking Transfer,300.00,sav-ts-1\r\n",
    });

    const completeness = await a2.call<
      Record<string, unknown>,
      { asOf: string; status: string; domains: Array<{ domain: string }> }
    >("assess-financial-completeness", {
      period: { from: "2026-06-01", through: "2026-06-30" },
      asOf: "2026-07-02",
    });
    assert.equal(completeness.asOf, "2026-07-02");
    assert.equal(completeness.domains.length, 8);

    const reconPreview = await a2.call<
      Record<string, unknown>,
      { dryRun: boolean; applied: boolean; bankTransfersPaired: unknown[]; exceptionsOpened: number }
    >("preview-household-reconciliation", {
      period: { from: "2026-06-01", through: "2026-06-30" },
      asOf: "2026-07-02",
      actorEntityId: "alex",
    });
    assert.equal(reconPreview.dryRun, true);
    assert.equal(reconPreview.applied, false);
    assert.equal(reconPreview.bankTransfersPaired.length, 1);

    const reconApply = await a2.call<
      Record<string, unknown>,
      { dryRun: boolean; applied: boolean; bankTransfersPaired: unknown[]; exceptionsOpened: number }
    >("reconcile-household", {
      period: { from: "2026-06-01", through: "2026-06-30" },
      asOf: "2026-07-02",
      actorEntityId: "alex",
    });
    assert.equal(reconApply.dryRun, false);
    assert.equal(reconApply.applied, true);
    assert.equal(reconApply.bankTransfersPaired.length, 1);

    const reconRepeat = await a2.call<
      Record<string, unknown>,
      { bankTransfersPaired: unknown[]; exceptionsOpened: number; exceptionsUpdated: number }
    >("reconcile-household", {
      period: { from: "2026-06-01", through: "2026-06-30" },
      asOf: "2026-07-02",
      actorEntityId: "alex",
    });
    assert.equal(reconRepeat.bankTransfersPaired.length, 0);
    assert.equal(reconRepeat.exceptionsOpened, 0);
    assert.equal(reconRepeat.exceptionsUpdated, 0);

    const sevenGateStatus = await a2.call<
      Record<string, unknown>,
      { gates: Array<{ code: string }>; completenessSummary?: { status: string } }
    >("monthly-close-status", {
      month: "2026-06",
      asOf: "2026-07-02",
      includeCompleteness: true,
    });
    assert.equal(sevenGateStatus.gates.length, 7);
    assert.equal(sevenGateStatus.gates[6].code, "financial_completeness");
    assert(typeof sevenGateStatus.completenessSummary?.status === "string");

    // A1 Sources domain end-to-end integration (7 ops + TS codegen + ingest/coverage/archive lifecycle).
    const sourcesDb = path.join(work, "a1-sources.sqlite");
    const a1 = new PlanFiClient({ binary, db: sourcesDb });
    const sourcesCatalog = await a1.catalog({ domain: "sources" });
    assert.deepEqual(
      sourcesCatalog.map((op) => [op.name, op.householdAccess]),
      [
        ["archive-data-source", "write"],
        ["assess-source-coverage", "read"],
        ["get-data-source", "read"],
        ["ingest-normalized-batch", "action-dependent"],
        ["list-data-sources", "read"],
        ["record-sync-coverage", "write"],
        ["save-data-source", "write"],
      ],
    );
    const sourcesDts = execFileSync(binary, ["ops", "typescript", "-domain", "sources"], {
      encoding: "utf8",
    });
    for (const op of sourcesCatalog) {
      assert(sourcesDts.includes(`"${op.name}"`), `TypeScript sources declarations missing ${op.name}`);
    }

    const savedSource = await a1.call<Record<string, unknown>, { revision: string; status: string; payload: { id: string } }>(
      "save-data-source",
      {
        effectiveAt: "2026-06-01",
        payload: {
          id: "synth-checking-feed",
          name: "Synthetic Checking Feed",
          kind: "aggregator",
          providerLabel: "synthetic-aggregator",
          supportedDomains: ["balances", "transactions"],
          valuationPolicy: "observed",
          defaultMaxStaleDays: 7,
          bindings: [
            {
              targetRef: "bank:sources-checking",
              externalAccountId: "ext-checking-001",
              bankAccountKind: "deposit",
              bankId: "synth-bank",
              supportedDomains: ["balances", "transactions"],
              domainAuthority: { balances: 10, transactions: 10 },
            },
          ],
        },
      },
    );
    assert.equal(savedSource.revision, "1");
    assert.equal(savedSource.status, "active");
    assert.equal(savedSource.payload.id, "synth-checking-feed");

    const fetchedSource = await a1.call<Record<string, unknown>, { revision: string; payload: { id: string } }>(
      "get-data-source",
      { id: "synth-checking-feed", asOf: "2026-06-15" },
    );
    assert.equal(fetchedSource.revision, "1");
    assert.equal(fetchedSource.payload.id, "synth-checking-feed");

    const listedSources = await a1.call<Record<string, unknown>, Array<{ payload: { id: string } }>>(
      "list-data-sources",
      { targetRef: "bank:sources-checking", domain: "transactions", kind: "aggregator", includeArchived: false },
    );
    assert.deepEqual(
      listedSources.map((s) => s.payload.id),
      ["synth-checking-feed"],
    );

    const covRec = await a1.call<Record<string, unknown>, { revision: string; payload: { status: string } }>(
      "record-sync-coverage",
      {
        sourceId: "synth-checking-feed",
        domain: "transactions",
        targetRef: "bank:sources-checking",
        status: "complete",
        coveredFrom: "2026-06-01",
        coveredThrough: "2026-06-15",
        lastSyncedAt: "2026-06-15T12:00:00Z",
        newRecordCount: 1,
        unchangedRecordCount: 0,
        effectiveAt: "2026-06-15",
      },
    );
    assert.equal(covRec.revision, "1");
    assert.equal(covRec.payload.status, "complete");

    const batchBody = {
      sourceId: "synth-checking-feed",
      conflictPolicy: "fail_closed",
      importedAt: "2026-06-15T12:05:00Z",
      effectiveAt: "2026-06-15",
      bankTransactions: [
        {
          externalRecordId: "tx-posted-101",
          targetRef: "bank:sources-checking",
          status: "posted",
          effectiveDate: "2026-06-14",
          amount: usd("-42.15"),
          payee: "Corner Market",
          memo: "Weekly groceries",
          observedAt: "2026-06-15T12:00:00Z",
        },
      ],
      bankBalances: [
        {
          externalRecordId: "bal-2026-06-15",
          targetRef: "bank:sources-checking",
          effectiveDate: "2026-06-15",
          balance: usd("4957.85"),
          observedAt: "2026-06-15T12:00:00Z",
        },
      ],
      coverageUpdate: {
        sourceId: "synth-checking-feed",
        domain: "balances",
        targetRef: "bank:sources-checking",
        status: "complete",
        coveredFrom: "2026-06-01",
        coveredThrough: "2026-06-15",
        lastSyncedAt: "2026-06-15T12:05:00Z",
        newRecordCount: 1,
      },
    };
    const dryRunIngest = await a1.call<
      Record<string, unknown>,
      { dryRun: boolean; applied: boolean; ready: boolean; totalItems: number; appliedCount: number; conflictCount: number }
    >("ingest-normalized-batch", { ...batchBody, dryRun: true });
    assert.equal(dryRunIngest.dryRun, true);
    assert.equal(dryRunIngest.applied, false);
    assert.equal(dryRunIngest.ready, true);
    assert.equal(dryRunIngest.totalItems, 2);
    assert.equal(dryRunIngest.appliedCount, 0);
    assert.equal(dryRunIngest.conflictCount, 0);

    const liveIngest = await a1.call<
      Record<string, unknown>,
      { dryRun: boolean; applied: boolean; ready: boolean; totalItems: number; appliedCount: number; conflictCount: number }
    >("ingest-normalized-batch", { ...batchBody, dryRun: false });
    assert.equal(liveIngest.dryRun, false);
    assert.equal(liveIngest.applied, true);
    assert.equal(liveIngest.ready, true);
    assert.equal(liveIngest.totalItems, 2);
    assert.equal(liveIngest.appliedCount, 2);
    assert.equal(liveIngest.conflictCount, 0);

    const coverageAssessment = await a1.call<
      Record<string, unknown>,
      { ready: boolean; sources: unknown[]; targets: unknown[] }
    >("assess-source-coverage", {
      asOf: "2026-06-15",
      evaluatedAt: "2026-06-15T18:00:00Z",
      windowFrom: "2026-06-01",
      windowThrough: "2026-06-15",
      sourceIds: ["synth-checking-feed"],
      targetRefs: ["bank:sources-checking"],
      domains: ["balances", "transactions"],
      includeUnboundTargets: true,
    });
    assert.equal(coverageAssessment.ready, true);
    assert.equal(coverageAssessment.sources.length, 2);
    assert.equal(coverageAssessment.targets.length, 2);

    const archivedSource = await a1.call<Record<string, unknown>, { revision: string; status: string }>(
      "archive-data-source",
      { id: "synth-checking-feed", effectiveAt: "2026-06-30", expectedRevision: "1" },
    );
    assert.equal(archivedSource.revision, "2");
    assert.equal(archivedSource.status, "tombstoned");
    await expectPlanFiError(() => a1.call("get-data-source", { id: "synth-checking-feed" }), "not_found");

    // C8 Packets domain end-to-end integration (household-graph, export-packet, scoped audit-log + TS codegen).
    const packetsDb = path.join(work, "c8_packets.sqlite");
    const c8 = new PlanFiClient({ binary, db: packetsDb });
    const packetsCatalog = await c8.catalog({ domain: "packets" });
    assert.deepEqual(
      packetsCatalog.map((op) => [op.name, op.householdAccess]),
      [
        ["export-packet", "read"],
        ["household-graph", "read"],
      ],
    );
    const packetsDts = execFileSync(binary, ["ops", "typescript", "-domain", "packets"], {
      encoding: "utf8",
    });
    for (const op of packetsCatalog) {
      assert(packetsDts.includes(`"${op.name}"`), `TypeScript packets declarations missing ${op.name}`);
    }
    assert(packetsDts.includes("export type ViewScope ="), "TypeScript packets declarations missing shared ViewScope");
    assert(
      packetsDts.includes("export type ScopeProjectionMeta ="),
      "TypeScript packets declarations missing shared ScopeProjectionMeta",
    );
    assert(
      packetsDts.includes("export type VisibilityPolicy ="),
      "TypeScript packets declarations missing shared VisibilityPolicy",
    );
    assert(
      packetsDts.includes("export type VisibilityEffectiveRange ="),
      "TypeScript packets declarations missing shared VisibilityEffectiveRange",
    );

    await c8.call("save-household-entity", {
      effectiveAt: "2026-05-01",
      payload: { id: "sdk-alex", kind: "person", displayName: "Alex Rivera" },
    });
    const graphRes = await c8.call<
      Record<string, unknown>,
      { schemaVersion: number; scopeMeta: { viewScope: string }; nodes: unknown[] }
    >("household-graph", { asOf: "2026-06-15", viewScope: "cpa" });
    assert.equal(graphRes.schemaVersion, 1);
    assert.equal(graphRes.scopeMeta.viewScope, "cpa");
    assert.ok(graphRes.nodes.length >= 1);

    const htmlPkt = await c8.call<
      Record<string, unknown>,
      { kind: string; format: string; html?: string; packetDigest: string }
    >("export-packet", { kind: "spouse", asOf: "2026-06-15", format: "html" });
    assert.equal(htmlPkt.kind, "spouse");
    assert.equal(htmlPkt.format, "html");
    assert.ok(typeof htmlPkt.html === "string" && htmlPkt.html.includes("Content-Security-Policy"));
    assert.equal(htmlPkt.packetDigest.length, 64);

    const scopedAudit = await c8.call<Record<string, unknown>, { entries: unknown[] }>("audit-log", {
      viewScope: "cpa",
      limit: 50,
    });
    assert.ok(Array.isArray(scopedAudit.entries));
    await expectPlanFiError(
      () => c8.call("export-packet", { kind: "spouse", asOf: "2026-06-15", format: "svg" }),
      "invalid_input",
      "/format",
    );

    // C10 Goals & BaselinePlan domain end-to-end integration (15 ops + TS codegen).
    const goalsDb = path.join(work, "c10_goals.sqlite");
    const c10 = new PlanFiClient({ binary, db: goalsDb });
    const goalsCatalog = await c10.catalog({ domain: "goals" });
    assert.deepEqual(
      goalsCatalog.map((op) => [op.name, op.householdAccess]),
      [
        ["archive-baseline-plan", "write"],
        ["archive-household-goal", "write"],
        ["archive-life-event", "write"],
        ["compose-life-events", "read"],
        ["evaluate-baseline-plan", "read"],
        ["evaluate-goal-feasibility", "read"],
        ["get-baseline-plan", "read"],
        ["get-household-goal", "read"],
        ["get-life-event", "read"],
        ["list-baseline-plan-revisions", "read"],
        ["list-household-goals", "read"],
        ["list-life-events", "read"],
        ["save-baseline-plan", "write"],
        ["save-household-goal", "write"],
        ["save-life-event", "write"],
      ],
    );
    const goalsDts = execFileSync(binary, ["ops", "typescript", "-domain", "goals"], {
      encoding: "utf8",
    });
    for (const op of goalsCatalog) {
      assert(goalsDts.includes(`"${op.name}"`), `TypeScript goals declarations missing ${op.name}`);
    }
    assert(goalsDts.includes("export type Plan = "), "TypeScript goals declarations missing Plan");

    await c10.call("save-household-entity", {
      effectiveAt: "2026-06-01",
      payload: { id: "alex", kind: "person", displayName: "Alex Rivera" },
    });
    const savedGoal = await c10.call<Record<string, unknown>, { revision: string; status: string }>(
      "save-household-goal",
      {
        effectiveAt: "2026-06-01",
        payload: {
          id: "goal-sdk-2034",
          name: "SDK Tuition Fund",
          category: "education",
          status: "active",
          priority: "important",
          cadence: "one_time",
          targetAmount: { status: "known", value: usd("75000.00") },
          targetDate: "2034-09-01",
          flexibility: { amountFlexibility: "flexible", timingFlexibility: "fixed" },
          fundingSources: [
            {
              sourceKind: "dedicated_cash_override",
              sourceRef: "sdk-529",
              allocationBps: 10000,
              plannedMonthlyContribution: usd("400.00"),
              expectedAnnualReturnBps: 600,
              overrideBalance: usd("25000.00"),
            },
          ],
        },
      },
    );
    assert.equal(savedGoal.revision, "1");
    assert.equal(savedGoal.status, "active");

    const savedPlan = await c10.call<Record<string, unknown>, { revision: string; status: string }>(
      "save-baseline-plan",
      {
        effectiveAt: "2026-06-01",
        payload: {
          id: "default",
          name: "SDK Baseline Plan",
          status: "active",
          bindings: {
            budgetCashMode: "none",
            bindAllActiveGoals: true,
            incomeSource: "assumption_only",
            expenseSource: "assumption_only",
          },
          assumptions: {
            assumptionsReviewedAt: "2026-06-01",
            horizonMonths: 120,
            inflationBps: 250,
            expectedReturnsBps: { cashBps: 400, education529Bps: 600 },
            assumedMonthlyIncome: usd("11000.00"),
            assumedMonthlyExpenses: usd("7500.00"),
            assumedMonthlyDebtService: usd("1000.00"),
          },
        },
      },
    );
    assert.equal(savedPlan.revision, "1");
    assert.equal(savedPlan.status, "active");

    const planRevs = await c10.call<Record<string, unknown>, unknown[]>("list-baseline-plan-revisions", {
      planId: "default",
    });
    assert.equal(planRevs.length, 1);

    const evalPlan = await c10.call<
      Record<string, unknown>,
      { completeness: string; assumptionsStale: boolean; receipt: { receiptVersion: number } }
    >("evaluate-baseline-plan", { planId: "default", asOf: "2026-06-15" });
    assert.equal(evalPlan.completeness, "complete");
    assert.equal(evalPlan.assumptionsStale, false);
    assert.equal(evalPlan.receipt.receiptVersion, 1);

    const feasRes = await c10.call<
      Record<string, unknown>,
      { planId: string; goals: Array<{ goalId: string; status: string }> }
    >("evaluate-goal-feasibility", { planId: "default", asOf: "2026-06-15" });
    assert.equal(feasRes.planId, "default");
    assert.equal(feasRes.goals.length, 1);
    assert.equal(feasRes.goals[0].goalId, "goal-sdk-2034");

    const archivedPlan = await c10.call<Record<string, unknown>, { revision: string; status: string }>(
      "archive-baseline-plan",
      { id: "default", effectiveAt: "2026-06-30", expectedRevision: "1" },
    );
    assert.equal(archivedPlan.revision, "2");
    assert.equal(archivedPlan.status, "tombstoned");
    await expectPlanFiError(() => c10.call("get-baseline-plan", { planId: "default" }), "not_found");

    // Tax domain end-to-end integration (9 ops + TS codegen + additive downstream fields).
    const taxDb = path.join(work, "tax_domain.sqlite");
    const taxClient = new PlanFiClient({ binary, db: taxDb });
    const taxCatalog = await taxClient.catalog({ domain: "tax" });
    assert.deepEqual(
      taxCatalog.map((op) => [op.name, op.householdAccess]),
      [
        ["archive-private-business-k1", "write"],
        ["archive-tax-year-position", "write"],
        ["get-private-business-k1", "read"],
        ["get-tax-year-position", "read"],
        ["list-private-business-k1s", "read"],
        ["list-tax-year-positions", "read"],
        ["project-tax-year-position", "read"],
        ["save-private-business-k1", "write"],
        ["save-tax-year-position", "write"],
      ],
    );
    const taxDts = execFileSync(binary, ["ops", "typescript", "-domain", "tax"], {
      encoding: "utf8",
    });
    for (const op of taxCatalog) {
      assert(taxDts.includes(`"${op.name}"`), `TypeScript tax declarations missing ${op.name}`);
    }

    await taxClient.call("save-household-entity", {
      effectiveAt: "2026-01-01",
      payload: { id: "alex", kind: "person", displayName: "Alex Rivera" },
    });
    await taxClient.call("save-other-asset", {
      effectiveAt: "2025-01-01",
      payload: {
        id: "cedar-lp",
        kind: "private_business",
        name: "Cedar Ventures LP",
        valuationUsd: usd("146200.75"),
        valuedAsOf: "2026-06-15",
      },
    });
    await taxClient.call("save-document-ref", {
      effectiveAt: "2026-06-15",
      payload: {
        id: "doc-k1-2026",
        kind: "k1",
        title: "Cedar LP 2026 K-1",
        uri: "file:///demo/sdk-cedar-k1-2026.pdf",
        sha256: "a".repeat(64),
        effectiveDate: "2026-06-15",
        taxYear: 2026,
        linkedRefs: ["other:cedar-lp"],
      },
    });
    const savedTaxPos = await taxClient.call<Record<string, unknown>, { revision: string; status: string }>(
      "save-tax-year-position",
      {
        effectiveAt: "2026-06-15",
        actorEntityId: "alex",
        payload: {
          taxYear: 2026,
          filingStatus: "married_joint",
          priorYearSafeHarbor: {
            returnFiled: true,
            totalTax: usd("40000.00"),
            agi: usd("150000.01"),
          },
          carryforwards: {
            shortTermCapitalLoss: usd("0.00"),
            longTermCapitalLoss: usd("1000.00"),
          },
          estimatedTaxPayments: [
            { id: "q1", jurisdiction: "federal", quarter: 1, paymentDate: "2026-04-15", amount: usd("4000.00") },
            { id: "q2", jurisdiction: "federal", quarter: 2, paymentDate: "2026-06-15", amount: usd("4000.00") },
          ],
          withholdingSnapshots: [
            {
              id: "w2-alex",
              source: "w2",
              jurisdiction: "federal",
              asOf: "2026-06-15",
              taxWithheld: usd("24000.00"),
            },
          ],
          estimatedCurrentYearFederalTax: usd("52000.00"),
          documentRefIds: ["doc-k1-2026"],
        },
      },
    );
    assert.equal(savedTaxPos.revision, "1");
    assert.equal(savedTaxPos.status, "active");

    const gotTaxPos = await taxClient.call<Record<string, unknown>, { payload: { taxYear: number } }>(
      "get-tax-year-position",
      { taxYear: 2026 },
    );
    assert.equal(gotTaxPos.payload.taxYear, 2026);
    const listedTaxPos = await taxClient.call<Record<string, unknown>, unknown[]>("list-tax-year-positions", {
      fromTaxYear: 2026,
      throughTaxYear: 2026,
    });
    assert.equal(listedTaxPos.length, 1);

    const savedK1 = await taxClient.call<Record<string, unknown>, { revision: string; status: string }>(
      "save-private-business-k1",
      {
        effectiveAt: "2026-06-15",
        actorEntityId: "alex",
        payload: {
          id: "k1-cedar-2026",
          assetId: "cedar-lp",
          taxYear: 2026,
          entityForm: "partnership_1065",
          status: "final",
          activityType: "non_passive",
          items: {
            ordinaryBusinessIncome: usd("48250.50"),
            netLongTermCapitalGain: usd("12000.00"),
            distributions: usd("35000.00"),
            federalTaxWithheld: usd("1500.00"),
          },
          capitalAccount: {
            method: "tax_basis",
            beginningCapital: usd("125000.00"),
            contributions: usd("0.00"),
            currentYearNetIncomeLoss: usd("60250.50"),
            distributions: usd("35000.00"),
            endingCapital: usd("150250.50"),
          },
          documentRefIds: ["doc-k1-2026"],
        },
      },
    );
    assert.equal(savedK1.revision, "1");
    assert.equal(savedK1.status, "active");
    const gotK1 = await taxClient.call<Record<string, unknown>, { payload: { id: string } }>(
      "get-private-business-k1",
      { id: "k1-cedar-2026" },
    );
    assert.equal(gotK1.payload.id, "k1-cedar-2026");
    const listedK1s = await taxClient.call<Record<string, unknown>, unknown[]>("list-private-business-k1s", {
      taxYear: 2026,
      assetId: "cedar-lp",
    });
    assert.equal(listedK1s.length, 1);

    const taxProj = await taxClient.call<
      Record<string, unknown>,
      {
        completeness: string;
        positionFound: boolean;
        documents: Array<{ id: string }>;
        payments: { federalEstimatedTotal: { amount: string } };
      }
    >("project-tax-year-position", { taxYear: 2026, asOf: "2026-07-01" });
    assert.equal(taxProj.completeness, "complete");
    assert.equal(taxProj.positionFound, true);
    assert.equal(taxProj.payments.federalEstimatedTotal.amount, "8000.00");
    assert.equal(taxProj.documents.length, 1);
    const taxProjJson = JSON.stringify(taxProj);
    assert(!taxProjJson.includes("file:///") && !taxProjJson.includes('"uri"'), "project-tax-year-position must be URI-free");

    // Verify additive downstream contracts on check-paycheck-pace, evaluate-tax-loss-harvesting,
    // household-deadlines, and household-opportunity-brief.
    const paceHydrated = await taxClient.call<
      Record<string, unknown>,
      { taxYearPositionApplied?: { taxYear: number; hydratedFields: string[] } }
    >("check-paycheck-pace", {
      taxYear: 2026,
      filingStatus: "married_joint",
      asOf: "2026-07-01",
      useTaxYearPosition: true,
      earners: [
        {
          id: "alex",
          age: 40,
          ytdGross: usd("100000.00"),
          grossPerPaycheck: usd("7692.31"),
          ytdFederalWithholding: usd("18000.00"),
          currentFederalWithholdingPerPaycheck: usd("1384.62"),
          remainingPayPeriods: 13,
        },
      ],
    });
    assert.equal(paceHydrated.taxYearPositionApplied?.taxYear, 2026);
    assert(paceHydrated.taxYearPositionApplied?.hydratedFields.includes("estimatedTaxPaymentsMade"));

    await taxClient.call("save-investment-account", {
      account: {
        id: "taxable-brok",
        name: "Joint Brokerage",
        owners: ["Alex Rivera"],
        institution: "Vanguard",
        kind: "brokerage",
        asOf: "2026-07-01",
        balance: { status: "known", value: usd("15000.00") },
        holdings: [
          {
            name: "VTI",
            symbol: "VTI",
            assetClass: "us_equity",
            value: usd("15000.00"),
            costBasis: usd("20000.00"),
            lot: { id: "lot-vti-1", acquired: "2024-01-10", shares: 100 },
          },
        ],
      },
    });
    await taxClient.call("save-quotes", {
      items: [
        {
          symbol: "VTI",
          price: { currency: "USD", amount: "150.00" },
          asOf: "2026-07-01T21:00:00Z",
          source: "synthetic",
        },
      ],
    });

    const tlhHydrated = await taxClient.call<
      Record<string, unknown>,
      { taxYearPositionApplied?: { taxYear: number; hydratedFields: string[] } }
    >("evaluate-tax-loss-harvesting", {
      taxYear: 2026,
      filingStatus: "married_joint",
      ordinaryIncome: usd("200000.00"),
      asOf: "2026-07-01",
      useTaxYearPosition: true,
    });
    assert.equal(tlhHydrated.taxYearPositionApplied?.taxYear, 2026);
    assert(tlhHydrated.taxYearPositionApplied?.hydratedFields.includes("priorLongTermLossCarryforward"));

    const taxDeadlines = await taxClient.call<
      Record<string, unknown>,
      { deadlines: Array<{ category: string; paymentStatus?: string }> }
    >("household-deadlines", {
      from: "2026-01-01",
      through: "2026-12-31",
      asOf: "2026-07-01",
      categories: ["estimated_tax"],
    });
    assert(taxDeadlines.deadlines.some((it) => it.category === "estimated_tax" && typeof it.paymentStatus === "string"));

    const taxBrief = await taxClient.call<
      Record<string, unknown>,
      { sections: Array<{ section: string; status: string }> }
    >("household-opportunity-brief", { asOf: "2026-07-01" });
    assert(taxBrief.sections.some((s) => s.section === "tax_year_position"));

    const archK1 = await taxClient.call<Record<string, unknown>, { revision: string; status: string }>(
      "archive-private-business-k1",
      { id: "k1-cedar-2026", effectiveAt: "2026-12-31", expectedRevision: "1" },
    );
    assert.equal(archK1.revision, "2");
    assert.equal(archK1.status, "tombstoned");
    const archTaxPos = await taxClient.call<Record<string, unknown>, { revision: string; status: string }>(
      "archive-tax-year-position",
      { taxYear: 2026, effectiveAt: "2026-12-31", expectedRevision: "1" },
    );
    assert.equal(archTaxPos.revision, "2");
    assert.equal(archTaxPos.status, "tombstoned");
    await expectPlanFiError(() => taxClient.call("get-tax-year-position", { taxYear: 2026 }), "not_found");

    // C11 Evidence domain end-to-end integration (11 ops + TS codegen + exact-cent + URI-free discovery).
    const evDb = path.join(work, "c11_evidence.sqlite");
    const evClient = new PlanFiClient({ binary, db: evDb });
    const evCatalog = await evClient.catalog({ domain: "evidence" });
    assert.deepEqual(
      evCatalog.map((op) => [op.name, op.householdAccess]),
      [
        ["archive-evidence-ref", "write"],
        ["assess-evidence-conflicts", "read"],
        ["discover-missing-evidence", "read"],
        ["get-evidence-ref", "read"],
        ["get-extraction-intake", "read"],
        ["intake-document-extraction", "write"],
        ["list-evidence-refs", "read"],
        ["list-extraction-intakes", "read"],
        ["resolve-evidence-conflict", "write"],
        ["save-evidence-ref", "write"],
        ["verify-evidence-ref", "write"],
      ],
    );
    const evDts = execFileSync(binary, ["ops", "typescript", "-domain", "evidence"], {
      encoding: "utf8",
    });
    for (const op of evCatalog) {
      assert(evDts.includes(`"${op.name}"`), `TypeScript evidence declarations missing ${op.name}`);
    }

    await evClient.call("save-household-entity", {
      effectiveAt: "2026-01-01",
      payload: { id: "alex", kind: "person", displayName: "Alex Rivera" },
    });
    await evClient.call("save-household-entity", {
      effectiveAt: "2026-01-01",
      payload: { id: "sam", kind: "person", displayName: "Sam Rivera" },
    });
    await evClient.call("save-insurance-policy", {
      effectiveAt: "2026-06-01",
      payload: {
        id: "term-20y",
        kind: "term_life",
        carrier: "Example Mutual",
        policyNumber: "TL-2026-0099",
        employerSponsored: false,
        insuredEntityId: "alex",
        ownerEntityId: "alex",
        coverageAmount: usd("1500000.00"),
        deductible: usd("500.00"),
        annualPremium: usd("1420.50"),
        renewalDate: "2026-06-01",
        termEndDate: "2046-06-01",
        beneficiaries: { primary: [{ entityId: "sam", bps: 10000 }] },
      },
    });
    await evClient.call("save-document-ref", {
      effectiveAt: "2026-06-15",
      payload: {
        id: "doc-policy-dec-2026",
        kind: "policy_dec",
        title: "Policy Declarations 2026",
        uri: "file:///demo/sdk-evidence-canary.pdf",
        sha256: "a".repeat(64),
        effectiveDate: "2026-06-15",
        linkedRefs: ["policy:term-20y"],
      },
    });

    const savedEv = await evClient.call<
      Record<string, unknown>,
      { revision: string; status: string; payload: { canonicalValue: string; documentSha256: string } }
    >("save-evidence-ref", {
      effectiveAt: "2026-06-15",
      actorEntityId: "alex",
      payload: {
        id: "ev-cov-sdk",
        targetRef: "policy:term-20y",
        fieldPath: "/coverageUsd",
        value: { kind: "usd", usd: usd("1500000.00") },
        documentRefId: "doc-policy-dec-2026",
        locator: { pageStart: 1, section: "Declarations" },
        effectiveDate: "2026-06-15",
        observedAt: "2026-06-15T12:00:00Z",
        extractionMethod: "ocr_extraction",
        qualityState: "unverified_extraction",
        verificationStatus: "unverified",
      },
    });
    assert.equal(savedEv.revision, "1");
    assert.equal(savedEv.payload.canonicalValue, "usd:150000000");

    const gotEv = await evClient.call<Record<string, unknown>, { payload: { id: string } }>("get-evidence-ref", {
      id: "ev-cov-sdk",
      asOf: "2026-06-15",
    });
    assert.equal(gotEv.payload.id, "ev-cov-sdk");
    const listedEvs = await evClient.call<Record<string, unknown>, unknown[]>("list-evidence-refs", {
      targetRef: "policy:term-20y",
    });
    assert.equal(listedEvs.length, 1);

    const verifiedEv = await evClient.call<
      Record<string, unknown>,
      { revision: string; payload: { verificationStatus: string; qualityState: string } }
    >("verify-evidence-ref", {
      id: "ev-cov-sdk",
      action: "verify",
      verifiedByEntityId: "alex",
      verifiedAt: "2026-06-16T09:00:00Z",
      effectiveAt: "2026-06-16",
      promoteQualityState: "authoritative_observed",
      expectedRevision: "1",
      actorEntityId: "alex",
    });
    assert.equal(verifiedEv.revision, "2");
    assert.equal(verifiedEv.payload.verificationStatus, "verified");
    assert.equal(verifiedEv.payload.qualityState, "authoritative_observed");

    const archEv = await evClient.call<Record<string, unknown>, { revision: string; status: string }>(
      "archive-evidence-ref",
      { id: "ev-cov-sdk", effectiveAt: "2026-06-30", expectedRevision: "2", actorEntityId: "alex" },
    );
    assert.equal(archEv.revision, "3");
    assert.equal(archEv.status, "tombstoned");

    const intakeRes = await evClient.call<
      Record<string, unknown>,
      { status: string; createdEvidenceCount: number; intake: { payload: { id: string } } }
    >("intake-document-extraction", {
      id: "intake-sdk-1",
      effectiveAt: "2026-06-15",
      documentRefId: "doc-policy-dec-2026",
      documentProfile: "insurance_policy",
      extractionMethod: "llm_extraction",
      extractionAgent: "local-v1",
      completeness: "partial",
      observedAt: "2026-06-15T12:30:00Z",
      facts: [
        {
          targetRef: "policy:term-20y",
          fieldPath: "/deductibleUsd",
          value: { kind: "usd", usd: usd("500.00") },
          effectiveDate: "2026-06-15",
          locator: { pageStart: 1, section: "Summary" },
        },
      ],
    });
    assert.equal(intakeRes.status, "created");
    assert.equal(intakeRes.createdEvidenceCount, 1);
    const gotIntake = await evClient.call<Record<string, unknown>, { payload: { id: string } }>(
      "get-extraction-intake",
      { id: "intake-sdk-1" },
    );
    assert.equal(gotIntake.payload.id, "intake-sdk-1");
    const listedIntakes = await evClient.call<Record<string, unknown>, unknown[]>("list-extraction-intakes", {
      documentRefId: "doc-policy-dec-2026",
    });
    assert.equal(listedIntakes.length, 1);

    await evClient.call("save-evidence-ref", {
      effectiveAt: "2026-06-15",
      payload: {
        id: "ev-prem-a",
        targetRef: "policy:term-20y",
        fieldPath: "/annualPremiumUsd",
        value: { kind: "usd", usd: usd("1420.50") },
        documentRefId: "doc-policy-dec-2026",
        locator: { pageStart: 1, section: "Premium" },
        effectiveDate: "2026-06-15",
        observedAt: "2026-06-15T12:00:00Z",
        extractionMethod: "ocr_extraction",
        qualityState: "unverified_extraction",
        verificationStatus: "unverified",
      },
    });
    await evClient.call("save-evidence-ref", {
      effectiveAt: "2026-06-15",
      payload: {
        id: "ev-prem-b",
        targetRef: "policy:term-20y",
        fieldPath: "/annualPremiumUsd",
        value: { kind: "usd", usd: usd("1766.17") },
        documentRefId: "doc-policy-dec-2026",
        locator: { pageStart: 2, section: "Billing" },
        effectiveDate: "2026-06-15",
        observedAt: "2026-06-15T12:05:00Z",
        extractionMethod: "llm_extraction",
        qualityState: "unverified_extraction",
        verificationStatus: "unverified",
      },
    });
    const assessedEv = await evClient.call<
      Record<string, unknown>,
      { summary: { conflictingFields: number }; fields: Array<{ fieldPath: string; disagreementDeltaUsd?: { amount: string } }> }
    >("assess-evidence-conflicts", { asOf: "2026-06-16", targetRefs: ["policy:term-20y"] });
    assert.equal(assessedEv.summary.conflictingFields, 1);
    const premField = assessedEv.fields.find((f) => f.fieldPath === "/annualPremiumUsd");
    assert.equal(premField?.disagreementDeltaUsd?.amount, "345.67");

    const resolvedEv = await evClient.call<
      Record<string, unknown>,
      { winningEvidence?: { payload: { id: string } }; updatedLosers: unknown[] }
    >("resolve-evidence-conflict", {
      targetRef: "policy:term-20y",
      fieldPath: "/annualPremiumUsd",
      effectiveDate: "2026-06-15",
      winningEvidenceId: "ev-prem-a",
      resolutionPolicy: "human_approval",
      resolvedByEntityId: "alex",
      resolvedAt: "2026-06-16T10:00:00Z",
      effectiveAt: "2026-06-16",
      promoteQualityState: "authoritative_observed",
      loserAction: "superseded",
      reason: "Verified against insurer invoice.",
      expectedRevisions: { "ev-prem-a": "1", "ev-prem-b": "1" },
    });
    assert.equal(resolvedEv.winningEvidence?.payload.id, "ev-prem-a");
    assert.equal(resolvedEv.updatedLosers.length, 1);

    const missingEv = await evClient.call<Record<string, unknown>, { asOf: string; items: unknown[] }>(
      "discover-missing-evidence",
      { asOf: "2026-06-16", scopes: ["insurance_risk"] },
    );
    assert.equal(missingEv.asOf, "2026-06-16");
    const missingEvJson = JSON.stringify(missingEv);
    assert(!missingEvJson.includes("file:///") && !missingEvJson.includes('"uri"'), "discover-missing-evidence must be URI-free");

    await expectPlanFiError(
      () => evClient.call("get-evidence-ref", { id: "ev-cov-sdk", unexpected: true }),
      "invalid_input",
    );

    // 14. A3 Standing Authorization, ClosePolicy, Immutable Restatement, Summary & Autonomous Cycle smoke parity (all 12 ops).
    {
    const a3Db = path.join(work, "a3-sdk.sqlite");
    const a3Client = new PlanFiClient({ binary, db: a3Db });
    await a3Client.call("save-household-entity", {
      effectiveAt: "2026-01-01",
      payload: { id: "alex", kind: "person", displayName: "Alex Rivera" },
    });
    const prohibitedActions = [
      "external_money_movement",
      "institution_beneficiary_change",
      "legal_arrangement_change",
      "mutate_beneficiaries",
      "mutate_close_policy",
      "mutate_estate_instrument",
      "mutate_household_entity",
      "mutate_household_mandate",
      "mutate_ownership_edge",
      "mutate_standing_authorization",
      "mutate_strategic_plan",
      "securities_trade_execution",
    ];
    const savedGrant = await a3Client.call<Record<string, unknown>, { revision: string; payload: { id: string } }>(
      "save-standing-authorization",
      {
        effectiveAt: "2026-04-01",
        payload: {
          id: "auth-a3-sdk",
          title: "A3 SDK Close & Restatement Grant",
          authorizedActors: ["agent:closer"],
          limits: {
            monthly_close: {},
            immaterial_restatement: { single: usd("50.00"), cumulative: usd("75.00") },
          },
          requiredEvidence: {},
          cumulativePeriod: "monthly",
          effectiveFrom: "2026-04-01",
          expiresAt: "2026-12-31",
          prohibitedActions,
          approvedBy: ["alex"],
        },
      },
    );
    assert.equal(savedGrant.revision, "1");
    assert.equal(savedGrant.payload.id, "auth-a3-sdk");

    const gotGrant = await a3Client.call<Record<string, unknown>, { revision: string; payload: { id: string } }>(
      "get-standing-authorization",
      { id: "auth-a3-sdk", asOf: "2026-06-05" },
    );
    assert.equal(gotGrant.revision, "1");
    assert.equal(gotGrant.payload.id, "auth-a3-sdk");

    const listedGrants = await a3Client.call<Record<string, unknown>, unknown[]>(
      "list-standing-authorizations",
      { actorId: "agent:closer", operationClass: "immaterial_restatement", asOf: "2026-06-05" },
    );
    assert.equal(listedGrants.length, 1);

    const evalOk = await a3Client.call<Record<string, unknown>, { decision: string; trustBoundaryNotice: string }>(
      "evaluate-authorization",
      {
        grantId: "auth-a3-sdk",
        actorId: "agent:closer",
        operationClass: "immaterial_restatement",
        asOf: "2026-06-05",
        impact: { status: "known", value: usd("-50.00") },
      },
    );
    assert.equal(evalOk.decision, "authorized");
    assert.ok(evalOk.trustBoundaryNotice.length > 0);

    const evalOver = await a3Client.call<Record<string, unknown>, { decision: string; reasonCodes: string[] }>(
      "evaluate-authorization",
      {
        grantId: "auth-a3-sdk",
        actorId: "agent:closer",
        operationClass: "immaterial_restatement",
        asOf: "2026-06-05",
        impact: { status: "known", value: usd("-50.01") },
      },
    );
    assert.equal(evalOver.decision, "requires_explicit_approval");
    assert(evalOver.reasonCodes.includes("exceeds_single_op_materiality"));

    const revokedGrant = await a3Client.call<Record<string, unknown>, { revision: string; payload: { revokedAt?: string } }>(
      "revoke-standing-authorization",
      {
        id: "auth-a3-sdk",
        expectedRevision: "1",
        revokedAt: "2026-06-06T12:00:00Z",
        revokedBy: "alex",
        revocationReason: "SDK smoke revocation",
        effectiveAt: "2026-06-06",
      },
    );
    assert.equal(revokedGrant.revision, "2");
    assert.equal(revokedGrant.payload.revokedAt, "2026-06-06T12:00:00Z");

    const evalRevoked = await a3Client.call<Record<string, unknown>, { decision: string; reasonCodes: string[] }>(
      "evaluate-authorization",
      {
        grantId: "auth-a3-sdk",
        actorId: "agent:closer",
        operationClass: "monthly_close",
        asOf: "2026-06-06",
      },
    );
    assert.equal(evalRevoked.decision, "denied");
    assert(evalRevoked.reasonCodes.includes("grant_revoked"));

    const savedPolicy = await a3Client.call<Record<string, unknown>, { revision: string; payload: { reportingTimezone: string } }>(
      "save-close-policy",
      {
        effectiveAt: "2026-04-01",
        payload: {
          reportingTimezone: "America/New_York",
          earliestEligibleDay: 2,
          targetCloseDay: 5,
          escalationDay: 10,
          requireFinancialCompleteness: false,
          allowAuthorizedExceptions: true,
          quoteMaxAgeDays: 7,
        },
      },
    );
    assert.equal(savedPolicy.revision, "1");
    assert.equal(savedPolicy.payload.reportingTimezone, "America/New_York");

    const gotPolicy = await a3Client.call<Record<string, unknown>, { revision: string; payload: { targetCloseDay: number } }>(
      "get-close-policy",
      { asOf: "2026-06-05" },
    );
    assert.equal(gotPolicy.revision, "1");
    assert.equal(gotPolicy.payload.targetCloseDay, 5);

    await a3Client.call("set-opening-cash", { date: "2026-04-01", amount: usd("60000.00") });
    const aprRec = await a3Client.call<Record<string, unknown>, { reconciliation: { revision: string } }>(
      "reconcile-month",
      { month: "2026-04", actual: usd("60000.00") },
    );
    await a3Client.call("close-month", { month: "2026-04", asOf: "2026-05-02" });
    await a3Client.call("reconcile-month", {
      month: "2026-04",
      actual: usd("59960.00"),
      revision: aprRec.reconciliation.revision,
    });

    const previewRest = await a3Client.call<
      Record<string, unknown>,
      { needsRestatement: boolean; canRestate: boolean; aggregateMaterialityImpact: Observation<USD> }
    >("preview-restatement", { month: "2026-04", asOf: "2026-06-03", cascadeSubsequent: true });
    assert.equal(previewRest.needsRestatement, true);
    assert.equal(previewRest.canRestate, true);
    assert(isKnown(previewRest.aggregateMaterialityImpact));
    assert.equal(previewRest.aggregateMaterialityImpact.value.amount, "40.00");

    const restated = await a3Client.call<Record<string, unknown>, { target: { revision: string } }>(
      "restate-month",
      {
        month: "2026-04",
        expectedRevision: "1",
        reason: "Late -$40.00 bank fee",
        approvedBy: ["alex"],
        cascadeSubsequent: true,
        asOf: "2026-06-03",
      },
    );
    assert.equal(restated.target.revision, "2");

    const summary = await a3Client.call<
      Record<string, unknown>,
      { closeStatus: string; closeRevision: string; closingNetWorth: Observation<USD>; resolvedReportingTimezone: string }
    >("monthly-close-summary", { month: "2026-04", asOfInstant: "2026-06-03T15:00:00Z", deadlineWindowDays: 30 });
    assert.equal(summary.closeStatus, "closed");
    assert.equal(summary.closeRevision, "2");
    assert.equal(summary.resolvedReportingTimezone, "America/New_York");
    assert(isKnown(summary.closingNetWorth));
    assert.equal(summary.closingNetWorth.value.amount, "59960.00");

    const cycleDry = await a3Client.call<
      Record<string, unknown>,
      { dryRun: boolean; writesPerformed: boolean; summary: { closeRevision: string } }
    >("run-autonomous-cycle", { month: "2026-04", dryRun: true, asOfInstant: "2026-06-03T15:00:00Z" });
    assert.equal(cycleDry.dryRun, true);
    assert.equal(cycleDry.writesPerformed, false);
    assert.equal(cycleDry.summary.closeRevision, "2");

    const archivedPolicy = await a3Client.call<Record<string, unknown>, { revision: string; status: string }>(
      "archive-close-policy",
      { effectiveAt: "2026-06-30", expectedRevision: "1" },
    );
    assert.equal(archivedPolicy.revision, "2");
    assert.equal(archivedPolicy.status, "tombstoned");
    }

    console.log("PASS TypeScript SDK end-to-end integration");
  } finally {
    rmSync(work, { recursive: true, force: true });
    assert.equal(existsSync(work), false, `temp dir leaked: ${work}`);
  }
}

await main();
