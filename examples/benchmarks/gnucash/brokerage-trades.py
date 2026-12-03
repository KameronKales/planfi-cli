"""Regenerate the synthetic single-lot sale observations with GnuCash 5.10."""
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


def ledger(path, fee):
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

        post(2, 1, "Opening", [(cash, 1000, 1000), (capital, -1000, -1000)])
        post(5, 1, "Buy", [(position, 10, 505), (cash, -505, -505)])
        net = 240 - fee
        post(2, 2, "Sell", [(position, -4, -net), (cash, net, net)])
        position.ScrubLots()
        gain_account = next(a for a in root.get_descendants() if a.GetType() == gnc.ACCT_TYPE_INCOME)
        gain = -balance(gain_account)
        return {"saleFee": f"{fee:.2f}", "cash": f"{balance(cash):.2f}",
                "shares": int(balance(position)), "realizedGain": f"{gain:.2f}"}


if os.getenv("GNCROOT"):
    ctypes.CDLL("libgncmod-backend-xml.so").qof_backend_module_init()
with TemporaryDirectory() as directory:
    print(json.dumps([ledger(Path(directory) / f"fee-{fee}.gnucash", fee) for fee in (2, 0)], indent=2))
