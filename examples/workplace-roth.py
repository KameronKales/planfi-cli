"""Compare the 2026 RMD on three mixes of the same workplace plan."""
import argparse
import json
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory


def usd(n):
    return {"currency": "USD", "amount": f"{n:.2f}"}


def compare(binary, db):
    def run(operation, request):
        response = subprocess.run([binary, "--db", db, "--json", "ops", operation],
                                  input=json.dumps(request), text=True, capture_output=True)
        reply = json.loads(response.stdout)
        if not reply["ok"]:
            raise RuntimeError(f"{operation}: {reply}")
        return reply["result"]

    asset = {"initialValue": usd(0), "monthlyContribution": usd(0), "annualAppreciationRate": 0}
    observed = {}
    for name, roth, jan_draw, required in [("all-pretax", 0, 0, 1000), ("mixed", 12300, 0, 500),
                                           ("all-roth", 24600, 0, 0), ("mixed-with-draw", 12300, 500, 500)]:
        account = {"id": "work", "kind": "401k", "ownerId": "Cedar", "employer": "Example Company",
                   "employment": "former", "birthDate": "1951-06-01", "openingBalance": usd(24600),
                   "annualReturn": 0, "designatedRoth": {"openingBalance": usd(roth), "firstContributionYear": 2020}}
        if jan_draw:
            account["events"] = [{"year": 2026, "month": 1, "rothWithdrawal": usd(jan_draw)}]
        plan = {"age": 75, "retirementAge": 80, "years": 1, "lifeExpectancy": 95,
                "desiredAnnualSpend": usd(0), "safeWithdrawalRate": 0.04, "inflationRate": 0,
                "cash": asset, "stocks": asset, "householdBenefits": {
                    "firstCalendarYear": 2026, "ordinaryMarginalRate": 0.1, "accounts": [account]}}
        request = {"plan": plan, "months": 12}
        rows = run("forecast", request)
        january = rows[1]["benefits"]["accounts"][0]
        closing = rows[12]["benefits"]["accounts"][0]
        assert january["designatedRoth"]["withdrawal"] == usd(jan_draw) and january["taxable"] == usd(0)
        assert closing["required"] == usd(required) and closing["taxable"] == usd(required)
        assert closing["designatedRoth"]["balance"] == usd(roth - jan_draw)
        assert closing["designatedRoth"]["preTaxBalance"] == usd(24600 - roth - required)
        assert closing["balance"] == usd(24600 - jan_draw - required)
        observed[name] = {"priorDecemberRoth": f"{roth:.2f}", "januaryRothWithdrawal": january["designatedRoth"]["withdrawal"]["amount"],
                          "januaryTaxable": january["taxable"]["amount"], "decemberRMD": closing["required"]["amount"],
                          "decemberTaxable": closing["taxable"]["amount"], "endingWorkplaceBalance": closing["balance"]["amount"]}
        if name == "mixed-with-draw":
            # Replace deliberately different modeled balances with the actual year-end statement.
            account["openingBalance"] = usd(50000)
            account["designatedRoth"]["openingBalance"] = usd(0)
            run("create-scenario", {"scenario": "workplace", "plan": plan})
            statement = {"id": "work", "name": "Work account", "owners": ["Cedar"], "institution": "Example Custodian",
                         "employer": "Example Company", "kind": "401k", "asOf": "2025-12-31",
                         "balance": {"status": "known", "value": usd(24600)}, "designatedRothBalance": usd(roth)}
            run("save-investment-account", {"account": statement})
            selected = {"scenario": "workplace", "months": 12, "accountIds": ["work"]}
            forecast = run("forecast-with-accounts", selected)
            assert forecast["rows"] == rows and forecast["sources"][0]["designatedRothBalance"] == usd(roth)
            receipt = run("saved-forecast-receipt", {**selected, "expectedSourceVersion": forecast["sourceVersion"]})
            assert run("replay-forecast", receipt) == rows
            observed[name]["statementAndReceiptVerified"] = True
    return observed


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    args = parser.parse_args()
    with TemporaryDirectory() as folder:
        print(json.dumps(compare(args.binary.resolve(), Path(folder) / "work.sqlite"), indent=2))
