"""Reproduce the 2026 federal increment with PSLmodels Tax-Calculator 6.8.5."""
import json
import pandas as pd
import taxcalc
from taxcalc import Calculator, Policy, Records


def workplace_return_reference():
    assert taxcalc.__version__ == "6.8.5"
    year = 2026
    cases = [("base", 0, 0), ("qualified_roth_500", 500, 0),
             ("pretax_500", 500, 500), ("pretax_1000", 1000, 1000)]
    rows = [{"RECID": i, "MARS": 1, "age_head": 75, "XTOT": 1, "e00300": 60000,
             "e01500": gross, "e01700": taxable}
            for i, (_, gross, taxable) in enumerate(cases, 1)]
    records = Records(data=pd.DataFrame(rows), start_year=year, gfactors=None, weights=None, adjust_ratios=None)
    model = Calculator(policy=Policy(), records=records)
    model.advance_to_year(year)
    model.calc_all()
    results = {}
    for i, (name, gross, taxable) in enumerate(cases):
        results[name] = {"totalDistribution": gross, "taxableDistribution": taxable,
                         "agi": round(float(model.array("c00100")[i]), 2),
                         "tax": round(float(model.array("iitax")[i]), 2)}
    for row in results.values():
        row["increase"] = round(row["tax"] - results["base"]["tax"], 2)
    assert [results[k]["increase"] for k, _, _ in cases] == [0, 0, 60, 120]
    return {"model": taxcalc.__version__, "year": year, "filingStatus": "single",
            "age": 75, "otherTaxableInterest": 60000, "scenarios": results}


if __name__ == "__main__":
    print(json.dumps(workplace_return_reference(), indent=2))
