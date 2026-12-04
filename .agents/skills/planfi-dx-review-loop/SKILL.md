---
name: planfi-dx-review-loop
description: Run an iterative developer and agent experience review of the PlanFi CLI, Go library and documentation, verify fixes from the latest release, and file factory-ready GitHub issues. Use after a new release or when auditing how a new developer or coding agent builds on PlanFi.
---

# Run a PlanFi developer and agent DX review loop

Use this skill to audit how a new developer or coding agent experiences PlanFi when building a financial planning application on top of the CLI and Go library, and to turn verified friction into self-contained GitHub issues ready for autonomous implementation.

Start from the latest release (`git pull --ff-only`, build `./planfi` into a temporary directory, and record `planfi version`, `go version` and OS/arch). Never use a real household database; put every temporary binary, SQLite file and external Go trial module in a fresh directory and clean it up afterward.

## Loop stages

| Stage | What to do | What to record |
| --- | --- | --- |
| 1. Verify prior release | Check `CHANGELOG.md` and recent commits/PRs from the previous loop. Exercise every newly landed CLI operation, Go method, schema flag, error pointer and doc page with synthetic inputs. | Pass/fail table with exact observed values, schema sizes, error codes and JSON Pointers. |
| 2. Rehearse CLI & agent discovery | In a fresh directory, follow `README.md`, `docs/integration.md` and `docs/developer-trial.md`. Run `planfi --json ops catalog`, `ops schema` (default and `-compact`), `ops examples`, and error-recovery cases (stale revision, bad currency/precision, unknown fields). | Catalog count/byte size, schema token weight, first point of friction, missing operations or confusing defaults. |
| 3. Rehearse Go library ergonomics | Inspect `go doc ./planning`, `go doc ./planning.Household`, `go doc .`, `go doc ./household` and `go doc ./quotes`. Build an external consumer module with `go mod edit -replace` and run `go run ./examples/go-household` plus `.agents/skills/planfi-model-audit/scripts/check_models.py`. | Package doc clarity, Go toolchain floor (`go.mod`), return-type consistency across methods, and money/observation ergonomics. |
| 4. Audit docs & contracts | Cross-check `docs/operations.md`, `docs/install.md`, `docs/integration.md` and `docs/upgrading.md` against `cli/ops.go` and `cli/ops_schema.go`. Verify every claimed gap directly in source before proposing a change. | Exact file paths, line numbers and symbol names for every verified gap or drift item. |
| 5. File factory-ready issues | Group findings into 3–5 independent, high-leverage GitHub issues (`gh issue create`) after user confirmation. Each issue must be self-contained so an autonomous agent can ship it without this conversation. | Issue numbers, URLs and labels. |

## Issue quality bar for autonomous agents

Before creating an issue, inspect the owning Go files (`cli/ops.go`, `cli/ops_schema.go`, `planning/`, `docs/`) so no assumption contradicts the current codebase. Every issue body must include:

- **Problem:** Concrete developer or agent friction with observed measurements (e.g., byte counts, operation counts, exact error output).
- **Proposed Solution:** Scoped contract (Go signatures, CLI `ops` names/flags, JSON request/result shapes, `planning.USD` / `Observation[T]` / `error.pointer` rules) and backward-compatibility constraints (`apiVersion: 1`).
- **Key Files:** Exact verified file paths and symbol names.
- **Acceptance Criteria:** Numbered or checkboxed observable outcomes covering happy path, edge/error cases, tests, docs, `release-files.txt` (if adding files) and `.changeset/`.
- **Verification:** Exact runnable commands from `AGENTS.md` (`go test ./...`, `go vet ./...`, focused `TestTypedOperationsWire` / `TestOperationContracts`, and CLI smoke commands).

When the next release lands, restart at Stage 1 against the new tag to verify the previous issues and surface the next tier of developer and agent friction.
