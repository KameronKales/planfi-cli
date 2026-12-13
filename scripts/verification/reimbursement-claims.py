"""Track a synthetic trip claim, then compare a final bank payment with a write-off."""
import argparse
import json
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory


def usd(amount):
    return {"currency": "USD", "amount": f"{amount:.2f}"}


def posting(reference):
    return {"destination": "checking", "fitId": reference}


def example(binary, db, disposition):
    def run(operation, request, expected_error=None):
        proc = subprocess.run([binary, "--db", db, "--json", "ops", operation],
                              input=json.dumps(request), text=True, capture_output=True)
        reply = json.loads(proc.stdout)
        if expected_error:
            assert reply["error"]["code"] == expected_error, reply
            return
        if not reply["ok"]:
            raise RuntimeError(f"{operation}: {reply}")
        return reply["result"]

    def import_rows(rows, allocations):
        run("import-bank-statement", {
            "bankId": "demo-bank", "accountId": "100", "destination": "checking",
            "csvMapping": {"dateFormat": "YYYY-MM-DD", "currency": "USD", "dateColumn": "Date",
                           "payeeColumn": "Payee", "amountColumn": "Amount", "referenceColumn": "ID"},
            "statement": "Date,Payee,Amount,ID\n" + rows, "allocations": allocations})

    run("set-opening-cash", {"date": "2026-01-01", "amount": usd(1000)})
    import_rows("2026-01-30,Trip,-300,T1\n2026-02-14,Employer,150,P1\n", {
        "T1": [{"category": "family", "amount": usd(60)}, {"category": "work", "amount": usd(240)}],
        "P1": [{"category": "work", "amount": usd(150)}]})
    claim = {"id": "trip", "payer": "Example Employer", "expense": posting("T1"),
             "claimedAmount": usd(240), "repayments": [{"posting": posting("P1"), "amount": usd(150)}]}
    request = {"claim": claim, "revision": ""}
    saved = run("save-reimbursement-claim", request)
    assert saved == run("save-reimbursement-claim", request)
    asset = {"initialValue": usd(0), "annualAppreciationRate": 0, "monthlyContribution": usd(0)}
    plan = {"age": 42, "retirementAge": 65, "years": 1, "lifeExpectancy": 95,
            "desiredAnnualSpend": usd(0), "safeWithdrawalRate": 0.04, "inflationRate": 0,
            "stocks": asset, "cash": asset}
    scenario = run("create-scenario", {"scenario": "travel", "plan": plan})
    run("use-budget-cash", {"scenario": "travel", "action": "link", "month": "2026-02",
                            "revision": scenario["revision"]})
    def balance(date):
        report = run("reimbursement-claims", {"date": date, "payer": "Example Employer"})
        row = report["claims"][0]
        assert report["reviewedOutstanding"] == row["outstanding"]
        return row

    january, february = balance("2026-01-31"), balance("2026-02-28")
    assert january["outstanding"] == usd(240) and january["repaid"] == usd(0)
    assert february["outstanding"] == usd(90) and february["householdCost"] == usd(60)
    selected = {"scenario": "travel", "months": 2,
                "reimbursementClaims": {"date": "2026-02-28", "claimIds": ["trip"]}}
    forecast = run("forecast-with-accounts", selected)
    pin = {**selected, "expectedSourceVersion": forecast["sourceVersion"]}
    receipt = run("saved-forecast-receipt", pin)
    for row in forecast["rows"]:
        assert [row[k] for k in ("cash", "liquidNetWorth", "reimbursementReceivable", "netWorth")] == [
            usd(850), usd(850), usd(90), usd(940)]

    if disposition == "paid":
        import_rows("2026-02-26,Employer,90,P2\n", {"P2": [{"category": "work", "amount": usd(90)}]})
        claim["repayments"].append({"posting": posting("P2"), "amount": usd(90)})
        final_cash, final_cost = 940, 60
    else:
        claim["writeOffs"] = [{"id": "denial", "date": "2026-02-26", "amount": usd(90)}]
        final_cash, final_cost = 850, 150
    run("save-reimbursement-claim", {"revision": saved["revision"], "claim": claim})
    closed = balance("2026-02-28")
    row = run("forecast-with-accounts", selected)["rows"][0]
    assert closed["outstanding"] == usd(0) and closed["householdCost"] == usd(final_cost)
    assert row["cash"] == usd(final_cash) and row["netWorth"] == usd(final_cash)
    run("saved-forecast-receipt", pin, expected_error="revision_conflict")
    assert run("replay-forecast", receipt) == forecast["rows"]
    return {"januaryOwed": january["outstanding"]["amount"], "februaryChecking": forecast["rows"][0]["cash"]["amount"],
            "februaryOwed": february["outstanding"]["amount"], "februaryHouseholdCost": february["householdCost"]["amount"],
            "februaryNetWorth": forecast["rows"][0]["netWorth"]["amount"], "status": closed["status"],
            "finalChecking": row["cash"]["amount"], "finalOwed": closed["outstanding"]["amount"],
            "finalHouseholdCost": closed["householdCost"]["amount"], "priorReceiptReplayed": True}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    args = parser.parse_args()
    with TemporaryDirectory() as folder:
        print(json.dumps({key: example(args.binary.resolve(), Path(folder) / (key + ".sqlite"), key)
                          for key in ("paid", "written-off")}, indent=2))
