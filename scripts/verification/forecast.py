"""Project the bundled sample plan. Run python3 forecast.py [path-to-planfi]."""
from decimal import Decimal
import json
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory


def call(binary, database, *args, body=None):
    process = subprocess.run(
        [binary, "--json", "--db", str(database), *args],
        input="" if body is None else json.dumps(body),
        capture_output=True, encoding="utf-8", timeout=30,
    )
    reply = json.loads(process.stdout)
    if reply["apiVersion"] != 1:
        raise RuntimeError("Unsupported PlanFi response version")
    if process.returncode or not reply["ok"]:
        error = reply["error"]
        field = f" ({error['path']})" if "path" in error else ""
        raise RuntimeError(f"{error['code']}{field}: {error['message']}")
    return reply["result"]


def main():
    binary = sys.argv[1] if len(sys.argv) > 1 else "planfi"
    with TemporaryDirectory() as work:
        db = Path(work) / "sample.sqlite"
        request = call(binary, db, "ops", "example", "monthly-saving")
        validation = call(binary, db, "ops", "validate-forecast", body=request)
        for note in validation["notes"]:
            print(f"{note['field']}: {note['message']}", file=sys.stderr)
        rows = call(binary, db, "ops", "forecast", body=request)
        for label, row in [("Opening net worth:", rows[0]), ("After 12 months:  ", rows[12])]:
            money = row["netWorth"]
            if money["currency"] != "USD":
                raise ValueError("Expected a USD forecast")
            print(f"{label} ${Decimal(money['amount']):,.2f}")


if __name__ == "__main__":
    main()
