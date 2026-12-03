// Reproduce each calendar in its own Actual Budget 26.12.0 ledger.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const packageName = process.env.ACTUAL_API || '@actual-app/api';
const api = require(packageName);
const version = require(packageName + '/package.json').version;
const first = '2026-01-01';
const last = '2026-01-31';

async function observe(transferDate) {
  const dataDir = fs.mkdtempSync(path.join(os.tmpdir(), 'planfi-funding-window-'));
  let checking, savings, landlord, rentCategory;
  try {
    await api.init({dataDir});
    await api.runImport('Two-account funding calendar', async () => {
      checking = await api.createAccount({name: 'Checking'});
      savings = await api.createAccount({name: 'Savings'});
      landlord = await api.createPayee({name: 'Landlord'});
      const group = await api.createCategoryGroup({name: 'Housing'});
      rentCategory = await api.createCategory({name: 'Rent', group_id: group});
      const income = (await api.getCategoryGroups()).find(group => group.is_income);
      const opening = await api.createCategory({name: 'Opening', group_id: income.id, is_income: true});
      for (const [account, amount] of [[checking, 120000], [savings, 130000]]) {
        await api.addTransactions(account, [{date: first, amount, category: opening}]);
      }
    });
    const checkingTransfer = (await api.getPayees()).find(payee => payee.transfer_acct === checking);
    await api.createSchedule({name: 'Rent', account: checking, payee: landlord,
      amount: -110000, amountOp: 'is', date: '2026-01-05', posts_transaction: false});
    await api.createSchedule({name: 'Rebalance cash', account: savings, payee: checkingTransfer.id,
      amount: -60000, amountOp: 'is', date: transferDate, posts_transaction: false});

    // Post each date from Actual's native schedule to the test ledger. Its
    // transfer payee creates the opposite leg automatically in checking.
    const schedules = [];
    for (const schedule of await api.getSchedules()) {
      const dates = await api.getScheduleDates(schedule.date, {start: first, end: last});
      schedules.push({name: schedule.name, dates, amountCents: schedule.amount});
      const entries = dates.map(date => {
        const entry = {date, amount: schedule.amount, payee: schedule.payee};
        if (schedule.payee === landlord) entry.category = rentCategory;
        return entry;
      });
      await api.addTransactions(schedule.account, entries, {runTransfers: true});
    }
    schedules.sort((a, b) => a.name.localeCompare(b.name));
    assert.deepEqual(schedules, [
      {name: 'Rebalance cash', dates: [transferDate], amountCents: -60000},
      {name: 'Rent', dates: ['2026-01-05'], amountCents: -110000}
    ]);
    const days = [];
    for (let day = 1; day <= 31; day++) {
      const date = '2026-01-' + String(day).padStart(2, '0');
      const at = new Date(date + 'T12:00:00Z');
      const checkingCents = await api.getAccountBalance(checking, at);
      const savingsCents = await api.getAccountBalance(savings, at);
      days.push({date, checkingCents, savingsCents});
    }
    // Store change points from Actual's 31 observed closes; every intervening
    // close must reproduce the preceding observation.
    const changes = days.filter((row, index) => index === 0 ||
      row.checkingCents !== days[index-1].checkingCents || row.savingsCents !== days[index-1].savingsCents);
    assert.equal(changes.length, 3);
    assert.deepEqual(days[30], {date: last, checkingCents: 70000, savingsCents: 70000});
    return {schedules, observedDays: days.length, changes};
  } finally {
    await api.shutdown();
    fs.rmSync(dataDir, {recursive: true, force: true});
  }
}

async function main() {
  assert.equal(version, '26.12.0');
  const early = await observe('2026-01-04');
  const late = await observe('2026-01-07');
  console.log(JSON.stringify({peer: 'Actual Budget ' + version, early, late}, null, 2));
}
main().catch(error => {console.error(error); process.exitCode = 1;});
