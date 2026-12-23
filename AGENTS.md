# Working on PlanFi

Use the [factory orchestrator](.agents/skills/planfi-factory-orchestrator/SKILL.md) to triage work, enforce WIP/work-mix limits and route tickets, and the [PlanFi shipping skill](.agents/skills/planfi-ship-work/SKILL.md) for each change.

For a household decision or formula review, start with the [financial specialist](.agents/skills/planfi-financial-specialist/SKILL.md). Anchor new discovery and specifications to the [Product North Star](docs/mission.md), [Agent-First Architectural Principles](docs/architecture-principles.md), and [Domain Map and Trust Boundaries](docs/architecture-map.md)—evaluating reusable, composable, local-first primitives over competitor UI parity or hardcoded presets while keeping financial correctness preemptive: for a competitive question, run [market research](.agents/skills/planfi-market-research/SKILL.md) on its own, and to turn a selected opportunity or direct request into a buildable ticket, use the [product manager](.agents/skills/planfi-product-manager/SKILL.md). For `multi-slice-capability` specs, new domains or storage migrations, trust-boundary changes, or cross-domain contracts, run [principal architect](.agents/skills/planfi-principal-architect/SKILL.md) review and record durable decisions in the [ADR registry](docs/adr/README.md) (`docs/adr/`) before decomposition or implementation (automated gate enforcement is tracked in `#1033`). For large `multi-slice-capability` specs, use the [capability decomposer](.agents/skills/planfi-capability-decomposer/SKILL.md) before dispatching child slices and the [capability verifier](.agents/skills/planfi-capability-verifier/SKILL.md) after all required slices merge. For an interaction design, pass that PRD to the [financial UX designer](.agents/skills/planfi-financial-ux-designer/SKILL.md). Give the builder the PRD, its financial cases and the resulting design.

Every PR must pass an independent [PR review](.agents/skills/planfi-pr-reviewer/SKILL.md) before merge. Stop feature intake and run [incident triage](.agents/skills/planfi-incident-triage/SKILL.md) if `main` CI or conformance turns red. Use the [release captain](.agents/skills/planfi-release-captain/SKILL.md) to gate and promote releases, and run [family journey](.agents/skills/planfi-family-journey/SKILL.md), [DX review loop](.agents/skills/planfi-dx-review-loop/SKILL.md), [API gardener](.agents/skills/planfi-api-gardener/SKILL.md), [security fuzz](.agents/skills/planfi-security-fuzz/SKILL.md), [schema codegen check](.agents/skills/planfi-schema-codegen-check/SKILL.md), [tax-year rollover](.agents/skills/planfi-tax-year-rollover/SKILL.md) and [dependency hygiene](.agents/skills/planfi-dependency-hygiene/SKILL.md) on their documented triggers.

## Integrating PlanFi into another application

Start with the [application integration walkthrough](docs/integration.md#check-the-installed-cli). Query the installed binary with `planfi --json ops catalog`, then inspect the selected operation’s request and result schemas. Use the public `planning` package for Go. For a household read, check the result’s documented completeness field before showing a total.

## System Boundaries

| Public surface | Role & integration boundary |
| --- | --- |
| `KameronKales/planfi-cli` (this repo) | Go planning engine, CLI binary, typed `ops` JSON Schemas, generated SDKs, and offline docs. |
| `holdequity/planfi-app` | Companion website, interactive calculators, and reader-facing walkthroughs (open a linked PR when public CLI behavior changes). |
| `KameronKales/homebrew-tap` | Automated Homebrew formula updated by `release.yml` from published `SHA256SUMS`. |
| Downstream consumers | Apps, MCP servers, and self-hosted deployments integrate via `planfi --json ops catalog`, `ops schema`, or the public `planning` Go package; never assume private deployment topology or real household files exist in this repo. |

## Project overview

PlanFi is a local-first Go financial planning engine. One binary runs Invest, Budget and dated household reviews. Use synthetic households in tests, docs and examples. Use a database inside `t.TempDir()` or an explicit temporary `--db FILE` for manual runs. The default path can contain a real household.

## Build and test

Run these from the module root with the Go toolchain in `go.mod`. A first build downloads Go modules. The sample forecast runs offline after the build.

```sh
go build -o ./planfi ./cmd/planfi
./planfi ops example | ./planfi --json ops forecast
go test ./...
go vet ./...
```

Use the complete Invest plan schema for plan inputs in Go, Invest commands and `ops`. The shared sample lives in `examples/plan.json`. Both forecast commands accept this document directly or inside a request with `plan` and `months`.

The sample returns 13 rows. Month 0 opens at $30,000.00 and month 12 closes at $36,187.26. Run `go run ./examples/go-household` to exercise the public library with an in-memory household. Run `go test -race ./...` on 48-bit VMA hosts or rely on GitHub Actions CI for changes to shared state or concurrent operations (never run `-race` on 39-bit VMA arm64 factory workers like `pi1`, where ThreadSanitizer crashes with `unsupported VMA range`).

Before shipping, run the decision conformance suite and its negative control as described in the [shipping skill](.agents/skills/planfi-ship-work/SKILL.md). Record unsupported elections and incomplete inputs separately.

## Find the implementation

| Change | Start here | Check |
| --- | --- | --- |
| A command or application-facing operation | `cli/run.go` dispatches commands. `cli/ops.go` decodes typed requests and calls the public `planning` package. | `cmd/planfi/operations_test.go` exercises real commands, writes and projections. |
| Investment forecasts or specialist calculations | The module root contains the forecast engine. `internal/invest` loads scenario, quote and history inputs. Follow the formula workflow in [CONTRIBUTING.md](CONTRIBUTING.md). | Check opening and projected values against independently calculated examples. |
| Bills, income or reconciliation | `internal/budget` owns schedules, monthly balances and revision checks. `household/store.go` defines the transactional storage contract. SQLite and PostgreSQL are adapters. | Exercise missing cash, known zero, month boundaries and stale revisions where relevant. |
| A quote provider | Implement `quotes.Provider` in an adapter. See `internal/marketdata/providers.go` and `cmd/planfi/provider_contract_test.go`. | Use a local fake provider and verify saved observations work offline. |

## Add a planning feature

1. Identify the owning package in the table. Keep the calculation there so the Go library and CLI use the same implementation.
2. Register each typed operation via `registerOperation`, `registerOperationDispatcher`, and `registerOperationSchema` in a dedicated `cli/ops_<feature>.go` file (preferred to avoid merge conflicts on `cli/ops.go` and `cli/ops_schema.go`), or in `cli/ops_schema.go`. Add a public request/result fixture to `TestOperationContracts` in `cli/ops_schema_test.go` (or a dedicated `cli/ops_<feature>_test.go`). Use `planning.USD` and `planning.Balance` for USD contracts. For native-currency reporting use `planning.CurrencyAmount` and the operation’s known/unknown type (such as `planning.CurrencyValue`). Keep zero observable. The wire formats, rounding rule and legacy report units are in [docs/operations.md](docs/operations.md).
3. Test an independently derived result at the public entry point. For a change spanning Budget and Invest, pass the same non-round dollar amount through a stored household, CLI JSON and the Go API. Check an invalid request as well.
4. Keep financial calculations in the engine. Exercise a storage change with the memory, SQLite and PostgreSQL household tests in `cmd/planfi/store_test.go`. Set `PLANFI_TEST_POSTGRES` to run against a test server with database creation rights. For a SQLite schema upgrade, register the next ordered SQL migration in `internal/storage/db.go` and exercise an existing database in `internal/storage/db_test.go`. Invest can run independently of Budget.
5. Update the relevant offline guide in `docs` and its runnable example when behavior changes. Add new distributable source files, test fixtures and docs to `release-files.txt`. Use the Changesets process in [CONTRIBUTING.md](CONTRIBUTING.md) for user-facing changes. For calculation changes, document the numerical impact and use the bump rules in [the release guide](docs/releases.md#calculation-compatibility).

When changing Invest plan fields, update the validation schema and classify each new numeric path in `internal/planwire/units.tsv`. Run `go generate ./planning` to regenerate the Go model. The units test checks every numeric path in the schema, including nested arrays. Run `go test ./internal/planwire ./planning` before exercising the same saved plan through both CLI forecast commands.

## Focused checks

```sh
go test ./cmd/planfi -run '^TestTypedOperationsWire$' -count=1
go test ./internal/storage -run '^TestUpgradeLegacyThenVersionOne$' -count=1
go test ./cmd/planfi -run '^TestInterchangeableQuoteProvidersAndOfflineForecast$' -count=1
```

For packaging changes, build the allowlisted source and binaries into a fresh output directory as described in [docs/releases.md](docs/releases.md). To validate changes to these instructions in a Git checkout, run `npm run lint:agents`.
