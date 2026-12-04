---
name: planfi-dependency-hygiene
description: Maintain PlanFi's Go toolchain, module dependencies, npm devDependencies, third-party notices, optional build tags and cross-release replay continuity. Use when upgrading go.mod or package.json, bumping the Go version, updating embedded historical datasets or running periodic maintenance.
---

# Maintain PlanFi dependencies, build tags and replay continuity

Keep dependency upgrades isolated from feature and statutory tax-rule changes so regressions are easy to attribute.

## Maintenance checklist

1. **Audit dependencies and notices:**
   - Review `go.mod`, `go.sum`, `package.json` and `package-lock.json` for outdated or vulnerable packages (including `modernc.org/sqlite`, `github.com/lib/pq` and `github.com/google/jsonschema-go`).
   - Run `go mod tidy` and verify no unintended transitive dependencies were added.
   - Check `THIRD-PARTY-NOTICES` whenever a runtime dependency or embedded dataset edition changes, confirming redistribution terms and attribution stay accurate.
2. **Verify Go toolchain floor and docs:**
   - If the `go` directive in `go.mod` changes, update the documented minimum Go version in `docs/install.md` and `docs/operations.md`, and verify CI workflows in `.github/workflows/` match.
3. **Exercise optional build tags and binary footprint:**
   - Build both the standard binary (`go build -o /tmp/planfi-std ./cmd/planfi`) and the SQLite-free binary (`go build -tags planfi_nosqlite -o /tmp/planfi-nosqlite ./cmd/planfi`).
   - Compare binary sizes against the previous release and flag unexpected growth.
4. **Verify tests, storage and replay continuity:**
   - Run `go test ./...`, `go vet ./...` and `go test -race ./internal/storage ./household/... ./planning`.
   - Run `python3 scripts/package-release.py --check-sources`.
   - Verify that frozen forecast receipts and saved reviews captured under prior releases replay cleanly (or return `incompatible_version` only where documented).

## Output

Record upgraded package versions, binary size delta, `planfi_nosqlite` build result, notice updates and test evidence in the PR and Changeset.
