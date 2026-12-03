// Run with @actual-app/api 26.12.0 and a fresh local file.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const api = require('@actual-app/api');

async function main() {
  const work = fs.mkdtempSync(path.join(os.tmpdir(), 'actual-bank-csv-'));
  try {
    const lib = await api.init({dataDir: work});
    let checking;
    await api.runImport('Checking CSV', async () => {
      checking = await api.createAccount({name: 'Checking'});
      await api.addTransactions(checking, [{date:'2026-01-01', amount:100000, payee_name:'Opening cash'}]);
    });
    const observations = [];
    for (const name of ['first', 'overlap']) {
      const file = path.resolve(__dirname, '../../bank-noid-' + name + '.csv');
      const parsed = await lib.send('transactions-parse-file', {filepath:file, options:{hasHeaderRow:true, delimiter:','}});
      assert.deepEqual(parsed.errors, []);
      const rows = parsed.transactions.map(r => ({date:r.Date, payee_name:r.Payee,
        amount:lib.amountToInteger(Number(r.Amount))}));
      const result = await api.importTransactions(checking, rows);
      const cash = await api.getAccountBalance(checking, new Date('2026-01-31T12:00:00Z'));
      observations.push({rows:rows.length, added:result.added.length, cents:cash});
    }
    assert.deepEqual(observations.map(x => [x.added,x.cents]), [[2,98000],[1,98400]]);
    console.log(JSON.stringify(observations));
  } finally {
    await api.shutdown();
    fs.rmSync(work, {recursive:true,force:true});
  }
}
main().catch(err=>{console.error(err);process.exitCode=1});
