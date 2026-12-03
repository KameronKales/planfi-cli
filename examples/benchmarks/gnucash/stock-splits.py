"""Observe forward and reverse same-security share splits in GnuCash 5.10."""
import ctypes
import json
import os
from decimal import Decimal
from fractions import Fraction
from pathlib import Path
from tempfile import TemporaryDirectory

import gnucash as gnc


def numeric(n):
    n = Fraction(n)
    return gnc.GncNumeric(n.numerator, n.denominator)


def decimal(n):
    return Decimal(n.num()) / Decimal(n.denom())


def ledger(path, numerator, denominator):
    with gnc.Session("xml://" + str(path), gnc.SessionOpenMode.SESSION_NEW_STORE) as session:
        book = session.book
        usd = book.get_table().lookup("CURRENCY", "USD")
        stock = gnc.GncCommodity(book, "Demo Equity", "NASDAQ", "DEMO", "", 1_000_000)
        book.get_table().insert(stock)

        def account(name, kind, commodity):
            item = gnc.Account(book)
            item.SetName(name)
            item.SetType(kind)
            item.SetCommodity(commodity)
            book.get_root_account().append_child(item)
            return item

        position = account("DEMO", gnc.ACCT_TYPE_STOCK, stock)
        cash = account("Cash", gnc.ACCT_TYPE_BANK, usd)
        capital = account("Opening equity", gnc.ACCT_TYPE_EQUITY, usd)
        def post(day, description, entries, split_action=False):
            transaction = gnc.Transaction(book)
            transaction.BeginEdit()
            transaction.SetCurrency(usd)
            transaction.SetDate(day, 1, 2026)
            transaction.SetDescription(description)
            for item, shares, value, lot in entries:
                line = gnc.Split(book)
                line.SetParent(transaction)
                line.SetAccount(item)
                line.SetAmount(numeric(shares))
                line.SetValue(numeric(value))
                if split_action:
                    line.MakeStockSplit()
                if lot is not None:
                    lot.add_split(line)
            transaction.CommitEdit()
            assert transaction.IsBalanced()

        post(2, "Opening cash", [(cash, 1000, 1000, None), (capital, -1000, -1000, None)])
        purchases = []
        for day, quantity in [(5, Decimal("3")), (6, Decimal("1.5"))]:
            lot = gnc.GncLot(book)
            lot.set_title(f"purchase-{day}")
            basis = quantity * 40
            post(day, "Purchase", [(position, quantity, basis, lot), (cash, -basis, -basis, None)])
            purchases.append((lot, quantity))
        factor = Decimal(numerator) / denominator
        post(15, "Split", [(position, quantity * (factor - 1), 0, lot) for lot, quantity in purchases], True)
        shares = [decimal(lot.get_balance()) for lot, _ in purchases]
        basis = [sum(decimal(gnc.Split(instance=entry).GetValue()) for entry in lot.get_split_list()) for lot, _ in purchases]
        balance = decimal(cash.GetBalance())
        return {"cash": f"{balance:.2f}", "quantities": [str(n) for n in shares],
                "basis": [f"{b:.2f}" for b in basis], "value": f"{balance + sum(shares) * 40 / factor:.2f}"}


if os.getenv("GNCROOT"):
    ctypes.CDLL("libgncmod-backend-xml.so").qof_backend_module_init()
with TemporaryDirectory() as root:
    print(json.dumps({f"{n}-for-{d}": ledger(Path(root) / f"{n}-{d}.gnucash", n, d)
                      for n, d in [(2, 1), (1, 2)]}, indent=2))
