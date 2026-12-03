"""Print independently observed balances using GnuCash and the compiled libofx reader."""
import argparse
import csv
import ctypes
from datetime import datetime, timezone
from decimal import Decimal
import json
import os
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory

import gnucash as gnc

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("reader", type=Path, help="parse-ofx executable built by run.sh")
args = parser.parse_args()
if os.getenv("GNCROOT"):
    ctypes.CDLL("libgncmod-backend-xml.so").qof_backend_module_init()
examples = Path(__file__).resolve().parents[2]

def posting(book, currency, accounts, date, name, entries):
    transaction = gnc.Transaction(book)
    transaction.BeginEdit()
    transaction.SetCurrency(currency)
    transaction.SetDate(date.day, date.month, date.year)
    transaction.SetDescription(name)
    for account, amount in entries:
        split = gnc.Split(book)
        split.SetAccount(accounts[account])
        split.SetParent(transaction)
        value = gnc.GncNumeric(int(100 * amount), 100)
        split.SetAmount(value)
        split.SetValue(value)
    transaction.CommitEdit()

def run(scratch, fixture):
    statement = scratch / "card.ofx"
    data = json.loads((examples / (fixture + ".json")).read_text())
    statement.write_text(data["card"]["statement"])
    decoded = subprocess.check_output([str(args.reader.resolve()), str(statement)], text=True)
    with gnc.Session("xml://" + str(scratch / (fixture + ".gnucash")), gnc.SessionOpenMode.SESSION_NEW_STORE) as session:
        book = session.book
        currency = book.get_table().lookup("CURRENCY", "USD")
        accounts = {}
        for name, kind in [("cash", gnc.ACCT_TYPE_BANK), ("card", gnc.ACCT_TYPE_CREDIT),
                           ("groceries", gnc.ACCT_TYPE_EXPENSE), ("card-charges", gnc.ACCT_TYPE_EXPENSE), ("opening", gnc.ACCT_TYPE_EQUITY)]:
            account = gnc.Account(book)
            account.SetName(name)
            account.SetType(kind)
            account.SetCommodity(currency)
            book.get_root_account().append_child(account)
            accounts[name] = account
        posting(book, currency, accounts, datetime(2024, 1, 1), "Opening checking", [("cash", 1000), ("opening", -1000)])
        for row in csv.reader(decoded.splitlines(), delimiter="\t"):
            if row[0] != "txn":
                continue
            _, identifier, timestamp, value, name = row
            counterpart = "groceries"
            if identifier == "PAY1":
                counterpart = "cash"
            elif identifier in {"I1", "F1", "S1"}:
                counterpart = "card-charges"
            when = datetime.fromtimestamp(int(timestamp), timezone.utc)
            amount = Decimal(value)
            posting(book, currency, accounts, when, name, [("card", amount), (counterpart, -amount)])
        values = {}
        for key in ("cash", "card", "groceries", "card-charges"):
            balance = accounts[key].GetBalance()
            values[key] = Decimal(balance.num()) / balance.denom()
        values["netAssets"] = values["cash"] + values["card"]
        return {key: f"{value:.2f}" for key, value in values.items()}

with TemporaryDirectory() as tmp:
    observations = {name: run(Path(tmp), name) for name in ("card-register", "card-register-60", "card-finance-charges")}
print(json.dumps(observations, indent=2))
