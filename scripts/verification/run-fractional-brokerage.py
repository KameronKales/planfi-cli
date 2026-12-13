"""Reinvest three dividends at $50, reconcile the lots, and sell a fractional lot."""
import argparse
import json
from pathlib import Path
import subprocess
import tempfile
from copy import deepcopy


def usd(amount):
    return {"currency": "USD", "amount": amount}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("cli", type=Path)
    parser.add_argument("requests", type=Path, help="brokerage-dividends.json")
    args = parser.parse_args()
    cli = args.cli.resolve()
    base = json.loads(args.requests.read_text())
    cases = [("12.50", 0.25, "1012.50"), ("25.00", 0.5, "1025.00"), ("50.00", 1, "1050.00")]
    with tempfile.TemporaryDirectory() as tmp:
        for index, (amount, shares, close) in enumerate(cases):
            def run(op, body):
                proc = subprocess.run([cli, "--db", str(Path(tmp) / f"{index}.sqlite"),
                                      "--json", "ops", op], input=json.dumps(body),
                                      capture_output=True, text=True, check=True)
                return json.loads(proc.stdout)["result"]

            run("save-investment-account", base["opening"])
            run("post-brokerage-trade", base["buy"])
            case = deepcopy(base["reinvest"])
            payment = case["payment"]
            payment["dividend"]["amount"] = usd(amount)
            payment["dividend"]["reinvestment"]["shares"] = shares
            receipt = run("post-brokerage-dividend", payment)
            statement = case["statement"]
            statement["account"]["balance"]["value"] = usd(close)
            lot = statement["account"]["holdings"][2]
            lot.update(value=usd(amount), costBasis=usd(amount))
            lot["lot"]["shares"] = shares
            observed = run("save-investment-account", statement)
            assert run("post-brokerage-dividend", payment) == receipt
            cash, original, bought = observed["account"]["holdings"]
            assert cash["value"] == usd("500.00") and original["costBasis"] == usd("500.00")
            assert original["lot"]["shares"] == 10 and bought["lot"]["shares"] == shares
            assert bought["costBasis"] == usd(amount)
            perf = run("portfolio-performance", {"accountIds": ["juniper"], "from": "2026-01-02",
                                                 "through": "2026-01-31"})["household"]
            assert perf["closing"]["value"] == usd(close)
            assert perf["recordedDividendIncome"] == perf["investmentGain"]["value"] == usd(amount)
            assert perf["netExternalFlow"] == usd("0.00")
            print(f"Dividend ${amount}: {10+shares:g} shares, $500 cash, ${close} close, $0 external flow.")
            if shares == 0.25:
                for revision, (sold, basis) in enumerate([(0.0625, "3.13"), (0.1875, "9.37")], start=4):
                    fill = run("post-brokerage-trade", {"account": "juniper", "revision": str(revision), "trade": {
                        "id": f"sale-{revision}", "date": "2026-02-01", "side": "sell", "symbol": "DEMO",
                        "lotId": bought["lot"]["id"], "shares": sold, "price": usd("40.00"),
                        "commission": usd("0.00")}})
                    assert fill["execution"]["allocatedBasis"] == usd(basis)
                    if revision == 4:
                        remaining = fill["account"]["holdings"][2]
                        assert remaining["lot"]["shares"] == 0.1875 and remaining["costBasis"] == usd("9.37")
                    else:
                        assert len(fill["account"]["holdings"]) == 2
                    print(f"Sold {sold} shares, assigned ${basis} basis.")


if __name__ == "__main__":
    main()
