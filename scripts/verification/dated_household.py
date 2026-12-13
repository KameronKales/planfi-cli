"""Run python3 dated_household.py /path/to/planfi with the dated account receipt feature."""
import json
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory


def usd(amount):
    return {"currency": "USD", "amount": amount}


# Invented cash paid from checking to the household's brokerage in February.
STATEMENT = """<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS>
<CURDEF>USD</CURDEF><BANKACCTFROM><BANKID>111111111</BANKID><ACCTID>FICT-1001</ACCTID>
<ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTFROM><BANKTRANLIST><DTSTART>20240201</DTSTART>
<DTEND>20240229</DTEND><STMTTRN><TRNTYPE>DEBIT</TRNTYPE><DTPOSTED>20240202</DTPOSTED>
<TRNAMT>-500.00</TRNAMT><FITID>FUND-01</FITID><NAME>Brokerage funding</NAME></STMTTRN>
</BANKTRANLIST><LEDGERBAL><BALAMT>500.00</BALAMT><DTASOF>20240229</DTASOF></LEDGERBAL>
</STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>"""


def example(binary, directory):
    database = directory / "household.sqlite"

    def call(op, body=None, *, store=True, expect_error=False):
        command = [str(binary), "--json"]
        if store:
            command.extend(["--db", str(database)])
        proc = subprocess.run([*command, "ops", op], capture_output=True, text=True,
                              input=json.dumps(body) if body is not None else "", timeout=30)
        reply = json.loads(proc.stdout)
        if expect_error and proc.returncode and not reply["ok"]:
            return reply["error"]
        if expect_error or proc.returncode or not reply["ok"]:
            raise RuntimeError(f"{op}: {reply}")
        return reply["result"]

    plan = call("example")["plan"]
    for asset in ("stocks", "cash"):
        plan[asset].update(initialValue=usd("0.00"), monthlyContribution=usd("0.00"), annualAppreciationRate=0)
    plan["inflationRate"] = 0
    scenario = {"scenario": "finch"}
    opening = {"date": "2024-01-01", "amount": usd("1000.00")}
    written = call("set-opening-cash", opening)
    call("import-bank-statement", {"bankId": "111111111", "accountId": "FICT-1001",
                                  "destination": "checking", "statement": STATEMENT})
    saved = call("create-scenario", {**scenario, "plan": plan})
    account = {"id": "broker", "name": "Brokerage", "institution": "Example", "owners": ["Finch"],
               "kind": "brokerage", "asOf": "2024-02-29",
               "balance": {"status": "known", "value": usd("500.00")}}
    first = call("save-investment-account", {"account": account})
    request = {**scenario, "accountIds": ["broker"], "months": 12}
    january = call("use-budget-cash", {**scenario, "revision": saved["revision"], "action": "link", "month": "2024-01"})
    error = call("forecast-with-accounts", request, expect_error=True)
    assert error["code"] == "invalid_input" and error["pointer"] == "/accountIds/0", error
    print("January cash and February brokerage:", error["message"])
    call("use-budget-cash", {**scenario, "revision": january["revision"], "action": "link", "month": "2024-02"})
    february = call("forecast-with-accounts", request)
    assert february["rows"][0]["netWorth"] == usd("1000.00")
    print("February close: $500.00 in checking + $500.00 in brokerage = $1,000.00")

    # The brokerage subsequently corrects its statement valuation on the same date.
    account["balance"]["value"] = usd("800.00")
    second = call("save-investment-account", {"account": account, "revision": first["revision"]})
    receipt = call("saved-forecast-receipt", {**request, "expectedRevisions": {"broker": second["revision"]}})
    path = directory / "receipt.json"
    path.write_text(json.dumps(receipt), encoding="utf-8")
    assert receipt["receiptVersion"] == 7 and receipt["scenarioRevision"] == "3"
    assert receipt["rows"][0]["netWorth"] == usd("1300.00")
    assert receipt["budgetCashSource"]["asOf"] == receipt["accountSources"][0]["asOf"] == "2024-02-29"

    call("set-opening-cash", {**opening, "revision": written["revision"], "amount": usd("1100.00")})
    account["balance"]["value"] = usd("900.00")
    call("save-investment-account", {"account": account, "revision": second["revision"]})
    live = call("forecast-with-accounts", request)
    original = json.loads(path.read_text(encoding="utf-8"))
    replayed = call("replay-forecast", original, store=False)
    assert live["rows"][0]["netWorth"] == usd("1500.00")
    assert len(replayed) == 13 and replayed == original["rows"]
    print("After both edits: $1,500.00 live. Replayed all 13 original rows, opening at $1,300.00.")


if __name__ == "__main__":
    with TemporaryDirectory() as work:
        example(Path(sys.argv[1]).resolve(), Path(work))
