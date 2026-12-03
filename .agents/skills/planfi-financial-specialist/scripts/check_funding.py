"""Check a one-month retirement decision through saved scenarios in the public CLI."""
import argparse
import json
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory


def usd(cents):
    sign = "-" if cents < 0 else ""
    whole, fraction = divmod(abs(cents), 100)
    return {"currency": "USD", "amount": f"{sign}{whole}.{fraction:02}"}


def check(label, observed, expected):
    if observed != expected:
        raise ValueError(f"{label}: expected {expected}, observed {observed}")


def run(binary, database):
    def operation(name, request):
        command = [str(binary), "--db", str(database), "--json", "ops", name]
        result = subprocess.run(command, input=json.dumps(request), text=True, capture_output=True)
        if result.returncode:
            raise RuntimeError(f"{name}: {result.stdout} {result.stderr}")
        return json.loads(result.stdout)["result"]

    # No fees, tax, inflation, returns, new income or cash. Stock is the only funding source.
    account = {"initialValue": usd(0), "monthlyContribution": usd(0), "annualAppreciationRate": 0}
    plan = {"age": 65, "retirementAge": 65, "lifeExpectancy": 90, "years": 1,
            "desiredAnnualSpend": usd(180000), "safeWithdrawalRate": 0.04, "inflationRate": 0,
            "cash": account, "stocks": {**account, "initialValue": usd(14999)}}
    baseline = operation("create-scenario", {"scenario": "base", "plan": plan})
    for target, opening in [("exact", 15000), ("surplus", 20003)]:
        fork = operation("fork-scenario", {"source": "base", "target": target, "revision": baseline["revision"]})
        operation("edit-scenario", {"scenario": target, "revision": fork["revision"],
                                    "path": "stocks.initialValue", "value": usd(opening)})
        comparison = operation("compare-scenarios", {"baseline": "base", "alternative": target, "months": 1})
        due = 180000 // 12
        for side, available in [("baseline", 14999), ("alternative", opening)]:
            summary = comparison[side]
            funded = min(available, due)
            unmet = due - funded
            expected = {"required": usd(due), "funded": usd(funded), "unmet": usd(unmet), "cashDraw": usd(0)}
            check(f"{target}/{side} spending", summary["retirementSpending"], expected)
            check(f"{target}/{side} first shortfall", summary.get("firstShortfallMonth"), 1 if unmet else None)
            check(f"{target}/{side} closing net worth", summary["closingNetWorth"], usd(available - funded))
        delta = comparison["alternativeMinusBaseline"]
        check(f"{target} closing difference", delta["closingNetWorth"], usd(opening - due))
        check(f"{target} unmet difference", delta["unmetSpending"], usd(-1))
        print(f"{target}: net worth difference {delta['closingNetWorth']['amount']} USD, "
              f"unmet spending difference {delta['unmetSpending']['amount']} USD")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    args = parser.parse_args()
    with TemporaryDirectory() as directory:
        run(args.binary.resolve(), Path(directory) / "trial.sqlite")
