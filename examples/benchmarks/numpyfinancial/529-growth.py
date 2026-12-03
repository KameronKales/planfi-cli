"""Reproduce the investment-growth leg with numpy-financial 1.0.0.

The schedules are independent legal controls. numpy-financial prices each dated
cash flow, it does not determine whether a 529-to-Roth transfer is eligible.
"""
import json

import numpy_financial as npf

if npf.__version__ != "1.0.0":
    raise RuntimeError("use numpy-financial==1.0.0")

schedules = {"before-anniversary": [0, 7500], "on-anniversary": [7500, 4500],
             "previous-transfers": [500], "last-cent": [0.01]}
observed = {
    case: round(sum(float(npf.fv(.10, 2 - i, 0, -x)) for i, x in enumerate(transfers)), 2)
    for case, transfers in schedules.items()
}
print(json.dumps(observed, indent=2))
