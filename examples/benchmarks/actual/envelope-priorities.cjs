const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const location = process.env.ACTUAL_API || '@actual-app/api';
const api = require(location);
const version = require(path.resolve(path.dirname(require.resolve(location)), '../package.json')).version;

async function main() {
  assert.equal(version, '26.12.0');
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'priority-envelopes-'));
  try {
    const backend = await api.init({ dataDir: directory });
    let roof, rent, insurance;
    await api.runImport('Priority comparison', async () => {
      const checking = await api.createAccount({ name: 'Checking' });
      const bills = await api.createCategoryGroup({ name: 'Bills' });
      roof = await api.createCategory({ group_id: bills, name: 'Roof' });
      rent = await api.createCategory({ group_id: bills, name: 'Rent' });
      insurance = await api.createCategory({ group_id: bills, name: 'Insurance' });
      const group = (await api.getCategoryGroups()).find(g => g.is_income);
      const income = await api.createCategory({ group_id: group.id, name: 'Opening', is_income: true });
      await api.addTransactions(checking, [{ date: '2026-03-31', payee_name: 'Opening', amount: 100000, category: income }]);
    });
    await api.setBudgetAmount('2026-03', roof, 20000);
    await api.setBudgetAmount('2026-03', rent, 62500);
    const month = '2026-04';
    const result = { peer: 'Actual Budget ' + version, availableCents: (await api.getBudgetMonth(month)).toBudget, cases: [] };
    for (const [name, insuranceRank, roofRank] of [['insurance-first', 1, 2], ['roof-first', 2, 1]]) {
      await api.updateNote(insurance, '#template-' + insuranceRank + ' 120 by 2026-04');
      await api.updateNote(roof, '#template-' + roofRank + ' 1000 by 2026-06');
      // Actual's native template handler applies both categories in one operation.
      await backend.send('budget/overwrite-goal-template', { month });
      const applied = await api.getBudgetMonth(month);
      const categories = applied.categoryGroups.flatMap(g => g.categories || []);
      result.cases.push({ name, insuranceCents: categories.find(c => c.id === insurance).budgeted,
                          roofCents: categories.find(c => c.id === roof).budgeted, remainingCents: applied.toBudget });
    }
    console.log(JSON.stringify(result, null, 2));
  } finally {
    await api.shutdown();
    fs.rmSync(directory, { recursive: true, force: true });
  }
}
main().catch(error => { console.error(error); process.exitCode = 1; });
