# Contributing to PlanFi

The Go implementations in this source tree are the source of truth for the CLI. Build from the module root with the Go version specified in `go.mod`. Use a temporary household database for experiments.

```sh
go test ./...
go build -o planfi ./cmd/planfi
./planfi invest -db trial.sqlite start
```

For a map of the codebase and focused feature tests, read [AGENTS.md](AGENTS.md). In a Git checkout, run `npm run lint:agents` to check that guide with the pinned agnix linter.

Start every change with the [ticket-to-PR shipping workflow](https://github.com/KameronKales/planfi-cli/blob/main/.agents/skills/planfi-ship-work/SKILL.md). It covers acceptance criteria, implementation, tests, offline documentation, the companion website and pull requests.

In a Codex chat opened on the checkout, invoke a repository skill by name. For example:

- `$planfi-financial-specialist Check the one-month spending boundary in the worked funding example against the local binary.`
- `$planfi-market-research Compare how Owl, Actual Budget, Boldin and PlanFi explain a change in retirement spending. Return the brief only.`
- `$planfi-product-manager Use opportunity SC-1 in the research brief to write a spec an implementation agent can pick up.`
- `$planfi-financial-ux-designer Design the interaction in .agents/skills/planfi-product-manager/examples/scenario-spec.md and hand it off with checks for AC1–AC4.`

Pass the brief itself (a path or its text) and the selected opportunity when starting a fresh chat. A direct feature request can also serve as the PM's input. For a design handoff, give the designer the PRD path, issue or text. Give the implementation agent the PRD and the returned design together.

## Write a runnable example

Show the public CLI operation and a request it accepts. Show the read against an existing household separately from setup writes against an explicit temporary database. Put multi-step examples in `docs/walkthroughs/` so `planfi guide example NAME` can display them offline. Keep assertions and language-specific test drivers in contributor verification. Run the printed commands with the advertised binary and publish matching instructions and input files on the website.

## Report a calculation you cannot reproduce

Open a GitHub issue with the PlanFi version, the command, a small synthetic input and the expected and observed results. For tax or historical-data discrepancies, include the year, jurisdiction or dataset edition and the source you checked. Use invented balances and names in examples. For a feature request, describe the financial decision you are trying to make and the output your household or app needs.

## Change a formula

1. Locate the public command in `internal/invest/main.go`. Specialist calculators enter through `History.Calculate` in `calculator.go`. Follow the switch keyed by the CLI calculator name in `internal/specialist/calculations_gen.go` to its implementation. The filename records the original TypeScript port. Edit the checked-in Go implementation directly. All builds and tests run from this tree.
2. Write a test at the public entry point using invented amounts. Derive the expected answer independently, including units and boundary behavior. The emergency-fund example below demonstrates an executable numerical check.
3. If the input contract changes, update the embedded rules in `internal/validation/schemas.json` and the matching calculator example in `internal/invest/examples.json`. Check the output of `planfi invest fields NAME` and `planfi invest example NAME`. When a public routine’s positional arguments change, also update `internal/invest/arguments.json`.
4. For forecasts, review the optimized implementations in the root `forecast*.go` files and the full projection in `internal/specialist`. The forecast tests exercise both paths. Add a numerical expected-value case for the behavior you changed and run `go test ./...` and `go vet ./...`.

### Example of a financial regression test

In `cmd/planfi/calculator_test.go`, a household has $12,000 in liquid savings, $2,000 in monthly essential expenses, and $1,000 in monthly variable expenses. The expected crisis runway is $12,000 ÷ $2,000, or six months. The expected normal runway is $12,000 ÷ $3,000, or four months. The test runs the actual `invest calculate emergency-fund` command and checks both numeric results. Run it directly from the module root.

```sh
go test ./cmd/planfi -run '^TestEmergencyFundRunway$' -count=1
```

Tax figure changes also update a cited rule table and independently checked expectations. See the [tax and rental data guide](docs/data-sources.md) for the applicable files and commands.

## Data shipped with the source

The files in `examples/` are demonstration inputs. `internal/invest/examples.json` supplies the calculator examples and `testdata/forecast-history.jsonl` exercises synthetic projection cases across two calculation paths. `testdata/tax-conformance.json` contains expected statutory figures used to check the cited tax registry. The historical return series has its edition, license and derivation in [THIRD-PARTY-NOTICES](THIRD-PARTY-NOTICES). The bundled rental example is fictional. Keep household databases, downloaded vendor snapshots and real plan exports outside release inputs. Select distributable files through `release-files.txt`.

## Storage and release changes

Use the public `household.Store` contract for financial features. The application owns the logical records. `household/storetest` checks a candidate adapter, and `cmd/planfi/store_test.go` checks full household workflows. Set `PLANFI_TEST_POSTGRES` to a test server URL with permission to create disposable databases. [Storage guide](docs/storage.md)

SQLite schema upgrades are ordered SQL files in `internal/storage`. Preserve the previous migration files when adding a version and test opening an older database with synthetic records. For a new source file that belongs in the release, add its path to `release-files.txt`. Build distributions using the [release guide](docs/releases.md).

## Record a release note

Use a Git checkout for release maintenance. The standalone source ZIP contains the files needed to build and test the engine. The checkout also includes npm, Changesets and GitHub Actions configuration.

For a user-facing change, run `npm ci` and `npm run changeset`, select `planfi-cli`, and describe the change for both CLI and Go users. Commit the generated Markdown file alongside the implementation. For a calculation change, answer **“Could this upgrade change a user’s answer?”** in a `Calculation impact:` paragraph in the changeset body. Give the affected inputs, the previous and new results, and any migration. For an equivalent refactor, name the behavior and test that establish equivalence. Choose the bump using the [calculation compatibility policy](docs/releases.md#calculation-compatibility).

## Verify a financial decision against its rules

From the checkout or a release ZIP containing the suite, run:

```sh
python3 examples/financial-cases/check_conformance.py ./planfi --report evidence.json
```

Each case uses a fresh temporary household. The report identifies the executable by version and SHA-256, names the rule edition, and identifies mismatches by result field. A supported mismatch exits nonzero. The suite reports unsupported elections separately. It also verifies that a calendar with missing opening cash reports unknown balances. An insufficient-input result is counted separately from a fully determined answer.

The fixtures cover wash-sale timing and IRA basis, a household's inclusive allocation bands, the federal tax on a long-term gain, the Uniform Lifetime Table, and end-of-day cash settlement. The tax cases compare with independent Tax-Calculator outputs for the same synthetic filing units. The first-RMD cases compare January payment with deferral to April 1. They check the intervening December balance, both annual obligations, payment dates and incremental federal tax across a bracket boundary. [Run the RMD example](docs/invest-retirement-tax.md#defer-the-first-distribution-until-april-1)

Contributor CI runs the suite, intentionally corrupts a temporary expectation to prove the gate fails, and verifies the gain cases and the first-RMD bracket crossing with PSL Tax-Calculator 6.8.5. To reproduce the independent comparison in a checkout, install `taxcalc==6.8.5` in a disposable Python environment and run `python scripts/check-taxcalc-reference.py`. For the RMD comparison, both engines hold 2026 rules fixed and use the base standard deduction only. The reference excludes the additional aged standard deduction and senior deduction to isolate the modeled bracket calculation. The CLI bench and packaged smoke tests need only Python's standard library. All case inputs and authorities are in [the versioned fixtures](examples/financial-cases/planning-conformance.json).
