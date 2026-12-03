"""Compare keeping a cash dividend with reinvesting it on the same date."""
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
    with tempfile.TemporaryDirectory() as directory:
        for name in ("cash", "reinvest"):
            def run(operation, request):
                reply = subprocess.run(
                    [cli, "--db", str(Path(directory) / f"{name}.sqlite"), "--json", "ops", operation],
                    input=json.dumps(request), capture_output=True, text=True, check=True)
                return json.loads(reply.stdout)["result"]

            case = fixture[name]
            run("save-investment-account", fixture["opening"])
            run("post-brokerage-trade", fixture["buy"])
            receipt = run("post-brokerage-dividend", case["payment"])
            statement = run("save-investment-account", case["statement"])
            assert run("post-brokerage-dividend", case["payment"]) == receipt
            report = run("portfolio-performance", {
                "accountIds": [case["payment"]["account"]],
                "from": fixture["opening"]["account"]["asOf"],
                "through": statement["account"]["asOf"],
            })
            result = report["household"]
            holdings = statement["account"]["holdings"]
            assert holdings[0]["value"]["amount"] == ("550.00" if name == "cash" else "500.00")
            assert [lot["lot"]["shares"] for lot in holdings[1:]] == ([10] if name == "cash" else [10, 1])
            assert [lot["costBasis"]["amount"] for lot in holdings[1:]] == (
                ["500.00"] if name == "cash" else ["500.00", "50.00"])
            assert result["closing"]["value"]["amount"] == "1050.00"
            assert result["recordedDividendIncome"]["amount"] == result["investmentGain"]["value"]["amount"] == "50.00"
            assert result["netExternalFlow"]["amount"] == "0.00" and report["flows"] == []
            print(json.dumps({"choice": name, "cash": holdings[0]["value"], "lots": holdings[1:],
                              "dividend": receipt["dividend"], "performance": result}, indent=2))


if __name__ == "__main__":
    main()
