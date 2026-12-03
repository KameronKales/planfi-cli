"""Compare two priorities for assigning one household's unassigned dollars."""
import argparse
import json
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory


def usd(amount):
    return {"currency": "USD", "amount": amount}


def compare(binary, database):
    def run(operation, request):
        proc = subprocess.run(
            [str(binary), "--db", str(database), "--json", "ops", operation],
            input=json.dumps(request), text=True, capture_output=True, timeout=30,
        )
        if proc.returncode:
            raise RuntimeError(f"{operation}: {proc.stdout or proc.stderr}")
        return json.loads(proc.stdout)["result"]

    date = "2026-04-01"
    run("set-opening-cash", {"date": date, "amount": usd("1000.00")})
    for category, amount in [("roof", "200.00"), ("rent", "625.00")]:
        run("move-category-funds", {
            "id": f"opening-{category}", "date": date, "to": category, "amount": usd(amount),
        })
    insurance = {"category": "insurance", "target": usd("120.00"), "dueDate": "2026-05-01"}
    roof = {"category": "roof", "target": usd("1000.00"), "dueDate": "2026-07-01"}

    before = run("category-envelopes", {"date": date})
    assert before["cash"] == usd("1000.00") and before["unassigned"] == usd("175.00")
    cases = [
        ("insuranceFirst", [insurance, roof], ["120.00", "55.00"], ["0.00", "211.67"]),
        ("roofFirst", [roof, insurance], ["175.00", "0.00"], ["91.67", "120.00"]),
    ]
    results = {}
    for name, targets, proposals, shortfalls in cases:
        quote = run("quote-envelope-priorities", {"date": date, "targets": targets})
        assert quote["date"] == date
        assert quote["totalRequired"] == usd("386.67")
        assert quote["totalProposed"] == usd("175.00")
        assert quote["totalShortfall"] == usd("211.67")
        assert [item["category"] for item in quote["items"]] == [target["category"] for target in targets]
        assert [item["proposed"] for item in quote["items"]] == [usd(amount) for amount in proposals]
        assert [item["shortfall"] for item in quote["items"]] == [usd(amount) for amount in shortfalls]
        assert run("category-envelopes", {"date": date}) == before
        results[name] = quote
    return results


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    args = parser.parse_args()
    with TemporaryDirectory() as directory:
        result = compare(args.binary.resolve(), Path(directory) / "household.sqlite")
        print(json.dumps(result, indent=2))
