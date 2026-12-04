"""Accept a reviewed household forecast and replay it after an expense changes."""
import json
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory


def usd(amount):
    return {"currency": "USD", "amount": amount}


def example(binary, directory):
    def call(operation, request=None, *, stale=False):
        process = subprocess.run(
            [str(binary), "--db", str(directory / "family.sqlite"), "--json", "ops", operation],
            input=json.dumps(request) if request is not None else "", capture_output=True, text=True, timeout=30,
        )
        response = json.loads(process.stdout)
        if stale:
            assert process.returncode == 1 and response["error"]["code"] == "revision_conflict", response
            print(response["error"]["message"])
            return
        if process.returncode or not response["ok"]:
            raise RuntimeError(response)
        return response["result"]

    plan = call("example")["plan"]
    for asset in ("cash", "stocks"):
        plan[asset].update(initialValue=usd("0.00"), monthlyContribution=usd("0.00"), annualAppreciationRate=0)
    plan["inflationRate"] = 0
    call("set-opening-cash", {"date": "2026-11-01", "amount": usd("1475.00")})
    transit = {"id": "transit", "name": "Transit passes", "kind": "expense", "frequency": "monthly",
               "startDate": "2026-11-04", "amount": usd("125.50")}
    entry = call("save-entry", {"entry": transit})
    scenario = call("create-scenario", {"scenario": "river", "plan": plan})
    call("use-budget-cash", {"scenario": "river", "revision": scenario["revision"], "action": "link", "month": "2026-11"})
    for owner, amount in [("Robin", "251.25"), ("Wren", "399.75")]:
        call("save-investment-account", {"account": {"id": owner.lower(), "name": owner + " brokerage",
             "institution": "Example", "kind": "brokerage", "owners": [owner], "asOf": "2026-11-30",
             "balance": {"status": "known", "value": usd(amount)}}})

    query = {"scenario": "river", "accountIds": ["robin", "wren"], "months": 2}
    preview = call("forecast-with-accounts", query)
    assert preview["rows"][0]["cash"] == usd("1349.50")
    assert preview["rows"][0]["netWorth"] == usd("2000.50")
    accepted = {**query, "expectedSourceVersion": preview["sourceVersion"]}
    original = call("saved-forecast-receipt", accepted)
    transit["amount"] = usd("165.50")
    call("save-entry", {"entry": transit, "revision": entry["revision"]})
    call("saved-forecast-receipt", accepted, stale=True)
    refreshed = call("forecast-with-accounts", query)
    current = call("saved-forecast-receipt", {**query, "expectedSourceVersion": refreshed["sourceVersion"]})
    assert current["rows"][0]["netWorth"] == usd("1960.50")
    replayed = call("replay-forecast", original)
    assert replayed == original["rows"] and len(replayed) == 3 and replayed[0]["netWorth"] == usd("2000.50")
    print("Accepted $2,000.50. After the $40 expense change, accepted $1,960.50 and replayed all three original rows.")


if __name__ == "__main__":
    with TemporaryDirectory() as temporary:
        example(Path(sys.argv[1]).resolve(), Path(temporary))
