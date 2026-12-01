# PlanFi CLI

## 0.1.0-rc.10

### Patch Changes

- 797efa3: Document how to pin the calculation engine, reproduce a saved result and interpret calculation changes in future releases. The release workflow keeps the documented Go install pin in sync. Calculation changes now require an impact note on the core engine paths.

## 0.1.0-rc.9

### Minor Changes

- 47523a1: Run Budget, Invest, reviews and data commands on PostgreSQL or the existing SQLite file. Go applications can inject any transactional household store, test an adapter against the public contract, and build the CLI with their own URL scheme. Build applications with the `planfi_nosqlite` tag to omit the SQLite driver entirely. Copy a household between stores in one destination transaction.

## 0.1.0-rc.8

### Patch Changes

- 07dfe0f: Embed forecasts, monthly budgets and dated reviews directly in Go or use the same types via `planfi --json ops`. Monetary inputs and results carry USD and exact decimal amounts. Budget distinguishes unknown balances from known zero. Includes runnable Go and Python examples and an offline operations guide.

## 0.1.0-rc.7

### Patch Changes

- a1742aa: Try rent and payday scenarios in memory with `planfi demo budget`, read the guides offline with `planfi guide`, and run a complete Python forecast example from the release archive.

## 0.1.0-rc.6

### Patch Changes

- d21b155: Install PlanFi with Homebrew or directly with Go. Run `planfi demo` to compare two ten-year savings projections on a sample household, or use `--json` to read the same result from an application.

## 0.1.0-rc.5

### Patch Changes

- da746e0: Distribute the standalone Invest and Budget CLI for macOS, Linux, and Windows through GitHub Releases, with matching source and SHA-256 checksums.

## 0.1.0-rc.4

Local release candidate for the standalone Invest and Budget CLI with guided sessions and a versioned JSON interface.
