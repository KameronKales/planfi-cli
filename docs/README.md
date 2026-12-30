# Your first session

These examples use `planfi` on your PATH. If you extracted a ZIP, open a terminal in the extracted folder and use `./planfi` on macOS or Linux, or `.\planfi.exe` in Windows PowerShell. Run `planfi version` to check the installation. [Install guide](install.md)

Run `planfi help invest` or `planfi help budget` to browse commands. For one task, try `planfi help ops forecast` or `planfi invest help calculate`. They show usage without opening a household. In a terminal, bare `planfi invest` and `planfi budget` start guided sessions. With empty redirected input, they display the command directory.

Building an app? Run `planfi guide integration` or open the [installed CLI walkthrough](integration.md#check-the-installed-cli) to choose an operation and distinguish missing household evidence from a known zero.

## Get a result with the binary alone

Run the sample plan through the application interface. This pipeline works in a POSIX shell and in Windows PowerShell when `planfi` is on your PATH.

```sh
planfi invest example plan | planfi --json ops forecast
```

The sample opens with $25,000 in stocks and $5,000 in cash. It invests $300 and deposits $100 into cash each month. Look up the following rows in the response.

| Field | Expected USD amount | Meaning |
| --- | ---: | --- |
| `result[0].netWorth.amount` | `"30000.00"` | Opening household balance |
| `result[6].netWorth.amount` | `"33061.99"` | Balance after six months |
| `result[12].netWorth.amount` | `"36187.26"` | $30,000 opening balance + $4,800 deposits + $1,387.26 modeled growth |

To see what another $200 a month changes, set `stocks.monthlyContribution.amount` to `"500.00"`. Month 12 becomes `"38641.78"`. The online guide supplies both plan files and their complete JSON responses. From the binary, run `planfi guide integration` for the file workflow, error handling and code examples. [Explore the first forecast](https://planfi.app/articles/getting-started/quick-start/#first-result)

## Will cash cover rent before payday?

```sh
planfi demo budget
planfi demo budget -payday 3
```

The sample starts January with $1,000. Rent of $1,200 posts on January 5. A single $1,500 paycheck arrives on January 15. Cash ends rent day at −$200 even though the month closes at $1,300. The second command moves payday to January 3. Rent day then ends at $1,300. These are end-of-day balances for the entered items. The example includes no other spending or overdraft fees.

## What changes if I invest another $200 a month?

```sh
planfi demo
planfi demo -extra 100
```

The first projection compares $300 and $500 in monthly stock contributions for the same sample household. The ten-year difference is $30,873 in today’s dollars. Halving the extra contribution gives a difference of $15,436, rounded to whole dollars. Both scenarios assume 5% annual stock growth and 1% cash growth. Run `planfi invest example plan` to inspect the plan. Piping its output to `planfi --json ops forecast` projects the first 12 months with the same assumptions.

## Can two people retire in different years?

Run `planfi ops example staggered-retirement | planfi --json ops forecast-summary` to test an early stock loss, bridge premiums and delayed Social Security. Run `planfi guide staggered-retirement` for the inputs, monthly funding and alternative retirement dates.

## Start your own plan

| Start with | Have these numbers ready | Your first result |
| --- | --- | --- |
| `planfi budget` | Cash balance at the start of a date, a paycheck amount and date, and one upcoming bill | Choose **Add income** and **Add bill**, then **Show month** to see projected closing cash. |
| `planfi invest` | Current and retirement ages, cash and brokerage balances, monthly savings, spending and return assumptions | The guided setup saves a baseline and prints a projection. Reopen it with the same command. |

The demos above run in memory. Choose a separate database to try the guided workflows with invented amounts. For example, run `planfi --db practice.sqlite budget` from a writable directory. Continue using `--db practice.sqlite` to reopen that practice household. For your normal household, run `planfi data list` to see the default database path. [Storage guide](storage.md)

## Choose your next step

- **Explore a saved plan.** Run `planfi guide invest` for scenario comparisons or `planfi guide budget` for cash-flow forecasts.
- **Use the engine from code.** Run `planfi ops example | planfi --json ops forecast`. The sample returns an opening net worth of $30,000.00. Each amount includes its currency and decimal string. [Developer quickstart](integration.md)
- **Try a household decision.** Run `planfi ops examples` for synthetic forecasts or `planfi guide integration` to compare two retirement spending levels after a financed car purchase. [Compare two retirement plans](integration.md#compare-two-retirement-plans-from-the-binary)
- **Find a command.** Run `planfi invest help`, `planfi budget help save-entry`, or `planfi guide`. Every guide listed by the last command is included in the binary.

## Try both apps together

Follow a single cash balance through a Budget forecast, an Invest scenario and a saved monthly review. The walkthrough uses a separate practice file and shows the exact balances to expect before and after unlinking. Run `planfi guide walkthrough` offline. [Follow one cash balance](walkthrough.md)

## Find a guide by task

| Looking for | Read |
| --- | --- |
| A download, upgrade or PATH help | [Installation](install.md) |
| Forecasts, scenarios or historical withdrawals | [Invest](invest.md) · [Retirement, Social Security, healthcare and tax](invest-retirement-tax.md) · [Roth, workplace 401(k) and HSA](invest-roth-workplace.md) · [Specialist calculators](invest-calculators.md) · [Choose a calculation](scenario-guide.md) |
| Bill timing, cards or monthly reconciliation | [Budget](budget.md) · [Daily cash calendar](cash-calendar.md) |
| Brokerage balances, lots, tax-loss harvesting or transfers | [Accounts and transfers](accounts.md) · [Brokerage lots and performance](invest-brokerage.md) |
| A check-in you can reproduce | [Monthly reviews](review.md) |
| In-process Go calls, contract fields and compatibility | [Planning operations](operations.md) · [Forecast and tax operations](operations-forecasts.md) · [Budget and envelope operations](operations-budget.md) · [Brokerage and loan operations](operations-brokerage.md) · [Upgrade an older integration](upgrading.md) |
| A subprocess example and the JSON contract | [App integration](integration.md) · [Multi-domain household sync](household-sync.md) |
| Data provenance, providers or updates | [Data sources](data-sources.md) · [Market data](market-data.md) |
| Moving a household, encrypted continuity bundles, or verifying a build | [Storage and backups](storage.md) · [Encrypted continuity bundles](continuity-bundle.md) · [Releases](releases.md) |
| Product direction, ranked pillars and prioritization | [Product North Star](mission.md) |
| Agent-first architecture, composability and trust boundaries | [Agent-First Architectural Principles](architecture-principles.md) |
| Canonical package ownership, domain map and trust boundaries | [Domain Map & Trust Boundaries](architecture-map.md) |
| Architectural cohesion baseline, capability boundaries and queued-spec checklists | [Architectural Cohesion Audit & Queued-Spec Redesign Guide](architecture-cohesion.md) |
| Phased architecture-gate rollout, migration conflict audit and enrollment policy | [Architecture-Gate Rollout & Conflict Audit](factory-rollout.md) |
| Evidence-bound review/CI escalation, `/resume` epochs and P0 deadlock diagnostics | [Evidence-Bound Factory Escalation & Operator Guide](factory-escalation.md) |
| Bounded work-item retries, fail-closed diagnostic logs and full-stage P0 preemption | [Bounded Work-Item Retries, Diagnostic Retention & P0 Preemption Guide](factory-retry-recovery.md) |
| Architectural rework, contract churn, gate latency and ADR-0000 Trigger #3 telemetry | [Architectural Rework, Contract Churn & Gate Latency Metrics Guide](factory-arch-metrics.md) |

[Verify six worked financial cases](financial-cases.md) · [Try the developer integration exercise](developer-trial.md)

Developers can use the [scenario guide](scenario-guide.md) to choose an operation, inspect its machine-readable contract and validate a plan before forecasting. Run `planfi guide scenario-guide` to read it offline.

### Recover from an unfamiliar command name

A close spelling such as `planfi invest calculate tax-lot` suggests `planfi invest calculate tax-lots`. You decide whether to run the suggestion. For the full working example, run `planfi invest example tax-lots | planfi --json invest calculate tax-lots -`. Specialist calculators appear in `planfi invest calculators`. Typed application operations such as `investment-target` appear in `planfi ops catalog`. Run `planfi help ops investment-target` to get its example and schema command.
