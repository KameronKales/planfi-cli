"""Merge a selected claiming comparison into the synthetic plan and replay every month.

    ./planfi ops sample compare-social-security-claiming | \
      python3 examples/social-security-claiming/replay.py ./planfi
"""

import json
from decimal import Decimal
from pathlib import Path
import subprocess
import sys


def run(binary, operation, request):
    result = subprocess.run(
        [binary, "--json", "ops", operation],
        input=json.dumps(request), text=True, capture_output=True, check=False,
    )
    if result.returncode:
        sys.exit(result.stdout or result.stderr)
    return json.loads(result.stdout)["result"]


def month_index(month):
    year, number = map(int, month.split("-"))
    return year * 12 + number - 1


def main():
    binary = sys.argv[1]
    comparison = run(binary, "compare-social-security-claiming", json.load(sys.stdin))
    if comparison["status"] != "complete":
        sys.exit("Unsupported election. Inspect the reasons in the comparison.")
    fragment = comparison["forecastInputs"]
    if fragment["status"] != "available":
        sys.exit(fragment["reason"])

    plan = json.loads(Path(__file__).with_name("base-plan.json").read_text())
    for field in ("earners", "socialSecurity", "lifeEvents"):
        plan[field] = fragment[field]
    winner = comparison["bestPair"]
    pair = next(p for p in comparison["pairs"] if all(p[k] == v for k, v in winner.items()))
    expected = [Decimal(0)]  # Forecast row 0 holds opening balances.
    for period in pair["periods"]:
        months = month_index(period["endMonth"]) - month_index(period["startMonth"])
        total = sum(Decimal(r["total"]["amount"]) for r in period["recipients"])
        expected.extend([total] * months)
    expected.append(Decimal(0))  # The final death ends both payments.

    request = {"plan": plan, "months": len(expected) - 1}
    run(binary, "validate-forecast", request)
    rows = run(binary, "forecast", request)
    if len(rows) != len(expected):
        sys.exit(f"Expected {len(expected)} rows, received {len(rows)}")
    for month, (row, wanted) in enumerate(zip(rows, expected)):
        actual = Decimal(row["retirementSpending"]["funded"]["amount"])
        if actual != wanted:
            sys.exit(f"Forecast month {month} funded {actual}, expected {wanted}. "
                     "This fixture assumes monthly spending exceeds all benefits.")
    label = f'{winner["aAgeMonths"]}/{winner["bAgeMonths"]}' if "bAgeMonths" in winner else f'{winner["aAgeMonths"]}'
    print(f'{label} months, '
          f'{fragment["originMonth"]} origin, {len(rows)} rows verified, '
          f'${sum(expected):,.2f} funded.')


if __name__ == "__main__":
    main()
