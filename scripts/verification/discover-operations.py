"""Discover this PlanFi binary's operations and run its bundled savings forecast."""
import argparse
import json
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory


def discover(binary, database):
    def command(args, request=None, success=True):
        completed = subprocess.run(
            [str(binary), "--db", str(database), *args],
            input=request if request is not None else "", text=True, capture_output=True, timeout=30,
        )
        if (completed.returncode == 0) != success:
            raise RuntimeError(f"{args}: {completed.stdout or completed.stderr}")
        return completed.stdout

    listed = command(["--json", "ops", "list"])
    assert listed == command(["--json", "ops", "catalog"])
    entries = {entry["name"]: entry for entry in json.loads(listed)["result"]}
    expected_access = {"quote-envelope-target": "read", "compare-retirement-spending": "read", "forecast": "none"}
    for name, access in expected_access.items():
        assert entries[name]["householdAccess"] == access
        contract = json.loads(command(["--json", "ops", "schema", name]))["result"]
        assert contract["requestSchema"] and contract["resultSchema"]

    missing = "made-up-forecast"
    assert missing not in entries
    error = json.loads(command(["--json", "ops", "schema", missing], success=False))
    assert error["error"]["code"] == "invalid_input"
    sample = command(["ops", "example", "monthly-saving"])
    rows = json.loads(command(["--json", "ops", "forecast"], sample))["result"]
    assert len(rows) == 13
    assert rows[0]["netWorth"] == {"currency": "USD", "amount": "30000.00"}
    assert rows[12]["netWorth"] == {"currency": "USD", "amount": "36187.26"}
    assert not database.exists()
    return {"operations": len(entries), "access": expected_access, "opening": rows[0]["netWorth"],
            "month12": rows[12]["netWorth"], "householdCreated": database.exists()}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    args = parser.parse_args()
    with TemporaryDirectory() as directory:
        print(json.dumps(discover(args.binary.resolve(), Path(directory) / "unused.sqlite"), indent=2))
