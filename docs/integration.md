# Run PlanFi from a terminal or an application

Go applications can call the engine directly with the public `planning` package. [Go example and operation contracts](operations.md)

## Check the installed CLI

Start with the executable your application will invoke. Use `./planfi` (or `.\planfi.exe` in PowerShell) if it is in the current directory. Run `planfi guide integration` for the guide bundled with that build. Older binaries include an earlier edition of the guide.

```sh
planfi version
planfi --json ops catalog
```

Look up the operation by its exact `name` inside `result`. Its `householdAccess` tells your host whether it needs a store and can write. For example, `forecast` uses no store, `household-currency-report` reads one, and `set-reporting-currency` writes one. The rc.25 archive and a later source build can print the same version while offering different operations. If a required name is absent, return an unsupported-feature result from your app or select a build whose catalog includes it. Pin the executable or source revision used by your integration.

For a listed operation, `planfi --json ops schema household-currency-report` returns `result.requestSchema` and `result.resultSchema`. Validate the payload inside the successful response’s `result`. For Go, call the public [planning package](operations.md) at the chosen module revision. On builds with [TypeScript declaration generation](operation-typescript.md), run `planfi ops typescript household-currency-report` to derive request and response types from that same binary.

## Handle incomplete household results

A successful request can still have missing financial evidence. In this POSIX-shell example the household reports in GBP. Use a fresh database for the trial. In an application, select the authorized household store before executing a read or write.

```sh
db="$(mktemp -d)/household.sqlite"
asOf='{"asOf":"2026-01-31"}'
printf '%s\n' '{"currency":"GBP"}' | planfi --db "$db" --json ops set-reporting-currency
printf '%s\n' "$asOf" | planfi --db "$db" --json ops household-currency-report
printf '%s\n' '{"accounts":[{"id":"cash","date":"2026-01-01","opening":{"currency":"GBP","amount":"0.00"}}]}' | planfi --db "$db" --json ops save-currency-budget-records
printf '%s\n' "$asOf" | planfi --db "$db" --json ops household-currency-report
printf '%s\n' '{"accounts":[{"id":"wallet","date":"2026-01-01","opening":{"currency":"GBP","amount":"12.50"}},{"id":"savings","date":"2026-01-01","opening":{"currency":"EUR","amount":"20.00"}}]}' | planfi --db "$db" --json ops save-currency-budget-records
printf '%s\n' "$asOf" | planfi --db "$db" --json ops household-currency-report
printf '%s\n' '{"rates":[{"baseCurrency":"EUR","quoteCurrency":"GBP","date":"2026-01-31","rate":"0.80","source":"Synthetic statement"}]}' | planfi --db "$db" --json ops save-exchange-rates
printf '%s\n' "$asOf" | planfi --db "$db" --json ops household-currency-report
```

| Evidence at January 31 | `result.netWorth` | `result.knownNetWorth.amount` | `result.missingAccountCount` |
| --- | --- | --- | --- |
| Empty household | unknown | `"0.00"` | 0 |
| Observed GBP zero | known £0.00 | `"0.00"` | 0 |
| GBP 12.50 and EUR 20 added, rate missing | unknown | `"12.50"` | 1 |
| Rate of GBP 0.80 per EUR recorded | known £28.50 | `"28.50"` | 0 |

Check the process exit code and JSON envelope. On success, read `netWorth.value` only when `netWorth.status` is `known`. For `unknown`, surface its `reason` and label `knownNetWorth` as a subtotal. Keep each decimal amount with its currency. On a failed call, handle the structured `error` before reading any result. For example, passing an impossible date such as `2026-02-30` to this report produces a nonzero exit and `invalid_input`.

USD forecasts and U.S. tax rules have their own scope. Use [household currency reporting](household-currency.md) for posting-date spending and closing-date net worth. Use [dated security performance](security-report-currency.md) for reporting-currency gains and personal returns from USD marks and settlements.

## Open a downloaded request directly

In the development CLI, `planfi --json ops forecast plan.json` runs a downloaded plan in POSIX shells and PowerShell. Quote a name containing spaces, such as `planfi --json ops forecast "my plan.json"`. For a savings request, use `planfi --json ops investment-target bonus-goal.json`. Run `planfi help ops investment-target` to check that your build shows `[REQUEST.json|-]`. Existing stdin pipelines work with or without an explicit `-`.

## Run a first forecast

Start with a fresh directory and a PlanFi executable on your PATH. The first command generates a complete, editable plan using only the binary.

**macOS or Linux**

```sh
planfi invest example plan > plan.json
planfi --json ops forecast < plan.json
```

**Windows PowerShell**

```powershell
$plan = planfi invest example plan | Out-String
[IO.File]::WriteAllText((Join-Path $PWD plan.json), $plan)
Get-Content -Raw plan.json | planfi --json ops forecast
```

A bare plan requests twelve months. For a different horizon send `{"plan": ..., "months": 120}`. Each approach uses the same plan fields. After a successful call, read `result[12].netWorth` for `{"currency":"USD","amount":"36187.26"}`. Row zero holds the opening balance of $30,000. To get $38,641.78 at month twelve, change only `stocks.monthlyContribution.amount` from `"300.00"` to `"500.00"`.

### Which interface should my app use?

| Your runtime | Call | Handle the result |
| --- | --- | --- |
| Go | Decode the bare plan into `planning.Plan`, then call `planning.Forecast(ctx, plan, 12)`. The engine runs in your process. | Check `err`, then use `rows[12].NetWorth.String()` for decimal dollars or `.Cents()` for integer cents. |
| Any runtime with subprocess support | Execute `planfi --json ops forecast` and send the file contents on stdin. | Decode the JSON envelope, check exit status and `ok`, then read `result`. Keep the decimal amount and currency together. |
| Interactive terminal | Run `planfi invest forecast -monthly -months 12 plan.json` for the detailed Invest report. | Use the typed operation above for an application that consumes monthly rows. |

The public quickstart includes complete Go and Python programs that accept the same downloaded plan. Both run locally. From a source checkout or a full release ZIP, `python3 examples/forecast.py ./planfi` runs the standalone sample forecast using a temporary database. For the Budget link, cash edit and receipt replay, follow the [saved-forecast example](#capture-and-replay-a-receipt-in-python). A saved household is optional for a standalone forecast. [Runnable examples](https://planfi.app/articles/getting-started/quick-start/#integrate) · [Typed operations and storage adapters](operations.md)

## Save cash for two households

[Download the runnable example and follow the guide](https://planfi.app/articles/getting-started/saved-household/). From a checkout or a ZIP containing the example, run `python3 examples/saved_household.py ./planfi`. In PowerShell, run `py -3 examples/saved_household.py .\planfi.exe`. It creates two temporary SQLite households.

Your application verifies the session and checks membership before selecting the configured household file or PostgreSQL connection. Maple and Cedar start with $1,000 and $800. When Maple’s user asks to read or write Cedar, the host rejects the request before opening Cedar’s store.

Read the opening record with `ops budget-records` and pass its revision with the amount and date to `ops set-opening-cash`. If two editors read $1,000 and the first saves $1,100, the second gets `revision_conflict` on a stale $1,050 edit. Reload the current record and let the editor confirm a new amount before writing with its revision. The example verifies both saved records after each rejected request. The final confirmed balances are $1,150 and $800.

## Discover, validate and run from another language

The binary can describe its own application interface offline. Read the `result` of `planfi --json ops list` or its equivalent `planfi --json ops catalog` to choose an operation and determine whether it uses a household. Read `planfi --json ops schema forecast` for standalone JSON Schema request and result documents. A Python, JavaScript or Rust app can use these schemas with its preferred Draft 2020-12 validator.

```sh
planfi ops example monthly-saving > request.json
planfi --json ops validate-forecast < request.json
planfi --json ops forecast < request.json
```

For this sample the validation result is `{"valid":true,"months":12,"notes":[]}`. For other inputs, read each note’s `field` and `message` before displaying results. To see error recovery, replace the sample’s `stocks.initialValue` object with the number `25000` and validate again. The CLI exits 1 and returns `error.code` equal to `invalid_input` and `error.path` equal to `stocks.initialValue`. Restore `{"currency":"USD","amount":"25000.00"}` and retry. Parse the amount as a decimal string and branch on error codes or available field paths. Keep the human-readable message for display.

To chain commands in a program, decode the `--json` envelope and pass only its successful `result` as the next request. For example, the result from `ops example` is a complete request for `ops validate-forecast` or `ops forecast`. The result from `ops saved-forecast-receipt` is a complete request for `ops replay-forecast`. [Detailed operation contracts](operations.md#discover-the-application-operations)

## Compare two retirement plans from the binary

List the bundled synthetic forecasts, then choose one by name. The plain example command prints the input document. For an application, `planfi --json ops examples` returns a `result` array of names and descriptions. With `--json ops example NAME`, the forecast request is in `result`.

```sh
planfi ops examples
planfi ops example retire-and-buy | planfi --json ops forecast
```

This household buys a $10,000 car in month 12 as it reaches retirement. Month 13 includes a $100 retirement withdrawal and the first loan payment. Read `result[13].cash.amount` for the $866.67 cash balance and `result[13].netWorth.amount` for the $5,900.00 net worth. Use `mortgage-and-pension` to model retirement with a pension, a mortgaged home and a second loan. The default `monthly-saving` is available with `planfi ops example`.

In a fresh directory, save the retirement-and-car request and double its annual spending from $1,200 to $2,400. The file edit keeps the 13-month forecast horizon.

```sh
planfi ops example retire-and-buy > baseline.json
planfi invest edit -file baseline.json -out higher-spending.json desiredAnnualSpend.amount '"2400.00"'
planfi --json ops forecast < higher-spending.json
planfi invest forecast baseline.json
planfi invest compare -decision -text baseline.json higher-spending.json
```

The edited plan ends month 13 with $5,800.00 in net worth. The typed forecast exposes total household debt at `result[13].debtBalance`. To get the car on its own, find the entry in `result[13].purchaseLoans` with `goalId` equal to `car`. Its `balance.amount` is `"7866.67"`. Decision comparison uses each plan’s `years` field. Across the full two years, higher spending lowers minimum liquid net worth by $1,200. Omit `-text` and add the global `--json` flag to get the comparison as a structured result.

For scheduled bills and payday timing, run `planfi demo budget`. For a historical retirement spending test, `planfi --json invest backtest -` reads its own withdrawal assumptions and uses the bundled return history in a fresh household. [Backtest inputs and methodology](invest.md#calculators-and-retirement-backtests)

## Upgrade an existing forecast input

For an application using the RC13 `ops` request, keep `plan` and `months` at the top level. Inside the plan, change the following field names. Keep the dollar objects, ages and rate values.

| RC13 application input | Shared Invest input |
| --- | --- |
| `annualSpending`, `withdrawalRate` | `desiredAnnualSpend`, `safeWithdrawalRate` |
| `stocks.initial`, `cash.initial` | `stocks.initialValue`, `cash.initialValue` |
| `stocks.annualGrowthRate`, `cash.annualGrowthRate` | `stocks.annualAppreciationRate`, `cash.annualAppreciationRate` |
| `pension` | `guaranteedIncome` with `mode: "pension"`, `pensionMonthly`, `pensionStartAge` and `pensionCola` |
| `debts[].apr`, `debts[].minimumPayment` | `debts[].rate`, `debts[].minPayment` |
| `properties[]` | `realEstate[]` with `initialValue`, `annualAppreciationRate`, `rentalIncome` and `mortgage` |

The advanced sample shows the complete set of keys for a debt, pension and mortgaged home. For a paid-off home previously entered without a mortgage, use a zero-principal mortgage with zero interest and a one-year term. [Complete advanced request](../examples/advanced-plan.json)

For an older Invest or browser export with raw numeric dollars, import it into a fresh SQLite file. Extracting the named scenario writes a current plan that either forecast command can read. Browser imports keep the IDs in the original backup. The original bytes, including unknown extension values, are available through `data original`. An unrepresentable subcent account amount stops the entire import. [Import and export commands](storage.md#bring-over-existing-data)

## Capture and replay a receipt in Python

A successful `--json` capture puts the receipt in `reply["result"]`. Save that object. Pass that saved object to replay. Replay's `result` contains the monthly rows.

Run this example with Python 3 and PlanFi on your PATH. It creates a synthetic scenario in a temporary directory, saves a receipt, reloads it from disk and verifies every row offline. The scenario uses January’s projected closing cash of $1,250.00. [Select cash and capture a receipt in shell](operations.md#keep-a-forecast-receipt)

```python
import json
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory

binary = "planfi"  # Or the full path to the extracted executable.

def planfi(database, *args, body=None):
    command = [str(binary), "--json"]
    if database is not None:
        command.extend(["--db", str(database)])
    process = subprocess.run(
        [*command, *args],
        input="" if body is None else json.dumps(body),
        capture_output=True,
        text=True,
        encoding="utf-8",
        timeout=30,
    )
    reply = json.loads(process.stdout)
    if reply["apiVersion"] != 1:
        raise RuntimeError("Unsupported PlanFi response version")
    if process.returncode or not reply["ok"]:
        raise RuntimeError(reply["error"]["message"])
    return reply["result"]

with TemporaryDirectory() as directory:
    household = Path(directory) / "household.sqlite"
    plan = planfi(household, "ops", "example")["plan"]
    planfi(household, "ops", "create-scenario", body={"scenario": "sample", "plan": plan})

    planfi(household, "ops", "set-opening-cash",
           body={"date": "2026-01-01", "amount": {"currency": "USD", "amount": "1250.00"}})
    month = planfi(household, "ops", "budget-month", body={"month": "2026-01"})
    selection = planfi(household, "ops", "use-budget-cash",
                       body={"scenario": "sample", "action": "link", "revision": 1, "month": "2026-01"})
    assert selection["observation"]["value"]["amount"] == month["closing"]["value"]

    # planfi() checks the response and returns reply["result"].
    receipt = planfi(household, "ops", "saved-forecast-receipt",
                     body={"scenario": "sample", "months": 12})
    path = Path(directory) / "receipt.json"
    path.write_text(json.dumps(receipt), encoding="utf-8")
    captured_digest = receipt["integrityDigest"]  # Persist separately for later audit.

    saved = json.loads(path.read_text(encoding="utf-8"))
    if saved["integrityDigest"] != captured_digest:
        raise ValueError("Receipt differs from the captured audit digest")
    rows = planfi(None, "ops", "replay-forecast", body=saved)
    assert rows == saved["rows"]
    print(f"Verified {len(rows)} monthly rows")  # 13, including month zero
```

## Guided sessions

Run `./planfi` in a terminal (or `.\planfi.exe` on Windows) to see the welcome menu. Choose Invest to create or reopen a plan, Budget to schedule income and bills, or Review to check a saved scenario. The menu stays available when the selected session finishes. Choose Exit to leave. Opening and quitting the menu does not create a household.

When launching a guided session from a frontend that supplies input and output streams, pass `--interactive` explicitly. A bare invocation with redirected input or output prints the getting-started help and exits. Existing commands such as `invest start` and `budget start` still support guided input directly.

## Existing detailed CLI reports

Use `planfi` in the examples below when it is on your PATH. Launch the matching platform binary as a subprocess. Pass arguments as an array, put `--json` before the command, and use `--db FILE` to choose your application’s database. A path selects SQLite. A PostgreSQL URL selects a server and can specify a household within its database. The binary handles the storage schema. [Household stores](storage.md)

```sh
planfi --json version
planfi invest example plan | planfi --json --db household.sqlite data migrate -
planfi --json --db household.sqlite invest forecast -monthly -months 12 @default
planfi --json --db household.sqlite review
```

Every installation includes this synthetic plan. Run `planfi invest example plan` to inspect or adapt the inputs. Your app can also send its own plan with `data migrate -`. Repeating the same import is safe. To project an unsaved scenario, use `invest forecast -` with a plan on stdin. Use `budget set-starting-cash -` to initialize Budget independently. The native Budget command uses integer USD cents. The shared Invest plan uses explicit USD objects. Standalone calculator and backtest inputs are documented under their own commands.

### Response contract, version 1

`--json` implies `--non-interactive`. A completed invocation writes one UTF-8 JSON document to stdout. Exit status 0 indicates success. A rejected command exits 1. Stderr can contain diagnostics. Parse stdout for the result. The following success response is from `planfi --json demo -extra 0`.

```json
{"apiVersion":1,"ok":true,"result":{"years":10,"currency":"USD","baseline_monthly_contribution":300,"extra_monthly_contribution":0,"baseline_net_worth":105166.51852588242,"alternative_net_worth":105166.51852588242,"difference":0}}
```

```json
{"apiVersion":1,"ok":false,"error":{"code":"input_required","message":"pass a JSON filename or - to read stdin"}}
```

Structured commands retain their result objects or arrays. Help and other expressly textual results use a JSON string. Errors use `interactive_required` for guided-only commands, `input_required` for omitted input where a document is required, and additional domain codes for typed operations. For example, a stale `ops save-entry` returns `revision_conflict`. Remaining command failures use `command_failed`. [Operation codes and conflict recovery](operations.md#validation-errors-and-compatibility) A caller can branch on the code and display the message. Pin the binary version when your app depends on the precise financial output of a calculation.

### Use the native command output in scripts

Use `--non-interactive` for the normal output format with prompts disabled. Both prompt-free modes use the default saved scenario for bare `invest forecast` or `invest extract`; `invest plans` lists saved scenarios. A calculation requiring a document accepts a filename or an explicit `-`. Close the stdin pipe after sending one document. Guided-only commands fail before opening a session.

```sh
planfi --non-interactive invest example emergency-fund | \
  planfi --non-interactive invest calculate emergency-fund -
```

For a continuous vendor update, use `--non-interactive data quotes ... -watch 15m`. Each refresh can emit its own update. The single-response `--json` mode accepts one-shot refreshes.

### Discover a specialist from Go

Import `engine "github.com/KameronKales/planfi-cli"` and call `matches, err := engine.FindCalculators("otherDepositsAtBank")`. The `cash-ladder` result includes the optional deposit balance and its example command. An empty query returns every calculator with its sorted public field paths. Applications using subprocesses can read the same entries from `result` in `planfi --json invest calculators -catalog`.
