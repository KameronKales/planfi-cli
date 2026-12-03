"""Recreate dated USD marks with GnuCash 5.10's actual account and price database APIs."""
import ctypes
from datetime import datetime, timezone
from fractions import Fraction
import json
from pathlib import Path
from tempfile import TemporaryDirectory

import gnucash as gnc

# Debian's GnuCash Python bindings can run independently of its desktop UI.
ctypes.CDLL("libgncmod-backend-xml.so").qof_backend_module_init()


def close(date):
    return datetime.fromisoformat(date).replace(hour=23, minute=59, tzinfo=timezone.utc)


def observe(path, euro_cents, quotes, reporting_dates):
    with gnc.Session("xml://" + str(path), gnc.SessionOpenMode.SESSION_NEW_STORE) as session:
        book = session.get_book()
        eur = book.get_table().lookup("CURRENCY", "EUR")
        usd = book.get_table().lookup("CURRENCY", "USD")

        def account(name, kind, unit):
            a = gnc.Account(book)
            a.SetName(name)
            a.SetType(kind)
            a.SetCommodity(unit)
            book.get_root_account().append_child(a)
            return a

        foreign = account("Foreign brokerage", gnc.ACCT_TYPE_ASSET, eur)
        home = account("Domestic brokerage", gnc.ACCT_TYPE_ASSET, usd)
        equity = account("Opening equity", gnc.ACCT_TYPE_EQUITY, usd)
        tx = gnc.Transaction(book)
        tx.BeginEdit()
        tx.SetCurrency(usd)
        tx.SetDate(1, 1, 2026)
        for a, quantity in [(foreign, euro_cents), (home, 1000), (equity, -euro_cents-1000)]:
            split = gnc.Split(book)
            split.SetAccount(a)
            split.SetParent(tx)
            split.SetAmount(gnc.GncNumeric(quantity, 100))
            split.SetValue(gnc.GncNumeric(quantity, 100))
        tx.CommitEdit()
        prices = book.get_price_db()
        for date, usd_per_eur in quotes:
            price = gnc.GncPrice(book)
            price.set_commodity(eur)
            price.set_currency(usd)
            rate = Fraction(usd_per_eur)
            price.set_value(gnc.GncNumeric(rate.numerator, rate.denominator))
            price.set_typestr("last")
            price.set_time64(close(date))
            assert prices.add_price(price)
        results = []
        for date in reporting_dates:
            value = prices.convert_balance_nearest_before_price_t64(foreign.GetBalance(), eur, usd, close(date))
            cents = Fraction(value.num, value.denom) * 100
            domestic = home.GetBalance()
            total = cents + Fraction(domestic.num(), domestic.denom()) * 100
            assert cents.denominator == total.denominator == 1
            results.append({"date": date, "foreignCentsUSD": int(cents), "totalCentsUSD": int(total)})
        return results


with TemporaryDirectory() as temp:
    rows = observe(Path(temp)/"main.gnucash", 10000, [("2026-01-30", "1.10"), ("2026-02-28", "1.20")],
                   ["2026-01-31", "2026-02-28"])
    rows += observe(Path(temp)/"round.gnucash", 1, [("2026-05-31", "1.50")], ["2026-05-31"])
    print(json.dumps(rows, indent=2))
