"""Run with Owl 2026.11.19. Its default calendar-year anchor must be 2026."""
import json
from importlib.metadata import version

import time_machine
from owlplanner import Plan

@time_machine.travel("2026-12-02T12:00:00+00:00", tick=True)
def run(conversion):
    plan = Plan(["Finch"], ["1961-01-02"], [66], f"Fixed conversion {conversion}")
    if list(plan.year_n) != [2026, 2027]:
        raise RuntimeError("Anchor the process date to 2026 for this dated comparison")
    plan.setAccountBalances(taxable=[10_000], taxDeferred=[100_000], taxFree=[0],
                            startDate="01-01", units="1")
    plan.setAllocationRatios("individual", generic=[[[0, 0, 0, 100], [0, 0, 0, 100]]])
    plan.setRates("user", values=[0., 0., 0., 0.])
    plan.setDividendRate(0.)
    plan.setHeirsTaxRate(0.)
    plan.setSpendingProfile("flat")
    people = plan.zeroWagesAndContributions()
    timeline = people["Finch"]
    timeline.loc[timeline.year >= 2026, "other inc"] = 55_000
    timeline.loc[timeline.year >= 2026, "Roth conv fixed"] = True
    timeline.loc[timeline.year == 2026, "Roth conv"] = conversion
    plan.setContributions(people)
    plan.solve("maxBequest", {
        "solver": "HiGHS", "units": "1", "netSpending": 55_000,
        "spendingSlack": 0, "withMedicare": "none", "withdrawalOrder": "taxable_first",
    })
    assert plan.caseStatus == "solved", plan.caseStatus
    result = {
        "year": int(plan.year_n[0]), "otherIncome": float(plan.other_inc_in[0, 0]),
        "conversion": float(plan.x_in[0, 0]), "magi": float(plan.MAGI_n[0]),
        "taxableOrdinaryIncome": float(plan.G_n[0]), "deduction": float(plan.e_n[0]),
        "federalOrdinaryIncomeTax": round(float(plan.T_n[0]), 2),
        "spending": float(plan.g_n[0]), "openingBalances": plan.b_ijn[0, :3, 0].tolist(),
        "endingBalances": plan.b_ijn[0, :3, 1].tolist(),
        "withdrawals": plan.w_ijn[0, :3, 0].tolist(),
    }
    assert result["conversion"] == conversion
    return result

if __name__ == "__main__":
    result = {"owl": version("owlplanner"), "highspy": version("highspy"),
              "baseline": run(0), "converted": run(10_000)}
    result["incrementalFederalTax"] = round(result["converted"]["federalOrdinaryIncomeTax"]
                                             - result["baseline"]["federalOrdinaryIncomeTax"], 2)
    print(json.dumps(result, indent=2))
