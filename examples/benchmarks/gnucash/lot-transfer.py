"""Post transfers and mark broker positions with GnuCash 5.10 and its Python bindings."""
import ctypes
from datetime import datetime, timezone
from decimal import Decimal, ROUND_HALF_UP
import json
from pathlib import Path
from tempfile import TemporaryDirectory

import gnucash as g

ctypes.CDLL("libgncmod-backend-xml.so").qof_backend_module_init()


def numeric(value):
    numerator, denominator = Decimal(value).as_integer_ratio()
    return g.GncNumeric(numerator, denominator)


def decimal(value):
    return Decimal(value.num()) / value.denom()


def run(path, opening, basis, moved, price):
    opening, basis, moved, price = map(Decimal, (opening, basis, moved, price))
    carried = (basis * moved / opening).quantize(Decimal(".01"), rounding=ROUND_HALF_UP)
    with g.Session("xml://" + str(path), g.SessionOpenMode.SESSION_NEW_STORE) as session:
        book = session.get_book()
        usd = book.get_table().lookup("CURRENCY", "USD")
        stock = g.GncCommodity(book, "Synthetic listed stock", "NASDAQ", "TEST", "", 1_000_000)
        book.get_table().insert(stock)
        root = book.get_root_account()

        def create_account(name, kind, currency):
            account = g.Account(book)
            account.SetName(name)
            account.SetType(kind)
            account.SetCommodity(currency)
            root.append_child(account)
            return account

        def post(year, name, legs):
            transaction = g.Transaction(book)
            transaction.BeginEdit()
            transaction.SetCurrency(usd)
            transaction.SetDate(2, 1, year)
            transaction.SetDescription(name)
            for account, quantity, value in legs:
                split = g.Split(book)
                split.SetParent(transaction)
                split.SetAccount(account)
                split.SetAmount(numeric(quantity))
                split.SetValue(numeric(value))
            transaction.CommitEdit()
            assert transaction.IsBalanced()

        source = create_account("Source brokerage", g.ACCT_TYPE_STOCK, stock)
        destination = create_account("Destination brokerage", g.ACCT_TYPE_STOCK, stock)
        cash = create_account("Cash", g.ACCT_TYPE_BANK, usd)
        equity = create_account("Capital", g.ACCT_TYPE_EQUITY, usd)
        post(2020, "Opening cash", [(cash, basis, basis), (equity, -basis, -basis)])
        post(2020, "Opening buy", [(cash, -basis, -basis), (source, opening, basis)])
        post(2026, "Same-owner securities transfer", [(source, -moved, -carried), (destination, moved, carried)])

        prices = book.get_price_db()
        quote = g.GncPrice(book)
        quote.set_commodity(stock)
        quote.set_currency(usd)
        quote.set_time64(datetime(2026, 1, 2, tzinfo=timezone.utc))
        quote.set_value(numeric(price))
        quote.set_typestr("last")
        assert prices.add_price(quote)

        report = {}
        total = Decimal(0)
        for name, account in [("from", source), ("to", destination)]:
            value = decimal(prices.convert_balance_latest_price(account.GetBalance(), stock, usd))
            carrying_basis = sum(decimal(split.GetValue()) for split in account.GetSplitList())
            report[name] = {"quantity": str(decimal(account.GetBalance())),
                            "basis": f"{carrying_basis:.2f}", "marketValue": f"{value:.2f}"}
            total += value
        income = sum(decimal(a.GetBalance()) for a in root.get_descendants() if a.GetType() == g.ACCT_TYPE_INCOME)
        report.update(cash=f"{decimal(cash.GetBalance()):.2f}", totalMarketValue=f"{total:.2f}", realizedGains=f"{income:.2f}")
        session.save()
        return report


with TemporaryDirectory() as directory:
    root = Path(directory)
    observed = {name: run(root / (name + ".gnucash"), *fixture) for name, fixture in [
        ("whole", ("10", "300", "4", "50")),
        ("fractional", ("3.333333", "101.01", "1.111111", "60")),
        ("residual", ("3", "100", "1", "50")),
    ]}
    print(json.dumps(observed, indent=2))
