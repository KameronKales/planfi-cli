"""Compare PlanFi to independently observed peers using invented households."""
from copy import deepcopy
import argparse
import runpy
import json
from pathlib import Path
from decimal import Decimal
from math import isclose
import subprocess
import tempfile

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("binary", type=Path)
args = parser.parse_args()
binary = args.binary.resolve()
here = Path(__file__).resolve().parent
examples = here.parent

def read_json(path):
    return json.loads(path.read_bytes())

def usd(amount):
    return {"currency": "USD", "amount": amount}

def as_decimal(money):
    return Decimal(money["amount"])

with tempfile.TemporaryDirectory() as directory:
    def run(op, request, database="trial.sqlite"):
        result = subprocess.run(
            [str(binary), "--db", directory + "/" + database, "--json", "ops", op],
            input=json.dumps(request).encode("utf-8"), capture_output=True, check=True)
        return json.loads(result.stdout)["result"]

    ss_inputs = read_json(here / "owl/social-security-claiming-inputs.json")
    ss_observed = read_json(here / "owl/social-security-claiming-observed.json")
    base = ss_inputs["arguments"]
    for case in ss_inputs["cases"]:
        birth_years = case.get("yobs", base["yobs"])
        spouses = [
            {"birthDate": f"{year}-{month:02}-{day:02}", "monthlyPia": usd(f"{pia:.2f}"),
             "deathMonth": f"{base['thisyear'] + years}-01"}
            for year, month, day, pia, years in zip(birth_years, base["mobs"], base["tobs"],
                                                    base["pias"], base["horizons"], strict=True)
        ]
        a, b = case["ages"]
        query = {"spouses": spouses, "claimPairs": [{"aAgeMonths": a * 12, "bAgeMonths": b * 12}]}
        row = run("compare-social-security-claiming", query)["pairs"][0]
        observation = ss_observed[case["id"]]
        for year, peer in observation["fullYearMonthlyUSD"].items():
            period = next(p for p in row["periods"] if p["startMonth"] <= f"{year}-01"
                          and p["endMonth"] > f"{year}-12")
            payable = [as_decimal(person["total"]) for person in period["recipients"]]
            if case["id"] == "70-and-66":
                # Owl retains fractional rates. SSA truncates the two components separately.
                unrounded_b = {"2031": 2800 / 3, "2035": 4300 / 3, "2045": 3720}
                assert isclose(peer[1], unrounded_b[year], rel_tol=1e-12)
                assert payable[1] == {"2031": 933, "2035": 1433, "2045": 3719}[year]
                assert isclose(payable[0], peer[0], abs_tol=1e-8)
            else:
                assert all(isclose(paid, observed, abs_tol=1e-8)
                           for paid, observed in zip(payable, peer, strict=True)), (case["id"], year)
        if case["id"] == "70-and-62":
            assert isclose(observation["householdLifetimeUSD"], 1143720, abs_tol=1e-6)
            assert as_decimal(row["lifetimeBenefits"]) - 1143720 == 700 + 3720 + 500
    print("PASS Owl 2026.11.19: five married claiming strategies, full-year rates and $4,920 timing difference")

    peer_spending = read_json(here / "owl/spending-choices-observed.json")
    cash_plan = read_json(examples / "retirement-spending-baseline.json")["plan"]
    cash_plan["years"] = 2
    cash_plan["cash"]["initialValue"] = usd("16000.00")
    run("create-scenario", {"scenario": "all-cash", "plan": cash_plan}, "spending.sqlite")
    for observed in peer_spending["cases"]:
        maximum = Decimal(str(observed["annualSpending"][0]))
        assert all(Decimal(str(value)) == maximum for value in observed["annualSpending"])
        winner = usd(f"{maximum:.2f}")
        # One more cent per month must breach the bequest in this declining-cash case.
        query = {"scenario": "all-cash", "annualSpending": [winner, usd(f"{maximum + Decimal('0.12'):.2f}")],
                 "cashFloor": usd(f"{observed['bequest']:.2f}")}
        for months, closing in zip((12, 24), observed["taxableCashAtYearEnd"], strict=True):
            compared = run("compare-retirement-spending", {**query, "months": months}, "spending.sqlite")
            choice = compared["choices"][0]
            assert choice["annualSpending"] == winner and choice["feasible"]
            assert as_decimal(choice["terminalCash"]) == Decimal(str(closing))
        assert compared["highestFeasible"] == winner
        assert not compared["choices"][1]["feasible"]
    print("PASS Owl 2026.11.19 / HiGHS 1.16.0: three two-year spending maxima, six annual cash closes")

    native_runner = runpy.run_path(str(examples.parent / "scripts/verification/native-currency-valuation.py"))
    native_fixture = read_json(examples / "native-currency-statement.json")
    native_rows = {row["date"]: row for row in native_runner["run_example"](binary, native_fixture)}
    for snapshot in read_json(here / "gnucash/native-currency-observed.json"):
        mark = native_rows[snapshot["date"]]
        assert Decimal(mark["foreignUSD"]) * 100 == snapshot["foreignCentsUSD"]
        assert Decimal(mark["knownHouseholdUSD"]) * 100 == snapshot["totalCentsUSD"]
    print("PASS GnuCash 5.10: two historical EUR/USD marks, native cent rounding and domestic USD inclusion")

    peer = read_json(here / "gnucash/reimbursements-observed.json")
    claims = runpy.run_path(str(examples.parent / "scripts/verification/reimbursement-claims.py"))
    denied = claims["example"](binary, Path(directory) / "reimbursement.sqlite", "written-off")
    for keys, fields in [("partialReimbursementCents", ("februaryChecking", "februaryHouseholdCost", "februaryOwed")),
                         ("expenseWriteoffCents", ("finalChecking", "finalHouseholdCost", "finalOwed"))]:
        for account, field in zip(("travel_cash", "family_travel", "owed"), fields):
            assert Decimal(denied[field]) * 100 == peer[keys][account]
    print("PASS GnuCash 5.10: checking, household cost and claim receivable after reimbursement and denial")

    owl = read_json(here / "owl/observed.json")
    joint = read_json(examples / "joint-life-rmd.json")
    ira = joint["plan"]["householdRmd"]["accounts"][0]
    for peer in owl["jointLife"]:
        ira["beneficiary"]["spouseBirthDate"] = f"{2026-peer['age']}-05-12"
        january = run("forecast", joint)[1]
        determination = january["rmd"]["accounts"][0]["determination"]
        assert determination["divisor"] == peer["divisor"]
        assert determination["requiredGross"] == january["cash"] == usd(f"{peer['rmd']:.2f}")
    print("PASS Owl 2026.11.19: three sole-spouse IRA age pairs, divisors, gross payments and cash")
    marketplace = read_json(examples / "marketplace-household.json")
    conversion = marketplace["plan"]["householdRmd"]["conversions"].pop()
    for peer in owl["marketplace"]:
        if peer["conversion"]:
            marketplace["plan"]["householdRmd"]["conversions"] = [conversion]
        last = run("forecast", marketplace)[-1]
        annual = last["marketplacePremiums"]["annual"]
        actual = [annual["magi"], annual["netPremium"], annual["federalIncomeTax"], last["cash"],
                  last["rmd"]["accountBalance"], last["rmd"]["rothAccounts"][0]["balance"]]
        assert actual == [usd(f"{peer[k]:.2f}") for k in ("income", "cost", "tax", "cash", "ira", "roth")]
    print("PASS Owl 2026.11.19: Marketplace premium, federal tax, and three accounts around $62,600 MAGI")
    fixture = read_json(examples / "baseline-income-tax.json")
    plan = fixture["plan"]
    rmd = plan["householdRmd"]
    assert plan["cash"]["initialValue"] == usd("10000")
    conversion = rmd["conversions"].pop()
    baseline = run("forecast", fixture)
    rmd["conversions"].append(conversion)
    converted = run("forecast", fixture)
    for rows, case in [(baseline, "baseline"), (converted, "converted")]:
        # These two independent engines start from the same cash and pay their own tax.
        tax = sum(Decimal(row["rmd"]["incomeTax"]["totalLiability"]["amount"]) for row in rows)
        assert tax == Decimal(str(owl[case]["federalOrdinaryIncomeTax"])), (case, tax)
        ending = owl[case]["endingBalances"]
        last = rows[-1]
        actual = [last["cash"], last["rmd"]["accountBalance"], last["rmd"]["rothAccounts"][0]["balance"]]
        assert actual == [usd(f"{value:.2f}") for value in ending], (case, actual, ending)
    assert converted[1]["rmd"]["conversionTaxFromCash"] == usd(f'{owl["incrementalFederalTax"]:.2f}')
    print("PASS Owl 2026.11.19: federal tax USD 3454.00/4654.00 and all six ending balances from USD 10000.00 opening cash")

    charity = read_json(examples / "qualified-charitable-distribution.json")
    for key in ["rmdWithGift", "rmdNoGift"]:
        if key == "rmdNoGift":
            del charity["plan"]["householdRmd"]["qualifiedCharitableDistributions"]
        rows = run("forecast", charity)
        peer = owl[key]
        annual_tax = sum(Decimal(row["rmd"]["incomeTax"]["totalLiability"]["amount"]) for row in rows)
        assert annual_tax == Decimal(str(peer["federalOrdinaryIncomeTax"]))
        assert rows[-1]["cash"] == usd(f'{peer["endingBalances"][0]:.2f}')
        assert rows[-1]["rmd"]["accountBalance"] == usd(f'{peer["endingBalances"][1]:.2f}')
        assert rows[1]["rmd"]["gross"] == usd(f'{peer["withdrawals"][1]:.2f}')
        if key == "rmdWithGift":
            assert rows[-1]["rmd"]["qualifiedCharitableYearMagi"] == usd(f'{peer["magi"]:.2f}')
    print("PASS Owl 2026.11.19: direct charity gift, IRA/cash and USD 4,174 versus 4,654 federal tax")
    statement = read_json(examples / "bank-statement.json")
    assert statement["statement"] == (here / "gnucash/statement.ofx").read_text(encoding="utf-8")
    run("set-opening-cash", {"date": "2024-01-01", "amount": usd("1000.00")})
    first = run("import-bank-statement", statement)
    again = run("import-bank-statement", statement)
    assert [r["status"] for r in first["rows"]] == ["new", "new"]
    assert [r["status"] for r in again["rows"]] == ["duplicate", "duplicate"]
    month = run("budget-month", {"month": "2024-01"})
    assert month["closing"]["value"] == first["statementClose"]["amount"] == usd("1124.50")
    reconciliation = run("finish-bank-reconciliation", {
        "destination":"checking", "date":"2024-01-31", "opening":{"date":"2024-01-01","amount":usd("1000.00")}
    })
    assert reconciliation["status"] == "reconciled"
    assert reconciliation["calculated"]["value"] == usd("1124.50") and reconciliation["difference"]["value"] == usd("0.00")
    print("PASS GnuCash 5.10: deposit and debit reconcile to USD 1124.50; second pass adds zero")

    # Connect the same observed bank cash to Invest and verify a portable receipt.
    stock_plan = read_json(examples / "plan.json")
    stock_plan.update(age=38, retirementAge=67, years=1, inflationRate=0)
    for key, initial in [("stocks", "25000.00"), ("cash", "5000.00")]:
        stock_plan[key] = {"initialValue": usd(initial), "annualAppreciationRate": 0, "monthlyContribution": usd("0.00")}
    standalone = run("forecast", {"plan": stock_plan, "months": 12})
    assert standalone[0]["netWorth"] == usd("30000.00")
    scenario = {"scenario": "bench"}
    run("create-scenario", {**scenario, "plan": stock_plan})
    run("use-budget-cash", {**scenario, "revision": 1, "action": "link", "month": "2024-01"})
    capture = run("saved-forecast-receipt", {**scenario, "months": 12})
    assert capture["rows"][0]["netWorth"] == usd("26124.50")
    opening = run("budget-records", {})["openingCash"]["value"]
    run("set-opening-cash", {"date": "2024-01-01", "amount": usd("1100"), "revision": opening["revision"]})
    live = run("saved-forecast", {**scenario, "months": 12})
    assert live[0]["netWorth"] == usd("26224.50")
    assert len(capture["rows"]) == 13 and run("replay-forecast", capture) == capture["rows"]
    print("PASS PlanFi Budget to Invest: observed cash, revision change and all 13 original receipt rows")

    # Repeat the tax calculation with linked opening cash from Budget. A new
    # observation changes liquidity, while the saved receipt freezes its source.
    tax_case = {"scenario": "tax-bench"}
    opening = run("budget-records", {})["openingCash"]["value"]
    run("set-opening-cash", {"date": "2024-01-01", "amount": usd("9875.43"), "revision": opening["revision"]})
    run("create-scenario", {**tax_case, "plan": plan})
    run("use-budget-cash", {**tax_case, "revision": 1, "action": "link", "month": "2024-01"})
    captured = run("saved-forecast-receipt", {**tax_case, "months": 12})
    # Existing January transactions add $124.50 to the opening observation.
    assert captured["rows"][0]["cash"] == usd("9999.93")
    assert captured["rows"][12]["cash"] == usd("5345.93")
    assert captured["rows"][12]["rmd"]["incomeTax"]["settlementPaid"] == usd("3454.00")
    opening = run("budget-records", {})["openingCash"]["value"]
    run("set-opening-cash", {"date": "2024-01-01", "amount": usd("9975.43"), "revision": opening["revision"]})
    assert run("saved-forecast", {**tax_case, "months": 12})[12]["cash"] == usd("5445.93")
    assert run("replay-forecast", captured) == captured["rows"]
    print("PASS Budget-linked tax: all 13 receipt rows replay after a USD 100.00 cash change")

    # Actual edits the effective transaction. PlanFi also keeps the OFX correction
    # chain and the original closed receipt. Compare only the posted account cash.
    observed = read_json(here / "actual/bank-correction-balances.json")
    def correction(op, request):
        return run(op, request, "corrections.sqlite")
    correction("set-opening-cash", {"date": "2024-01-01", "amount": usd("1000.00")})
    correction("import-bank-statement", read_json(examples / "bank-statement.json"))
    def cents():
        cash = correction("budget-month", {"month":"2024-01"})["closing"]["value"]["amount"]
        return Decimal(cash) * 100
    assert cents() == observed["originalCents"]
    for stem, key in [("replace", "replacementCents"), ("delete", "deletionCents")]:
        request = read_json(examples / ("bank-correction-" + stem + ".json"))
        row = correction("preview-bank-statement", request)["rows"][0]
        request["confirmCorrections"] = {row["fitId"]: row["correction"]["confirmationToken"]}
        correction("import-bank-statement", request)
        assert cents() == observed[key]
    print("PASS Actual 26.12.0: original, replaced and deleted bank cash in USD cents")

    def merchant(op, request):
        return run(op, request, "merchant.sqlite")
    merchant("set-opening-cash", {"date": "2024-01-01", "amount": usd("500.00")})
    merchant("save-merchant-rule", read_json(examples / "merchant-rule.json"))
    for file in ["merchant-first", "merchant-next", "merchant-next"]:
        result = merchant("import-bank-statement", read_json(examples / (file + ".json")))
    assert result["rows"][0]["status"] == "duplicate"
    month_request = {"month": "2024-01"}
    categorized = merchant("category-spending", month_request)
    assert len(categorized["postings"]) == 2 and len(categorized["categories"]) == 1
    assert categorized["categories"][0]["category"] == "groceries"
    assert categorized["categories"][0]["net"] == usd("80.00")
    assert merchant("budget-month", month_request)["closing"]["value"] == usd("420.00")
    print("PASS Actual Budget 26.12.0: merchant rule produced USD 80 groceries and USD 420 remaining cash after replay")

    escrow_example = runpy.run_path(str(examples.parent / "scripts/verification/mortgage-escrow.py"))["example"]
    for peer in read_json(here / "gnucash/escrow-observed.json"):
        balances = escrow_example(binary, Path(directory), peer["contribution"])
        for key, actual in zip(("jan", "feb"), balances):
            observed = peer[key]
            assert actual["householdCash"]["value"] == usd(observed["cash"])
            assert actual["remainingDebt"] == usd(observed["debt"])
            assert actual["interestExpense"] == usd(observed["interest"])
            assert actual["escrow"]["disbursed"] == usd(observed["propertyTax"])
            assert actual["escrow"]["balance"] == usd(observed["escrow"])
            assert actual["netAssets"]["value"] == usd(observed["netAssets"])
    print("PASS GnuCash 5.10: mortgage principal, interest and two escrow deposits before/after a tax payment")

    transfer_peer = read_json(here / "gnucash/lot-transfer-observed.json")
    for key, shares, basis, part, price in [
        ("whole", 10, "300.00", 4, "50.00"),
        ("fractional", 3.333333, "101.01", 1.111111, "60.00"),
        ("residual", 3, "100.00", 1, "50.00"),
    ]:
        peer = transfer_peer[key]
        db = "in-kind-" + key + ".sqlite"
        holding = {"name": "Synthetic", "symbol": "SYN", "assetClass": "us_equity",
                   "value": usd(peer["totalMarketValue"]), "costBasis": usd(basis),
                   "lot": {"id": "original", "acquired": "2020-01-01", "shares": shares}}
        for name, positions, balance in [("from", [holding], peer["totalMarketValue"]), ("to", [], "0.00")]:
            run("save-investment-account", {"account": {"id": name, "name": name, "institution": name,
                "owners": ["Avery"], "kind": "brokerage", "asOf": "2026-01-01",
                "balance": {"status": "known", "value": usd(balance)}, "holdings": positions}}, db)
        moved = run("transfer-brokerage-lot", {"id": "movement", "date": "2026-01-02",
            "fromAccount": "from", "toAccount": "to", "fromRevision": 1, "toRevision": 1,
            "lotId": "original", "shares": part, "price": usd(price)}, db)
        for endpoint in ["from", "to"]:
            account = moved[endpoint + "Account"]["account"]
            position, = (item for item in account["holdings"] if item.get("symbol") == "SYN")
            assert Decimal(str(position["lot"]["shares"])) == Decimal(peer[endpoint]["quantity"])
            assert position["costBasis"] == usd(peer[endpoint]["basis"])
            assert position["value"] == account["balance"]["value"] == usd(peer[endpoint]["marketValue"])
            assert sum(Decimal(item["value"]["amount"]) for item in account["holdings"]
                       if item.get("assetClass") == "cash") == Decimal(peer["cash"])
            assert position["lot"]["acquired"] == "2020-01-01"
        assert peer["realizedGains"] == "0.00" and "execution" not in moved["fromAccount"]
    print("PASS GnuCash 5.10: in-kind whole and fractional quantities, basis, unchanged cash and market value")

    workplace_peer = read_json(here / "taxcalc/workplace-roth-observed.json")["scenarios"]
    for amount, front, label in [(0, 0, "pretax_1000"), (12300, 0, "pretax_500"),
                                 (24600, 0, "base"), (24600, 500, "qualified_roth_500")]:
        fixture = read_json(examples / "workplace-roth-tax.json")
        plan_account = fixture["plan"]["householdBenefits"]["accounts"][0]
        plan_account["designatedRoth"]["openingBalance"] = usd(f"{amount:.2f}")
        plan_account["events"] = [] if not front else [{"year": 2026, "month": 1, "rothWithdrawal": usd(f"{front:.2f}")}]
        last = run("forecast", fixture)[-1]
        federal = last["rmd"]["incomeTax"]
        assert federal["baselineLiability"] == usd(f"{workplace_peer['base']['tax']:.2f}")
        assert federal["totalLiability"] == usd(f"{workplace_peer[label]['tax']:.2f}")
        assert last["benefits"]["accounts"][0]["tax"] == usd(f"{workplace_peer[label]['increase']:.2f}")
    print("PASS PSLmodels Tax-Calculator 6.8.5: qualified designated Roth payouts and pre-tax workplace RMD federal tax")
    payout_peer = read_json(here / "taxcalc/workplace-payouts-observed.json")["returns"]
    groups = read_json(examples / "financial-cases/planning-conformance.json")["groups"]
    payout_group = next(g for g in groups if g["id"] == "workplace-roth-cash-payouts")
    heirs = {c["id"]: c for c in payout_group["cases"] if c["id"].startswith("beneficiary-")}
    def use_individual_federal_return(plan, account):
        plan["householdBenefits"].pop("ordinaryMarginalRate")
        unit = read_json(examples / "workplace-roth-tax.json")["plan"]["householdRmd"]
        unit["accounts"][0].update(ownerId=account["ownerId"], birthYear=1976)
        unit["seniorDeductions"]["taxpayerBirthDates"] = [account["birthDate"]]
        plan["householdRmd"] = unit
        return unit

    for scenario, heir_case in [("baseline", None), ("early_owner", None),
                               ("preclock_beneficiary", "beneficiary-still-preclock"),
                               ("qualified_beneficiary", "beneficiary-clock-complete")]:
        request = deepcopy(payout_group["input"])
        plan = request["plan"]
        account = plan["householdBenefits"]["accounts"][0]
        if heir_case:
            account = deepcopy(heirs[heir_case]["changes"]["/plan/householdBenefits/accounts/0"])
            plan["householdBenefits"]["accounts"] = [account]
        # Match the recipient's filing unit for the year. Put the payment in
        # December alongside the settlement of the baseline income tax.
        request["months"] = 12
        unit = use_individual_federal_return(plan, account)
        if scenario == "baseline":
            account["events"] = []
        else:
            account["events"][0]["month"] = 12
        last = run("forecast", request)[-1]
        federal = last["rmd"]["incomeTax"]
        benefit = last["benefits"]["accounts"][0]
        reference = payout_peer[scenario]
        assert as_decimal(benefit["taxable"]) + 60000 == Decimal(str(reference["adjustedGrossIncome"])), scenario
        assert as_decimal(federal["baselineLiability"]) == Decimal(str(payout_peer["baseline"]["regularTax"])), scenario
        assert as_decimal(benefit["penalty"]) == Decimal(str(reference["additionalTaxInput"])), scenario
        assert as_decimal(benefit["tax"]) == Decimal(str(reference["regularTax"] - payout_peer["baseline"]["regularTax"])), scenario
        combined = as_decimal(federal["totalLiability"]) + as_decimal(benefit["penalty"])
        assert combined == Decimal(str(reference["totalFederalTax"])), (scenario, combined, reference)
        gross = Decimal(str(reference["grossPension"]))
        assert as_decimal(benefit["cashChange"]) == gross - as_decimal(benefit["tax"]) - as_decimal(benefit["penalty"]), scenario
        opening_cash = as_decimal(plan["cash"]["initialValue"])
        annual_income = as_decimal(unit["otherOrdinaryIncome"])
        assert as_decimal(last["cash"]) == opening_cash + annual_income + gross - combined, (scenario, last["cash"])
    print("PASS PSLmodels Tax-Calculator 6.8.5: designated Roth cash, taxable pension, regular tax and Form 5329 tax")
    receipt_group = next(g for g in groups if g["id"] == "dated-inherited-workplace-roth")
    mixed_receipt = next(c for c in receipt_group["cases"] if c["id"] == "unpaid-participant-amount-on-receipt")
    for name in ("asset_receipt_only", "unpaid_death_year_cash"):
        request = deepcopy(receipt_group["input"])
        plan = request["plan"]
        account = plan["householdBenefits"]["accounts"][0]
        if name == "unpaid_death_year_cash":
            election = mixed_receipt["changes"]["/plan/householdBenefits/accounts/0/designatedRoth/beneficiary"]
            account["designatedRoth"]["beneficiary"] = deepcopy(election)
        account["events"] = []
        use_individual_federal_return(plan, account)
        rows = run("forecast", request)
        before, received, last = rows[5], rows[6], rows[12]
        benefit = last["benefits"]["accounts"][0]
        actual = payout_peer[name]
        assert as_decimal(before["benefits"]["accounts"][0]["balance"]) == 0
        assert as_decimal(received["benefits"]["accounts"][0]["balance"]) == 10000
        assert as_decimal(received["benefits"]["accounts"][0]["cashChange"]) == 0
        gross = Decimal(str(actual["grossPension"]))
        assert as_decimal(benefit["balance"]) == 10000 - gross, name
        assert as_decimal(benefit["taxable"]) == Decimal(str(actual["taxablePension"])), name
        assert as_decimal(benefit["taxable"]) + 60000 == Decimal(str(actual["adjustedGrossIncome"])), name
        assert as_decimal(benefit["penalty"]) == 0
        assert as_decimal(last["rmd"]["incomeTax"]["totalLiability"]) == Decimal(str(actual["totalFederalTax"])), name
        assert as_decimal(last["cash"]) == 70000 + gross - Decimal(str(actual["totalFederalTax"])), name
    print("PASS PSLmodels Tax-Calculator 6.8.5: dated receipt is an asset; only later death-year cash affects taxable pension")
    loan_example = runpy.run_path(str(examples.parent / "scripts/verification/loan-register.py"))["example"]
    for peer in read_json(here / "gnucash/lender-observed.json"):
        register = loan_example(binary, Path(directory), peer["principal"])
        for field in ("householdCash", "netAssets"):
            assert register[field]["value"] == usd(peer[field])
        for field in ("remainingDebt", "interestExpense"):
            assert register[field] == usd(peer[field])
    print("PASS GnuCash 5.10: regular and accelerated principal, interest, cash and net assets")

    card_peers = read_json(here / "gnucash/card-observed.json")
    for name, expected in card_peers.items():
        db = name + ".sqlite"
        fixture = read_json(examples / (name + ".json"))
        run("set-opening-cash", {"date": "2024-01-01", "amount": usd("1000.00")}, db)
        run("import-bank-statement", fixture["card"], db)
        run("import-bank-statement", fixture["checking"], db)
        for account in ("checking", "card"):
            receipt = run("finish-bank-reconciliation", fixture["reconciliation"][account], db)
            peer_field = "cash" if account == "checking" else "card"
            assert receipt["calculated"]["value"] == usd(expected[peer_field])
        spending = run("category-spending", {"month": "2024-01"}, db)
        categories = {row["category"]: row["net"]["amount"] for row in spending["categories"]}
        assert categories["groceries"] == expected["groceries"]
        assert categories.get("card-charges", "0.00") == expected["card-charges"]
        assert Decimal(spending["net"]["amount"]) == Decimal(expected["groceries"]) + Decimal(expected["card-charges"])
        month = run("budget-month", {"month": "2024-01"}, db)
        assert month["closing"]["value"] == usd(expected["cash"])
        assert Decimal(expected["cash"]) + Decimal(expected["card"]) == Decimal(expected["netAssets"])
    print("PASS GnuCash 5.10: card purchase, refund, issuer interest and fees, two payment sizes and their checking/card balances")

    trades = read_json(examples / "brokerage-trades.json")
    observed = read_json(here / "gnucash/brokerage-observed.json")
    for peer in observed:
        db = "broker-" + peer["saleFee"] + ".sqlite"
        run("save-investment-account", trades["opening"], db)
        run("post-brokerage-trade", trades["buy"], db)
        sale = trades["sale"]
        sale["trade"]["commission"] = usd(peer["saleFee"])
        receipt = run("post-brokerage-trade", sale, db)
        cash, position = receipt["account"]["holdings"]
        assert cash["value"] == usd(peer["cash"]) and position["lot"]["shares"] == peer["shares"]
        assert receipt["execution"]["realizedGain"] == usd(peer["realizedGain"])
    print("PASS GnuCash 5.10: executed specific-lot sale with and without commission")

    earnings = read_json(examples / "social-security-earnings.json")
    for observation in read_json(here / "retiregolden/roth-basis-observed.json"):
        request = read_json(examples / "early-roth-spending.json")
        plan = request["plan"]
        age = observation["age"]
        plan.update(age=age, retirementAge=age)
        plan["householdRmd"]["accounts"][0]["birthYear"] = 2026 - age
        plan["householdRmd"]["withdrawalOrder"][0]["ownerBirthDate"] = f"{2026-age}-01-01"
        net = observation["gross"] - observation["additional"]
        plan["desiredAnnualSpend"] = usd(f"{net*12:.2f}")
        row = run("forecast", request)[1]
        draw = row["rmd"]["orderedDraws"][0]
        assert draw["gross"] == usd(f"{observation['gross']:.2f}")
        for key, peer in [("regularContributions","regular"), ("taxableEarnings","taxable"),
                          ("additionalTax","additional"), ("remainingOwnerBasis","remaining")]:
            assert draw["rothTaxation"][key] == usd(f"{observation[peer]:.2f}")
    print("PASS RetireGolden 2e0955c: six regular Roth contribution and earnings distributions")

    recapture = read_json(here / "retiregolden/roth-recapture-observed.json")
    assert recapture["revision"] == "2e0955c0ec77d6df743cd5262bd1e23251f36308"
    for observation in recapture["observations"]:
        request = read_json(examples / "roth-conversion-recapture.json")
        year = observation["year"]
        request["plan"]["householdRmd"]["firstCalendarYear"] = year
        row = run("forecast", request)[1]
        draws = row["rmd"]["orderedDraws"]
        peer = observation["draws"]
        assert [d["accountId"] for d in draws] == [d["account"] for d in peer]
        assert [Decimal(d["gross"]["amount"]) for d in draws] == [d["gross"] for d in peer] == [250, 450]
        assert [Decimal(d["rothTaxation"]["taxableEarnings"]["amount"]) for d in draws] == [d["taxableEarnings"] for d in peer] == [0, 0]
        # Form 5329 allocates the 2022 layer's previously taxable principal first.
        # The peer takes its taxable share proportionally for a partial draw.
        statutory, peer_tax = {2026: (40, 32), 2027: (0, 0)}[year]
        assert [Decimal(d["rothTaxation"]["additionalTax"]["amount"]) for d in draws] == [0, statutory]
        assert [d["additionalTax"] for d in peer] == [0, peer_tax]
        assert Decimal(row["retirementSpending"]["funded"]["amount"]) == 700 - statutory
        assert sum(d["net"] for d in peer) == 700 - peer_tax
    print("PASS IRS/RetireGolden 2e0955c: 2026 mixed Roth conversion additional tax USD 40/32; 2027 USD 0/0")


    for observation in read_json(here / "retiregolden/earnings-observed.json"):
        wages = usd(f'{observation["wages"]:.2f}')
        earnings["plan"]["earners"][0]["annualSalary"] = wages
        earnings["plan"]["householdRmd"]["otherOrdinaryIncome"] = wages
        rows = run("forecast", earnings)[1:]
        payments = [row["rmd"]["incomeTax"]["socialSecurity"]["earningsTest"]["benefitsPaid"] for row in rows]
        assert payments == [usd(f"{payment:.2f}") for payment in observation["months"]]
        assert sum(Decimal(payment["amount"]) for payment in payments) == observation["paid"]
    print("PASS RetireGolden 2e0955c: all 24 monthly payments across the retirement earnings limit")

    for peer in read_json(here / "retiregolden/fra-adjustment-observed.json"):
        request = read_json(examples / "social-security-fra-adjustment.json")
        adjustment_plan = request["plan"]
        wages = peer["annualWages"]
        adjustment_plan["householdRmd"]["retirementEarningsTest"]["monthlyCountableEarnings"] = [usd(f"{wages/12:.2f}")] * 12
        adjustment_plan["householdRmd"]["otherOrdinaryIncome"] = adjustment_plan["earners"][0]["annualSalary"] = usd(f"{wages:.2f}")
        rows = run("forecast", request)[1:]
        ledgers = [r["rmd"]["incomeTax"]["socialSecurity"] for r in rows]
        assert [Decimal(s["grossBenefits"]["amount"]) for s in ledgers[:12]] == [Decimal(str(x)) for x in peer["paid"]]
        credit = ledgers[6]["reductionFactorAdjustment"]
        assert credit["workCreditingMonths"] == peer["credits"] == (2 if wages == 139086 else 1)
        assert credit["adjustedMonthlyBenefit"] == ledgers[12]["grossBenefits"]
    run("create-scenario", {"scenario": "full-retirement-age", "plan": adjustment_plan})
    arf_receipt = run("saved-forecast-receipt", {"scenario":"full-retirement-age", "months":13})
    assert arf_receipt["rows"] == run("replay-forecast", arf_receipt)
    print("PASS SSA/RetireGolden FRA adjustment: $1,470/$1,480 ongoing awards, including the $1 partial deduction")

    for observed in read_json(here / "retiregolden/grace-year-observed.json"):
        request = read_json(examples / "social-security-grace-year.json")
        if observed["wages"] == 24480:
            record = request["plan"]["householdRmd"]["retirementEarningsTest"]["monthlyWork"]
            for month in record[:6]:
                month["wages"] = usd("3580.00")
        rows = run("forecast", request)[1:]
        paid = [Decimal(row["rmd"]["incomeTax"]["socialSecurity"]["earningsTest"]["benefitsPaid"]["amount"]) for row in rows]
        assert paid == ([0] * 6 + [1200] * 6 if observed["wages"] == 24480 else [0] * 6 + [1200] * 3 + [0] * 3)
        assert observed["months"] == ([0] * 6 + [1200] * 6 if observed["wages"] == 24480 else [0] * 12)
    run("create-scenario", {"scenario": "ssa-grace-year", "plan": request["plan"]})
    grace_receipt = run("saved-forecast-receipt", {"scenario": "ssa-grace-year", "months":12})
    assert grace_receipt["rows"] == run("replay-forecast",grace_receipt)
    print("PASS SSA initial grace year and RetireGolden annual-only peer: $3,600/$0; $7,200/$7,200 at annual limit")

    run("create-scenario", {"scenario": "working-retiree", "plan": earnings["plan"]})
    request = {"scenario": "working-retiree", "months": 12}
    receipt = run("saved-forecast-receipt", request)
    assert receipt["rows"] == run("saved-forecast", request) == run("replay-forecast", receipt)
    print("PASS earnings test: saved forecast, receipt and replay agree in all 13 rows")

    distributions = read_json(examples / "brokerage-dividends.json")
    for name, amount, shares, close in [("quarter","12.50",0.25,"1012.50"), ("half","25.00",0.5,"1025.00")]:
        case = deepcopy(distributions["reinvest"])
        case["payment"]["dividend"]["amount"] = usd(amount)
        case["payment"]["dividend"]["reinvestment"]["shares"] = shares
        account = case["statement"]["account"]
        account["balance"]["value"] = usd(close)
        lot = account["holdings"][2]
        lot["value"] = lot["costBasis"] = usd(amount)
        lot["lot"]["shares"] = shares
        distributions[name] = case
    observed = read_json(here / "gnucash/dividend-observed.json")
    for name, peer in observed.items():
        db = "dividend-" + name + ".sqlite"
        run("save-investment-account", distributions["opening"], db)
        run("post-brokerage-trade", distributions["buy"], db)
        run("post-brokerage-dividend", distributions[name]["payment"], db)
        statement = run("save-investment-account", distributions[name]["statement"], db)
        cash, *lots = statement["account"]["holdings"]
        assert cash["value"] == usd(peer["cash"])
        assert sum(lot["lot"]["shares"] for lot in lots) == peer["shares"]
        assert sum(Decimal(lot["costBasis"]["amount"]) for lot in lots) == Decimal(peer["basis"])
        performance = run("portfolio-performance", {"accountIds": ["juniper"], "from": "2026-01-02",
                          "through": "2026-01-31"}, db)["household"]
        assert performance["closing"]["value"] == usd(peer["value"])
        assert performance["netExternalFlow"] == usd("0.00")
        assert performance["investmentGain"]["value"] == performance["recordedDividendIncome"] == usd(peer["dividend"])
    print("PASS GnuCash 5.10: cash and whole, half and quarter-share reinvested dividends, lot basis and observed performance")

    for peer in read_json(here / "actual/csv-observed.json"):
        request = read_json(examples / ("bank-csv-" + peer["sample"] + ".json"))
        if peer["sample"] == "first":
            run("set-opening-cash", {"date": "2026-01-01", "amount": usd("1000.00")}, "csv.sqlite")
        preview = run("preview-bank-statement", request, "csv.sqlite")
        assert [r["payee"] for r in preview["rows"]] == peer["payees"]
        imported = run("import-bank-statement", request, "csv.sqlite")
        assert sum(row["status"] == "new" for row in imported["rows"]) == peer["added"]
        closing = run("budget-month", {"month": "2026-01"}, "csv.sqlite")["closing"]["value"]
        assert Decimal(closing["amount"]) * 100 == peer["closingCents"]
    print("PASS Actual Budget 26.12.0: mapped CSV, quoted merchant, overlapping export and stable replay")

    card_book = read_json(examples / "card-register-csv.json")
    db = "csv-card.sqlite"
    run("set-opening-cash", card_book["reconciliation"]["checking"]["opening"], db)
    header, *rows = card_book["card"]["statement"].splitlines()
    for row, peer in zip(rows, read_json(here / "actual/card-csv-observed.json"), strict=True):
        single = dict(card_book["card"], statement=header + "\n" + row + "\n")
        reference = row.rsplit(",", 1)[1]
        for field in ("allocations", "transfers"):
            single[field] = {key: value for key, value in single[field].items() if key == reference}
        run("import-bank-statement", single, db)
        if peer["stage"] == "payment":
            run("import-bank-statement", card_book["checking"], db)
        cash = run("budget-month", {"month": "2024-01"}, db)["closing"]["value"]
        card = run("preview-bank-reconciliation", card_book["reconciliation"]["card"], db)["calculated"]["value"]
        assert Decimal(cash["amount"]) * 100 == peer["checking"]
        assert Decimal(card["amount"]) * 100 == peer["card"]
    print("PASS Actual Budget 26.12.0: signed issuer CSV and checking balances after purchase, refund and payment")

    splits = runpy.run_path(str(examples.parent / "scripts/verification/run-brokerage-splits.py"))["exercise"](binary, directory)
    assert splits == read_json(here / "gnucash/splits-observed.json")
    print("PASS GnuCash 5.10: forward and reverse stock splits, both lot quantities, preserved basis and account value")

    db = "no-ids.sqlite"
    run("set-opening-cash", {"date": "2026-01-01", "amount": usd("1000.00")}, db)
    mapping = dict(dateColumn="Date", payeeColumn="Payee", amountColumn="Amount", currency="USD",
                   dateFormat="YYYY-MM-DD", referencePolicy="review_missing")
    observations = []
    for sample, receipts in [("first", [("new", "A"), ("new", "B")]),
                             ("overlap", [("match", "B"), ("new", "REFUND")])]:
        q = dict(bankId="demo", accountId="123", destination="checking", csvMapping=mapping,
                 statement=(examples / f"bank-noid-{sample}.csv").read_text(encoding="utf-8"))
        rows = run("preview-bank-statement", q, db)["rows"]
        q["csvReferences"] = {}
        for row, (action, ref) in zip(rows, receipts, strict=True):
            review = row["referenceReview"]
            q["csvReferences"][review["rowToken"]] = dict(action=action, fitId=ref, candidateVersion=review["candidateVersion"])
        posted = run("import-bank-statement", q, db)["rows"]
        cash = run("budget-month", {"month": "2026-01"}, db)["closing"]["value"]["amount"]
        observations.append(dict(rows=len(posted), added=sum(r["status"] == "new" for r in posted),
                                 cents=int(Decimal(cash) * 100)))
    assert observations == read_json(here / "actual/reviewed-csv-observed.json")
    print("PASS Actual Budget 26.12.0: original no-ID CSVs, two distinct purchases, refund on an overlapping export")

    dated_sales = runpy.run_path(str(examples.parent / "scripts/verification/run-brokerage-holding-period.py"))["exercise"](binary, directory)
    observed = [(row["term"], row["gain"], row["estimatedTax"]) for row in dated_sales]
    assert observed == [("short", "200.00", "44.00"), ("long", "200.00", "30.00")]
    print("PASS dated brokerage sales: $44 short-term and $30 long-term tax, matched to PSL Tax-Calculator 6.8.5")

    calendar = read_json(examples / "next-weekday.json")
    observed = read_json(here / "actual/next-weekday-observed.json")
    for mode, dates in observed.items():
        entry = calendar["entries"][0]
        entry["nextWeekday"] = mode == "after"
        entry["previousWeekday"] = mode == "before"
        result = run("project-cash-calendar", calendar)
        assert [day["date"] for day in result["days"] if day["postings"]] == dates
        assert result["reserve"]["breaches"][0]["from"] == dates[0]
        assert result["days"][-1]["closing"]["value"] == usd("247.75")
    print("PASS Actual Budget 26.12.0: last-day settlement dates under exact, previous and following weekday instructions")

    funding_case = next(g for g in groups if g["id"] == "source-account-investment-window")
    observed = read_json(here / "actual/funding-window-observed.json")
    assert observed["peer"] == "Actual Budget 26.12.0"
    for variant in ("early", "late"):
        reference = observed[variant]
        db = f"funding-{variant}.sqlite"
        for step in funding_case["setup"]:
            run(step["operation"], step["input"], db)
        request = deepcopy(funding_case["input"])
        source = request["fundingSource"]
        transfer = next(s for s in reference["schedules"] if s["name"] == "Rebalance cash")
        source["transfers"][0]["date"], = transfer["dates"]
        calendar = run("project-account-cash", {"month": "2026-01", "accounts": source["accounts"],
                                                "transfers": source["transfers"]}, db)
        days = calendar["household"]
        assert len(days) == reference["observedDays"] == 31
        changes = {row["date"]: row for row in reference["changes"]}
        limits = {}
        for i, row in enumerate(days):
            day = row["date"]
            if day in changes:
                close = changes[day]
            checking, savings = close["checkingCents"], close["savingsCents"]
            for name, expected in (("checking", checking), ("savings", savings)):
                account_day = calendar["accounts"][name]["days"][i]
                assert account_day["date"] == day
                assert 100 * as_decimal(account_day["closing"]["value"]) == expected, (variant, day, name)
            assert 100 * as_decimal(row["closing"]["value"]) == checking + savings, (variant, day)
            # These two reserve floors and the share are PlanFi household
            # instructions applied to Actual's observed closing balances.
            limits[day] = min(max(0, checking - 10000), max(0, checking + savings - 100000) // 2)
        for day in ("2026-01-01", "2026-01-04", "2026-01-05", "2026-01-07", "2026-01-31"):
            request["date"] = day
            quote = run("investable-surplus", request, db)
            tail = [d for d in limits if d >= day]
            policy_cap = min(limits[d] for d in tail)
            earliest = next(d for d in tail if all(limits[future] >= 20000 for future in tail if future >= d))
            assert 100 * as_decimal(quote["proposedTransfer"]) == policy_cap, (variant, day)
            assert quote["fundingSource"]["target"]["earliestDate"] == earliest, (variant, day)
    print("PASS Actual Budget 26.12.0: 62 account calendar days and ten dated investment alternatives")

    sweep = runpy.run_path(str(examples.parent / "scripts/verification/run-brokerage-interest.py"))["exercise"](binary, directory)
    assert sweep == read_json(here / "gnucash/interest-observed.json")
    print("PASS GnuCash 5.10: actual brokerage sweep interest versus an equal contribution, and combined sources")

    controls = read_json(here / "retiregolden/roth-exceptions-observed.json")
    for control in controls["observed"]:
        sample = control["sample"]
        q = read_json(examples / f"roth-exception-{sample}.json")
        basis = q["plan"]["householdRmd"]["rothContributionBasis"][0]
        reference = run("forecast", q)[1]["rmd"]["orderedDraws"][0]
        # RetireGolden has no named exception input. Compare like-for-like first.
        basis.pop("exceptions")
        basis.pop("priorFirstHomeDistributions", None)
        basis["penaltyException"] = "none"
        untreated = run("forecast", q)[1]["rmd"]["orderedDraws"][0]["rothTaxation"]
        assert Decimal(untreated["additionalTax"]["amount"]) == control["additionalTax"] == 600
        assert Decimal(untreated["taxableEarnings"]["amount"]) == control["taxableEarnings"] == 6000
        qualified = sample == "home-seasoned"
        tax = reference["rothTaxation"]
        assert tax["taxableEarnings"] == usd("2000.00" if qualified else "6000.00")
        assert tax["ordinaryTax"] == usd("240.00" if qualified else "720.00")
        assert tax["additionalTax"] == usd("200.00")
        assert reference["net"] == usd("5560.00" if qualified else "5080.00")
    print("PASS RetireGolden early earnings control and IRS-qualified amounts for three Roth IRA distributions")

runpy.run_path(str(examples.parent / "scripts/verification/run-roth-annual-order.py"))["exercise"](binary, examples / "roth-annual-order.json")
print("PASS IRS Pub 590-B annual Roth aggregation, dated account and partial-year checks at $100/$40/$0")

with tempfile.TemporaryDirectory() as directory:
    scenario = runpy.run_path(str(examples.parent / "scripts/verification/brokerage-cash-allocation.py"))
    allocated = scenario["compare"](binary, Path(directory) / "accounts.sqlite")
    recorded = read_json(here / "gnucash/allocation-observed.json")
    for case, shares in [("all-cash", 0), ("mixed", 60), ("all-stock", 100)]:
        for year_index, ledger in enumerate(recorded[str(shares)]):
            report = allocated[case][str(12 * year_index)]
            for field in ("checking", "brokerage", "brokerageCash", "household"):
                assert Decimal(report[field]) == ledger[field], (case, year_index, field)
    print("PASS GnuCash 5.10: separate brokerage cash and stock position values at three dated prices")

spending = runpy.run_path(str(examples.parent / "scripts/verification/run-retirement-spending-baseline.py"))["exercise"](
    binary, examples / "retirement-spending-baseline.json")
actual = read_json(here / "actual/retirement-spending-observed.json")
assert [int(100 * Decimal(x)) for x in spending["monthlyNet"]] == [actual["janGroceryCents"], actual["febGroceryCents"]]
assert 100 * Decimal(spending["februaryClosing"]) == actual["febClosingCents"]
assert 100 * (Decimal(spending["includingRoof"]) - Decimal(spending["annual"])) == 6 * actual["febRoofCents"]
print("PASS Actual 26.12.0 category returns and statement cash; selected retirement estimate $6,300 vs $4,200")

runpy.run_path(str(examples.parent / "scripts/verification/run-spousal-hsa.py"))["compare"](binary, examples / "spousal-hsa.json")
print("PASS IRS Form 8889 regular monthly method: separate family HSA accounts, employer funds and catch-ups")

quote = runpy.run_path(str(examples.parent / "scripts/verification/run-investable-surplus.py"))["exercise"](
    binary, examples / "investable-surplus.json")
peer = read_json(here / "actual/investable-surplus-observed.json")
assert peer["closingCashCents"] - peer["roofCents"] - peer["rentCents"] == peer["toBudgetCents"]
assert 100 * Decimal(quote["sameRentFunded"]["unreserved"]) == peer["toBudgetCents"]
assert 100 * Decimal(quote["sameRentFunded"]["proposal"]) == (peer["toBudgetCents"] - 100000) // 2
print("PASS Actual 26.12.0 funded rent and roof balances, $1,200 unassigned and $100 proposed transfer")

with tempfile.TemporaryDirectory() as directory:
    runpy.run_path(str(examples.parent / "scripts/verification/run-inherited-stock.py"))["exercise"](binary, directory)
print("PASS inherited vs purchased taxable stock, $15/$22 rebalance, $100 realized gain and retained acquisition dates")

with tempfile.TemporaryDirectory() as directory:
    peer = read_json(here / "actual/envelope-priorities-observed.json")
    results = runpy.run_path(str(examples.parent / "scripts/verification/run-prioritized-envelope-targets.py"))["compare"](
        binary, Path(directory) / "priorities.sqlite")
    for case, observation in zip(("insuranceFirst", "roofFirst"), peer["cases"], strict=True):
        quote = results[case]
        cents = {item["category"]: as_decimal(item["proposed"]) * 100 for item in quote["items"]}
        assert cents == {"roof": observation["roofCents"], "insurance": observation["insuranceCents"]}
        assert peer["availableCents"] - 100 * as_decimal(quote["totalProposed"]) == observation["remainingCents"]
    print("PASS Actual Budget 26.12.0: native priority templates allocate $175 across two dated goals in either order")

# DIME worksheet from Financial Talk Show: debt + income + mortgage + education,
# minus existing cash resources and life cover. This checks the published
# numbers and a separately chosen reserve without requiring a network service.
with tempfile.TemporaryDirectory() as directory:
    choices = runpy.run_path(str(examples.parent / "scripts/verification/run-survivor-payoffs.py"))["compare"](
        binary, examples / "survivor-payoffs.json", Path(directory))
    assert Decimal(choices["joint loan selected"]) == 25000 + 80000*10 + 250000 + 50000 - 100000 - 20000
    assert Decimal(choices["all savings protected"]) - Decimal(choices["joint loan excluded"]) == 20000
print("PASS published DIME coverage worksheet and separate survivor reserve elections")

mortgage_peer = read_json(here / "mortgagejs/pmi-observed.json")
mortgage_choices = runpy.run_path(str(examples.parent / "scripts/verification/run-mortgage-insurance.py"))["compare"](
    binary, read_json(examples / "mortgage-insurance.json"))
for case, peer_case in [("standard", "standard"), ("extra", "prepaid")]:
    first = mortgage_choices[case]
    observed = mortgage_peer[peer_case]
    assert Decimal("10000") - Decimal(first["firstMonthCash"]) == Decimal(observed["openingInstallment"])
    assert first["premium"][0] == observed["mortgageInsurance"]
print("PASS mortgage-js 0.1.2 and Calculator.net first-payment controls, HPA original-schedule termination")

native_rows = (here / "portfolio-performance/observed.jsonl").read_text(encoding="utf-8").splitlines()
observed = {trial["case"]: trial for trial in map(json.loads, native_rows)}
sample = runpy.run_path(str(examples.parent / "scripts/verification/portfolio-benchmark.py"))["exercise"](binary)
for row in sample["feeComparison"]:
    peer = observed[f"fee-{100 * row['fee']}"]
    assert isclose(row["householdPercent"], 100 * peer["householdReturn"], abs_tol=1e-10)
    assert isclose(row["priceIndexPercent"], 100 * peer["benchmarkReturn"], abs_tol=1e-10)
    assert isclose(row["differenceToPriceIndexPoints"], peer["differencePoints"], abs_tol=1e-10)
for row in sample["contributionComparison"]:
    peer = observed[f"midyear-{row['depositUSD']}"]
    assert isclose(peer["householdReturn"], -.01, abs_tol=1e-10)
    assert isclose(peer["benchmarkReturn"], -.01, abs_tol=1e-10)
    assert isclose(row["activeReturnPoints"], peer["differencePoints"], abs_tol=1e-10)

cases_dir = examples / "financial-cases"
groups = read_json(cases_dir / "planning-conformance.json")["groups"]
income_group = next(g for g in groups if g["id"] == "portfolio-benchmark-reinvested-income")
check_case = runpy.run_path(str(cases_dir / "check_conformance.py"))["check"]
for name, peer_name, difference in [
    ("price-only-context", "dividend-price-index", "differenceToPriceIndexPoints"),
    ("matched-total-return", "dividend-reinvested-index", "activeReturnPoints"),
]:
    trial = deepcopy(next(c for c in income_group["cases"] if c["id"] == name))
    peer = observed[peer_name]
    trial["expected"] = {
        "/household/timeWeightedReturn": peer["householdReturn"],
        "/benchmark/return": peer["benchmarkReturn"],
        f"/benchmark/{difference}": peer["differencePoints"],
    }
    with tempfile.TemporaryDirectory() as directory:
        failures = check_case(binary, Path(directory), income_group, trial)
        assert not failures, failures
print("PASS Portfolio Performance 0.90.0: six actual fee, dividend-basis and cash-flow comparisons")

runpy.run_path(str(here / "explicit-path-losses.py"))["verify"](binary, here / "owl/explicit-paths-observed.json")

rollovers = runpy.run_path(str(examples.parent / "scripts/verification/529-rollover-window.py"))["run"](binary)
growth = read_json(here / "numpyfinancial/529-growth-observed.json")
assert {name: report["valueInTwoYears"] for name, report in rollovers.items()} == growth
print("PASS numpy-financial 1.0.0 cash-flow growth for four dated 529-to-Roth schedules")
