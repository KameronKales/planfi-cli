// Run with @actual-app/api 26.12.0. Balances are signed USD cents.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const api = require('@actual-app/api');

async function main() {
  const fixture = JSON.parse(fs.readFileSync(path.join(__dirname, '../../card-register-csv.json')));
  const work = fs.mkdtempSync(path.join(os.tmpdir(), 'actual-card-csv-'));
  try {
    const lib = await api.init({dataDir: work});
    let checking, card;
    await api.runImport('Issuer CSV', async () => {
      checking = await api.createAccount({name: 'Checking', type: 'checking'});
      card = await api.createAccount({name: 'Visa', type: 'credit'});
      await api.addTransactions(checking, [{date:'2024-01-01', amount:100000, payee_name:'Opening'}]);
    });
    const file = path.join(work, 'card.csv');
    fs.writeFileSync(file, fixture.card.statement);
    const parsed = await lib.send('transactions-parse-file', {filepath: file, options:{hasHeaderRow:true, delimiter:','}});
    assert.deepEqual(parsed.errors, []);
    const [purchase, refund, payment] = parsed.transactions.map(row => ({
      date:row.Date, amount:lib.amountToInteger(Number(row.Amount)), payee_name:row.Merchant, imported_id:row.Reference
    }));
    const observations = [];
    const asOf = new Date('2024-01-31T12:00:00Z');
    async function observe(stage) {
      observations.push({stage, checking:await api.getAccountBalance(checking, asOf), card:await api.getAccountBalance(card, asOf)});
    }
    await api.importTransactions(card, [purchase]);
    await observe('purchase');
    await api.importTransactions(card, [refund]);
    await observe('refund');
    const checkingPayee = (await api.getPayees()).find(p => p.transfer_acct === checking);
    await api.addTransactions(card, [{date:payment.date, amount:payment.amount, imported_id:payment.imported_id, payee:checkingPayee.id}], {runTransfers:true});
    await observe('payment');
    assert.deepEqual(observations.map(r => [r.checking, r.card]), [[100000,-12000],[100000,-10000],[92000,-2000]]);
    console.log(JSON.stringify(observations));
  } finally {
    await api.shutdown();
    fs.rmSync(work, {recursive:true, force:true});
  }
}
main().catch(err => {console.error(err); process.exitCode = 1;});
