"""Compare a specific-lot sale on its first anniversary and one day later."""
import argparse
import json
from pathlib import Path
import subprocess
import tempfile


def usd(amount):
    return {"currency": "USD", "amount": amount}


def exercise(binary, directory):
    results = []
    for day, term, tax in [("2026-03-03", "short", "44.00"), ("2026-03-04", "long", "30.00")]:
        db = Path(directory) / f"sale-{day}.sqlite"

        def run(operation, request):
            proc = subprocess.run([binary, "--db", db, "--json", "ops", operation],
                                  input=json.dumps(request).encode("utf-8"), capture_output=True, check=True)
            return json.loads(proc.stdout)["result"]

        account = {"id": "alder", "name": "Alder account", "owners": ["Robin"], "institution": "Example",
                   "kind": "brokerage", "asOf": day, "balance": {"status": "known", "value": usd("1020.00")},
                   "holdings": [{"name": "Settled USD", "assetClass": "cash", "value": usd("20.00")},
                                {"name": "Ordinary stock", "assetClass": "us_equity", "symbol": "EX",
                                 "lot": {"id": "purchase", "acquired": "2025-03-03", "shares": 10},
                                 "value": usd("1000.00"), "costBasis": usd("800.00")}]}
        saved = run("save-investment-account", {"account": account})
        assert saved["account"]["holdings"][1]["term"] == term
        rebalance = run("rebalance-with-accounts", {"accountIds": ["alder"], "filingStatus": "single",
                        "ordinaryTaxableIncome": usd("100000.00"), "taxYear": 2026,
                        "targets": [{"assetClass": "bonds", "targetPct": 1}]})
        assert rebalance["proposal"]["estimatedTax"] == usd(tax)
        sale = {"account": "alder", "revision": saved["revision"],
                "trade": {"id": "sale", "date": day, "side": "sell", "symbol": "EX", "lotId": "purchase",
                          "shares": 10, "price": usd("100.00"), "commission": usd("0.00")}}
        posted = run("post-brokerage-trade", sale)
        receipt = posted["execution"]
        assert receipt["term"] == term and receipt["acquired"] == "2025-03-03"
        assert receipt["allocatedBasis"] == usd("800.00") and receipt["realizedGain"] == usd("200.00")
        assert len(posted["account"]["holdings"]) == 1 and posted["account"]["holdings"][0]["value"] == usd("1020.00")
        assert run("post-brokerage-trade", sale) == posted
        results.append({"saleDate": day, "acquired": receipt["acquired"], "term": term,
                        "gain": receipt["realizedGain"]["amount"], "estimatedTax": tax})
    return results


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("cli", type=Path, help="matching PlanFi CLI executable")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory() as directory:
        print(json.dumps(exercise(args.cli.resolve(), directory), indent=2))
