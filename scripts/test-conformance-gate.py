"""Prove an incorrect financial expectation fails the actual CLI conformance gate."""
import json
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory


def main():
    binary = Path(sys.argv[1]).resolve()
    cases = Path(__file__).resolve().parents[1] / "examples/financial-cases"
    if len(sys.argv) == 3:
        cases = Path(sys.argv[2]).resolve()
    suite = json.loads((cases / "planning-conformance.json").read_text())
    group = next(group for group in suite["groups"] if group["id"] == "wash")
    case = next(case for case in group["cases"] if case["id"] == "roth_ira-+30d-100")
    # Mistakenly treat an IRA like a taxable replacement. Only mutate the test copy.
    case["expected"]["/basisAdjustment"] = 400
    cash = next(group for group in suite["groups"] if group["id"] == "daily-cash")
    same_day = next(row for row in cash["cases"] if row["id"] == "same-day")
    same_day["expected"]["/days/4/closing/value/amount"] = "50.01"
    # The positive gate runs every case. Bind the negative control's timeout
    # to just the two intentionally incorrect cases as the full suite grows.
    suite["groups"] = [dict(group, cases=[case]), dict(cash, cases=[same_day])]
    with TemporaryDirectory() as directory:
        fixture, report = (Path(directory) / name for name in ("bad.json", "result.json"))
        fixture.write_text(json.dumps(suite))
        run = subprocess.run([sys.executable, str(cases / "check_conformance.py"), str(binary),
                              "--suite", str(fixture), "--report", str(report)],
                             cwd=directory, capture_output=True, text=True, timeout=120)
        rows = json.loads(report.read_text())["results"]
        failed = [(r["id"], r["details"]) for r in rows if r["status"] == "FAIL"]
        expected = [("wash/" + case["id"], ["/basisAdjustment: expected 400, got 0"]),
                    ("daily-cash/same-day", ["/days/4/closing/value/amount: expected '50.01', got '50.00'"])]
        if run.returncode != 1 or sorted(failed) != sorted(expected):
            raise RuntimeError(f"Negative control failed: exit={run.returncode}, failures={failed}")
        for name, details in failed:
            print(f"PASS negative control: exit 1; {name} {details[0]}")


if __name__ == "__main__":
    main()
