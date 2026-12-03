"""Review spending from completed statements and preview a detached retirement plan."""
import argparse
import json
from pathlib import Path
import subprocess
import tempfile


def exercise(binary, fixture):
    binary = Path(binary).resolve()
    bundle = json.loads(Path(fixture).read_text())
    with tempfile.TemporaryDirectory() as scratch:
        def operation(name, request):
            proc = subprocess.run(
                [str(binary), "--db", str(Path(scratch) / "house.sqlite"), "--json", "ops", name],
                input=json.dumps(request), capture_output=True, text=True, check=True)
            return json.loads(proc.stdout)["result"]

        operation("import-bank-statement", bundle["statement"])
        for close in bundle["closes"][:2]:
            receipt = operation("finish-bank-reconciliation", close)
            assert receipt["status"] == "reconciled"
        q = bundle["query"]
        first = operation("retirement-spending-baseline", q)
        assert first["status"] == "complete" and first["desiredAnnualSpend"]["amount"] == "6300.00"
        alternate = operation("retirement-spending-baseline", {**q, "categories": ["groceries", "one-time"]})
        assert alternate["desiredAnnualSpend"]["amount"] == "12300.00"
        march_request = {**q, "lastMonth": "2026-03"}
        missing = operation("retirement-spending-baseline", march_request)
        assert missing["status"] == "incomplete" and "desiredAnnualSpend" not in missing
        operation("finish-bank-reconciliation", bundle["closes"][2])
        three = operation("retirement-spending-baseline", march_request)
        assert three["desiredAnnualSpend"]["amount"] == "4200.00"
        # This example plan has no linked bills. Include each cost once when preparing your own plan.
        plan = {**bundle["plan"], "desiredAnnualSpend": first["desiredAnnualSpend"]}
        rows = operation("forecast", {"plan": plan, "months": 1})
        assert rows[1]["retirementSpending"]["required"]["amount"] == "525.00"
        return {"monthlyNet": [m["net"]["amount"] for m in first["months"]],
                "februaryClosing": receipt["bankClose"]["value"]["amount"],
                "annual": first["desiredAnnualSpend"]["amount"], "includingRoof": alternate["desiredAnnualSpend"]["amount"],
                "afterEmptyMarch": three["desiredAnnualSpend"]["amount"], "firstRetirementMonth": "525.00"}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("fixture", nargs="?", type=Path, default=(Path(__file__).resolve().parents[2] / "examples").joinpath("retirement-spending-baseline.json"))
    args = parser.parse_args()
    print(json.dumps(exercise(args.binary, args.fixture), indent=2))
