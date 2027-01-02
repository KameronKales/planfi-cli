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
    state_roth = json.loads((cases / "groups" / "compare-roth-conversions-state-tax-2026.json").read_text())
    ma_surtax = next(row for row in state_roth["cases"] if row["id"] == "ma-surtax-single-below-threshold")
    # Mistakenly omit the MA 4% surtax above $1,107,750 ($10.00 instead of $14.00). Only mutate the test copy.
    ma_surtax["expected"]["/candidates/5/deltaStateIncomeTax/amount"] = "10.00"
    a3_payload = json.loads((cases / "groups" / "autonomous-close-standing-auth.json").read_text())
    a3_f1_group = next(g for g in a3_payload["groups"] if g["id"] == "a3-autonomous-close-f1-f2")
    a3_f1_case = next(row for row in a3_f1_group["cases"] if row["id"] == "f1-eligible-cutoff-zero-touch-close-98765-44")
    # Mistakenly shift exact-cent Case F1 closing net worth by +1 cent ($98,765.45 instead of $98,765.44).
    a3_f1_case["expected"]["/summary/closingNetWorth/value/amount"] = "98765.45"
    a3_f4_group = next(g for g in a3_payload["groups"] if g["id"] == "a3-materiality-restatement-f3-f4")
    a3_f4_case = next(row for row in a3_f4_group["cases"] if row["id"] == "f4-cascading-restatement-rev1-preserved-and-bridge-2200")
    # Mistakenly double-count the carried-forward -$40.00 shift in May's NetWorthBridge ($2,160.00 instead of $2,200.00).
    a3_f4_case["expected"]["/netWorthChange/value/amount"] = "2160.00"
    # The positive gate runs every case. Bind the negative control's timeout
    # to just the intentionally incorrect cases as the full suite grows.
    suite["groups"] = [
        dict(group, cases=[case]),
        dict(cash, cases=[same_day]),
        dict(state_roth, cases=[ma_surtax]),
        dict(a3_f1_group, cases=[a3_f1_case]),
        dict(a3_f4_group, cases=[a3_f4_case]),
    ]
    with TemporaryDirectory() as directory:
        fixture, report = (Path(directory) / name for name in ("bad.json", "result.json"))
        fixture.write_text(json.dumps(suite))
        run = subprocess.run([sys.executable, str(cases / "check_conformance.py"), str(binary),
                              "--suite", str(fixture), "--report", str(report)],
                             cwd=directory, capture_output=True, text=True, timeout=120)
        rows = json.loads(report.read_text())["results"]
        failed = [(r["id"], r["details"]) for r in rows if r["status"] == "FAIL"]
        expected = [
            ("wash/" + case["id"], ["/basisAdjustment: expected 400, got 0"]),
            ("daily-cash/same-day", ["/days/4/closing/value/amount: expected '50.01', got '50.00'"]),
            ("compare-roth-conversions-state-tax-2026/ma-surtax-single-below-threshold",
             ["/candidates/5/deltaStateIncomeTax/amount: expected '10.00', got '14.00'"]),
            ("a3-autonomous-close-f1-f2/f1-eligible-cutoff-zero-touch-close-98765-44",
             ["/summary/closingNetWorth/value/amount: expected '98765.45', got '98765.44'"]),
            ("a3-materiality-restatement-f3-f4/f4-cascading-restatement-rev1-preserved-and-bridge-2200",
             ["/netWorthChange/value/amount: expected '2160.00', got '2200.00'"]),
        ]
        if run.returncode != 1 or sorted(failed) != sorted(expected):
            raise RuntimeError(f"Negative control failed: exit={run.returncode}, failures={failed}")
        for name, details in failed:
            print(f"PASS negative control: exit 1; {name} {details[0]}")


if __name__ == "__main__":
    main()
