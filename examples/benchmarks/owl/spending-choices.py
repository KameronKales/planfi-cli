"""Reproduce the two-year, all-cash Owl optimization in spending-choices-observed.json."""
import argparse
import json
from importlib.metadata import version
from pathlib import Path

import time_machine
from owlplanner import Plan


@time_machine.travel("2026-12-02T12:00:00+00:00", tick=True)
def solve(bequest):
    plan = Plan(["Sam"], ["1961-01-02"], [66], "Flat spending")
    assert list(plan.year_n) == [2026, 2027]
    plan.setAccountBalances(taxable=[16_000], taxDeferred=[0], taxFree=[0],
                            startDate="01-01", units="1")
    plan.setAllocationRatios("individual", generic=[[[0, 0, 0, 100], [0, 0, 0, 100]]])
    plan.setRates("user", values=[0., 0., 0., 0.])
    plan.setDividendRate(0.)
    plan.setHeirsTaxRate(0.)
    plan.setSpendingProfile("flat")
    plan.setContributions(plan.zeroWagesAndContributions())
    plan.solve("maxSpending", {"solver": "HiGHS", "bequest": bequest, "units": "1",
                              "spendingSlack": 0, "withMedicare": "none"})
    assert plan.caseStatus == "solved", plan.caseStatus
    return {"bequest": bequest, "annualSpending": plan.g_n.tolist(),
            "taxableCashAtYearEnd": plan.b_ijn[0, 0, 1:].tolist()}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, help="Write the JSON observations separately from solver diagnostics")
    args = parser.parse_args()
    versions = {package: version(package) for package in ("owlplanner", "highspy")}
    assert versions == {"owlplanner": "2026.11.19", "highspy": "1.16.0"}, versions
    observations = {**versions, "cases": [solve(floor) for floor in (4000, 10000, 16000)]}
    result = json.dumps(observations, indent=2)
    if args.output:
        args.output.write_text(result + "\n")
    else:
        print(result)
