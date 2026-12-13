"""Transfer four shares in kind, then sell the transferred lot at its receiving custodian."""
import argparse
import json
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory


def usd(amount):
    return {"currency": "USD", "amount": f"{amount:.2f}"}


def exercise(binary, db):
    def run(operation, request):
        result = subprocess.run([binary, "--db", db, "--json", "ops", operation],
                                input=json.dumps(request), text=True, capture_output=True)
        if result.returncode:
            raise RuntimeError(f"{operation}: {result.stdout or result.stderr}")
        return json.loads(result.stdout)["result"]

    acquired = "2020-03-03"
    def statement(name, date, shares, value, basis, lot_id):
        positions = [{"name": "Settled USD", "assetClass": "cash", "value": usd(0)}]
        if shares:
            positions.append({"name": "Example stock", "symbol": "EXAMPLE", "assetClass": "us_equity",
                              "value": usd(value), "costBasis": usd(basis),
                              "lot": {"id": lot_id, "shares": shares, "acquired": acquired}})
        return {"id": name, "name": name, "institution": f"Example {name.title()} Custody",
                "owners": ["Robin"], "kind": "brokerage", "asOf": date,
                "balance": {"status": "known", "value": usd(value)}, "holdings": positions}

    original_lot = "purchase-2020"
    sending = statement("cedar", "2026-02-27", 10, 500, 300, original_lot)
    receiving = statement("alder", "2026-02-27", 0, 0, 0, None)
    revisions = {a["id"]: run("save-investment-account", {"account": a, "revision": ""})["revision"]
                 for a in (sending, receiving)}
    transfer = {"id": "move-four", "date": "2026-03-02", "fromAccount": "cedar", "toAccount": "alder",
                "fromRevision": revisions["cedar"], "toRevision": revisions["alder"], "lotId": "purchase-2020",
                "shares": 4, "price": usd(50)}
    receipt = run("transfer-brokerage-lot", transfer)
    assert run("transfer-brokerage-lot", transfer) == receipt

    remaining = {}
    movement = receipt["movement"]
    receiving_lot = movement["destinationLotId"]
    assert receiving_lot == transfer["id"] and movement["acquired"] == acquired
    assert movement["allocatedBasis"] == usd(120) and movement["transferValue"] == usd(200)
    assert "execution" not in receipt
    for name, shares, value, basis in [("cedar", 6, 300, 180), ("alder", 4, 200, 120)]:
        snapshot = run("get-investment-account", {"account": name})
        account = snapshot["account"]
        assert snapshot["revision"] == str(int(revisions[name]) + 1)
        assert account["balance"]["value"] == usd(value)
        positions = [h for h in account["holdings"] if h.get("symbol") == "EXAMPLE"]
        assert len(positions) == 1
        position = positions[0]
        assert position["lot"]["shares"] == shares and position["lot"]["acquired"] == acquired
        assert position["costBasis"] == usd(basis) and position["value"] == usd(value)
        assert all(h["value"] == usd(0) for h in account["holdings"] if h["assetClass"] == "cash")
        remaining[name] = {"shares": shares, "marketValue": value, "basis": basis,
                           "acquired": position["lot"]["acquired"], "settledCash": 0}
        lot_id = original_lot if name == "cedar" else receiving_lot
        assert position["lot"]["id"] == lot_id
        # Enter separately observed closing statements for a statement-based return.
        close = statement(name, "2026-03-02", shares, value, basis, lot_id)
        revisions[name] = run("save-investment-account", {"account": close, "revision": snapshot["revision"],
                                                           "reconcileTrades": True})["revision"]
    report = run("portfolio-performance", {"accountIds": ["cedar", "alder"], "from": "2026-02-27",
                                           "through": "2026-03-02"})
    assert len(report["flows"]) == 1
    flow = report["flows"][0]
    assert (flow["kind"], flow["fromAccount"], flow["toAccount"], flow["amount"]) == ("in-kind", "cedar", "alder", usd(200))
    assert report["household"]["netExternalFlow"] == usd(0) and report["household"]["investmentGain"]["value"] == usd(0)
    account_flows = {a["accountId"]: a["performance"]["netExternalFlow"] for a in report["accounts"]}
    assert account_flows == {"cedar": usd(-200), "alder": usd(200)}

    sale = run("post-brokerage-trade", {"account": "alder", "revision": revisions["alder"],
               "trade": {"id": "sell-four", "date": "2026-03-03", "side": "sell", "symbol": "EXAMPLE",
                         "lotId": receiving_lot, "shares": 4, "price": usd(55), "commission": usd(0)}})
    fill = sale["execution"]
    assert fill["term"] == "long" and fill["acquired"] == acquired
    assert fill["allocatedBasis"] == usd(120) and fill["realizedGain"] == usd(100)
    assert sale["account"]["balance"]["value"] == usd(220)
    return {"afterTransfer": remaining, "householdExternalFlow": report["household"]["netExternalFlow"]["amount"],
            "householdGainAtTransfer": report["household"]["investmentGain"]["value"]["amount"], "afterSale": {"proceeds": 220, "allocatedBasis": 120,
            "realizedGain": fill["realizedGain"]["amount"], "term": fill["term"]}}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("cli", type=Path, help="matching PlanFi CLI executable")
    args = parser.parse_args()
    with TemporaryDirectory() as work:
        print(json.dumps(exercise(args.cli.resolve(), Path(work) / "example.sqlite"), indent=2))
