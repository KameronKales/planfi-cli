"""Observe synthetic reimbursement entries in the pinned local GnuCash engine."""
import ctypes
import json
import tempfile
from pathlib import Path
import gnucash as gnc
ctypes.CDLL("libgncmod-backend-xml.so").qof_backend_module_init()

def ledger(book):
    usd = book.get_table().lookup("CURRENCY","USD")
    names = {"travel_cash": gnc.ACCT_TYPE_BANK, "family_travel": gnc.ACCT_TYPE_EXPENSE,
             "owed": gnc.ACCT_TYPE_RECEIVABLE, "opening": gnc.ACCT_TYPE_EQUITY}
    accounts = {}
    for name, typ in names.items():
        account = gnc.Account(book)
        account.SetName(name); account.SetType(typ); account.SetCommodity(usd)
        book.get_root_account().append_child(account); accounts[name] = account
    def post(day,month,name,amounts):
        assert sum(amounts.values()) == 0
        tx = gnc.Transaction(book); tx.BeginEdit(); tx.SetCurrency(usd)
        tx.SetDate(day,month,2026); tx.SetDescription(name)
        for account, cents in amounts.items():
            split = gnc.Split(book); split.SetAccount(accounts[account]); split.SetParent(tx)
            amount = gnc.GncNumeric(cents,100)
            split.SetAmount(amount); split.SetValue(amount)
        tx.CommitEdit()
    def balances(keys):
        out = {}
        for key in keys:
            value = accounts[key].GetBalance(); out[key] = 100*value.num()//value.denom()
        return out
    result = {}
    post(1,1,"Opening",dict(travel_cash=100000,opening=-100000))
    post(30,1,"Trip",dict(travel_cash=-30000,family_travel=6000,owed=24000))
    post(14,2,"Partial repayment",dict(travel_cash=15000,owed=-15000))
    result["partialReimbursementCents"] = balances(["travel_cash","family_travel","owed"])
    assert result["partialReimbursementCents"]==dict(travel_cash=85000,family_travel=6000,owed=9000)
    post(15,2,"Unreimbursed expense",dict(family_travel=9000,owed=-9000))
    result["expenseWriteoffCents"] = balances(["travel_cash","family_travel","owed"])
    assert result["expenseWriteoffCents"]==dict(travel_cash=85000,family_travel=15000,owed=0)
    return result

with tempfile.TemporaryDirectory() as scratch:
    with gnc.Session("xml://"+str(Path(scratch)/"household.gnucash"),gnc.SessionOpenMode.SESSION_NEW_STORE) as session:
        print(json.dumps(ledger(session.book),indent=2))
