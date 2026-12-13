"""Compare observed USD portfolio returns with dated benchmark closes in temporary households."""
import argparse
from decimal import Decimal
import json
from math import isclose
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory


def money(amount):
    return {"currency": "USD", "amount": f"{Decimal(str(amount)):.2f}"}


def exercise(binary):
    binary = Path(binary).resolve()

    def operation(db, name, request):
        proc = subprocess.run([binary, "--db", db, "--json", "ops", name], input=json.dumps(request),
                              capture_output=True, text=True)
        if proc.returncode:
            raise ValueError(f"{name}: {proc.stdout or proc.stderr}")
        return json.loads(proc.stdout)["result"]

    def statement(db, date, amount, revision):
        account = {"id": "brokerage", "name": "Example brokerage", "owners": ["Robin"],
                   "kind": "brokerage", "institution": "Demo custodian", "asOf": date,
                   "balance": {"status": "known", "value": money(amount)}}
        operation(db, "save-investment-account", {"account": account, "revision": revision})

    def report(db, start, end, first, last, basis, source):
        return operation(db, "portfolio-performance", {"accountIds": ["brokerage"], "from": start,
                         "through": end, "benchmark": {"name": "Comparison series", "source": source,
                         "currency": "USD", "basis": basis, "observations": [
                             {"date": start, "level": first}, {"date": end, "level": last}]}})

    def deposit(db, date, amount):
        operation(db, "save-investment-flow", {"id": "deposit", "date": date,
                  "toAccount": "brokerage", "amount": money(amount)})

    def near(actual, expected):
        assert isclose(actual, float(expected), abs_tol=1e-12, rel_tol=1e-12), (actual, expected)

    with TemporaryDirectory() as scratch:
        fees = []
        start, end = "2021-01-14", "2021-01-15"
        # Published Portfolio Performance share-1 example, in a constant currency.
        price_rate = Decimal("15.05") / Decimal("15.21") - 1
        for fee in (3, 0):
            db = Path(scratch) / f"fee-{fee}.sqlite"
            statement(db, start, 0, "")
            statement(db, end, "150.50", "1")
            deposit(db, end, 150 + fee)
            result = report(db, start, end, 15.21, 15.05, "price", "Portfolio Performance benchmark tutorial")
            comparison = result["benchmark"]
            actual = Decimal("150.50") / (150 + fee) - 1
            near(comparison["return"], price_rate)
            near(result["household"]["timeWeightedReturn"], actual)
            near(comparison["differenceToPriceIndexPoints"], 100 * (actual - price_rate))
            assert "activeReturnPoints" not in comparison
            fees.append({"fee": fee, "gainUSD": result["household"]["investmentGain"]["value"]["amount"],
                         "householdPercent": float(100 * actual),
                         "priceIndexPercent": 100 * comparison["return"],
                         "differenceToPriceIndexPoints": comparison["differenceToPriceIndexPoints"]})

        flows = []
        start, mid, end = "2024-12-31", "2025-06-30", "2025-12-31"
        for contribution in (0, 990):
            db = Path(scratch) / f"flow-{contribution}.sqlite"
            statement(db, start, 100, "")
            statement(db, mid, 110, "1")
            closing = (110 + contribution) * Decimal(".90")
            statement(db, end, closing, "2")
            if contribution:
                deposit(db, "2025-07-01", contribution)
            result = report(db, start, end, 100, 99, "total_return", "Synthetic reinvested-income series")
            comparison = result["benchmark"]
            near(result["household"]["timeWeightedReturn"], -.01)
            near(comparison["return"], -.01)
            near(comparison["activeReturnPoints"], 0)
            flows.append({"depositUSD": contribution, "gainUSD": result["household"]["investmentGain"]["value"]["amount"],
                          "activeReturnPoints": comparison["activeReturnPoints"],
                          "annualizedPersonalPercent": 100 * result["household"]["annualizedMoneyWeightedReturn"]})
        assert [x["gainUSD"] for x in fees] == ["-2.50", "0.50"]
        assert [x["gainUSD"] for x in flows] == ["-1.00", "-100.00"]
        near(flows[0]["annualizedPersonalPercent"], -1)
        assert flows[1]["annualizedPersonalPercent"] < -16
        return {"feeComparison": fees, "contributionComparison": flows}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    print(json.dumps(exercise(parser.parse_args().binary), indent=2))
