"""Forecast a saved bill, review its dates, and replay the original after an edit."""
import json
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory


def usd(n):
    return {"currency": "USD", "amount": f"{n:.2f}"}


def example(binary, directory):
    def run(op, request, expected_error=None):
        proc = subprocess.run([str(binary), "--db", str(directory / "bills.sqlite"), "--json", "ops", op],
                              input=json.dumps(request), text=True, capture_output=True, timeout=30)
        response = json.loads(proc.stdout)
        if expected_error:
            assert proc.returncode and response["error"]["code"] == expected_error, response
            return
        if proc.returncode or not response["ok"]:
            raise RuntimeError(response)
        return response["result"]

    run("set-opening-cash", {"date": "2026-01-01", "amount": usd(12000)})
    bill = {"id": "dues", "name": "Building dues", "kind": "expense", "frequency": "monthly",
            "startDate": "2026-02-01", "amount": usd(100)}
    saved = run("save-entry", {"entry": bill})
    account = {"initialValue": usd(0), "monthlyContribution": usd(0), "annualAppreciationRate": 0}
    plan = {"age": 65, "retirementAge": 65, "lifeExpectancy": 90, "years": 2, "desiredAnnualSpend": usd(0),
            "safeWithdrawalRate": 0.04, "inflationRate": 0, "stocks": account, "cash": account}
    elect = {"firstMonth": "2026-02", "entries": [
        {"entryId": "dues", "fromDate": "2026-02-01", "throughDate": "2026-04-30"}]}
    for name in ("balance-only", "with-dues"):
        chosen = {**plan, "budgetExpenseLinks": elect} if name == "with-dues" else plan
        created = run("create-scenario", {"scenario": name, "plan": chosen})
        run("use-budget-cash", {"scenario": name, "revision": created["revision"], "action": "link", "month": "2026-01"})

    query = {"scenario": "with-dues", "months": 3}
    preview = run("forecast-with-accounts", query)
    pin = {**query, "expectedSourceVersion": preview["sourceVersion"]}
    receipt = run("saved-forecast-receipt", pin)
    assert [r["cash"] for r in receipt["rows"]] == [usd(n) for n in (12000, 11900, 11800, 11700)]
    source = preview["budgetExpenseSchedule"]["bills"][0]
    assert source["revision"] == saved["revision"]
    for month, occurrence in enumerate(source["occurrences"], start=2):
        assert occurrence == {"date": f"2026-{month:02}-01", "amount": usd(100)}
        print(source["name"], occurrence["date"], occurrence["amount"]["amount"])
    bill["amount"] = usd(150)
    run("save-entry", {"entry": bill, "revision": saved["revision"]})
    run("saved-forecast-receipt", pin, expected_error="revision_conflict")
    current = run("saved-forecast", query)
    assert [r["cash"] for r in current] == [usd(n) for n in (12000, 11850, 11700, 11550)]
    balance = run("saved-forecast", {**query, "scenario": "balance-only"})
    assert balance[-1]["cash"] == usd(12000)
    assert run("replay-forecast", receipt) == receipt["rows"]
    print("April cash: $11,700 before the edit, $11,550 after it, $12,000 in the balance-only plan.")


if __name__ == "__main__":
    with TemporaryDirectory() as tmp:
        example(Path(sys.argv[1]).resolve(), Path(tmp))
