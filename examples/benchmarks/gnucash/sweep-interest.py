"""Regenerate the three ordinary USD sweep examples with GnuCash 5.10."""
import ctypes
from decimal import Decimal
import json
import os
from pathlib import Path
from tempfile import TemporaryDirectory

import gnucash as gnc


def ledger(path, deposit_cents, interest_cents):
    with gnc.Session("xml://" + str(path), gnc.SessionOpenMode.SESSION_NEW_STORE) as session:
        book = session.book
        usd = book.get_table().lookup("CURRENCY", "USD")

        def account(name, kind):
            item = gnc.Account(book)
            item.SetName(name)
            item.SetType(kind)
            item.SetCommodity(usd)
            book.get_root_account().append_child(item)
            return item

        cash = account("Brokerage settled USD", gnc.ACCT_TYPE_BANK)
        opening = account("Opening equity", gnc.ACCT_TYPE_EQUITY)
        outside = account("Owner contributions", gnc.ACCT_TYPE_EQUITY)
        income = account("Bank sweep interest", gnc.ACCT_TYPE_INCOME)

        def credit(day, name, source, cents):
            tx = gnc.Transaction(book)
            tx.BeginEdit()
            tx.SetCurrency(usd)
            tx.SetDate(day, 1, 2026)
            tx.SetDescription(name)
            for target, value in [(cash, cents), (source, -cents)]:
                leg = gnc.Split(book)
                leg.SetParent(tx)
                leg.SetAccount(target)
                leg.SetValue(gnc.GncNumeric(value, 100))
                leg.SetAmount(gnc.GncNumeric(value, 100))
            tx.CommitEdit()
            assert tx.IsBalanced()

        def balance(account):
            value = account.GetBalance()
            return Decimal(value.num()) / Decimal(value.denom())

        credit(2, "Opening", opening, 100000)
        if deposit_cents:
            credit(3, "Contribution", outside, deposit_cents)
        if interest_cents:
            credit(20, "Credited bank sweep interest", income, interest_cents)
        external = -balance(outside)
        interest = -balance(income)
        closing = balance(cash)
        gain = closing + balance(opening) - external
        return {"cash": f"{closing:.2f}", "interest": f"{abs(interest):.2f}",
                "netExternalFlow": f"{abs(external):.2f}", "gain": f"{gain:.2f}"}


if os.getenv("GNCROOT"):
    ctypes.CDLL("libgncmod-backend-xml.so").qof_backend_module_init()
with TemporaryDirectory() as directory:
    variants = [("interest", 0, 417), ("owner-deposit", 417, 0), ("both", 2000, 417)]
    print(json.dumps({key: ledger(Path(directory) / f"{key}.gnucash", deposit, interest)
                      for key, deposit, interest in variants}, indent=2))
