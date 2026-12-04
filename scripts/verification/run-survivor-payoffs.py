"""Compare term insurance needs while changing one survivor election at a time."""
import argparse
from copy import deepcopy
from decimal import Decimal
import json
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory


def evaluate(binary, directory, plan):
    reply = subprocess.run(
        [binary, "--db", directory / "example.sqlite", "--json", "invest", "calculate", "insurance-needs", "-"],
        input=json.dumps(plan), text=True, capture_output=True, check=True,
    )
    return json.loads(reply.stdout, parse_float=Decimal)["result"]["life"][0]


def compare(binary, fixture, directory):
    base = json.loads(fixture.read_text())
    cases = [
        ("joint loan selected", ["Joint car loan"], "20000.00", "1005000.00"),
        ("joint loan excluded", [], "20000.00", "980000.00"),
        ("all savings protected", [], "0.00", "1000000.00"),
        ("one cent available", [], "0.01", "999999.99"),
        ("derive savings", [], None, "980000.00"),
    ]
    answers = {}
    for label, debts, savings, expected in cases:
        plan = deepcopy(base)
        needs = plan["insuranceNeeds"]
        needs["earners"][0]["debtPayoffs"] = debts
        if savings is None:
            del needs["liquidAssets"]
        else:
            needs["liquidAssets"]["amount"] = savings
        row = evaluate(binary, directory, plan)
        gap = Decimal(row["coverageGap"]).quantize(Decimal("0.01"))
        assert gap == Decimal(expected), (label, gap)
        assert row["selectedDebtPayoff"] == (25000 if debts else 0)
        assert row["mortgagePayoff"] == 250000 and row["finalExpenses"] == 0
        assert gap == sum(Decimal(rung["coverage"]) for rung in row["termLadder"]).quantize(Decimal("0.01"))
        answers[label] = str(gap)
    return answers


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("fixture", nargs="?", type=Path, default=(Path(__file__).resolve().parents[2] / "examples").joinpath("survivor-payoffs.json"))
    args = parser.parse_args()
    with TemporaryDirectory() as temp:
        print(json.dumps(compare(args.binary.resolve(), args.fixture, Path(temp)), indent=2))
