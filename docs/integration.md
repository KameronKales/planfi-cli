# Run PlanFi from a terminal or an application

Try `planfi --json demo -extra 100` to receive a complete response for a ten-year projection, using synthetic inputs and no household database. To forecast your own plan, pass its JSON on stdin with `planfi --json invest forecast -`. A frontend can show the resulting monthly or annual series and let its users change assumptions. For persistent data, the example below creates a household, writes a balance and reads a budget forecast.

## Guided sessions

Run `./planfi` in a terminal (or `.\planfi.exe` on Windows) to see the welcome menu. Choose Invest to create or reopen a plan, Budget to schedule income and bills, or Review to check a saved scenario. The menu stays available when the selected session finishes. Choose Exit to leave. Opening and quitting the menu does not create a household.

When launching a guided session from a frontend that supplies input and output streams, pass `--interactive` explicitly. A bare invocation with redirected input or output prints the getting-started help and exits. Existing commands such as `invest start` and `budget start` still support guided input directly.

## Use the binary in another app

Launch the matching platform binary as a subprocess. Pass arguments as an array, put `--json` before the command, and use `--db FILE` to choose your application’s database. Use a different database path per household. The binary handles the SQLite schema and upgrades.

```sh
./planfi --json version
./planfi invest example plan | ./planfi --json --db household.sqlite data migrate -
./planfi --json --db household.sqlite invest forecast -monthly -months 12 @default
./planfi --json --db household.sqlite review
```

Every installation includes this synthetic plan. Run `planfi invest example plan` to inspect or adapt the inputs. Your app can also send its own plan with `data migrate -`. Repeating the same import is safe. To project an unsaved scenario, use `invest forecast -` with a plan on stdin. Use `budget set-starting-cash -` to initialize Budget independently. Budget JSON amounts are integer USD cents. Invest plan amounts are USD.

The following Python example uses only the standard library. It creates a temporary household, sends an opening balance to Budget, and reads the forecast back. Set the binary path to your extracted executable.

```python
import json
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory

binary = Path("./planfi").resolve()  # Use planfi.exe on Windows.

def planfi(database, *args, body=None):
    process = subprocess.run(
        [str(binary), "--json", "--db", str(database), *args],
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
    planfi(household, "budget", "set-starting-cash", "-",
           body={"as_of": "2026-01-01", "cash_cents": 125000})
    month = planfi(household, "budget", "monthly-overview", "-",
                   body={"month": "2026-01"})
    print(month["closing_cents"])  # 125000
```

### Response contract, version 1

`--json` implies `--non-interactive`. A completed invocation writes one UTF-8 JSON document to stdout. Exit status 0 indicates success. A rejected command exits 1. Stderr can contain diagnostics. Parse stdout for the result.

```json
{"apiVersion":1,"ok":true,"result":{"version":"0.1.0-rc.4"}}
```

```json
{"apiVersion":1,"ok":false,"error":{"code":"input_required","message":"pass a JSON filename or - to read stdin"}}
```

Structured commands retain their result objects or arrays. Help and other expressly textual results use a JSON string. Errors use `interactive_required` for guided-only commands, `input_required` for omitted input where a document is required, and `command_failed` for other command failures. A caller can branch on the code and display the message. Pin the binary version when your app depends on the precise financial output of a calculation.

### Use the native command output in scripts

Use `--non-interactive` for the normal output format with prompts disabled. Both prompt-free modes use the default saved scenario for bare `invest forecast` or `invest extract`; `invest plans` lists saved scenarios. A calculation requiring a document accepts a filename or an explicit `-`. Close the stdin pipe after sending one document. Guided-only commands fail before opening a session.

```sh
./planfi --non-interactive invest example emergency-fund | \
  ./planfi --non-interactive invest calculate emergency-fund -
```

For a continuous vendor update, use `--non-interactive data quotes ... -watch 15m`. Each refresh can emit its own update. The single-response `--json` mode accepts one-shot refreshes.
