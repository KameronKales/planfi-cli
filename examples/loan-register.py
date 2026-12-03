"""Review two synthetic lender splits, then verify the opening household forecast."""
import argparse
import json
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory


def usd(amount):
    return {"currency": "USD", "amount": f"{amount:.2f}"}


def statement(principal):
    amount = principal + 10
    ofx = f"""<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD</CURDEF>
<BANKACCTFROM><BANKID>100</BANKID><ACCTID>demo</ACCTID><ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTFROM>
<BANKTRANLIST><STMTTRN><TRNTYPE>DEBIT</TRNTYPE><DTPOSTED>20260131</DTPOSTED>
<TRNAMT>-{amount}.00</TRNAMT><FITID>JAN</FITID><NAME>Lender installment</NAME>
</STMTTRN></BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>"""
    return {"bankId": "100", "accountId": "demo", "destination": "checking", "statement": ofx,
            "allocations": {"JAN": [{"category": "principal", "amount": usd(principal)},
                                    {"category": "interest", "amount": usd(10)}]}}


def example(binary, directory, principal):
    def run(operation, request):
        proc = subprocess.run([str(binary), "--db", str(directory / f"{principal}.sqlite"),
                               "--json", "ops", operation], input=json.dumps(request),
                              text=True, capture_output=True, timeout=30)
        result = json.loads(proc.stdout)
        if proc.returncode:
            raise ValueError(result["error"])
        return result["result"]

    run("set-opening-cash", {"date": "2026-01-01", "amount": usd(2000)})
    run("save-lender-loan", {"id": "term", "date": "2026-01-01", "principal": usd(1000)})
    bill = {"id": "installment", "name": "Lender installment", "kind": "expense",
            "amount": usd(principal + 10), "frequency": "monthly", "startDate": "2026-01-31"}
    run("save-entry", {"entry": bill})
    bank = statement(principal)
    assert run("import-bank-statement", bank)["rows"][0]["schedule"] == "installment"
    month = {"month": "2026-01"}
    post = run("category-spending", month)["postings"][0]
    split = {"fitId": "JAN", "revision": post["revision"], "destination": "checking",
             "loanId": "term", "principal": usd(principal), "interest": usd(10)}
    reviewed = run("record-loan-payment", split)
    assert run("record-loan-payment", split) == reviewed
    assert run("import-bank-statement", bank)["rows"][0]["status"] == "duplicate"
    assert run("category-spending", month)["net"] == usd(10)
    close = {"loanId": "term", "date": "2026-01-31"}
    register = run("loan-register", close)
    assert register["cashOutlay"] == usd(principal + 10)
    assert register["principalReduction"] == usd(principal)
    assert register["interestExpense"] == usd(10)
    assert register["remainingDebt"] == usd(1000 - principal)
    assert register["householdCash"]["value"] == usd(1990 - principal)
    assert register["netAssets"]["value"] == usd(990)
    account = {"initialValue": usd(0), "monthlyContribution": usd(0), "annualAppreciationRate": 0}
    plan = {"age": 65, "retirementAge": 65, "lifeExpectancy": 90, "years": 2,
            "desiredAnnualSpend": usd(0), "safeWithdrawalRate": .04, "inflationRate": 0,
            "stocks": account, "cash": account,
            "debts": [{"name": "term", "balance": usd(1000), "rate": 0, "minPayment": usd(10)}]}
    created = run("create-scenario", {"scenario": "home", "plan": plan})
    run("use-budget-cash", {"scenario": "home", "revision": created["revision"], "action": "link", **month})
    query = {"scenario": "home", "months": 1, "loanLiabilities": [close]}
    projected = run("forecast-with-accounts", query)
    row = projected["rows"][0]
    assert row["cash"] == register["householdCash"]["value"]
    assert row["debtBalance"] == register["remainingDebt"]
    assert row["netWorth"] == register["netAssets"]["value"]
    receipt = run("saved-forecast-receipt", {**query, "expectedSourceVersion": projected["sourceVersion"]})
    assert run("replay-forecast", receipt) == projected["rows"]
    return register


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    args = parser.parse_args()
    with TemporaryDirectory() as directory:
        for amount in (100, 150):
            report = example(args.binary.resolve(), Path(directory), amount)
            print(f"Paid ${amount + 10} including $10 interest. Cash ${report['householdCash']['value']['amount']}, "
                  f"debt ${report['remainingDebt']['amount']}, net assets ${report['netAssets']['value']['amount']}.")
