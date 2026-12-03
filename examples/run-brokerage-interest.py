"""Post actual bank-sweep interest and compare an equal owner contribution."""
import argparse
from decimal import Decimal
import json
from pathlib import Path
import subprocess
import tempfile


def usd(amount):
    return {"currency": "USD", "amount": f"{amount:.2f}"}


def statement(date, cash):
    return {"id": "oak", "name": "Oak brokerage", "kind": "brokerage", "owners": ["Robin"],
            "institution": "Example Broker", "asOf": date,
            "balance": {"status": "known", "value": usd(cash)},
            "holdings": [{"name": "Settled USD", "assetClass": "cash", "value": usd(cash)}]}


def exercise(binary, directory):
    observed = {}
    for label, deposit, interest in [("interest", "0", "4.17"), ("owner-deposit", "4.17", "0"),
                                     ("both", "20", "4.17")]:
        db = Path(directory) / f"sweep-{label}.sqlite"

        def run(op, request):
            result = subprocess.run([binary, "--db", db, "--json", "ops", op],
                                    input=json.dumps(request), text=True, capture_output=True, check=True)
            return json.loads(result.stdout)["result"]

        deposit, interest = Decimal(deposit), Decimal(interest)
        cash = Decimal("1000")
        revision = run("save-investment-account", {"account": statement("2026-01-02", cash)})["revision"]
        if deposit:
            # The owner's actual deposit is an external flow. Save the statement showing it.
            run("save-investment-flow", {"id": "owner", "date": "2026-01-03", "toAccount": "oak",
                                         "amount": usd(deposit)})
            cash += deposit
            revision = run("save-investment-account", {"revision": revision,
                           "account": statement("2026-01-03", cash)})["revision"]
        if interest:
            request = {"account": "oak", "revision": revision,
                       "interest": {"id": "bank-sweep", "date": "2026-01-20", "amount": usd(interest)}}
            credit = run("post-brokerage-interest", request)
            assert credit["interest"]["cashChange"] == usd(interest)
            cash += interest
            assert credit["account"]["holdings"][0]["value"] == usd(cash)
            revision = credit["revision"]
        close = run("save-investment-account", {"revision": revision, "reconcileTrades": bool(interest),
                    "account": statement("2026-01-31", cash)})
        if interest:
            assert run("post-brokerage-interest", request) == credit
        report = run("portfolio-performance", {"accountIds": ["oak"], "from": "2026-01-02", "through": "2026-01-31"})
        result = report["household"]
        assert report["accounts"][0]["performance"] == result
        assert result["recordedDividendIncome"] == usd(0)
        assert result["recordedInterestIncome"] == usd(interest)
        assert result["investmentGain"]["value"] == usd(interest)
        assert result["netExternalFlow"] == usd(deposit)
        observed[label] = {"cash": close["account"]["balance"]["value"]["amount"],
                           "interest": result["recordedInterestIncome"]["amount"],
                           "netExternalFlow": result["netExternalFlow"]["amount"],
                           "gain": result["investmentGain"]["value"]["amount"]}
    return observed


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("cli", type=Path)
    args = parser.parse_args()
    with tempfile.TemporaryDirectory() as directory:
        print(json.dumps(exercise(args.cli.resolve(), directory), indent=2))
