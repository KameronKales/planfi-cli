"""Verify receipt replay against an installed PlanFi binary. Uses a new SQLite household."""
import json
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory


def call(binary, operation, body=None, *, database=None):
    command = [binary, "--json"]
    if database:
        command.extend(["--db", str(database)])
    process = subprocess.run([*command, "ops", operation], input=json.dumps(body) if body else "",
                             text=True, capture_output=True, timeout=30)
    reply = json.loads(process.stdout)
    if process.returncode or reply.get("ok") is not True or reply.get("apiVersion") != 1:
        raise RuntimeError(f"{operation}: {reply}")
    return reply["result"]


def usd(amount):
    return {"currency": "USD", "amount": amount}


def check_balances(rows, cash, net_worth):
    if len(rows) != 13:
        raise ValueError(f"Expected 13 monthly rows, got {len(rows)}")
    for month, row in enumerate(rows):
        if (row["month"], row["cash"], row["netWorth"]) != (month, usd(cash), usd(net_worth)):
            raise ValueError(f"Unexpected month or balance at offset {month}: {row}")


def trial(binary, directory):
    db = directory / "household.sqlite"
    request = call(binary, "example")
    plan = request["plan"]
    plan.update(age=38, retirementAge=67, inflationRate=0)
    for asset in ("stocks", "cash"):
        plan[asset].update(annualAppreciationRate=0, monthlyContribution=usd("0.00"))
    plan["stocks"]["initialValue"] = usd("25000.00")
    plan["cash"]["initialValue"] = usd("5000.00")
    request["months"] = 12
    independent = call(binary, "forecast", request)
    check_balances(independent, "5000.00", "30000.00")

    scenario = {"scenario": "finch"}
    created = call(binary, "create-scenario", {**scenario, "plan": plan}, database=db)
    opening = {"date": "2024-01-01", "amount": usd("1400.00")}
    written = call(binary, "set-opening-cash", opening, database=db)
    link = call(binary, "use-budget-cash", {**scenario, "revision": created["revision"],
                                            "action": "link", "month": "2024-01"}, database=db)
    observation = link["observation"]["value"]
    if observation != {"selector": "2024-01", "kind": "projected", "asOf": "2024-01-31", "amount": usd("1400.00")}:
        raise ValueError(f"Unexpected cash source: {observation}")

    capture = {**scenario, "months": 12}
    receipt = call(binary, "saved-forecast-receipt", capture, database=db)
    check_balances(receipt["rows"], "1400.00", "26400.00")
    receipt_file = directory / "receipt.json"
    receipt_file.write_text(json.dumps(receipt), encoding="utf-8")
    call(binary, "set-opening-cash", {**opening, "amount": usd("1760.42"),
                                      "revision": written["revision"]}, database=db)
    live = call(binary, "saved-forecast-receipt", capture, database=db)["rows"]
    check_balances(live, "1760.42", "26760.42")

    saved = json.loads(receipt_file.read_text(encoding="utf-8"))
    replay = call(binary, "replay-forecast", saved)
    if replay != receipt["rows"]:
        raise ValueError("Replayed rows differ from the captured rows")
    return {"observation": observation, "independent": independent, "captured": receipt["rows"],
            "liveAfterEdit": live, "replayed": replay}


if __name__ == "__main__":
    with TemporaryDirectory() as work:
        print(json.dumps(trial(str(Path(sys.argv[1]).resolve()), Path(work)), indent=2))
