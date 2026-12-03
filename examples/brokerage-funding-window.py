"""Find a one-time transfer date from checking into a named brokerage."""
import argparse
import json
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory


def usd(amount):
    return {"currency": "USD", "amount": f"{amount:.2f}"}


def internal_transfer(name, day, source, destination, amount):
    return {"id": name, "date": f"2026-01-{day:02d}", "from": source, "to": destination, "amount": usd(amount)}


def compare(binary, directory):
    def run(operation, request):
        command = [str(binary), "--db", str(directory / "household.sqlite"), "--json", "ops", operation]
        proc = subprocess.run(command, input=json.dumps(request), text=True, capture_output=True, timeout=30)
        if proc.returncode:
            raise RuntimeError(f"{operation}: {proc.stdout or proc.stderr}")
        return json.loads(proc.stdout)["result"]

    date = "2026-01-01"
    rent = {"id": "rent", "name": "January rent", "kind": "expense", "frequency": "once",
            "startDate": "2026-01-05", "category": "housing", "amount": usd(1100)}
    run("set-opening-cash", {"date": date, "amount": usd(2500)})
    run("save-entry", {"entry": rent})
    run("save-investment-account", {"account": {
        "id": "broker", "name": "Joint brokerage", "kind": "brokerage", "institution": "Example Custodian",
        "owners": ["Cedar", "Wren"], "asOf": date, "balance": {"status": "known", "value": usd(100)}}})
    request = {"date": date, "throughDate": "2026-01-31", "reserveFloor": usd(1000),
               "shareBps": 5000, "accountId": "broker"}
    accounts = [
        {"id": "checking", "openingCash": {"date": date, "amount": usd(1200)}, "reserveFloor": usd(100), "entries": [rent]},
        {"id": "savings", "openingCash": {"date": date, "amount": usd(1300)}, "reserveFloor": usd(0), "entries": []},
    ]
    def balances():
        return (run("budget-records", {}), run("get-investment-account", {"account": "broker"}))

    before = balances()
    aggregate = run("investable-surplus", request)
    assert aggregate["proposedTransfer"] == usd(200) and "fundingSource" not in aggregate
    results = {}
    for name, transfer_day, incoming, goal, today, low, constraint, first_date in [
        ("early", 4, 600, 200, 200, 700, "household", date),
        ("late", 7, 600, 200, 0, 100, "source", "2026-01-07"),
        ("partial", 4, 125, 125, 125, 225, "source", date),
        ("noDate", 7, 600, 200, 0, 100, "source", None),
    ]:
        transfers = [internal_transfer("top-up", transfer_day, "savings", "checking", incoming)]
        if name == "noDate":
            transfers.append(internal_transfer("return", 20, "checking", "savings", 550))
        source = {"accountId": "checking", "accounts": accounts, "transfers": transfers, "targetTransfer": usd(goal)}
        quote = run("investable-surplus", {**request, "fundingSource": source})
        detail = quote["fundingSource"]
        assert quote["proposedTransfer"] == usd(today)
        assert quote["limitingDate"] == detail["limitingDate"] == "2026-01-05"
        assert detail["accountId"] == "checking" and detail["reserveFloor"] == usd(100)
        assert detail["householdShare"] == usd(200) and detail["closingCash"] == usd(low)
        assert detail["available"] == usd(low - 100) and detail["limitingConstraint"] == constraint
        target = detail["target"]
        assert target["amount"] == usd(goal)
        assert target["status"] == ("feasible" if first_date else "not_feasible") and target.get("earliestDate") == first_date
        if first_date:
            assert target["capacity"] == usd(goal)
            assert target["limitingConstraint"] == ("source" if name == "partial" else "household")
            expected_low_date = first_date if name == "late" else "2026-01-05"
            assert target["sourceLimitingDate"] == target["householdLimitingDate"] == expected_low_date
        else:
            assert not ({"capacity", "sourceLimitingDate", "householdLimitingDate", "limitingConstraint"} & target.keys())
        results[name] = {"today": quote["proposedTransfer"]["amount"], "householdShare": detail["householdShare"]["amount"],
                         "sourceLow": detail["closingCash"]["amount"], "sourceLowDate": detail["limitingDate"],
                         "limitingConstraint": constraint, "target": target["amount"]["amount"],
                         "targetStatus": target["status"], "earliestDate": first_date,
                         "capacityOnEarliestDate": None if not first_date else target["capacity"]["amount"]}
    assert balances() == before
    return results


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    args = parser.parse_args()
    with TemporaryDirectory() as work:
        print(json.dumps(compare(args.binary.resolve(), Path(work)), indent=2))
