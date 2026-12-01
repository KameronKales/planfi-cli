# PlanFi

A local financial planning engine for two questions that run on different clocks: **will the rent clear before payday, and what will today’s savings change in ten years?** Use PlanFi in a terminal or call it from your own app. One Go executable includes Budget, Invest, historical returns and a versioned JSON interface.

[Get PlanFi](https://github.com/KameronKales/planfi-cli/releases) · [First session](docs/README.md) · [Developer quickstart](docs/integration.md) · [Choose a calculation](docs/scenario-guide.md) · [Data and assumptions](docs/data-sources.md)

## Try it with sample money

Download the ZIP for your computer, extract it, then run `./planfi demo` from that directory (`.\planfi.exe demo` in Windows PowerShell). During the private preview, sign in to GitHub with an account that has repository access. Homebrew and direct Go installation are also available. [Install and upgrade](docs/install.md)

<details>
<summary>Install from a terminal</summary>

**Homebrew on macOS or Linux**

```sh
brew install KameronKales/tap/planfi
```

**Go on macOS, Linux or Windows**

```sh
go install github.com/KameronKales/planfi-cli/cmd/planfi@latest
```

During the private preview, use the [authenticated install instructions](docs/install.md#while-the-repositories-are-private).

</details>

With `planfi` on your PATH, try either experiment. Both run offline and leave your household data alone.

| Run | What you’ll see | Change one thing |
| --- | --- | --- |
| `planfi demo budget` | A sample month closes at **$1,300**, but cash is **$200 short** when rent posts on the 5th. | Run `planfi demo budget -payday 3`. The closing balance stays the same. Rent day now ends at $1,300. |
| `planfi demo` | Investing $500 instead of $300 a month adds **$30,873** to projected net worth after ten years under the sample assumptions. | Run `planfi demo -extra 100` to halve the additional contribution. |

<details>
<summary>Watch the investment example run</summary>

![Two terminal runs compare a $200 and a $100 increase in monthly contributions.](docs/assets/planfi-demo.gif)

The example starts with $25,000 in stocks and $5,000 in cash. Both scenarios add $100 a month to cash. The assumed annual growth rates are 5% for stocks and 1% for cash. The demo uses the same plan you can edit in Invest or send from your app. Run `planfi ops example > forecast.json` to save it with a 12-month horizon. To reproduce the demo’s ten-year baseline, set `months` to `120` and run `planfi --json ops forecast < forecast.json`. [Inspect the sample plan](examples/plan.json)

</details>

Run `planfi ops examples` to find an editable forecast. Try `planfi ops example retire-and-buy | planfi --json ops forecast` to follow a financed car through retirement and its first installment. Use `one-year-stock-loss` to see a $25,000 stock position fall to $20,000 over twelve months. The `mortgage-and-pension` example models a home, mortgage, pension income and a separate debt. [Edit an assumption and compare plans](docs/integration.md#compare-two-retirement-plans-from-the-binary)

**Verify the math.** Follow a $2,000 down payment through a car purchase, or check how retirement spending and the first loan installment affect different accounts. The six worked cases include inputs, arithmetic, and a verifier you can run against your binary. [Worked financial cases](docs/financial-cases.md)

## Will cash stay above the emergency reserve?

A fictional household starts with $1,000 and pays $1,200 rent on January 5. If its $1,500 paycheck arrives January 15, cash closes at −$200 for ten days. A $500 reserve is short by $700. Move payday to January 3 and the shortfall disappears. Both schedules close January at $1,300.

```sh
./planfi budget example cash-calendar | ./planfi --json ops project-cash-calendar
```

Your app receives daily postings and balances, the dates of every reserve breach, its largest gap and its recovery date. Add `throughMonth` to follow a breach into the next month. The Go entry point is `planning.ProjectCashCalendar`. [Integrate the daily cash calendar](docs/cash-calendar.md) · [Explore both schedules](https://planfi.app/#daily-cash)

## Can two people retire in different years?

Run a 33-year household projection with a first-year stock loss, temporary health coverage and delayed Social Security.

```sh
planfi ops example staggered-retirement | planfi --json ops forecast-summary
```

Retiring at 62 and 65 leaves $67,053.01 of spending unmet in this fictional plan. Changing the second retirement age to 66 funds all 396 months and leaves $48,325.47. The example uses the same APIs available to an app. [See the assumptions and reproduce all ten scenarios](docs/staggered-retirement.md)

## Start a household

Run `planfi` for the welcome menu, or open either app directly.

- **`planfi budget`** — Enter opening cash, income and bills, then inspect a month and reconcile it against your actual balance. [Budget guide](docs/budget.md)
- **`planfi invest`** — Enter a baseline plan, change one assumption in a separate scenario, and compare the projections. Budget setup is optional. [Invest guide](docs/invest.md)
- **`planfi review`** — Revisit a saved scenario, check where its balances came from, and save a dated review you can replay. [Monthly reviews](docs/review.md)

Both apps share a household store. SQLite works out of the box. Set `PLANFI_DB` to a PostgreSQL URL to use a server, or supply your own store from Go. You choose whether to link Budget cash to an investment scenario. Run `planfi guide` for the guides built into your copy of PlanFi. [First session](docs/README.md) · [Walk through a linked household](docs/walkthrough.md) · [Accounts and transfers](docs/accounts.md) · [Storage and backups](docs/storage.md)

## Use PlanFi from Go

A mortgage with $120,000 remaining at 5% over 240 months pays off 42 months sooner with an extra $100 per month. The engine calculates $13,461.77 in interest savings. Import the module root as `engine "github.com/KameronKales/planfi-cli"` and call it directly.

```go
result := engine.MortgagePrepay(engine.MortgageInput{
    Principal: 120000, Rate: 0.05, Months: 240, Extra: 100,
})
fmt.Printf("%d months sooner, $%.2f less interest\n", result.MonthsSaved, result.InterestSaved)
```

## Put a forecast in your app

For a standalone projection, call `planning.Forecast(ctx, plan, 12)`. For a household that lives in your Go process, import the memory adapter and pass it to `planning.WithStore`:

```go
import (
    "github.com/KameronKales/planfi-cli/household/memory"
    "github.com/KameronKales/planfi-cli/planning"
)

func newHousehold() (*planning.Household, error) {
    return planning.WithStore(memory.New())
}
```

Keep the returned household for the session and call `h.Close()` when finished. Each `memory.New()` starts empty. To keep data across restarts, use `planning.Open(ctx, pathOrPostgresURL)`. From a checkout, run `go run ./examples/go-household` to create an in-memory household, link a Budget month and capture a forecast. [Runnable Go program](examples/go-household/main.go) · [Operation contracts and money units](docs/operations.md)

Invest and the application API read the same plan document. Save the sample to a new file and run it through both forecasts.

```sh
planfi invest example plan > my-plan.json
planfi --json ops forecast < my-plan.json
planfi invest forecast -monthly -months 12 my-plan.json
```

To change the initial investment, edit `stocks.initialValue.amount` in the file, for example from `"25000.00"` to `"26000.00"`. Balances use an explicit USD currency and decimal string. An unavailable Budget balance has an explicit unknown state. The `ops forecast` response’s `result` is an array of 13 rows. Read `result[12].netWorth.amount` for the final balance. Row zero holds the opening balance. Row twelve holds the projection after one year. Pass your own JSON on stdin to use the same command with your app. Choose a database per household with `--db FILE`. [Runnable Python example](examples/forecast.py) · [Inputs, units and error handling](docs/integration.md)

To use a Budget month in a saved forecast, call `h.UseBudgetCash` in Go or `planfi --json ops use-budget-cash` from a subprocess. You can link a month, copy it once, or keep Invest independent. With `--json`, save the capture response’s `result` object as the receipt and send that object to `ops replay-forecast`. [Shell capture and replay](docs/operations.md#keep-a-forecast-receipt)

## Inspect the engine

- **Backtesting and source data** — Inspect bundled market history, cited U.S. tax tables and a fictional rental example and importable market observations with `planfi data sources`. Individual stock quotes can come from a file, manual input or an optional provider. [Data coverage](docs/data-sources.md) · [Market data and updates](docs/market-data.md)
- **Check a calculation** — Reproduce a result with synthetic inputs, compare it to an independently derived expectation and report a discrepancy. [Contributor guide](CONTRIBUTING.md) · [Open an issue](https://github.com/KameronKales/planfi-cli/issues/new/choose)
- **License and builds** — PlanFi code is MIT-licensed. Bundled data and dependencies have separate notices. [License](LICENSE) · [Notices](THIRD-PARTY-NOTICES) · [Reproduce a release](docs/releases.md)
