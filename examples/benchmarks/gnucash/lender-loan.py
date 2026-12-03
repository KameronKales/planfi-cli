"""Regenerate the two synthetic lender observations with native GnuCash 5.10."""
import argparse
import ctypes
from decimal import Decimal
import json
import os
from pathlib import Path
from tempfile import TemporaryDirectory

import gnucash as gnc


def ledger(path, principal, escrow=None):
    with gnc.Session("xml://" + str(path), gnc.SessionOpenMode.SESSION_NEW_STORE) as session:
        book = session.book
        currency = book.get_table().lookup("CURRENCY", "USD")
        accounts = {}
        for name, kind in [("cash", gnc.ACCT_TYPE_BANK), ("debt", gnc.ACCT_TYPE_LIABILITY),
                           ("interest", gnc.ACCT_TYPE_EXPENSE), ("opening", gnc.ACCT_TYPE_EQUITY),
                           ("escrow", gnc.ACCT_TYPE_ASSET), ("propertyTax", gnc.ACCT_TYPE_EXPENSE)]:
            account = gnc.Account(book)
            account.SetName(name)
            account.SetType(kind)
            account.SetCommodity(currency)
            book.get_root_account().append_child(account)
            accounts[name] = account

        def post(day, legs, month=1):
            transaction = gnc.Transaction(book)
            transaction.BeginEdit()
            transaction.SetCurrency(currency)
            transaction.SetDate(day, month, 2026)
            for name, amount in legs:
                split = gnc.Split(book)
                split.SetParent(transaction)
                split.SetAccount(accounts[name])
                split.SetAmount(gnc.GncNumeric(amount, 1))
                split.SetValue(gnc.GncNumeric(amount, 1))
            transaction.CommitEdit()
            assert transaction.IsBalanced()

        post(1, [("cash", 2000), ("debt", -1000), ("opening", -1000)])
        payment = [("cash", -principal - 10 - (escrow or 0)), ("debt", principal), ("interest", 10)]
        if escrow is not None:
            payment.append(("escrow", escrow))
        post(31, payment)
        def balance(name):
            result = accounts[name].GetBalance()
            return Decimal(result.num()) / Decimal(result.denom())

        if escrow is not None:
            def snapshot():
                amounts = {key: balance(key) for key in ("cash", "escrow", "debt", "interest", "propertyTax")}
                amounts["netAssets"] = amounts["cash"] + amounts["escrow"] + amounts["debt"]
                amounts["debt"] = -amounts["debt"]
                return {key: f"{value:.2f}" for key, value in amounts.items()}

            before = snapshot()
            post(15, [("propertyTax", 25), ("escrow", -25)], month=2)
            return {"contribution": escrow, "jan": before, "feb": snapshot()}

        cash, debt = balance("cash"), -balance("debt")
        return {"principal": principal, "householdCash": f"{cash:.2f}",
                "remainingDebt": f"{debt:.2f}", "interestExpense": f"{balance('interest'):.2f}",
                "netAssets": f"{cash - debt:.2f}"}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--escrow", action="store_true")
    args = parser.parse_args()
    ctypes.CDLL(os.environ.get("PLANFI_GNUCASH_XML", "libgncmod-backend-xml.so")).qof_backend_module_init()
    with TemporaryDirectory() as directory:
        if args.escrow:
            results = [ledger(Path(directory) / f"{n}.gnucash", 100, n) for n in (30, 45)]
        else:
            results = [ledger(Path(directory) / f"{n}.gnucash", n) for n in (100, 150)]
        print(json.dumps(results, indent=2))
