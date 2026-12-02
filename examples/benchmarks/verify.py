"""Compare PlanFi to independently observed peers using invented households."""
import argparse
import json
from pathlib import Path
import subprocess
import tempfile

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("binary", type=Path)
args = parser.parse_args()
binary = args.binary.resolve()
here = Path(__file__).resolve().parent
examples = here.parent

def usd(amount):
    return {"currency": "USD", "amount": amount}

with tempfile.TemporaryDirectory() as directory:
    def run(op, request):
        result = subprocess.run(
            [str(binary), "--db", directory + "/trial.sqlite", "--json", "ops", op],
            input=json.dumps(request), capture_output=True, text=True, check=True)
        return json.loads(result.stdout)["result"]

    owl = json.loads((here / "owl/observed.json").read_text())
    fixture = json.loads((examples / "roth-posting.json").read_text())
    fixture["months"] = 12
    plan = fixture["plan"]
    rmd = plan["householdRmd"]
    rmd["seniorDeductions"] = {"taxpayerBirthDates": ["1961-01-02"]}
    # Owl pays the base income tax out of cash. PlanFi models incremental
    # distribution tax, so reserve that same baseline tax in starting cash.
    base_tax = owl["baseline"]["federalOrdinaryIncomeTax"]
    assert base_tax == 3454
    plan["cash"]["initialValue"] = usd("6546.00")
    conversion = rmd["conversions"].pop()
    baseline = run("forecast", fixture)
    rmd["conversions"].append(conversion)
    converted = run("forecast", fixture)
    for rows, case in [(baseline, "baseline"), (converted, "converted")]:
        ending = owl[case]["endingBalances"]
        last = rows[-1]
        actual = [last["cash"], last["rmd"]["accountBalance"], last["rmd"]["rothAccounts"][0]["balance"]]
        assert actual == [usd(f"{value:.2f}") for value in ending], (case, actual, ending)
    assert converted[1]["rmd"]["conversionTaxFromCash"] == usd(f'{owl["incrementalFederalTax"]:.2f}')
    print("PASS Owl 2026.11.19: incremental federal tax USD 1200.00 and all six ending balances")

    statement = json.loads((examples / "bank-statement.json").read_text())
    assert statement["statement"] == (here / "gnucash/statement.ofx").read_text()
    run("set-opening-cash", {"date": "2024-01-01", "amount": usd("1000.00")})
    first = run("import-bank-statement", statement)
    again = run("import-bank-statement", statement)
    assert [r["status"] for r in first["rows"]] == ["new", "new"]
    assert [r["status"] for r in again["rows"]] == ["duplicate", "duplicate"]
    month = run("budget-month", {"month": "2024-01"})
    assert month["closing"]["value"] == first["statementClose"]["amount"] == usd("1124.50")
    print("PASS GnuCash 5.10: deposit and debit reconcile to USD 1124.50; second pass adds zero")

    # Connect the same observed bank cash to Invest and verify a portable receipt.
    stock_plan = json.loads((examples / "plan.json").read_text())
    stock_plan.update(age=38, retirementAge=67, years=1, inflationRate=0)
    for key, initial in [("stocks", "25000.00"), ("cash", "5000.00")]:
        stock_plan[key] = {"initialValue": usd(initial), "annualAppreciationRate": 0, "monthlyContribution": usd("0.00")}
    standalone = run("forecast", {"plan": stock_plan, "months": 12})
    assert standalone[0]["netWorth"] == usd("30000.00")
    scenario = {"scenario": "bench"}
    run("create-scenario", {**scenario, "plan": stock_plan})
    run("use-budget-cash", {**scenario, "revision": 1, "action": "link", "month": "2024-01"})
    capture = run("saved-forecast-receipt", {**scenario, "months": 12})
    assert capture["rows"][0]["netWorth"] == usd("26124.50")
    opening = run("budget-records", {})["openingCash"]["value"]
    run("set-opening-cash", {"date": "2024-01-01", "amount": usd("1100"), "revision": opening["revision"]})
    live = run("saved-forecast", {**scenario, "months": 12})
    assert live[0]["netWorth"] == usd("26224.50")
    assert len(capture["rows"]) == 13 and run("replay-forecast", capture) == capture["rows"]
    print("PASS PlanFi Budget to Invest: observed cash, revision change and all 13 original receipt rows")
