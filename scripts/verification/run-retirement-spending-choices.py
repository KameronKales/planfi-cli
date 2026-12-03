"""Compare retirement spending against a monthly cash floor using reconciled Budget history."""
import argparse
from copy import deepcopy
import json
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory


def usd(amount):
    return {"currency": "USD", "amount": amount}


def compare(binary, fixture, database):
    def run(operation, request):
        proc = subprocess.run([binary, "--db", database, "--json", "ops", operation],
                              input=json.dumps(request), text=True, capture_output=True)
        if proc.returncode:
            raise RuntimeError(f"{operation}: {proc.stdout or proc.stderr}")
        return json.loads(proc.stdout)["result"]

    run("import-bank-statement", fixture["statement"])
    for close in fixture["closes"][:2]:
        assert run("finish-bank-reconciliation", close)["status"] == "reconciled"

    output = {}
    for scenario, late in [("all-cash", False), ("late-payout", True)]:
        plan = deepcopy(fixture["plan"])
        plan.update(years=2, desiredAnnualSpend=usd("6300.00"))
        plan["cash"]["initialValue"] = usd("15000.00" if late else "16000.00")
        if late:
            account = {"id": "work", "ownerId": "Robin", "employer": "Example Co", "kind": "401k",
                       "birthDate": "1961-01-01", "employment": "former", "openingBalance": usd("1000.00"),
                       "annualReturn": 0, "designatedRoth": {"openingBalance": usd("1000.00"),
                                                           "firstContributionYear": 2016},
                       "events": [{"year": 2027, "month": 12, "rothWithdrawal": usd("1000.00")}]}
            plan["householdBenefits"] = {"firstCalendarYear": 2026, "ordinaryMarginalRate": 0.12,
                                         "accounts": [account]}
        run("create-scenario", {"scenario": scenario, "plan": plan})
        request = {"scenario": scenario, "months": 24, "cashFloor": usd("4000.00"),
                   "annualSpending": [usd(v) for v in ["5700.00", "6000.00", "6000.12"]],
                   "observedBaseline": fixture["query"]}
        result = run("compare-retirement-spending", request)
        assert result["observedBaseline"]["desiredAnnualSpend"] == usd("6300.00")
        choices = []
        for choice in result["choices"]:
            assert choice["unmetRetirementSpending"] == usd("0.00")
            choices.append({"annual": choice["annualSpending"]["amount"], "minimum": choice["minimumCash"]["amount"],
                            "minimumMonth": choice["minimumCashMonth"], "firstBreach": choice.get("firstReserveBreachMonth"),
                            "closing": choice["terminalCash"]["amount"], "sources": choice["sources"]})
        output[scenario] = {"highestFeasible": result["highestFeasible"]["amount"], "choices": choices}
    return output


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("fixture", type=Path, nargs="?", default=(Path(__file__).resolve().parents[2] / "examples").joinpath("retirement-spending-baseline.json"))
    args = parser.parse_args()
    with TemporaryDirectory() as temp:
        print(json.dumps(compare(args.binary.resolve(), json.loads(args.fixture.read_text()), Path(temp) / "example.sqlite"), indent=2))
