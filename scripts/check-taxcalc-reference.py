"""Independently verify PlanFi's federal gain cases with PSL Tax-Calculator."""
from importlib.metadata import version
import json
from pathlib import Path

import pandas as pd
from taxcalc import Calculator, Policy, Records


def main():
    if version("taxcalc") != "6.8.5":
        raise SystemExit("Install taxcalc==6.8.5 to reproduce this reference edition")
    suite = Path(__file__).resolve().parents[1] / "examples/financial-cases/planning-conformance.json"
    group = next(group for group in json.loads(suite.read_text())["groups"] if group["id"] == "gains")
    year = group["input"]["taxYear"]
    records = []
    for case in group["cases"]:
        ref = case["reference"]
        for gain in (0, ref["realizedGain"]):
            records.append(dict(RECID=len(records)+1, MARS=1, XTOT=1, age_head=40,
                                e00200=ref["wages"], e00200p=ref["wages"], p23250=gain))
    data = Records(data=pd.DataFrame(records), start_year=year, gfactors=None, weights=None, adjust_ratios=None)
    model = Calculator(policy=Policy(), records=data)
    model.advance_to_year(year)
    model.calc_all()
    taxable = model.array("c04800")
    tax = model.array("iitax")
    for i, case in enumerate(group["cases"]):
        before, after = 2*i, 2*i+1
        ref = case["reference"]
        delta = round(tax[after] - tax[before], 2)
        expected_proceeds = case["expected"]["/afterTaxProceeds"]
        if (taxable[before] != case["changes"]["/ordinaryTaxableIncome"]
                or delta != ref["incrementalFederalTax"]
                or round(ref["saleProceeds"] - delta, 2) != expected_proceeds):
            raise ValueError(f"{case['id']}: c04800={taxable[before]}, iitax delta={delta}, "
                             f"PlanFi expectation={expected_proceeds}")
        print(f"PASS {case['id']}: tax year {year}, baseline taxable income {taxable[before]:.2f}, "
              f"iitax {tax[before]:.2f} to {tax[after]:.2f}, difference {delta:.2f}")


if __name__ == "__main__":
    main()
