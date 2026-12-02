"""Use GnuCash's Python accounting engine and C generic-import matcher on libofx records."""
import csv
import ctypes as C
from datetime import datetime, timezone
from decimal import Decimal
import os
from pathlib import Path
import subprocess
import gnucash as g

def native(lib, name, result, *args):
    f = getattr(lib, name)
    f.restype, f.argtypes = result, args
    return f

def library(name):
    return C.CDLL(name)
ptr = C.c_void_p
xml = library('libgncmod-backend-xml.so')
if os.getenv('GNCROOT'):
    xml.qof_backend_module_init()  # XML backend in this extracted package
importer = library('libgnc-generic-import.so')
glib = library('libglib-2.0.so.0')
new_table = native(glib, 'g_hash_table_new_full', ptr, ptr, ptr, ptr, ptr)
drop_table = native(glib, 'g_hash_table_destroy', None, ptr)
online = native(importer, 'gnc_import_set_split_online_id', None, ptr, C.c_char_p)
duplicate = native(importer, 'gnc_import_exists_online_id', C.c_int, ptr, ptr)
uri = 'xml://' + str(Path('january.gnucash').resolve())
modes = g.SessionOpenMode

def numeric(amount):
    return g.GncNumeric(int(Decimal(amount)*100), 100)

def dollars(number):
    return f'{Decimal(number.num()) / Decimal(number.denom()):.2f}'

def begin(book, checking, currency, label, amount, posted):
    txn = g.Transaction(book)
    txn.BeginEdit()
    txn.SetCurrency(currency)
    txn.SetDate(posted.day, posted.month, posted.year)
    txn.SetDescription(label)
    split = g.Split(book)
    split.SetAccount(checking)
    split.SetParent(txn)
    split.SetValue(amount)
    split.SetAmount(amount)
    return txn, split

def offset(txn, book, other, amount):
    split = g.Split(book)
    split.SetAccount(other)
    split.SetParent(txn)
    split.SetValue(amount.neg())
    split.SetAmount(amount.neg())

def reconcile(split):
    split.SetReconcile('y')
    split.SetDateReconciledSecs(datetime(2024,1,31,12,tzinfo=timezone.utc))

def read_statement():
    text = subprocess.check_output(['./parse-ofx','statement.ofx'],text=True)
    posted = []
    closing = None
    for kind,key,date_or_amount,*rest in csv.reader(text.splitlines(),delimiter='\t'):
        if kind == 'txn':
            posted.append((key,datetime.fromtimestamp(int(date_or_amount),timezone.utc),rest[0],rest[1]))
        if kind == 'balance':
            assert key == 'USD'
            closing = numeric(date_or_amount)
    assert closing is not None and posted
    return posted, closing

def new_book():
    with g.Session(uri,modes.SESSION_NEW_STORE) as session:
        book = session.book
        root = book.get_root_account()
        usd = book.get_table().lookup('CURRENCY','USD')
        for name, typ in [('Checking',g.ACCT_TYPE_BANK), ('Opening',g.ACCT_TYPE_EQUITY), ('Income',g.ACCT_TYPE_INCOME), ('Expense',g.ACCT_TYPE_EXPENSE)]:
            account = g.Account(book)
            account.SetName(name)
            account.SetType(typ)
            account.SetCommodity(usd)
            root.append_child(account)
        amount = numeric('1000.00')
        txn, first = begin(book,root.lookup_by_name('Checking'),usd,'Synthetic opening',amount,datetime(2023,12,31))
        offset(txn,book,root.lookup_by_name('Opening'),amount)
        first.SetReconcile('y')
        first.SetDateReconciledSecs(datetime(2023,12,31,12,tzinfo=timezone.utc))
        txn.CommitEdit()
        print('Opening reconciled USD',dollars(root.lookup_by_name('Checking').GetReconciledBalance()))

def import_statement(attempt):
    with g.Session(uri) as session:
        book = session.book
        root = book.get_root_account()
        checking = root.lookup_by_name('Checking')
        usd = checking.GetCommodity()
        table = new_table(glib.g_direct_hash,glib.g_direct_equal,None,glib.g_hash_table_destroy)
        imported = []
        seen = []
        pending = []
        rows, closing = read_statement()
        try:
            for fitid,posted,amount_text,name in rows:
                amount = numeric(amount_text)
                txn, first = begin(book,checking,usd,name,amount,posted)
                online(int(first.instance),fitid.encode())
                if duplicate(int(txn.instance),table):
                    seen.append(fitid)
                    txn.Destroy()
                    txn.CommitEdit()
                    continue
                offset(txn,book,root.lookup_by_name('Income' if amount.num() > 0 else 'Expense'),amount)
                txn.CommitEdit()
                imported.append(fitid)
                pending.append(first)
        finally:
            drop_table(table)
        assert checking.GetBalance().equal(closing)
        for split in pending:
            txn = split.GetParent()
            txn.BeginEdit()
            reconcile(split)
            txn.CommitEdit()
        print(f'Pass {attempt}: added={imported}, duplicate={seen}, checking splits={len(checking.GetSplitList())}, register USD {dollars(checking.GetBalance())}, reconciled USD {dollars(checking.GetReconciledBalance())}, statement USD {dollars(closing)}')
        assert checking.GetReconciledBalance().equal(closing)

new_book()
import_statement(1)
import_statement(2)
with g.Session(uri,modes.SESSION_READ_ONLY) as session:
    checking = session.book.get_root_account().lookup_by_name('Checking')
    print('Reopened:',len(checking.GetSplitList()),'checking splits, reconciled USD',dollars(checking.GetReconciledBalance()))
    assert len(checking.GetSplitList()) == 3
    assert checking.GetReconciledBalance().equal(numeric('1124.50'))
