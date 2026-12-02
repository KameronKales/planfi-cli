// Reproduce the observed cash balances with @actual-app/api 26.12.0.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const api = require(process.env.ACTUAL_API || '@actual-app/api');

const observed = require('./bank-correction-balances.json');

async function main() {
  const dataDir = fs.mkdtempSync(path.join(os.tmpdir(), 'planfi-correction-actual-'));
  try {
    await api.init({dataDir});
    let checking;
    await api.runImport('Bank correction balance control', async () => {
      checking = await api.createAccount({name: 'Checking'});
      await api.addTransactions(checking, [
        {date:'2024-01-01', payee_name:'Opening', amount:100000},
        {date:'2024-01-10', payee_name:'Deposit', amount:20000},
        {date:'2024-01-16', payee_name:'Debit', amount:-7550}
      ]);
    });
    const end = new Date('2024-01-31T12:00:00Z');
    const balance = () => api.getAccountBalance(checking, end);
    assert.equal(await balance(), observed.originalCents);
    const rows = await api.getTransactions(checking, '2024-01-01', '2024-01-31');
    const debit = rows.find(row => row.amount === -7550);
    assert.ok(debit);
    await api.updateTransaction(debit.id, {amount:-7050});
    assert.equal(await balance(), observed.replacementCents);
    await api.deleteTransaction(debit.id);
    assert.equal(await balance(), observed.deletionCents);
    console.log('PASS Actual 26.12.0 checked original 112450, replacement 112950 and deletion 120000 cents');
  } finally {
    await api.shutdown();
    fs.rmSync(dataDir, {recursive:true, force:true});
  }
}

main().catch(err => { console.error(err); process.exitCode = 1; });
