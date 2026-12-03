"""Independently verify PlanFi's federal gain and RMD bracket cases with PSL Tax-Calculator."""
from importlib.metadata import version
import json
import runpy
from pathlib import Path

import pandas as pd
from taxcalc import Calculator, Policy, Records


def check_rmd_bracket(group):
    """Isolate the fixed 2026 bracket/base-deduction estimate in household forecasts."""
    plan = group["input"]["plan"]["householdRmd"]
    case = next(c for c in group["cases"] if c["id"] == "first-year-deferral")
    payment = float(case["expected"]["/16/rmd/gross/amount"])
    expected = float(case["expected"]["/16/rmd/federalTax/amount"])
    wages = float(plan["otherOrdinaryIncome"]["amount"])
    year = plan["firstCalendarYear"]
    age = year + 1 - plan["accounts"][0]["birthYear"]
    # Isolate PlanFi's base-only deduction at the owner's payment-year age.
    # This reference is deliberately narrower than an individual tax return.
    policy = Policy()
    policy.adjust({"STD_Aged": [{"year": year, "MARS": "single", "value": 0.}],
                   "SeniorDed_c": [{"year": year, "value": 0.}]})
    units = [dict(RECID=i+1, MARS=1, XTOT=1, age_head=age, e00200=wages,
                  e00200p=wages, e01400=ira) for i, ira in enumerate((0, payment))]
    records = Records(data=pd.DataFrame(units), start_year=year, gfactors=None, weights=None, adjust_ratios=None)
    model = Calculator(policy=policy, records=records)
    model.advance_to_year(year)
    model.calc_all()
    taxable = model.array("c04800")
    before, after = model.array("iitax")
    delta = round(after - before, 2)
    if round(taxable[0], 2) != 38900 or round(taxable[1] - taxable[0], 2) != payment or delta != expected:
        raise ValueError(f"RMD bracket reference: taxable {taxable}, incremental tax {delta}, expected {expected}")
    print(f"PASS first-year-deferral: fixed {year} base deduction and brackets, taxable income "
          f"{taxable[0]:.2f} to {taxable[1]:.2f}, incremental tax {delta:.2f}")


def check_senior_units(group):
    """Compare ordinary tax before and after a distribution using unmodified policy."""
    cases = [case for case in group["cases"] if "reference" in case]
    units = []
    for case in cases:
        ref = case["reference"]
        ages, wages = ref["ages"], ref["wages"]
        for ira in (0, 10000):
            units.append(dict(RECID=len(units)+1, MARS=len(ages), XTOT=len(ages),
                              age_head=ages[0], age_spouse=ages[1] if len(ages)==2 else 0,
                              e00200=wages, e00200p=wages, e01400=ira))
    records = Records(data=pd.DataFrame(units), start_year=2026, gfactors=None,
                      weights=None, adjust_ratios=None)
    model = Calculator(policy=Policy(), records=records)
    model.advance_to_year(2026)
    model.calc_all()
    tax = model.array("iitax")
    taxable = model.array("c04800")
    for i, case in enumerate(cases):
        delta = round(tax[2*i+1] - tax[2*i], 2)
        expected = float(case["expected"]["/1/rmd/federalTax/amount"])
        if delta != expected:
            raise ValueError(f"{case['id']}: independent tax difference {delta}, expected {expected}")
        print(f"PASS {case['id']}: unmodified 2026 taxable income {taxable[2*i]:.2f} "
              f"to {taxable[2*i+1]:.2f}, tax difference {delta:.2f}")


def check_baseline_income_tax(group):
    """Compare absolute regular federal income tax in the matched Owl filing unit."""
    plan = group["input"]["plan"]["householdRmd"]
    year = plan["firstCalendarYear"]
    gross = float(plan["otherOrdinaryIncome"]["amount"])
    ira = float(plan["conversions"][0]["amount"]["amount"])
    units = [dict(RECID=i+1, MARS=1, XTOT=1, age_head=65, e00200=gross,
                  e00200p=gross, e01400=amount) for i, amount in enumerate((0, ira))]
    records = Records(data=pd.DataFrame(units), start_year=year, gfactors=None,
                      weights=None, adjust_ratios=None)
    model = Calculator(policy=Policy(), records=records)
    model.advance_to_year(year)
    model.calc_all()
    expected = group["cases"][0]["expected"]
    baseline = float(expected["/12/rmd/incomeTax/baselineLiability/amount"])
    increment = float(expected["/1/rmd/federalTax/amount"])
    tax = [round(value, 2) for value in model.array("iitax")]
    if tax != [baseline, baseline + increment]:
        raise ValueError(f"Age-65 baseline and converted federal tax: {tax}")
    print(f"PASS age-65 household: unmodified federal iitax {tax[0]:.2f} to {tax[1]:.2f}")


def check_employer_stock_sale(group):
    # At age 60 the 2026 base standard deduction absorbs the $16,100 of wages.
    # Both returns report the $60,000 taxable pension. Only the second sells the stock.
    year = 2026
    units = [dict(RECID=i+1, MARS=1, XTOT=1, age_head=60, e00200=16100,
                  e00200p=16100, e01700=60000, e01500=60000, p23250=gain)
             for i, gain in enumerate((0, 10000))]
    records = Records(data=pd.DataFrame(units), start_year=year, gfactors=None,
                      weights=None, adjust_ratios=None)
    model = Calculator(policy=Policy(), records=records)
    model.advance_to_year(year)
    model.calc_all()
    before, after = model.array("iitax")
    expected = group["cases"][0]["expected"]["/ltcgTaxOnNua"]
    if round(after-before, 2) != expected:
        raise ValueError(f"Employer-stock sale: independent tax difference {after-before}, expected {expected}")
    print(f"PASS immediate employer-stock sale: independent tax difference {after-before:.2f}")


def check_household_ss(group):
    """Compare unmodified 2026 law with the household's two conversion decisions."""
    units = [dict(RECID=i+1, MARS=1, XTOT=1, age_head=65, e00200=21000,
                  e00200p=21000, e02400=24000, e01400=ira) for i, ira in enumerate((0, 1000))]
    records = Records(data=pd.DataFrame(units), start_year=2026, gfactors=None, weights=None, adjust_ratios=None)
    model = Calculator(policy=Policy(), records=records)
    model.advance_to_year(2026)
    model.calc_all()
    expected = [entry["expected"] for entry in group["cases"][:2]]
    taxable = [float(entry["/12/rmd/incomeTax/socialSecurity/taxableBenefits/amount"]) for entry in expected]
    totals = [float(entry["/12/rmd/incomeTax/baselineLiability/amount"])+float(entry["/1/rmd/federalTax/amount"]) for entry in expected]
    for field, amounts in [("c02500", taxable), ("c04800", [850, 2350]), ("iitax", totals)]:
        assert list(model.array(field)) == amounts, (field, model.array(field), amounts)
    print(f"PASS Social Security conversion: c02500 {taxable}, iitax {totals}")


def check_earnings_test_tax(group):
    """Compare federal tax on independently established payments before and after FRA."""
    cases = [case for case in group["cases"] if "reference" in case]
    units = []
    for i, case in enumerate(cases):
        ref = case["reference"]
        units.append(dict(RECID=i+1, MARS=1, XTOT=1, age_head=ref.get("age", 63), e00200=ref["wages"],
                          e00200p=ref["wages"], e02400=ref["benefitsPaid"]))
    records = Records(data=pd.DataFrame(units), start_year=2026, gfactors=None, weights=None, adjust_ratios=None)
    model = Calculator(policy=Policy(), records=records)
    model.advance_to_year(2026)
    model.calc_all()
    for field, path in [("c02500", "socialSecurity/taxableBenefits"), ("iitax", "totalLiability")]:
        expected = [float(case["expected"][f"/12/rmd/incomeTax/{path}/amount"]) for case in cases]
        actual = [round(value, 2) for value in model.array(field)]
        if actual != expected:
            raise ValueError(f"Earnings test {field}: {actual}, expected {expected}")
        print(f"PASS earnings test: {field} {actual}")


def check_roth_earnings_tax(group, exceptions=False):
    """Verify the filing-unit cost of the independently determined Roth earnings."""
    cases = group["cases"] if exceptions else [c for c in group["cases"] if c["id"] in ("early-earnings", "pension-and-earnings")]
    for case in cases:
        pension = float(case["changes"].get("/plan/householdRmd/otherOrdinaryIncome/amount",
                                            group["input"]["plan"]["householdRmd"]["otherOrdinaryIncome"]["amount"]))
        prefix = "/1/rmd/orderedDraws/0/rothTaxation/"
        expected = case["expected"]
        earnings = float(expected[prefix + "taxableEarnings/amount"])
        additional = float(expected[prefix + "additionalTax/amount"])
        units = [dict(RECID=i+1, MARS=1, XTOT=1, age_head=50, e01500=pension, e01700=pension,
                      e01400=ira, e09900=penalty)
                 for i, (ira, penalty) in enumerate([(0, 0), (earnings, 0), (earnings, additional)])]
        records = Records(data=pd.DataFrame(units), start_year=2026, gfactors=None, weights=None, adjust_ratios=None)
        model = Calculator(policy=Policy(), records=records)
        model.advance_to_year(2026)
        model.calc_all()
        base, with_earnings, total = model.array("iitax")
        assert round(with_earnings-base, 2) == float(expected[prefix + "ordinaryTax/amount"])
        assert round(total-with_earnings, 2) == additional
        print(f"PASS {case['id']}: Roth earnings regular tax {with_earnings-base:.2f}, additional {additional:.2f}")


def check_dated_brokerage_rebalance(group):
    """Compare taxable brokerage sale estimates after the ordinary standard deduction."""
    units = []
    for case in group["cases"]:
        ref = case["reference"]
        pension = ref["taxableIncome"] + 16100  # 2026 single, under 65
        for gain in (0, ref["gain"]):
            units.append(dict(RECID=len(units)+1, MARS=1, XTOT=1, age_head=50,
                              e01500=pension, e01700=pension,
                              p22250=gain if ref["term"] == "short" else 0,
                              p23250=gain if ref["term"] == "long" else 0))
    records = Records(data=pd.DataFrame(units), start_year=2026, gfactors=None,
                      weights=None, adjust_ratios=None)
    model = Calculator(policy=Policy(), records=records)
    model.advance_to_year(2026)
    model.calc_all()
    tax = model.array("iitax")
    taxable = model.array("c04800")
    for i, case in enumerate(group["cases"]):
        before = 2*i
        difference = round(tax[before+1] - tax[before], 2)
        expected = float(case["expected"]["/proposal/estimatedTax/amount"])
        if taxable[before] != case["reference"]["taxableIncome"] or difference != expected:
            raise ValueError(f"{case['id']}: taxable={taxable[before]}, incremental tax={difference}, expected={expected}")
        print(f"PASS brokerage {case['id']}: taxable income {taxable[before]:.2f}, incremental iitax {difference:.2f}")


def check_annual_roth_order(group):
    """Verify annual income tax after independently deriving the Roth ordering."""
    cases = [case for case in group["cases"] if case["changes"]["/months"] == 12]
    units = []
    for case in cases:
        expected = case["expected"]
        prefix = "/1/rmd/orderedDraws/0/rothTaxation/"
        taxable = float(expected[prefix + "taxableEarnings/amount"])
        taxable += float(expected["/12/rmd/rothAccounts/1/credited/amount"])
        units.append(dict(RECID=len(units)+1, MARS=1, XTOT=1, age_head=50,
                          e01400=taxable, e09900=float(expected[prefix + "additionalTax/amount"])))
    records = Records(data=pd.DataFrame(units), start_year=2026, gfactors=None,
                      weights=None, adjust_ratios=None)
    model = Calculator(policy=Policy(), records=records)
    model.advance_to_year(2026)
    model.calc_all()
    for case, agi, tax in zip(cases, model.array("c00100"), model.array("iitax")):
        assert round(agi, 2) == 100 and round(tax, 2) == 10, (case["id"], agi, tax)
        print(f"PASS {case['id']}: combined earnings and conversion AGI {agi:.2f}, federal tax {tax:.2f}")


def check_spousal_hsa_compensation(group):
    """Compare employer HSA exclusion using entered wages, not an extra deduction."""
    units = [dict(RECID=i+1, MARS=2, XTOT=2, age_head=40, age_spouse=40,
                  e00200=case["reference"]["wages"], e00200p=40000,
                  e00200s=case["reference"]["wages"]-40000)
             for i, case in enumerate(group["cases"])]
    records = Records(data=pd.DataFrame(units), start_year=2026, gfactors=None,
                      weights=None, adjust_ratios=None)
    model = Calculator(policy=Policy(), records=records)
    model.advance_to_year(2026)
    model.calc_all()
    for case, agi, iitax in zip(group["cases"], model.array("c00100"), model.array("iitax")):
        expected = case["expected"]
        assert round(agi, 2) == case["reference"]["wages"]
        assert round(iitax, 2) == float(expected["/12/rmd/incomeTax/totalLiability/amount"])
        assert round(100000+agi-iitax, 2) == float(expected["/12/cash/amount"])
        print(f"PASS {case['id']}: AGI {agi:.2f}, regular federal tax {iitax:.2f}")


def main():
    if version("taxcalc") != "6.8.5":
        raise SystemExit("Install taxcalc==6.8.5 to reproduce this reference edition")
    suite = Path(__file__).resolve().parents[1] / "examples/financial-cases/planning-conformance.json"
    groups = {g["id"]: g for g in json.loads(suite.read_text())["groups"]}
    workplace_bench = suite.parents[1] / "benchmarks/taxcalc"
    reference = runpy.run_path(str(workplace_bench / "workplace-roth.py"))["workplace_return_reference"]()
    assert reference == json.loads((workplace_bench / "workplace-roth-observed.json").read_text())
    print("PASS designated Roth and pre-tax workplace federal outcomes against the pinned benchmark")
    payouts = runpy.run_path(str(workplace_bench / "workplace-payouts.py"))["payout_reference"]()
    assert payouts == json.loads((workplace_bench / "workplace-payouts-observed.json").read_text())
    print("PASS early owner, pre-clock death and qualified death cash payouts against the pinned federal returns")
    check_spousal_hsa_compensation(groups["spousal-hsa-employer-wages"])
    check_annual_roth_order(groups["annual-roth-conversion-order"])
    check_dated_brokerage_rebalance(groups["dated-brokerage-rebalance"])
    check_dated_brokerage_rebalance(groups["inherited-stock-rebalance"])
    check_household_ss(groups["household-taxable-social-security"])
    check_roth_earnings_tax(groups["early-roth-contributions"])
    check_roth_earnings_tax(groups["roth-ira-exception-amounts"], exceptions=True)
    check_earnings_test_tax(groups["retirement-earnings-test"])
    check_rmd_bracket(groups["rmd"])
    check_senior_units(groups["senior-distribution-tax"])
    check_baseline_income_tax(groups["baseline-income-tax"])
    check_employer_stock_sale(groups["calculator-audit-stock-sale-year"])
    group = groups["gains"]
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
