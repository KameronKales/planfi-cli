# Run PlanFi from a terminal or an application

Go applications can call the engine directly with the public `planning` package. [Go example and operation contracts](operations.md)

Discover a request in the installed CLI and try it against a temporary household. Every operation includes a synthetic sample. For commands that use existing records, substitute IDs and current revisions from your own scratch household.

```sh
planfi --json ops catalog -domain quotes
planfi --json ops schema -compact -example save-quotes
book="$(mktemp -d)/household.sqlite"
planfi ops sample save-quotes | planfi --db "$book" --json ops save-quotes
```

## Check the installed CLI

Filter by domain with `planfi --json ops catalog -domain quotes`, by household access mode with `planfi --json ops catalog -access read` (`none`, `read`, `write`, `action-dependent`), or search names, descriptions and domains with `planfi ops catalog -search reconcile`. Add `-exclude-deprecated` to omit legacy aliases whose `deprecatedFor` field is set (for example `planfi --json ops catalog -access read -exclude-deprecated`). Combine any of these flags to narrow the result. The catalog is sorted by `domain`, then `name`. Domains are `bank`, `brokerage`, `budget`, `close`, `currency`, `documents`, `envelopes`, `evidence`, `forecast`, `goals`, `governance`, `loans`, `mandate`, `ownership`, `packets`, `quotes`, `risk`, `scenarios`, `sources`, `tax`.


Start with the executable your application will invoke. Use `./planfi` (or `.\planfi.exe` in PowerShell) if it is in the current directory. Run `planfi guide integration` for the guide bundled with that build. Older binaries include an earlier edition of the guide. To search embedded documentation offline by keyword (case-insensitively across topic, title, and body), run `planfi guide -search TEXT` or `planfi guide example -search TEXT`. For programmatic discovery, `planfi --json guide [-search TEXT]` (and `planfi --json guide example [-search TEXT]`) returns an `apiVersion: 1` index (`{"kind":"guide"|"example","guides":[{"topic":...,"title":...}]}`), and `planfi --json guide TOPIC` returns `{"kind":"guide"|"example","topic":...,"title":...,"markdown":...}` (or `error.code: "invalid_input"` for an unknown or invalid topic) without opening a household database.

```sh
planfi version
planfi --json ops catalog
```

Look up the operation by its exact `name` inside `result`. Its `householdAccess` tells your host whether it needs a store and can write. For example, `forecast` uses no store, `household-currency-report` reads one, and `set-reporting-currency` writes one. Legacy read-operation aliases also carry a machine-readable `deprecatedFor` field naming their canonical `list-*` or `get-*` replacement, while canonical operations omit `deprecatedFor`. `planfi help ops` is generated dynamically by domain from the same registry. The rc.25 archive and a later source build can print the same version while offering different operations. If a required name is absent, return an unsupported-feature result from your app or select a build whose catalog includes it. Pin the executable or source revision used by your integration.

For a listed operation, `planfi --json ops schema household-currency-report` returns `result.requestSchema` and `result.resultSchema`. Validate the payload inside the successful response’s `result`. For Go, call the public [planning package](operations.md) in process or import the pure-stdlib [Go wire SDK](../sdk/go/README.md) (`github.com/KameronKales/planfi-cli/sdk/go`). On builds with declaration generation, run `planfi ops typescript -all` ([TypeScript guide](operation-typescript.md)), `planfi ops python -all`, or `planfi ops go -all` ([Go guide](operation-go.md))—or pass `-domain DOMAIN` / `NAME`—to derive request and response types from that same binary, or use the packaged SDKs below.

On development builds, use `planfi --json ops schema -compact forecast` to inspect the operation and `planfi --json ops schema plan` to fetch the canonical Plan once. Search individual fields with `planfi invest fields -search stocks`. [Resolve compact schema references offline](operations.md#discover-the-application-operations)

Send and read CLI JSON as UTF-8 on every platform. A forecast receipt includes an integrity digest. Decoding its text with a local code page can change the receipt and cause replay to fail.

## Install the packaged Go, TypeScript, and Python SDKs offline

PlanFi ships three zero-dependency SDKs synchronized with `cmd/planfi/VERSION`:

- **[sdk/go](../sdk/go/README.md)** (`github.com/KameronKales/planfi-cli/sdk/go`, `package planfisdk`): pure Go standard-library wire client with `CLITransport` (local `planfi --json ops`), `HTTPTransport` (`planfi.http-ops/v1` with policy-free `ModifyRequest`), exact-cent `USD`/`Observation[T]`/`ShareQuantity` types, and generated typed methods for every registered operation. Go module-graph pruning keeps consumer `go.mod`/`go.sum` and `CGO_ENABLED=0` builds free of SQLite, PostgreSQL, and crypto dependencies. See [Go operation declarations](operation-go.md) (`planfi guide operation-go`) and the [HTTP Operations Gateway Contract (v1)](operations.md#http-operations-gateway-contract-v1).
- **[sdk/typescript](../sdk/typescript/README.md)** (`package.json`, `tsconfig.json`, `client.ts`): Node.js `>= 22`, ESM, zero dependencies.
- **[sdk/python](../sdk/python/README.md)** (`pyproject.toml`, `planfi_client.py`): Python 3.11+, PEP 621, zero runtime dependencies.

Install or reference them directly from a local checkout or extracted release archive without registry access:

```sh
# Go (pure stdlib, CGO_ENABLED=0; use a local replace for offline checkouts)
go get github.com/KameronKales/planfi-cli/sdk/go@latest

# TypeScript (Node.js >= 22, ESM, zero dependencies)
npm install --offline ./path/to/planfi-cli/sdk/typescript

# Python (3.11+, PEP 621 pyproject.toml, zero runtime dependencies)
pip install --no-build-isolation --no-deps ./path/to/planfi-cli/sdk/python
```

## Handle incomplete household results

A successful request can still have missing financial evidence. In this POSIX-shell example the household reports in GBP. Use a fresh database for the trial. In an application, select the authorized household store before executing a read or write.

```sh
db="$(mktemp -d)/household.sqlite"
asOf='{"asOf":"2026-01-31"}'
printf '%s\n' '{"currency":"GBP"}' | planfi --db "$db" --json ops set-reporting-currency
printf '%s\n' "$asOf" | planfi --db "$db" --json ops household-currency-report
printf '%s\n' '{"accounts":[{"id":"cash","date":"2026-01-01","opening":{"currency":"GBP","amount":"0.00"}}]}' | planfi --db "$db" --json ops save-currency-budget-records
printf '%s\n' "$asOf" | planfi --db "$db" --json ops household-currency-report
printf '%s\n' '{"accounts":[{"id":"wallet","date":"2026-01-01","opening":{"currency":"GBP","amount":"12.50"}},{"id":"savings","date":"2026-01-01","opening":{"currency":"EUR","amount":"20.00"}}]}' | planfi --db "$db" --json ops save-currency-budget-records
printf '%s\n' "$asOf" | planfi --db "$db" --json ops household-currency-report
printf '%s\n' '{"rates":[{"baseCurrency":"EUR","quoteCurrency":"GBP","date":"2026-01-31","rate":"0.80","source":"Synthetic statement"}]}' | planfi --db "$db" --json ops save-exchange-rates
printf '%s\n' "$asOf" | planfi --db "$db" --json ops household-currency-report
```

| Evidence at January 31 | `result.netWorth` | `result.knownNetWorth.amount` | `result.missingAccountCount` |
| --- | --- | --- | --- |
| Empty household | unknown | `"0.00"` | 0 |
| Observed GBP zero | known £0.00 | `"0.00"` | 0 |
| GBP 12.50 and EUR 20 added, rate missing | unknown | `"12.50"` | 1 |
| Rate of GBP 0.80 per EUR recorded | known £28.50 | `"28.50"` | 0 |

Check the process exit code and JSON envelope. On success, read `netWorth.value` only when `netWorth.status` is `known`. For `unknown`, surface its `reason` and label `knownNetWorth` as a subtotal. Keep each decimal amount with its currency. On a failed call, handle the structured `error` before reading any result. For example, passing an impossible date such as `2026-02-30` to this report produces a nonzero exit and `invalid_input`.

USD forecasts and U.S. tax rules have their own scope. Use [household currency reporting](household-currency.md) for posting-date spending and closing-date net worth. Use [dated security performance](security-report-currency.md) for reporting-currency gains and personal returns from USD marks and settlements.

## Open a downloaded request directly

In the development CLI, `planfi --json ops forecast plan.json` runs a downloaded plan in POSIX shells and PowerShell. Quote a name containing spaces, such as `planfi --json ops forecast "my plan.json"`. For a savings request, use `planfi --json ops investment-target bonus-goal.json`. Run `planfi help ops investment-target` to check that your build shows `[REQUEST.json|-]`. Existing stdin pipelines work with or without an explicit `-`.

## Run a first forecast

Start with a fresh directory and a PlanFi executable on your PATH. The first command generates a complete, editable plan using only the binary.

**macOS or Linux**

```sh
planfi invest example plan > plan.json
planfi --json ops forecast < plan.json
```

**Windows PowerShell**

```powershell
$plan = planfi invest example plan | Out-String
[IO.File]::WriteAllText((Join-Path $PWD plan.json), $plan)
Get-Content -Raw plan.json | planfi --json ops forecast
```

A bare plan requests twelve months. For a different horizon send `{"plan": ..., "months": 120}`. Each approach uses the same plan fields. After a successful call, read `result[12].netWorth` for `{"currency":"USD","amount":"36187.26"}`. Row zero holds the opening balance of $30,000. To get $38,641.78 at month twelve, change only `stocks.monthlyContribution.amount` from `"300.00"` to `"500.00"`.

### Which interface should my app use?

| Your runtime | Call | Handle the result |
| --- | --- | --- |
| Go (in-process engine) | Decode the bare plan into `planning.Plan`, then call `planning.Forecast(ctx, plan, 12)`. The engine runs in your process. | Check `err`, then use `rows[12].NetWorth.String()` for decimal dollars or `.Cents()` for integer cents. |
| Go (wire client, zero CGO/storage deps) | Import `github.com/KameronKales/planfi-cli/sdk/go`, construct `NewClient(&CLITransport{...})` or `NewClient(&HTTPTransport{...})`, and call `client.Forecast(ctx, planfisdk.ForecastInput{Plan: plan})`. | Check `err` (unwrap `*planfisdk.APIError`), then read `rows[12].NetWorth.Amount` or `.Cents()`. |
| Any runtime with subprocess support | Execute `planfi --json ops forecast` and send the file contents on stdin. | Decode the JSON envelope, check exit status and `ok`, then read `result`. Keep the decimal amount and currency together. |
| Interactive terminal | Run `planfi invest forecast -monthly -months 12 plan.json` for the detailed Invest report. | Use the typed operation above for an application that consumes monthly rows. |

Run the standalone sample with `planfi ops example | planfi --json ops forecast`. For a stored household, follow the [receipt walkthrough](walkthroughs/dated-household.md).

## Save cash for two households

Follow the [two-household CLI walkthrough](walkthroughs/saved-household.md) to create and edit the two temporary SQLite households. [Website guide](https://planfi.app/articles/getting-started/saved-household/)

Your application verifies the session and checks membership before selecting the configured household file or PostgreSQL connection. Maple and Cedar start with $1,000 and $800. When Maple’s user asks to read or write Cedar, the host rejects the request before opening Cedar’s store.

Read the opening record with `ops list-budget-records` (legacy alias `budget-records`) and pass its opaque string `revision` with the amount and date to `ops set-opening-cash`. All optimistic-concurrency `revision` tokens across every PlanFi domain serialize as canonical JSON strings (`planning.Revision`), with pre-`v1.0.0` request decoding for legacy non-negative JSON integers. If two editors read $1,000 and the first saves $1,100, the second gets `revision_conflict` on a stale $1,050 edit. Reload the current record and let the editor confirm a new amount before writing with its revision. The example verifies both saved records after each rejected request. The final confirmed balances are $1,150 and $800.

## Discover, validate and run from another language

The binary can describe its own application interface offline. Read the `result` of `planfi --json ops list` or its equivalent `planfi --json ops catalog` to choose an operation and determine whether it uses a household. Read `planfi --json ops schema forecast` for standalone JSON Schema request and result documents. A Python, JavaScript or Rust app can use these schemas with its preferred Draft 2020-12 validator.

```sh
planfi ops example monthly-saving > request.json
planfi --json ops validate-forecast < request.json
planfi --json ops forecast < request.json
```

For this sample the validation result is `{"valid":true,"months":12,"notes":[]}`. For other inputs, read each note’s `field` and `message` before displaying results. To see error recovery, replace the sample’s `stocks.initialValue` object with the number `25000` and validate again. The CLI exits 1 and returns `error.code` equal to `invalid_input` and `error.path` equal to `stocks.initialValue`. Restore `{"currency":"USD","amount":"25000.00"}` and retry. Parse the amount as a decimal string and branch on error codes or available field paths. Keep the human-readable message for display.

To chain commands in a program, decode the `--json` envelope and pass only its successful `result` as the next request. For example, the result from `ops example` is a complete request for `ops validate-forecast` or `ops forecast`. The result from `ops saved-forecast-receipt` is a complete request for `ops replay-forecast`. [Detailed operation contracts](operations.md#discover-the-application-operations)

## Compare two retirement plans from the binary

List the bundled synthetic forecasts, then choose one by name. The plain example command prints the input document. For an application, `planfi --json ops examples` returns a `result` array of names and descriptions. With `--json ops example NAME`, the forecast request is in `result`.

```sh
planfi ops examples
planfi ops example retire-and-buy | planfi --json ops forecast
```

This household buys a $10,000 car in month 12 as it reaches retirement. Month 13 includes a $100 retirement withdrawal and the first loan payment. Read `result[13].cash.amount` for the $866.67 cash balance and `result[13].netWorth.amount` for the $5,900.00 net worth. Use `mortgage-and-pension` to model retirement with a pension, a mortgaged home and a second loan. The default `monthly-saving` is available with `planfi ops example`.

In a fresh directory, save the retirement-and-car request and double its annual spending from $1,200 to $2,400. The file edit keeps the 13-month forecast horizon.

```sh
planfi ops example retire-and-buy > baseline.json
planfi invest edit -file baseline.json -out higher-spending.json desiredAnnualSpend.amount '"2400.00"'
planfi --json ops forecast < higher-spending.json
planfi invest forecast baseline.json
planfi invest compare -decision -text baseline.json higher-spending.json
```

The edited plan ends month 13 with $5,800.00 in net worth. The typed forecast exposes total household debt at `result[13].debtBalance`. To get the car on its own, find the entry in `result[13].purchaseLoans` with `goalId` equal to `car`. Its `balance.amount` is `"7866.67"`. Decision comparison uses each plan’s `years` field. Across the full two years, higher spending lowers minimum liquid net worth by $1,200. Omit `-text` and add the global `--json` flag to get the comparison as a structured result.

For scheduled bills and payday timing, run `planfi demo budget`. For a historical retirement spending test, `planfi --json invest backtest -` reads its own withdrawal assumptions and uses the bundled return history in a fresh household. [Backtest inputs and methodology](invest.md#calculators-and-retirement-backtests)

## Capture and replay a receipt

After setting up a sample scenario, capture the reviewed forecast and replay its rows from the saved receipt. Use the same database and scenario name you used during setup. The standalone replay reads the receipt from stdin. [Complete setup and revision checks](walkthroughs/accept-forecast.md)

```sh
work=$(mktemp -d)
./planfi --db household.sqlite ops saved-forecast-receipt > "$work/receipt.json" <<'JSON'
{"scenario":"river","months":2}
JSON
./planfi --json ops replay-forecast < "$work/receipt.json"
```

## Connect an AI assistant over MCP (`planfi mcp`)

`planfi mcp` runs an offline, stdio Model Context Protocol (MCP) JSON-RPC 2.0 server backed by one household store. It reads newline-delimited JSON-RPC 2.0 frames from stdin and writes JSON-RPC responses to stdout, with no network calls and no non-JSON-RPC text on stdout.

By default, `planfi mcp` starts in **read-only mode with safe proposal staging**:

- Existing SQLite files are opened read-only (`mode=ro`) for every read tool and read operation, blocking canonical write transactions.
- **2-layer safe proposal staging and action-dependent read-only policy:** Layer 1 (`evaluateMCPAccessPolicy` in `cli/mcp.go`) governs every `planfi_run_op` call before opening any store and fails closed (`write_not_permitted`) for unrecognized access modes or unregistered `action-dependent` operations. Strictly `stage-change-proposal` is permitted among write operations in default read-only mode so an AI assistant or document extractor can validate a multi-record C1–C5 batch, compute its deterministic `diffPreview`, and stage a `pending` `ChangeProposal` for human review without touching any canonical household table. Layer 1 rejects `commit-change-proposal`, `reject-change-proposal`, `save-decision-record`, `archive-decision-record`, `save-exception-state`, `archive-exception-state`, all other canonical write operations, and mutating `action-dependent` calls (non-`status` `use-budget-cash`, non-`dryRun` or non-boolean `ingest-normalized-batch`) with `isError: true` and `code: "write_not_permitted"`. Layer 2 (`storage.ProposalStagingStore` / `planning.OpenProposalStaging` for `stage-change-proposal`, `planning.OpenReadOnly` / SQLite `mode=ro` for read-only calls) enforces at the storage transaction boundary that staging writes touch only `v1/changeproposal` and `v1/changeproposalrev` (rolling back any other `Put` or any `Delete` with `write_not_permitted`) and refuses to auto-create missing SQLite files.
- In read-only mode, `planfi_ops_catalog` keeps `householdAccess: "write"` and omits write operations by default when `includeWriteOps` is omitted or `false`; passing `includeWriteOps: true` (or inspecting `planfi_ops_schema` / `planfi_ops_sample`) reports `permitted: true` strictly for `stage-change-proposal` among write operations (and for registered `action-dependent` operations `use-budget-cash` and `ingest-normalized-batch`).
- Pass `--allow-writes` explicitly only when you want the connected client to commit staged proposals (`commit-change-proposal`), persist immutable monthly closes (`close-month`), manage data sources and normalized batch ingestion commits (`save-data-source`, `archive-data-source`, `record-sync-coverage`, `ingest-normalized-batch` with `dryRun: false` or omitted), persist tax-year positions or private-business K-1s (`save-tax-year-position`, `archive-tax-year-position`, `save-private-business-k1`, `archive-private-business-k1`), persist or verify field-level evidence and document extraction intakes (`save-evidence-ref`, `archive-evidence-ref`, `verify-evidence-ref`, `resolve-evidence-conflict`, `intake-document-extraction`), or persist canonical household edits directly. In default read-only mode, the three read operations in domain `close` (`monthly-close-status`, `net-worth-bridge`, and `household-deadlines`), both read operations in domain `packets` (`household-graph` and `export-packet`), scoped `audit-log` (with optional `viewScope`), the three read operations in domain `sources` (`get-data-source`, `list-data-sources`, and `assess-source-coverage`), the five read operations in domain `tax` (`get-tax-year-position`, `list-tax-year-positions`, `get-private-business-k1`, `list-private-business-k1s`, and URI-free `project-tax-year-position`), the six read operations in domain `evidence` (`get-evidence-ref`, `list-evidence-refs`, `assess-evidence-conflicts`, `get-extraction-intake`, `list-extraction-intakes`, and URI-/PII-free `discover-missing-evidence`), and `ingest-normalized-batch` (`householdAccess: "action-dependent"`) with strict boolean `dryRun: true` execute via `OpenReadOnly` (`mode=ro`), while write operations remain rejected with `write_not_permitted` regardless of any `viewScope` argument (and `ProposalStagingStore` rejects writes to `v1/monthlyclose*`, `v1/datasource*`, `v1/synccoverage*`, `v1/sourcerecord*`, `v1/taxyearposition*`, `v1/privatebusinessk1*`, `v1/evidenceref*`, and `v1/extractionintake*`). See also the [field-level evidence and extraction intake walkthrough](walkthroughs/field-level-evidence-intake.md) (`planfi guide example field-level-evidence-intake`).

Point `--db` (or `PLANFI_DB`) at a temporary or explicitly authorized household file:

```json
{
  "mcpServers": {
    "planfi": {
      "command": "planfi",
      "args": ["--db", "/path/to/household.sqlite", "mcp"]
    }
  }
}
```

To enable write operations (including `commit-change-proposal`), append `"--allow-writes"` to `args` (or run `planfi --db "$book" mcp --allow-writes`). See the [governance offline walkthrough](walkthroughs/governance-proposals-decisions.md) (`planfi guide example governance-proposals-decisions`) for a complete read-only staging and `--allow-writes` commit session.

### Standing-authorization cooperative write fence (`--standing-auth --actor`)

For routine household maintenance agents that should never receive unrestricted `--allow-writes`, launch `planfi mcp` with `--standing-auth --actor <ACTOR_ID>` (mutually exclusive with `--allow-writes` and non-`full` visibility ceilings, with optional `--standing-auth-as-of <YYYY-MM-DD|RFC3339>` or host-injected `time.Now().UTC()`):

```json
{
  "mcpServers": {
    "planfi-bookkeeper": {
      "command": "planfi",
      "args": [
        "--db", "/path/to/household.sqlite",
        "mcp",
        "--standing-auth",
        "--actor", "agent:bookkeeper"
      ]
    }
  }
}
```

- **Single-registry Layer 1 policy & catalog parity:** Both `evaluateMCPAccessPolicy` and `planfi_ops_catalog` / `planfi_ops_schema` / `planfi_ops_sample` `permitted` flags derive strictly from `planning/standing_auth_registry.go`: read-only ops and read-only action-dependent calls (`use-budget-cash` `status`, `ingest-normalized-batch` `dryRun: true`) run via `mode=ro` (`evaluate-authorization` also inherits the host-bound actor and clock); `stage-change-proposal` runs via `ProposalStagingStore`; allowlisted routine-maintenance writes run via Layer 2 `Household.WithStandingAuthorizationScope`; and `record-sync-coverage`, `save-standing-authorization`, `save-close-policy`, `save-household-mandate`, all other `always_denied` ops, and any unclassified op report `permitted: false` and fail closed with `write_not_permitted` before opening the DB for writes.
- **Layer 2 transactional enforcement & honest trust boundary:** Every allowlisted write enforces exact-cent per-class materiality rollbacks, evidence-minting denials (`ingest-normalized-batch` `coverageUpdate != nil`, `commit-change-proposal` targeting `document-ref`, `apply-merchant-rules` non-empty `ruleIds` or `scope: "all"`), irreversible actor binding, and host-bound clock anti-replay inside `h.db.Update`. Actor identity and clock trustworthiness remain host-owned responsibilities; PlanFi does not perform caller authentication, clock attestation, OS/DB access control, or external financial execution authorization.

### Host-pinned MCP visibility ceilings (`--visibility-policy` / `--max-view-scope`)

When exposing `planfi mcp` to an untrusted or prompt-injectable LLM agent, pin a monotonic visibility ceiling at process startup using one of two mutually exclusive host flags:

- `--visibility-policy FILE`: loads a strict `VisibilityPolicy/v1` JSON file once at startup (`MaxVisibilityPolicyFileBytes = 64 KiB`, `additionalProperties: false`, RFC 6901 pointers). Missing, directory, malformed, or oversized files fail startup immediately before serving any JSON-RPC frame and never fall back to `full`.
- `--max-view-scope SCOPE`: pins one of the 6 canonical `ViewScope` presets (`full`, `spouse`, `cpa`, `estate_attorney`, `insurance_broker`, `executor`).

```json
{
  "mcpServers": {
    "planfi-cpa-2026": {
      "command": "planfi",
      "args": [
        "--db", "/path/to/household.sqlite",
        "mcp",
        "--visibility-policy", "/etc/planfi/cpa-2026-policy.json"
      ]
    }
  }
}
```

Whenever a non-`full` ceiling `C` is active, `evaluateMCPAccessPolicy` enforces five fail-closed rules:

1. **Startup `--allow-writes` rejection:** Combining a non-`full` ceiling with `--allow-writes` fails closed at startup before serving stdin/stdout JSON-RPC frames.
2. **Pre-DB monotonic ceiling enforcement (`scope_widening_denied`):** Only the three policy-enforced read ops (`household-graph`, `audit-log`, `export-packet`) read the household store. Omitting both `viewScope` and `visibilityPolicy` injects `C` directly on `household-graph`/`audit-log` (or `Intersect(C, kind.DefaultViewScope())` on `export-packet`)—never defaulting to `full`. Valid narrowing (`effective ⊆ C`) succeeds; any widening attempt (such as `viewScope: "full"`, extra domains/field groups/asset refs, or out-of-window `taxYear`/`asOf`/`recordedFrom`/`recordedUntil`) is rejected **before opening the database** with `code: "scope_widening_denied"`.
3. **Hard-blocked unscoped household reads (`policy_enforced_op_required`):** `planfi_household_review`, `planfi_opportunity_brief`, raw `list-*`/`get-*` ops, and read-only `action-dependent` ops (`use-budget-cash` `status`, `ingest-normalized-batch` `dryRun: true`) fail closed with `code: "policy_enforced_op_required"` and `permitted: false`.
4. **Hard-blocked writes and staging (`write_not_permitted`):** All write operations—including `stage-change-proposal`—fail closed with `code: "write_not_permitted"` and `permitted: false`.
5. **Permitted stateless ops and 1:1 discovery parity:** Stateless `householdAccess: "none"` ops (`forecast`, `calculate`, `validate-forecast`) and `planfi_guide` remain permitted. `planfi_ops_catalog` emits `visibilityCeilingActive: true` (and `false` when no non-`full` ceiling is active), and `planfi_ops_catalog`, `planfi_ops_schema`, and `planfi_ops_sample` report identical `permitted` flags matching runtime enforcement 1:1.

### Curated MCP tool surface

| Tool | Purpose | Key arguments | Read-only mode |
| --- | --- | --- | --- |
| `planfi_household_review` | Single-snapshot review combining dated Invest review, current-month `BudgetMonth`, and 30-day upcoming bills. | Optional `asOf` (`YYYY-MM-DD`), optional `scenario` | Permitted |
| `planfi_opportunity_brief` | Single-snapshot, DB-native 14-domain household opportunity brief with optional scenario selection, per-domain overrides, and quiet-mode filtering (`quietMode`, `includeSuppressed`). | `asOf`, optional `scenario`, `quietMode`, `includeSuppressed`, `alertMaterialityUsd`, optional per-domain override objects | Permitted |
| `planfi_ops_catalog` | Discover registered PlanFi operations with `permitted` status for the active server mode. | Optional `domain`, `access` (`none`, `read`, `write`, `action-dependent`), `search`, `includeWriteOps`, `excludeDeprecated` | Permitted (hides write ops by default; with `includeWriteOps: true`, reports `permitted: true` for `none`/`read` ops, registered `action-dependent` ops, and `stage-change-proposal` only) |
| `planfi_ops_schema` | Fetch Draft 2020-12 request/result JSON Schemas and optional synthetic example for one operation. | `operation`, optional `compact`, `includeExample` | Permitted |
| `planfi_ops_sample` | Return the canonical synthetic request JSON sample for one named operation (matching `planfi ops sample NAME`), annotated with `permitted` status. | `name` | Permitted (works offline without `--db` or `--allow-writes`) |
| `planfi_run_op` | Execute any registered typed operation against the configured store. | `operation`, optional `request` | Read-only ops, `use-budget-cash` `status`, `ingest-normalized-batch` `dryRun: true`, and fenced `stage-change-proposal` permitted; commits and canonical writes rejected unless `--allow-writes` |
| `planfi_guide` | List or read PlanFi's embedded offline Markdown reference guides and worked CLI walkthrough examples (matching `planfi guide`). | Optional `topic`, optional `example` | Permitted (works offline without `--db` or `--allow-writes`) |

### Quiet OpportunityBrief filtering (`quietMode`)

Pass `quietMode: true` (and optionally `includeSuppressed: true` to inspect suppressed items with their exact reasons) to `planfi_opportunity_brief` or `ops household-opportunity-brief` to suppress acknowledged, resolved, or actively snoozed `ExceptionState` alerts (`asOf < snoozedUntil`; expired snoozes automatically wake up on `asOf >= snoozedUntil`) and sub-materiality items below `alertMaterialityUsd` (hydrated from an active `HouseholdMandate` or supplied explicitly). Projected cash overdrafts (`lowestCash < $0.00`) are never suppressed by `alertMaterialityUsd`—only by an explicit `ExceptionState`. Omitting `quietMode` (or passing `quietMode: false`) returns the unfiltered 14-domain brief with `quietSummary` and `suppressedOpportunities` omitted.

## Validate external Go adapters offline (`planning.VerifyAdapterContract`)

PlanFi never embeds live aggregator HTTP clients, stores provider credentials or OAuth tokens in household files, or runs background polling daemons. External connectors and orchestrators run outside `planfi-cli`, translate provider payloads into provider-independent `planning.IngestNormalizedBatchRequest` / `planning.RecordSyncCoverageRequest` documents, and submit them through typed `ops` (`save-data-source`, `record-sync-coverage`, `ingest-normalized-batch`) or the Go `planning` package.

Before shipping an external Go adapter, verify its normalized outputs completely offline (zero network I/O, zero `testing` or `net/http` runtime imports) using two exported helpers in `planning`:

- `planning.ValidateNormalizedBatchOffline(source, batch)` — pure, zero-DB validator checking `DataSource` and batch structural contracts, credential hygiene (`ValidateNoCredentialMaterial`, never echoing rejected secrets), binding/domain resolution, duplicate intra-batch `externalRecordId` keys, brokerage/quote/valuation rules, exact-cent payroll conservation, and optional `coverageUpdate` invariants.
- `planning.VerifyAdapterContract(ctx, memory.New, fixture)` — deterministic 8-check offline conformance harness executed against fresh isolated stores (`idempotency_replay`, `overlapping_window_coalescing`, `out_of_order_observations`, `pending_to_posted_and_expiry`, `stale_vs_no_activity_freshness`, `multi_source_precedence`, `secret_credential_rejection`, and `fail_closed_conflict_rollback`).

Keep provider credentials strictly in your external adapter's secret manager—never inside `DataSource.notes`, `AccountSourceBinding`, `SyncCoverage`, or `IngestNormalizedBatchRequest` fields. See the [sources operation reference](operations.md#sources) and [worked offline walkthrough](walkthroughs/data-source-ingestion.md) (`planfi guide example data-source-ingestion`).

## `ViewScope` redaction and offline advisor packets

Applications embedding PlanFi can project one household store through six deterministic, fail-closed, read-only least-privilege `ViewScope` presets (`full`, `spouse`, `cpa`, `estate_attorney`, `insurance_broker`, `executor`) or composable `VisibilityPolicy/v1` allowlist/denylist rules (per-account/per-entity `allowAssetRefs`/`denyAssetRefs`, 35 domains, 21 field groups, typed kind filters, `taxYears`, and `effectiveRange`) via `ops household-graph`, `ops export-packet`, scoped `ops audit-log`, and the top-level `planfi packet <spouse|continuity|ownership|cpa|estate> [--scope SCOPE | --visibility-policy FILE]` command:

```sh
planfi --db "$book" --json ops household-graph <<< '{"asOf":"2026-06-15","viewScope":"cpa"}'
planfi --db "$book" --json ops export-packet <<< '{"kind":"spouse","asOf":"2026-06-15","format":"json"}'
planfi --db "$book" packet ownership --as-of 2026-06-15 --format svg --out ownership.svg
planfi --db "$book" packet cpa --as-of 2026-06-15 --tax-year 2026 --visibility-policy cpa-2026-policy.json --out cpa-2026.html
```

- **Secondary output surface coverage (7 surfaces):** `CompiledVisibilityPolicy` enforces fail-closed allowlist construction across (1) `household-graph` nodes/edges/health flags (strict referential closure with zero stub nodes, qualitative `umbrella_coverage_gap` when net worth is restricted) and post-redaction `PolicyDigest`-bound `graphDigest`, (2) all five HTML/SVG/JSON packets (`spouse`, `continuity`, `ownership`, `cpa`, `estate`), (3) `DocumentRef` and `AdvisorContact` provenance (`RedactDocumentRefWithPolicy` stripping `uri` unless `document_uri` is allowed and filtering `linkedRefs`; `RedactAdvisorContactWithPolicy` stripping `notes` unless `advisor_notes` is allowed), (4) `planning.RedactForecastReceiptWithPolicy` (clearing replayable `integrityDigest` on every non-`full` policy so redacted receipts cannot be replayed), (5) scoped `audit-log` (payload filtering, `sourceDocId`/`proposalId` scrubbing, explicit `evidence-ref` allowlist opt-in, and `PolicyDigest`-bound `after` cursors), (6) `planning.SanitizeErrorForPolicy` (stripping raw storage/record details while retaining safe RFC 6901 error pointers and `ErrScopeWideningDenied`), and (7) calculated outputs & completeness (preserving known `$0.00` vs. `Unavailable`, setting subsetted balance-sheet top-level totals to `unknown`, emitting static DB-independent `scopeMeta.policyOmittedDomains` with `"asset-ref-subset"`/`"tax-year-window"`/`"effective-date-window"` never echoing raw `denyAssetRefs` IDs, and emitting output-only `scopeMeta.viewScope: "custom"` + 64-hex `scopeMeta.policyDigest` for custom policies while keeping pure 6-preset outputs bit-for-bit identical).
- **Redaction vs. authorization boundary and explicit v1 non-goals:** Treat `ViewScope` and `VisibilityPolicy/v1` strictly as **output redaction projections**, never as caller authentication, household database isolation, or write authorization. Write controls remain strictly orthogonal (`planfi mcp` `mode=ro` / `--allow-writes`, C6 `ProposalStagingStore`, A3 `StandingAuthorization`, and A5 external execution gating). PlanFi guarantees consistent visible-only rollups within a single policy, **not** differential privacy, k-anonymity, or immunity against cross-query difference attacks if an embedding app issues conflicting overlapping policies to the same untrusted principal; v1 is stateless (zero storage migrations, no persisted named policy profiles) and performs no implicit multi-hop `OwnershipEdge` traversal:

| Security concern | Responsible layer | Enforcement mechanism |
| --- | --- | --- |
| Read-only field, domain, asset-ref & time-window minimization | PlanFi `ViewScope` & `VisibilityPolicy/v1` (`planning`) | Fail-closed `CompiledVisibilityPolicy` projection inside `OpenReadOnly` / `h.db.View` snapshots; `viewScope` + `visibilityPolicy` mutually exclusive at `/visibilityPolicy`; rejected on write ops |
| Untrusted MCP agent visibility ceiling | Host operator + `planfi mcp` (`cli/mcp.go`) | Host-pinned `--visibility-policy FILE` / `--max-view-scope SCOPE` enforcing pre-DB `scope_widening_denied`, hard-blocked unscoped reads (`policy_enforced_op_required`), and hard-blocked writes (`write_not_permitted`) |
| Read-only vs. write process gating | Local OS / `planfi mcp` / C6 staging | Default read-only SQLite `mode=ro`, `ProposalStagingStore` fence, and explicit `--allow-writes` |
| Autonomous write policy & external execution gating | A3 `StandingAuthorization` & A5 execution gates (orthogonal capabilities) | Policy-bound write/action authorization strictly outside `ViewScope` / `VisibilityPolicy/v1` |
| Caller authentication, actor identity, household isolation, policy binding, & cross-query policy hygiene | Embedding application / host | Authenticate callers, select the authorized household DB, pin each caller's effective policy, and avoid issuing conflicting overlapping policies to untrusted principals |

See the [packets operation reference](operations.md#packets) for the complete 6-role policy matrix and `VisibilityPolicy/v1` specification, and run `planfi guide example view-scope-graph-packets` for a complete offline walkthrough.

## Generate an offline HTML family digest (`planfi review --html`)

Run `planfi review --html` (or its equivalent `-format html`) to emit a single-file, self-contained HTML digest for offline reading or sharing:

```sh
planfi --db "$book" review --html -as-of 2026-06-15 > family-digest.html
```

The digest combines the dated scenario review, monthly cash flow, 30-day reserve health, upcoming 30-day scheduled bills, goal outlook, review decisions, and the live 11-domain opportunity brief in one offline document:

- **Strict offline security posture**: embeds a `Content-Security-Policy` meta tag (`default-src 'none'; style-src 'unsafe-inline'; script-src 'none'; img-src 'none'; connect-src 'none'; font-src 'none'; base-uri 'none'; form-action 'none'`), contains zero `<script>` tags and zero external URLs, and HTML-escapes all household labels.
- **Known `$0.00` vs `Unavailable`**: missing Budget opening cash renders literally as `Unavailable` with an explicit missing-evidence note; a recorded `$0.00` opening cash balance renders literally as `$0.00`.
- **Scenario and brief flags**: pass `-plan ID` to select a specific active scenario, `-no-brief` to omit the live opportunity brief while keeping cash flow and upcoming bills, `-save` to freeze an immutable review snapshot, and `-show YYYY-MM-DD --html` or `-replay YYYY-MM-DD --html` to render an archived snapshot without running live queries.
- **Flag conflicts**: `--html` / `-format html` cannot be combined with global `--json`, `-format text`/`-format json`, or `-list`.

## Guided sessions

Run `./planfi` in a terminal (or `.\planfi.exe` on Windows) to see the welcome menu. Choose Invest to create or reopen a plan, Budget to schedule income and bills, or Review to check a saved scenario. The menu stays available when the selected session finishes. Choose Exit to leave. Opening and quitting the menu does not create a household.

When launching a guided session from a frontend that supplies input and output streams, pass `--interactive` explicitly. A bare invocation with redirected input or output prints the getting-started help and exits. Existing commands such as `invest start` and `budget start` still support guided input directly.

## Existing detailed CLI reports

Use `planfi` in the examples below when it is on your PATH. Launch the matching platform binary as a subprocess. Pass arguments as an array, put `--json` before the command, and use `--db FILE` to choose your application’s database. A path selects SQLite. A PostgreSQL URL selects a server and can specify a household within its database. The binary handles the storage schema. [Household stores](storage.md)

```sh
planfi --json version
planfi invest example plan | planfi --json --db household.sqlite data migrate -
planfi --json --db household.sqlite invest forecast -monthly -months 12 @default
planfi --json --db household.sqlite review
```

Every installation includes this synthetic plan. Run `planfi invest example plan` to inspect or adapt the inputs. Your app can also send its own plan with `data migrate -`. Repeating the same import is safe. To project an unsaved scenario, use `invest forecast -` with a plan on stdin. Use `budget set-starting-cash -` to initialize Budget independently. The native Budget command uses integer USD cents. The shared Invest plan uses explicit USD objects. Standalone calculator and backtest inputs are documented under their own commands.

### Response contract, version 1

`--json` implies `--non-interactive`. A completed invocation writes one UTF-8 JSON document to stdout. Exit status 0 indicates success. A rejected command exits 1. Stderr can contain diagnostics. Parse stdout for the result. The following success response is from `planfi --json demo -extra 0`.

```json
{"apiVersion":1,"ok":true,"result":{"years":10,"currency":"USD","baseline_monthly_contribution":300,"extra_monthly_contribution":0,"baseline_net_worth":105166.51852588242,"alternative_net_worth":105166.51852588242,"difference":0}}
```

```json
{"apiVersion":1,"ok":false,"error":{"code":"input_required","message":"pass a JSON filename or - to read stdin"}}
```

Structured commands retain their result objects or arrays. Help and other expressly textual results use a JSON string. Errors use `interactive_required` for guided-only commands, `input_required` for omitted input where a document is required, and additional domain codes for typed operations. For example, a stale `ops save-entry` returns `revision_conflict`. Remaining command failures use `command_failed`. [Operation codes and conflict recovery](operations.md#validation-errors-and-compatibility) A caller can branch on the code and display the message. Pin the binary version when your app depends on the precise financial output of a calculation.

### Use the native command output in scripts

Use `--non-interactive` for the normal output format with prompts disabled. Both prompt-free modes use the default saved scenario for bare `invest forecast` or `invest extract`; `invest plans` lists saved scenarios. A calculation requiring a document accepts a filename or an explicit `-`. Close the stdin pipe after sending one document. Guided-only commands fail before opening a session.

```sh
planfi --non-interactive invest example emergency-fund | \
  planfi --non-interactive invest calculate emergency-fund -
```

For a continuous vendor update, use `--non-interactive data quotes ... -watch 15m`. Each refresh can emit its own update. The single-response `--json` mode accepts one-shot refreshes.

### Discover a specialist from Go

Import `engine "github.com/KameronKales/planfi-cli"` and call `matches, err := engine.FindCalculators("otherDepositsAtBank")`. The `cash-ladder` result includes the optional deposit balance and its example command. An empty query returns every calculator with its sorted public field paths. Applications using subprocesses can read the same entries from `result` in `planfi --json invest calculators -catalog`.

For older application inputs and response formats, see the [upgrade guide](upgrading.md).
