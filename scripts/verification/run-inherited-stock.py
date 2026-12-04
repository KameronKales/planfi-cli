"""Compare inherited and purchased stock in the public brokerage ledger."""
import argparse
import json
from pathlib import Path
import subprocess
import tempfile


def usd(value):
    return {"currency": "USD", "amount": f"{value:.2f}"}


def exercise(cli, directory):
    results = []
    for acquisition, term, estimated_tax in [("inherited", "long", 15), ("purchase", "short", 22)]:
        db = Path(directory) / (acquisition + ".sqlite")

        def run(operation, payload):
            reply = subprocess.run([cli, "--db", db, "--json", "ops", operation],
                                   input=json.dumps(payload).encode("utf-8"), capture_output=True, check=True)
            return json.loads(reply.stdout)["result"]

        stock = {"name": "Ten shares", "assetClass": "us_equity", "symbol": "EX",
                 "lot": {"id": "lot", "acquired": "2026-02-01", "acquisitionType": acquisition, "shares": 10},
                 "value": usd(1100), "costBasis": usd(1000)}
        account = {"id": "example", "name": "Taxable investment account", "owners": ["Alder"],
                   "kind": "brokerage", "institution": "Example", "asOf": "2026-03-01",
                   "balance": {"status": "known", "value": usd(1100)},
                   "holdings": [{"name": "Settled USD", "assetClass": "cash", "value": usd(0)}, stock]}
        initial = run("save-investment-account", {"account": account})
        assert initial["account"]["holdings"][1]["term"] == term
        rebalance = run("rebalance-with-accounts", {"accountIds": ["example"], "taxYear": 2026,
                        "ordinaryTaxableIncome": usd(100000), "filingStatus": "single",
                        "targets": [{"assetClass": "bonds", "targetPct": 1}]})
        assert rebalance["proposal"]["estimatedTax"] == usd(estimated_tax)
        sale = {"account": "example", "revision": initial["revision"], "trade": {
                "id": "disposed", "side": "sell", "date": "2026-03-01", "symbol": "EX", "lotId": "lot",
                "shares": 10, "price": usd(110), "commission": usd(0)}}
        posted = run("post-brokerage-trade", sale)
        receipt = posted["execution"]
        assert receipt["allocatedBasis"] == usd(1000) and receipt["realizedGain"] == usd(100)
        assert receipt["acquired"] == "2026-02-01" and receipt["term"] == term
        assert receipt["acquisitionType"] == acquisition and run("post-brokerage-trade", sale) == posted
        results.append({"acquisitionType": acquisition, "acquired": receipt["acquired"],
                        "saleDate": sale["trade"]["date"], "gain": receipt["realizedGain"]["amount"],
                        "term": term, "estimatedFederalTax": f"{estimated_tax:.2f}"})
    return results


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("cli", type=Path)
    args = parser.parse_args()
    with tempfile.TemporaryDirectory() as directory:
        print(json.dumps(exercise(args.cli.resolve(), directory), indent=2))
