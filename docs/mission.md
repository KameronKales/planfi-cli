# PlanFi Product North Star

PlanFi is the central, local-first financial brain for families and open-source builders—one offline binary and Go library uniting daily cash reality with exact-cent multi-decade planning.

Run `planfi guide mission` to read this guide offline from any installed binary.

## Mission Pillars (Ranked Priority)

Every proposed feature, research brief, and product specification must advance at least one of the four ranked pillars below.

### 1. Trustworthy Daily Cash & Statement Ingestion

Messy real-world bank/brokerage CSV & OFX imports, reconciliation, categorization, bill variance, and multi-currency tracking that families can rely on every week without manual spreadsheet cleanup.

Related guides: [Budget](budget.md) · [Bank reconciliation](bank-reconciliation.md) · [Card register](card-register.md) · [Accounts and transfers](accounts.md) · [Household currency](household-currency.md)

### 2. Unified Family Tax & Retirement Brain

Exact-cent, versioned federal/state tax rules, retirement drawdown, Roth conversions, RMDs, Social Security, equity comp, real estate, and debt decisions sharing one canonical engine.

Related guides: [Invest](invest.md) · [Retirement, Social Security, healthcare and tax](invest-retirement-tax.md) · [Roth, workplace 401(k) and HSA](invest-roth-workplace.md) · [Brokerage lots and performance](invest-brokerage.md)

### 3. Effortless Family Review & Ecosystem Integration

Phone-readable digests (`planfi review --html`), DB-native `household-opportunity-brief`, offline `planfi mcp`, and rock-solid Go/TypeScript/Python SDKs.

Related guides: [Monthly reviews](review.md) · [App integration](integration.md) · [Planning operations](operations.md)

### 4. Open-Source Durability & Zero-Data-Loss Trust

Backward-compatible SQLite/PostgreSQL upgrades, deterministic replayable receipts, bounded parsers, and fast local-first performance.

Related guides: [Storage and backups](storage.md) · [Data sources](data-sources.md) · [Releases](releases.md)

## Architectural North Star

PlanFi builds agent-first, composable, local-first primitives—not hardcoded role presets or competitor-UI clones. Every new capability must stay discoverable offline, preserve canonical engine ownership, separate policy from mechanism, and enforce explicit trust boundaries without weakening exact-cent financial correctness or data safety.

Read [Agent-First Architectural Principles](architecture-principles.md) (`planfi guide architecture-principles`) for the eight normative principles, concrete repository examples and counterexamples, and ADR alignment.

## Explicit Anti-Goals

PlanFi explicitly rejects capabilities that pull against its core mission:

- **No cloud lock-in**: Never require hosted accounts, mandatory SaaS sync, or proprietary external services for core household workflows.
- **No unverified financial approximations**: Never ship silent float rounding, undocumented tax shortcuts, or unverified calculation claims without independent derivation and cited authority.
- **No niche calculator bloat disconnected from household workflows**: Avoid standalone edge-case calculators that do not integrate with a household's cash, accounts, scenarios, or review loop.

## Prioritization Tie-Breakers

When two candidate opportunities or tickets compete for implementation capacity, apply these rules in order:

1. **Correctness, security, and data-safety preempt feature intake**: Data-loss, security, or financial correctness regressions (Pillar 4 and Pillar 2 integrity) always preempt new feature work regardless of pillar rank.
2. **Prefer higher-ranked pillars**: Between healthy candidates, prefer Pillar 1 > Pillar 2 > Pillar 3 > Pillar 4.
3. **Remove recurring friction before adding net-new surface area**: Within or across pillars, prefer eliminating weekly or monthly friction in existing household workflows over introducing niche standalone operations.
4. **Unify and reuse canonical household data**: Prefer changes that reuse existing household records, storage adapters, and canonical engine calculations over disconnected helpers.
5. **Defer explicitly when the bar is not met**: Record "keep current behavior" or "defer" when a candidate violates an anti-goal or fails to beat lower-friction improvements to higher-priority pillars.
