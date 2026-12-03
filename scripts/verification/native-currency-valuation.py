"""Read dated foreign statements and household totals in USD using a temporary PlanFi household."""
import argparse
from copy import deepcopy
import json
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory


def run_example(binary, fixture):
    with TemporaryDirectory() as temp:
        database = Path(temp) / "household.sqlite"

        def run(operation, request):
            process = subprocess.run([binary, "--db", database, "--json", "ops", operation],
                                     input=json.dumps(request), text=True, capture_output=True)
            if process.returncode:
                raise RuntimeError(process.stdout or process.stderr)
            return json.loads(process.stdout)["result"]

        domestic = {"id": "domestic", "name": "Domestic cash", "institution": "Example US custodian",
                    "owners": ["Robin"], "kind": "brokerage", "asOf": "2026-01-31",
                    "balance": {"status": "known", "value": {"currency": "USD", "amount": "10.00"}}}
        run("save-investment-account", {"account": domestic})
        request = deepcopy(fixture)
        quote = deepcopy(request["nativeStatement"]["quote"])
        first = run("save-investment-account", request)
        revision = first["revision"]
        for date, quantity, rate in [("2026-02-28", "100.00", "1.20"),
                                     ("2026-03-31", "100.00", None),
                                     ("2026-04-30", "0.00", None),
                                     ("2026-05-31", "0.01", "1.50")]:
            request["revision"] = revision
            request["account"]["asOf"] = date
            statement = request["nativeStatement"]
            statement["amount"] = quantity
            if rate is None:
                statement.pop("quote", None)
            else:
                statement["quote"] = {**quote, "rate": rate, "date": date}
            revision = run("save-investment-account", request)["revision"]

        # Read all five reports after recording the last observation.
        rows = []
        for date in ["2026-01-31", "2026-02-28", "2026-03-31", "2026-04-30", "2026-05-31"]:
            report = run("list-investment-accounts", {"asOf": date})
            foreign = next(a for a in report["accounts"] if a["account"]["id"] == fixture["account"]["id"])
            native = foreign["nativeStatement"]
            saved_quote = native.get("quote", {})
            balance = foreign["account"]["balance"]
            rows.append({"date": date, "nativeCurrency": native["currency"], "nativeAmount": native["amount"],
                         "quoteDate": saved_quote.get("date"), "usdPerUnit": saved_quote.get("rate"),
                         "source": saved_quote.get("source"), "foreignUSD": balance.get("value", {}).get("amount"),
                         "knownHouseholdUSD": report["knownBalanceTotal"]["amount"],
                         "unknownAccounts": report["unknownBalanceCount"]})
        return rows


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("fixture", type=Path, nargs="?", default=(Path(__file__).resolve().parents[2] / "examples").joinpath("native-currency-statement.json"))
    args = parser.parse_args()
    print(json.dumps(run_example(args.binary.resolve(), json.loads(args.fixture.read_text())), indent=2))
