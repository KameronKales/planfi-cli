"""Compare a $10,000 taxable brokerage under explicit cash and stock returns."""
import argparse
from decimal import Decimal
import json
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory


def usd(dollars):
    return {"currency": "USD", "amount": f"{dollars:.2f}"}


def statement(account_id, cash, equity):
    holdings = []
    if cash:
        holdings.append({"name": "Settled cash", "assetClass": "cash", "value": usd(cash)})
    if equity:
        holdings.append({"name": "Example stock", "symbol": "EXAMPLE", "assetClass": "us_equity",
                         "value": usd(equity)})
    return {"id": account_id, "name": account_id, "owners": ["Robin"], "institution": "Example Broker",
            "kind": "brokerage", "asOf": "2026-01-31", "balance": {"status": "known", "value": usd(10000)},
            "holdings": holdings}


def compare(binary, database):
    def run(operation, request):
        response = subprocess.run([binary, "--db", database, "--json", "ops", operation],
                                  input=json.dumps(request), text=True, capture_output=True)
        if response.returncode:
            raise RuntimeError(f"{operation}: {response.stdout or response.stderr}")
        return json.loads(response.stdout)["result"]

    empty = {"initialValue": usd(0), "monthlyContribution": usd(0), "annualAppreciationRate": 0}
    plan = {"age": 40, "retirementAge": 65, "years": 3, "lifeExpectancy": 95,
            "desiredAnnualSpend": usd(0), "safeWithdrawalRate": 0.04, "inflationRate": 0,
            "cash": empty, "stocks": {**empty, "annualAppreciationRate": 0.10}}
    run("set-opening-cash", {"date": "2026-01-01", "amount": usd(1700)})
    scenario = run("create-scenario", {"scenario": "holdings", "plan": plan})
    run("use-budget-cash", {"scenario": "holdings", "action": "link", "month": "2026-01",
                            "revision": scenario["revision"]})

    observed = {}
    for name, cash, equity, year_one, year_two in [
        ("all-cash", 10000, 0, 10000, 10000),
        ("mixed", 4000, 6000, 10600, 11260),
        ("all-stock", 0, 10000, 11000, 12100),
        ("balance-only", 0, 0, 11000, 12100),
    ]:
        account = statement(name, cash, equity)
        run("save-investment-account", {"account": account, "revision": ""})
        request = {"scenario": "holdings", "accountIds": [name], "months": 24,
                   "brokerageAllocation": {"cashAnnualReturn": 0}}
        result = run("forecast-with-accounts", request)
        allocation = result["sources"][0]["brokerageAllocation"]
        assert allocation["settledCash"] == usd(cash) and allocation["invested"] == usd(10000 - cash)
        assert allocation["unclassified"] == usd(10000 - cash - equity)
        series = {}
        for month, brokerage in [(0, 10000), (12, year_one), (24, year_two)]:
            row = result["rows"][month]
            assert row["cash"] == usd(1700) and row.get("brokerageCash", usd(0)) == usd(cash)
            assert row["netWorth"] == usd(1700 + brokerage)
            series[str(month)] = {"checking": row["cash"]["amount"],
                                  "brokerageCash": row.get("brokerageCash", usd(0))["amount"],
                                  "brokerage": f'{Decimal(row["netWorth"]["amount"]) - Decimal(row["cash"]["amount"]):.2f}',
                                  "household": row["netWorth"]["amount"]}
        observed[name] = series
        if name == "mixed":
            higher_interest = run("forecast-with-accounts", {**request, "brokerageAllocation": {"cashAnnualReturn": 0.05}})
            assert higher_interest["rows"][12]["brokerageCash"] == usd(4200)
            assert higher_interest["rows"][12]["netWorth"] == usd(12500)
    return observed


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path, help="Path to a PlanFi CLI with the brokerageAllocation forecast option")
    args = parser.parse_args()
    with TemporaryDirectory() as work:
        print(json.dumps(compare(args.binary.resolve(), Path(work) / "example.sqlite"), indent=2))
