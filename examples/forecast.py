"""Project the bundled sample plan. Run python3 forecast.py [path-to-planfi]."""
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
        raise RuntimeError(reply["error"]["message"])
    return reply["result"]


def main():
    binary = sys.argv[1] if len(sys.argv) > 1 else "planfi"
    with TemporaryDirectory() as work:
        db = Path(work) / "sample.sqlite"
        plan = call(binary, db, "invest", "example", "plan")
        forecast = call(binary, db, "invest", "forecast", "-monthly", "-months", "12", "-", body=plan)
        rows = forecast["data"]["summary"]
        print(f"Opening net worth: ${rows[0]['_num']['totalNetWorth']:,.2f}")
        print(f"After 12 months:   ${rows[12]['_num']['totalNetWorth']:,.2f}")


if __name__ == "__main__":
    main()
