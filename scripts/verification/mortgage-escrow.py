"""Reconcile two mortgage payments and a tax bill paid from restricted escrow."""
import argparse
import json
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory


def usd(amount):
    return {"currency": "USD", "amount": f"{amount:.2f}"}


def payment(escrow):
    debit = 110 + escrow
    ofx = f"""<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD</CURDEF>
<BANKACCTFROM><BANKID>100</BANKID><ACCTID>demo</ACCTID><ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTFROM>
<BANKTRANLIST><STMTTRN><TRNTYPE>PAYMENT</TRNTYPE><DTPOSTED>20260131</DTPOSTED>
<TRNAMT>-{debit}.00</TRNAMT><FITID>JAN</FITID><NAME>Mortgage servicer</NAME>
</STMTTRN></BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>"""
    return {"bankId": "100", "accountId": "demo", "destination": "checking", "statement": ofx}


def example(binary, directory, escrow):
    def run(operation, data):
        proc = subprocess.run([str(binary), "--db", str(directory / f"escrow-{escrow}.sqlite"),
                               "--json", "ops", operation], input=json.dumps(data),
                              text=True, capture_output=True, timeout=30)
        response = json.loads(proc.stdout)
        if proc.returncode:
            raise RuntimeError(response)
        return response["result"]

    loan = "mortgage"
    run("set-opening-cash", {"date": "2026-01-01", "amount": usd(2000)})
    run("save-lender-loan", {"id": loan, "date": "2026-01-01", "principal": usd(1000)})
    statement = payment(escrow)
    run("import-bank-statement", statement)
    month = {"month": "2026-01"}
    post = run("category-spending", month)["postings"][0]
    split = {"loanId": loan, "destination": "checking", "fitId": "JAN", "revision": post["revision"],
             "principal": usd(100), "interest": usd(10), "escrow": usd(escrow)}
    saved = run("record-loan-payment", split)
    assert run("record-loan-payment", split) == saved
    assert run("import-bank-statement", statement)["rows"][0]["status"] == "duplicate"
    assert run("category-spending", month)["net"] == usd(10)
    close = {"loanId": loan, "date": "2026-01-31"}
    jan = run("loan-register", close)
    assert jan["cashOutlay"] == usd(110 + escrow) and jan["escrow"]["balance"] == usd(escrow)
    assert jan["householdCash"]["value"] == usd(1890 - escrow) and jan["remainingDebt"] == usd(900)
    assert jan["netAssets"]["value"] == usd(990)
    account = {"initialValue": usd(0), "monthlyContribution": usd(0), "annualAppreciationRate": 0}
    plan = {"age": 65, "retirementAge": 65, "lifeExpectancy": 90, "years": 1,
            "desiredAnnualSpend": usd(0), "safeWithdrawalRate": .04, "inflationRate": 0,
            "stocks": account, "cash": account,
            "debts": [{"name": loan, "balance": usd(1000), "rate": 0, "minPayment": usd(1)}]}
    run("create-scenario", {"scenario": "home", "plan": plan})
    run("use-budget-cash", {"scenario": "home", "revision": "1", "action": "link", **month})
    query = {"scenario": "home", "months": 1, "loanLiabilities": [close]}
    receipt = run("saved-forecast-receipt", query)
    row = receipt["rows"][0]
    assert row["restrictedEscrow"] == usd(escrow) and row["cash"] == usd(1890 - escrow)
    assert row["netWorth"] == usd(990) and row["liquidNetWorth"] == usd(990 - escrow)
    disbursement = {"loanId": loan, "id": "county-tax", "date": "2026-02-15",
                    "category": "property-tax", "amount": usd(25)}
    tax = run("record-escrow-disbursement", disbursement)
    assert run("record-escrow-disbursement", disbursement) == tax
    feb = run("loan-register", {**close, "date": "2026-02-15"})
    assert feb["escrow"]["balance"] == usd(escrow - 25) and feb["netAssets"]["value"] == usd(965)
    assert jan["householdCash"] == feb["householdCash"] and jan["remainingDebt"] == feb["remainingDebt"]
    assert run("category-spending", {"month": "2026-02"})["net"] == usd(25)
    assert run("loan-register", close) == jan
    assert run("replay-forecast", receipt) == receipt["rows"]
    return jan, feb


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    args = parser.parse_args()
    with TemporaryDirectory() as directory:
        for deposit in (30, 45):
            january, february = example(args.binary.resolve(), Path(directory), deposit)
            print(f"Checking ${january['householdCash']['value']['amount']}, debt $900, interest $10, "
                  f"escrow ${deposit}. After $25 property tax: escrow ${deposit - 25}, net assets $965.")
