import { execFile } from "node:child_process";
import process from "node:process";
import { promisify } from "node:util";

const execFileAsync = promisify(execFile);

export interface USD {
  currency: "USD";
  amount: string;
}

export interface CurrencyAmount {
  currency: string;
  amount: string;
}

export interface UnitPrice {
  currency: "USD";
  amount: string;
}

export interface StatementQuote {
  baseCurrency: string;
  quoteCurrency: string;
  rate: string;
  date: string;
  source: string;
}

export type CurrencyValue =
  | { status: "unknown"; reason: string }
  | { status: "known"; value: CurrencyAmount; rates?: StatementQuote[] };

export type Observation<T> =
  | { status: "unknown" }
  | { status: "known"; value: T };

export type PlanFiErrorCode =
  | "invalid_input"
  | "revision_conflict"
  | "not_found"
  | "already_exists"
  | "incompatible_version"
  | "canceled"
  | "timeout"
  | "interactive_required"
  | "input_required"
  | "command_failed"
  | "invalid_response"
  | (string & {});

export interface PlanFiErrorPayload {
  code: PlanFiErrorCode;
  message: string;
  pointer?: string;
  path?: string;
  source?: string;
  line?: number;
  column?: number;
}

export interface PlanFiEnvelope<T> {
  apiVersion: number;
  ok: boolean;
  result?: T;
  error?: PlanFiErrorPayload;
}

export type OperationAccess = "none" | "read" | "write" | "action-dependent";

export interface OperationInfo {
  name: string;
  domain: string;
  description: string;
  householdAccess: OperationAccess;
  deprecatedFor?: string;
}

export interface CatalogFilter {
  domain?: string;
  access?: OperationAccess | (string & {});
  search?: string;
  excludeDeprecated?: boolean;
}

export class PlanFiError extends Error {
  readonly code: PlanFiErrorCode;
  readonly pointer?: string;
  readonly path?: string;
  readonly source?: string;
  readonly line?: number;
  readonly column?: number;
  readonly exitCode?: number;

  constructor(payload: PlanFiErrorPayload, exitCode?: number) {
    super(payload.message);
    this.name = "PlanFiError";
    this.code = payload.code;
    this.pointer = payload.pointer;
    this.path = payload.path;
    this.source = payload.source;
    this.line = payload.line;
    this.column = payload.column;
    this.exitCode = exitCode;
  }
}

export function usd(amount: string): USD {
  return { currency: "USD", amount };
}

export function currencyAmount(currency: string, amount: string): CurrencyAmount {
  return { currency, amount };
}

export function unitPrice(amount: string): UnitPrice {
  return { currency: "USD", amount };
}

export function isKnown(
  obs: CurrencyValue,
): obs is { status: "known"; value: CurrencyAmount; rates?: StatementQuote[] };
export function isKnown<T>(obs: Observation<T>): obs is { status: "known"; value: T };
export function isKnown(obs: { status: string }): boolean {
  return obs.status === "known";
}

export interface PlanFiClientOptions {
  binary?: string;
  db?: string;
  timeoutMs?: number;
}

export interface CallOptions {
  timeoutMs?: number;
  signal?: AbortSignal;
}

export interface SchemaOptions {
  compact?: boolean;
  example?: boolean;
  result?: boolean;
}

export interface OperationSpec {
  request: unknown;
  result: unknown;
}

export type OperationRegistry = Record<string, OperationSpec>;

type OperationCallArgs<TReq> = Record<string, never> extends TReq
  ? [body?: TReq, options?: CallOptions]
  : [body: TReq, options?: CallOptions];

/**
 * Thin, zero-dependency subprocess client for `planfi --json ops`.
 * Combine with `planfi ops typescript -all` (or `-domain DOMAIN`) and
 * `new PlanFiClient<OperationMap>()` for typed operation calls, or use
 * `planfi ops typescript <NAME>` for per-operation Request/Result types.
 */
export class PlanFiClient<
  TOps extends { [K in keyof TOps]: OperationSpec } = OperationRegistry,
> {
  readonly binary: string;
  readonly db?: string;
  readonly timeoutMs: number;

  constructor(options: PlanFiClientOptions = {}) {
    const envBinary = process.env.PLANFI_BIN?.trim();
    this.binary = options.binary ?? (envBinary ? envBinary : "planfi");
    this.db = options.db;
    this.timeoutMs = options.timeoutMs ?? 30_000;
  }

  async runRaw<TRes = unknown>(args: string[], body?: unknown, options?: CallOptions): Promise<TRes> {
    if (options?.signal?.aborted) {
      throw new PlanFiError({ code: "canceled", message: "planfi operation was canceled" }, 1);
    }

    const fullArgs = ["--json"];
    if (this.db) {
      fullArgs.push("--db", this.db);
    }
    fullArgs.push(...args);

    const timeoutMs = options?.timeoutMs ?? this.timeoutMs;
    let stdout = "";
    let exitCode = 0;
    try {
      const execOptions: {
        encoding: "utf8";
        timeout: number;
        killSignal: "SIGKILL";
        maxBuffer: number;
        signal?: AbortSignal;
      } = {
        encoding: "utf8",
        timeout: timeoutMs,
        killSignal: "SIGKILL",
        maxBuffer: 64 * 1024 * 1024,
      };
      if (options?.signal) {
        execOptions.signal = options.signal;
      }
      const child = execFileAsync(this.binary, fullArgs, execOptions);
      if (child.child.stdin) {
        child.child.stdin.on("error", () => {});
        if (body !== undefined) {
          child.child.stdin.write(JSON.stringify(body));
        }
        child.child.stdin.end();
      }
      const res = await child;
      stdout = res.stdout;
    } catch (err: unknown) {
      const e = err as {
        stdout?: string;
        code?: number | string | null;
        name?: string;
        killed?: boolean;
        signal?: string | null;
        message?: string;
      };
      if (options?.signal?.aborted || e.name === "AbortError" || e.code === "ABORT_ERR") {
        throw new PlanFiError(
          { code: "canceled", message: e.message ?? "planfi operation was canceled" },
          1,
        );
      }
      if (e.killed || e.code === "ETIMEDOUT") {
        throw new PlanFiError(
          { code: "timeout", message: e.message ?? `planfi operation timed out after ${timeoutMs}ms` },
          1,
        );
      }
      stdout = e.stdout ?? "";
      exitCode = typeof e.code === "number" ? e.code : 1;
      if (!stdout) {
        throw new PlanFiError(
          { code: "command_failed", message: e.message ?? "planfi command failed" },
          exitCode,
        );
      }
    }

    let envelope: PlanFiEnvelope<TRes>;
    try {
      envelope = JSON.parse(stdout) as PlanFiEnvelope<TRes>;
    } catch {
      throw new PlanFiError(
        { code: "invalid_response", message: `PlanFi returned non-JSON output: ${stdout.slice(0, 200)}` },
        exitCode || 1,
      );
    }
    if (envelope.apiVersion !== 1) {
      throw new PlanFiError(
        { code: "incompatible_version", message: `Unsupported PlanFi apiVersion: ${envelope.apiVersion}` },
        exitCode,
      );
    }
    if (!envelope.ok || exitCode !== 0) {
      throw new PlanFiError(
        envelope.error ?? { code: "command_failed", message: "planfi operation failed" },
        exitCode,
      );
    }
    return envelope.result as TRes;
  }

  private assertOpName(name: string): void {
    if (!name || name.startsWith("-")) {
      throw new PlanFiError({ code: "invalid_input", message: `Invalid operation name: ${name}` });
    }
  }

  async version(options?: CallOptions): Promise<string> {
    const res = await this.runRaw<{ version?: unknown }>(["version"], undefined, options);
    if (!res || typeof res.version !== "string") {
      throw new PlanFiError({ code: "invalid_response", message: "PlanFi returned an unexpected version payload" }, 1);
    }
    return res.version;
  }

  async hasOperation(name: string, options?: CallOptions): Promise<boolean> {
    if (!name || name.startsWith("-")) {
      return false;
    }
    const ops = await this.catalog(undefined, options);
    return ops.some((op) => op.name === name);
  }

  call<K extends keyof TOps & string>(
    op: K,
    ...args: OperationCallArgs<TOps[K]["request"]>
  ): Promise<TOps[K]["result"]>;
  call<TReq = unknown, TRes = unknown>(
    op: string extends keyof TOps ? string : never,
    body?: TReq,
    options?: CallOptions,
  ): Promise<TRes>;
  call(op: string, body?: unknown, options?: CallOptions): Promise<unknown> {
    this.assertOpName(op);
    return this.runRaw(["ops", op], body ?? {}, options);
  }

  catalog(filter?: CatalogFilter, options?: CallOptions): Promise<OperationInfo[]> {
    const args = ["ops", "catalog"];
    if (filter?.domain) args.push("-domain", filter.domain);
    if (filter?.access) args.push("-access", filter.access);
    if (filter?.search) args.push("-search", filter.search);
    if (filter?.excludeDeprecated) args.push("-exclude-deprecated");
    return this.runRaw<OperationInfo[]>(args, undefined, options);
  }

  schema(
    name: string,
    opts?: SchemaOptions,
    options?: CallOptions,
  ): Promise<Record<string, unknown>> {
    this.assertOpName(name);
    const args = ["ops", "schema"];
    if (opts?.result) args.push("-result");
    if (opts?.compact) args.push("-compact");
    if (opts?.example) args.push("-example");
    args.push(name);
    return this.runRaw<Record<string, unknown>>(args, undefined, options);
  }

  sample<K extends keyof TOps & string>(name: K, options?: CallOptions): Promise<TOps[K]["request"]>;
  sample<TReq = unknown>(
    name: string extends keyof TOps ? string : never,
    options?: CallOptions,
  ): Promise<TReq>;
  sample(name: string, options?: CallOptions): Promise<unknown> {
    this.assertOpName(name);
    return this.runRaw(["ops", "sample", name], undefined, options);
  }
}
