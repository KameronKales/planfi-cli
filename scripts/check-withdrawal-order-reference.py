#!/usr/bin/env python3
"""Independently solve the published zero-return, zero-tax example with HiGHS.
Run with python -m pip install scipy==1.17.0, then supply the PlanFi CLI path.
"""
import json
import subprocess
import sys
from decimal import Decimal
from pathlib import Path

import scipy
from scipy.optimize import linprog

if scipy.__version__ != "1.17.0":
    sys.exit("Install scipy==1.17.0 to reproduce the reference solver")
fixture = Path(__file__).resolve().parents[1] / "examples/withdrawal-order.json"
for reverse in (False, True):
    request = json.loads(fixture.read_text())
    cfg = request["plan"]["householdRmd"]
    order = cfg["withdrawalOrder"]
    if reverse:
        order.reverse()
    amounts = {"roth": Decimal(cfg["rothAccounts"][0]["openingBalance"]["amount"]),
               "traditional": Decimal(cfg["accounts"][0]["priorDecemberBalance"]["amount"])}
    rows = json.loads(subprocess.check_output(
        [sys.argv[1], "--json", "ops", "forecast"], input=json.dumps(request), text=True))["result"]
    spend = Decimal(request["plan"]["desiredAnnualSpend"]["amount"]) / 12
    for month, row in enumerate(rows[1:], 1):
        # Variables: preferred draw, secondary draw, unmet spending. Funding
        # takes precedence, then the required secondary draw is minimized.
        ids = [source["accountId"] for source in order]
        solution = linprog([0, 1, 2], A_eq=[[1, 1, 1]], b_eq=[float(spend)],
                           bounds=[(0, float(amounts[k])) for k in ids] + [(0, None)],
                           method="highs")
        assert solution.success, solution.message
        expected = [Decimal(str(round(x, 2))) for x in solution.x]
        draws = row["rmd"]["orderedDraws"]
        assert [d["accountId"] for d in draws] == ids
        assert [Decimal(d["net"]["amount"]) for d in draws] == expected[:2]
        assert Decimal(row["retirementSpending"]["unmet"]["amount"]) == expected[2]
        for account, draw in zip(ids, expected):
            amounts[account] -= draw
        assert Decimal(row["rmd"]["accountBalance"]["amount"]) == amounts["traditional"]
        assert Decimal(row["rmd"]["rothAccounts"][0]["balance"]["amount"]) == amounts["roth"]
    print(f"PASS SciPy {scipy.__version__} HiGHS monthly withdrawals, {' then '.join(ids)}: {amounts}")
