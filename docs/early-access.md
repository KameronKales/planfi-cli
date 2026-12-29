# Getting Started with PlanFi (Pre-v1 Preview vs. v1)

PlanFi has not cut a public `v1` release yet and the repository is currently private. Use this guide to build and run the latest `main` today in **CLI, TypeScript, Go, or with an AI coding agent**, and see how each step simplifies once `v1` ships.

## At a glance: Today vs. v1

| Step | Today (Pre-v1 / Private Repo) | Once v1 Ships |
| --- | --- | --- |
| **Install binary** | Clone `main` + `go build -o planfi ./cmd/planfi` | `brew install KameronKales/tap/planfi`, Release ZIP, or `go install ...@latest` |
| **Update to latest** | `git pull && go build -o planfi ./cmd/planfi` | `brew upgrade planfi` or download new Release ZIP |
| **Use from TypeScript** | Put built `planfi` on `PATH` (or set `PLANFI_BIN`), use offline SDK or `spawn` wrapper | Same—`planfi` is already on `PATH` |
| **Use from Go** | Local `replace` in `go.mod` (or `GOPRIVATE` + `@main`) | `go get github.com/KameronKales/planfi-cli/planning` |
| **AI agent onboarding** | Build `planfi` onto `PATH` first, then paste the agent prompt | Paste the agent prompt directly (agent auto-installs `planfi`) |

> **Why not `go install ...@latest` or a Release ZIP today?**
> Go’s `@latest` resolves to the latest git tag rather than `main`, and private repos require `GOPRIVATE` and git credential configuration. Cloning `main` and running `go build` gives you every latest commit and operation.

## 1. Build the latest binary (today)

**Prerequisite:** Go **1.26.5+** (`go version` to check).

```sh
git clone https://github.com/KameronKales/planfi-cli.git
cd planfi-cli
go build -o planfi ./cmd/planfi
```

Put the binary on your `PATH` so scripts, SDKs, and coding agents find it automatically:

```sh
# Option A: current terminal session
export PATH="$PWD:$PATH"

# Option B: globally on macOS/Linux
sudo cp ./planfi /usr/local/bin/planfi
```

**10-second smoke test:**

```sh
planfi version
planfi demo
planfi invest example plan | planfi --json ops forecast
```

Month 12 `netWorth` should be `{"currency":"USD","amount":"36187.26"}`.

## 2. Build in TypeScript / Node (Node 22+)

Generate exact TypeScript declarations directly from your built binary:

```sh
planfi ops typescript -domain forecast > planfi-forecast.d.ts
planfi ops typescript -domain budget   > planfi-budget.d.ts
```

Install the zero-dependency offline client from your local checkout:

```sh
npm install --offline /path/to/planfi-cli/sdk/typescript
```

```ts
import { PlanFiClient } from 'planfi-client';

const client = new PlanFiClient({
  binary: process.env.PLANFI_BIN ?? 'planfi',
  db: './demo-household.sqlite',
});
```

Run the SDK’s built-in end-to-end check against your binary:

```sh
node sdk/typescript/test_client.ts ./planfi
```

Once `v1` ships, you will not need a local `planfi-cli` checkout for `planfi`—install the binary via Homebrew or a Release ZIP and generate types with `planfi ops typescript`.

## 3. Build in Go

**Today (pointing at your local checkout of `main`):**

In your application’s `go.mod`, add a `replace` directive pointing to your local clone:

```go
module my-app

go 1.26.5

require github.com/KameronKales/planfi-cli v0.0.0

replace github.com/KameronKales/planfi-cli => ../planfi-cli
```

Then import `github.com/KameronKales/planfi-cli/planning` in-process:

```go
rows, err := planning.Forecast(ctx, plan, 12)
```

To run a complete Go library example inside the repo:

```sh
go run ./examples/go-household
```

**Once `v1` ships:** remove the `replace` line and run `go get github.com/KameronKales/planfi-cli/planning`.

## 4. Point an AI agent at PlanFi

Once your locally built `planfi` is on `PATH`, open a fresh project directory and paste this prompt into Claude Code, Cursor, Codex, or Antigravity:

> Read https://planfi.app/agent-quickstart.md and build me a local Personal Financial War Room backed 100% by the real `planfi` binary and a scratch SQLite database (`./demo-household.sqlite`). Include the global "Naive Math vs. PlanFi" toggle, "Show Engine Receipt" drawers on every card, and verify the rendered numbers match `planfi --json` to the exact cent.

- **Today:** Because `planfi` is already on `PATH`, the agent skips Step 1’s Homebrew/`go install` fallback and uses your latest `main` build directly.
- **Once `v1` ships:** Anyone can paste that prompt on a fresh machine with zero prior setup and the agent installs `planfi` automatically.

## 5. Stay up to date

- **Today:** `cd /path/to/planfi-cli && git pull && go build -o planfi ./cmd/planfi`
- **Once `v1` ships:** `brew update && brew upgrade planfi` (or download the latest Release ZIP).
