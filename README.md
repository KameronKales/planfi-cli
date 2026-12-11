# PlanFi

Build financial planning into your app. PlanFi projects household cash, investments, debt and retirement spending month by month. Budget can also show the day a bill sends cash below a reserve. Run it locally as a single executable or import the typed Go library.

[Try a forecast in your browser](https://planfi.app/articles/getting-started/quick-start/#first-result) · [Install PlanFi](docs/install.md) · [Integrate the engine](docs/integration.md) · [Browse the guides](docs/README.md)

**Building an integration with a coding agent?** Start with the [installed CLI contract and a disposable household](docs/integration.md#check-the-installed-cli). The walkthrough shows how to discover Budget and Invest operations, check read/write access and handle incomplete results.

## Your first forecast

A fictional household starts with $25,000 invested and $5,000 in cash. Each month it invests $300 and saves $100 in cash. With 5% annual stock growth and 1% cash growth, how much does it have in a year?

[![One-year forecast. The $30,000 opening balance, $4,800 of deposits and $1,387.26 of modeled growth produce $36,187.26.](docs/assets/first-forecast.png)](https://planfi.app/articles/getting-started/quick-start/#first-result)

**Run it with just the binary.** During the private preview, collaborators can sign in to GitHub and download the ZIP for their platform. Extract it and open a terminal in that directory. [Release downloads](https://github.com/KameronKales/planfi-cli/releases) · [Homebrew and Go installation](docs/install.md)

**macOS or Linux**

```sh
./planfi invest example plan | ./planfi --json ops forecast
```

**Windows PowerShell**

```powershell
.\planfi.exe invest example plan | .\planfi.exe --json ops forecast
```

The JSON response has 13 rows. Row 0 is the opening balance. At month 12, `result[12].netWorth` is `{"currency":"USD","amount":"36187.26"}`. This standalone forecast works offline without setting up Budget, storage or a quote provider.

**Change one assumption.** Increase `stocks.monthlyContribution.amount` from `"300.00"` to `"500.00"`. Ending net worth rises to **$38,641.78**. Of the $2,454.52 difference, $2,400 comes from extra deposits. Choose either contribution in the public quickstart to download its exact plan and response. [Compare the two plans](https://planfi.app/articles/getting-started/quick-start/#first-result)

## Choose how to use PlanFi

| You’re building | Start here | What you get |
| --- | --- | --- |
| A Go application | `planning.Forecast(ctx, plan, 12)` | Typed monthly rows in your process. Read `rows[12].NetWorth` after checking the error. [Go contracts](docs/operations.md) |
| A TypeScript or Python integration | `planfi ops typescript -all` or `planfi ops python forecast` | Generate typed operation declarations and call `planfi --json ops` with the bundled thin clients. [TypeScript SDK](sdk/typescript/README.md) · [Python SDK](sdk/python/README.md) |
| An app in Python, Node or another language | `planfi --json ops forecast` | Send the same plan on stdin. Check the exit status, then read the response on stdout. [CLI walkthrough](docs/walkthroughs/forecast.md) · [Integration guide](docs/integration.md) |
| A local household plan | `planfi invest` or `planfi budget` | Guided setup and saved scenarios. Run `planfi` for the welcome menu or `planfi guide start` for the offline guide. [First session](docs/README.md) |
| A monthly savings target | `planfi invest example investment-target \| planfi --json ops investment-target` | Find the monthly deposit required for a dollar goal. [Savings goal example](docs/invest.md#how-much-should-i-invest-each-month) |
| A single financial calculator | `planfi invest example mortgage-prepay` | Inspect inputs before calling a specialist. [Browse the calculators and their examples](https://planfi.app/tools/) |

The table uses `planfi` on your PATH. In the extracted folder, use `./planfi` or `.\planfi.exe`.

## Explore a planning decision

| Question | Try it | What to look for |
| --- | --- | --- |
| Which account will cover rent? | `planfi budget example account-cash \| planfi --json ops project-account-cash` | Checking goes $500.07 below zero while the household still has $1,499.93. Compare transfer dates and see how much can be spent through month-end. [Account cash forecasts](docs/cash-calendar.md#will-the-account-paying-rent-have-enough-cash) |
| Will rent clear before payday? | `planfi demo budget`, then `planfi demo budget -payday 3` | January closes at $1,300 in both cases. Before the later payday, cash falls to −$200 for ten days. [Daily cash and reserve breaches](docs/cash-calendar.md) |
| Can two people retire in different years? | `planfi ops example staggered-retirement \| planfi --json ops forecast-summary` | In this 33-year scenario, moving the second retirement from 65 to 66 funds all 396 months. [Inputs and ten alternatives](docs/staggered-retirement.md) |
| Where does a required IRA distribution go? | `planfi ops example household-rmd \| planfi --json ops forecast` | Follow a $10,000 January distribution through federal tax, spending and a cash deposit. [Reconcile the household ledger](docs/invest-retirement-tax.md#fund-retirement-spending-with-required-distributions) |
| How do saving and early retirement draws change each spouse’s first RMD? | `planfi ops example retirement-account-lifecycle \| planfi --json ops forecast` | See each owner’s deposits, voluntary withdrawals and required distributions in one monthly forecast. [Follow two accounts into retirement](docs/invest-retirement-tax.md#project-contributions-withdrawals-and-each-owners-first-rmd) |
| Does the order of market returns matter? | Reverse a 20% loss and a 25% gain with $1,000 monthly withdrawals. | The loss-first path leaves $5,377.86 less after two years. [Download and replay both paths](https://planfi.app/articles/your-fire-number-backtested#return-sequence) |
| Can the household afford a financed purchase? | `planfi ops example retire-and-buy \| planfi --json ops forecast` | Follow the down payment, the new asset, and the first loan payment in separate rows. [Six worked financial cases](docs/financial-cases.md) |

For long-term savings, `planfi demo` compares two monthly contributions over ten years. [Watch the terminal demo](docs/assets/planfi-demo.gif) · [Find another scenario](docs/scenario-guide.md)

## Data, assumptions and storage

- **Coverage.** Long-term projections use USD and U.S. tax and retirement rules. On builds with the relevant operations, [household reporting](docs/household-currency.md) values native accounts and spending in a chosen currency, and [security performance](docs/security-report-currency.md) translates USD statement marks and settlements on their effective dates. Historical returns and versioned tax rules ship with the binary. Historical backtests count complete overlapping market windows. [Calculation scope and data sources](docs/data-sources.md) · [Historical spending tests](docs/invest.md#calculators-and-retirement-backtests)
- **Prices and rentals.** Supply individual security prices manually, from a file or through a quote provider such as Alpaca. The bundled rental example is fictional. [Providers and updates](docs/market-data.md)
- **Persistence.** Standalone forecasts take a plan as input. Saved households use SQLite by default, PostgreSQL via `PLANFI_DB`, or a store supplied by your Go app. Invest uses Budget cash only when you explicitly copy or link a month. [Storage](docs/storage.md) · [Investment account inventory](docs/invest-brokerage.md#where-are-our-investment-accounts-held) · [Accounts and transfers](docs/accounts.md) · [Saved reviews](docs/review.md)

PlanFi code is MIT-licensed. Bundled data and dependencies carry their own notices. [License](LICENSE) · [Third-party notices](THIRD-PARTY-NOTICES) · [Contribute a calculation](CONTRIBUTING.md) · [Verify a release](docs/releases.md)
