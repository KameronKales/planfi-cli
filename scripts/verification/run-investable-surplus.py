"""Quote a proposed cash investment while protecting the household's bills and reserves."""
from copy import deepcopy
import argparse
import json
from pathlib import Path
import subprocess
import tempfile


def exercise(binary, fixture):
    binary = Path(binary).resolve()
    bundle = json.loads(Path(fixture).read_text())
    def trial(bill_amount, moves, short_horizon=False):
        with tempfile.TemporaryDirectory() as directory:
            def run(name, q):
                p = subprocess.run([str(binary), "--db", str(Path(directory)/"house.sqlite"), "--json", "ops", name],
                                   text=True, input=json.dumps(q), capture_output=True, check=True)
                return json.loads(p.stdout)["result"]
            run("set-opening-cash", bundle["opening"])
            bill = deepcopy(bundle["bill"])
            bill["entry"]["amount"]["amount"] = bill_amount
            run("save-entry", bill)
            account = run("save-investment-account", bundle["account"])
            for move in moves:
                run("move-category-funds", bundle[move])
            query = bundle["query"].copy()
            if short_horizon:
                query["throughDate"] = "2026-01-10"
            envelopes = run("category-envelopes", {"date": query["date"]})
            report = run("investable-surplus", query)
            assert run("get-investment-account", {"account": query["accountId"]}) == account
            assert run("category-envelopes", {"date": query["date"]}) == envelopes
            assert run("investable-surplus", query) == report
            return {"date":report["limitingDate"], "unreserved":report["unreservedCash"]["amount"],
                    "surplus":report["surplus"]["amount"], "proposal":report["proposedTransfer"]["amount"]}

    cases = [
        ("ordinary", "1100.00", (), False, "2026-01-05", "200.00"),
        ("largerBill", "1400.00", (), False, "2026-01-05", "50.00"),
        ("belowFloor", "1600.00", (), False, "2026-01-05", "0.00"),
        ("roofReserved", "1100.00", ("roof",), False, "2026-01-05", "100.00"),
        ("sameRentFunded", "1100.00", ("roof", "rent"), False, "2026-01-01", "100.00"),
        ("schoolReserved", "1100.00", ("school",), False, "2026-01-20", "25.00"),
        ("shortHorizon", "1100.00", ("school",), True, "2026-01-05", "200.00"),
        ("fractionalCent", "1099.97", (), False, "2026-01-05", "200.01"),
    ]
    result={}
    for label,bill,moves,short,date,proposal in cases:
        row=trial(bill,moves,short)
        assert (row["date"],row["proposal"])==(date,proposal),(label,row)
        result[label]=row
    return result


if __name__ == "__main__":
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary",type=Path)
    parser.add_argument("fixture",nargs="?",type=Path,default=(Path(__file__).resolve().parents[2] / "examples").joinpath("investable-surplus.json"))
    args=parser.parse_args()
    print(json.dumps(exercise(args.binary,args.fixture),indent=2))
