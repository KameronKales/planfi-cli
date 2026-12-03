"""Reproduce the tax-return overlap for a cash distribution from a designated Roth 401(k)."""
import json
from decimal import Decimal

import pandas as pd
import taxcalc
from taxcalc import Calculator, Policy, Records


def payout_reference():
    assert taxcalc.__version__ == "6.8.5"
    # IRS Notice 2026-13, designated Roth explanation. Line 5b is the
    # nonqualified payment times the earnings fraction, not the entire payment.
    payout = Decimal(1000)
    taxable = payout * (1 - Decimal(8000) / Decimal(10000))
    early = taxable * Decimal("0.10")
    # Tax-Calculator consumes the independently determined Form 5329 tax as
    # e09900. It determines AGI, regular tax and household income tax itself.
    returns = {
        "baseline": (0, 0, 0),
        "early_owner": (payout, taxable, early),
        "preclock_beneficiary": (payout, taxable, 0),
        "qualified_beneficiary": (payout, 0, 0),
        # Changing title to a retained plan interest pays no gross pension.
        # When the administrator distributes the $250 remainder, the same
        # statutory 20% earnings fraction applies to that cash payment.
        "asset_receipt_only": (0, 0, 0),
        "unpaid_death_year_cash": (payout / 4, taxable / 4, 0),
    }
    units = [
        {"RECID": i, "MARS": 1, "XTOT": 1, "age_head": 50, "e00300": 60000,
         "e01500": float(gross), "e01700": float(line5b), "e09900": float(additional)}
        for i, (gross, line5b, additional) in enumerate(returns.values(), 1)
    ]
    records = Records(data=pd.DataFrame(units), start_year=2026, gfactors=None,
                      weights=None, adjust_ratios=None)
    calc = Calculator(policy=Policy(), records=records)
    calc.advance_to_year(2026)
    calc.calc_all()
    observed = {}
    for i, (name, (gross, line5b, additional)) in enumerate(returns.items()):
        observed[name] = {
            "grossPension": int(gross), "taxablePension": int(line5b),
            "additionalTaxInput": int(additional),
            "adjustedGrossIncome": round(float(calc.array("c00100")[i]), 2),
            "regularTax": round(float(calc.array("taxbc")[i]), 2),
            "totalFederalTax": round(float(calc.array("iitax")[i]), 2),
        }
    return {"version": taxcalc.__version__, "year": 2026, "filingStatus": "single",
            "taxpayerAge": 50, "taxableInterest": 60000, "returns": observed}


if __name__ == "__main__":
    print(json.dumps(payout_reference(), indent=2))
