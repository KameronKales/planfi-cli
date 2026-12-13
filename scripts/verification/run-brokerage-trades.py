"""Record a settled buy and sale, retry the sale, then reconcile a real statement."""
import argparse
import json
from pathlib import Path
import subprocess
import tempfile


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("cli", type=Path)
    parser.add_argument("requests", type=Path)
    args = parser.parse_args()
    cli = args.cli.resolve()
    fixture = json.loads(args.requests.read_text())
    with tempfile.TemporaryDirectory() as tmp:
        def run(operation, request):
            result = subprocess.run(
                [cli, "--db", str(Path(tmp) / "household.sqlite"), "--json",
                 "ops", operation], input=json.dumps(request), text=True,
                capture_output=True, check=True)
            return json.loads(result.stdout)["result"]

        run("save-investment-account", fixture["opening"])
        run("post-brokerage-trade", fixture["buy"])
        sale = run("post-brokerage-trade", fixture["sale"])
        assert run("post-brokerage-trade", fixture["sale"]) == sale
        statement = run("save-investment-account", fixture["statement"])
        performance = run("portfolio-performance", {
            "accountIds": [fixture["sale"]["account"]],
            "from": fixture["opening"]["account"]["asOf"],
            "through": fixture["statement"]["account"]["asOf"],
        })
        assert statement["revision"] == "4"
        assert performance["household"]["netExternalFlow"]["amount"] == "0.00"
        assert performance["household"]["investmentGain"]["value"]["amount"] == "93.00"
        cash, stock = statement["account"]["holdings"]
        print(json.dumps({
            "cash": cash["value"], "remainingShares": stock["lot"]["shares"],
            "remainingBasis": stock["costBasis"], "sale": sale["execution"],
            "observedAccountValue": statement["account"]["balance"]["value"],
            "statementRevision": statement["revision"],
        }, indent=2))


if __name__ == "__main__":
    main()
