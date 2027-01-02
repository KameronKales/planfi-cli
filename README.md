# PlanFi

**The open-source, local-first financial & tax engine with an MCP server — so AI agents can run your household finances without hallucinating the math.**

MIT Licensed · Local SQLite (Zero Lock-In) · 1,146 Exact-Cent Conformance Tests · 268 Typed Operations · MCP + Go / TypeScript / Python SDKs

[Install](docs/install.md) · [Connect via MCP](#connect-to-claude-cursor-or-any-mcp-client) · [Browse Guides](docs/README.md) · [Releases](https://github.com/KameronKales/planfi-cli/releases) · [Try in Browser](https://planfi.app/articles/getting-started/quick-start/#first-result)

![PlanFi terminal demo comparing household projections](docs/assets/planfi-demo.gif)

---

## Why PlanFi?

Most financial tools force a bad tradeoff: pretty dashboards with no real tax engine, static calculators disconnected from your actual monthly books, or generic AI chats that hallucinate tax brackets and have no guardrails.

| | Generic AI Chat | Budgeting SaaS | Static Planners | **PlanFi** |
| --- | --- | --- | --- | --- |
| **Exact-cent deterministic math** | No (hallucinates rules) | Basic totals only | Projections only | **Yes (1,146 conformance tests)** |
| **Live monthly books + tax position** | No persistent ledger | Past spending only | Disconnected snapshots | **Unified ledger, close & tax engine** |
| **Safe AI delegation (MCP)** | Unrestricted chat | Cloud-locked / none | None | **Read-only default, diff-before-commit, standing auth** |
| **Data ownership** | Vendor cloud | Vendor cloud / paywall | Vendor cloud | **Local SQLite file you own (MIT)** |

PlanFi separates the **deterministic financial engine** from the **AI interface**: every dollar, tax rule, Roth conversion, safe-harbor check, and net-worth bridge is computed to the exact cent in Go, and missing data is flagged as `unknown` rather than guessed.

---

## 60-Second Quickstart

### 1. Install

**Homebrew (macOS / Linux)**

```sh
brew install KameronKales/tap/planfi
planfi demo
```

**Go (requires Go 1.26.5+)**

```sh
go install github.com/KameronKales/planfi-cli/cmd/planfi@latest
planfi demo
```

Or download a standalone binary ZIP for macOS, Linux, or Windows from [Releases](https://github.com/KameronKales/planfi-cli/releases) — no runtime dependencies required. [Full install guide](docs/install.md)

### 2. Connect to Claude, Cursor, or any MCP client

`planfi mcp` runs an offline stdio MCP server directly over your local household SQLite file. By default it opens **read-only** (`mode=ro`) and only allows staging diff-before-commit proposals — nothing touches your canonical books without your approval.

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

Need stricter boundaries or delegated autonomy?
- **Role-scoped privacy ceiling:** Add `"--max-view-scope", "cpa"` (or `spouse`, `estate_attorney`, `executor`) or `"--visibility-policy", "policy.json"` so an AI agent literally cannot see redacted accounts.
- **Standing-authorization guardrail:** Add `"--standing-auth", "--actor", "bookkeeper"` to let an agent run routine monthly closes within exact-cent materiality limits while blocking high-risk or out-of-policy writes.

[Full MCP & agent integration guide](docs/integration.md#connect-an-ai-assistant-over-mcp-planfi-mcp)

### 3. Run a deterministic decision in the terminal

No setup or database required for standalone calculations:

```sh
# 12-month net worth forecast (returns exact-cent JSON rows)
planfi invest example plan | planfi --json ops forecast

# See the exact day a bill sends checking below your reserve
planfi demo budget -payday 3
```

---

## What PlanFi Does

- **Autonomous Monthly Close & Standing Authorizations:** Define standing rules for what an agent can close or reconcile on its own vs. what requires your sign-off. Close months idempotently, generate grounded monthly summaries, and run immutable cascading restatements when late statements arrive. [Autonomous close walkthrough](docs/walkthroughs/autonomous-close.md)
- **Year-Round Tax Position & Planning:** Track realized gains/losses, W-2/1099 withholding, quarterly estimated tax payments, IRS §6654 safe-harbor pacing, private-business Schedule K-1s, Roth conversions, tax-loss harvesting, charitable giving, and federal + state (FL/MA) rules in exact cents. [Tax-year position guide](docs/tax-year-position.md)
- **Whole-Household Reconciliation & Document Proof:** Reconcile bank, card, brokerage, loan, payroll, real-estate, insurance, and alternative-asset records into one canonical household ledger — with field-level provenance linking every figure back to its source statement or receipt. [Reconciliation walkthrough](docs/walkthroughs/household-reconciliation.md) · [Evidence intake](docs/walkthroughs/field-level-evidence-intake.md)
- **Spouse, CPA & Attorney Packets:** Export role-scoped household graphs and packets tailored to your spouse, CPA, estate attorney, or insurance broker — showing exactly what they need and redacting everything else. [ViewScope & packets walkthrough](docs/walkthroughs/view-scope-graph-packets.md)
- **Local-First & Auditable by Design:** Everything lives in a single SQLite file you control (or PostgreSQL via `PLANFI_DB`), with immutable revision envelopes, bi-temporal as-of replay, and encrypted backup/restore. [Storage & backups](docs/storage.md)

---

## Explore Planning Decisions

All commands below run offline with bundled example payloads:

| Question | Command | What to look for |
| --- | --- | --- |
| Which account covers rent? | `planfi budget example account-cash \| planfi --json ops project-account-cash` | Checking drops $500.07 below zero while household cash stays at $1,499.93. [Cash calendar](docs/cash-calendar.md#will-the-account-paying-rent-have-enough-cash) |
| Will rent clear before payday? | `planfi demo budget`, then `planfi demo budget -payday 3` | Both close January at $1,300, but the later payday triggers a −$200 breach for ten days. [Reserve breaches](docs/cash-calendar.md) |
| Can two spouses retire in different years? | `planfi ops example staggered-retirement \| planfi --json ops forecast-summary` | Shifting the second retirement from 65 to 66 funds all 396 months. [Staggered retirement](docs/staggered-retirement.md) |
| How does an IRA RMD flow through tax & cash? | `planfi ops example household-rmd \| planfi --json ops forecast` | Trace a $10,000 January distribution through federal tax, spending, and cash deposit. [Retirement tax](docs/invest-retirement-tax.md#fund-retirement-spending-with-required-distributions) |
| Can the household afford a financed purchase? | `planfi ops example retire-and-buy \| planfi --json ops forecast` | Follow the down payment, new asset, and first loan payment across rows. [Worked financial cases](docs/financial-cases.md) |
| How much to invest monthly for a goal? | `planfi invest example investment-target \| planfi --json ops investment-target` | Exact monthly contribution required to hit a target balance. [Savings goal](docs/invest.md#how-much-should-i-invest-each-month) |

---

## SDKs & Developer Integration

Every one of PlanFi's 268 operations ships with Draft 2020-12 JSON Schemas, deterministic examples, and zero-dependency typed clients:

| Target | Start here | Docs |
| --- | --- | --- |
| **AI Agents (MCP)** | `planfi --db household.sqlite mcp` | [MCP Integration](docs/integration.md#connect-an-ai-assistant-over-mcp-planfi-mcp) |
| **Go (In-Process)** | `planning.Forecast(ctx, plan, 12)` | [Go Contracts](docs/operations.md) |
| **Go (Wire SDK)** | `github.com/KameronKales/planfi-cli/sdk/go` | [Go SDK](sdk/go/README.md) |
| **TypeScript** | `planfi ops typescript -all` | [TypeScript SDK](sdk/typescript/README.md) |
| **Python** | `planfi ops python -all` | [Python SDK](sdk/python/README.md) |
| **Any Language (CLI)** | `planfi --json ops <name>` | [Integration Guide](docs/integration.md) |

---

## Data, Assumptions & License

- **Coverage:** Long-term projections use USD and versioned U.S. federal (plus opt-in state) tax and retirement rules shipped with the binary. Native-currency [household reporting](docs/household-currency.md) and [security performance](docs/security-report-currency.md) translate marks on their effective dates. [Data sources & scope](docs/data-sources.md)
- **Market Data:** Supply security prices manually, from files, or via a quote provider such as Alpaca. [Market data](docs/market-data.md)
- **Persistence:** Standalone ops take JSON on stdin; saved households use local SQLite by default, PostgreSQL via `PLANFI_DB`, or a custom Go store. [Storage](docs/storage.md) · [Offline guides (`planfi guide start`)](docs/README.md)

PlanFi is **MIT-licensed**. [License](LICENSE) · [Third-party notices](THIRD-PARTY-NOTICES) · [Contributing](CONTRIBUTING.md) · [Verify a release](docs/releases.md)
