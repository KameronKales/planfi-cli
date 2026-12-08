import { execFile } from "node:child_process";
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

export type Observation<T> =
  | { status: "unknown" }
  | { status: "known"; value: T };

export interface PlanFiErrorPayload {
  code: string;
  message: string;
  pointer?: string;
  path?: string;
}

export interface PlanFiEnvelope<T> {
  apiVersion: number;
  ok: boolean;
  result?: T;
  error?: PlanFiErrorPayload;
}

export interface OperationInfo {
  name: string;
  domain: string;
  description: string;
  householdAccess: "none" | "read" | "write" | "action-dependent";
}

export class PlanFiError extends Error {
  readonly code: string;
  readonly pointer?: string;
  readonly path?: string;
  readonly exitCode?: number;

  constructor(payload: PlanFiErrorPayload, exitCode?: number) {
    super(payload.message);
    this.name = "PlanFiError";
    this.code = payload.code;
    this.pointer = payload.pointer;
    this.path = payload.path;
    this.exitCode = exitCode;
  }
}

export function usd(amount: string): USD {
  return { currency: "USD", amount };
}

export function isKnown<T>(obs: Observation<T>): obs is { status: "known"; value: T } {
  return obs.status === "known";
}

export interface PlanFiClientOptions {
  binary?: string;
  db?: string;
  timeoutMs?: number;
}

export interface OperationSpec {
  request: unknown;
  result: unknown;
}

export type OperationRegistry = Record<string, OperationSpec>;

type OperationCallArgs<TReq> = Record<string, never> extends TReq
  ? [body?: TReq]
  : [body: TReq];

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
    this.binary = options.binary ?? "planfi";
    this.db = options.db;
    this.timeoutMs = options.timeoutMs ?? 30_000;
  }

  async runRaw<TRes = unknown>(args: string[], body?: unknown): Promise<TRes> {
    const fullArgs = ["--json"];
    if (this.db) {
      fullArgs.push("--db", this.db);
    }
    fullArgs.push(...args);

    let stdout = "";
    let exitCode = 0;
    try {
      const child = execFileAsync(this.binary, fullArgs, {
        encoding: "utf8",
        timeout: this.timeoutMs,
        maxBuffer: 64 * 1024 * 1024,
      });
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
      const e = err as { stdout?: string; code?: number; message?: string };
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

  call<K extends keyof TOps & string>(
    op: K,
    ...args: OperationCallArgs<TOps[K]["request"]>
  ): Promise<TOps[K]["result"]>;
  call<TReq = unknown, TRes = unknown>(
    op: string extends keyof TOps ? string : never,
    body?: TReq,
  ): Promise<TRes>;
  call(op: string, body?: unknown): Promise<unknown> {
    this.assertOpName(op);
    return this.runRaw(["ops", op], body ?? {});
  }

  catalog(filter?: { domain?: string; search?: string }): Promise<OperationInfo[]> {
    const args = ["ops", "catalog"];
    if (filter?.domain) args.push("-domain", filter.domain);
    if (filter?.search) args.push("-search", filter.search);
    return this.runRaw<OperationInfo[]>(args);
  }

  schema(name: string, opts?: { compact?: boolean; example?: boolean }): Promise<Record<string, unknown>> {
    this.assertOpName(name);
    const args = ["ops", "schema"];
    if (opts?.compact) args.push("-compact");
    if (opts?.example) args.push("-example");
    args.push(name);
    return this.runRaw<Record<string, unknown>>(args);
  }

  sample<K extends keyof TOps & string>(name: K): Promise<TOps[K]["request"]>;
  sample<TReq = unknown>(
    name: string extends keyof TOps ? string : never,
  ): Promise<TReq>;
  sample(name: string): Promise<unknown> {
    this.assertOpName(name);
    return this.runRaw(["ops", "sample", name]);
  }
}
