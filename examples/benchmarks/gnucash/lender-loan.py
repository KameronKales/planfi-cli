"""Regenerate the two synthetic lender observations with native GnuCash 5.10."""
import ctypes
from decimal import Decimal
import json
import os
from pathlib import Path
from tempfile import TemporaryDirectory

import gnucash as gnc


def ledger(path, principal):
    with gnc.Session("xml://" + str(path), gnc.SessionOpenMode.SESSION_NEW_STORE) as session:
        book = session.book
        currency = book.get_table().lookup("CURRENCY", "USD")
        accounts = {}
        for name, kind in [("cash", gnc.ACCT_TYPE_BANK), ("debt", gnc.ACCT_TYPE_LIABILITY),
                           ("interest", gnc.ACCT_TYPE_EXPENSE), ("opening", gnc.ACCT_TYPE_EQUITY)]:
            account = gnc.Account(book)
            account.SetName(name)
            account.SetType(kind)
            account.SetCommodity(currency)
            book.get_root_account().append_child(account)
            accounts[name] = account

        def post(day, legs):
            transaction = gnc.Transaction(book)
            transaction.BeginEdit()
            transaction.SetCurrency(currency)
            transaction.SetDate(day, 1, 2026)
            for name, amount in legs:
                split = gnc.Split(book)
                split.SetParent(transaction)
                split.SetAccount(accounts[name])
                split.SetAmount(gnc.GncNumeric(amount, 1))
                split.SetValue(gnc.GncNumeric(amount, 1))
            transaction.CommitEdit()
            assert transaction.IsBalanced()

        post(1, [("cash", 2000), ("debt", -1000), ("opening", -1000)])
        post(31, [("cash", -principal - 10), ("debt", principal), ("interest", 10)])
        def balance(name):
            result = accounts[name].GetBalance()
            return Decimal(result.num()) / Decimal(result.denom())

        cash, debt = balance("cash"), -balance("debt")
        return {"principal": principal, "householdCash": f"{cash:.2f}",
                "remainingDebt": f"{debt:.2f}", "interestExpense": f"{balance('interest'):.2f}",
                "netAssets": f"{cash - debt:.2f}"}


if __name__ == "__main__":
    ctypes.CDLL(os.environ.get("PLANFI_GNUCASH_XML", "libgncmod-backend-xml.so")).qof_backend_module_init()
    with TemporaryDirectory() as directory:
        print(json.dumps([ledger(Path(directory) / f"{n}.gnucash", n) for n in (100, 150)], indent=2))
