"""Compare the installed CLI to the worked examples in docs/financial-cases.md."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
from decimal import Decimal

CASES = Path(__file__).resolve().parent


def verify(binary, home):
    env = dict(os.environ, PLANFI_DB=str(home / "sample.sqlite"), HOME=str(home),
               USERPROFILE=str(home), APPDATA=str(home), XDG_CONFIG_HOME=str(home))

    def run(*args, body=""):
        process = subprocess.run([binary, "--json", *args], input=body, env=env,
                                 cwd=CASES, capture_output=True, text=True, timeout=60)
        if process.returncode:
            raise RuntimeError(f"{args}: {process.stdout} {process.stderr}")
        return json.loads(process.stdout, parse_float=Decimal)["result"]

    def check(name, actual, expected):
        if actual != expected:
            raise ValueError(f"{name}: expected {expected}, got {actual}")
        print(f"PASS {name}: {actual}")

    def rows(name, months, *extra):
        return run("invest", "forecast", "-monthly", "-months", str(months),
                   *extra, name)["data"]["summary"]

    print("PlanFi", run("version")["version"])
    closing = rows("car.json", 12)[12]["_num"]
    check("Car at closing (brokerage, car, loan, net worth)",
          tuple(closing[k] for k in ("stockValue", "lifestyleGoalValue", "debtBalance", "totalNetWorth")),
          (0, 20000, 18000, 2000))

    car_rows = run("ops", "forecast", body=(CASES / "car.json").read_text())
    check("Same financed car plan through ops", car_rows[12]["netWorth"], {"currency": "USD", "amount": "2000.00"})

    spending = run("invest", "compare", "-decision", "boat.json", "boat.json")["baseline"]["retirement_spending_goal"]
    boat = rows("boat.json", 12)
    check("Twelve monthly withdrawals", [r["_num"]["stockValue"] for r in boat],
          list(range(1200, -1, -100)))
    check("Fully funded months and boat acquired",
          (spending["fully_funded_retirement_months"], boat[-1]["_num"]["lifestyleGoalValue"]), (12, 0))

    debt = run("invest", "calculate", "debt-payoff", "debt.json")
    for strategy in ("avalanche", "snowball"):
        check(strategy, (debt[strategy]["months_to_debt_free"],
                         round(debt[strategy]["total_interest_paid"], 2)), (2, Decimal("2.01")))

    cash = run("ops", "forecast", body=(CASES / "cash.json").read_text())
    check("Month 1 and month 12 cash", (cash[1]["cash"]["amount"], cash[12]["cash"]["amount"]),
          ("100.00", "1264.65"))

    historical = rows("history.json", 11, "-market", "flat.json")
    direct = run("invest", "backtest", "-market", "flat.json", "direct.json")
    for label, result, expected in [("Opening", historical[0]["backtestingResults"], (12, 1)),
                                    ("Month 11", historical[11]["backtestingResults"], (1, 12)),
                                    ("Standalone", direct, (1, 12))]:
        check(label + " horizon and windows", (result["requestedMonths"], result["totalScenarios"]), expected)

    mixed = rows("retire-and-buy.json", 13)
    for month, expected in [(12, ("1000.00", "3000.00", "10000.00", "8000.00", "6000.00")),
                            (13, ("866.67", "2900.00", "10000.00", "7866.67", "5900.00"))]:
        row = mixed[month]["_num"]
        check(f"Retirement month {month} (cash, brokerage, car, debt, net worth)",
              tuple(f"{row[k]:.2f}" for k in ("cashValue", "stockValue", "lifestyleGoalValue",
                                              "debtBalance", "totalNetWorth")), expected)


if __name__ == "__main__":
    binary = shutil.which(sys.argv[1] if len(sys.argv) == 2 else "planfi")
    if not binary:
        sys.exit("Pass the path to the PlanFi executable.")
    with tempfile.TemporaryDirectory() as directory:
        verify(str(Path(binary).resolve()), Path(directory))
