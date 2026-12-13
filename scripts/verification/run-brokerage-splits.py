"""Reconcile two lots after a forward or reverse stock split with a local PlanFi CLI."""
import argparse
import json
from pathlib import Path
import subprocess
import tempfile


def usd(amount):
    return {"currency": "USD", "amount": amount}


def known(amount):
    return {"status": "known", "value": usd(amount)}


def cash(amount):
    return {"name": "Settled cash", "assetClass": "cash", "value": usd(amount)}


def position(identifier, date, quantity, amount):
    return {"name": "DEMO", "symbol": "DEMO", "assetClass": "us_equity", "value": usd(amount),
            "costBasis": usd(amount), "lot": {"id": identifier, "acquired": date, "shares": quantity}}


def exercise(cli, directory):
    cases = {}
    for new, old, after in [(2, 1, [6, 3]), (1, 2, [1.5, 0.75])]:
        name = f"{new}-for-{old}"
        db = Path(directory) / f"{name}.sqlite"

        def run(op, request):
            reply = subprocess.run([cli, "--db", db, "--json", "ops", op], input=json.dumps(request),
                                   text=True, capture_output=True, check=True)
            return json.loads(reply.stdout)["result"]

        account = {"id": "juniper", "name": "Juniper brokerage", "owners": ["Avery"],
                   "institution": "Example Broker", "kind": "brokerage", "asOf": "2026-01-02",
                   "balance": known("1000.00"), "holdings": [cash("1000.00")]}
        run("save-investment-account", {"account": account})
        for revision, date, qty in [("1", "2026-01-05", 3), ("2", "2026-01-06", 1.5)]:
            run("post-brokerage-trade", {"account": "juniper", "revision": revision, "trade": {
                "id": f"buy-{revision}", "date": date, "side": "buy", "symbol": "DEMO",
                "shares": qty, "price": usd("40.00"), "commission": usd("0.00")}})
        split = {"account": "juniper", "revision": "3", "split": {
            "id": "issuer-split", "date": "2026-01-15", "symbol": "DEMO", "newShares": new, "oldShares": old}}
        first = run("post-brokerage-split", split)
        assert [lot["before"] for lot in first["split"]["lots"]] == [3, 1.5]
        assert [lot["after"] for lot in first["split"]["lots"]] == after
        account["asOf"] = "2026-01-31"
        account["holdings"] = [cash("820.00"), position("buy-1", "2026-01-05", after[0], "120.00"),
                               position("buy-2", "2026-01-06", after[1], "60.00")]
        observed = run("save-investment-account", {"account": account, "revision": "4", "reconcileTrades": True})
        perf = run("portfolio-performance", {
            "accountIds": ["juniper"], "from": "2026-01-02", "through": "2026-01-31"})
        assert perf["household"]["investmentGain"] == known("0.00")
        assert perf["household"]["netExternalFlow"] == usd("0.00") and not perf["flows"]
        assert run("post-brokerage-split", split) == first
        cash_line, *lots = observed["account"]["holdings"]
        cases[name] = {"cash": cash_line["value"]["amount"], "quantities": [str(h["lot"]["shares"]) for h in lots],
                       "basis": [h["costBasis"]["amount"] for h in lots], "value": perf["household"]["closing"]["value"]["amount"]}
        if new == 2:
            sale = run("post-brokerage-trade", {"account": "juniper", "revision": "5", "trade": {
                "id": "sell-after-split", "date": "2026-02-02", "side": "sell", "symbol": "DEMO",
                "lotId": "buy-2", "shares": 1.5, "price": usd("22.00"), "commission": usd("0.00")}})
            assert sale["execution"]["allocatedBasis"] == usd("30.00") and sale["execution"]["realizedGain"] == usd("3.00")
            assert sale["account"]["holdings"][2]["lot"]["shares"] == 1.5
    return cases


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("cli", type=Path)
    args = parser.parse_args()
    with tempfile.TemporaryDirectory() as directory:
        print(json.dumps(exercise(args.cli.resolve(), directory), indent=2))
        print("The forward-split sale realized $3.00 on $30.00 basis.")


if __name__ == "__main__":
    main()
