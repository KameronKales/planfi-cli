"""Regenerate the synthetic cash-dividend and reinvestment observations with GnuCash 5.10."""
import ctypes
from decimal import Decimal
import json
import os
from pathlib import Path
from tempfile import TemporaryDirectory

import gnucash as gnc


def balance(account):
    value = account.GetBalance()
    return Decimal(value.num()) / Decimal(value.denom())


def ledger(path, reinvest):
    with gnc.Session("xml://" + str(path), gnc.SessionOpenMode.SESSION_NEW_STORE) as session:
        book = session.book
        root = book.get_root_account()
        usd = book.get_table().lookup("CURRENCY", "USD")
        stock = gnc.GncCommodity(book, "Demo equity", "NASDAQ", "DEMO", "", 100)
        book.get_table().insert(stock)

        def account(name, kind, commodity):
            item = gnc.Account(book)
            item.SetName(name)
            item.SetType(kind)
            item.SetCommodity(commodity)
            root.append_child(item)
            return item

        cash = account("Cash", gnc.ACCT_TYPE_BANK, usd)
        position = account("DEMO", gnc.ACCT_TYPE_STOCK, stock)
        capital = account("Opening Equity", gnc.ACCT_TYPE_EQUITY, usd)

        income = account("Dividend income", gnc.ACCT_TYPE_INCOME, usd)

        def post(day, month, name, splits):
            tx = gnc.Transaction(book)
            tx.BeginEdit()
            tx.SetCurrency(usd)
            tx.SetDate(day, month, 2026)
            tx.SetDescription(name)
            for account, units, dollars in splits:
                split = gnc.Split(book)
                split.SetParent(tx)
                split.SetAccount(account)
                split.SetAmount(gnc.GncNumeric(units, 1))
                split.SetValue(gnc.GncNumeric(dollars, 1))
            tx.CommitEdit()
            assert tx.IsBalanced()

        post(2, 1, "Opening", [(cash, 1000, 1000), (capital, -1000, -1000)])
        post(5, 1, "Buy ten shares", [(position, 10, 500), (cash, -500, -500)])
        post(20, 1, "Dividend", [(cash, 50, 50), (income, -50, -50)])
        if reinvest:
            post(20, 1, "Reinvest", [(position, 1, 50), (cash, -50, -50)])
        # The purchase values are the cost basis of the two open lots.
        costs = [split.GetValue() for split in position.GetSplitList()]
        basis = sum(Decimal(value.num()) / Decimal(value.denom()) for value in costs)
        return {"cash": f"{balance(cash):.2f}", "shares": int(balance(position)),
                "dividend": f"{-balance(income):.2f}", "basis": f"{basis:.2f}",
                "value": f"{balance(cash) + 50 * balance(position):.2f}"}


if os.getenv("GNCROOT"):
    ctypes.CDLL("libgncmod-backend-xml.so").qof_backend_module_init()
with TemporaryDirectory() as directory:
    print(json.dumps({name: ledger(Path(directory) / f"{name}.gnucash", name == "reinvest")
                      for name in ("cash", "reinvest")}, indent=2))
