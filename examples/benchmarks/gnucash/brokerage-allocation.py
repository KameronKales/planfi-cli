"""Independent GnuCash 5.10 book and closing-quote valuations on synthetic assets."""
import ctypes
from datetime import datetime, timezone
from fractions import Fraction
import json
from pathlib import Path
from tempfile import TemporaryDirectory

import gnucash as g
ctypes.CDLL('libgncmod-backend-xml.so').qof_backend_module_init()


def value(n):
    return Fraction(n.num(), n.denom())


def portfolio(where, stock_count):
    def numeric(dollars):
        return g.GncNumeric(dollars, 1)

    with g.Session('xml://' + str(where), g.SessionOpenMode.SESSION_NEW_STORE) as session:
        book = session.get_book()
        usd = book.get_table().lookup('CURRENCY', 'USD')
        stock = g.GncCommodity(book, 'Synthetic listed stock', 'NASDAQ', 'SYN', '', 100)
        book.get_table().insert(stock)
        def account(name, kind, unit=usd):
            target = g.Account(book)
            target.SetName(name)
            target.SetType(kind)
            target.SetCommodity(unit)
            book.get_root_account().append_child(target)
            return target
        def trade(description, legs):
            txn = g.Transaction(book)
            txn.BeginEdit()
            txn.SetCurrency(usd)
            txn.SetDate(1, 1, 2026)
            txn.SetDescription(description)
            for target, units, amount in legs:
                s = g.Split(book)
                s.SetParent(txn)
                s.SetAccount(target)
                s.SetAmount(numeric(units))
                s.SetValue(numeric(amount))
            txn.CommitEdit()
            assert txn.IsBalanced()
        checking = account('Checking', g.ACCT_TYPE_BANK)
        settled = account('Brokerage cash', g.ACCT_TYPE_BANK)
        position = account('Shares', g.ACCT_TYPE_STOCK, stock)
        opening = account('Opening balances', g.ACCT_TYPE_EQUITY)
        trade('Opening balances', [(checking, 1700, 1700), (settled, 10000, 10000), (opening, -11700, -11700)])
        if stock_count:
            trade('Buy synthetic stock', [(settled, -100 * stock_count, -100 * stock_count), (position, stock_count, 100 * stock_count)])
        years = []
        price_database = book.get_price_db()
        for i, closing_price in enumerate([100, 110, 121]):
            quote = g.GncPrice(book)
            quote.set_commodity(stock)
            quote.set_currency(usd)
            quote.set_time64(datetime(2026+i, 1, 1, tzinfo=timezone.utc))
            quote.set_value(numeric(closing_price))
            quote.set_typestr('last')
            assert price_database.add_price(quote)
            marked = value(price_database.convert_balance_latest_price(position.GetBalance(), stock, usd))
            cash = value(settled.GetBalance())
            bank = value(checking.GetBalance())
            years.append({'brokerageCash': int(cash), 'stockMarketValue': int(marked), 'brokerage': int(cash+marked), 'checking': int(bank), 'household': int(cash+marked+bank)})
        return years


with TemporaryDirectory() as folder:
    report = {str(shares): portfolio(Path(folder)/f'{shares}.gnucash', shares) for shares in (0,60,100)}
assert [rows[1]['brokerage'] for rows in report.values()] == [10000,10600,11000]
assert report['60'][2]['brokerage'] == 11260
print(json.dumps(report, indent=2))
